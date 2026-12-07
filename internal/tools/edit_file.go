package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/kackerx/kx/internal/schema"
)

func NewEditFileTool(workdir string) *EditFileTool {
	return &EditFileTool{workDir: workdir}
}

type EditFileTool struct {
	workDir string
}

func (re *EditFileTool) Name() string {
	return "edit_file"
}

func (re *EditFileTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        re.Name(),
		Description: "局部编辑指定路径的文件内容",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "要编辑的文件路径",
				},
				"old_text": map[string]any{
					"type":        "string",
					"description": "文件原有文本",
				},
				"new_text": map[string]any{
					"type":        "string",
					"description": "文件新文本",
				},
			},
			"required": []string{"path", "old_text", "new_text"},
		},
	}
}

type editFileArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func (re *EditFileTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input editFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	root, err := os.OpenRoot(re.workDir)
	if err != nil {
		return "", nil
	}
	defer root.Close()

	content, err := root.ReadFile(input.Path)
	if err != nil {
		return "", err
	}

	newContent, err := re.fuzzyReplace(string(content), input.OldText, input.NewText)
	if err != nil {
		return "", err
	}

	if err := root.WriteFile(input.Path, []byte(newContent), 0644); err != nil {
		return "", fmt.Errorf("写回文件失败")
	}

	return "", nil
}

func (re *EditFileTool) fuzzyReplace(originalContent, oldText, newText string) (string, error) {
	// L1: 精确匹配
	count := strings.Count(originalContent, oldText)
	if count == 1 {
		return strings.Replace(originalContent, oldText, newText, 1), nil
	}

	if count > 1 {
		return "", fmt.Errorf("old_text 匹配到了%d处, 请提供更多上下文代码保证唯一性", count)
	}

	// L2: 换行符归一化 \r\n -> \n
	normalizedContent := strings.ReplaceAll(originalContent, "\r\n", "\n")
	normalizedOld := strings.ReplaceAll(oldText, "\r\n", "\n")
	count = strings.Count(normalizedContent, normalizedOld)
	if count == 1 {
		return strings.Replace(normalizedContent, normalizedOld, newText, 1), nil
	}

	// L3: trim space
	trimmedOld := strings.TrimSpace(normalizedOld)
	if trimmedOld != "" {
		count = strings.Count(normalizedContent, trimmedOld)
		if count == 1 {
			return strings.Replace(normalizedContent, trimmedOld, newText, 1), nil
		}
	}

	// L4: 逐行去缩进匹配
	return re.lineByLineReplace(normalizedContent, trimmedOld, newText)
}

func (re *EditFileTool) lineByLineReplace(context, oldText, newText string) (string, error) {
	contentLines := strings.Split(context, "\n")
	oldLines := strings.Split(strings.TrimSpace(oldText), "\n")

	if len(oldLines) == 0 || len(contentLines) < len(oldLines) {
		return "", fmt.Errorf("找不到代码片段")
	}

	for i := range oldLines {
		oldLines[i] = strings.TrimSpace(oldLines[i])
	}

	matchCount := 0
	matchStartIndex := -1
	matchEndIndex := -1

	// 滑动窗口在原始文件中寻找匹配块
	for i := 0; i <= len(contentLines)-len(oldLines); i++ {
		isMatch := true
		for j := range len(oldLines) {
			if strings.TrimSpace(contentLines[i+j]) != oldLines[j] {
				isMatch = false
				break
			}
		}

		if isMatch {
			matchCount++
			matchStartIndex = i
			matchEndIndex = i + len(oldLines)
		}

	}

	if matchCount == 0 {
		return "", fmt.Errorf("未找到old_text, 再次确认内容和缩进")
	}

	if matchCount > 1 {
		return "", fmt.Errorf("匹配到%d处相似代码, 请提供更多上下文代码保证唯一性", matchCount)
	}

	var newContentLines []string
	newContentLines = append(newContentLines, contentLines[:matchStartIndex]...)
	newContentLines = append(newContentLines, newText)
	newContentLines = append(newContentLines, contentLines[matchEndIndex:]...)

	return strings.Join(newContentLines, "\n"), nil
}
