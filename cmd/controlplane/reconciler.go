package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GitOpsConfig configures the ControlPlane GitOps reconciler.
type GitOpsConfig struct {
	RepoPath   string
	Branch     string
	ValuesPath string
}

// ReconcileResult describes the outcome of a GitOps reconcile cycle.
type ReconcileResult struct {
	Status     string `json:"status"`
	CommitSHA  string `json:"commitSha,omitempty"`
	ValuesPath string `json:"valuesPath"`
	Timestamp  string `json:"timestamp"`
	Functions  int    `json:"functions"`
}

// FunctionStatus describes the deployment and readiness status of a function.
type FunctionStatus struct {
	Name         string `json:"name"`
	Phase        string `json:"phase"`
	Revision     string `json:"revision,omitempty"`
	LastSyncedAt string `json:"lastSyncedAt,omitempty"`
	Message      string `json:"message,omitempty"`
}

// GitOpsReconciler renders Helm values into a GitOps repository and tracks sync status.
type GitOpsReconciler struct {
	cfg      GitOpsConfig
	mu       sync.RWMutex
	statuses map[string]FunctionStatus
}

// NewGitOpsReconciler creates a GitOpsReconciler with sensible defaults.
func NewGitOpsReconciler(cfg GitOpsConfig) *GitOpsReconciler {
	if cfg.Branch == "" {
		cfg.Branch = "main"
	}
	if cfg.ValuesPath == "" {
		cfg.ValuesPath = "charts/pulsefn/values-generated.yaml"
	}
	return &GitOpsReconciler{
		cfg:      cfg,
		statuses: make(map[string]FunctionStatus),
	}
}

// Reconcile writes the rendered Helm values YAML to the GitOps repository (if configured),
// commits any diff, and updates function sync statuses.
func (r *GitOpsReconciler) Reconcile(ctx context.Context, valuesYAML []byte, fnNames []string) (ReconcileResult, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res := ReconcileResult{
		ValuesPath: r.cfg.ValuesPath,
		Timestamp:  now,
		Functions:  len(fnNames),
	}

	if r.cfg.RepoPath == "" {
		res.Status = "dry-run"
		res.CommitSHA = "dry-run"
		r.updateStatuses(fnNames, "Synced", "dry-run", now, "reconciled in dry-run mode")
		return res, nil
	}

	targetFile := filepath.Join(r.cfg.RepoPath, r.cfg.ValuesPath)
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		return res, fmt.Errorf("mkdir gitops values dir: %w", err)
	}
	if err := os.WriteFile(targetFile, valuesYAML, 0o600); err != nil {
		return res, fmt.Errorf("write gitops values: %w", err)
	}

	if err := runGit(ctx, r.cfg.RepoPath, "add", r.cfg.ValuesPath); err != nil {
		return res, err
	}

	statusOut, err := runGitOut(ctx, r.cfg.RepoPath, "status", "--porcelain", r.cfg.ValuesPath)
	if err != nil {
		return res, err
	}
	if strings.TrimSpace(statusOut) != "" {
		if err := runGit(
			ctx,
			r.cfg.RepoPath,
			"-c", "user.name=pulsefn-controlplane",
			"-c", "user.email=controlplane@pulsefn.local",
			"commit", "-m", "chore(gitops): reconcile pulsefn functions",
		); err != nil {
			return res, err
		}
		res.Status = "committed"
	} else {
		res.Status = "unchanged"
	}

	sha, err := runGitOut(ctx, r.cfg.RepoPath, "rev-parse", "HEAD")
	if err != nil {
		return res, err
	}
	res.CommitSHA = strings.TrimSpace(sha)
	r.updateStatuses(fnNames, "Synced", res.CommitSHA, now, "synced to gitops repository")
	return res, nil
}

func (r *GitOpsReconciler) updateStatuses(fnNames []string, phase, rev, ts, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range fnNames {
		r.statuses[name] = FunctionStatus{
			Name:         name,
			Phase:        phase,
			Revision:     rev,
			LastSyncedAt: ts,
			Message:      msg,
		}
	}
}

// GetFunctionStatus returns the tracked deployment status for a function.
func (r *GitOpsReconciler) GetFunctionStatus(name string) FunctionStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if st, ok := r.statuses[name]; ok {
		return st
	}
	return FunctionStatus{
		Name:    name,
		Phase:   "Pending",
		Message: "awaiting gitops reconcile",
	}
}

func runGit(ctx context.Context, repo string, args ...string) error {
	_, err := runGitOut(ctx, repo, args...)
	return err
}

func runGitOut(ctx context.Context, repo string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", repo}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
