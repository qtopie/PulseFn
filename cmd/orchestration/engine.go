package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

const (
	workflowKeyPrefix  = "wf:"
	executionKeyPrefix = "exec:"
	maxResponseBytes   = 4 << 20 // 4 MiB
)

// Engine executes Step Functions workflows with state persisted in Dapr.
type Engine struct {
	store                  workflow.StateStore
	pubsub                 workflow.EventPublisher
	objectStore            workflow.ObjectStore
	httpClient             *http.Client
	seq                    atomic.Uint64
	allowLocalTasks        bool
	claimCheckBytes        int
	defaultCallbackTimeout time.Duration
	dlqTopic               string
	mu                     sync.RWMutex
	waitingExecs           map[string]struct{}
	cronWorkflows          map[string]workflow.WorkflowSpec
	lastCronMinute         string
	logger                 *slog.Logger
}

// NewEngine creates a Dapr-backed Step Functions orchestration Engine.
func NewEngine(store workflow.StateStore, pubsub workflow.EventPublisher, logger *slog.Logger) *Engine {
	claimBytes := 65536
	if raw := os.Getenv("ORCHESTRATION_CLAIM_CHECK_BYTES"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			claimBytes = v
		}
	}
	cbTimeout := 5 * time.Minute
	if raw := os.Getenv("ORCHESTRATION_CALLBACK_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			cbTimeout = d
		}
	}
	dlq := os.Getenv("ORCHESTRATION_DLQ_TOPIC")
	if dlq == "" {
		dlq = "workflow-dlq"
	}
	var objStore workflow.ObjectStore
	if osImpl, ok := store.(workflow.ObjectStore); ok {
		objStore = osImpl
	}
	return &Engine{
		store:                  store,
		pubsub:                 pubsub,
		objectStore:            objStore,
		httpClient:             &http.Client{Timeout: 30 * time.Second},
		allowLocalTasks:        strings.EqualFold(os.Getenv("PULSEFN_ALLOW_LOCAL_TASKS"), "true"),
		claimCheckBytes:        claimBytes,
		defaultCallbackTimeout: cbTimeout,
		dlqTopic:               dlq,
		waitingExecs:           make(map[string]struct{}),
		cronWorkflows:          make(map[string]workflow.WorkflowSpec),
		logger:                 logger,
	}
}

// SetObjectStore configures an external ObjectStore for Claim-Check offloading.
func (e *Engine) SetObjectStore(os workflow.ObjectStore) {
	e.objectStore = os
}

// SetClaimCheckBytes configures the byte threshold for Claim-Check payload offloading.
func (e *Engine) SetClaimCheckBytes(limit int) {
	e.claimCheckBytes = limit
}

// SetDefaultCallbackTimeout configures the fallback callback deadline duration.
func (e *Engine) SetDefaultCallbackTimeout(d time.Duration) {
	e.defaultCallbackTimeout = d
}

// SetDLQTopic configures the Dapr PubSub topic for timed-out/dead-lettered executions.
func (e *Engine) SetDLQTopic(topic string) {
	e.dlqTopic = topic
}

// SetAllowLocalTasks configures whether loopback/local Task URLs are permitted (for unit tests).
func (e *Engine) SetAllowLocalTasks(allow bool) {
	e.allowLocalTasks = allow
}

// RegisterWorkflow validates and persists a workflow definition in Dapr statestore.
func (e *Engine) RegisterWorkflow(ctx context.Context, wf workflow.WorkflowSpec) error {
	if err := workflow.ValidateWorkflow(wf); err != nil {
		return err
	}
	if err := e.store.SaveState(ctx, workflowKeyPrefix+wf.Name, wf); err != nil {
		return err
	}
	e.mu.Lock()
	if wf.Schedule != "" {
		e.cronWorkflows[wf.Name] = wf
	} else {
		delete(e.cronWorkflows, wf.Name)
	}
	e.mu.Unlock()
	return nil
}

// GetWorkflow retrieves a workflow definition from Dapr statestore.
func (e *Engine) GetWorkflow(ctx context.Context, name string) (workflow.WorkflowSpec, bool, error) {
	var wf workflow.WorkflowSpec
	ok, err := e.store.GetState(ctx, workflowKeyPrefix+name, &wf)
	return wf, ok, err
}

// GetExecution retrieves an execution record from Dapr statestore.
func (e *Engine) GetExecution(ctx context.Context, id string) (workflow.ExecutionRecord, bool, error) {
	var rec workflow.ExecutionRecord
	ok, err := e.store.GetState(ctx, executionKeyPrefix+id, &rec)
	return rec, ok, err
}

// StartExecution creates a new execution record and drives it until completion,
// failure, or an async callback pause.
func (e *Engine) StartExecution(ctx context.Context, workflowName string, input json.RawMessage) (workflow.ExecutionRecord, error) {
	wf, ok, err := e.GetWorkflow(ctx, workflowName)
	if err != nil {
		return workflow.ExecutionRecord{}, err
	}
	if !ok {
		return workflow.ExecutionRecord{}, fmt.Errorf("workflow %q not found", workflowName)
	}
	if len(bytes.TrimSpace(input)) == 0 {
		input = json.RawMessage(`{}`)
	}

	now := time.Now().UTC()
	id := fmt.Sprintf("exec-%d-%d", now.UnixMilli(), e.seq.Add(1))
	rec := workflow.ExecutionRecord{
		ID:           id,
		WorkflowName: wf.Name,
		Status:       workflow.StatusRunning,
		CurrentState: wf.StartAt,
		Input:        e.offloadIfLarge(ctx, id, input),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := e.saveExecution(ctx, &rec); err != nil {
		return workflow.ExecutionRecord{}, err
	}

	if err := e.advanceExecution(ctx, &wf, &rec, input); err != nil {
		return workflow.ExecutionRecord{}, err
	}
	return rec, nil
}

// HandleCallback resumes an execution paused at an async Task state using Dapr ETag optimistic locking.
func (e *Engine) HandleCallback(ctx context.Context, execID, taskToken string, output json.RawMessage, errMsg string) (workflow.ExecutionRecord, error) {
	rec := workflow.ExecutionRecord{}
	ok, etag, err := e.store.GetStateWithETag(ctx, executionKeyPrefix+execID, &rec)
	if err != nil {
		return workflow.ExecutionRecord{}, err
	}
	if !ok {
		return workflow.ExecutionRecord{}, fmt.Errorf("execution %q not found", execID)
	}
	if rec.Status != workflow.StatusWaitingCallback {
		return workflow.ExecutionRecord{}, fmt.Errorf("execution %q is in status %q, not WaitingCallback", execID, rec.Status)
	}
	if taskToken == "" || rec.TaskToken != taskToken {
		return workflow.ExecutionRecord{}, errors.New("invalid taskToken")
	}

	wf, ok, err := e.GetWorkflow(ctx, rec.WorkflowName)
	if err != nil {
		return workflow.ExecutionRecord{}, err
	}
	if !ok {
		return workflow.ExecutionRecord{}, fmt.Errorf("workflow %q not found", rec.WorkflowName)
	}

	st := wf.States[rec.CurrentState]
	now := time.Now().UTC()
	if errMsg != "" {
		rec.History = append(rec.History, workflow.StepRecord{
			State:      rec.CurrentState,
			Type:       st.Type,
			Status:     "Failed",
			StartedAt:  rec.UpdatedAt,
			FinishedAt: now,
			Error:      errMsg,
		})
		if len(st.Catch) > 0 {
			rec.TaskToken = ""
			rec.Status = workflow.StatusRunning
			rec.CurrentState = st.Catch[0].Next
			if err := e.saveExecutionWithETag(ctx, &rec, etag); err != nil {
				return workflow.ExecutionRecord{}, err
			}
			errPayload, _ := json.Marshal(map[string]string{"error": errMsg})
			if err := e.advanceExecution(ctx, &wf, &rec, errPayload); err != nil {
				return workflow.ExecutionRecord{}, err
			}
			return rec, nil
		}
		rec.TaskToken = ""
		rec.Status = workflow.StatusFailed
		rec.Error = errMsg
		if err := e.saveExecutionWithETag(ctx, &rec, etag); err != nil {
			return workflow.ExecutionRecord{}, err
		}
		return rec, nil
	}

	if len(bytes.TrimSpace(output)) == 0 {
		output = json.RawMessage(`{}`)
	}
	rec.History = append(rec.History, workflow.StepRecord{
		State:      rec.CurrentState,
		Type:       st.Type,
		Status:     "Succeeded",
		StartedAt:  rec.UpdatedAt,
		FinishedAt: now,
		Output:     output,
	})
	rec.TaskToken = ""
	rec.CallbackDeadline = nil
	rec.Status = workflow.StatusRunning
	e.untrackWaiting(execID)

	if st.End || st.Next == "" {
		rec.Status = workflow.StatusSucceeded
		rec.CurrentState = ""
		rec.Output = output
		if err := e.saveExecutionWithETag(ctx, &rec, etag); err != nil {
			return workflow.ExecutionRecord{}, err
		}
		return rec, nil
	}

	rec.CurrentState = st.Next
	if err := e.saveExecutionWithETag(ctx, &rec, etag); err != nil {
		return workflow.ExecutionRecord{}, err
	}
	if err := e.advanceExecution(ctx, &wf, &rec, output); err != nil {
		return workflow.ExecutionRecord{}, err
	}
	return rec, nil
}

func (e *Engine) advanceExecution(ctx context.Context, wf *workflow.WorkflowSpec, rec *workflow.ExecutionRecord, payload json.RawMessage) error {
	curr := payload
	for rec.CurrentState != "" && rec.Status == workflow.StatusRunning {
		st, ok := wf.States[rec.CurrentState]
		if !ok {
			rec.Status = workflow.StatusFailed
			rec.Error = fmt.Sprintf("state %q not found", rec.CurrentState)
			return e.saveExecution(ctx, rec)
		}

		started := time.Now().UTC()
		resolvedCurr, err := e.resolveClaimCheck(ctx, curr)
		if err != nil {
			rec.Status = workflow.StatusFailed
			rec.Error = err.Error()
			return e.saveExecution(ctx, rec)
		}
		nextState, nextPayload, paused, stepErr := e.executeState(ctx, rec, rec.CurrentState, st, resolvedCurr)
		finished := time.Now().UTC()

		if paused {
			return e.saveExecution(ctx, rec)
		}

		if stepErr != nil {
			rec.History = append(rec.History, workflow.StepRecord{
				State:      rec.CurrentState,
				Type:       st.Type,
				Status:     "Failed",
				StartedAt:  started,
				FinishedAt: finished,
				Error:      stepErr.Error(),
			})
			if len(st.Catch) > 0 {
				rec.CurrentState = st.Catch[0].Next
				curr, _ = json.Marshal(map[string]string{"error": stepErr.Error()})
				if err := e.saveExecution(ctx, rec); err != nil {
					return err
				}
				continue
			}
			rec.Status = workflow.StatusFailed
			rec.Error = stepErr.Error()
			return e.saveExecution(ctx, rec)
		}

		rec.History = append(rec.History, workflow.StepRecord{
			State:      rec.CurrentState,
			Type:       st.Type,
			Status:     "Succeeded",
			StartedAt:  started,
			FinishedAt: finished,
			Output:     nextPayload,
		})
		curr = nextPayload

		if st.Type == workflow.StateSucceed || st.End || nextState == "" {
			rec.Status = workflow.StatusSucceeded
			rec.CurrentState = ""
			rec.Output = e.offloadIfLarge(ctx, rec.ID, curr)
			return e.saveExecution(ctx, rec)
		}
		rec.CurrentState = nextState
		if err := e.saveExecution(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) executeState(ctx context.Context, rec *workflow.ExecutionRecord, name string, st workflow.StateSpec, input json.RawMessage) (string, json.RawMessage, bool, error) {
	switch st.Type {
	case workflow.StatePass:
		out := input
		if len(st.Result) > 0 {
			out = st.Result
		}
		return st.Next, out, false, nil

	case workflow.StateSucceed:
		return "", input, false, nil

	case workflow.StateFail:
		msg := st.Error
		if st.Cause != "" {
			msg = fmt.Sprintf("%s: %s", st.Error, st.Cause)
		}
		if msg == "" {
			msg = "workflow failed at Fail state"
		}
		return "", nil, false, errors.New(msg)

	case workflow.StateWait:
		if st.Seconds > 0 {
			timer := time.NewTimer(time.Duration(st.Seconds) * time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return "", nil, false, ctx.Err()
			}
		}
		return st.Next, input, false, nil

	case workflow.StateChoice:
		next, err := evaluateChoices(st, input)
		if err != nil {
			return "", nil, false, err
		}
		return next, input, false, nil

	case workflow.StateParallel:
		out, err := e.executeParallel(ctx, st.Branches, input)
		if err != nil {
			return "", nil, false, err
		}
		return st.Next, out, false, nil

	case workflow.StateTask:
		if st.Mode == "async" {
			token := fmt.Sprintf("tok-%s-%d", rec.ID, e.seq.Add(1))
			rec.Status = workflow.StatusWaitingCallback
			rec.TaskToken = token
			timeout := e.defaultCallbackTimeout
			if st.TimeoutSeconds > 0 {
				timeout = time.Duration(st.TimeoutSeconds) * time.Second
			}
			if timeout > 0 {
				dl := time.Now().UTC().Add(timeout)
				rec.CallbackDeadline = &dl
			}
			event := map[string]any{
				"executionId": rec.ID,
				"taskToken":   token,
				"state":       name,
				"input":       json.RawMessage(input),
			}
			if err := e.pubsub.PublishEvent(ctx, st.Topic, event); err != nil {
				rec.Status = workflow.StatusRunning
				rec.TaskToken = ""
				rec.CallbackDeadline = nil
				return "", nil, false, err
			}
			e.trackWaiting(rec.ID)
			return "", nil, true, nil
		}
		out, err := e.invokeTaskWithRetry(ctx, st, input)
		if err != nil {
			return "", nil, false, err
		}
		return st.Next, out, false, nil

	default:
		return "", nil, false, fmt.Errorf("unsupported state type %q", st.Type)
	}
}

func (e *Engine) invokeTaskWithRetry(ctx context.Context, st workflow.StateSpec, input json.RawMessage) (json.RawMessage, error) {
	maxAttempts := 1
	interval := time.Second
	backoff := 2.0
	if len(st.Retry) > 0 {
		if st.Retry[0].MaxAttempts > 0 {
			maxAttempts = 1 + st.Retry[0].MaxAttempts
		}
		if st.Retry[0].IntervalSeconds > 0 {
			interval = time.Duration(st.Retry[0].IntervalSeconds) * time.Second
		}
		if st.Retry[0].BackoffRate > 0 {
			backoff = st.Retry[0].BackoffRate
		}
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			wait := time.Duration(float64(interval) * math.Pow(backoff, float64(attempt-1)))
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}
		out, err := e.invokeHTTP(ctx, st, input)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (e *Engine) validateTaskURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("invalid task resource URL %q: only http/https schemes are allowed", rawURL)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("invalid task resource URL %q: missing host", rawURL)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("blocked SSRF target %q: link-local/unspecified IP is disallowed", rawURL)
		}
		if !e.allowLocalTasks && ip.IsLoopback() {
			return fmt.Errorf("blocked SSRF target %q: loopback IP is disallowed", rawURL)
		}
	}
	if !e.allowLocalTasks && strings.EqualFold(host, "localhost") {
		return fmt.Errorf("blocked SSRF target %q: localhost is disallowed", rawURL)
	}
	return nil
}

func (e *Engine) invokeHTTP(ctx context.Context, st workflow.StateSpec, payload json.RawMessage) (json.RawMessage, error) {
	if err := e.validateTaskURL(st.Resource); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.Resource, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.EqualFold(st.Protocol, "cloudevents") {
		evType := st.EventType
		if evType == "" {
			evType = "pulsefn.workflow.task"
		}
		evSource := st.EventSource
		if evSource == "" {
			evSource = "pulsefn/orchestration"
		}
		req.Header.Set("Ce-Specversion", "1.0")
		req.Header.Set("Ce-Id", fmt.Sprintf("ce-%d-%d", time.Now().UnixNano(), e.seq.Add(1)))
		req.Header.Set("Ce-Type", evType)
		req.Header.Set("Ce-Source", evSource)
	}

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("task %s returned status %d: %s", st.Resource, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(trimmed) {
		wrapped, _ := json.Marshal(map[string]string{"raw": string(trimmed)})
		return wrapped, nil
	}
	return trimmed, nil
}

func (e *Engine) executeParallel(ctx context.Context, branches []workflow.BranchSpec, input json.RawMessage) (json.RawMessage, error) {
	results := make([]json.RawMessage, len(branches))
	errs := make([]error, len(branches))
	var wg sync.WaitGroup

	for i, br := range branches {
		wg.Add(1)
		go func(idx int, b workflow.BranchSpec) {
			defer wg.Done()
			subWf := workflow.WorkflowSpec{
				Name:    fmt.Sprintf("branch-%d", idx),
				StartAt: b.StartAt,
				States:  b.States,
			}
			subRec := workflow.ExecutionRecord{
				ID:           fmt.Sprintf("branch-%d", idx),
				Status:       workflow.StatusRunning,
				CurrentState: b.StartAt,
			}
			e.advanceBranch(ctx, &subWf, &subRec, input)
			if subRec.Status == workflow.StatusFailed {
				errs[idx] = errors.New(subRec.Error)
				return
			}
			results[idx] = subRec.Output
		}(i, br)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("parallel branch[%d] failed: %w", i, err)
		}
	}
	return json.Marshal(results)
}

func (e *Engine) advanceBranch(ctx context.Context, wf *workflow.WorkflowSpec, rec *workflow.ExecutionRecord, input json.RawMessage) {
	curr := input
	for rec.CurrentState != "" && rec.Status == workflow.StatusRunning {
		st, ok := wf.States[rec.CurrentState]
		if !ok {
			rec.Status = workflow.StatusFailed
			rec.Error = fmt.Sprintf("state %q not found", rec.CurrentState)
			return
		}
		nextState, nextPayload, _, err := e.executeState(ctx, rec, rec.CurrentState, st, curr)
		if err != nil {
			rec.Status = workflow.StatusFailed
			rec.Error = err.Error()
			return
		}
		curr = nextPayload
		if st.Type == workflow.StateSucceed || st.End || nextState == "" {
			rec.Status = workflow.StatusSucceeded
			rec.Output = curr
			return
		}
		rec.CurrentState = nextState
	}
}

func evaluateChoices(st workflow.StateSpec, input json.RawMessage) (string, error) {
	var data map[string]any
	_ = json.Unmarshal(input, &data)

	for _, ch := range st.Choices {
		val, ok := lookupJSONField(data, ch.Variable)
		if !ok {
			continue
		}
		if ch.StringEquals != nil {
			if s, isStr := val.(string); isStr && s == *ch.StringEquals {
				return ch.Next, nil
			}
		}
		if ch.NumericGreaterThan != nil {
			if n, isNum := val.(float64); isNum && n > *ch.NumericGreaterThan {
				return ch.Next, nil
			}
		}
		if ch.NumericLessThan != nil {
			if n, isNum := val.(float64); isNum && n < *ch.NumericLessThan {
				return ch.Next, nil
			}
		}
		if ch.BooleanEquals != nil {
			if b, isBool := val.(bool); isBool && b == *ch.BooleanEquals {
				return ch.Next, nil
			}
		}
	}

	if st.Default != "" {
		return st.Default, nil
	}
	return "", errors.New("choice state matched no rule and has no default")
}

func lookupJSONField(data map[string]any, path string) (any, bool) {
	if data == nil {
		return nil, false
	}
	trimmed := strings.TrimPrefix(path, "$.")
	parts := strings.Split(trimmed, ".")
	var curr any = data
	for _, p := range parts {
		m, ok := curr.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[p]
		if !exists {
			return nil, false
		}
		curr = v
	}
	return curr, true
}

func (e *Engine) saveExecution(ctx context.Context, rec *workflow.ExecutionRecord) error {
	rec.UpdatedAt = time.Now().UTC()
	return e.store.SaveState(ctx, executionKeyPrefix+rec.ID, rec)
}

func (e *Engine) saveExecutionWithETag(ctx context.Context, rec *workflow.ExecutionRecord, etag string) error {
	rec.UpdatedAt = time.Now().UTC()
	return e.store.SaveStateWithETag(ctx, executionKeyPrefix+rec.ID, rec, etag)
}

func redactExecution(rec workflow.ExecutionRecord) workflow.ExecutionRecord {
	rec.TaskToken = ""
	return rec
}

// Handler returns the HTTP handler for the orchestration engine.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/workflows", e.handleRegisterWorkflow)
	mux.HandleFunc("GET /v1/workflows/{name}", e.handleGetWorkflow)
	mux.HandleFunc("POST /v1/workflows/{name}/executions", e.handleStartExecution)
	mux.HandleFunc("GET /v1/executions/{id}", e.handleGetExecution)
	mux.HandleFunc("POST /v1/executions/{id}/callback", e.handleCallback)
	return mux
}

func (e *Engine) handleRegisterWorkflow(w http.ResponseWriter, r *http.Request) {
	var wf workflow.WorkflowSpec
	if err := json.NewDecoder(r.Body).Decode(&wf); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := e.RegisterWorkflow(r.Context(), wf); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "registered", "name": wf.Name})
}

func (e *Engine) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	wf, ok, err := e.GetWorkflow(r.Context(), r.PathValue("name"))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "workflow not found")
		return
	}
	writeJSON(w, http.StatusOK, wf)
}

func (e *Engine) handleStartExecution(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxResponseBytes))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := e.StartExecution(r.Context(), r.PathValue("name"), raw)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, redactExecution(rec))
}

func (e *Engine) handleGetExecution(w http.ResponseWriter, r *http.Request) {
	rec, ok, err := e.GetExecution(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "execution not found")
		return
	}
	writeJSON(w, http.StatusOK, redactExecution(rec))
}

func (e *Engine) handleCallback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TaskToken string          `json:"taskToken"`
		Output    json.RawMessage `json:"output"`
		Error     string          `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := e.HandleCallback(r.Context(), r.PathValue("id"), req.TaskToken, req.Output, req.Error)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, redactExecution(rec))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
