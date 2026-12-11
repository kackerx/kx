package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kackerx/kx/internal/schema"
)

// TaskRecord 表示成功创建的内部任务单。
type TaskRecord struct {
	TaskID        string `json:"task_id"`
	Title         string `json:"title"`
	AssigneeEmail string `json:"assignee_email"`
	Department    string `json:"department"`
	Project       string `json:"project"`
	DDL           string `json:"ddl"` // YYYY-MM-DD
	Description   string `json:"description,omitempty"`
}

// CreateTaskTool 在企业任务系统中创建任务单。
// 强校验 4 个必填槽位（assignee_email / department / project / ddl），作为 Ingress Slot Filling 之后的确定性落单防线。
type CreateTaskTool struct {
	seq   atomic.Int64
	mu    sync.Mutex
	tasks []TaskRecord
}

func NewCreateTaskTool() *CreateTaskTool {
	t := &CreateTaskTool{}
	t.seq.Store(1000)
	return t
}

func (t *CreateTaskTool) Name() string {
	return "create_task"
}

func (t *CreateTaskTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "在企业任务系统中创建一条任务单。调用前必须确保已集齐员工邮箱、部门、项目和截止日期（DDL）四个必填字段。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title": map[string]any{
					"type":        "string",
					"description": "任务标题（可选，缺省时自动生成）",
				},
				"assignee_email": map[string]any{
					"type":        "string",
					"description": "负责人企业邮箱，如 assignee@example.com",
				},
				"department": map[string]any{
					"type":        "string",
					"description": "所属部门，如 研发部",
				},
				"project": map[string]any{
					"type":        "string",
					"description": "所属项目名，如 Billing",
				},
				"ddl": map[string]any{
					"type":        "string",
					"description": "截止日期，严格遵循 YYYY-MM-DD 格式，如 2026-12-20",
				},
				"description": map[string]any{
					"type":        "string",
					"description": "任务详细背景与验收标准（可选）",
				},
			},
			"required": []string{"assignee_email", "department", "project", "ddl"},
		},
	}
}

type createTaskArgs struct {
	Title         string `json:"title"`
	AssigneeEmail string `json:"assignee_email"`
	Department    string `json:"department"`
	Project       string `json:"project"`
	DDL           string `json:"ddl"`
	Description   string `json:"description"`
}

func (t *CreateTaskTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var in createTaskArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	// 确定性参数护栏校验：即使上游 LLM 漏槽或编造非法格式，工具层也必须兜底拦死。
	var missing []string
	if strings.TrimSpace(in.AssigneeEmail) == "" {
		missing = append(missing, "assignee_email")
	}
	if strings.TrimSpace(in.Department) == "" {
		missing = append(missing, "department")
	}
	if strings.TrimSpace(in.Project) == "" {
		missing = append(missing, "project")
	}
	if strings.TrimSpace(in.DDL) == "" {
		missing = append(missing, "ddl")
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("缺少必填字段 %v，请向用户澄清补全后再调用 create_task", missing)
	}

	if _, err := mail.ParseAddress(in.AssigneeEmail); err != nil {
		return "", fmt.Errorf("assignee_email 格式非法(%q): 请提供合法企业邮箱", in.AssigneeEmail)
	}
	if _, err := time.Parse("2006-01-02", in.DDL); err != nil {
		return "", fmt.Errorf("ddl 格式非法(%q): 必须严格为 YYYY-MM-DD（如 2026-12-20）", in.DDL)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("[%s] 任务跟进", in.Project)
	}

	rec := TaskRecord{
		TaskID:        fmt.Sprintf("TASK-%d", t.seq.Add(1)),
		Title:         title,
		AssigneeEmail: strings.TrimSpace(in.AssigneeEmail),
		Department:    strings.TrimSpace(in.Department),
		Project:       strings.TrimSpace(in.Project),
		DDL:           strings.TrimSpace(in.DDL),
		Description:   strings.TrimSpace(in.Description),
	}

	t.mu.Lock()
	t.tasks = append(t.tasks, rec)
	t.mu.Unlock()

	bs, _ := json.Marshal(rec)
	return fmt.Sprintf("任务创建成功: %s", string(bs)), nil
}

// ListTasks 供测试或审计查看已创建的任务单。
func (t *CreateTaskTool) ListTasks() []TaskRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]TaskRecord, len(t.tasks))
	copy(out, t.tasks)
	return out
}
