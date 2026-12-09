package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// SPEC-GITOPS-001 & SPEC-GITOPS-002: GitOps reconciler and function status
func TestControlPlane_GitOpsReconcileAndStatus(t *testing.T) {
	repoDir := t.TempDir()
	initCmd := exec.Command("git", "init", repoDir)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	store, err := OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "gitops.db"))
	if err != nil {
		t.Fatalf("OpenSQLStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	srv := NewServer(store, "", slog.New(slog.NewTextHandler(os.Stderr, nil)))
	srv.SetGitOpsConfig(GitOpsConfig{
		RepoPath:   repoDir,
		Branch:     "main",
		ValuesPath: "charts/pulsefn/values-generated.yaml",
	})

	if err := srv.RegisterFunction(context.Background(), FunctionSpec{
		Name:  "hello-fn",
		Image: "pulsefn/hello:v1",
	}); err != nil {
		t.Fatalf("RegisterFunction failed: %v", err)
	}

	h := srv.Handler()
	stPending := httptest.NewRecorder()
	h.ServeHTTP(stPending, httptest.NewRequest(http.MethodGet, "/v1/functions/hello-fn/status", nil))
	if stPending.Code != http.StatusOK || !strings.Contains(stPending.Body.String(), `"phase":"Pending"`) {
		t.Fatalf("expected Pending status, got %d %s", stPending.Code, stPending.Body.String())
	}

	recResp := httptest.NewRecorder()
	h.ServeHTTP(recResp, httptest.NewRequest(http.MethodPost, "/v1/reconcile", nil))
	if recResp.Code != http.StatusOK || !strings.Contains(recResp.Body.String(), `"status":"committed"`) {
		t.Fatalf("expected committed reconcile result, got %d %s", recResp.Code, recResp.Body.String())
	}

	valsRaw, err := os.ReadFile(filepath.Join(repoDir, "charts/pulsefn/values-generated.yaml"))
	if err != nil || !strings.Contains(string(valsRaw), "hello-fn") {
		t.Fatalf("expected hello-fn in gitops values file, err=%v content=%s", err, string(valsRaw))
	}

	stSynced := httptest.NewRecorder()
	h.ServeHTTP(stSynced, httptest.NewRequest(http.MethodGet, "/v1/functions/hello-fn/status", nil))
	if stSynced.Code != http.StatusOK || !strings.Contains(stSynced.Body.String(), `"phase":"Synced"`) {
		t.Fatalf("expected Synced status, got %d %s", stSynced.Code, stSynced.Body.String())
	}

	stMissing := httptest.NewRecorder()
	h.ServeHTTP(stMissing, httptest.NewRequest(http.MethodGet, "/v1/functions/missing/status", nil))
	if stMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown function, got %d", stMissing.Code)
	}
}

// SPEC-PREWARM-001: Scheduled pre-warming minScale evaluation
func TestControlPlane_ScheduledPrewarm(t *testing.T) {
	store, err := OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "prewarm.db"))
	if err != nil {
		t.Fatalf("OpenSQLStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	srv := NewServer(store, "", slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := srv.RegisterFunction(context.Background(), FunctionSpec{
		Name:  "checkout-api",
		Image: "pulsefn/checkout:v1",
		PrewarmSchedules: []PrewarmSchedule{
			{Name: "daytime", StartHour: 8, EndHour: 22, MinScale: 3},
		},
	}); err != nil {
		t.Fatalf("RegisterFunction failed: %v", err)
	}

	h := srv.Handler()
	// Peak hour 10:00 -> minScale=3
	peakResp := httptest.NewRecorder()
	h.ServeHTTP(peakResp, httptest.NewRequest(http.MethodPost, "/v1/prewarm/evaluate",
		bytes.NewReader([]byte(`{"at":"2026-12-09T10:00:00Z"}`))))
	if peakResp.Code != http.StatusOK || !strings.Contains(peakResp.Body.String(), `"checkout-api":3`) {
		t.Fatalf("expected minScale=3 at 10:00, got %d %s", peakResp.Code, peakResp.Body.String())
	}

	// Off-peak hour 23:30 -> minScale=0
	offResp := httptest.NewRecorder()
	h.ServeHTTP(offResp, httptest.NewRequest(http.MethodPost, "/v1/prewarm/evaluate",
		bytes.NewReader([]byte(`{"at":"2026-12-09T23:30:00Z"}`))))
	if offResp.Code != http.StatusOK || !strings.Contains(offResp.Body.String(), `"checkout-api":0`) {
		t.Fatalf("expected minScale=0 at 23:30, got %d %s", offResp.Code, offResp.Body.String())
	}

	_ = time.UTC
}

// SPEC-MT-002: Tenant isolation, token bucket rate limiting, and metering
func TestControlPlane_MultiTenantIsolationRateLimitAndMetering(t *testing.T) {
	store, err := OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatalf("OpenSQLStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	srv := NewServer(store, "", slog.New(slog.NewTextHandler(os.Stderr, nil)))
	srv.SetRateLimit(0.001, 2) // allow burst of 2, then 429

	if err := srv.RegisterFunction(context.Background(), FunctionSpec{Name: "fn-a", Tenant: "tenant-a", Image: "img:a"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterFunction(context.Background(), FunctionSpec{Name: "fn-b", Tenant: "tenant-b", Image: "img:b"}); err != nil {
		t.Fatal(err)
	}

	h := pulsefn.JWTAuthMiddleware(srv.Handler(), pulsefn.AuthConfig{BearerToken: "tok"})

	// Request 1 & 2 for tenant-a succeed and only see fn-a
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("X-Tenant-ID", "tenant-a")
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("req %d expected 200, got %d", i, resp.Code)
		}
		if !strings.Contains(resp.Body.String(), "fn-a") || strings.Contains(resp.Body.String(), "fn-b") {
			t.Fatalf("expected only fn-a for tenant-a, got %s", resp.Body.String())
		}
	}

	// Request 3 for tenant-a hits rate limit (429)
	req3 := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	req3.Header.Set("Authorization", "Bearer tok")
	req3.Header.Set("X-Tenant-ID", "tenant-a")
	resp3 := httptest.NewRecorder()
	h.ServeHTTP(resp3, req3)
	if resp3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on burst exceed, got %d", resp3.Code)
	}

	// Metering for tenant-b
	mReq := httptest.NewRequest(http.MethodGet, "/v1/metering", nil)
	mReq.Header.Set("Authorization", "Bearer tok")
	mReq.Header.Set("X-Tenant-ID", "tenant-b")
	mResp := httptest.NewRecorder()
	h.ServeHTTP(mResp, mReq)
	if mResp.Code != http.StatusOK || !strings.Contains(mResp.Body.String(), `"tenant":"tenant-a"`) {
		t.Fatalf("expected metering data for tenant-a, got %d %s", mResp.Code, mResp.Body.String())
	}

	// SPEC-UI-001: Embedded Web Portal Dashboard
	uiReq := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	uiReq.Header.Set("Authorization", "Bearer tok")
	uiResp := httptest.NewRecorder()
	h.ServeHTTP(uiResp, uiReq)
	if uiResp.Code != http.StatusOK || !strings.Contains(uiResp.Body.String(), "PulseFn Web Portal") {
		t.Fatalf("expected 200 Web Portal HTML, got %d", uiResp.Code)
	}
}
