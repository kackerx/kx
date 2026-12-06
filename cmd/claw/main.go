package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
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
	w, _ := os.Getwd()
	r := tools.NewRegistry()
	r.Register(tools.NewReadFileTool(w))

	core := core.NewAgentCore(p, r, w)
	err := core.Run(context.Background(), "使用工具读取hello.txt, 我的名字是什么")
	if err != nil {
		panic(err)
	}
}
