package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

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

		msgs := a.toolCall(ctx, respMsg.ToolCalls)
		contextHistory = append(contextHistory, msgs...)
	}

	return "", fmt.Errorf("[core] 最大次数:%d", maxStep)
}

const maxStep = 30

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

	for step := range maxStep {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 截取压缩
		var contextHistory = schema.Messages{systemMsg}
		contextHistory = append(contextHistory, session.GetHistory()...)
		compactedHistory := a.compactor.Compact(ctx, contextHistory)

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
			a.reporter.OnMessage(ctx, respMsg.Content)
			stepSpan.EndSpan()
			return nil
		}

		msgs := a.toolCall(stepCtx, respMsg.ToolCalls)
		stepSpan.EndSpan()
		session.Append(msgs...)
	}

	return fmt.Errorf("[core] 最大次数:%d", maxStep)
}

func (a *AgentCore) toolCall(ctx context.Context, toolCalls []schema.ToolCall) schema.Messages {
	observationMsgs := make(schema.Messages, len(toolCalls))
	reminderMsgs := make(schema.Messages, 0)
	var wg sync.WaitGroup
	results := make([]struct {
		tool schema.ToolCall
		ret  schema.ToolResult
	}, len(toolCalls))
	for i, tool := range toolCalls {
		wg.Go(func() {
			defer func() {
				if err := recover(); err != nil {
					slog.ErrorContext(ctx, "[core] toolcall panic", "err", err)
					observationMsgs[i] = &schema.Message{
						Role:       schema.RoleTool,
						ToolCallID: tool.ID,
						Content:    fmt.Sprintf("tool panic: %v", err)}
				}
			}()
			a.reporter.OnToolCall(ctx, tool.Name, string(tool.Arguments))
			ret := a.registry.Execute(ctx, tool)
			finalOutput := ret.Output
			if ret.IsError {
				finalOutput = a.recovery.AnalyzeAndInject(tool.Name, ret.Output)
			}
			a.reporter.OnToolResult(ctx, tool.Name, finalOutput, ret.IsError)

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
