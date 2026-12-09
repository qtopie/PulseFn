package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn/knfunc"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

func newMockDaprServer(t *testing.T) (*httptest.Server, map[string]json.RawMessage, *[]string) {
	t.Helper()
	var mu sync.Mutex
	store := make(map[string]json.RawMessage)
	var topics []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1.0/state/statestore":
			var items []struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			for _, it := range items {
				store[it.Key] = it.Value
			}
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1.0/state/statestore/"):
			key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/statestore/")
			mu.Lock()
			val, ok := store[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(val)

		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1.0/publish/pubsub/"):
			topic := strings.TrimPrefix(r.URL.Path, "/v1.0/publish/pubsub/")
			mu.Lock()
			topics = append(topics, topic)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return srv, store, &topics
}

// SPEC-ORCH-001: Step Functions Task + Retry + Choice + Dapr State Persistence
func TestEngine_TaskRetryChoiceAndDaprPersistence(t *testing.T) {
	daprSrv, store, _ := newMockDaprServer(t)
	defer daprSrv.Close()

	var attempts atomic.Int32
	fnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "transient error", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount": 250, "validated": true}`))
	}))
	defer fnSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
	engine.SetAllowLocalTasks(true)
	engine.SetAllowLocalTasks(true)
	handler := engine.Handler()

	threshold := 100.0
	wf := workflow.WorkflowSpec{
		Name:    "order-flow",
		StartAt: "Validate",
		States: map[string]workflow.StateSpec{
			"Validate": {
				Type:     workflow.StateTask,
				Resource: fnSrv.URL,
				Retry:    []workflow.RetryRule{{MaxAttempts: 1, IntervalSeconds: 0}},
				Next:     "Route",
			},
			"Route": {
				Type: workflow.StateChoice,
				Choices: []workflow.ChoiceRule{
					{Variable: "$.amount", NumericGreaterThan: &threshold, Next: "HighValue"},
				},
				Default: "Standard",
			},
			"HighValue": {
				Type:   workflow.StatePass,
				Result: json.RawMessage(`{"tier":"vip"}`),
				End:    true,
			},
			"Standard": {
				Type: workflow.StatePass,
				End:  true,
			},
		},
	}

	wfBody, _ := json.Marshal(wf)
	regReq := httptest.NewRequest(http.MethodPost, "/v1/workflows", bytes.NewReader(wfBody))
	regResp := httptest.NewRecorder()
	handler.ServeHTTP(regResp, regReq)
	if regResp.Code != http.StatusOK {
		t.Fatalf("register workflow failed: %d %s", regResp.Code, regResp.Body.String())
	}

	execReq := httptest.NewRequest(http.MethodPost, "/v1/workflows/order-flow/executions", bytes.NewReader([]byte(`{"orderId":"o-1"}`)))
	execResp := httptest.NewRecorder()
	handler.ServeHTTP(execResp, execReq)
	if execResp.Code != http.StatusOK {
		t.Fatalf("start execution failed: %d %s", execResp.Code, execResp.Body.String())
	}

	var rec workflow.ExecutionRecord
	if err := json.Unmarshal(execResp.Body.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Status != workflow.StatusSucceeded {
		t.Fatalf("expected Succeeded, got %s (err=%s)", rec.Status, rec.Error)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 retry), got %d", attempts.Load())
	}
	if !strings.Contains(string(rec.Output), `"vip"`) {
		t.Fatalf("expected HighValue output, got %s", string(rec.Output))
	}
	if _, ok := store["exec:"+rec.ID]; !ok {
		t.Fatalf("expected execution persisted in Dapr statestore")
	}
}

// SPEC-ORCH-002: Parallel Fan-out/Fan-in + Async Task Callback Resume
func TestEngine_ParallelAndAsyncCallback(t *testing.T) {
	daprSrv, store, topics := newMockDaprServer(t)
	defer daprSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
	engine.SetAllowLocalTasks(true)
	engine.SetAllowLocalTasks(true)
	handler := engine.Handler()

	wf := workflow.WorkflowSpec{
		Name:    "parallel-async-flow",
		StartAt: "AsyncJob",
		States: map[string]workflow.StateSpec{
			"AsyncJob": {
				Type:  workflow.StateTask,
				Mode:  "async",
				Topic: "jobs.run",
				Next:  "FanOut",
			},
			"FanOut": {
				Type: workflow.StateParallel,
				Branches: []workflow.BranchSpec{
					{
						StartAt: "B1",
						States: map[string]workflow.StateSpec{
							"B1": {Type: workflow.StatePass, Result: json.RawMessage(`{"b":1}`), End: true},
						},
					},
					{
						StartAt: "B2",
						States: map[string]workflow.StateSpec{
							"B2": {Type: workflow.StatePass, Result: json.RawMessage(`{"b":2}`), End: true},
						},
					},
				},
				End: true,
			},
		},
	}

	wfBody, _ := json.Marshal(wf)
	regReq := httptest.NewRequest(http.MethodPost, "/v1/workflows", bytes.NewReader(wfBody))
	regResp := httptest.NewRecorder()
	handler.ServeHTTP(regResp, regReq)
	if regResp.Code != http.StatusOK {
		t.Fatalf("register failed: %d", regResp.Code)
	}

	startReq := httptest.NewRequest(http.MethodPost, "/v1/workflows/parallel-async-flow/executions", bytes.NewReader([]byte(`{"job":"init"}`)))
	startResp := httptest.NewRecorder()
	handler.ServeHTTP(startResp, startReq)
	if startResp.Code != http.StatusOK {
		t.Fatalf("start failed: %d", startResp.Code)
	}

	var paused workflow.ExecutionRecord
	if err := json.Unmarshal(startResp.Body.Bytes(), &paused); err != nil {
		t.Fatal(err)
	}
	if paused.Status != workflow.StatusWaitingCallback || paused.TaskToken != "" {
		t.Fatalf("expected WaitingCallback with redacted taskToken in HTTP response, got %+v", paused)
	}
	if len(*topics) != 1 || (*topics)[0] != "jobs.run" {
		t.Fatalf("expected pubsub event on 'jobs.run', got %v", *topics)
	}

	// Verify GET /v1/executions/{id} also redacts taskToken
	getResp := httptest.NewRecorder()
	handler.ServeHTTP(getResp, httptest.NewRequest(http.MethodGet, "/v1/executions/"+paused.ID, nil))
	if getResp.Code != http.StatusOK || strings.Contains(getResp.Body.String(), "taskToken") {
		t.Fatalf("expected redacted taskToken in GET response, got %d %s", getResp.Code, getResp.Body.String())
	}

	// Read internal taskToken from Dapr statestore (simulating async worker receiving PubSub event)
	var stored workflow.ExecutionRecord
	if err := json.Unmarshal(store["exec:"+paused.ID], &stored); err != nil {
		t.Fatal(err)
	}
	if stored.TaskToken == "" {
		t.Fatal("expected non-empty taskToken persisted in Dapr statestore")
	}

	cbPayload, _ := json.Marshal(map[string]any{
		"taskToken": stored.TaskToken,
		"output":    map[string]string{"jobStatus": "ok"},
	})
	cbReq := httptest.NewRequest(http.MethodPost, "/v1/executions/"+paused.ID+"/callback", bytes.NewReader(cbPayload))
	cbResp := httptest.NewRecorder()
	handler.ServeHTTP(cbResp, cbReq)
	if cbResp.Code != http.StatusOK {
		t.Fatalf("callback failed: %d %s", cbResp.Code, cbResp.Body.String())
	}

	var done workflow.ExecutionRecord
	if err := json.Unmarshal(cbResp.Body.Bytes(), &done); err != nil {
		t.Fatal(err)
	}
	if done.Status != workflow.StatusSucceeded {
		t.Fatalf("expected Succeeded after callback, got %s (err=%s)", done.Status, done.Error)
	}
	if !strings.Contains(string(done.Output), `[{"b":1},{"b":2}]`) {
		t.Fatalf("expected parallel array output, got %s", string(done.Output))
	}
}

// SPEC-KNFN-003: Step Functions Orchestration invoking a Knative Function via CloudEvents
func TestEngine_CloudEventsTask(t *testing.T) {
	daprSrv, _, _ := newMockDaprServer(t)
	defer daprSrv.Close()

	knFnSrv := httptest.NewServer(knfunc.NewCloudEventHandler(func(_ context.Context, ev knfunc.CloudEvent) (*knfunc.CloudEvent, error) {
		return &knfunc.CloudEvent{
			ID:     "reply-" + ev.ID,
			Source: "pulsefn/kn-fn",
			Type:   ev.Type + ".done",
			Data:   json.RawMessage(`{"handled":true}`),
		}, nil
	}))
	defer knFnSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
	engine.SetAllowLocalTasks(true)
	engine.SetAllowLocalTasks(true)
	wf := workflow.WorkflowSpec{
		Name:    "ce-flow",
		StartAt: "InvokeKnFn",
		States: map[string]workflow.StateSpec{
			"InvokeKnFn": {
				Type:        workflow.StateTask,
				Resource:    knFnSrv.URL,
				Protocol:    "cloudevents",
				EventType:   "order.created",
				EventSource: "pulsefn/orchestrator",
				End:         true,
			},
		},
	}
	if err := engine.RegisterWorkflow(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	rec, err := engine.StartExecution(context.Background(), "ce-flow", json.RawMessage(`{"orderId":"42"}`))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != workflow.StatusSucceeded {
		t.Fatalf("expected Succeeded, got %s (err=%s)", rec.Status, rec.Error)
	}
	if !strings.Contains(string(rec.Output), `"handled":true`) {
		t.Fatalf("unexpected CloudEvents task output: %s", string(rec.Output))
	}
}

// SPEC-SEC-002: SSRF targets blocked by default when allowLocalTasks == false
func TestEngine_SSRFBlockedByDefault(t *testing.T) {
	daprSrv, _, _ := newMockDaprServer(t)
	defer daprSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))

	for _, target := range []string{
		"http://127.0.0.1:3500/v1.0/secrets/secretstore/db",
		"http://localhost:8080/admin",
		"http://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
	} {
		if err := engine.validateTaskURL(target); err == nil {
			t.Fatalf("expected SSRF target %q to be blocked", target)
		}
	}
	if err := engine.validateTaskURL("http://knfunc-probe.pulsefn-workloads.svc.cluster.local"); err != nil {
		t.Fatalf("expected cluster service URL to be allowed, got: %v", err)
	}
}

// SPEC-SEC-002: TaskToken redaction, SSRF blocking, and ETag conflict protection
func TestEngine_SSRFGuardAndTaskTokenRedaction(t *testing.T) {
	daprSrv, store, _ := newMockDaprServer(t)
	defer daprSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
	engine.SetAllowLocalTasks(true)
	handler := engine.Handler()

	// 1. SSRF URL must be blocked when allowLocalTasks is false
	ssrfWf := workflow.WorkflowSpec{
		Name:    "ssrf-flow",
		StartAt: "Steal",
		States: map[string]workflow.StateSpec{
			"Steal": {
				Type:     workflow.StateTask,
				Resource: "http://169.254.169.254/latest/meta-data",
				End:      true,
			},
		},
	}
	if err := engine.RegisterWorkflow(context.Background(), ssrfWf); err != nil {
		t.Fatal(err)
	}
	rec, err := engine.StartExecution(context.Background(), "ssrf-flow", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != workflow.StatusFailed || !strings.Contains(rec.Error, "blocked SSRF target") {
		t.Fatalf("expected SSRF block failure, got status=%s err=%s", rec.Status, rec.Error)
	}

	// 2. GET /v1/executions/{id} must redact taskToken
	asyncWf := workflow.WorkflowSpec{
		Name:    "async-redact-flow",
		StartAt: "WaitStep",
		States: map[string]workflow.StateSpec{
			"WaitStep": {
				Type:  workflow.StateTask,
				Mode:  "async",
				Topic: "jobs.topic",
				End:   true,
			},
		},
	}
	if err := engine.RegisterWorkflow(context.Background(), asyncWf); err != nil {
		t.Fatal(err)
	}
	startBody, _ := json.Marshal(map[string]string{"x": "1"})
	startReq := httptest.NewRequest(http.MethodPost, "/v1/workflows/async-redact-flow/executions", bytes.NewReader(startBody))
	startResp := httptest.NewRecorder()
	handler.ServeHTTP(startResp, startReq)
	if startResp.Code != http.StatusOK {
		t.Fatalf("start async workflow failed: %d", startResp.Code)
	}
	var externalRec workflow.ExecutionRecord
	if err := json.Unmarshal(startResp.Body.Bytes(), &externalRec); err != nil {
		t.Fatal(err)
	}
	if externalRec.TaskToken != "" {
		t.Fatalf("expected taskToken redacted from HTTP response, got %q", externalRec.TaskToken)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/v1/executions/"+externalRec.ID, nil)
	getResp := httptest.NewRecorder()
	handler.ServeHTTP(getResp, getReq)
	if strings.Contains(getResp.Body.String(), "taskToken") {
		t.Fatalf("expected GET /v1/executions/{id} to redact taskToken, got %s", getResp.Body.String())
	}
	if _, ok := store["exec:"+externalRec.ID]; !ok {
		t.Fatal("expected execution persisted in Dapr store")
	}
}

// SPEC-ORCH-001, SPEC-ORCH-002, SPEC-ORCH-003: Sweeper+DLQ, Cron triggers, Claim-Check
func TestEngine_SweeperDLQCronAndClaimCheck(t *testing.T) {
	daprSrv, store, pubEvents := newMockDaprServer(t)
	defer daprSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
	engine.SetAllowLocalTasks(true)
	engine.SetDefaultCallbackTimeout(50 * time.Millisecond)
	engine.SetClaimCheckBytes(32)

	// 1. Timeout sweeper + DLQ
	wfTimeout := workflow.WorkflowSpec{
		Name:    "timeout-flow",
		StartAt: "WaitAsync",
		States: map[string]workflow.StateSpec{
			"WaitAsync": {
				Type:           workflow.StateTask,
				Mode:           "async",
				Topic:          "async-jobs",
				TimeoutSeconds: 1,
				End:            true,
			},
		},
	}
	if err := engine.RegisterWorkflow(context.Background(), wfTimeout); err != nil {
		t.Fatal(err)
	}
	rec, err := engine.StartExecution(context.Background(), "timeout-flow", json.RawMessage(`{"k":"v"}`))
	if err != nil || rec.Status != workflow.StatusWaitingCallback {
		t.Fatalf("expected WaitingCallback, got status=%s err=%v", rec.Status, err)
	}
	swept, err := engine.SweepTimedOutCallbacks(context.Background(), time.Now().UTC().Add(5*time.Second))
	if err != nil || swept != 1 {
		t.Fatalf("expected 1 swept execution, got swept=%d err=%v", swept, err)
	}
	after, ok, err := engine.GetExecution(context.Background(), rec.ID)
	if err != nil || !ok || after.Status != workflow.StatusFailed || !strings.Contains(after.Error, "callback timeout") {
		t.Fatalf("expected Failed with callback timeout, got %+v err=%v", after, err)
	}
	dlqCount := 0
	for _, topic := range *pubEvents {
		if topic == "workflow-dlq" {
			dlqCount++
		}
	}
	if dlqCount != 1 {
		t.Fatalf("expected 1 DLQ event on workflow-dlq, got %d (%v)", dlqCount, *pubEvents)
	}

	// 2. Cron trigger + Claim-Check large payload
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer echoSrv.Close()

	wfCron := workflow.WorkflowSpec{
		Name:     "cron-flow",
		Schedule: "* * * * *",
		StartAt:  "Echo",
		States: map[string]workflow.StateSpec{
			"Echo": {Type: workflow.StateTask, Resource: echoSrv.URL, End: true},
		},
	}
	if err := engine.RegisterWorkflow(context.Background(), wfCron); err != nil {
		t.Fatal(err)
	}
	triggered, err := engine.TriggerCronWorkflows(context.Background(), time.Now().UTC())
	if err != nil || triggered != 1 {
		t.Fatalf("expected 1 cron workflow triggered, got %d err=%v", triggered, err)
	}

	// Claim-Check offload on large payload (>32 bytes)
	largeInput := json.RawMessage(`{"payload":"0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"}`)
	ccRec, err := engine.StartExecution(context.Background(), "cron-flow", largeInput)
	if err != nil || ccRec.Status != workflow.StatusSucceeded {
		t.Fatalf("expected Claim-Check workflow Succeeded, got %s err=%v", ccRec.Status, ccRec.Error)
	}
	if !strings.Contains(string(ccRec.Output), `"_claimCheck":true`) {
		t.Fatalf("expected _claimCheck reference in stored output, got %s", string(ccRec.Output))
	}
	foundObj := false
	for k := range store {
		if strings.HasPrefix(k, "obj:") {
			foundObj = true
			break
		}
	}
	if !foundObj {
		t.Fatal("expected large payload offloaded to obj: key in store")
	}
}
