package main

import (
	"flag"
	"fmt"

	"github.com/kackerx/kx/internal/ingress"
)

// ============================================================
// 全链路：Ingress(意图识别) → 模式选择 → Goal 编译 → Plan → [Step → ReAct → Check → Correct]* → 终局校验
//
//   go run ./cmd/plandemo        # 看执行轨迹
//   go run ./cmd/plandemo -v     # 额外打印 Planner / Replanner 的 prompt
// ============================================================

type Mode string

const (
	ModeDirect Mode = "direct"           // 槽位齐全的刚性表单：直接调函数，0 次 LLM
	ModeReAct  Mode = "react"            // 短、探索型：单个 ReAct 循环即可
	ModePlan   Mode = "plan_and_execute" // 长、多步、有副作用：先规划后执行
)

// IntentProfile：意图 → 执行模式 + Goal 模板。
// 这张表就是"意图识别"和"Plan"之间的桥：意图识别回答"是哪类任务"，这张表回答"这类任务怎么干、干成什么样算完"。
type IntentProfile struct {
	Mode        Mode
	Objective   string
	Success     []string
	Constraints []string
	Proof       []string
}

var profiles = map[string]IntentProfile{
	"create_task": {Mode: ModeDirect},
	"kb_qa":       {Mode: ModeReAct},
	"erp_troubleshoot": {
		Mode:        ModePlan,
		Objective:   "定位 ERP 报错根因并通知真正的责任方",
		Success:     []string{"给出有日志/指标证据的根因", "通知送达责任服务负责人并拿到消息 ID"},
		Constraints: []string{"只读排查，禁止修改生产数据", "不得通知与根因无关的团队"},
		Proof:       []string{"root_cause", "msg_id"},
	},
}

// compileGoal：把 Ingress 的结构化输出编译成 Planner 的输入。槽位直接成为"已知事实"，Planner 不得臆造。
func compileGoal(dec *ingress.RouteDecision, p IntentProfile) *Goal {
	facts := map[string]string{"query": dec.NormalizedQuery}
	for k, v := range dec.Slots {
		facts[k] = fmt.Sprint(v)
	}
	return &Goal{Intent: dec.Intent, Objective: p.Objective, Success: p.Success,
		Constraints: p.Constraints, Proof: p.Proof, Facts: facts}
}

func main() {
	verbose := flag.Bool("v", false, "print planner/replanner prompts")
	flag.Parse()

	// ① 假设这些是 internal/ingress 四级瀑布路由的输出（澄清/拒识/闲聊已在 Dispatcher 里短路掉了）
	decisions := []*ingress.RouteDecision{
		{Intent: "create_task", Layer: "L3_llm", Confidence: 0.95, NormalizedQuery: "给张三建个周五截止的任务",
			Slots: map[string]any{"assignee": "张三", "ddl": "2026-12-11", "title": "周报", "priority": "P2"}},
		{Intent: "kb_qa", Layer: "L2_semantic", Confidence: 0.88, NormalizedQuery: "报销差旅住宿上限是多少"},
		{Intent: "erp_troubleshoot", Layer: "L1_rule", Confidence: 1, NormalizedQuery: "订单同步报错 E-1024，排查并通知负责人",
			Slots: map[string]any{"error_code": "E-1024"}},
	}

	for _, dec := range decisions {
		p := profiles[dec.Intent]
		fmt.Printf("\n══════ 🚪 Ingress: intent=%s layer=%s slots=%v → mode=%s\n", dec.Intent, dec.Layer, dec.Slots, p.Mode)
		switch p.Mode {
		case ModeDirect:
			fmt.Println("   → DirectHandler 直接落单（不进 LLM），见 internal/ingress/dispatcher.go 分支 4")
		case ModeReAct:
			fmt.Println("   → 单 ReAct 循环（core.Run + 意图专属工具子集），见 dispatcher.go 分支 5")
		case ModePlan:
			runPlan(dec, p, *verbose)
		}
	}
}

func runPlan(dec *ingress.RouteDecision, p IntentProfile, verbose bool) {
	g := compileGoal(dec, p)
	o := &Orchestrator{
		planner:   &ScriptedPlanner{Verbose: verbose},
		exec:      &Executor{tools: fakeTools(), brain: ScriptedBrain{}, maxTurns: 4},
		human:     func(q string) string { fmt.Printf("  ❓ Ask human: %s\n", q); return "@zhangsan" },
		maxReplan: 2,
		maxTicks:  20,
	}
	report, err := o.Run(g)
	if err != nil {
		fmt.Println("\n❌", err)
		return
	}
	fmt.Println("\n" + report)
}
