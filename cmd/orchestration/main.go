package main

import (
	"fmt"
	"os"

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

	if err := pulsefn.RunHTTP(ctx, addr, engine.Handler(), logger); err != nil {
		logger.Error("orchestration server exited", "err", err)
		os.Exit(1)
	}
}
