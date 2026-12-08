package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

// SPEC-ORCH-003: ControlPlane Function/Workflow Management & ArgoCD Application Rendering
func TestControlPlane_FunctionsWorkflowsAndGitOps(t *testing.T) {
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

	srv := NewServer(mockOrch.URL, pulsefn.NewLogger("test-cp"))
	handler := srv.Handler()

	// 1. Register function
	fnBody, _ := json.Marshal(FunctionSpec{
		Name:  "order-fn",
		Mode:  "sync",
		Image: "pulsefn/order-fn:v1",
		Dapr:  &DaprConfig{Enabled: true, AppID: "order-fn"},
	})
	fnResp := httptest.NewRecorder()
	handler.ServeHTTP(fnResp, httptest.NewRequest(http.MethodPost, "/v1/functions", bytes.NewReader(fnBody)))
	if fnResp.Code != http.StatusOK {
		t.Fatalf("register function failed: %d %s", fnResp.Code, fnResp.Body.String())
	}

	// 2. Render Helm Values
	helmResp := httptest.NewRecorder()
	handler.ServeHTTP(helmResp, httptest.NewRequest(http.MethodPost, "/v1/functions/render-helm", nil))
	if helmResp.Code != http.StatusOK {
		t.Fatalf("render-helm failed: %d", helmResp.Code)
	}
	if !strings.Contains(helmResp.Body.String(), "order-fn") || !strings.Contains(helmResp.Body.String(), "enabled: true") {
		t.Fatalf("unexpected helm values output: %s", helmResp.Body.String())
	}

	// 3. Render ArgoCD Application
	argoBody, _ := json.Marshal(ArgoCDAppRequest{
		AppName:   "pulsefn-prod",
		Namespace: "pulsefn-workloads",
		RepoURL:   "https://github.com/qtopie/PulseFn.git",
	})
	argoResp := httptest.NewRecorder()
	handler.ServeHTTP(argoResp, httptest.NewRequest(http.MethodPost, "/v1/gitops/argocd-app", bytes.NewReader(argoBody)))
	if argoResp.Code != http.StatusOK {
		t.Fatalf("argocd-app failed: %d %s", argoResp.Code, argoResp.Body.String())
	}
	if !strings.Contains(argoResp.Body.String(), "apiVersion: argoproj.io/v1alpha1") || !strings.Contains(argoResp.Body.String(), "kind: Application") {
		t.Fatalf("unexpected ArgoCD manifest: %s", argoResp.Body.String())
	}

	// 4. Register Workflow & verify sync to orchestration
	wfBody, _ := json.Marshal(workflow.WorkflowSpec{
		Name:    "cp-wf",
		StartAt: "Step1",
		States: map[string]workflow.StateSpec{
			"Step1": {Type: workflow.StatePass, End: true},
		},
	})
	wfResp := httptest.NewRecorder()
	handler.ServeHTTP(wfResp, httptest.NewRequest(http.MethodPost, "/v1/workflows", bytes.NewReader(wfBody)))
	if wfResp.Code != http.StatusOK {
		t.Fatalf("register workflow failed: %d %s", wfResp.Code, wfResp.Body.String())
	}
	if !orchSynced {
		t.Fatal("expected workflow to be synced to orchestration server")
	}
}
