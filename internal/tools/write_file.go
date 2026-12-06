package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/kackerx/kx/internal/schema"
)

func NewWriteFileTool(workdir string) *WriteFileTool {
	return &WriteFileTool{workDir: workdir}
}

type WriteFileTool struct {
	workDir string
}

func (re *WriteFileTool) Name() string {
	return "write_file"
}

func (re *WriteFileTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        re.Name(),
		Description: "写入和覆盖指定路径的文件内容, 提供相对工作区的路径",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "要写入的文件路径, 如 cmd/claw/main.go",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "要写入的文件内容",
				},
			},
			"required": []string{"path", "content"},
		},
	}
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (re *WriteFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input writeFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	root, err := os.OpenRoot(re.workDir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	if err := root.WriteFile(input.Path, []byte(input.Content), 0644); err != nil {
		return "", fmt.Errorf("写入文件失败: %w", err)
	}

	return fmt.Sprintf("文件成功写入到: %s", input.Path), nil
}
