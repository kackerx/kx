package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

func NewAgentCore(p provider.LLMProvider, r tools.Registry, workspace string) *AgentCore {
	return &AgentCore{
		provider:  p,
		registry:  r,
		Workspace: workspace,
	}
}

type AgentCore struct {
	provider provider.LLMProvider
	registry tools.Registry

	Workspace string
}

const maxStep = 15

func (a *AgentCore) Run(ctx context.Context, userPrompt string) error {
	slog.InfoContext(ctx, "[core]", "workspace", a.Workspace)
	contextHistory := schema.Messages{
		{Role: schema.RoleSystem, Content: "You are kx-claw, an expert coding assistant. You have full access to tools"},
		{Role: schema.RoleUser, Content: userPrompt},
	}

	toolCount := map[string]int{}

	for step := range maxStep {
		if err := ctx.Err(); err != nil {
			return err
		}

		slog.InfoContext(ctx, "[core] step==============================", "count", step)
		respMsg, err := a.provider.Generate(ctx, contextHistory, a.registry.GetAvailableTools())
		if err != nil {
			return err
		}

		contextHistory = append(contextHistory, respMsg)
		if respMsg.Content != "" {
			fmt.Printf("🤖: %s\n", respMsg.Content)
		}

		if len(respMsg.ToolCalls) == 0 {
			slog.InfoContext(ctx, "[core] tool end")
			return nil
		}

		slog.InfoContext(ctx, "[core] 请求执行工具", "count", len(respMsg.ToolCalls))
		observationMsgs := make(schema.Messages, len(respMsg.ToolCalls))
		var wg sync.WaitGroup
		for i, tool := range respMsg.ToolCalls {
			wg.Go(func() {
				name := tool.Name
				args := string(tool.Arguments)
				key := name + "\x00" + args
				if cnt := toolCount[key]; cnt >= 3 {
					observationMsgs[i] = &schema.Message{
						Role:       schema.RoleTool,
						Content:    fmt.Sprintf("工具: %s, 连续同参数: %s, 执行%d次, 换一种方式处理", name, args, cnt),
						ToolCallID: tool.ID,
					}
					return
				}

				slog.InfoContext(ctx, "[core] tool call", "tool", name, "args", args)
				toolCount[key]++
				ret := a.registry.Execute(ctx, tool)
				if ret.IsError {
					slog.InfoContext(ctx, "[core] tool err", "output", ret.Output)
				} else {
					slog.InfoContext(ctx, "[core] tool len", "output len", len(ret.Output))
				}

				observationMsgs[i] = &schema.Message{Role: schema.RoleTool, ToolCallID: tool.ID, Content: ret.Output}
			})
		}
		wg.Wait()
		contextHistory = append(contextHistory, observationMsgs...)
	}

	return fmt.Errorf("[core] 最大次数:%d", maxStep)
}
