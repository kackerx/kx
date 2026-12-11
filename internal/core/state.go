package core

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kackerx/kx/internal/tools"
)

// ──────────────────── 1. Goal & Plan State (G4C 框架) ────────────────────

type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepDone       StepStatus = "done"
	StepFailed     StepStatus = "failed"
	StepSkipped    StepStatus = "skipped"
)

// PlanStep 是 G4C 计划中的单个可执行里程碑：
// Choice(Action + Rationale) + Checkpoint(CheckpointCriteria + Evidence)。
type PlanStep struct {
	ID                 string     `json:"id"`
	Action             string     `json:"action"`
	Rationale          string     `json:"rationale,omitempty"`           // Choice: 为什么选这条路径
	CheckpointCriteria string     `json:"checkpoint_criteria,omitempty"` // Checkpoint: 客观可验收标准
	Status             StepStatus `json:"status"`
	Evidence           string     `json:"evidence,omitempty"`            // 完工/验收证据（防模型口头说“完成了”）
}

// PlanState 承载 G4C 结构化计划与 Re-plan 硬熔断计数。
type PlanState struct {
	Goal        string     `json:"goal"`
	DoneCriteria string    `json:"done_criteria,omitempty"` // Goal: 可量化的最终验收标准
	Constraints []string   `json:"constraints,omitempty"`   // Context: 不可破坏的业务硬红线
	Steps       []PlanStep `json:"steps"`
	ReplanCount int        `json:"replan_count"`
	MaxReplans  int        `json:"max_replans"`
}

// ──────────────────── 2. Fact State (世界认知 5 桶) ────────────────────

type FactStatus string

const (
	FactConfirmed    FactStatus = "confirmed"     // 经工具/DB 证据核实的事实
	FactUserApproved FactStatus = "user_approved" // 用户显式认可/指定的事实
	FactUnverified   FactStatus = "unverified"    // 尚未验证的推测（严禁直接当真做写操作！）
	FactRejected     FactStatus = "rejected"      // 已被证伪/否定的路径或结论（防重踩旧坑）
	FactMissing      FactStatus = "missing"       // 当前明确缺失待补齐的信息
)

type Fact struct {
	Key       string     `json:"key"`
	Value     string     `json:"value"`
	Status    FactStatus `json:"status"`
	Evidence  string     `json:"evidence,omitempty"` // 证据来源（如 tool_call_id / doc#5 / user_turn_2）
	UpdatedAt time.Time  `json:"updated_at"`
}

// ──────────────────── 3. Action & Observation State (执行审计态) ────────────────────

// ActionRecord 持久化记录每次工具调用的元信息与归一化观察结果（区别于塞给 LLM 的原始长日志）。
type ActionRecord struct {
	StepIndex  int           `json:"step_index"`
	ToolCallID string        `json:"tool_call_id"`
	ToolName   string        `json:"tool_name"`
	Args       string        `json:"args"`
	Success    bool          `json:"success"`
	Retryable  bool          `json:"retryable"`
	Duration   time.Duration `json:"duration"`
	Summary    string        `json:"summary"` // Observation 归一化提炼结论（如“查得订单未发货，金额50元”）
	Timestamp  time.Time     `json:"timestamp"`
}

// ──────────────────── 4. RunState 聚合根（受控 TAO 状态机载体） ────────────────────

// RunState 聚合一次 Agent 任务执行的全部结构化状态（对标 LangGraph Typed State / 服务端 PG JSONB 状态表）。
// 生产中每个 Step 结束将其 JSON 序列化落盘，即可同时支撑：
//  1. 崩溃断点恢复（Checkpointing）
//  2. 上下文压缩后的确定性状态重注入（M2 硬保险，绝不丢精确事实与已完成写操作）
//  3. 外层 TAO 审查（Outer Loop 对照 Goal/Plan/Facts 判定是否偏航或 Re-plan）
type RunState struct {
	mu      sync.RWMutex
	Plan    *PlanState       `json:"plan,omitempty"`
	Facts   map[string]Fact  `json:"facts"`
	Actions []ActionRecord   `json:"actions"`
}

func NewRunState(maxReplans int) *RunState {
	if maxReplans <= 0 {
		maxReplans = 3
	}
	return &RunState{
		Plan:  &PlanState{MaxReplans: maxReplans},
		Facts: make(map[string]Fact),
	}
}

// InitPlan 初始化 G4C 计划（首次规划）。
func (s *RunState) InitPlan(goal, doneCriteria string, constraints []string, steps []PlanStep) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(goal) == "" || len(steps) == 0 {
		return fmt.Errorf("plan 必须包含明确的 goal 和至少 1 个 step")
	}
	for i := range steps {
		if steps[i].Status == "" {
			steps[i].Status = StepPending
		}
	}
	maxR := 3
	if s.Plan != nil && s.Plan.MaxReplans > 0 {
		maxR = s.Plan.MaxReplans
	}
	s.Plan = &PlanState{
		Goal:         goal,
		DoneCriteria: doneCriteria,
		Constraints:  append([]string(nil), constraints...),
		Steps:        steps,
		ReplanCount:  0,
		MaxReplans:   maxR,
	}
	return nil
}

// CompleteStep 完成指定步骤并强制记录 Checkpoint Evidence（防模型未验证就虚报完工）。
func (s *RunState) CompleteStep(stepID, evidence string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.Plan == nil {
		return fmt.Errorf("当前尚未初始化 plan")
	}
	for i := range s.Plan.Steps {
		if s.Plan.Steps[i].ID == stepID {
			if s.Plan.Steps[i].CheckpointCriteria != "" && strings.TrimSpace(evidence) == "" {
				return fmt.Errorf("步骤 %s 定义了检查点标准(%s)，完成时必须提供 evidence 证据", stepID, s.Plan.Steps[i].CheckpointCriteria)
			}
			s.Plan.Steps[i].Status = StepDone
			s.Plan.Steps[i].Evidence = strings.TrimSpace(evidence)
			return nil
		}
	}
	return fmt.Errorf("未找到步骤 %s", stepID)
}

// Replan 动态重规划（Correction 核心护栏）：
//  1. 强制校验 ReplanCount < MaxReplans，防无限重规划烧光预算；
//  2. 物理保护所有已完成的 StepDone 步骤（绝不允许模型重写/删除已执行过的不可逆历史！）；
//  3. 仅用 newRemainingSteps 替换尚未完成的剩余步骤，并将重规划原因记录进 FactState(rejected) 防重踩旧坑。
func (s *RunState) Replan(reason string, newRemainingSteps []PlanStep) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.Plan == nil || len(s.Plan.Steps) == 0 {
		return fmt.Errorf("尚未初始化 plan，无法 replan")
	}
	if s.Plan.ReplanCount >= s.Plan.MaxReplans {
		return fmt.Errorf("已达到最大重规划上限(%d次)，触发熔断：请停止尝试并转交人工处理", s.Plan.MaxReplans)
	}
	if strings.TrimSpace(reason) == "" || len(newRemainingSteps) == 0 {
		return fmt.Errorf("replan 必须说明失败原因 reason 并提供新的剩余步骤")
	}

	// 仅保留所有已完成步骤，杜绝篡改历史！
	var preserved []PlanStep
	for _, st := range s.Plan.Steps {
		if st.Status == StepDone {
			preserved = append(preserved, st)
		}
	}
	for i := range newRemainingSteps {
		if newRemainingSteps[i].Status == "" {
			newRemainingSteps[i].Status = StepPending
		}
	}

	s.Plan.Steps = append(preserved, newRemainingSteps...)
	s.Plan.ReplanCount++

	// 自动将重规划教训沉淀为一条 rejected 事实，防止后续步骤再走回老路！
	factKey := fmt.Sprintf("replan_%d_lesson", s.Plan.ReplanCount)
	s.Facts[factKey] = Fact{
		Key:       factKey,
		Value:     reason,
		Status:    FactRejected,
		Evidence:  "outer_loop_replan",
		UpdatedAt: time.Now(),
	}
	return nil
}

// UpsertFact 更新世界认知态（如将 unverified 推测核实为 confirmed，或标为 rejected）。
func (s *RunState) UpsertFact(key, value string, status FactStatus, evidence string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.Facts[key] = Fact{
		Key:       key,
		Value:     value,
		Status:    status,
		Evidence:  evidence,
		UpdatedAt: time.Now(),
	}
}

// RecordAction 追加一条工具执行审计记录（含归一化 Observation 摘要）。
func (s *RunState) RecordAction(rec ActionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now()
	}
	s.Actions = append(s.Actions, rec)
}

// RenderContextBlock 将 RunState 渲染为高信噪比、低噪音的结构化文本块，
// 供每轮末尾刷新注意力（对抗 Lost in the Middle）或 Compaction 后确定性重新注入（M2 硬保险）。
func (s *RunState) RenderContextBlock() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var b strings.Builder
	b.WriteString("<run_state>\n")

	if s.Plan != nil && s.Plan.Goal != "" {
		fmt.Fprintf(&b, "## Goal: %s\n", s.Plan.Goal)
		if s.Plan.DoneCriteria != "" {
			fmt.Fprintf(&b, "- 验收标准: %s\n", s.Plan.DoneCriteria)
		}
		if len(s.Plan.Constraints) > 0 {
			fmt.Fprintf(&b, "- 硬约束: %s\n", strings.Join(s.Plan.Constraints, " | "))
		}
		fmt.Fprintf(&b, "## Plan Steps (replans: %d/%d)\n", s.Plan.ReplanCount, s.Plan.MaxReplans)
		for _, st := range s.Plan.Steps {
			line := fmt.Sprintf("- [%s] %s: %s", st.Status, st.ID, st.Action)
			if st.Evidence != "" {
				line += fmt.Sprintf(" (evidence: %s)", st.Evidence)
			}
			b.WriteString(line + "\n")
		}
	}

	if len(s.Facts) > 0 {
		b.WriteString("## Fact State\n")
		keys := make([]string, 0, len(s.Facts))
		for k := range s.Facts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, status := range []FactStatus{FactConfirmed, FactUserApproved, FactMissing, FactRejected, FactUnverified} {
			for _, k := range keys {
				f := s.Facts[k]
				if f.Status == status {
					fmt.Fprintf(&b, "- [%s] %s = %s (src: %s)\n", f.Status, f.Key, f.Value, f.Evidence)
				}
			}
		}
	}

	b.WriteString("</run_state>")
	return b.String()
}

// HasState 判断当前会话是否已产生结构化计划或已核实事实（用于决定 Compaction 后是否需要重注状态块）。
func (s *RunState) HasState() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return (s.Plan != nil && s.Plan.Goal != "") || len(s.Facts) > 0
}

// PendingSteps 返回计划中尚未完工（pending / in_progress）的步骤，供外层循环完工护栏检查。
func (s *RunState) PendingSteps() []PlanStep {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.Plan == nil || len(s.Plan.Steps) == 0 {
		return nil
	}
	var pending []PlanStep
	for _, st := range s.Plan.Steps {
		if st.Status == StepPending || st.Status == StepInProgress {
			pending = append(pending, st)
		}
	}
	return pending
}

// IsCircuitBroken 判断重规划次数是否已达上限（熔断后允许模型直接退出并转人工，不再被完工护栏强行拉回）。
func (s *RunState) IsCircuitBroken() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Plan != nil && s.Plan.MaxReplans > 0 && s.Plan.ReplanCount >= s.Plan.MaxReplans
}

// ActionsSnapshot 返回执行审计记录的并发安全拷贝。
func (s *RunState) ActionsSnapshot() []ActionRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := make([]ActionRecord, len(s.Actions))
	copy(cp, s.Actions)
	return cp
}

// runStatePlanAdapter 将 core.RunState 适配为 tools.PlanManager 接口（依赖倒置桥梁）。
type runStatePlanAdapter struct {
	state *RunState
}

func (a *runStatePlanAdapter) InitPlan(goal, doneCriteria string, constraints []string, steps []tools.PlanStepInput) error {
	ps := make([]PlanStep, len(steps))
	for i, s := range steps {
		ps[i] = PlanStep{
			ID:                 s.ID,
			Action:             s.Action,
			Rationale:          s.Rationale,
			CheckpointCriteria: s.CheckpointCriteria,
			Status:             StepPending,
		}
	}
	return a.state.InitPlan(goal, doneCriteria, constraints, ps)
}

func (a *runStatePlanAdapter) CompleteStep(stepID, evidence string) error {
	return a.state.CompleteStep(stepID, evidence)
}

func (a *runStatePlanAdapter) Replan(reason string, newRemainingSteps []tools.PlanStepInput) error {
	ps := make([]PlanStep, len(newRemainingSteps))
	for i, s := range newRemainingSteps {
		ps[i] = PlanStep{
			ID:                 s.ID,
			Action:             s.Action,
			Rationale:          s.Rationale,
			CheckpointCriteria: s.CheckpointCriteria,
			Status:             StepPending,
		}
	}
	return a.state.Replan(reason, ps)
}

func (a *runStatePlanAdapter) RenderState() string {
	return a.state.RenderContextBlock()
}
