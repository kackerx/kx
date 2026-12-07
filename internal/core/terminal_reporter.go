package core

import (
	"context"
	"log/slog"
)

func NewTerminalReporter() *TerminalReporter {
	return &TerminalReporter{}
}

type TerminalReporter struct{}

func (te *TerminalReporter) OnToolCall(ctx context.Context, toolName string, args string) {
	slog.InfoContext(ctx, "[core] 🛠️", "tool_name", toolName, "args", args)
}

func (te *TerminalReporter) OnToolResult(ctx context.Context, toolName string, result string, isError bool) {
	if isError {
		slog.ErrorContext(ctx, "[core] 🛠️ ❌ tool faild", "tool_name", toolName, "output", result)
	} else {
		// slog.InfoContext(ctx, "[core] 🛠️ ✅ tool success", "tool_name", toolName)
	}
}

func (te *TerminalReporter) OnStepStart(ctx context.Context, step int) {
	slog.InfoContext(ctx, "[core]", "step", step)
}

func (te *TerminalReporter) OnStep(ctx context.Context, content string) {
	slog.InfoContext(ctx, "[core] 😑: "+content)
}

func (te *TerminalReporter) OnMessage(ctx context.Context, content string) {
	slog.InfoContext(ctx, "[core] 🤖: "+content)
}
