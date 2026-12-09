package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
	"sigs.k8s.io/yaml"
)

// DaprConfig mirrors charts/pulsefn values for optional Dapr sidecar injection.
type DaprConfig struct {
	Enabled     bool   `json:"enabled"`
	AppID       string `json:"appId,omitempty"`
	AppPort     int    `json:"appPort,omitempty"`
	AppProtocol string `json:"appProtocol,omitempty"`
}

// TrafficTarget defines a Knative Service revision traffic split entry.
type TrafficTarget struct {
	RevisionName   string `json:"revisionName,omitempty"`
	Tag            string `json:"tag,omitempty"`
	Percent        int    `json:"percent"`
	LatestRevision bool   `json:"latestRevision,omitempty"`
}

// PrewarmSchedule defines a time-window minScale pre-warming policy.
type PrewarmSchedule struct {
	Name      string `json:"name"`
	StartHour int    `json:"startHour"`
	EndHour   int    `json:"endHour"`
	MinScale  int    `json:"minScale"`
	Timezone  string `json:"timezone,omitempty"`
}

// FunctionSpec defines a function managed by the ControlPlane.
type FunctionSpec struct {
	Name              string            `json:"name"`
	Tenant            string            `json:"tenant,omitempty"`
	Mode              string            `json:"mode,omitempty"`
	Image             string            `json:"image"`
	Port              int               `json:"port,omitempty"`
	MinScale          int               `json:"minScale,omitempty"`
	MaxScale          int               `json:"maxScale,omitempty"`
	TargetConcurrency int               `json:"targetConcurrency,omitempty"`
	TimeoutSeconds    int               `json:"timeoutSeconds,omitempty"`
	RuntimeClassName  string            `json:"runtimeClassName,omitempty"`
	NodeSelector      map[string]string `json:"nodeSelector,omitempty"`
	AsyncTriggers     []map[string]any  `json:"asyncTriggers,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	Dapr              *DaprConfig       `json:"dapr,omitempty"`
	Traffic           []TrafficTarget   `json:"traffic,omitempty"`
	PrewarmSchedules  []PrewarmSchedule `json:"prewarmSchedules,omitempty"`
}

// EvaluatePrewarmMinScale computes the effective minScale at time now.
func (fn FunctionSpec) EvaluatePrewarmMinScale(now time.Time) int {
	if len(fn.PrewarmSchedules) == 0 {
		return fn.MinScale
	}
	active := 0
	matched := false
	for _, s := range fn.PrewarmSchedules {
		t := now.UTC()
		if s.Timezone != "" {
			if loc, err := time.LoadLocation(s.Timezone); err == nil {
				t = now.In(loc)
			}
		}
		h := t.Hour()
		inWindow := false
		if s.StartHour <= s.EndHour {
			inWindow = h >= s.StartHour && h < s.EndHour
		} else {
			inWindow = h >= s.StartHour || h < s.EndHour
		}
		if inWindow {
			matched = true
			if s.MinScale > active {
				active = s.MinScale
			}
		}
	}
	if !matched {
		return 0
	}
	return active
}

// ArgoCDAppRequest defines parameters to render an ArgoCD Application manifest.
type ArgoCDAppRequest struct {
	AppName        string   `json:"appName"`
	Namespace      string   `json:"namespace,omitempty"`
	RepoURL        string   `json:"repoURL"`
	TargetRevision string   `json:"targetRevision,omitempty"`
	Path           string   `json:"path,omitempty"`
	ValueFiles     []string `json:"valueFiles,omitempty"`
}

// Server implements the PulseFn ControlPlane management API.
type Server struct {
	store            Store
	orchestrationURL string
	reconciler       *GitOpsReconciler
	limiter          *TenantRateLimiter
	metering         *MeteringTracker
	client           *http.Client
	logger           *slog.Logger
}

// NewServer creates a PulseFn ControlPlane Server backed by store.
func NewServer(store Store, orchestrationURL string, logger *slog.Logger) *Server {
	return &Server{
		store:            store,
		orchestrationURL: strings.TrimRight(orchestrationURL, "/"),
		reconciler:       NewGitOpsReconciler(GitOpsConfig{}),
		metering:         NewMeteringTracker(),
		client:           &http.Client{Timeout: 10 * time.Second},
		logger:           logger,
	}
}

// SetRateLimit configures per-tenant token bucket rate limiting.
func (s *Server) SetRateLimit(rate, burst float64) {
	s.limiter = NewTenantRateLimiter(rate, burst)
}

// SetGitOpsConfig configures the GitOps reconciler on the server.
func (s *Server) SetGitOpsConfig(cfg GitOpsConfig) {
	s.reconciler = NewGitOpsReconciler(cfg)
}

// RegisterFunction validates and persists a function definition.
func (s *Server) RegisterFunction(ctx context.Context, fn FunctionSpec) error {
	if fn.Name == "" || fn.Image == "" {
		return errors.New("function name and image are required")
	}
	if fn.Mode == "" {
		fn.Mode = "sync"
	}
	if fn.Mode != "sync" && fn.Mode != "async" {
		return fmt.Errorf("invalid mode %q: must be 'sync' or 'async'", fn.Mode)
	}
	if fn.Port == 0 && fn.Mode == "sync" {
		fn.Port = 8080
	}
	if fn.MaxScale == 0 {
		fn.MaxScale = 10
	}
	return s.store.SaveFunction(ctx, fn)
}

// RenderHelmValuesYAML renders all persisted functions into charts/pulsefn values YAML.
func (s *Server) RenderHelmValuesYAML(ctx context.Context) ([]byte, error) {
	list, err := s.store.ListFunctions(ctx)
	if err != nil {
		return nil, err
	}
	fnMap := make(map[string]map[string]any, len(list))
	for _, fn := range list {
		entry := map[string]any{
			"mode":     fn.Mode,
			"image":    fn.Image,
			"minScale": fn.MinScale,
			"maxScale": fn.MaxScale,
		}
		if fn.Port > 0 {
			entry["port"] = fn.Port
		}
		if fn.TargetConcurrency > 0 {
			entry["targetConcurrency"] = fn.TargetConcurrency
		}
		if fn.TimeoutSeconds > 0 {
			entry["timeoutSeconds"] = fn.TimeoutSeconds
		}
		if fn.RuntimeClassName != "" {
			entry["runtimeClassName"] = fn.RuntimeClassName
		}
		if len(fn.NodeSelector) > 0 {
			entry["nodeSelector"] = fn.NodeSelector
		}
		if len(fn.AsyncTriggers) > 0 {
			entry["asyncTriggers"] = fn.AsyncTriggers
		}
		if len(fn.Labels) > 0 {
			entry["labels"] = fn.Labels
		}
		if len(fn.Env) > 0 {
			entry["env"] = fn.Env
		}
		if fn.Dapr != nil && fn.Dapr.Enabled {
			entry["dapr"] = fn.Dapr
		}
		if len(fn.Traffic) > 0 {
			entry["traffic"] = fn.Traffic
		}
		fnMap[fn.Name] = entry
	}
	return yaml.Marshal(map[string]any{"functions": fnMap})
}

// RenderArgoCDApplicationYAML generates an argoproj.io/v1alpha1 Application manifest
// pointing to charts/pulsefn for GitOps synchronization.
func RenderArgoCDApplicationYAML(req ArgoCDAppRequest) ([]byte, error) {
	if req.AppName == "" || req.RepoURL == "" {
		return nil, errors.New("appName and repoURL are required")
	}
	if req.Namespace == "" {
		req.Namespace = "pulsefn-workloads"
	}
	if req.TargetRevision == "" {
		req.TargetRevision = "main"
	}
	if req.Path == "" {
		req.Path = "charts/pulsefn"
	}
	if len(req.ValueFiles) == 0 {
		req.ValueFiles = []string{"values.yaml"}
	}

	app := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata": map[string]any{
			"name":      req.AppName,
			"namespace": "argocd",
		},
		"spec": map[string]any{
			"project": "default",
			"source": map[string]any{
				"repoURL":        req.RepoURL,
				"targetRevision": req.TargetRevision,
				"path":           req.Path,
				"helm": map[string]any{
					"valueFiles": req.ValueFiles,
				},
			},
			"destination": map[string]any{
				"server":    "https://kubernetes.default.svc",
				"namespace": req.Namespace,
			},
			"syncPolicy": map[string]any{
				"automated": map[string]any{
					"prune":    true,
					"selfHeal": true,
				},
				"syncOptions": []string{"CreateNamespace=true"},
			},
		},
	}
	return yaml.Marshal(app)
}

// RegisterWorkflow validates, persists, and optionally syncs a workflow to orchestration.
func (s *Server) RegisterWorkflow(ctx context.Context, wf workflow.WorkflowSpec) error {
	if err := workflow.ValidateWorkflow(wf); err != nil {
		return err
	}
	if s.orchestrationURL != "" {
		if err := s.syncWorkflowToOrchestration(ctx, wf); err != nil {
			return err
		}
	}
	return s.store.SaveWorkflow(ctx, wf)
}

func (s *Server) syncWorkflowToOrchestration(ctx context.Context, wf workflow.WorkflowSpec) error {
	raw, err := json.Marshal(wf)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.orchestrationURL+"/v1/workflows", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("sync workflow to orchestration: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("orchestration returned status %d", resp.StatusCode)
	}
	return nil
}

// SetTraffic updates a persisted function's Knative traffic split rules.
func (s *Server) SetTraffic(ctx context.Context, name string, targets []TrafficTarget) error {
	if len(targets) == 0 {
		return errors.New("traffic targets cannot be empty")
	}
	total := 0
	for _, t := range targets {
		if t.Percent < 0 || t.Percent > 100 {
			return fmt.Errorf("invalid traffic percent %d: must be 0..100", t.Percent)
		}
		total += t.Percent
	}
	if total != 100 {
		return fmt.Errorf("traffic percents must sum to 100, got %d", total)
	}
	return s.store.UpdateFunctionTraffic(ctx, name, targets)
}

// Handler returns the HTTP handler for the ControlPlane API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/functions", s.handleRegisterFunction)
	mux.HandleFunc("GET /v1/functions", s.handleListFunctions)
	mux.HandleFunc("GET /v1/functions/{name}/status", s.handleFunctionStatus)
	mux.HandleFunc("POST /v1/functions/{name}/traffic", s.handleSetTraffic)
	mux.HandleFunc("POST /v1/functions/render-helm", s.handleRenderHelm)
	mux.HandleFunc("POST /v1/reconcile", s.handleReconcile)
	mux.HandleFunc("POST /v1/prewarm/evaluate", s.handleEvaluatePrewarm)
	mux.HandleFunc("POST /v1/gitops/argocd-app", s.handleArgoCDApp)
	mux.HandleFunc("POST /v1/workflows", s.handleRegisterWorkflow)
	mux.HandleFunc("GET /v1/workflows/{name}", s.handleGetWorkflow)
	mux.HandleFunc("GET /v1/metering", s.handleMetering)
	mux.HandleFunc("GET /ui/", s.handlePortalUI)
	mux.HandleFunc("GET /ui", s.handlePortalUI)
	return s.MultiTenantMiddleware(mux)
}

func (s *Server) handleSetTraffic(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Traffic []TrafficTarget `json:"traffic"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.SetTraffic(r.Context(), r.PathValue("name"), req.Traffic); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, http.StatusOK, map[string]any{"status": "updated", "name": r.PathValue("name"), "traffic": req.Traffic})
}

func (s *Server) handleRegisterFunction(w http.ResponseWriter, r *http.Request) {
	var fn FunctionSpec
	if err := json.NewDecoder(r.Body).Decode(&fn); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if fn.Tenant == "" {
		if claims, ok := pulsefn.TenantFromContext(r.Context()); ok && claims.TenantID != "" {
			fn.Tenant = claims.TenantID
		}
	}
	if err := s.RegisterFunction(r.Context(), fn); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, http.StatusOK, map[string]string{"status": "registered", "name": fn.Name})
}

func (s *Server) handleListFunctions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListFunctions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if claims, ok := pulsefn.TenantFromContext(r.Context()); ok && claims.TenantID != "" {
		filtered := make([]FunctionSpec, 0, len(list))
		for _, fn := range list {
			if fn.Tenant == "" || fn.Tenant == claims.TenantID {
				filtered = append(filtered, fn)
			}
		}
		list = filtered
	}
	if list == nil {
		list = []FunctionSpec{}
	}
	writeOK(w, http.StatusOK, map[string]any{"functions": list})
}

func (s *Server) handleMetering(w http.ResponseWriter, _ *http.Request) {
	var items []TenantMetering
	if s.metering != nil {
		items = s.metering.Snapshot()
	}
	if items == nil {
		items = []TenantMetering{}
	}
	writeOK(w, http.StatusOK, map[string]any{"metering": items})
}

func (s *Server) handleRenderHelm(w http.ResponseWriter, r *http.Request) {
	out, err := s.RenderHelmValuesYAML(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListFunctions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out, err := s.RenderHelmValuesYAML(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	names := make([]string, 0, len(list))
	for _, fn := range list {
		names = append(names, fn.Name)
	}
	res, err := s.reconciler.Reconcile(r.Context(), out, names)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, http.StatusOK, res)
}

func (s *Server) handleFunctionStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	_, ok, err := s.store.GetFunction(r.Context(), name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "function not found")
		return
	}
	writeOK(w, http.StatusOK, s.reconciler.GetFunctionStatus(name))
}

func (s *Server) handleEvaluatePrewarm(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	if r.Body != nil {
		var req struct {
			At string `json:"at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.At != "" {
			parsed, parseErr := time.Parse(time.RFC3339, req.At)
			if parseErr != nil {
				writeErr(w, http.StatusBadRequest, "invalid RFC3339 'at' timestamp")
				return
			}
			now = parsed
		}
	}
	list, err := s.store.ListFunctions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated := make(map[string]int)
	for _, fn := range list {
		if len(fn.PrewarmSchedules) == 0 {
			continue
		}
		targetMin := fn.EvaluatePrewarmMinScale(now)
		updated[fn.Name] = targetMin
		if targetMin != fn.MinScale {
			fn.MinScale = targetMin
			if err := s.store.SaveFunction(r.Context(), fn); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	writeOK(w, http.StatusOK, map[string]any{"evaluatedAt": now.Format(time.RFC3339), "minScale": updated})
}

func (s *Server) handleArgoCDApp(w http.ResponseWriter, r *http.Request) {
	var req ArgoCDAppRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := RenderArgoCDApplicationYAML(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (s *Server) handleRegisterWorkflow(w http.ResponseWriter, r *http.Request) {
	var wf workflow.WorkflowSpec
	if err := json.NewDecoder(r.Body).Decode(&wf); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.RegisterWorkflow(r.Context(), wf); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, http.StatusOK, map[string]string{"status": "registered", "name": wf.Name})
}

func (s *Server) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	wf, ok, err := s.store.GetWorkflow(r.Context(), r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "workflow not found")
		return
	}
	writeOK(w, http.StatusOK, wf)
}

func writeOK(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeOK(w, status, map[string]string{"error": msg})
}
