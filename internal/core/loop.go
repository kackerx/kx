package core

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

func NewAgentCore(p provider.LLMProvider, r tools.Registry, workspace string, enableThinking bool) *AgentCore {
	return &AgentCore{
		provider:       p,
		registry:       r,
		Workspace:      workspace,
		EnableThinking: enableThinking,
	}
}

type AgentCore struct {
	provider provider.LLMProvider
	registry tools.Registry

	Workspace      string
	EnableThinking bool
}

func (a *AgentCore) Run(ctx context.Context, userPrompt string) error {
	slog.InfoContext(ctx, "[core]", "workspace", a.Workspace, "thinking phase", a.EnableThinking)
	contextHistory := schema.Messages{
		{Role: schema.RoleSystem, Content: "You are kx-claw, an expert coding assistant. You have full access to tools"},
		{Role: schema.RoleUser, Content: userPrompt},
	}

	stepCount := 0
	for {
		stepCount++
		slog.InfoContext(ctx, "[core] step", "count", stepCount)

		if a.EnableThinking {
			slog.InfoContext(ctx, "[core] Phase 1 剥离工具慢思考")
			respMsg, err := a.provider.Generate(ctx, contextHistory, nil)
			if err != nil {
				return fmt.Errorf("thinking err: %w", err)
			}

			if respMsg.Content != "" {
				fmt.Printf("🤖: %s\n", respMsg.Content)
				contextHistory = append(contextHistory, respMsg)
			}
		}

		slog.InfoContext(ctx, "[core] Phase 2 恢复工具")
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
			break
		}

		slog.InfoContext(ctx, "[core] 请求执行工具", "count", len(respMsg.ToolCalls))
		for _, tool := range respMsg.ToolCalls {
			slog.InfoContext(ctx, "[core] tool call", "tool", tool.Name, "args", string(tool.Arguments))
			ret := a.registry.Execute(ctx, tool)
			if ret.IsError {
				slog.InfoContext(ctx, "[core] tool err", "output", ret.Output)
			} else {
				slog.InfoContext(ctx, "[core] tool len", "output len", len(ret.Output))
			}

			contextHistory = append(contextHistory, &schema.Message{
				Role:       schema.RoleUser,
				Content:    ret.Output,
				ToolCallID: tool.ID,
			})
		}
	}

	return nil
}
