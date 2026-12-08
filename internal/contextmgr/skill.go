package contextmgr

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Skill struct {
	Name        string
	Description string
	Body        string
}

func NewSkillLoader(workDir string) *SkillLoader {
	return &SkillLoader{workDir: workDir}
}

type SkillLoader struct {
	workDir string
}

func (s *SkillLoader) LoadAll() string {
	skillBaseDir := filepath.Join(s.workDir, ".agents", "skills")
	if _, err := os.Stat(skillBaseDir); os.IsNotExist(err) {
		return ""
	}

	var skillsBuilder strings.Builder
	skillsBuilder.WriteString("\n### 可用技能(agent skill)\n")
	skillsBuilder.WriteString("以下是你拥有的标准化外挂技能, 请符合description描述的场景下严格遵循其正文指令: \n\n")

	err := filepath.WalkDir(skillBaseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && d.Name() == "SKILL.md" {
			content, err := os.ReadFile(path)
			if err != nil {
				return nil
			}

			skill := parseSkillMD(string(content))
			skillsBuilder.WriteString(fmt.Sprintf("#### 技能名称: %s\n", skill.Name))
			skillsBuilder.WriteString(fmt.Sprintf("**触发条件**: %s\n\n", skill.Description))
			skillsBuilder.WriteString("**执行指南**: \n")
			skillsBuilder.WriteString(skill.Body)
			skillsBuilder.WriteString("\n\n---\n")
		}

		return nil
	})

	if err != nil || skillsBuilder.Len() < 100 {
		return ""
	}

	return skillsBuilder.String()
}

func parseSkillMD(content string) Skill {
	skill := Skill{
		Name:        "Unknow Skill",
		Description: "No description provided",
		Body:        "",
	}

	if strings.HasPrefix(content, "---\n") || strings.HasPrefix(content, "---\r\n") {
		parts := strings.SplitN(content, "---", 3)
		if len(parts) == 3 {
			frontmatter := parts[1]
			skill.Body = strings.TrimSpace(parts[2])

			for line := range strings.SplitSeq(frontmatter, "\n") {
				line = strings.TrimSpace(line)
				if after, ok := strings.CutPrefix(line, "name:"); ok {
					skill.Name = strings.TrimSpace(after)
				}
				if after, ok := strings.CutPrefix(line, "description:"); ok {
					skill.Description = strings.TrimSpace(after)
				}
			}
		}
	}

	return skill
}
