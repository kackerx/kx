package provider

import (
	"context"

	"github.com/kackerx/kx/internal/schema"
)

type LLMProvider interface {
	Generate(ctx context.Context, messages schema.Messages, availableTools []schema.ToolDefinition) (*schema.Message, error)
}
