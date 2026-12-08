package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestValidateWorkflow(t *testing.T) {
	threshold := 100.0
	valid := WorkflowSpec{
		Name:    "order-flow",
		StartAt: "Step1",
		States: map[string]StateSpec{
			"Step1": {
				Type:     StateTask,
				Resource: "http://fn1.default.svc.cluster.local",
				Next:     "Branch",
			},
			"Branch": {
				Type: StateChoice,
				Choices: []ChoiceRule{
					{Variable: "$.amount", NumericGreaterThan: &threshold, Next: "Done"},
				},
				Default: "Fallback",
			},
			"Fallback": {
				Type: StatePass,
				End:  true,
			},
			"Done": {
				Type: StateSucceed,
			},
		},
	}
	if err := ValidateWorkflow(valid); err != nil {
		t.Fatalf("expected valid workflow, got error: %v", err)
	}

	missingTarget := WorkflowSpec{
		Name:    "bad-flow",
		StartAt: "Step1",
		States: map[string]StateSpec{
			"Step1": {Type: StatePass, Next: "NonExistent"},
		},
	}
	if err := ValidateWorkflow(missingTarget); err == nil {
		t.Fatal("expected error for missing next target")
	}

	badAsync := WorkflowSpec{
		Name:    "bad-async",
		StartAt: "Job1",
		States: map[string]StateSpec{
			"Job1": {Type: StateTask, Mode: "async", End: true},
		},
	}
	if err := ValidateWorkflow(badAsync); err == nil {
		t.Fatal("expected error for async Task without topic")
	}
}

func TestDaprHTTPClient_StateAndPubSub(t *testing.T) {
	var mu sync.Mutex
	store := make(map[string]json.RawMessage)
	publishedTopic := ""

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
		case r.Method == http.MethodGet && r.URL.Path == "/v1.0/state/statestore/exec-1":
			mu.Lock()
			val, ok := store["exec-1"]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(val)
		case r.Method == http.MethodPost && r.URL.Path == "/v1.0/publish/pubsub/orders":
			mu.Lock()
			publishedTopic = "orders"
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewDaprHTTPClient(srv.URL, "statestore", "pubsub")
	ctx := context.Background()

	var missing map[string]string
	found, err := client.GetState(ctx, "exec-1", &missing)
	if err != nil || found {
		t.Fatalf("expected missing key, got found=%v err=%v", found, err)
	}

	if err := client.SaveState(ctx, "exec-1", map[string]string{"status": "Running"}); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}

	var got map[string]string
	found, err = client.GetState(ctx, "exec-1", &got)
	if err != nil || !found || got["status"] != "Running" {
		t.Fatalf("GetState unexpected: found=%v got=%v err=%v", found, got, err)
	}

	if err := client.PublishEvent(ctx, "orders", map[string]string{"id": "123"}); err != nil {
		t.Fatalf("PublishEvent failed: %v", err)
	}
	if publishedTopic != "orders" {
		t.Fatalf("expected published topic 'orders', got %q", publishedTopic)
	}
}
