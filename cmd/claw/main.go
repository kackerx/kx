package main

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/observability"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
	"github.com/spf13/pflag"
)

func main() {
	var (
		prompt string
		ctx    = context.Background()
	)

	fs := pflag.NewFlagSet("kx", pflag.ContinueOnError)
	fs.StringVarP(&prompt, "prompt", "p", "", "user input prompt")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	p := provider.NewDeepSeekOpenAIProvider("deepseek-flash")
	w, _ := os.Getwd()
	reporter := core.NewTerminalReporter()
	r := tools.NewRegistry()
	session := core.DefaultSessionManager.GetOrCreate("001", w)
	tracker := observability.NewCostTracker(p, "deepseek-flash", session)
	agent := core.NewAgentCore(tracker, r, reporter, false)

	r.Register(tools.NewReadFileTool(w))
	r.Register(tools.NewWriteFileTool(w))
	r.Register(tools.NewEditFileTool(w))
	r.Register(tools.NewBashTool(w))
	r.Register(tools.NewSubagentTool(agent))
	r.Register(tools.NewUpdatePlanTool(nil)) // 无状态单例注册，运行时从 ctx 自动取当前 Session 的 RunState
	r.Use(func(next tools.ToolHandler) tools.ToolHandler {
		return func(ctx context.Context, toolCall schema.ToolCall) schema.ToolResult {
			if toolCall.Name == "bash" && strings.Contains(string(toolCall.Arguments), "rm -rf") {
				ok, reason := core.DefaultApprovalManager.WaitApproval(ctx, toolCall.ID, toolCall.Name, string(toolCall.Arguments), reporter)
				slog.Info("approve result", "ok", ok, "reason", reason)
				if !ok {
					return schema.ToolResult{
						ToolCallID: toolCall.ID,
						Output:     reason,
						IsError:    true,
					}
				}
			}
			return next(ctx, toolCall)
		}
	})

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 6*1024), 1<<20)
	msgCh := make(chan string, 8)
	// 唯一的读输入者：审批命令在这里直达，不经过 agent
	go func() {
		if prompt != "" {
			msgCh <- prompt
			close(msgCh)
			return
		}
		defer close(msgCh)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case line == "":
				continue
			case strings.EqualFold(line, "exit"):
				return
			}
			if taskID, action, reason, ok := parseApproval(line); ok {
				core.DefaultApprovalManager.ResolveApprove(ctx, taskID, action, reason)
				continue
			}
			msgCh <- line // agent 在跑时，这里会阻塞，消息自然排队
		}
		slog.Info("stdin EOF，退出")
	}()

	for input := range msgCh {
		session.Append(&schema.Message{Role: schema.RoleUser, Content: input})
		if err := agent.Run(ctx, session); err != nil {
			slog.Error("agent run failed", "err", err)
		}
	}
}

func parseApproval(line string) (string, core.ApprovalAction, string, bool) {
	if !strings.HasPrefix(line, "task:") {
		return "", "", "", false
	}
	parts := strings.SplitN(line, ":", 4)
	if len(parts) < 3 {
		return "", "", "", false
	}
	action := core.ApprovalAction(strings.TrimSpace(parts[2]))
	reason := ""
	if len(parts) == 4 {
		reason = strings.TrimSpace(parts[3])
	}
	return strings.TrimSpace(parts[1]), action, reason, true
}
