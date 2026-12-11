package ingress

import (
	"context"
	"fmt"
	"math"

	"github.com/kackerx/kx/internal/rag"
)

type routeSample struct {
	routeName string
	vec       []float32 // 已 L2 归一化，点积即余弦相似度
}

// SemanticMatcher 参照 aurelio-labs/semantic-router 核心原理实现：
// 离线/启动时将每个 Route 的典型口语样本编码为归一化向量；线上零 LLM 调用、毫秒级余弦匹配。
type SemanticMatcher struct {
	embedder  rag.Embedder
	threshold float64
	samples   []routeSample
}

func NewSemanticMatcher(ctx context.Context, embedder rag.Embedder, routes []RouteConfig, threshold float64) (*SemanticMatcher, error) {
	if threshold <= 0 {
		threshold = 0.85
	}
	var (
		texts      []string
		routeNames []string
	)
	for _, r := range routes {
		for _, u := range r.Utterances {
			texts = append(texts, u)
			routeNames = append(routeNames, r.Name)
		}
	}
	if len(texts) == 0 || embedder == nil {
		return &SemanticMatcher{embedder: embedder, threshold: threshold}, nil
	}

	vecs, err := embedder.Embed(ctx, texts)
	if err != nil {
		return nil, fmt.Errorf("embed route utterances: %w", err)
	}
	samples := make([]routeSample, len(vecs))
	for i, v := range vecs {
		samples[i] = routeSample{
			routeName: routeNames[i],
			vec:       l2Normalize(v),
		}
	}
	return &SemanticMatcher{
		embedder:  embedder,
		threshold: threshold,
		samples:   samples,
	}, nil
}

// Match 返回最高相似度命中的 Route 名和相似度；未达到 threshold 时 ok=false。
func (m *SemanticMatcher) Match(ctx context.Context, query string) (routeName string, score float64, ok bool, err error) {
	if m == nil || m.embedder == nil || len(m.samples) == 0 {
		return "", 0, false, nil
	}
	vecs, err := m.embedder.Embed(ctx, []string{query})
	if err != nil {
		return "", 0, false, err
	}
	qv := l2Normalize(vecs[0])

	bestScore := -1.0
	bestRoute := ""
	for _, s := range m.samples {
		sim := dot(qv, s.vec)
		if sim > bestScore {
			bestScore = sim
			bestRoute = s.routeName
		}
	}
	if bestScore >= m.threshold {
		return bestRoute, bestScore, true, nil
	}
	return "", bestScore, false, nil
}

func l2Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := math.Sqrt(sum)
	if norm == 0 {
		return v
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / norm)
	}
	return out
}

func dot(a, b []float32) float64 {
	n := min(len(a), len(b))
	var s float64
	for i := range n {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}
