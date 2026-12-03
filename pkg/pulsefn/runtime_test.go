package pulsefn

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestRunHTTP_HealthzAndGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	addr := ln.Addr().String()

	userHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/echo" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("pong"))
			return
		}
		http.NotFound(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- RunHTTPOnListener(ctx, addr, ln, userHandler, NewLogger("test-probe"))
	}()

	// Verify /healthz returns 200 {"status":"ok"}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /healthz failed: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("unexpected healthz status: %v", body)
	}

	// Verify user handler works
	echoResp, err := client.Get("http://" + addr + "/echo")
	if err != nil {
		t.Fatalf("GET /echo failed: %v", err)
	}
	_ = echoResp.Body.Close()
	if echoResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /echo, got %d", echoResp.StatusCode)
	}

	// Trigger graceful shutdown
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean shutdown, got err: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down in time")
	}
}
