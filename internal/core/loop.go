package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kackerx/kx/internal/contextmgr"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

func NewAgentCore(
	p provider.LLMProvider,
	r tools.Registry,
	reporter Reporter,
	composer *contextmgr.PromptComposer,
) *AgentCore {
	return &AgentCore{
		provider:  p,
		registry:  r,
		reporter:  reporter,
		composer:  composer,
		compactor: contextmgr.NewCompactor(500000, 6),
	}
}

type AgentCore struct {
	provider  provider.LLMProvider
	registry  tools.Registry
	reporter  Reporter
	composer  *contextmgr.PromptComposer
	compactor *contextmgr.Compactor
}

const maxStep = 15

func (a *AgentCore) Run(ctx context.Context, session *Session) error {
	slog.InfoContext(ctx, "[core]", "workspace", session.WorkDir)

	var mu sync.Mutex
	systemMsg := a.composer.Build()
	toolCount := map[string]int{}
	for step := range maxStep {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 截取压缩
		var contextHistory = schema.Messages{systemMsg}
		contextHistory = append(contextHistory, session.GetHistory()...)
		compactedHistory := a.compactor.Compact(ctx, contextHistory)

		a.reporter.OnStepStart(ctx, step)
		respMsg, err := a.provider.Generate(ctx, compactedHistory, a.registry.GetAvailableTools())
		if err != nil {
			return err
		}

		session.Append(respMsg)
		if respMsg.Content != "" && len(respMsg.ToolCalls) != 0 {
			a.reporter.OnStep(ctx, respMsg.Content)
		}

		if len(respMsg.ToolCalls) == 0 {
			a.reporter.OnMessage(ctx, respMsg.Content)
			return nil
		}

		// slog.InfoContext(ctx, "[core] 请求执行工具", "count", len(respMsg.ToolCalls))
		observationMsgs := make(schema.Messages, len(respMsg.ToolCalls))
		var wg sync.WaitGroup
		for i, tool := range respMsg.ToolCalls {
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
				name := tool.Name
				args := string(tool.Arguments)
				key := name + "\x00" + args
				mu.Lock()
				if cnt := toolCount[key]; cnt >= 3 {
					observationMsgs[i] = &schema.Message{
						Role:       schema.RoleTool,
						Content:    fmt.Sprintf("工具: %s, 连续同参数: %s, 执行%d次, 换一种方式处理", name, args, cnt),
						ToolCallID: tool.ID,
					}
					mu.Unlock()
					return
				}

				toolCount[key]++
				mu.Unlock()
				a.reporter.OnToolCall(ctx, tool.Name, string(tool.Arguments))
				ret := a.registry.Execute(ctx, tool)
				a.reporter.OnToolResult(ctx, tool.Name, ret.Output, ret.IsError)

				observationMsgs[i] = &schema.Message{Role: schema.RoleTool, ToolCallID: tool.ID, Content: ret.Output}
			})
		}
		wg.Wait()
		session.Append(observationMsgs...)
	}

	return fmt.Errorf("[core] 最大次数:%d", maxStep)
}
