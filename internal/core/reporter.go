package core

import "context"

type Reporter interface {
	OnToolCall(ctx context.Context, toolName, args string)
	OnToolResult(ctx context.Context, toolName, result string, isError bool)
	OnStep(ctx context.Context, content string)
	OnStepStart(ctx context.Context, step int)
	OnMessage(ctx context.Context, content string)
}
