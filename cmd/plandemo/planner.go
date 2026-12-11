package main

import (
	"cmp"
	"fmt"
	"strings"
)

// Planner 只负责"想"，不负责"做"：输入 Goal，输出结构化 Plan。
// Replan 的输入比 Plan 多了两样东西：已完成步骤的结果 + 触发重规划的证据。
type Planner interface {
	Plan(g *Goal) *Plan
	Replan(g *Goal, old *Plan, reason string) *Plan
}

// ---------------- 真实系统里发给 LLM 的 Prompt（demo 中仅渲染展示，-v 打印） ----------------

const planPrompt = `你是 ERP 运维排障规划器。只输出 JSON，不要执行任何操作。
## Goal
%s
## 成功标准（逐条可检验）
%s
## 约束
%s
## 已知事实（来自意图识别槽位，不得臆造）
%s
## 可用工具
query_error_log, query_order_sync, query_inventory, lookup_owner, notify
## 输出 schema
{"steps":[{"id":1,"desc":"...","why":"选择这条路径的理由","tools":["..."],
  "assumes":{"key":"value"},"checkpoint":"可检验的完成标准","max_retry":1}]}
要求：信息不足先安排"取证"步骤；每步必须写 assumes，便于运行时发现假设被推翻。`

const replanPrompt = `你是规划器，原计划执行中出现偏差，请【只重排剩余步骤】。
## Goal（不变）
%s
## 已完成步骤（不得重复执行，结果可直接引用）
%s
## 当前已知事实
%s
## 触发重规划的证据
%s
## 原计划剩余步骤（已作废，仅供参考）
%s
输出同 schema 的 JSON，id 从 %d 开始。`

// ---------------- Scripted 实现：用确定性逻辑替身 LLM，便于本地 go run 观察流程 ----------------

type ScriptedPlanner struct{ Verbose bool }

func (p *ScriptedPlanner) Plan(g *Goal) *Plan {
	p.show("PLAN PROMPT", fmt.Sprintf(planPrompt, g.Objective,
		bullet(g.Success), bullet(g.Constraints), kv(g.Facts)))

	// LLM 的"第一直觉"：同步报错 => 大概率是订单服务的问题。注意 assumes 把这个直觉显式化了。
	return &Plan{Version: 1, Steps: []*Step{
		{ID: 1, Desc: "查询错误日志，定位报错源服务", Why: "先取证再下结论",
			Tools: []string{"query_error_log"}, Checkpoint: "拿到 source_svc 字段及日志原文", MaxRetry: 1},
		{ID: 2, Desc: "检查订单同步任务状态", Why: "同步报错通常源自 order-svc",
			Tools: []string{"query_order_sync"}, Assumes: map[string]string{"source_svc": "order-svc"},
			Checkpoint: "拿到同步任务失败原因", MaxRetry: 1},
		{ID: 3, Desc: "通知 order-svc 负责人", Why: "闭环",
			Tools: []string{"lookup_owner", "notify"}, Assumes: map[string]string{"source_svc": "order-svc"},
			Checkpoint: "通知发送成功且有消息 ID", MaxRetry: 1},
	}}
}

func (p *ScriptedPlanner) Replan(g *Goal, old *Plan, reason string) *Plan {
	done := old.Done()
	var remain []*Step
	for _, s := range old.Steps {
		if s.Status != StepDone {
			remain = append(remain, s)
		}
	}
	p.show("REPLAN PROMPT", fmt.Sprintf(replanPrompt, g.Objective,
		stepsText(done), kv(g.Facts), reason, stepsText(remain), len(done)+1))

	// 关键：已完成步骤原样保留（不重跑、不丢结果），只替换剩余部分。
	next := &Plan{Version: old.Version + 1, Steps: append([]*Step{}, done...)}
	svc := g.Facts["source_svc"]
	next.Steps = append(next.Steps,
		&Step{ID: len(done) + 1, Desc: "检查 " + svc + " 健康度与慢请求", Why: "日志证据指向 " + svc,
			Tools: []string{"query_inventory"}, Assumes: map[string]string{"source_svc": svc},
			Checkpoint: "拿到根因（指标或慢 SQL）", MaxRetry: 2},
		&Step{ID: len(done) + 2, Desc: "通知 " + svc + " 负责人并附根因", Why: "闭环",
			Tools: []string{"lookup_owner", "notify"}, Assumes: map[string]string{"source_svc": svc},
			Checkpoint: "通知发送成功且有消息 ID", MaxRetry: 1},
	)
	return next
}

func (p *ScriptedPlanner) show(title, prompt string) {
	if p.Verbose {
		fmt.Printf("\n┌── %s ──\n%s\n└──\n", title, prompt)
	}
}

// ---------------- helpers ----------------

func bullet(xs []string) string { return "- " + strings.Join(xs, "\n- ") }

func kv(m map[string]string) string {
	var b strings.Builder
	for k, v := range m {
		fmt.Fprintf(&b, "- %s = %s\n", k, v)
	}
	return b.String()
}

func stepsText(ss []*Step) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "%d. %s [%s] %s\n", s.ID, s.Desc, cmp.Or(s.Status, StepPending), s.Result)
	}
	return b.String()
}
