package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kackerx/kx/internal/rag"
	"github.com/kackerx/kx/internal/schema"
)

// KnowledgeSearcher 依赖倒置接口：线上接 *rag.Pipeline，单测可零成本 Mock。
type KnowledgeSearcher interface {
	Search(ctx context.Context, query string, roles []string, topN int) ([]rag.SearchHit, error)
}

// SearchKnowledgeTool 将混合检索 + 精排封装为 Agent Tool（Agentic RAG 核心入口）。
// 安全红线：userRoles 在构造时由服务端鉴权层（JWT/RBAC）焊死，绝不暴露给 LLM 传参，防 Prompt 注入越权。
type SearchKnowledgeTool struct {
	searcher  KnowledgeSearcher
	userRoles []string
}

func NewSearchKnowledgeTool(searcher KnowledgeSearcher, userRoles []string) *SearchKnowledgeTool {
	return &SearchKnowledgeTool{
		searcher:  searcher,
		userRoles: slices.Clone(userRoles),
	}
}

func (t *SearchKnowledgeTool) Name() string {
	return "search_knowledge"
}

func (t *SearchKnowledgeTool) Definition() schema.ToolDefinition {
	return schema.ToolDefinition{
		Name: t.Name(),
		Description: "检索企业内部知识库（制度规范、错误码排查手册等）。" +
			"若问题较复杂，请拆解为多个独立关键词分别检索；若首次未命中，请换用同义词或更通用的关键词重试。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "规范化后的独立检索词（需先做指代消解，例如：'ERP 错误码 E-9042 处理步骤'）",
				},
				"top_n": map[string]any{
					"type":        "integer",
					"description": "返回最相关的文档段落数量，默认 3，最大 5",
				},
			},
			"required": []string{"query"},
		},
	}
}

type searchKnowledgeArgs struct {
	Query string `json:"query"`
	TopN  int    `json:"top_n"`
}

func (t *SearchKnowledgeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input searchKnowledgeArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	query := strings.TrimSpace(input.Query)
	if query == "" {
		return "", fmt.Errorf("query 不能为空")
	}

	topN := input.TopN
	if topN <= 0 {
		topN = 3
	}
	if topN > 5 {
		topN = 5
	}

	hits, err := t.searcher.Search(ctx, query, t.userRoles, topN)
	if err != nil {
		return "", fmt.Errorf("知识库检索失败: %w", err)
	}

	if len(hits) == 0 {
		return "未检索到当前权限范围内的相关知识文档。你可以尝试换一组关键词重新调用 search_knowledge；若仍无结果，请如实告知用户暂无相关资料或转人工处理，严禁凭空编造。", nil
	}

	var b strings.Builder
	b.WriteString("检索到以下高相关知识文档（回答事实结论时请在句末标注对应 [doc#ID] 出处）：\n")
	for _, h := range hits {
		fmt.Fprintf(&b, "\n--- [doc#%d] %s (相关度: %.2f) ---\n%s\n",
			h.ParentID, h.Heading, h.Score, h.ParentContent)
	}
	return b.String(), nil
}
