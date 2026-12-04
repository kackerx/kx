package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
)

type MockRegistry struct {
}

func (mo *MockRegistry) GetAvailableTools() []schema.ToolDefinition {
	return []schema.ToolDefinition{
		{
			Name:        "get_weather",
			Description: "获取指定城市天气",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"city": map[string]any{
						"type": "string",
					},
				},
				"required": []string{"city"},
			},
		},
	}
}

func (mo *MockRegistry) Execute(ctx context.Context, call schema.ToolCall) schema.ToolResult {
	slog.Info("[tool-call]", "name", call.Name)
	return schema.ToolResult{
		ToolCallID: call.ID,
		Output:     "晴天, 25度",
		IsError:    false,
	}
}

func main() {
	p := provider.NewDeepSeekOpenAIProvider("deepseek-flash")
	r := &MockRegistry{}
	w, _ := os.Getwd()

	core := core.NewAgentCore(p, r, w, true)
	err := core.Run(context.Background(), "我想去北京跑步, 天气如何")
	if err != nil {
		panic(err)
	}
}
