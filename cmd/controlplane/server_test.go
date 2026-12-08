package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

// SPEC-ORCH-003 & SPEC-CP-001: ControlPlane persistence across restarts, Helm/ArgoCD rendering
func TestControlPlane_FunctionsWorkflowsAndPersistence(t *testing.T) {
	orchSynced := false
	mockOrch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/workflows" {
			orchSynced = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"registered"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockOrch.Close()

	dbPath := filepath.Join(t.TempDir(), "cp.db")
	store1, err := OpenSQLStore("sqlite", dbPath)
	if err != nil {
		t.Fatalf("OpenSQLStore failed: %v", err)
	}

	srv1 := NewServer(store1, mockOrch.URL, pulsefn.NewLogger("test-cp"))
	h1 := srv1.Handler()

	// 1. Register function
	fnBody, _ := json.Marshal(FunctionSpec{
		Name:  "order-fn",
		Mode:  "sync",
		Image: "pulsefn/order-fn:v1",
		Dapr:  &DaprConfig{Enabled: true, AppID: "order-fn"},
	})
	fnResp := httptest.NewRecorder()
	h1.ServeHTTP(fnResp, httptest.NewRequest(http.MethodPost, "/v1/functions", bytes.NewReader(fnBody)))
	if fnResp.Code != http.StatusOK {
		t.Fatalf("register function failed: %d %s", fnResp.Code, fnResp.Body.String())
	}

	// 2. Register workflow & verify sync to orchestration
	wfBody, _ := json.Marshal(workflow.WorkflowSpec{
		Name:    "cp-wf",
		StartAt: "Step1",
		States: map[string]workflow.StateSpec{
			"Step1": {Type: workflow.StatePass, End: true},
		},
	})
	wfResp := httptest.NewRecorder()
	h1.ServeHTTP(wfResp, httptest.NewRequest(http.MethodPost, "/v1/workflows", bytes.NewReader(wfBody)))
	if wfResp.Code != http.StatusOK {
		t.Fatalf("register workflow failed: %d %s", wfResp.Code, wfResp.Body.String())
	}
	if !orchSynced {
		t.Fatal("expected workflow to be synced to orchestration server")
	}

	// Close first store to simulate process restart
	_ = store1.Close()

	store2, err := OpenSQLStore("sqlite", dbPath)
	if err != nil {
		t.Fatalf("reopen SQLStore failed: %v", err)
	}
	defer func() { _ = store2.Close() }()

	srv2 := NewServer(store2, mockOrch.URL, pulsefn.NewLogger("test-cp"))
	h2 := srv2.Handler()

	// 3. Verify function survived restart via List & RenderHelm
	listResp := httptest.NewRecorder()
	h2.ServeHTTP(listResp, httptest.NewRequest(http.MethodGet, "/v1/functions", nil))
	if listResp.Code != http.StatusOK || !strings.Contains(listResp.Body.String(), "order-fn") {
		t.Fatalf("expected persisted function after restart, got %d %s", listResp.Code, listResp.Body.String())
	}

	helmResp := httptest.NewRecorder()
	h2.ServeHTTP(helmResp, httptest.NewRequest(http.MethodPost, "/v1/functions/render-helm", nil))
	if helmResp.Code != http.StatusOK || !strings.Contains(helmResp.Body.String(), "order-fn") {
		t.Fatalf("unexpected helm values after restart: %s", helmResp.Body.String())
	}

	// 4. Verify workflow survived restart
	getWfResp := httptest.NewRecorder()
	h2.ServeHTTP(getWfResp, httptest.NewRequest(http.MethodGet, "/v1/workflows/cp-wf", nil))
	if getWfResp.Code != http.StatusOK || !strings.Contains(getWfResp.Body.String(), "cp-wf") {
		t.Fatalf("expected persisted workflow after restart, got %d %s", getWfResp.Code, getWfResp.Body.String())
	}

	// 5. Render ArgoCD Application
	argoBody, _ := json.Marshal(ArgoCDAppRequest{
		AppName:   "pulsefn-prod",
		Namespace: "pulsefn-workloads",
		RepoURL:   "https://github.com/qtopie/PulseFn.git",
	})
	argoResp := httptest.NewRecorder()
	h2.ServeHTTP(argoResp, httptest.NewRequest(http.MethodPost, "/v1/gitops/argocd-app", bytes.NewReader(argoBody)))
	if argoResp.Code != http.StatusOK || !strings.Contains(argoResp.Body.String(), "apiVersion: argoproj.io/v1alpha1") {
		t.Fatalf("unexpected ArgoCD manifest: %s", argoResp.Body.String())
	}

	// 6. Canary traffic split (90/10) + invalid sum rejection (SPEC-TD-001)
	badTraffic := httptest.NewRecorder()
	h2.ServeHTTP(badTraffic, httptest.NewRequest(http.MethodPost, "/v1/functions/order-fn/traffic",
		bytes.NewReader([]byte(`{"traffic":[{"revisionName":"order-fn-00001","percent":60}]}`))))
	if badTraffic.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traffic sum != 100, got %d", badTraffic.Code)
	}

	goodTraffic := httptest.NewRecorder()
	h2.ServeHTTP(goodTraffic, httptest.NewRequest(http.MethodPost, "/v1/functions/order-fn/traffic",
		bytes.NewReader([]byte(`{"traffic":[{"revisionName":"order-fn-00001","percent":90,"tag":"stable"},{"latestRevision":true,"percent":10,"tag":"canary"}]}`))))
	if goodTraffic.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid traffic split, got %d %s", goodTraffic.Code, goodTraffic.Body.String())
	}

	helmAfterTraffic := httptest.NewRecorder()
	h2.ServeHTTP(helmAfterTraffic, httptest.NewRequest(http.MethodPost, "/v1/functions/render-helm", nil))
	if !strings.Contains(helmAfterTraffic.Body.String(), "order-fn-00001") || !strings.Contains(helmAfterTraffic.Body.String(), "tag: canary") {
		t.Fatalf("expected traffic split in rendered helm values: %s", helmAfterTraffic.Body.String())
	}
}
