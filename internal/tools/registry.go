package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/kackerx/kx/internal/observability"
	"github.com/kackerx/kx/internal/schema"
)

type ToolHandler func(ctx context.Context, toolCall schema.ToolCall) schema.ToolResult
type MiddlewareFunc func(ToolHandler) ToolHandler

type Registry interface {
	Register(tool BaseTool)
	GetAvailableTools() []schema.ToolDefinition
	Use(mids ...MiddlewareFunc)
	Execute(ctx context.Context, call schema.ToolCall) schema.ToolResult
}

func NewRegistry() *registry {
	return &registry{tools: make(map[string]BaseTool)}
}

type registry struct {
	mids  []MiddlewareFunc
	tools map[string]BaseTool
}

func (re *registry) Use(mids ...MiddlewareFunc) {
	re.mids = append(re.mids, mids...)
}

func (re *registry) Register(tool BaseTool) {
	name := tool.Name()
	if _, ok := re.tools[name]; ok {
		slog.Warn("[tools] 工具已注册将被覆盖", "name", name)
	}

	re.tools[name] = tool
}

func (re *registry) GetAvailableTools() []schema.ToolDefinition {
	var defs []schema.ToolDefinition
	for _, item := range re.tools {
		defs = append(defs, item.Definition())
	}

	return slices.SortedFunc(slices.Values(defs), func(a, b schema.ToolDefinition) int {
		return cmp.Compare(a.Name, b.Name)
	})
}

func (re *registry) Execute(ctx context.Context, call schema.ToolCall) schema.ToolResult {
	ctx, span := observability.StartSpan(ctx, "Tool.Execute")
	defer span.EndSpan()
	span.Attribute("tool_name", call.Name)
	span.Attribute("tool_args", string(call.Arguments))

	tool, ok := re.tools[call.Name]
	if !ok {
		return schema.ToolResult{
			ToolCallID: call.ID,
			Output:     fmt.Sprintf("[tools] 工具不存在: %s", call.Name),
			IsError:    true,
		}
	}

	h := func(ctx context.Context, toolCall schema.ToolCall) schema.ToolResult {
		s, err := tool.Execute(ctx, toolCall.Arguments)
		if err != nil {
			span.Attribute("error", err.Error())
			return schema.ToolResult{
				ToolCallID: toolCall.ID,
				Output:     fmt.Sprintf("[tools] 工具执行错误 %s: %v", toolCall.Name, err),
				IsError:    true,
			}
		}
		span.Attribute("output_preview", truncate(s))

		return schema.ToolResult{
			ToolCallID: toolCall.ID,
			Output:     s,
			IsError:    false,
		}
	}

	for _, v := range slices.Backward(re.mids) {
		h = v(h)
	}

	return h(ctx, call)
}

func truncate(s string) string {
	rs := []rune(s)
	if len(rs) > 100 {
		rs = rs[:100]
	}
	return string(rs)
}

type BaseTool interface {
	Name() string

	Definition() schema.ToolDefinition

	Execute(ctx context.Context, args json.RawMessage) (string, error)
}
