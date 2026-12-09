package main

import (
	"os"
	"strings"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

func main() {
	logger := pulsefn.NewLogger("mcp-gateway")
	gw := NewGateway(logger)

	// Optional static/env backend registration: "probe=http://sync-http-probe.pulsefn-workloads.svc.cluster.local"
	if raw := os.Getenv("PULSEFN_MCP_BACKENDS"); raw != "" {
		for _, entry := range strings.Split(raw, ",") {
			parts := strings.SplitN(strings.TrimSpace(entry), "=", 2)
			if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
				gw.RegisterBackend(parts[0], strings.TrimRight(parts[1], "/"))
			}
		}
	}

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	ctx, cancel := pulsefn.SignalContext()
	defer cancel()

	handler := pulsefn.AuthMiddleware(gw.Handler(), os.Getenv("PULSEFN_AUTH_TOKEN"))
	if err := pulsefn.RunHTTP(ctx, addr, handler, logger); err != nil {
		logger.Error("gateway exited with error", "err", err)
		os.Exit(1)
	}
}
