package main

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

func main() {
	logger := pulsefn.NewLogger("pulsefn-lambda-shim")
	shim := NewShim(30 * time.Second)

	runtimeAddr := os.Getenv("LAMBDA_RUNTIME_API_ADDR")
	if runtimeAddr == "" {
		runtimeAddr = "127.0.0.1:9001"
	}
	ingressAddr := os.Getenv("LISTEN_ADDR")
	if ingressAddr == "" {
		ingressAddr = ":8080"
	}

	ctx, cancel := pulsefn.SignalContext()
	defer cancel()

	go func() {
		srv := &http.Server{
			Addr:              runtimeAddr,
			Handler:           shim.RuntimeAPIHandler(),
			ReadHeaderTimeout: 5 * time.Second,
		}
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("runtime API server exited", "err", err)
		}
	}()

	if cmdLine := strings.Fields(os.Getenv("LAMBDA_HANDLER_CMD")); len(cmdLine) > 0 {
		cmd := exec.CommandContext(ctx, cmdLine[0], cmdLine[1:]...)
		cmd.Env = append(os.Environ(), "AWS_LAMBDA_RUNTIME_API="+runtimeAddr)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			logger.Error("failed to start lambda handler", "err", err)
			os.Exit(1)
		}
	}

	if err := pulsefn.RunHTTP(ctx, ingressAddr, shim.IngressHandler(), logger); err != nil {
		logger.Error("lambda-shim ingress exited", "err", err)
		os.Exit(1)
	}
}
