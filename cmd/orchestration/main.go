package main

import (
	"fmt"
	"os"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/workflow"
)

func main() {
	logger := pulsefn.NewLogger("pulsefn-orchestration")

	daprPort := os.Getenv("DAPR_HTTP_PORT")
	if daprPort == "" {
		daprPort = "3500"
	}
	stateStore := os.Getenv("DAPR_STATESTORE")
	pubsubName := os.Getenv("DAPR_PUBSUB")

	daprClient := workflow.NewDaprHTTPClient(
		fmt.Sprintf("http://127.0.0.1:%s", daprPort),
		stateStore,
		pubsubName,
	)
	engine := NewEngine(daprClient, daprClient, logger)

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	ctx, cancel := pulsefn.SignalContext()
	defer cancel()

	engine.StartBackgroundLoops(ctx, 10*time.Second)

	metrics := pulsefn.NewMetricsRegistry()
	handler := pulsefn.ObservabilityMiddleware("orchestration", metrics,
		pulsefn.JWTAuthMiddleware(engine.Handler(), pulsefn.AuthConfig{
			BearerToken: os.Getenv("PULSEFN_AUTH_TOKEN"),
			JWTSecret:   os.Getenv("PULSEFN_JWT_SECRET"),
		}),
	)
	if err := pulsefn.RunHTTP(ctx, addr, handler, logger); err != nil {
		logger.Error("orchestration server exited", "err", err)
		os.Exit(1)
	}
}
