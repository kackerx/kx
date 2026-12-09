package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// Reranker 抽象 Cross-Encoder 精排接口（线上接 BGE/Qwen Reranker，单测可 Mock）。
type Reranker interface {
	Rerank(ctx context.Context, query string, candidates []SearchHit, topN int, minScore float64) ([]SearchHit, error)
}

// SiliconFlowReranker 调用硅基流动 /v1/rerank 接口（默认 BAAI/bge-reranker-v2-m3）。
type SiliconFlowReranker struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

func NewSiliconFlowReranker(model string) (*SiliconFlowReranker, error) {
	apiKey := os.Getenv("SILICONFLOW_API_KEY")
	if apiKey == "" {
		return nil, fmt.Errorf("SILICONFLOW_API_KEY 未配置")
	}
	if model == "" {
		model = "BAAI/bge-reranker-v2-m3"
	}
	return &SiliconFlowReranker{
		baseURL: "https://api.siliconflow.cn/v1/rerank",
		apiKey:  apiKey,
		model:   model,
		client:  &http.Client{Timeout: 30 * time.Second},
	}, nil
}

type rerankRequest struct {
	Model           string   `json:"model"`
	Query           string   `json:"query"`
	Documents       []string `json:"documents"`
	TopN            int      `json:"top_n,omitempty"`
	ReturnDocuments bool     `json:"return_documents"`
}

type rerankResponse struct {
	Results []struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
	} `json:"results"`
	Message string `json:"message,omitempty"`
}

// Rerank 对粗排候选做 Cross-Encoder 深度交叉打分，并按 minScore 阈值剔除无关噪音。
func (r *SiliconFlowReranker) Rerank(ctx context.Context, query string, candidates []SearchHit, topN int, minScore float64) ([]SearchHit, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if topN <= 0 || topN > len(candidates) {
		topN = len(candidates)
	}

	// 将章节标题与完整父块内容送入 Cross-Encoder，让模型看到完整上下文再打分。
	docs := make([]string, len(candidates))
	for i, c := range candidates {
		docs[i] = fmt.Sprintf("[%s]\n%s", c.Heading, c.ParentContent)
	}

	body, err := json.Marshal(rerankRequest{
		Model:           r.model,
		Query:           query,
		Documents:       docs,
		TopN:            topN,
		ReturnDocuments: false,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal rerank request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("new rerank request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call rerank api: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read rerank response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rerank api status %d: %s", resp.StatusCode, string(respBytes))
	}

	var parsed rerankResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal rerank response: %w", err)
	}

	out := make([]SearchHit, 0, len(parsed.Results))
	for _, item := range parsed.Results {
		if item.Index < 0 || item.Index >= len(candidates) {
			continue
		}
		if item.RelevanceScore < minScore {
			continue
		}
		hit := candidates[item.Index]
		hit.Score = item.RelevanceScore
		hit.Source = "rerank"
		out = append(out, hit)
	}
	return out, nil
}
