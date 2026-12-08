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

// FunctionSpec defines a function managed by the ControlPlane.
type FunctionSpec struct {
	Name              string            `json:"name"`
	Mode              string            `json:"mode,omitempty"`
	Image             string            `json:"image"`
	Port              int               `json:"port,omitempty"`
	MinScale          int               `json:"minScale,omitempty"`
	MaxScale          int               `json:"maxScale,omitempty"`
	TargetConcurrency int               `json:"targetConcurrency,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	Dapr              *DaprConfig       `json:"dapr,omitempty"`
	Traffic           []TrafficTarget   `json:"traffic,omitempty"`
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
	client           *http.Client
	logger           *slog.Logger
}

// NewServer creates a PulseFn ControlPlane Server backed by store.
func NewServer(store Store, orchestrationURL string, logger *slog.Logger) *Server {
	return &Server{
		store:            store,
		orchestrationURL: strings.TrimRight(orchestrationURL, "/"),
		client:           &http.Client{Timeout: 10 * time.Second},
		logger:           logger,
	}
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

	fn, ok, err := s.store.GetFunction(ctx, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("function %q not found", name)
	}
	fn.Traffic = targets
	return s.store.SaveFunction(ctx, fn)
}

// Handler returns the HTTP handler for the ControlPlane API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/functions", s.handleRegisterFunction)
	mux.HandleFunc("GET /v1/functions", s.handleListFunctions)
	mux.HandleFunc("POST /v1/functions/{name}/traffic", s.handleSetTraffic)
	mux.HandleFunc("POST /v1/functions/render-helm", s.handleRenderHelm)
	mux.HandleFunc("POST /v1/gitops/argocd-app", s.handleArgoCDApp)
	mux.HandleFunc("POST /v1/workflows", s.handleRegisterWorkflow)
	mux.HandleFunc("GET /v1/workflows/{name}", s.handleGetWorkflow)
	return mux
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
	if list == nil {
		list = []FunctionSpec{}
	}
	writeOK(w, http.StatusOK, map[string]any{"functions": list})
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
