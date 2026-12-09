package pulsefn

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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

// SPEC-SEC-001: Bearer token authentication middleware
func TestAuthMiddleware(t *testing.T) {
	inner := WrapHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("protected"))
	}))
	h := AuthMiddleware(inner, "secret-token-123")

	// /healthz always permitted
	hzReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	hzResp := httptest.NewRecorder()
	h.ServeHTTP(hzResp, hzReq)
	if hzResp.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", hzResp.Code)
	}

	// Missing token -> 401
	noTokReq := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	noTokResp := httptest.NewRecorder()
	h.ServeHTTP(noTokResp, noTokReq)
	if noTokResp.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", noTokResp.Code)
	}

	// Wrong token -> 401
	badTokReq := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	badTokReq.Header.Set("Authorization", "Bearer wrong")
	badTokResp := httptest.NewRecorder()
	h.ServeHTTP(badTokResp, badTokReq)
	if badTokResp.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", badTokResp.Code)
	}

	// Valid token -> 200
	okReq := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	okReq.Header.Set("Authorization", "Bearer secret-token-123")
	okResp := httptest.NewRecorder()
	h.ServeHTTP(okResp, okReq)
	if okResp.Code != http.StatusOK || okResp.Body.String() != "protected" {
		t.Fatalf("expected 200 with valid token, got %d %s", okResp.Code, okResp.Body.String())
	}
}

func makeTestHS256JWT(secret string, claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	plBytes, _ := json.Marshal(claims)
	pl := base64.RawURLEncoding.EncodeToString(plBytes)
	signingInput := hdr + "." + pl
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig
}

// SPEC-MT-001 & SPEC-OBS-001: JWT auth, tenant context, /metrics & traceparent
func TestJWTAuthAndObservability(t *testing.T) {
	secret := "jwt-secret-key"
	reg := NewMetricsRegistry()
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := TenantFromContext(r.Context())
		if !ok || c.TenantID != "tenant-a" {
			http.Error(w, "missing tenant", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(c.Subject))
	})
	h := ObservabilityMiddleware("test-svc", reg, JWTAuthMiddleware(inner, AuthConfig{JWTSecret: secret}))

	validTok := makeTestHS256JWT(secret, map[string]any{
		"sub":    "alice",
		"tenant": "tenant-a",
		"exp":    time.Now().Add(time.Hour).Unix(),
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	req.Header.Set("Authorization", "Bearer "+validTok)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || resp.Body.String() != "alice" {
		t.Fatalf("expected 200 alice, got %d %s", resp.Code, resp.Body.String())
	}
	if resp.Header().Get("traceparent") == "" {
		t.Fatal("expected traceparent response header")
	}

	// Expired JWT -> 401
	expTok := makeTestHS256JWT(secret, map[string]any{
		"sub":    "alice",
		"tenant": "tenant-a",
		"exp":    time.Now().Add(-time.Hour).Unix(),
	})
	expReq := httptest.NewRequest(http.MethodGet, "/v1/functions", nil)
	expReq.Header.Set("Authorization", "Bearer "+expTok)
	expResp := httptest.NewRecorder()
	h.ServeHTTP(expResp, expReq)
	if expResp.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired JWT, got %d", expResp.Code)
	}

	// /metrics accessible without auth
	mResp := httptest.NewRecorder()
	h.ServeHTTP(mResp, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if mResp.Code != http.StatusOK || !strings.Contains(mResp.Body.String(), "pulsefn_http_requests_total") {
		t.Fatalf("expected prometheus metrics, got %d %s", mResp.Code, mResp.Body.String())
	}
}
