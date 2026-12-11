package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

type noopReporter struct{}

func (noopReporter) OnToolCall(context.Context, string, string)         {}
func (noopReporter) OnToolResult(context.Context, string, string, bool) {}
func (noopReporter) OnStep(context.Context, string)                     {}
func (noopReporter) OnStepStart(context.Context, int)                   {}
func (noopReporter) OnMessage(context.Context, string)                  {}

type stubProvider struct {
	responses []*schema.Message
	seenMsgs  []schema.Messages
	callCount int
}

func (s *stubProvider) Generate(ctx context.Context, messages schema.Messages, availableTools []schema.ToolDefinition) (*schema.Message, error) {
	snapshot := make(schema.Messages, len(messages))
	copy(snapshot, messages)
	s.seenMsgs = append(s.seenMsgs, snapshot)

	idx := s.callCount
	s.callCount++
	if idx >= len(s.responses) {
		return s.responses[len(s.responses)-1], nil
	}
	return s.responses[idx], nil
}

type countingTool struct {
	name      string
	execCount atomic.Int32
	fn        func(args json.RawMessage) (string, error)
}

func (c *countingTool) Name() string { return c.name }
func (c *countingTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{Name: c.name, Description: "counting tool"}
}
func (c *countingTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	c.execCount.Add(1)
	if c.fn != nil {
		return c.fn(args)
	}
	return "ok", nil
}

func newTestAgent(t *testing.T, prov *stubProvider, reg tools.Registry) (*AgentCore, *Session) {
	t.Helper()
	dir := t.TempDir()
	agent := NewAgentCore(prov, reg, noopReporter{}, false)
	sess := NewSession("test-sess", dir)
	return agent, sess
}

func TestAgentCore_Run_NormalReActFlow(t *testing.T) {
	tool := &countingTool{
		name: "get_order",
		fn: func(args json.RawMessage) (string, error) {
			return `{"status":"PAID"}`, nil
		},
	}
	reg := tools.NewRegistry()
	reg.Register(tool)

	prov := &stubProvider{
		responses: []*schema.Message{
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{
					{ID: "call_1", Name: "get_order", Arguments: json.RawMessage(`{"id":"10086"}`)},
				},
			},
			{Role: schema.RoleAssistant, Content: "订单已支付"},
		},
	}

	agent, sess := newTestAgent(t, prov, reg)
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "查订单 10086"})

	if err := agent.Run(context.Background(), sess); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if tool.execCount.Load() != 1 || prov.callCount != 2 {
		t.Fatalf("execCount=%d, callCount=%d", tool.execCount.Load(), prov.callCount)
	}

	secondReq := prov.seenMsgs[1]
	last := secondReq[len(secondReq)-1]
	if last.Role != schema.RoleTool || last.ToolCallID != "call_1" || last.Content != `{"status":"PAID"}` {
		t.Fatalf("unexpected tool message sent to LLM: %+v", last)
	}
}

func TestAgentCore_Run_MaxStepsGuard(t *testing.T) {
	tool := &countingTool{name: "ping"}
	reg := tools.NewRegistry()
	reg.Register(tool)

	responses := make([]*schema.Message, 0, maxStep+2)
	for i := range maxStep + 2 {
		responses = append(responses, &schema.Message{
			Role: schema.RoleAssistant,
			ToolCalls: []schema.ToolCall{
				{
					ID:        fmt.Sprintf("call_%d", i),
					Name:      "ping",
					Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)),
				},
			},
		})
	}
	prov := &stubProvider{responses: responses}

	agent, sess := newTestAgent(t, prov, reg)
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "一直 ping"})

	err := agent.Run(context.Background(), sess)
	if err == nil {
		t.Fatalf("expected maxStep error, got nil")
	}
	if prov.callCount != maxStep {
		t.Fatalf("provider callCount = %d, want %d", prov.callCount, maxStep)
	}
}

func TestAgentCore_Run_ParallelToolCalls_ReminderInjectedOn3rdFailure(t *testing.T) {
	tool := &countingTool{
		name: "read_file",
		fn: func(args json.RawMessage) (string, error) {
			return "", errors.New("no such file or directory")
		},
	}
	reg := tools.NewRegistry()
	reg.Register(tool)

	sameArgs := json.RawMessage(`{"path":"missing.go"}`)
	calls := []schema.ToolCall{
		{ID: "c0", Name: "read_file", Arguments: sameArgs},
		{ID: "c1", Name: "read_file", Arguments: sameArgs},
		{ID: "c2", Name: "read_file", Arguments: sameArgs},
	}

	prov := &stubProvider{
		responses: []*schema.Message{
			{Role: schema.RoleAssistant, ToolCalls: calls},
			{Role: schema.RoleAssistant, Content: "换个策略"},
		},
	}

	agent, sess := newTestAgent(t, prov, reg)
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "并发读 3 次失败"})

	if err := agent.Run(context.Background(), sess); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}

	// Verify all 3 ToolCallIDs preserved in order, recovery hint injected, and exactly 1 SYSTEM REMINDER appended at the end.
	secondReq := prov.seenMsgs[1]
	last := secondReq[len(secondReq)-1]
	if last.Role != schema.RoleUser || !strings.Contains(last.Content, "SYSTEM REMINDER") {
		t.Fatalf("expected SYSTEM REMINDER after 3rd consecutive failure, got: %+v", last)
	}

	toolMsgs := secondReq[len(secondReq)-4 : len(secondReq)-1]
	for i, m := range toolMsgs {
		wantID := fmt.Sprintf("c%d", i)
		if m.Role != schema.RoleTool || m.ToolCallID != wantID {
			t.Fatalf("pos %d: got role=%s id=%s, want tool/%s", i, m.Role, m.ToolCallID, wantID)
		}
		if !strings.Contains(m.Content, "救援指南") {
			t.Fatalf("expected recovery hint in tool output, got: %q", m.Content)
		}
	}
}

func TestAgentCore_Run_ToolPanicRecovered(t *testing.T) {
	panicTool := &countingTool{
		name: "explode",
		fn: func(args json.RawMessage) (string, error) {
			panic("unexpected nil deref")
		},
	}
	reg := tools.NewRegistry()
	reg.Register(panicTool)

	prov := &stubProvider{
		responses: []*schema.Message{
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{
					{ID: "p1", Name: "explode", Arguments: json.RawMessage(`{}`)},
				},
			},
			{Role: schema.RoleAssistant, Content: "工具崩了，已降级处理"},
		},
	}

	agent, sess := newTestAgent(t, prov, reg)
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "触发 panic"})

	if err := agent.Run(context.Background(), sess); err != nil {
		t.Fatalf("agent should recover tool panic, got err: %v", err)
	}

	secondReq := prov.seenMsgs[1]
	last := secondReq[len(secondReq)-1]
	if last == nil || last.Role != schema.RoleTool || last.ToolCallID != "p1" || !strings.Contains(last.Content, "panic") {
		t.Fatalf("expected recovered panic RoleTool message for p1, got: %+v", last)
	}
}

func TestAgentCore_Run_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prov := &stubProvider{
		responses: []*schema.Message{{Role: schema.RoleAssistant, Content: "should not run"}},
	}
	agent, sess := newTestAgent(t, prov, tools.NewRegistry())
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "hello"})

	err := agent.Run(ctx, sess)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if prov.callCount != 0 {
		t.Fatalf("provider should not be called when ctx is already canceled")
	}
}

func TestApprovalManager_ApproveRejectAndCancel(t *testing.T) {
	mgr := &ApprovalManager{pendingTask: make(map[string]chan ApprovalResult)}

	t.Run("approved", func(t *testing.T) {
		done := make(chan bool, 1)
		go func() {
			ok, _ := mgr.WaitApproval(context.Background(), "t1", "bash", `{"cmd":"ls"}`, noopReporter{})
			done <- ok
		}()
		// Wait briefly for pendingTask registration.
		for range 50 {
			mgr.mu.RLock()
			_, exists := mgr.pendingTask["t1"]
			mgr.mu.RUnlock()
			if exists {
				break
			}
			time.Sleep(time.Millisecond)
		}
		mgr.ResolveApprove(context.Background(), "t1", ApprovalStatusAggre, "lgtm")
		if ok := <-done; !ok {
			t.Fatalf("expected approval to succeed")
		}
	})

	t.Run("canceled by context", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		ok, reason := mgr.WaitApproval(ctx, "t2", "bash", `{"cmd":"rm"}`, noopReporter{})
		if ok || reason != "canceled" {
			t.Fatalf("got ok=%v reason=%q, want false/canceled", ok, reason)
		}
	})
}

func TestAgentCore_Run_PlanLifecycle_OuterLoopGuard_And_SessionIsolation(t *testing.T) {
	reg := tools.NewRegistry()
	// 关键架构验证：update_plan 以无状态单例(nil)注册到全局 Registry，
	// 运行时完全依赖 loop.go 注入 ctx 的 per-session RunState！
	reg.Register(tools.NewUpdatePlanTool(nil))
	reg.Register(&countingTool{
		name: "get_order",
		fn: func(args json.RawMessage) (string, error) {
			return `{"order_id":"10086","status":"PAID_NOT_SHIPPED","amount":50}`, nil
		},
	})

	prov := &stubProvider{
		responses: []*schema.Message{
			// Step 0: 模型先制定 2 步 G4C 计划
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{{
					ID:   "call_plan_init",
					Name: "update_plan",
					Arguments: json.RawMessage(`{
						"op":"init",
						"goal":"核查并退款订单 10086",
						"steps":[
							{"id":"S1","action":"查询订单状态","checkpoint_criteria":"确认未发货"},
							{"id":"S2","action":"执行退款","checkpoint_criteria":"拿到 refund_id"}
						]
					}`),
				}},
			},
			// Step 1: 查订单并完成 S1
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{
					{ID: "call_get", Name: "get_order", Arguments: json.RawMessage(`{"id":"10086"}`)},
					{ID: "call_done_s1", Name: "update_plan", Arguments: json.RawMessage(`{"op":"complete","step_id":"S1","evidence":"PAID_NOT_SHIPPED, 50元"}`)},
				},
			},
			// Step 2: 模型偷懒！S2 还没做就试图直接输出最终答案 -> 必须被外层完工护栏拦截！
			{Role: schema.RoleAssistant, Content: "订单已查完，搞定了！"},
			// Step 3: 被护栏拉回后，老老实实补齐 S2 验收
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{{
					ID:        "call_done_s2",
					Name:      "update_plan",
					Arguments: json.RawMessage(`{"op":"complete","step_id":"S2","evidence":"refund_id=RF-999"}`),
				}},
			},
			// Step 4: 全部步骤已完成，外层护栏放行！
			{Role: schema.RoleAssistant, Content: "订单 10086 已完成退款，单号 RF-999。"},
		},
	}

	dir := t.TempDir()
	agent := NewAgentCore(prov, reg, noopReporter{}, false)
	sessA := NewSession("sess-A", dir)
	sessA.Append(&schema.Message{Role: schema.RoleUser, Content: "帮我退掉订单 10086"})

	if err := agent.Run(context.Background(), sessA); err != nil {
		t.Fatalf("sessA run failed: %v", err)
	}

	// 1. 验证外层护栏确实拦截了 Step 2 的提前交卷，并推动走完 5 次模型调用
	if prov.callCount != 5 {
		t.Fatalf("expected 5 provider calls (including outer guard nudge), got %d", prov.callCount)
	}
	// Step 3 看到的最后一条消息必须是外层护栏注入的 <system_reminder>
	step3Last := prov.seenMsgs[3][len(prov.seenMsgs[3])-1]
	if step3Last.Role != schema.RoleUser || !strings.Contains(step3Last.Content, "外层检查拦截") || !strings.Contains(step3Last.Content, "S2(执行退款)") {
		t.Fatalf("expected outer-loop guard reminder before step 3, got: %+v", step3Last)
	}

	// 2. 验证 S1/S2 均已完工，且 ActionRecord 自动审计记录了 4 次工具调用
	if pending := sessA.State.PendingSteps(); len(pending) != 0 {
		t.Fatalf("expected 0 pending steps, got %+v", pending)
	}
	actions := sessA.State.ActionsSnapshot()
	if len(actions) != 4 {
		t.Fatalf("expected 4 audited ActionRecords, got %d: %+v", len(actions), actions)
	}

	// 3. 多会话隔离验证：复用同一个 agent + registry 跑 sessB，sessB 的 State 必须是干净的，绝不串台！
	provB := &stubProvider{
		responses: []*schema.Message{
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{{
					ID:        "b_init",
					Name:      "update_plan",
					Arguments: json.RawMessage(`{"op":"init","goal":"会话B独立任务","steps":[{"id":"B1","action":"执行B"}]}`),
				}},
			},
			{
				Role: schema.RoleAssistant,
				ToolCalls: []schema.ToolCall{{
					ID:        "b_done",
					Name:      "update_plan",
					Arguments: json.RawMessage(`{"op":"complete","step_id":"B1","evidence":"ok"}`),
				}},
			},
			{Role: schema.RoleAssistant, Content: "B done"},
		},
	}
	agent.provider = provB
	sessB := NewSession("sess-B", dir)
	sessB.Append(&schema.Message{Role: schema.RoleUser, Content: "执行 B"})
	if err := agent.Run(context.Background(), sessB); err != nil {
		t.Fatalf("sessB run failed: %v", err)
	}
	if sessA.State.Plan.Goal != "核查并退款订单 10086" || sessB.State.Plan.Goal != "会话B独立任务" {
		t.Fatalf("session state leaked! sessA=%q sessB=%q", sessA.State.Plan.Goal, sessB.State.Plan.Goal)
	}
}
