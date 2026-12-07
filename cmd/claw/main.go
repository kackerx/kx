package main

import (
	"context"
	"errors"
	"os"

	ctxPkg "github.com/kackerx/kx/internal/context"
	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/provider"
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

	core := core.NewAgentCore(p, r, reporter, w, composer)
	err := core.Run(context.Background(), prompt)
	if err != nil {
		panic(err)
	}
}
