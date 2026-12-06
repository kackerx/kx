package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kackerx/kx/internal/schema"
)

type stubTool struct {
	name string
	fn   func(ctx context.Context, args json.RawMessage) (string, error)
}

func (s *stubTool) Name() string { return s.name }
func (s *stubTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{Name: s.name, Description: "stub"}
}
func (s *stubTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if s.fn != nil {
		return s.fn(ctx, args)
	}
	return "ok", nil
}

func TestRegistry_GetAvailableTools_DeterministicOrder(t *testing.T) {
	r := NewRegistry()
	names := []string{"zeta", "alpha", "mu", "beta", "gamma", "delta", "omega"}
	for _, n := range names {
		r.Register(&stubTool{name: n})
	}

	want := []string{"alpha", "beta", "delta", "gamma", "mu", "omega", "zeta"}
	for i := range 50 {
		defs := r.GetAvailableTools()
		if len(defs) != len(want) {
			t.Fatalf("iter %d: got %d defs, want %d", i, len(defs), len(want))
		}
		for j, w := range want {
			if defs[j].Name != w {
				t.Fatalf("iter %d pos %d: got %q, want %q (non-deterministic order breaks KV cache)", i, j, defs[j].Name, w)
			}
		}
	}
}

func TestRegistry_Execute_ErrorFormatting(t *testing.T) {
	r := NewRegistry()
	r.Register(&stubTool{
		name: "boom",
		fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			return "", errors.New("disk full")
		},
	})

	ctx := context.Background()

	t.Run("missing tool", func(t *testing.T) {
		res := r.Execute(ctx, schema.ToolCall{ID: "c1", Name: "no_such_tool"})
		if !res.IsError || res.ToolCallID != "c1" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.Contains(res.Output, "no_such_tool") || strings.Contains(res.Output, "%!(EXTRA") {
			t.Fatalf("bad error output: %q", res.Output)
		}
	})

	t.Run("execution error", func(t *testing.T) {
		res := r.Execute(ctx, schema.ToolCall{ID: "c2", Name: "boom"})
		if !res.IsError || res.ToolCallID != "c2" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.Contains(res.Output, "boom") || !strings.Contains(res.Output, "disk full") {
			t.Fatalf("bad error output: %q", res.Output)
		}
	})
}
