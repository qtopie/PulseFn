package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CommandRunner executes external CLI commands (injectable for tests).
type CommandRunner func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error

var defaultCommandRunner CommandRunner = func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if out != nil {
		cmd.Stdout = out
		cmd.Stderr = out
	} else {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	}
	return cmd.Run()
}

const initMainTemplate = `package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn/knfunc"
)

func main() {
	logger := pulsefn.NewLogger("%s")
	handler := knfunc.NewCloudEventHandler(func(_ context.Context, ev knfunc.CloudEvent) (*knfunc.CloudEvent, error) {
		reply, _ := json.Marshal(map[string]any{"status": "ok", "eventId": ev.ID})
		return &knfunc.CloudEvent{
			ID:     "reply-" + ev.ID,
			Source: "pulsefn/%s",
			Type:   ev.Type + ".reply",
			Data:   reply,
		}, nil
	})

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	ctx, cancel := pulsefn.SignalContext()
	defer cancel()
	if err := pulsefn.RunHTTP(ctx, addr, handler, logger); err != nil {
		logger.Error("server exited", "err", err)
		os.Exit(1)
	}
}
`

const initFYAMLTemplate = `specVersion: 0.36.0
name: %s
runtime: go
image: pulsefn/%s:latest
run:
  envs:
    - name: LOG_LEVEL
      value: info
deploy:
  options:
    scale:
      min: 0
      max: 10
      target: 10
`

// InitFunction scaffolds a new PulseFn Knative Function (main.go + f.yaml).
func InitFunction(name, dir string) error {
	if name == "" {
		name = "hello-fn"
	}
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(fmt.Sprintf(initMainTemplate, name, name)), 0o600); err != nil {
		return err
	}
	fPath := filepath.Join(dir, "f.yaml")
	return os.WriteFile(fPath, []byte(fmt.Sprintf(initFYAMLTemplate, name, name)), 0o600)
}

// InvokeEndpoint sends an HTTP JSON or CloudEvents Binary Mode request to url.
func InvokeEndpoint(ctx context.Context, url, data, ceType string, out io.Writer) (int, error) {
	if url == "" {
		return 0, fmt.Errorf("url is required")
	}
	if data == "" {
		data = `{}`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBufferString(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if ceType != "" {
		req.Header.Set("Ce-Specversion", "1.0")
		req.Header.Set("Ce-Id", fmt.Sprintf("cli-%d", time.Now().UnixNano()))
		req.Header.Set("Ce-Source", "pulsefn/cli")
		req.Header.Set("Ce-Type", ceType)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil {
		_, _ = fmt.Fprintf(out, "HTTP %d\n%s\n", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.StatusCode, nil
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	name := fs.String("name", "hello-fn", "function name")
	dir := fs.String("dir", ".", "target directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := InitFunction(*name, *dir); err != nil {
		return err
	}
	fmt.Printf("initialized PulseFn function %q in %s (main.go, f.yaml)\n", *name, *dir)
	return nil
}

func runInvoke(args []string) error {
	fs := flag.NewFlagSet("invoke", flag.ContinueOnError)
	url := fs.String("url", "http://127.0.0.1:8080", "target function endpoint URL")
	data := fs.String("data", `{"hello":"pulsefn"}`, "JSON request payload")
	ceType := fs.String("ce-type", "", "optional CloudEvents ce-type (enables CloudEvents Binary Mode)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	status, err := InvokeEndpoint(context.Background(), *url, *data, *ceType, os.Stdout)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("invoke returned HTTP %d", status)
	}
	return nil
}

func runDev(args []string) error {
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	filePath := fs.String("f", "", "path to f.yaml / func.yaml / faas.json")
	port := fs.String("port", "8080", "local listen port")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolved, err := ResolveManifestPath(*filePath)
	if err != nil {
		return err
	}
	m, err := LoadManifest(resolved)
	if err != nil {
		return err
	}
	m, err = normalizeAndValidate(m)
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	dir := filepath.Dir(resolved)
	cmd := exec.CommandContext(ctx, "go", "run", ".")
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	env := append(os.Environ(), "LISTEN_ADDR=:"+*port)
	for k, v := range m.Env {
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}
	cmd.Env = env

	fmt.Printf("starting %s in local dev mode on :%s (manifest=%s)\n", m.Name, *port, resolved)
	return cmd.Run()
}

// DeployOptions configures pulsefn deploy.
type DeployOptions struct {
	ControlPlaneURL string
	Token           string
	ImageOverride   string
	Reconcile       bool
}

// DeployManifest registers a normalized FunctionManifest with the ControlPlane and optionally triggers GitOps reconcile.
func DeployManifest(ctx context.Context, m FunctionManifest, opts DeployOptions, out io.Writer) error {
	if opts.ControlPlaneURL == "" {
		opts.ControlPlaneURL = "http://127.0.0.1:8080"
	}
	baseURL := strings.TrimRight(opts.ControlPlaneURL, "/")
	if opts.ImageOverride != "" {
		m.Image = opts.ImageOverride
	}

	payload := map[string]any{
		"name":              m.Name,
		"mode":              m.Mode,
		"image":             m.Image,
		"port":              m.Port,
		"minScale":          m.MinScale,
		"maxScale":          m.MaxScale,
		"targetConcurrency": m.TargetConcurrency,
		"timeoutSeconds":    m.TimeoutSeconds,
		"labels":            m.Labels,
		"env":               m.Env,
		"traffic":           m.Traffic,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/functions", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if opts.Token != "" {
		req.Header.Set("Authorization", "Bearer "+opts.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("register function: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("controlplane returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		_, _ = fmt.Fprintf(out, "registered %s -> %s\n", m.Name, baseURL)
	}

	if opts.Reconcile {
		recReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/reconcile", nil)
		if err != nil {
			return err
		}
		if opts.Token != "" {
			recReq.Header.Set("Authorization", "Bearer "+opts.Token)
		}
		recResp, err := client.Do(recReq)
		if err != nil {
			return fmt.Errorf("reconcile: %w", err)
		}
		recBody, _ := io.ReadAll(io.LimitReader(recResp.Body, 1<<20))
		_ = recResp.Body.Close()
		if recResp.StatusCode >= 300 {
			return fmt.Errorf("reconcile returned HTTP %d: %s", recResp.StatusCode, strings.TrimSpace(string(recBody)))
		}
		if out != nil {
			_, _ = fmt.Fprintf(out, "reconciled: %s\n", strings.TrimSpace(string(recBody)))
		}
	}
	return nil
}

func runDeploy(args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	filePath := fs.String("f", "", "path to f.yaml / func.yaml / faas.json")
	cpURL := fs.String("controlplane", "http://127.0.0.1:8080", "ControlPlane base URL")
	token := fs.String("token", os.Getenv("PULSEFN_AUTH_TOKEN"), "ControlPlane Bearer token")
	image := fs.String("image", "", "override container image")
	reconcile := fs.Bool("reconcile", true, "trigger GitOps reconcile after registration")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolved, err := ResolveManifestPath(*filePath)
	if err != nil {
		return err
	}
	m, err := LoadManifest(resolved)
	if err != nil {
		return err
	}
	m, err = normalizeAndValidate(m)
	if err != nil {
		return err
	}
	return DeployManifest(context.Background(), m, DeployOptions{
		ControlPlaneURL: *cpURL,
		Token:           *token,
		ImageOverride:   *image,
		Reconcile:       *reconcile,
	}, os.Stdout)
}

// FetchLogs invokes kubectl logs for a Knative or KEDA function.
func FetchLogs(ctx context.Context, runner CommandRunner, name, namespace string, tail int, follow bool, out io.Writer) error {
	if name == "" {
		return fmt.Errorf("function name is required")
	}
	if namespace == "" {
		namespace = "default"
	}
	if tail <= 0 {
		tail = 100
	}
	if runner == nil {
		runner = defaultCommandRunner
	}
	kArgs := []string{
		"logs",
		"-n", namespace,
		"-l", "serving.knative.dev/service=" + name,
		"-c", "user-container",
		"--tail=" + strconv.Itoa(tail),
	}
	if follow {
		kArgs = append(kArgs, "-f")
	}
	return runner(ctx, "", out, "kubectl", kArgs...)
}

func runLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	name := fs.String("n", "", "function name")
	namespace := fs.String("namespace", "default", "Kubernetes namespace")
	tail := fs.Int("tail", 100, "number of log lines")
	follow := fs.Bool("follow", false, "stream logs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return FetchLogs(context.Background(), defaultCommandRunner, *name, *namespace, *tail, *follow, os.Stdout)
}

// BuildPlan resolves the container build command and arguments based on manifest runtime.
func BuildPlan(m FunctionManifest, push bool, builder string) (string, []string, error) {
	if m.Image == "" {
		return "", nil, fmt.Errorf("image is required for build")
	}
	rt := strings.ToLower(strings.TrimSpace(m.Runtime))
	if rt == "" || strings.HasPrefix(rt, "go") {
		args := []string{"build", "--bare"}
		if !push {
			args = append(args, "--local")
		}
		args = append(args, ".")
		return "ko", args, nil
	}

	switch {
	case strings.HasPrefix(rt, "python"), strings.HasPrefix(rt, "node"), strings.HasPrefix(rt, "rust"):
		if strings.EqualFold(builder, "docker") {
			args := []string{"build", "-t", m.Image, "."}
			return "docker", args, nil
		}
		args := []string{"build", m.Image, "--builder", "paketobuildpacks/builder-jammy-base"}
		if push {
			args = append(args, "--publish")
		}
		return "pack", args, nil
	default:
		return "", nil, fmt.Errorf("unsupported runtime %q for pulsefn build", m.Runtime)
	}
}

// BuildManifest executes (or prints in dry-run mode) the routed build command.
func BuildManifest(ctx context.Context, runner CommandRunner, m FunctionManifest, dir string, push, dryRun bool, builder string, out io.Writer) error {
	bin, args, err := BuildPlan(m, push, builder)
	if err != nil {
		return err
	}
	if dryRun {
		if out != nil {
			_, _ = fmt.Fprintf(out, "[dry-run] %s %s\n", bin, strings.Join(args, " "))
		}
		return nil
	}
	if runner == nil {
		runner = defaultCommandRunner
	}
	return runner(ctx, dir, out, bin, args...)
}

func runBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	filePath := fs.String("f", "", "path to f.yaml / func.yaml / faas.json")
	push := fs.Bool("push", false, "push built image to registry")
	dryRun := fs.Bool("dry-run", false, "print build command without executing")
	builder := fs.String("builder", "", "override polyglot builder (pack or docker)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolved, err := ResolveManifestPath(*filePath)
	if err != nil {
		return err
	}
	m, err := LoadManifest(resolved)
	if err != nil {
		return err
	}
	m, err = normalizeAndValidate(m)
	if err != nil {
		return err
	}
	return BuildManifest(context.Background(), defaultCommandRunner, m, filepath.Dir(resolved), *push, *dryRun, *builder, os.Stdout)
}
