package main

import (
	"os"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

func main() {
	logger := pulsefn.NewLogger("pulsefn-controlplane")

	dbDriver := os.Getenv("CONTROLPLANE_DB_DRIVER")
	dbDSN := os.Getenv("CONTROLPLANE_DB_DSN")
	store, err := OpenSQLStore(dbDriver, dbDSN)
	if err != nil {
		logger.Error("failed to initialize controlplane store", "err", err)
		os.Exit(1)
	}
	defer func() { _ = store.Close() }()

	orchURL := os.Getenv("ORCHESTRATION_URL")
	srv := NewServer(store, orchURL, logger)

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
