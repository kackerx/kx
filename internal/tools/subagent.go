package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kackerx/kx/internal/schema"
)

type AgentRunner interface {
	RunSub(ctx context.Context, taskPrompt string) (string, error)
}

type SubagentTool struct {
	runner AgentRunner
}

func NewSubagentTool(runner AgentRunner) *SubagentTool {
	return &SubagentTool{runner: runner}
}

func (su *SubagentTool) Name() string {
	return "spawn_subagent"
}

func (su *SubagentTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        su.Name(),
		Description: "派出一个专用处理额外事务的子智能体, 当你需要做一些额外的探索(Exploration)工作, 需要安排些非主线任务, 它会返回一些结论摘要报告",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_prompt": map[string]any{
					"type":        "string",
					"description": "给子智能体下达的任务指令",
				},
			},
			"required": []string{"task_prompt"},
		},
	}
}

type subagentArgs struct {
	TaskPrompt string `json:"task_prompt"`
}

func (su *SubagentTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input subagentArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	s, err := su.runner.RunSub(ctx, input.TaskPrompt)
	if err != nil {
		return "", fmt.Errorf("子智能体执行失败: %w", err)
	}

	return fmt.Sprintf("子智能体探索报告: %s", s), nil
}
