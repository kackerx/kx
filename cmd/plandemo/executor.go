package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ============================================================
// Executor = 内层 ReAct。它只看到【一个 Step】：子目标 + 该步工具子集 + 已知事实。
// 看不到整个计划的后续步骤，也不负责决定"计划要不要改" —— 那是外层的事。
// 这就是 Plan 和 ReAct 的分工：Plan 管"走哪条路"，ReAct 管"这一段路怎么走"。
// ============================================================

type Tool func(args map[string]string) (string, error)

type Observation struct {
	Tool   string
	Output string
	Err    error
}

// Action 是 LLM 每一轮的输出：要么调工具，要么交差（Final）。
type Action struct {
	Thought string
	Tool    string
	Args    map[string]string
	Final   *StepOutcome
}

// Brain 是 LLM 的抽象。真实实现 = 拼 prompt(step + facts + scratchpad) 调 provider.Generate(tools=s.Tools)。
type Brain interface {
	Next(g *Goal, s *Step, scratch []Observation) Action
}

type Executor struct {
	tools    map[string]Tool
	brain    Brain
	maxTurns int // 内层循环守卫：一个 step 最多几轮 TAO
}

func (e *Executor) Run(g *Goal, s *Step) StepOutcome {
	var scratch []Observation // 注意：scratchpad 是 step 级的，step 结束即丢弃，只把结构化结果交给外层
	for range e.maxTurns {
		a := e.brain.Next(g, s, scratch)
		fmt.Printf("     💭 Thought: %s\n", a.Thought)
		if a.Final != nil {
			return *a.Final
		}
		// 权限边界：Planner 给这一步划定的工具子集之外的调用一律拒绝
		if !slices.Contains(s.Tools, a.Tool) {
			scratch = append(scratch, Observation{Tool: a.Tool, Err: fmt.Errorf("tool %q not allowed in this step", a.Tool)})
			continue
		}
		out, err := e.tools[a.Tool](a.Args)
		fmt.Printf("     🔧 Action: %s(%v)\n     👀 Observe: %s\n", a.Tool, a.Args, obsText(out, err))
		scratch = append(scratch, Observation{Tool: a.Tool, Output: out, Err: err})
	}
	return StepOutcome{Status: "failed", Reason: "inner ReAct exceeded max turns"}
}

func obsText(out string, err error) string {
	if err != nil {
		return "ERROR " + err.Error()
	}
	if out == "" {
		return "(空)"
	}
	return out
}

// ---------------- 假工具：模拟真实世界的"意外" ----------------

func fakeTools() map[string]Tool {
	inventoryCalls := 0
	return map[string]Tool{
		"query_error_log": func(a map[string]string) (string, error) {
			// 意外 1：报错表面在订单同步，真正源头是库存服务 => 推翻计划假设
			return "source_svc=inventory-svc | 扣减库存超时 sku=A100，order-svc 仅透传上游错误", nil
		},
		"query_order_sync": func(a map[string]string) (string, error) {
			return "sync job healthy", nil
		},
		"query_inventory": func(a map[string]string) (string, error) {
			inventoryCalls++
			if inventoryCalls == 1 { // 意外 2：瞬时故障 => Step 级 Retry
				return "", errors.New("transient: monitoring api timeout")
			}
			return "root_cause=stock 表 UPDATE 缺少 idx_sku 索引，p99=4.8s", nil
		},
		"lookup_owner": func(a map[string]string) (string, error) {
			return "", nil // 意外 3：负责人未配置 => Clarify（Human-in-the-loop）
		},
		"notify": func(a map[string]string) (string, error) {
			return "msg_id=MSG-7781", nil
		},
	}
}

// ---------------- 假 LLM：按 step 的工具集给出确定性决策 ----------------

type ScriptedBrain struct{}

func (ScriptedBrain) Next(g *Goal, s *Step, scratch []Observation) Action {
	var last *Observation
	if len(scratch) > 0 {
		last = &scratch[len(scratch)-1]
	}
	switch s.Tools[0] {
	case "query_error_log":
		if last == nil {
			return Action{Thought: "先查日志取证", Tool: "query_error_log", Args: map[string]string{"code": g.Facts["error_code"]}}
		}
		svc := field(last.Output, "source_svc")
		return Action{Thought: "日志显示源服务是 " + svc, Final: &StepOutcome{
			Status: "ok", Facts: map[string]string{"source_svc": svc}, Evidence: last.Output}}

	case "query_order_sync":
		if last == nil {
			return Action{Thought: "查同步任务", Tool: "query_order_sync", Args: nil}
		}
		return Action{Thought: "同步任务状态已获取", Final: &StepOutcome{Status: "ok", Evidence: last.Output}}

	case "query_inventory":
		if last == nil {
			return Action{Thought: "查库存服务指标与慢 SQL", Tool: "query_inventory", Args: map[string]string{"svc": g.Facts["source_svc"]}}
		}
		if last.Err != nil { // 真实 LLM 也可能在内层自己重试；这里交给外层，演示 Step 级 Retry
			return Action{Thought: "监控接口超时，交还外层", Final: &StepOutcome{Status: "failed", Reason: last.Err.Error()}}
		}
		return Action{Thought: "找到根因", Final: &StepOutcome{
			Status: "ok", Facts: map[string]string{"root_cause": field(last.Output, "root_cause")}, Evidence: last.Output}}

	default: // lookup_owner + notify：一个 step 内多轮 TAO
		owner := g.Facts["owner"]
		if owner == "" && last == nil {
			return Action{Thought: "先查负责人", Tool: "lookup_owner", Args: map[string]string{"svc": g.Facts["source_svc"]}}
		}
		if owner == "" {
			return Action{Thought: "负责人未配置，不能瞎发，请人类指定", Final: &StepOutcome{
				Status: "need_human", NeedKey: "owner", Reason: g.Facts["source_svc"] + " 未配置负责人，请指定通知对象"}}
		}
		if last == nil || last.Tool != "notify" {
			return Action{Thought: "已知负责人 " + owner + "，发送通知", Tool: "notify",
				Args: map[string]string{"to": owner, "body": g.Facts["root_cause"]}}
		}
		return Action{Thought: "通知已送达", Final: &StepOutcome{
			Status: "ok", Facts: map[string]string{"msg_id": field(last.Output, "msg_id")}, Evidence: last.Output}}
	}
}

// field 从 "k=v | ..." 里抠出 v（模拟 LLM 从 observation 中抽取结构化事实）
func field(s, key string) string {
	for _, part := range strings.Split(s, "|") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && k == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
