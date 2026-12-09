// Package pulsefn provides a minimal, vendor-neutral HTTP runtime wrapper for
// cloud-native FaaS containers (health probes, structured JSON logging, and
// graceful shutdown without imposing proprietary business handler signatures).
package pulsefn

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const defaultShutdownTimeout = 5 * time.Second

// NewLogger returns a structured JSON logger writing to stdout.
func NewLogger(service string) *slog.Logger {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(h).With("service", service)
}

// AuthMiddleware enforces Bearer token authentication using constant-time
// comparison when expectedToken is non-empty. Requests to /healthz are always
// permitted for Kubernetes liveness/readiness probes.
func AuthMiddleware(next http.Handler, expectedToken string) http.Handler {
	if expectedToken == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		token := strings.TrimPrefix(auth, prefix)
		if subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WrapHandler mounts standard /healthz liveness/readiness probes alongside
// the user-provided HTTP handler.
func WrapHandler(handler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	if handler != nil {
		mux.Handle("/", handler)
	}
	return mux
}

// RunHTTP starts an HTTP server on addr and gracefully drains connections when
// ctx is cancelled. If ln is non-nil, it is used instead of binding addr.
func RunHTTP(ctx context.Context, addr string, handler http.Handler, logger *slog.Logger) error {
	return RunHTTPOnListener(ctx, addr, nil, handler, logger)
}

// RunHTTPOnListener is like RunHTTP but accepts an optional pre-bound net.Listener.
func RunHTTPOnListener(ctx context.Context, addr string, ln net.Listener, handler http.Handler, logger *slog.Logger) error {
	if logger == nil {
		logger = NewLogger("pulsefn")
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           WrapHandler(handler),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server starting", "addr", addr)
		var err error
		if ln != nil {
			err = srv.Serve(ln)
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")
		shutCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

// SignalContext returns a context that cancels on SIGINT or SIGTERM.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}
