package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type traceKey struct{}

type Span struct {
	Name       string         `json:"name,omitempty"`
	StartAt    time.Time      `json:"start_at,omitempty"`
	EndAt      time.Time      `json:"end_at,omitempty"`
	DurationMs int64          `json:"duration_ms,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`
	Children   []*Span        `json:"children,omitempty"`

	mu sync.Mutex
}

func ExportToFile(rootSpan *Span, workDir, sessionID string) error {
	traceDir := filepath.Join(workDir, "traces")
	os.MkdirAll(traceDir, 0755)

	fileName := filepath.Join(traceDir, fmt.Sprintf("trace_%s_%d.json", sessionID, time.Now().Unix()))

	data, err := json.MarshalIndent(rootSpan, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(fileName, data, 0644)
}

func (s *Span) Attribute(key string, value any) {
	s.mu.Lock()
	s.Attributes[key] = value
	s.mu.Unlock()
}

func (s *Span) EndSpan() {
	s.EndAt = time.Now()
	s.DurationMs = time.Since(s.StartAt).Milliseconds()
}

func StartSpan(ctx context.Context, name string) (context.Context, *Span) {
	span := &Span{
		Name:       name,
		StartAt:    time.Now(),
		Attributes: map[string]any{},
		Children:   []*Span{},
	}

	if parent, exist := ctx.Value(traceKey{}).(*Span); exist {
		parent.mu.Lock()
		parent.Children = append(parent.Children, span)
		parent.mu.Unlock()
	}

	newCtx := context.WithValue(ctx, traceKey{}, span)
	return newCtx, span
}
