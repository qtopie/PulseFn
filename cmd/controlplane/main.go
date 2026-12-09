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
	srv.SetGitOpsConfig(GitOpsConfig{
		RepoPath:   os.Getenv("CONTROLPLANE_GITOPS_REPO"),
		Branch:     os.Getenv("CONTROLPLANE_GITOPS_BRANCH"),
		ValuesPath: os.Getenv("CONTROLPLANE_GITOPS_VALUES_PATH"),
	})

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	ctx, cancel := pulsefn.SignalContext()
	defer cancel()

	metrics := pulsefn.NewMetricsRegistry()
	handler := pulsefn.ObservabilityMiddleware("controlplane", metrics,
		pulsefn.JWTAuthMiddleware(srv.Handler(), pulsefn.AuthConfig{
			BearerToken: os.Getenv("PULSEFN_AUTH_TOKEN"),
			JWTSecret:   os.Getenv("PULSEFN_JWT_SECRET"),
		}),
	)
	if err := pulsefn.RunHTTP(ctx, addr, handler, logger); err != nil {
		logger.Error("controlplane server exited", "err", err)
		os.Exit(1)
	}
}
