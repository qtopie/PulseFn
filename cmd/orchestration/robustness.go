package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

type claimCheckRef struct {
	ClaimCheck bool   `json:"_claimCheck"`
	Key        string `json:"key"`
	Size       int    `json:"size"`
}

func (e *Engine) trackWaiting(execID string) {
	e.mu.Lock()
	e.waitingExecs[execID] = struct{}{}
	e.mu.Unlock()
}

func (e *Engine) untrackWaiting(execID string) {
	e.mu.Lock()
	delete(e.waitingExecs, execID)
	e.mu.Unlock()
}

func (e *Engine) offloadIfLarge(ctx context.Context, execID string, data json.RawMessage) json.RawMessage {
	if e.objectStore == nil || e.claimCheckBytes <= 0 || len(data) <= e.claimCheckBytes {
		return data
	}
	key := fmt.Sprintf("claim-%s-%d", execID, e.seq.Add(1))
	if err := e.objectStore.PutObject(ctx, key, data); err != nil {
		if e.logger != nil {
			e.logger.Warn("claim-check offload failed, keeping inline", "execId", execID, "err", err)
		}
		return data
	}
	ref, _ := json.Marshal(claimCheckRef{
		ClaimCheck: true,
		Key:        key,
		Size:       len(data),
	})
	return ref
}

func (e *Engine) resolveClaimCheck(ctx context.Context, data json.RawMessage) (json.RawMessage, error) {
	if e.objectStore == nil || len(data) == 0 {
		return data, nil
	}
	var ref claimCheckRef
	if err := json.Unmarshal(data, &ref); err != nil || !ref.ClaimCheck || ref.Key == "" {
		return data, nil
	}
	raw, err := e.objectStore.GetObject(ctx, ref.Key)
	if err != nil {
		return nil, fmt.Errorf("resolve claim-check %q: %w", ref.Key, err)
	}
	return json.RawMessage(raw), nil
}

// SweepTimedOutCallbacks checks tracked WaitingCallback executions, marks expired ones Failed
// using ETag optimistic locking, and publishes a dead-letter event to e.dlqTopic.
func (e *Engine) SweepTimedOutCallbacks(ctx context.Context, now time.Time) (int, error) {
	e.mu.RLock()
	ids := make([]string, 0, len(e.waitingExecs))
	for id := range e.waitingExecs {
		ids = append(ids, id)
	}
	e.mu.RUnlock()

	swept := 0
	for _, id := range ids {
		var rec workflow.ExecutionRecord
		ok, etag, err := e.store.GetStateWithETag(ctx, executionKeyPrefix+id, &rec)
		if err != nil || !ok {
			continue
		}
		if rec.Status != workflow.StatusWaitingCallback {
			e.untrackWaiting(id)
			continue
		}
		if rec.CallbackDeadline == nil || !now.After(*rec.CallbackDeadline) {
			continue
		}

		rec.Status = workflow.StatusFailed
		rec.Error = "callback timeout"
		rec.TaskToken = ""
		rec.CallbackDeadline = nil
		if err := e.saveExecutionWithETag(ctx, &rec, etag); err != nil {
			if e.logger != nil {
				e.logger.Warn("sweeper ETag conflict or save failed", "execId", id, "err", err)
			}
			continue
		}
		e.untrackWaiting(id)
		swept++

		if e.pubsub != nil && e.dlqTopic != "" {
			dlqEvent := map[string]any{
				"executionId":  rec.ID,
				"workflowName": rec.WorkflowName,
				"state":        rec.CurrentState,
				"error":        rec.Error,
				"failedAt":     now.UTC().Format(time.RFC3339),
			}
			if pubErr := e.pubsub.PublishEvent(ctx, e.dlqTopic, dlqEvent); pubErr != nil && e.logger != nil {
				e.logger.Error("failed to publish DLQ event", "execId", rec.ID, "err", pubErr)
			}
		}
	}
	return swept, nil
}

// TriggerCronWorkflows evaluates registered workflows with a 5-field Cron schedule
// and starts executions for any whose schedule matches now (at most once per minute).
func (e *Engine) TriggerCronWorkflows(ctx context.Context, now time.Time) (int, error) {
	minuteKey := now.UTC().Format("2006-01-02T15:04")
	e.mu.Lock()
	if e.lastCronMinute == minuteKey {
		e.mu.Unlock()
		return 0, nil
	}
	e.lastCronMinute = minuteKey
	candidates := make([]workflow.WorkflowSpec, 0, len(e.cronWorkflows))
	for _, wf := range e.cronWorkflows {
		candidates = append(candidates, wf)
	}
	e.mu.Unlock()

	triggered := 0
	for _, wf := range candidates {
		if matchCron(wf.Schedule, now.UTC()) {
			if _, err := e.StartExecution(ctx, wf.Name, json.RawMessage(`{}`)); err != nil {
				if e.logger != nil {
					e.logger.Error("cron workflow execution failed", "workflow", wf.Name, "err", err)
				}
				continue
			}
			triggered++
		}
	}
	return triggered, nil
}

// StartBackgroundLoops starts the callback timeout sweeper and cron trigger goroutine.
func (e *Engine) StartBackgroundLoops(ctx context.Context, sweepInterval time.Duration) {
	if sweepInterval <= 0 {
		sweepInterval = 10 * time.Second
	}
	go func() {
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case t := <-ticker.C:
				_, _ = e.SweepTimedOutCallbacks(ctx, t)
				_, _ = e.TriggerCronWorkflows(ctx, t)
			}
		}
	}()
}

func matchCron(expr string, t time.Time) bool {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return false
	}
	vals := []int{t.Minute(), t.Hour(), t.Day(), int(t.Month()), int(t.Weekday())}
	for i, f := range fields {
		if !matchCronField(f, vals[i]) {
			return false
		}
	}
	return true
}

func matchCronField(field string, val int) bool {
	if field == "*" {
		return true
	}
	if strings.HasPrefix(field, "*/") {
		step, err := strconv.Atoi(strings.TrimPrefix(field, "*/"))
		return err == nil && step > 0 && val%step == 0
	}
	for _, part := range strings.Split(field, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err == nil && n == val {
			return true
		}
	}
	return false
}
