package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestValidateAndRenderManifest(t *testing.T) {
	valid := FunctionManifest{
		Name:  "sync-http-probe",
		Mode:  "sync",
		Image: "pulsefn/sync-http-probe:latest",
		Labels: map[string]string{
			"mcp.pulsefn.dev/enabled": "true",
		},
	}
	if err := ValidateManifest(valid); err != nil {
		t.Fatalf("expected valid manifest, got error: %v", err)
	}

	out, err := RenderTFVars([]FunctionManifest{valid})
	if err != nil {
		t.Fatalf("RenderTFVars failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if _, ok := parsed["functions"]; !ok {
		t.Fatalf("expected 'functions' key in rendered tfvars: %s", string(out))
	}

	invalid := FunctionManifest{Name: "bad", Mode: "invalid", Image: "img:latest"}
	if err := ValidateManifest(invalid); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}

func TestCLI_ValidateSubcommand(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "fn.json")
	if err := os.WriteFile(p, []byte(`{"name":"demo","mode":"async","image":"demo:v1"}`), 0o600); err != nil {
		t.Fatalf("write temp manifest: %v", err)
	}
	if err := run([]string{"validate", "-f", p}); err != nil {
		t.Fatalf("validate failed: %v", err)
	}
}

// SPEC-PFN-006: Dual-format faas.json & f.yml loading + case-sensitive env/labels
func TestDualFormatParityAndCasePreservation(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "faas.json")
	yamlPath := filepath.Join(dir, "f.yml")

	jsonContent := `{
  "name": "order-http",
  "image": "ghcr.io/pulsefn/order:v1",
  "env": {
    "LOG_LEVEL": "info",
    "MixedCaseKey": "Val1"
  },
  "labels": {
    "mcp.pulsefn.dev/Enabled": "true"
  },
  "triggers": [
    { "type": "http", "port": 8080 }
  ]
}`
	yamlContent := `name: order-http
image: ghcr.io/pulsefn/order:v1
env:
  LOG_LEVEL: info
  MixedCaseKey: Val1
labels:
  mcp.pulsefn.dev/Enabled: "true"
triggers:
  - type: http
    port: 8080
`
	if err := os.WriteFile(jsonPath, []byte(jsonContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	mJSON, err := LoadManifest(jsonPath)
	if err != nil {
		t.Fatalf("LoadManifest(json) failed: %v", err)
	}
	mYAML, err := LoadManifest(yamlPath)
	if err != nil {
		t.Fatalf("LoadManifest(yaml) failed: %v", err)
	}

	outJSON, err := RenderTFVars([]FunctionManifest{mJSON})
	if err != nil {
		t.Fatalf("RenderTFVars(json) failed: %v", err)
	}
	outYAML, err := RenderTFVars([]FunctionManifest{mYAML})
	if err != nil {
		t.Fatalf("RenderTFVars(yaml) failed: %v", err)
	}

	var parsedJSON, parsedYAML map[string]any
	if err := json.Unmarshal(outJSON, &parsedJSON); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(outYAML, &parsedYAML); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsedJSON, parsedYAML) {
		t.Fatalf("expected identical rendered tfvars:\nJSON: %s\nYAML: %s", outJSON, outYAML)
	}

	if mYAML.Env["LOG_LEVEL"] != "info" || mYAML.Env["MixedCaseKey"] != "Val1" {
		t.Fatalf("env key casing not preserved: %+v", mYAML.Env)
	}
	if mYAML.Labels["mcp.pulsefn.dev/Enabled"] != "true" {
		t.Fatalf("label key casing not preserved: %+v", mYAML.Labels)
	}
}

func TestAutoDiscoverManifest(t *testing.T) {
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	if _, err := ResolveManifestPath(""); err == nil {
		t.Fatal("expected error when no default manifest exists")
	}

	if err := os.WriteFile(filepath.Join(dir, "f.yml"), []byte("name: yml-fn\nimage: img:v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveManifestPath("")
	if err != nil {
		t.Fatalf("ResolveManifestPath failed: %v", err)
	}
	if got != "f.yml" {
		t.Fatalf("expected f.yml, got %q", got)
	}

	// faas.json takes precedence over f.yml when both exist
	if err := os.WriteFile(filepath.Join(dir, "faas.json"), []byte(`{"name":"json-fn","image":"img:v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveManifestPath("")
	if err != nil {
		t.Fatalf("ResolveManifestPath failed: %v", err)
	}
	if got != "faas.json" {
		t.Fatalf("expected faas.json precedence, got %q", got)
	}
}

// SPEC-PFN-007: SQS trigger rendering & mixed trigger rejection
func TestSQSTriggerAndMixedValidation(t *testing.T) {
	sqsManifest := FunctionManifest{
		Name:  "sqs-worker",
		Image: "ghcr.io/pulsefn/sqs-worker:v1",
		Triggers: []TriggerSpec{
			{
				Type:        "sqs",
				QueueURL:    "https://sqs.us-east-1.amazonaws.com/123456789012/orders",
				AWSRegion:   "us-east-1",
				QueueLength: 10,
				AuthRef:     "aws-irsa-auth",
			},
		},
	}

	out, err := RenderTFVars([]FunctionManifest{sqsManifest})
	if err != nil {
		t.Fatalf("RenderTFVars(sqs) failed: %v", err)
	}

	var root struct {
		Functions map[string]struct {
			Mode          string `json:"mode"`
			AsyncTriggers []struct {
				Type              string            `json:"type"`
				Metadata          map[string]string `json:"metadata"`
				AuthenticationRef *struct {
					Name string `json:"name"`
				} `json:"authenticationRef"`
			} `json:"async_triggers"`
		} `json:"functions"`
	}
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	fn := root.Functions["sqs-worker"]
	if fn.Mode != "async" {
		t.Fatalf("expected inferred mode 'async', got %q", fn.Mode)
	}
	if len(fn.AsyncTriggers) != 1 || fn.AsyncTriggers[0].Type != "aws-sqs-queue" {
		t.Fatalf("unexpected async_triggers: %+v", fn.AsyncTriggers)
	}
	if fn.AsyncTriggers[0].AuthenticationRef == nil || fn.AsyncTriggers[0].AuthenticationRef.Name != "aws-irsa-auth" {
		t.Fatalf("expected authenticationRef 'aws-irsa-auth', got %+v", fn.AsyncTriggers[0].AuthenticationRef)
	}

	mixed := FunctionManifest{
		Name:  "mixed-fn",
		Image: "img:v1",
		Triggers: []TriggerSpec{
			{Type: "http"},
			{Type: "sqs", QueueURL: "https://sqs.example/q", AWSRegion: "us-east-1"},
		},
	}
	if err := ValidateManifest(mixed); err == nil {
		t.Fatal("expected error when mixing sync (http) and async (sqs) triggers")
	}
}

func TestRenderHelmValues_WithDaprAndFormatFlag(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "faas.json")
	raw := `{
  "name": "helm-dapr-fn",
  "mode": "sync",
  "image": "pulsefn/sync-http-probe:v1",
  "port": 8080,
  "dapr": {
    "enabled": true,
    "app_id": "custom-app",
    "app_port": 8080
  }
}`
	if err := os.WriteFile(manifestPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest failed: %v", err)
	}
	out, err := RenderHelmValues([]FunctionManifest{m})
	if err != nil {
		t.Fatalf("RenderHelmValues failed: %v", err)
	}

	var parsed struct {
		Functions map[string]struct {
			Mode string `json:"mode"`
			Dapr struct {
				Enabled bool   `json:"enabled"`
				AppID   string `json:"appId"`
				AppPort int    `json:"appPort"`
			} `json:"dapr"`
		} `json:"functions"`
	}
	if err := yaml.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal helm yaml failed: %v", err)
	}
	fn, ok := parsed.Functions["helm-dapr-fn"]
	if !ok {
		t.Fatalf("expected 'helm-dapr-fn' in output: %s", string(out))
	}
	if !fn.Dapr.Enabled || fn.Dapr.AppID != "custom-app" || fn.Dapr.AppPort != 8080 {
		t.Fatalf("unexpected dapr values: %+v", fn.Dapr)
	}

	if err := run([]string{"render", "-f", manifestPath, "-format", "helm"}); err != nil {
		t.Fatalf("cli render -format helm failed: %v", err)
	}
	if err := run([]string{"render", "-f", manifestPath, "-format", "unknown"}); err == nil {
		t.Fatal("expected error for unsupported render format")
	}
}

// SPEC-KNFN-001: Native f.yaml / Knative func.yaml parsing and Helm rendering
func TestKnativeFuncYAML_NativeSupport(t *testing.T) {
	dir := t.TempDir()
	fPath := filepath.Join(dir, "f.yaml")
	content := `specVersion: 0.36.0
name: kn-order-fn
runtime: go
image: pulsefn/kn-order-fn:v1
run:
  envs:
    - name: LOG_LEVEL
      value: debug
deploy:
  labels:
    - key: team
      value: core
  options:
    scale:
      min: 1
      max: 25
      target: 15
dapr:
  enabled: true
`
	if err := os.WriteFile(fPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(fPath)
	if err != nil {
		t.Fatalf("LoadManifest failed: %v", err)
	}
	out, err := RenderHelmValues([]FunctionManifest{m})
	if err != nil {
		t.Fatalf("RenderHelmValues failed: %v", err)
	}

	var parsed struct {
		Functions map[string]struct {
			Mode              string            `json:"mode"`
			MinScale          int               `json:"minScale"`
			MaxScale          int               `json:"maxScale"`
			TargetConcurrency int               `json:"targetConcurrency"`
			Env               map[string]string `json:"env"`
			Labels            map[string]string `json:"labels"`
			Dapr              struct {
				Enabled bool `json:"enabled"`
			} `json:"dapr"`
		} `json:"functions"`
	}
	if err := yaml.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	fn := parsed.Functions["kn-order-fn"]
	if fn.Mode != "sync" || fn.MinScale != 1 || fn.MaxScale != 25 || fn.TargetConcurrency != 15 {
		t.Fatalf("unexpected scale mapping: %+v", fn)
	}
	if fn.Env["LOG_LEVEL"] != "debug" || fn.Labels["team"] != "core" || !fn.Dapr.Enabled {
		t.Fatalf("unexpected env/labels/dapr mapping: %+v", fn)
	}
}

// SPEC-TD-002: pulsefn init & invoke developer CLI workflow
func TestCLI_InitAndInvoke(t *testing.T) {
	dir := t.TempDir()
	if err := InitFunction("my-dev-fn", dir); err != nil {
		t.Fatalf("InitFunction failed: %v", err)
	}
	m, err := LoadManifest(filepath.Join(dir, "f.yaml"))
	if err != nil {
		t.Fatalf("LoadManifest(f.yaml) failed: %v", err)
	}
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("ValidateManifest failed: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Ce-Type") != "demo.ping" {
			http.Error(w, "missing ce-type", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"reply":"pong"}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	status, err := InvokeEndpoint(context.Background(), srv.URL, `{"ping":1}`, "demo.ping", &out)
	if err != nil || status != http.StatusOK {
		t.Fatalf("InvokeEndpoint failed: status=%d err=%v", status, err)
	}
	if !strings.Contains(out.String(), `"reply":"pong"`) {
		t.Fatalf("unexpected invoke output: %s", out.String())
	}
}

// SPEC-CLI-001 & SPEC-CLI-002: pulsefn deploy & pulsefn logs
func TestCLI_DeployAndLogs(t *testing.T) {
	var registered, reconciled bool
	cpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/functions":
			registered = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"registered"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/reconcile":
			reconciled = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"dry-run"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpSrv.Close()

	m := FunctionManifest{
		Name:  "deploy-fn",
		Mode:  "sync",
		Image: "pulsefn/deploy-fn:v1",
		Port:  8080,
	}
	var out bytes.Buffer
	if err := DeployManifest(context.Background(), m, DeployOptions{
		ControlPlaneURL: cpSrv.URL,
		Reconcile:       true,
	}, &out); err != nil {
		t.Fatalf("DeployManifest failed: %v", err)
	}
	if !registered || !reconciled {
		t.Fatalf("expected register and reconcile calls, got registered=%v reconciled=%v", registered, reconciled)
	}

	var gotCmd string
	var gotArgs []string
	runner := func(_ context.Context, _ string, w io.Writer, name string, args ...string) error {
		gotCmd = name
		gotArgs = args
		_, _ = w.Write([]byte("2026-12-09 log line 1\n"))
		return nil
	}
	var logOut bytes.Buffer
	if err := FetchLogs(context.Background(), runner, "hello-fn", "prod", 50, false, &logOut); err != nil {
		t.Fatalf("FetchLogs failed: %v", err)
	}
	if gotCmd != "kubectl" || !slices.Contains(gotArgs, "serving.knative.dev/service=hello-fn") || !slices.Contains(gotArgs, "--tail=50") {
		t.Fatalf("unexpected kubectl logs invocation: cmd=%s args=%v", gotCmd, gotArgs)
	}
	if !strings.Contains(logOut.String(), "log line 1") {
		t.Fatalf("unexpected log output: %s", logOut.String())
	}
}

// SPEC-POLY-001: pulsefn build runtime routing (go -> ko, python/node/rust -> pack/docker)
func TestCLI_PolyglotBuildPlan(t *testing.T) {
	binGo, argsGo, err := BuildPlan(FunctionManifest{Name: "go-fn", Runtime: "go", Image: "img:go"}, false, "")
	if err != nil || binGo != "ko" || !slices.Contains(argsGo, "--local") {
		t.Fatalf("expected ko build --local, got bin=%s args=%v err=%v", binGo, argsGo, err)
	}

	binPy, argsPy, err := BuildPlan(FunctionManifest{Name: "py-fn", Runtime: "python3.11", Image: "img:py"}, true, "")
	if err != nil || binPy != "pack" || !slices.Contains(argsPy, "--publish") {
		t.Fatalf("expected pack build --publish, got bin=%s args=%v err=%v", binPy, argsPy, err)
	}

	binNodeDocker, argsNodeDocker, err := BuildPlan(FunctionManifest{Name: "js-fn", Runtime: "nodejs20", Image: "img:js"}, false, "docker")
	if err != nil || binNodeDocker != "docker" || !slices.Contains(argsNodeDocker, "build") {
		t.Fatalf("expected docker build, got bin=%s args=%v err=%v", binNodeDocker, argsNodeDocker, err)
	}

	var out bytes.Buffer
	if err := BuildManifest(context.Background(), nil, FunctionManifest{Name: "py-fn", Runtime: "python3.11", Image: "img:py"}, ".", false, true, "", &out); err != nil {
		t.Fatalf("BuildManifest dry-run failed: %v", err)
	}
	if !strings.Contains(out.String(), "[dry-run] pack build img:py") {
		t.Fatalf("unexpected dry-run output: %s", out.String())
	}
}
