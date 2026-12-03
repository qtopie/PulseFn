// Package main provides a minimal stateless asynchronous Job probe for
// verifying KEDA ScaledJob execution, exit codes, and structured output.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type jobResult struct {
	Status     string `json:"status"`
	TargetRepo string `json:"target_repo"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

func main() {
	start := time.Now()
	repo := os.Getenv("TARGET_REPO")
	if repo == "" {
		repo = "default"
	}
	pipelineCmd := os.Getenv("PIPELINE_CMD")
	if pipelineCmd == "" {
		pipelineCmd = "echo pulsefn-async-probe-ok"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", pipelineCmd)
	output, err := cmd.CombinedOutput()

	res := jobResult{
		Status:     "passed",
		TargetRepo: repo,
		ExitCode:   0,
		DurationMs: time.Since(start).Milliseconds(),
	}

	if err != nil {
		res.Status = "failed"
		res.ExitCode = 1
		if exitErr, ok := err.(*exec.ExitError); ok {
			res.ExitCode = exitErr.ExitCode()
		}
		res.Error = fmt.Sprintf("%v: %s", err, string(output))
	}

	_ = json.NewEncoder(os.Stdout).Encode(res)
	if res.ExitCode != 0 {
		os.Exit(res.ExitCode)
	}
}
