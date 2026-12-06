package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"

	"github.com/kackerx/kx/internal/schema"
)

func NewBashTool(workdir string) *BashTool {
	return &BashTool{workDir: workdir}
}

type BashTool struct {
	workDir string
}

func (re *BashTool) Name() string {
	return "bash"
}

func (re *BashTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        re.Name(),
		Description: "当前工作区执行任意bash命令, 返回标准输出stdout和标准错误stderr",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "要执行的命令",
				},
				"ttl": map[string]any{
					"type":        "integer",
					"description": "命令超时时间, 单位秒",
				},
			},
			"required": []string{"command"},
		},
	}
}

type BashArgs struct {
	Command string `json:"command"`
	TTL     int    `json:"ttl"`
}

const maxTTL = 1800

func (re *BashTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input BashArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	ttl := cmp.Or(input.TTL, maxTTL)
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(ttl)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(timeoutCtx, "bash", "-c", input.Command)
	cmd.Dir = re.workDir

	out, err := cmd.CombinedOutput()
	outStr := string(out)

	if timeoutCtx.Err() != nil {
		return fmt.Sprintf("%s 命令执行超时: %d", outStr, input.TTL), nil
	}

	// 驾驭工程, 错误回传而非err
	if err != nil {
		return fmt.Sprintf("命令执行错误: %v, 输出: %s", err, outStr), nil
	}

	if outStr == "" {
		return "命令执行完毕无输出", nil
	}

	if len(outStr) > maxLen {
		return fmt.Sprintf("%s\n\n...[终端输出过长, 阶段前%d字节]", outStr[:maxLen], maxLen), nil
	}

	return outStr, nil
}
