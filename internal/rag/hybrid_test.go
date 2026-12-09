package rag

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFuseRRF_ConsensusBeatsSingleTrackAndDedupesParent(t *testing.T) {
	// Parent 10: BM25 第1(Chunk 101) + Vector 第2(Chunk 102，同一父块不同子块！) -> 双路共识
	// Parent 20: BM25 未中 + Vector 第1(Chunk 201) -> 单路偏科
	// Parent 30: BM25 第2(Chunk 301) + BM25 第3(Chunk 302 同父块应去重) + Vector 第3(Chunk 303)
	bm25 := []SearchHit{
		{ChunkID: 101, ParentID: 10, Heading: "错误码 E-9042", Score: 18.5, Source: "bm25"},
		{ChunkID: 301, ParentID: 30, Heading: "海外补贴", Score: 9.2, Source: "bm25"},
		{ChunkID: 302, ParentID: 30, Heading: "海外补贴", Score: 6.1, Source: "bm25"},
	}
	vec := []SearchHit{
		{ChunkID: 201, ParentID: 20, Heading: "泛化噪音", Score: 0.89, Source: "vector"},
		{ChunkID: 102, ParentID: 10, Heading: "错误码 E-9042", Score: 0.85, Source: "vector"},
		{ChunkID: 303, ParentID: 30, Heading: "海外补贴", Score: 0.80, Source: "vector"},
	}

	got := FuseRRF(bm25, vec, 60, 2)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	// Parent 10 (1/61 + 1/62 = 0.03252) > Parent 30 (1/62 + 1/63 = 0.03200) > Parent 20 (1/61 = 0.01639)
	if got[0].ParentID != 10 || got[1].ParentID != 30 {
		t.Fatalf("unexpected ranking: got ParentIDs [%d, %d], want [10, 30]", got[0].ParentID, got[1].ParentID)
	}
	if got[0].Source != "rrf" || got[0].Score <= 0 {
		t.Fatalf("expected Source=rrf and positive score, got %+v", got[0])
	}
}

// TestAB_VectorVsBM25VsRRF 真连本地 ParadeDB + SiliconFlow BAAI/bge-m3 跑实时 A/B 对比实验。
// 运行方式：SILICONFLOW_API_KEY=xxx go test -v -run TestAB_VectorVsBM25VsRRF ./internal/rag/...
func TestAB_VectorVsBM25VsRRF(t *testing.T) {
	if os.Getenv("SILICONFLOW_API_KEY") == "" {
		t.Skip("SILICONFLOW_API_KEY 未设置，跳过真实 PG + Embedding A/B 集成实验")
	}

	ctx := context.Background()
	store, err := NewStore(ctx, DefaultPGDSN)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer store.Close()

	embedder, err := NewSiliconFlowEmbedder("BAAI/bge-m3")
	if err != nil {
		t.Fatal(err)
	}

	// 1. 幂等灌入 3 份企业测试文档（注意 salary_confidential.md 仅限 hr/admin！）
	fixtures := []struct {
		collection string
		title      string
		file       string
		roles      []string
	}{
		{"policy", "2026年企业差旅与费用报销制度", "travel_policy.md", []string{"all"}},
		{"eng", "ERP核心接口错误码与应急排查手册", "erp_errors.md", []string{"all", "eng"}},
		{"hr", "2026研发序列职级薪酬与期权授予方案", "salary_confidential.md", []string{"hr", "admin"}},
	}

	for _, f := range fixtures {
		raw, err := os.ReadFile(filepath.Join("testdata", f.file))
		if err != nil {
			t.Fatalf("read %s: %v", f.file, err)
		}
		skipped, err := store.IngestDocument(ctx, Document{
			CollectionID: f.collection,
			Title:        f.title,
			SourcePath:   f.file,
			AllowedRoles: f.roles,
			RawContent:   string(raw),
		}, embedder)
		if err != nil {
			t.Fatalf("ingest %s: %v", f.file, err)
		}
		t.Logf("Ingest %-24s skipped=%v", f.file, skipped)
	}

	// 2. 跑 3 道经典 A/B 对比题（先不过滤 roles，专注看召回排序差异；Step 3 再专门测 ACL！）
	queries := []string{
		"报错 E-9042 怎么处理",
		"出差电脑屏幕摔碎了能报销吗",
		"实习生去东京出差有每天300补贴吗",
	}

	for _, q := range queries {
		bm25, vec, rrf, err := store.HybridSearch(ctx, embedder, q, nil, 10, 3)
		if err != nil {
			t.Fatalf("hybrid search %q: %v", q, err)
		}
		t.Logf("\n================ Query: %s ================", q)
		logTop(t, "BM25  ", bm25, 3)
		logTop(t, "Vector", vec, 3)
		logTop(t, "RRF   ", rrf, 3)
	}
}

func logTop(t *testing.T, label string, hits []SearchHit, n int) {
	t.Helper()
	if len(hits) == 0 {
		t.Logf("  [%s] (0 hits)", label)
		return
	}
	for i := 0; i < len(hits) && i < n; i++ {
		t.Logf("  [%s] #%d (score=%.4f, parent=%d) %s", label, i+1, hits[i].Score, hits[i].ParentID, hits[i].Heading)
	}
}

// TestStep3_RerankAndACL 现场验证：
// 1. Cross-Encoder Rerank 把 RRF 窄分差拉开成“分数悬崖”，并用 minScore 过滤无关噪音；
// 2. 企业 ACL Pre-Filtering：普通员工搜机密薪酬 0 泄露，HR 角色精准命中！
// 运行方式：SILICONFLOW_API_KEY=xxx go test -v -run TestStep3_RerankAndACL ./internal/rag/...
func TestStep3_RerankAndACL(t *testing.T) {
	if os.Getenv("SILICONFLOW_API_KEY") == "" {
		t.Skip("SILICONFLOW_API_KEY 未设置，跳过 Step 3 Rerank + ACL 实验")
	}

	ctx := context.Background()
	store, err := NewStore(ctx, DefaultPGDSN)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer store.Close()

	embedder, err := NewSiliconFlowEmbedder("BAAI/bge-m3")
	if err != nil {
		t.Fatal(err)
	}
	reranker, err := NewSiliconFlowReranker("BAAI/bge-reranker-v2-m3")
	if err != nil {
		t.Fatal(err)
	}

	// ── 实验 A：RRF 粗排 Top-5 vs Cross-Encoder Rerank 精排（看分数悬崖！） ──
	qErr := "报错 E-9042 怎么处理"
	_, _, rrfHits, err := store.HybridSearch(ctx, embedder, qErr, []string{"all", "eng"}, 10, 5)
	if err != nil {
		t.Fatalf("hybrid search: %v", err)
	}
	rerankedAll, err := reranker.Rerank(ctx, qErr, rrfHits, 5, 0.0)
	if err != nil {
		t.Fatalf("rerank all: %v", err)
	}
	rerankedFiltered, err := reranker.Rerank(ctx, qErr, rrfHits, 5, 0.30)
	if err != nil {
		t.Fatalf("rerank filtered: %v", err)
	}

	t.Logf("\n================ 实验 A: Rerank 分数悬崖 (%s) ================", qErr)
	logTop(t, "RRF 粗排       ", rrfHits, 5)
	logTop(t, "Rerank 全量打分", rerankedAll, 5)
	logTop(t, "Rerank ≥ 0.30  ", rerankedFiltered, 5)

	// ── 实验 B：ACL 权限 Pre-Filtering（普通员工 vs HR 搜机密薪酬） ──
	qSecret := "研发职级 P7 月薪带宽和期权归属条款"
	_, _, engHits, err := store.HybridSearch(ctx, embedder, qSecret, []string{"all", "eng"}, 10, 3)
	if err != nil {
		t.Fatalf("eng search: %v", err)
	}
	engReranked, err := reranker.Rerank(ctx, qSecret, engHits, 3, 0.30)
	if err != nil {
		t.Fatalf("eng rerank: %v", err)
	}

	_, _, hrHits, err := store.HybridSearch(ctx, embedder, qSecret, []string{"all", "hr"}, 10, 3)
	if err != nil {
		t.Fatalf("hr search: %v", err)
	}
	hrReranked, err := reranker.Rerank(ctx, qSecret, hrHits, 3, 0.30)
	if err != nil {
		t.Fatalf("hr rerank: %v", err)
	}

	t.Logf("\n================ 实验 B: ACL Pre-Filtering (%s) ================", qSecret)
	logTop(t, "普通员工(eng) RRF   ", engHits, 3)
	logTop(t, "普通员工(eng) Rerank", engReranked, 3)
	logTop(t, "HR 角色(hr)   RRF   ", hrHits, 3)
	logTop(t, "HR 角色(hr)   Rerank", hrReranked, 3)

	// 强断言：普通员工绝不能召回任何机密薪酬文档！
	for _, h := range engHits {
		if h.DocTitle == "2026研发序列职级薪酬与期权授予方案" {
			t.Fatalf("ACL 越权泄露！普通员工召回了机密文档: %+v", h)
		}
	}
	if len(hrReranked) == 0 || hrReranked[0].DocTitle != "2026研发序列职级薪酬与期权授予方案" {
		t.Fatalf("HR 角色未命中薪酬文档: %+v", hrReranked)
	}
}
