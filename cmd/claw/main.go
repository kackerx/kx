package main

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	ctxPkg "github.com/kackerx/kx/internal/context"
	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
	"github.com/spf13/pflag"
)

func main() {
	var (
		prompt string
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
	composer := ctxPkg.NewPromptComposer(w)
	r := tools.NewRegistry()
	r.Register(tools.NewReadFileTool(w))
	r.Register(tools.NewWriteFileTool(w))
	r.Register(tools.NewEditFileTool(w))
	r.Register(tools.NewBashTool(w))

	session := core.DefaultSessionManager.GetOrCreate("001", w)
	ctx := context.Background()
	agent := core.NewAgentCore(p, r, reporter, composer)

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 6*1024), 1<<20)
	for {
		var input string
		if prompt != "" {
			input = prompt
		} else {
			if !sc.Scan() {
				slog.InfoContext(ctx, "👋 byebye, bye EOF")
				return
			}
			input = sc.Text()
		}
		switch {
		case input == "":
			continue
		case strings.EqualFold(input, "exit"):
			slog.InfoContext(ctx, "👋 byebye")
			return
		}

		session.Append(&schema.Message{Role: schema.RoleUser, Content: input})
		if err := agent.Run(ctx, session); err != nil {
			slog.ErrorContext(ctx, "agent run failed", "err", err)
		}

		if prompt != "" {
			return
		}
	}
}
