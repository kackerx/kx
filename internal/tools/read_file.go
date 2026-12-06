package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/kackerx/kx/internal/schema"
)

func NewReadFileTool(workdir string) *ReadFileTool {
	return &ReadFileTool{workDir: workdir}
}

type ReadFileTool struct {
	workDir string
}

func (re *ReadFileTool) Name() string {
	return "read_file"
}

func (re *ReadFileTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        re.Name(),
		Description: "读取指定路径的文件内容, 提供相对工作区的路径",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "要读取的文件路径, 如 cmd/claw/main.go",
				},
			},
			"required": []string{"path"},
		},
	}
}

type readFileArgs struct {
	Path string `json:"path"`
}

const maxLen = 8000

func (re *ReadFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input readFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	root, err := os.OpenRoot(re.workDir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	file, err := root.Open(input.Path)
	if err != nil {
		return "", fmt.Errorf("打开文件失败: %w", err)
	}
	defer file.Close()

	bs, err := io.ReadAll(io.LimitReader(file, maxLen+1))
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}

	if len(bs) > maxLen {
		return fmt.Sprintf("%s\n\n...[内容过长已截断前%d字节]", string(bs[:maxLen]), maxLen), nil
	}

	return string(bs), nil
}
