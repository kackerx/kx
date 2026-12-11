package main

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// ============================================================
// Orchestrator = 外层循环（Plan-Execute-Check-Correct）。
// 它是一段【确定性代码】，不是 LLM。LLM 只在 Planner 和 Executor 里被调用。
// 类比：Temporal 的 Workflow（确定性编排）+ Activity（不确定的执行单元）。
// ============================================================

type Human func(question string) string

type Orchestrator struct {
	planner   Planner
	exec      *Executor
	human     Human
	maxReplan int // 防止 replan 震荡（A->B->A->B）
	maxTicks  int // 外层循环守卫
}

func (o *Orchestrator) Run(g *Goal) (string, error) {
	plan := o.planner.Plan(g)
	printPlan(plan)
	replans := 0

	for range o.maxTicks {
		s := plan.Next()
		if s == nil {
			return o.finish(g, plan)
		}
		s.Attempts++
		fmt.Printf("\n▶ [plan v%d] Step %d (attempt %d): %s\n", plan.Version, s.ID, s.Attempts, s.Desc)

		out := o.exec.Run(g, s)

		// 两级校验：先问"这一步做对了吗"(Checkpoint)，再问"整个计划还成立吗"(Drift)
		v := checkStep(s, out)
		if v.Kind == Pass {
			commit(g, s, out) // 先落账：已完成的步骤和事实无论后面是否 replan 都要保留
			v = checkDrift(g, plan)
		}
		fmt.Printf("  ⚖️  Verdict: %s  %s\n", v.Kind, v.Reason)

		switch v.Kind {
		case Pass, Retry: // Retry：什么都不做，下一轮 Next() 还是同一步
		case Clarify:
			// 真实系统：持久化 plan → 把问题回给用户 → 结束本轮；
			// 用户下一轮输入经 Ingress L0 状态锁回到这里，从断点恢复。demo 里同步模拟。
			ans := o.human(out.Reason)
			fmt.Printf("  🙋 Human: %s = %s\n", out.NeedKey, ans)
			g.Facts[out.NeedKey] = ans
			s.Attempts = 0 // 新信息到来，重置该步重试预算
		case Replan:
			if replans >= o.maxReplan {
				return "", fmt.Errorf("abort: replan budget exhausted, last reason: %s", v.Reason)
			}
			replans++
			plan = o.planner.Replan(g, plan, v.Reason)
			printPlan(plan)
		case Abort:
			return "", errors.New(v.Reason)
		}
	}
	return "", fmt.Errorf("abort: outer loop exceeded %d ticks", o.maxTicks)
}

// checkStep：Step 级 Checkpoint —— "这一步交差了吗？证据呢？"
func checkStep(s *Step, out StepOutcome) Verdict {
	canRetry := s.Attempts <= s.MaxRetry
	switch {
	case out.Status == "need_human":
		return Verdict{Clarify, out.Reason}
	case out.Status == "failed" && canRetry && strings.HasPrefix(out.Reason, "transient"):
		return Verdict{Retry, out.Reason}
	case out.Status == "failed":
		// 非瞬时错误 or 重试耗尽：这条路走不通，换路
		return Verdict{Replan, fmt.Sprintf("step %d failed: %s", s.ID, out.Reason)}
	case out.Evidence == "" && canRetry:
		return Verdict{Retry, "checkpoint 未提供证据: " + s.Checkpoint}
	case out.Evidence == "":
		return Verdict{Replan, fmt.Sprintf("step %d 反复无法满足 checkpoint: %s", s.ID, s.Checkpoint)}
	}
	return Verdict{Pass, "checkpoint ok: " + s.Checkpoint}
}

// checkDrift：Plan 级校验 —— 新事实是否推翻了剩余步骤的前提假设？
// 这是 Replan 最核心、最便宜的触发器：不需要每步都让 LLM 重想一遍。
func checkDrift(g *Goal, p *Plan) Verdict {
	for _, s := range p.Steps {
		if s.Status == StepDone {
			continue
		}
		for k, want := range s.Assumes {
			if got, ok := g.Facts[k]; ok && got != want {
				return Verdict{Replan, fmt.Sprintf("step %d 假设 %s=%s，但事实是 %s=%s", s.ID, k, want, k, got)}
			}
		}
	}
	return Verdict{Pass, "checkpoint ok，剩余步骤假设仍成立"}
}

func commit(g *Goal, s *Step, out StepOutcome) {
	s.Status = StepDone
	s.Result = out.Evidence
	maps.Copy(g.Facts, out.Facts)
}

// finish：终局校验 —— 计划走完 ≠ 目标达成。逐条成功标准找证据。
func (o *Orchestrator) finish(g *Goal, p *Plan) (string, error) {
	for _, key := range g.Proof {
		if g.Facts[key] == "" {
			return "", fmt.Errorf("plan finished but goal unmet: missing proof %q", key)
		}
	}
	return fmt.Sprintf("✅ 目标达成 (plan v%d)\n   根因: %s\n   通知: %s → %s",
		p.Version, g.Facts["root_cause"], g.Facts["owner"], g.Facts["msg_id"]), nil
}

func printPlan(p *Plan) {
	fmt.Printf("\n📋 Plan v%d\n", p.Version)
	for _, s := range p.Steps {
		mark := "☐"
		if s.Status == StepDone {
			mark = "☑"
		}
		fmt.Printf("   %s %d. %-28s tools=%v assumes=%v\n", mark, s.ID, s.Desc, s.Tools, s.Assumes)
	}
}
