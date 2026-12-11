package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kackerx/kx/internal/contextmgr"
	"github.com/kackerx/kx/internal/observability"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

func NewAgentCore(
	p provider.LLMProvider,
	r tools.Registry,
	reporter Reporter,
	planMode bool,
) *AgentCore {
	return &AgentCore{
		provider:  p,
		registry:  r,
		reporter:  reporter,
		planMode:  planMode,
		compactor: contextmgr.NewCompactor(500000, 6),
		recovery:  contextmgr.NewRecoveryManager(),
		reminder:  NewReminderInjector(),
	}
}

type AgentCore struct {
	provider  provider.LLMProvider
	registry  tools.Registry
	reporter  Reporter
	compactor *contextmgr.Compactor
	recovery  *contextmgr.RecoveryManager
	reminder  *ReminderInjector

	planMode bool
}

func (a *AgentCore) RunSub(ctx context.Context, taskPrompt string) (string, error) {
	systemMsg := &schema.Message{
		Role:    schema.RoleSystem,
		Content: "你是一个子agent听从主agent的命令, 执行完任务后返回详细报告",
	}
	contextHistory := schema.Messages{
		systemMsg,
		{
			Role:    schema.RoleUser,
			Content: taskPrompt,
		},
	}

	for step := range maxStep {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		a.reporter.OnStepStart(ctx, step)
		respMsg, err := a.provider.Generate(ctx, contextHistory, a.registry.GetAvailableTools())
		if err != nil {
			return "", err
		}

		contextHistory = append(contextHistory, respMsg)
		if respMsg.Content != "" && len(respMsg.ToolCalls) != 0 {
			a.reporter.OnStep(ctx, respMsg.Content)
		}

		if len(respMsg.ToolCalls) == 0 {
			a.reporter.OnMessage(ctx, respMsg.Content)
			return respMsg.Content, nil
		}

		msgs := a.toolCall(ctx, step, nil, respMsg.ToolCalls)
		contextHistory = append(contextHistory, msgs...)
	}

	return "", fmt.Errorf("[core] 最大次数:%d", maxStep)
}

const (
	maxStep                  = 30
	maxCompletionGuardNudges = 2 // 外层完工护栏最多拉回 2 次，防死循环
)

func (a *AgentCore) Run(ctx context.Context, session *Session) error {
	slog.InfoContext(ctx, "[core]", "workspace", session.WorkDir)

	composer := contextmgr.NewPromptComposer(session.WorkDir, a.planMode)
	systemMsg := composer.Build()
	return a.run(ctx, session, systemMsg)
}

func (a *AgentCore) run(ctx context.Context, session *Session, systemMsg *schema.Message) error {
	ctx, rootSpan := observability.StartSpan(ctx, "Agent.Run")
	rootSpan.Attribute("workdir", session.WorkDir)
	rootSpan.Attribute("session_id", session.ID)
	defer func() {
		rootSpan.EndSpan()
		observability.ExportToFile(rootSpan, session.WorkDir, session.ID)
	}()

	// 防御式初始化：避免调用方直接 struct literal 构造 Session 时 panic
	if session.State == nil {
		session.State = NewRunState(3)
	}
	// [Hook 1] 请求级 ctx 绑定当前会话的 PlanManager：
	// 让全局无状态单例 update_plan 工具在多会话并发下互不串台。
	ctx = tools.WithPlanManager(ctx, &runStatePlanAdapter{state: session.State})

	guardNudges := 0
	for step := range maxStep {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 截取压缩
		var contextHistory = schema.Messages{systemMsg}
		contextHistory = append(contextHistory, session.GetHistory()...)
		compactedHistory := a.compactor.Compact(ctx, contextHistory)

		// [Hook 2] M2 硬保险：仅在真正触发 Compaction 时，将结构化 <run_state> 锚定到末尾；
		// 正常未压缩轮次绝不插队（保持前缀 KV Cache 100% 命中，update_plan 自身会通过 RoleTool 尾注刷新状态）。
		if len(compactedHistory) < len(contextHistory) && session.State.HasState() {
			compactedHistory = append(compactedHistory, &schema.Message{
				Role:    schema.RoleUser,
				Content: "[SYSTEM STATE SNAPSHOT - 历史消息已压缩，以下为权威运行态]\n" + session.State.RenderContextBlock(),
			})
		}

		// step
		stepCtx, stepSpan := observability.StartSpan(ctx, fmt.Sprintf("Step-%d", step))

		a.reporter.OnStepStart(ctx, step)
		respMsg, err := a.provider.Generate(stepCtx, compactedHistory, a.registry.GetAvailableTools())
		if err != nil {
			stepSpan.Attribute("error", err.Error())
			stepSpan.EndSpan()
			return err
		}

		session.Append(respMsg)
		if respMsg.Content != "" && len(respMsg.ToolCalls) != 0 {
			a.reporter.OnStep(ctx, respMsg.Content)
		}

		if len(respMsg.ToolCalls) == 0 {
			// [Hook 4] 外层 TAO 完工护栏（Outer Loop Guard）：
			// 若计划仍有未完成步骤且尚未触发 Re-plan 熔断，拦截模型“提前口嗨交卷”，拉回继续执行。
			if reminder := a.checkPendingPlanGuard(session.State, &guardNudges); reminder != nil {
				session.Append(reminder)
				stepSpan.EndSpan()
				continue
			}
			a.reporter.OnMessage(ctx, respMsg.Content)
			stepSpan.EndSpan()
			return nil
		}

		// [Hook 3] 工具执行 + 确定性 ActionRecord 审计
		msgs := a.toolCall(stepCtx, step, session.State, respMsg.ToolCalls)
		stepSpan.EndSpan()
		session.Append(msgs...)
	}

	return fmt.Errorf("[core] 最大次数:%d", maxStep)
}

func (a *AgentCore) checkPendingPlanGuard(state *RunState, nudges *int) *schema.Message {
	pending := state.PendingSteps()
	if len(pending) == 0 || state.IsCircuitBroken() || *nudges >= maxCompletionGuardNudges {
		return nil
	}
	*nudges++
	ids := make([]string, 0, len(pending))
	for _, st := range pending {
		ids = append(ids, fmt.Sprintf("%s(%s)", st.ID, st.Action))
	}
	return &schema.Message{
		Role: schema.RoleUser,
		Content: fmt.Sprintf(
			"<system_reminder>外层检查拦截：计划中仍有未完成步骤 [%s]。请继续执行并在验收后调用 update_plan(op=complete)，若路径不可行请调用 update_plan(op=replan) 说明原因。</system_reminder>\n%s",
			strings.Join(ids, ", "),
			state.RenderContextBlock(),
		),
	}
}

func (a *AgentCore) toolCall(ctx context.Context, step int, state *RunState, toolCalls []schema.ToolCall) schema.Messages {
	observationMsgs := make(schema.Messages, len(toolCalls))
	reminderMsgs := make(schema.Messages, 0)
	var wg sync.WaitGroup
	results := make([]struct {
		tool schema.ToolCall
		ret  schema.ToolResult
	}, len(toolCalls))
	for i, tool := range toolCalls {
		wg.Go(func() {
			start := time.Now()
			defer func() {
				if err := recover(); err != nil {
					slog.ErrorContext(ctx, "[core] toolcall panic", "err", err)
					msg := fmt.Sprintf("tool panic: %v", err)
					observationMsgs[i] = &schema.Message{
						Role:       schema.RoleTool,
						ToolCallID: tool.ID,
						Content:    msg,
					}
					if state != nil {
						state.RecordAction(ActionRecord{
							StepIndex:  step,
							ToolCallID: tool.ID,
							ToolName:   tool.Name,
							Args:       string(tool.Arguments),
							Success:    false,
							Duration:   time.Since(start),
							Summary:    summarizeObservation(msg, 120),
						})
					}
				}
			}()
			a.reporter.OnToolCall(ctx, tool.Name, string(tool.Arguments))
			ret := a.registry.Execute(ctx, tool)
			finalOutput := ret.Output
			if ret.IsError {
				finalOutput = a.recovery.AnalyzeAndInject(tool.Name, ret.Output)
			}
			a.reporter.OnToolResult(ctx, tool.Name, finalOutput, ret.IsError)

			if state != nil {
				state.RecordAction(ActionRecord{
					StepIndex:  step,
					ToolCallID: tool.ID,
					ToolName:   tool.Name,
					Args:       string(tool.Arguments),
					Success:    !ret.IsError,
					Duration:   time.Since(start),
					Summary:    summarizeObservation(ret.Output, 120),
				})
			}

			results[i] = struct {
				tool schema.ToolCall
				ret  schema.ToolResult
			}{
				tool: tool,
				ret:  ret,
			}
			observationMsgs[i] = &schema.Message{Role: schema.RoleTool, ToolCallID: tool.ID, Content: finalOutput}
		})
	}
	wg.Wait()
	for _, item := range results {
		reminderMsg := a.reminder.CheckAndInject(ctx, item.tool, item.ret)
		if reminderMsg != nil {
			reminderMsgs = append(reminderMsgs, reminderMsg)
		}
	}
	return append(observationMsgs, reminderMsgs...)
}

func summarizeObservation(s string, maxRunes int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= maxRunes {
		return string(rs)
	}
	return string(rs[:maxRunes]) + "..."
}
