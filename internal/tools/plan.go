package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kackerx/kx/internal/schema"
)

// PlanStepInput 是工具入参中的单步计划定义（解耦 tools 与 core 包，防循环依赖）。
type PlanStepInput struct {
	ID                 string `json:"id"`
	Action             string `json:"action"`
	Rationale          string `json:"rationale,omitempty"`
	CheckpointCriteria string `json:"checkpoint_criteria,omitempty"`
}

// PlanManager 依赖倒置接口（由 core.RunState 适配实现）：
// 将 G4C 计划的创建、打卡提交 Evidence、限次 Re-plan 暴露为确定性受控工具。
type PlanManager interface {
	InitPlan(goal, doneCriteria string, constraints []string, steps []PlanStepInput) error
	CompleteStep(stepID, evidence string) error
	Replan(reason string, newRemainingSteps []PlanStepInput) error
	RenderState() string
}

type planManagerCtxKey struct{}

// WithPlanManager 将当前 Session 专属的 PlanManager 注入请求级 context。
// 设计动机：服务端 AgentCore 与 Registry 通常是跨会话共享的无状态单例，
// 通过 ctx 传递每会话可变状态（类比 Go 里通过 ctx 传 sql.Tx / TraceID），彻底杜绝多会话并发串台。
func WithPlanManager(ctx context.Context, mgr PlanManager) context.Context {
	return context.WithValue(ctx, planManagerCtxKey{}, mgr)
}

// PlanManagerFromContext 从 context 提取当前会话的 PlanManager。
func PlanManagerFromContext(ctx context.Context) PlanManager {
	if ctx == nil {
		return nil
	}
	mgr, _ := ctx.Value(planManagerCtxKey{}).(PlanManager)
	return mgr
}

// UpdatePlanTool 对标 Claude Code / Antigravity 的 Tool-Driven Plan State 实践：
// 替代纯靠 Prompt 读写本地 Markdown 文件，通过确定性代码强校验 Evidence 与 Re-plan 上限，
// 并将最新状态块作为 RoleTool 返回刷到上下文最末尾（对抗 Lost in the Middle，同时 100% 保 KV Cache）。
type UpdatePlanTool struct {
	mgr PlanManager
}

func NewUpdatePlanTool(mgr PlanManager) *UpdatePlanTool {
	return &UpdatePlanTool{mgr: mgr}
}

func (t *UpdatePlanTool) Name() string {
	return "update_plan"
}

func (t *UpdatePlanTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name:        t.Name(),
		Description: "管理结构化 G4C 执行计划：支持 init（初始化计划）、complete（提交证据完成某步）、replan（环境变化时保留已完成步骤并重规划剩余步骤）。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op": map[string]any{
					"type":        "string",
					"enum":        []string{"init", "complete", "replan"},
					"description": "操作类型：init / complete / replan",
				},
				"goal":          map[string]any{"type": "string", "description": "init 必填：最终目标"},
				"done_criteria": map[string]any{"type": "string", "description": "init 可选：可量化的最终验收标准"},
				"constraints":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"steps": map[string]any{
					"type":        "array",
					"description": "init 或 replan 必填：计划步骤列表（含 id, action, rationale, checkpoint_criteria）",
				},
				"step_id":  map[string]any{"type": "string", "description": "complete 必填：完成的步骤 ID"},
				"evidence": map[string]any{"type": "string", "description": "complete 必填（若步骤有检查点）：可核验的完工证据"},
				"reason":   map[string]any{"type": "string", "description": "replan 必填：触发重规划的具体失败原因"},
			},
			"required": []string{"op"},
		},
	}
}

type updatePlanArgs struct {
	Op           string          `json:"op"`
	Goal         string          `json:"goal"`
	DoneCriteria string          `json:"done_criteria"`
	Constraints  []string        `json:"constraints"`
	Steps        []PlanStepInput `json:"steps"`
	StepID       string          `json:"step_id"`
	Evidence     string          `json:"evidence"`
	Reason       string          `json:"reason"`
}

func (t *UpdatePlanTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	// 优先使用请求级 ctx 注入的会话态 PlanManager；若未注入则回退到构造时绑定的默认实例（便于单测独立运行）。
	mgr := PlanManagerFromContext(ctx)
	if mgr == nil {
		mgr = t.mgr
	}
	if mgr == nil {
		return "", fmt.Errorf("未找到绑定到当前会话的 PlanManager")
	}

	var in updatePlanArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}

	var err error
	switch in.Op {
	case "init":
		err = mgr.InitPlan(in.Goal, in.DoneCriteria, in.Constraints, in.Steps)
	case "complete":
		err = mgr.CompleteStep(in.StepID, in.Evidence)
	case "replan":
		err = mgr.Replan(in.Reason, in.Steps)
	default:
		return "", fmt.Errorf("不支持的 op: %q（仅支持 init / complete / replan）", in.Op)
	}
	if err != nil {
		return "", err
	}

	// 将最新 <run_state> 返回为 Observation，自然刷新到消息末尾对抗 Lost in the Middle！
	return mgr.RenderState(), nil
}
