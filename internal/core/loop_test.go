package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	ctxPkg "github.com/kackerx/kx/internal/context"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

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

// noopReporter satisfies Reporter without emitting output.
type noopReporter struct{}

func (noopReporter) OnToolCall(ctx context.Context, toolName, args string)                   {}
func (noopReporter) OnToolResult(ctx context.Context, toolName, result string, isError bool) {}
func (noopReporter) OnStep(ctx context.Context, content string)                              {}
func (noopReporter) OnStepStart(ctx context.Context, step int)                               {}
func (noopReporter) OnMessage(ctx context.Context, content string)                           {}

type countingTool struct {
	name      string
	execCount int
	fn        func(args json.RawMessage) (string, error)
}

func (c *countingTool) Name() string { return c.name }
func (c *countingTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{Name: c.name, Description: "counting tool"}
}
func (c *countingTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	c.execCount++
	if c.fn != nil {
		return c.fn(args)
	}
	return "ok", nil
}

// newTestSession builds a session seeded with one user turn, mirroring what the CLI does.
func newTestSession(t *testing.T, userPrompt string) *Session {
	t.Helper()
	sess := NewSession("test", t.TempDir())
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: userPrompt})
	return sess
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
			{
				Role:    schema.RoleAssistant,
				Content: "订单已支付",
			},
		},
	}

	agent := NewAgentCore(prov, reg, noopReporter{}, ctxPkg.NewPromptComposer(t.TempDir()))
	if err := agent.Run(context.Background(), newTestSession(t, "查订单 10086")); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if tool.execCount != 1 {
		t.Fatalf("tool execCount = %d, want 1", tool.execCount)
	}
	if prov.callCount != 2 {
		t.Fatalf("provider callCount = %d, want 2", prov.callCount)
	}

	// Verify second request carries properly formatted RoleTool message with matching ToolCallID.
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

	// Generate distinct tool calls on every step so maxStep guard triggers.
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

	agent := NewAgentCore(prov, reg, noopReporter{}, ctxPkg.NewPromptComposer(t.TempDir()))
	err := agent.Run(context.Background(), newTestSession(t, "一直 ping"))
	if err == nil {
		t.Fatalf("expected maxStep error, got nil (loop silently succeeded after hitting maxStep)")
	}
	if prov.callCount != maxStep {
		t.Fatalf("provider callCount = %d, want %d", prov.callCount, maxStep)
	}
}

func TestAgentCore_Run_RepeatedToolCallGuard(t *testing.T) {
	tool := &countingTool{
		name: "read_file",
		fn: func(args json.RawMessage) (string, error) {
			return "", errors.New("file not found")
		},
	}
	reg := tools.NewRegistry()
	reg.Register(tool)

	// Model stubbornly repeats the exact same call 4 times, then gives up on turn 5.
	sameArgs := json.RawMessage(`{"path":"missing.txt"}`)
	prov := &stubProvider{
		responses: []*schema.Message{
			{Role: schema.RoleAssistant, ToolCalls: []schema.ToolCall{{ID: "c1", Name: "read_file", Arguments: sameArgs}}},
			{Role: schema.RoleAssistant, ToolCalls: []schema.ToolCall{{ID: "c2", Name: "read_file", Arguments: sameArgs}}},
			{Role: schema.RoleAssistant, ToolCalls: []schema.ToolCall{{ID: "c3", Name: "read_file", Arguments: sameArgs}}},
			{Role: schema.RoleAssistant, ToolCalls: []schema.ToolCall{{ID: "c4", Name: "read_file", Arguments: sameArgs}}},
			{Role: schema.RoleAssistant, Content: "放弃了，换个思路"},
		},
	}

	agent := NewAgentCore(prov, reg, noopReporter{}, ctxPkg.NewPromptComposer(t.TempDir()))
	if err := agent.Run(context.Background(), newTestSession(t, "读一个不存在的文件")); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}

	// The 4th repeated call must be blocked instead of actually executing the tool again.
	if tool.execCount != 3 {
		t.Fatalf("tool execCount = %d, want 3 (4th repeated call should be blocked)", tool.execCount)
	}

	// Verify there is EXACTLY ONE RoleTool message for c4 (duplicate ToolCallID breaks LLM APIs with 400).
	lastReq := prov.seenMsgs[len(prov.seenMsgs)-1]
	c4Count := 0
	for _, m := range lastReq {
		if m.Role == schema.RoleTool && m.ToolCallID == "c4" {
			c4Count++
		}
	}
	if c4Count != 1 {
		t.Fatalf("found %d RoleTool messages for c4, want exactly 1", c4Count)
	}
}

func TestAgentCore_Run_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prov := &stubProvider{
		responses: []*schema.Message{{Role: schema.RoleAssistant, Content: "should not run"}},
	}
	agent := NewAgentCore(prov, tools.NewRegistry(), noopReporter{}, ctxPkg.NewPromptComposer(t.TempDir()))
	err := agent.Run(ctx, newTestSession(t, "hello"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if prov.callCount != 0 {
		t.Fatalf("provider should not be called when ctx is already canceled")
	}
}
