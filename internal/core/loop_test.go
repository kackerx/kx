package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kackerx/kx/internal/contextmgr"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

type noopReporter struct{}

func (noopReporter) OnToolCall(context.Context, string, string)          {}
func (noopReporter) OnToolResult(context.Context, string, string, bool)  {}
func (noopReporter) OnStep(context.Context, string)                      {}
func (noopReporter) OnStepStart(context.Context, int)                    {}
func (noopReporter) OnMessage(context.Context, string)                   {}

// stubProvider replays scripted LLM responses and records every request snapshot.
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
	agent := NewAgentCore(prov, reg, noopReporter{}, contextmgr.NewPromptComposer(dir))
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

func TestAgentCore_Run_ParallelToolCalls_NoDataRaceOrDeadlock(t *testing.T) {
	tool := &countingTool{
		name: "read_file",
		fn: func(args json.RawMessage) (string, error) {
			return "content:" + string(args), nil
		},
	}
	reg := tools.NewRegistry()
	reg.Register(tool)

	// One turn fires 5 identical concurrent calls:
	// First 3 execute, last 2 hit the >=3 guard — tests mutex unlock (no deadlock) + no map data race + ordered ToolCallIDs.
	sameArgs := json.RawMessage(`{"path":"a.go"}`)
	calls := make([]schema.ToolCall, 5)
	for i := range calls {
		calls[i] = schema.ToolCall{
			ID:        fmt.Sprintf("c%d", i),
			Name:      "read_file",
			Arguments: sameArgs,
		}
	}

	prov := &stubProvider{
		responses: []*schema.Message{
			{Role: schema.RoleAssistant, ToolCalls: calls},
			{Role: schema.RoleAssistant, Content: "done"},
		},
	}

	agent, sess := newTestAgent(t, prov, reg)
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: "并发读 5 次"})

	if err := agent.Run(context.Background(), sess); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if tool.execCount.Load() != 3 {
		t.Fatalf("tool execCount = %d, want 3", tool.execCount.Load())
	}

	// Verify all 5 ToolCallIDs are returned in exact original order, none nil.
	secondReq := prov.seenMsgs[1]
	tail := secondReq[len(secondReq)-5:]
	for i, m := range tail {
		if m == nil {
			t.Fatalf("tool message at index %d is nil", i)
		}
		wantID := fmt.Sprintf("c%d", i)
		if m.Role != schema.RoleTool || m.ToolCallID != wantID {
			t.Fatalf("pos %d: got role=%s id=%s, want tool/%s", i, m.Role, m.ToolCallID, wantID)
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
