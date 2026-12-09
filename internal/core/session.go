package core

import (
	"sync"
	"time"

	"github.com/kackerx/kx/internal/schema"
)

func NewSession(id, workDir string) *Session {
	return &Session{
		ID:        id,
		WorkDir:   workDir,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		history:   make(schema.Messages, 0),
	}
}

type Session struct {
	ID        string
	WorkDir   string
	CreatedAt time.Time
	UpdatedAt time.Time

	// 统计消耗
	TotalPromptTokens     int64
	TotalCompletionTokens int64
	TotalCostCNY          float64

	history schema.Messages
	mu      sync.RWMutex
}

func (s *Session) RecordUsage(prompt, completion int64, cost float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TotalPromptTokens += prompt
	s.TotalCompletionTokens += completion
	s.TotalCostCNY += cost
}

func (s *Session) Append(msgs ...*schema.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.history = append(s.history, msgs...)
	s.UpdatedAt = time.Now()

	// 持久化
	// s.SaveToDisk()
}

func (s *Session) GetWorkingMemory(limit int) schema.Messages {
	s.mu.RLock()
	defer s.mu.RUnlock()

	total := len(s.history)
	if total <= limit || limit <= 0 {
		res := make(schema.Messages, total)
		copy(res, s.history)
		return res
	}

	// 最近limit条
	res := make(schema.Messages, limit)
	copy(res, s.history[total-limit:])

	for len(res) > 0 {
		if res[0].IsTool() {
			res = res[1:]
		} else {
			break
		}
	}

	return res
}

func (s *Session) GetHistory() schema.Messages {
	return s.history
}

type SessionManager struct {
	sessions map[string]*Session
	mu       sync.RWMutex
}

var DefaultSessionManager = &SessionManager{sessions: make(map[string]*Session)}

func (sm *SessionManager) GetOrCreate(id string, workDir string) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sess, exist := sm.sessions[id]; exist {
		return sess
	}

	session := NewSession(id, workDir)
	sm.sessions[id] = session
	return session
}
