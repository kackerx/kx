package contextmgr

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/kackerx/kx/internal/schema"
)

type PromptComposer struct {
	workDir     string
	skillLoader *SkillLoader
}

func NewPromptComposer(workDir string) *PromptComposer {
	return &PromptComposer{
		workDir:     workDir,
		skillLoader: NewSkillLoader(workDir),
	}
}

func (c *PromptComposer) Build() *schema.Message {
	var promptBuilder strings.Builder

	promptBuilder.WriteString(`# 核心身份
你叫kx, 是一个极简的harness, 拒绝废话, 通过系统内置的工具, 高效创建, 读取, 编辑代码, 以及执行命令

# CRITICAL
1. 使用中文回复, 传达进展和想法
2. 灵活运用和组合内置工具
`)

	// 2. 外部记忆项目规范
	agentsMD := filepath.Join(c.workDir, "AGENTS.md")
	content, err := os.ReadFile(agentsMD)
	if err == nil {
		promptBuilder.WriteString("\n# 项目指南(AGENTS.md)\n")
		promptBuilder.WriteString("以下为项目专属指令, 行为必须符合如下要求")
		promptBuilder.WriteString("```markdown\n")
		promptBuilder.WriteString(string(content))
		promptBuilder.WriteString("\n```\n")
	}

	// 3. skill
	promptBuilder.WriteString(c.skillLoader.LoadAll())
	return &schema.Message{
		Role:    schema.RoleSystem,
		Content: promptBuilder.String(),
	}
}
