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
	daprSrv, _, topics := newMockDaprServer(t)
	defer daprSrv.Close()

	dapr := workflow.NewDaprHTTPClient(daprSrv.URL, "statestore", "pubsub")
	engine := NewEngine(dapr, dapr, pulsefn.NewLogger("test-orch"))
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
	if paused.Status != workflow.StatusWaitingCallback || paused.TaskToken == "" {
		t.Fatalf("expected WaitingCallback with taskToken, got %+v", paused)
	}
	if len(*topics) != 1 || (*topics)[0] != "jobs.run" {
		t.Fatalf("expected pubsub event on 'jobs.run', got %v", *topics)
	}

	cbPayload, _ := json.Marshal(map[string]any{
		"taskToken": paused.TaskToken,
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
