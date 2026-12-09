package rag

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"golang.org/x/sync/errgroup"
)

// FuseRRF 使用倒数排名融合（Reciprocal Rank Fusion）合并多路召回结果，并按 ParentID 跨路去重。
//
// 公式：RRF(p) = Σ 1 / (k + rank_i(p))，rank 从 1 开始，k 默认取 60。
//
// 按 ParentID 融合的好处：即使 BM25 命中某章节的第 1 个子块、向量命中同章节的第 2 个子块，
// 也能正确叠加为同一父章节的双路共识，同时避免将同一父章节重复喂给 LLM。
func FuseRRF(bm25Hits, vecHits []SearchHit, k int, topN int) []SearchHit {
	if k <= 0 {
		k = 60
	}

	merged := make(map[int64]SearchHit)

	addList := func(hits []SearchHit) {
		seenParent := make(map[int64]struct{}, len(hits))
		rank := 0
		for _, h := range hits {
			// 单路内按 ParentID 去重，保留该父块在当前路里的最高名次。
			if _, dup := seenParent[h.ParentID]; dup {
				continue
			}
			seenParent[h.ParentID] = struct{}{}
			rank++

			entry, exists := merged[h.ParentID]
			if !exists {
				entry = h
				entry.Score = 0
				entry.Source = "rrf"
			}
			entry.Score += 1.0 / float64(k+rank)
			merged[h.ParentID] = entry
		}
	}

	addList(bm25Hits)
	addList(vecHits)

	res := slices.Collect(maps.Values(merged))
	slices.SortFunc(res, func(a, b SearchHit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c // 降序：RRF 分高的排前面
		}
		return cmp.Compare(a.ParentID, b.ParentID) // 平局按 ParentID 稳定排序
	})

	if topN > 0 && len(res) > topN {
		res = res[:topN]
	}
	return res
}

// HybridSearch 并行执行 BM25 稀疏检索与 pgvector 稠密向量检索，再用 RRF 融合返回 Top-N。
func (s *Store) HybridSearch(ctx context.Context, embedder Embedder, query string, roles []string, recallK, topN int) (bm25Hits, vecHits, fused []SearchHit, err error) {
	if recallK <= 0 {
		recallK = 20
	}
	if topN <= 0 {
		topN = 5
	}

	vecs, err := embedder.Embed(ctx, []string{query})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("embed query: %w", err)
	}

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var e error
		bm25Hits, e = s.SearchBM25(gctx, query, roles, recallK)
		return e
	})
	g.Go(func() error {
		var e error
		vecHits, e = s.SearchVector(gctx, vecs[0], roles, recallK)
		return e
	})
	if err := g.Wait(); err != nil {
		return nil, nil, nil, err
	}

	fused = FuseRRF(bm25Hits, vecHits, 60, topN)
	return bm25Hits, vecHits, fused, nil
}

// Pipeline 组合 HybridSearch (BM25 + pgvector + RRF) 与可选 Reranker，提供一步到位的检索入口。
type Pipeline struct {
	store    *Store
	embedder Embedder
	reranker Reranker
	recallK  int
	minScore float64
}

func NewPipeline(store *Store, embedder Embedder, reranker Reranker, minScore float64) *Pipeline {
	if minScore <= 0 {
		minScore = 0.30
	}
	return &Pipeline{
		store:    store,
		embedder: embedder,
		reranker: reranker,
		recallK:  20,
		minScore: minScore,
	}
}

func (p *Pipeline) Search(ctx context.Context, query string, roles []string, topN int) ([]SearchHit, error) {
	if topN <= 0 {
		topN = 3
	}
	candidateN := topN
	if p.reranker != nil {
		candidateN = max(topN*3, 10)
	}

	_, _, fused, err := p.store.HybridSearch(ctx, p.embedder, query, roles, p.recallK, candidateN)
	if err != nil {
		return nil, err
	}
	if p.reranker == nil {
		return fused, nil
	}
	return p.reranker.Rerank(ctx, query, fused, topN, p.minScore)
}
