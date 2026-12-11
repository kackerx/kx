package ingress

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

// fakeEmbedder 用简单的词袋 3 维向量模拟 Semantic Router（零外网依赖、100% 确定性）。
type fakeEmbedder struct{}

func (fakeEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := []float32{0.01, 0.01, 0.01}
		if strings.Contains(t, "你好") || strings.Contains(t, "谢谢") || strings.Contains(t, "在吗") {
			v = []float32{1, 0, 0}
		} else if strings.Contains(t, "报销") || strings.Contains(t, "出差") {
			v = []float32{0, 1, 0}
		} else if strings.Contains(t, "报错") || strings.Contains(t, "故障") {
			v = []float32{0, 0, 1}
		}
		out[i] = v
	}
	return out, nil
}

type scriptedLLM struct {
	replies   []string
	callCount int
}

func (s *scriptedLLM) Generate(ctx context.Context, msgs schema.Messages, tools []schema.ToolDefinition) (*schema.Message, error) {
	idx := s.callCount
	s.callCount++
	if idx >= len(s.replies) {
		idx = len(s.replies) - 1
	}
	return &schema.Message{Role: schema.RoleAssistant, Content: s.replies[idx]}, nil
}

func newDemoRouter(t *testing.T, llm *scriptedLLM) *IntentRouter {
	t.Helper()
	routes := []RouteConfig{
		{
			Name:        IntentChitchat,
			Description: "日常闲聊、问候、感谢",
			Utterances:  []string{"你好", "在吗", "谢谢啦"},
			BypassAgent: true,
		},
		{
			Name:          "erp_troubleshoot",
			Description:   "ERP 系统报错排查",
			Patterns:      []*regexp.Regexp{regexp.MustCompile(`(?P<error_code>E-\d{4})`)},
			Utterances:    []string{"ERP 报错怎么办", "系统故障排查"},
			RequiredSlots: []string{"error_code"},
		},
		{
			Name:          "travel_reimburse",
			Description:   "差旅与住宿费用报销",
			Utterances:    []string{"帮我办差旅报销", "出差补贴怎么报"},
			RequiredSlots: []string{"city", "amount"},
		},
		{
			Name:          "create_task",
			Description:   "在企业任务系统创建任务单",
			Utterances:    []string{"帮我建一个工单", "创建一个任务给同事", "提一张任务单"},
			RequiredSlots: []string{"assignee_email", "department", "project", "ddl"},
		},
	}
	glossary := Glossary{
		"E9042": "E-9042",
		"OA报销":  "差旅报销",
		"工单":    "任务单",
	}
	matcher, err := NewSemanticMatcher(context.Background(), fakeEmbedder{}, routes, 0.85)
	if err != nil {
		t.Fatal(err)
	}
	return NewIntentRouter(routes, glossary, matcher, llm)
}

func TestIntentRouter_FourTierCascade(t *testing.T) {
	ctx := context.Background()

	t.Run("L1_Rule_ZeroLLMCost_WithGlossaryAndRegexSlot", func(t *testing.T) {
		llm := &scriptedLLM{}
		router := newDemoRouter(t, llm)

		// "E9042" 先经 Glossary 标准化成 "E-9042"，再被 L1 正则 0ms 命中并抽槽！
		dec, err := router.Route(ctx, &SessionRoutingState{}, "线上报了 E9042 怎么修")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if dec.Layer != "L1_rule" || dec.Intent != "erp_troubleshoot" || dec.Slots["error_code"] != "E-9042" {
			t.Fatalf("unexpected L1 decision: %+v", dec)
		}
		if llm.callCount != 0 {
			t.Fatalf("L1 hit must NOT invoke LLM, got callCount=%d", llm.callCount)
		}
	})

	t.Run("L2_Semantic_ChitchatBypass_ZeroLLMCost", func(t *testing.T) {
		llm := &scriptedLLM{}
		router := newDemoRouter(t, llm)

		dec, err := router.Route(ctx, &SessionRoutingState{}, "你好呀，谢谢你")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if dec.Layer != "L2_semantic" || dec.Intent != IntentChitchat || !dec.BypassAgent {
			t.Fatalf("expected L2 chitchat bypass, got: %+v", dec)
		}
		if llm.callCount != 0 {
			t.Fatalf("L2 chitchat bypass must NOT invoke LLM, got callCount=%d", llm.callCount)
		}
	})

	t.Run("L3_MissingSlot_LocksState_Then_L0_CompletesOnShortReply", func(t *testing.T) {
		llm := &scriptedLLM{
			replies: []string{
				// Turn 1 (L3): 识别出差旅报销，拿到 amount=1200，但缺少必填槽位 city -> 触发澄清并锁态
				`{"intent":"travel_reimburse","normalized_query":"申请 1200 元差旅报销","confidence":0.95,"slots":{"amount":1200},"missing_slots":["city"],"need_clarification":true,"clarification_question":"请问您本次出差的城市是哪里？"}`,
				// Turn 2 (L0): 用户只回了两个字“东京”，状态锁拦截并补全 city 槽位 -> 解锁放行！
				`{"slots":{"city":"东京"},"clarification_question":""}`,
			},
		}
		router := newDemoRouter(t, llm)
		state := &SessionRoutingState{}

		// Turn 1
		dec1, err := router.Route(ctx, state, "我要走个 OA报销，花了 1200 块")
		if err != nil {
			t.Fatalf("turn 1 err: %v", err)
		}
		if dec1.Layer != "L3_llm" || !dec1.NeedClarification || state.ActiveIntent != "travel_reimburse" {
			t.Fatalf("turn 1 expected L3 clarification + state lock, got dec=%+v state=%+v", dec1, state)
		}

		// Turn 2: 用户只回复极短的 “东京”，不会误判为 unclear 或闲聊！
		dec2, err := router.Route(ctx, state, "东京")
		if err != nil {
			t.Fatalf("turn 2 err: %v", err)
		}
		if dec2.Layer != "L0_state_lock" || dec2.NeedClarification || dec2.Intent != "travel_reimburse" {
			t.Fatalf("turn 2 expected L0 completion, got dec=%+v", dec2)
		}
		if dec2.Slots["city"] != "东京" || dec2.Slots["amount"] != float64(1200) {
			t.Fatalf("turn 2 expected merged slots {city:东京, amount:1200}, got: %+v", dec2.Slots)
		}
		if state.ActiveIntent != "" {
			t.Fatalf("expected state lock released after completion, still locked on %q", state.ActiveIntent)
		}
	})

	t.Run("L0_EscapeHatch_UnlocksAndReroutes", func(t *testing.T) {
		llm := &scriptedLLM{}
		router := newDemoRouter(t, llm)
		state := &SessionRoutingState{
			ActiveIntent:   "travel_reimburse",
			CollectedSlots: map[string]any{"amount": 1200},
		}

		// 用户说“算了不办了，先帮我看下 E-9042”，逃生舱解锁并立刻被 L1 接住！
		dec, err := router.Route(ctx, state, "算了不办了，先帮我看下 E-9042")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if state.ActiveIntent != "" {
			t.Fatalf("expected state unlocked on escape intent")
		}
		if dec.Layer != "L1_rule" || dec.Intent != "erp_troubleshoot" {
			t.Fatalf("expected reroute to L1 erp_troubleshoot, got: %+v", dec)
		}
	})

	t.Run("CreateTask_MultiTurnSlotFilling_Then_ExecTool", func(t *testing.T) {
		llm := &scriptedLLM{
			replies: []string{
				// Turn 1 (L3): 识别建工单，只拿到 ddl 与 title，缺 3 个必填槽位 -> 上锁澄清
				`{"intent":"create_task","normalized_query":"创建支付网关超时修复任务单，截止 2026-12-20","confidence":0.94,"slots":{"title":"支付网关超时修复","ddl":"2026-12-20"},"missing_slots":["assignee_email","department","project"],"need_clarification":true,"clarification_question":"创建任务还缺少负责人邮箱、部门和项目，请补充一下？"}`,
				// Turn 2 (L0): 用户一次补齐 3 个槽位 -> 解锁放行
				`{"slots":{"assignee_email":"assignee@example.com","department":"研发部","project":"Billing"},"clarification_question":""}`,
			},
		}
		router := newDemoRouter(t, llm)
		state := &SessionRoutingState{}

		// Turn 1
		dec1, err := router.Route(ctx, state, "帮我建个工单，2026-12-20 前做完支付网关超时修复")
		if err != nil {
			t.Fatalf("turn 1 err: %v", err)
		}
		if dec1.Intent != "create_task" || !dec1.NeedClarification || len(dec1.MissingSlots) != 3 {
			t.Fatalf("turn 1 expected 3 missing slots, got: %+v", dec1)
		}
		if state.ActiveIntent != "create_task" {
			t.Fatalf("expected state locked on create_task, got %q", state.ActiveIntent)
		}

		// Turn 2: 补全剩余 3 个必填槽位
		dec2, err := router.Route(ctx, state, "负责人 assignee@example.com，研发部，Billing 项目")
		if err != nil {
			t.Fatalf("turn 2 err: %v", err)
		}
		if dec2.Layer != "L0_state_lock" || dec2.NeedClarification || len(dec2.MissingSlots) != 0 {
			t.Fatalf("turn 2 expected ready to execute, got: %+v", dec2)
		}

		// 将 Ingress 收集齐的结构化 Slots 直接喂给 create_task 工具执行落单！
		taskTool := tools.NewCreateTaskTool()
		rawArgs, _ := json.Marshal(dec2.Slots)
		out, err := taskTool.Execute(ctx, rawArgs)
		if err != nil {
			t.Fatalf("create_task execute failed: %v", err)
		}
		if !strings.Contains(out, "TASK-1001") || !strings.Contains(out, "assignee@example.com") {
			t.Fatalf("unexpected create_task output: %s", out)
		}
		if len(taskTool.ListTasks()) != 1 {
			t.Fatalf("expected 1 persisted task, got %d", len(taskTool.ListTasks()))
		}
	})
}

type memSession struct {
	history schema.Messages
}

func (m *memSession) Append(msgs ...*schema.Message) { m.history = append(m.history, msgs...) }
func (m *memSession) GetHistory() schema.Messages    { return m.history }

type stubScopedAgent struct {
	calledIntent string
	calledSlots  map[string]any
}

func (s *stubScopedAgent) RunWithIntent(ctx context.Context, sess SessionStore, dec *RouteDecision) (string, error) {
	s.calledIntent = dec.Intent
	s.calledSlots = dec.Slots
	reply := "主 Agent 已按 " + dec.Intent + " 查完排查手册：" + FormatSlotsHint(dec)
	sess.Append(&schema.Message{Role: schema.RoleAssistant, Content: reply})
	return reply, nil
}

// TestDispatcher_AllDownstreamBranches 演示拿到 dec 后的完整 5 分支闭环，并验证 Session 短期记忆不断片！
func TestDispatcher_AllDownstreamBranches(t *testing.T) {
	ctx := context.Background()
	sess := &memSession{}
	state := &SessionRoutingState{}

	routerLLM := &scriptedLLM{
		replies: []string{
			// 建工单 Turn 1: 缺 3 个槽 -> 分支 2 澄清
			`{"intent":"create_task","normalized_query":"创建修复任务","confidence":0.95,"slots":{"title":"修复支付超时","ddl":"2026-12-20"},"missing_slots":["assignee_email","department","project"],"need_clarification":true,"clarification_question":"请补充负责人邮箱、部门和项目？"}`,
			// 建工单 Turn 2: L0 补齐 -> 分支 4 刚性直通调 create_task
			`{"slots":{"assignee_email":"assignee@example.com","department":"研发部","project":"Billing"}}`,
			// 超出边界 -> 分支 1 拒识
			`{"intent":"unsupported","normalized_query":"帮我买张彩票","confidence":0.99,"slots":{}}`,
		},
	}
	fastChitchatLLM := &scriptedLLM{
		replies: []string{"你好呀！刚忙完吗，有什么我可以帮你的？"},
	}

	router := newDemoRouter(t, routerLLM)
	taskTool := tools.NewCreateTaskTool()
	mainAgent := &stubScopedAgent{}

	disp := NewDispatcher(router, fastChitchatLLM, mainAgent, map[string]DirectHandler{
		"create_task": func(ctx context.Context, slots map[string]any) (string, error) {
			raw, _ := json.Marshal(slots)
			return taskTool.Execute(ctx, raw)
		},
	})

	// 1) 闲聊 -> 分支 3（L2 Bypass，走 fastLLM，不进主 Agent，但记进 Session！）
	r1, dec1, err := disp.HandleTurn(ctx, sess, state, "你好呀，谢谢你")
	if err != nil || dec1.Layer != "L2_semantic" || !dec1.BypassAgent || !strings.Contains(r1, "你好") {
		t.Fatalf("branch 3 chitchat failed: r=%q dec=%+v err=%v", r1, dec1, err)
	}

	// 2) 建工单缺槽 -> 分支 2（L3 澄清上锁，记进 Session！）
	r2, dec2, err := disp.HandleTurn(ctx, sess, state, "帮我建个工单，2026-12-20 修复支付超时")
	if err != nil || !dec2.NeedClarification || !strings.Contains(r2, "邮箱") {
		t.Fatalf("branch 2 clarify failed: r=%q dec=%+v err=%v", r2, dec2, err)
	}

	// 3) 补齐槽位 -> 分支 4（L0 解锁 -> 刚性直通 CreateTaskTool 生成 TASK-1001，零主 ReAct 成本！）
	r3, dec3, err := disp.HandleTurn(ctx, sess, state, "assignee@example.com，研发部，Billing")
	if err != nil || dec3.Layer != "L0_state_lock" || !strings.Contains(r3, "TASK-1001") {
		t.Fatalf("branch 4 direct exec failed: r=%q dec=%+v err=%v", r3, dec3, err)
	}

	// 4) 复杂排查 -> 分支 5（L1 规则命中 E-9042 -> 带缩小工具集交进主 ReAct Agent！）
	r4, dec4, err := disp.HandleTurn(ctx, sess, state, "线上报了 E9042 怎么修")
	if err != nil || dec4.Layer != "L1_rule" || mainAgent.calledIntent != "erp_troubleshoot" || !strings.Contains(r4, "E-9042") {
		t.Fatalf("branch 5 main agent failed: r=%q dec=%+v err=%v", r4, dec4, err)
	}

	// 5) 超出边界 -> 分支 1（L3 拒识，不进主 Agent！）
	r5, dec5, err := disp.HandleTurn(ctx, sess, state, "帮我买张双色球彩票")
	if err != nil || dec5.Intent != IntentUnsupported || !strings.Contains(r5, "超出") {
		t.Fatalf("branch 1 unsupported failed: r=%q dec=%+v err=%v", r5, dec5, err)
	}

	// 核心验证：5 轮不同路径（闲聊/澄清/直调/主Agent/拒识）全部沉淀在同一本 Session 账本（5×2=10 条），短期记忆零断片！
	if len(sess.GetHistory()) != 10 {
		t.Fatalf("session history len = %d, want 10 (all 5 turns must stay in unified session)", len(sess.GetHistory()))
	}
}
