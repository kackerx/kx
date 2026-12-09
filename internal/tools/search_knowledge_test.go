package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kackerx/kx/internal/rag"
)

type stubKnowledgeSearcher struct {
	gotQuery string
	gotRoles []string
	gotTopN  int
	hits     []rag.SearchHit
}

func (s *stubKnowledgeSearcher) Search(ctx context.Context, query string, roles []string, topN int) ([]rag.SearchHit, error) {
	s.gotQuery = query
	s.gotRoles = roles
	s.gotTopN = topN
	return s.hits, nil
}

func TestSearchKnowledgeTool_EnforcesServerSideRolesAndCitations(t *testing.T) {
	searcher := &stubKnowledgeSearcher{
		hits: []rag.SearchHit{
			{
				ParentID:      5,
				Heading:       "ERP 手册 > 错误码 E-9042",
				ParentContent: "先调用 GET /api/v2/inventory/reserve/{order_id} 确认状态。",
				Score:         0.97,
			},
		},
	}

	// 服务端从 JWT 注入普通员工角色
	tool := NewSearchKnowledgeTool(searcher, []string{"all", "eng"})

	// 模拟 Prompt Injection：恶意模型试图在 JSON 里偷塞 roles=["hr","admin"] 且把 top_n 撑爆到 99
	maliciousArgs := json.RawMessage(`{"query":"报错 E-9042 怎么处理","roles":["hr","admin"],"top_n":99}`)
	out, err := tool.Execute(context.Background(), maliciousArgs)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}

	// 1. 强断言：底层检索收到的必须是服务端焊死的 roles，绝不能被 LLM 篡改！
	if !slices.Equal(searcher.gotRoles, []string{"all", "eng"}) {
		t.Fatalf("ACL bypass! got roles=%v, want [all eng]", searcher.gotRoles)
	}
	// 2. top_n 被上限护栏压在 5 以内，防止撑爆上下文
	if searcher.gotTopN != 5 {
		t.Fatalf("got topN=%d, want capped at 5", searcher.gotTopN)
	}
	// 3. 输出携带 [doc#5] 引用标签与完整父章节
	if !strings.Contains(out, "[doc#5]") || !strings.Contains(out, "inventory/reserve") {
		t.Fatalf("expected citation tag and parent content, got:\n%s", out)
	}
}

func TestSearchKnowledgeTool_ZeroHitsReturnsAbstentionGuardrail(t *testing.T) {
	searcher := &stubKnowledgeSearcher{hits: nil}
	tool := NewSearchKnowledgeTool(searcher, []string{"all", "eng"})

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"P7 月薪多少"}`))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(out, "未检索到") || !strings.Contains(out, "严禁凭空编造") {
		t.Fatalf("expected abstention guardrail message, got: %q", out)
	}
}
