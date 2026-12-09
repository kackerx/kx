package contextmgr

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/kackerx/kx/internal/schema"
)

type PromptComposer struct {
	workDir     string
	planMode    bool
	skillLoader *SkillLoader
}

func NewPromptComposer(workDir string, planMode bool) *PromptComposer {
	return &PromptComposer{
		workDir:     workDir,
		skillLoader: NewSkillLoader(workDir),
		planMode:    planMode,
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

	// 状态外部化: Externalized State
	if c.planMode {
		promptBuilder.WriteString(`
# 长程任务与状态外部化强制规范 (Plan Mode: ON)

!!! 警告: 本模式下, 决不能依赖短期记忆, 必须将架构思路, 执行进度持久化到屋里文件!!!

当你收到一条新指令被唤醒, 你必须照如下『绝对顺序』执行动作:

**STEP 1: 强制环境嗅探(Bootstrapping)**
- 收到指令后, 使用bash检查工作区根目录是否已经存在` + "`PLAN.md`" + "`TODO.md`" + `
- **分支A (全新任务):** 文件不存在, 使用write_file依赖创建他们:
	1. 先创建` + "`PLAN.md`" + `, 写下架构设计, 技术选型, goal
	2. 再创建` + "`TODO.md`" + `, 拆接触具体的可执行步骤, 标准的Markdown Checkbox格式
- **分支B (断点续传/任务唤醒): ** 文件已经存在, 用read_file阅读` + "`PLAN.md`" + `了解全局目标后阅读` + "`TODO.md`" + `寻找第一个未打钩的任务继续

**STEP 2: 严格的单步执行和实时打钩**
- 开始执行` + "`TODO.md`" + `中未完成的任务
- **强制约束**: 每完成一个任务后必须停下来优先对任务

**STEP 3: 迷失时自救**
- 如果执行中报错, 或者不确定下一步, 立马看` + "`TODO.md`" + `确认自己的进度
`)
	}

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
