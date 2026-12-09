package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/kackerx/kx/internal/schema"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"
)

func NewDeepSeekOpenAIProvider(model string) *OpenAIProvider {
	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		panic("api key not found")
	}

	baseURL := "https://api.deepseek.com/"
	return &OpenAIProvider{
		client: openai.NewClient(option.WithAPIKey(apiKey), option.WithBaseURL(baseURL)),
		model:  model,
	}
}

type OpenAIProvider struct {
	client openai.Client
	model  string
}

func (op *OpenAIProvider) Generate(ctx context.Context, messages schema.Messages, availableTools []schema.ToolDefinition) (*schema.Message, error) {
	var msgs []openai.ChatCompletionMessageParamUnion
	for _, msg := range messages {
		switch msg.Role {
		case schema.RoleSystem:
			msgs = append(msgs, openai.SystemMessage(msg.Content))
		case schema.RoleUser:
			msgs = append(msgs, openai.UserMessage(msg.Content))
		case schema.RoleTool:
			msgs = append(msgs, openai.ToolMessage(msg.Content, msg.ToolCallID))
		case schema.RoleAssistant:
			astParam := openai.ChatCompletionAssistantMessageParam{}
			if msg.Content != "" {
				astParam.Content = openai.ChatCompletionAssistantMessageParamContentUnion{
					OfString: openai.String(msg.Content),
				}
			}

			if len(msg.ToolCalls) > 0 {
				var toolCalls []openai.ChatCompletionMessageToolCallUnionParam
				for _, tc := range msg.ToolCalls {
					toolCalls = append(toolCalls, openai.ChatCompletionMessageToolCallUnionParam{
						OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
							ID:   tc.ID,
							Type: "function",
							Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
								Name:      tc.Name,
								Arguments: string(tc.Arguments),
							},
						},
					})
				}
				astParam.ToolCalls = toolCalls
			}
			if msg.ReasoningContent != "" {
				astParam.SetExtraFields(map[string]any{"reasoning_content": msg.ReasoningContent})
			}
			msgs = append(msgs, openai.ChatCompletionMessageParamUnion{OfAssistant: &astParam})
		}
	}

	// tools
	var openaiTools []openai.ChatCompletionToolUnionParam
	for _, tools := range availableTools {
		var params shared.FunctionParameters
		if m, ok := tools.InputSchema.(map[string]any); ok {
			params = shared.FunctionParameters(m)
		} else {
			b, _ := json.Marshal(tools.InputSchema)
			if err := json.Unmarshal(b, &params); err != nil {
				return nil, err
			}
		}

		openaiTools = append(openaiTools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        tools.Name,
			Description: openai.String(tools.Description),
			Parameters:  params,
		}))
	}

	params := openai.ChatCompletionNewParams{
		Messages: msgs,
		Model:    op.model,
	}

	if len(openaiTools) > 0 {
		params.Tools = openaiTools
	}

	resp, err := op.client.Chat.Completions.New(ctx, params)
	if err != nil {
		if oerr, ok := errors.AsType[*openai.Error](err); ok {
			return nil, fmt.Errorf("OpenAI/DS status=%d body=%s: %w", oerr.StatusCode, oerr.RawJSON(), err)
		}
		return nil, fmt.Errorf("OpenAI/DS: %w", err)
	}

	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("api 返回空Choices")
	}

	choice := resp.Choices[0].Message
	var reasoning string
	if raw := choice.JSON.ExtraFields["reasoning_content"].Raw(); raw != "" {
		_ = json.Unmarshal([]byte(raw), &reasoning)
	}

	retMsg := &schema.Message{
		Role:             schema.RoleAssistant,
		Content:          choice.Content,
		ReasoningContent: reasoning,
		Usage: &schema.Usage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
		},
	}

	for _, tc := range choice.ToolCalls {
		if tc.Type == "function" {
			retMsg.ToolCalls = append(retMsg.ToolCalls, schema.ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: []byte(tc.Function.Arguments),
			})
		}
	}

	return retMsg, nil
}
