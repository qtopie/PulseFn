package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn/knfunc"
)

func main() {
	logger := pulsefn.NewLogger("knfunc-probe")

	handler := knfunc.NewCloudEventHandler(func(_ context.Context, ev knfunc.CloudEvent) (*knfunc.CloudEvent, error) {
		var payload map[string]any
		_ = json.Unmarshal(ev.Data, &payload)
		reply, _ := json.Marshal(map[string]any{
			"status":  "processed",
			"eventId": ev.ID,
			"type":    ev.Type,
			"input":   payload,
		})
		return &knfunc.CloudEvent{
			ID:     "reply-" + ev.ID,
			Source: "pulsefn/knfunc-probe",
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
		logger.Error("knfunc-probe exited with error", "err", err)
		os.Exit(1)
	}
}
