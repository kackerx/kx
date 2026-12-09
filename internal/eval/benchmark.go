package eval

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kackerx/kx/internal/core"
	"github.com/kackerx/kx/internal/observability"
	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
	"github.com/kackerx/kx/internal/tools"
)

type TestCase struct {
	ID             string
	Name           string
	SetupScript    string
	TaskPrompt     string
	ValidateScript string
	MaxSteps       int
}

type TestResult struct {
	TestCaseID   string
	Passed       bool
	TotalCostUSD float64
	DurationMs   int64
	ErrorMsg     string
}

type BenchmarkRunner struct {
	modelName string
}

func (b *BenchmarkRunner) runSingleTest(ctx context.Context, tc TestCase) TestResult {
	startAt := time.Now()

	root, _ := os.Getwd()
	w := filepath.Join(root, fmt.Sprintf("/workspace/%s_%d", tc.ID, time.Now().Unix()))
	os.MkdirAll(w, 0755)

	if tc.SetupScript != "" {
		cmd := exec.Command("bash", "-c", tc.SetupScript)
		cmd.Dir = w
		if err := cmd.Run(); err != nil {
			return TestResult{
				TestCaseID: tc.ID,
				Passed:     false,
				ErrorMsg:   fmt.Sprintf("Setup failed: %s", err.Error()),
			}
		}
	}

	r := tools.NewRegistry()
	p := provider.NewDeepSeekOpenAIProvider("deepseek-flash")
	session := core.DefaultSessionManager.GetOrCreate(tc.ID, w)
	tracker := observability.NewCostTracker(p, "deepseek-flash", session)
	agent := core.NewAgentCore(tracker, r, core.NewTerminalReporter(), false)

	r.Register(tools.NewReadFileTool(w))
	r.Register(tools.NewWriteFileTool(w))
	r.Register(tools.NewEditFileTool(w))
	r.Register(tools.NewBashTool(w))
	r.Register(tools.NewSubagentTool(agent))

	session.Append(&schema.Message{Role: schema.RoleUser, Content: tc.TaskPrompt})
	err := agent.Run(ctx, session)
	if err != nil {
		return TestResult{
			TestCaseID: tc.ID,
			Passed:     false,
			ErrorMsg:   fmt.Sprintf("Agent Run failed: %s", err.Error()),
		}
	}

	cmd := exec.Command("bash", "-c", tc.ValidateScript)
	cmd.Dir = w
	out, err := cmd.CombinedOutput()

	duration := time.Since(startAt).Milliseconds()
	if err != nil {
		return TestResult{
			TestCaseID:   tc.ID,
			Passed:       false,
			DurationMs:   duration,
			TotalCostUSD: session.TotalCostCNY,
			ErrorMsg:     fmt.Sprintf("ValidateScript failed: %s, %s", string(out), err.Error()),
		}
	}

	return TestResult{
		TestCaseID:   tc.ID,
		Passed:       true,
		TotalCostUSD: session.TotalCostCNY,
		DurationMs:   duration,
	}
}

func (b *BenchmarkRunner) RunSuite(ctx context.Context, testcases []TestCase) {
	slog.InfoContext(ctx, "[eval] RunSuite benchmark", "model", b.modelName)

	var results []TestResult
	passedCount := 0
	totalCost := 0.0

	for _, tc := range testcases {
		res := b.runSingleTest(ctx, tc)
		results = append(results, res)

		if res.Passed {
			passedCount++
			slog.InfoContext(ctx, "[eval] RunSuit success", "testcase_id", tc.ID, "duration", res.DurationMs, "cost", res.TotalCostUSD)
		} else {
			slog.ErrorContext(ctx, "[eval] RunSuit faild", "testcase_id", tc.ID, "error", res.ErrorMsg)
		}
		totalCost += res.TotalCostUSD
	}

	slog.InfoContext(ctx, "[eval] RunSuit",
		"总用例",
		len(testcases),
		"成功",
		passedCount,
		"花费",
		totalCost,
	)
}

func NewBenchmarkRunner(modelName string) *BenchmarkRunner {
	return &BenchmarkRunner{modelName: modelName}
}
