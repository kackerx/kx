package observability

import (
	"context"
	"log/slog"
	"time"

	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
)

type UsageRecorder interface {
	RecordUsage(prompt, completion int64, cost float64)
}

type CostTracker struct {
	provider  provider.LLMProvider
	modelName string
	recorder  UsageRecorder
}

func NewCostTracker(provider provider.LLMProvider, modelName string, session UsageRecorder) *CostTracker {
	return &CostTracker{
		provider:  provider,
		modelName: modelName,
		recorder:  session,
	}
}

var PricingModel = map[string]struct {
	InputPrice  float64
	OutputPrice float64
}{
	"deepseek-flash": {
		InputPrice:  10,
		OutputPrice: 20,
	},
}

func (co *CostTracker) Generate(ctx context.Context, messages schema.Messages, availableTools []schema.ToolDefinition) (*schema.Message, error) {
	startAt := time.Now()

	resp, err := co.provider.Generate(ctx, messages, availableTools)
	if err != nil {
		return nil, err
	}

	latency := time.Since(startAt)

	if resp.Usage != nil {
		promptTokens := resp.Usage.PromptTokens
		completionTokens := resp.Usage.CompletionTokens

		var cost float64
		if price, exist := PricingModel[co.modelName]; exist {
			cost = (float64(promptTokens)*price.InputPrice + float64(completionTokens)*price.OutputPrice) / 1000000
		}
		slog.InfoContext(ctx, "[tracker]", "input", promptTokens, "output", completionTokens, "cost", cost, "latency", latency)

		co.recorder.RecordUsage(promptTokens, completionTokens, cost)
	}

	return resp, nil
}
