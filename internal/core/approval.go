package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
)

type ApprovalAction string

const (
	ApprovalStatusReject ApprovalAction = "reject"
	ApprovalStatusAggre  ApprovalAction = "aggre"
)

type ApprovalResult struct {
	Status ApprovalAction
	Reason string
}

type ApprovalManager struct {
	pendingTask map[string]chan ApprovalResult

	mu sync.RWMutex
}

func (a *ApprovalManager) ResolveApprove(ctx context.Context, taskID string, action ApprovalAction, reason string) {
	slog.Info("resolve for approval", "id", taskID, "action", action, "reason", reason)
	a.mu.RLock()
	taskCh, exist := a.pendingTask[taskID]
	a.mu.RUnlock()

	approvalAction := ApprovalStatusReject
	if action == "aggre" {
		approvalAction = ApprovalStatusAggre
	}
	if exist {
		select {
		case taskCh <- ApprovalResult{Status: approvalAction, Reason: reason}:
		case <-ctx.Done():
			return
		}
	} else {
		slog.Warn("task not found")
	}
}

var DefaultApprovalManager = &ApprovalManager{pendingTask: make(map[string]chan ApprovalResult)}

func (a *ApprovalManager) WaitApproval(ctx context.Context, taskID, toolName, args string, reporter Reporter) (bool, string) {
	slog.Info("wait for approval")
	ch := make(chan ApprovalResult, 1)

	a.mu.Lock()
	a.pendingTask[taskID] = ch
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.pendingTask, taskID)
		a.mu.Unlock()
	}()

	reporter.OnMessage(context.Background(), fmt.Sprintf("task: %s, pending toolName: %s, args: %s", taskID, toolName, args))
	var result ApprovalResult
	select {
	case <-ctx.Done():
		return false, "canceled"
	case result = <-ch:
	}

	return result.Status == ApprovalStatusAggre, result.Reason
}
