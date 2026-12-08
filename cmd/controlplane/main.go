package main

import (
	"os"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

func main() {
	logger := pulsefn.NewLogger("pulsefn-controlplane")
	orchURL := os.Getenv("ORCHESTRATION_URL")
	srv := NewServer(orchURL, logger)

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	ctx, cancel := pulsefn.SignalContext()
	defer cancel()

	if err := pulsefn.RunHTTP(ctx, addr, srv.Handler(), logger); err != nil {
		logger.Error("controlplane server exited", "err", err)
		os.Exit(1)
	}
}
