package main

// ============================================================
// 核心数据结构：Plan 不是"一段 LLM 生成的文字"，而是一份【可被程序读写的状态】。
// 这是 Plan-and-Execute 能落地的前提 —— 能持久化、能断点续跑、能被 Checker 校验、能被 Replan 局部修改。
// ============================================================

// Goal = G4C 里的 Goal + Context。它由【意图识别的输出】编译而来，而不是让 Planner 自己去猜。
type Goal struct {
	Intent      string            // 来自 Ingress 的意图
	Objective   string            // 要去哪
	Success     []string          // 成功标准（必须可检验，不能是"排查清楚"这种形容词）
	Constraints []string          // 约束（权限、禁止操作、SLA）
	Facts       map[string]string // 已知事实：Ingress 的槽位 + 执行过程中沉淀的 observation + 用户澄清
	Proof       []string          // 每条成功标准对应必须产出的事实字段，用于终局校验
}

type StepStatus string

const (
	StepPending StepStatus = "pending"
	StepDone    StepStatus = "done"
)

// Step = G4C 里的 Choice + Checkpoint。
type Step struct {
	ID         int
	Desc       string            // 这一步做什么（给 Executor 的子目标）
	Why        string            // Choice：为什么选这条路 —— 出错时做根因定位用
	Tools      []string          // 本步可见的工具子集（缩小 ReAct 的动作空间）
	Assumes    map[string]string // 本步建立在哪些假设上 —— 假设被 observation 推翻 => Replan
	Checkpoint string            // 怎么判断这一步走对了
	MaxRetry   int

	Status   StepStatus
	Attempts int
	Result   string
}

type Plan struct {
	Version int
	Steps   []*Step
}

// Next 返回第一个未完成步骤；nil 表示计划走完。
// (真实系统里 Steps 往往是 DAG，Next 返回"所有依赖已完成"的就绪集合，可并发执行)
func (p *Plan) Next() *Step {
	for _, s := range p.Steps {
		if s.Status != StepDone {
			return s
		}
	}
	return nil
}

func (p *Plan) Done() []*Step {
	var out []*Step
	for _, s := range p.Steps {
		if s.Status == StepDone {
			out = append(out, s)
		}
	}
	return out
}

// StepOutcome 是 Executor（内层 ReAct）交还给外层的【结构化】结果。
// 关键：不要让外层去解析自然语言，内层必须按 schema 交差。
type StepOutcome struct {
	Status   string            // ok | failed | need_human
	Facts    map[string]string // 本步新发现的事实（会合并进 Goal.Facts）
	Evidence string            // 证据（checkpoint 要求"结果+证据"）
	Reason   string            // 失败原因 / 需要人类补充什么
	NeedKey  string            // need_human 时，人类的回答写进 Goal.Facts 的哪个 key
}

// Verdict = G4C 里的 Correction 决策。
type VerdictKind string

const (
	Pass    VerdictKind = "PASS"
	Retry   VerdictKind = "RETRY"   // 瞬时故障：同一步再来一次
	Replan  VerdictKind = "REPLAN"  // 计划的前提被推翻：剩余步骤作废重排
	Clarify VerdictKind = "CLARIFY" // 缺信息：Human-in-the-loop
	Abort   VerdictKind = "ABORT"   // 不可挽回：止损并告知用户
)

type Verdict struct {
	Kind   VerdictKind
	Reason string
}
