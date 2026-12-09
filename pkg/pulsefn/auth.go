package pulsefn

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type tenantCtxKey struct{}

// TenantClaims holds authenticated identity and tenant context extracted from a Bearer token or JWT.
type TenantClaims struct {
	Subject  string   `json:"sub"`
	TenantID string   `json:"tenant"`
	Roles    []string `json:"roles,omitempty"`
}

// ContextWithTenant attaches TenantClaims to ctx.
func ContextWithTenant(ctx context.Context, claims TenantClaims) context.Context {
	return context.WithValue(ctx, tenantCtxKey{}, claims)
}

// TenantFromContext extracts TenantClaims from ctx.
func TenantFromContext(ctx context.Context) (TenantClaims, bool) {
	c, ok := ctx.Value(tenantCtxKey{}).(TenantClaims)
	return c, ok
}

// AuthConfig configures static Bearer token and/or HS256 JWT authentication.
type AuthConfig struct {
	BearerToken string
	JWTSecret   string
}

// JWTAuthMiddleware enforces static Bearer token or HS256 JWT authentication.
// /healthz and /metrics are always bypassed for Kubernetes probes and Prometheus scraping.
func JWTAuthMiddleware(next http.Handler, cfg AuthConfig) http.Handler {
	if cfg.BearerToken == "" && cfg.JWTSecret == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		authHeader := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			writeUnauthorized(w)
			return
		}
		token := strings.TrimPrefix(authHeader, "Bearer ")

		if cfg.BearerToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(cfg.BearerToken)) == 1 {
			claims := TenantClaims{
				Subject:  "static-token",
				TenantID: r.Header.Get("X-Tenant-ID"),
			}
			next.ServeHTTP(w, r.WithContext(ContextWithTenant(r.Context(), claims)))
			return
		}

		if cfg.JWTSecret != "" {
			claims, err := VerifyHS256JWT(token, []byte(cfg.JWTSecret), time.Now().UTC())
			if err == nil {
				next.ServeHTTP(w, r.WithContext(ContextWithTenant(r.Context(), claims)))
				return
			}
		}

		writeUnauthorized(w)
	})
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
}

// VerifyHS256JWT validates an HS256 JWT and extracts TenantClaims.
func VerifyHS256JWT(token string, secret []byte, now time.Time) (TenantClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return TenantClaims{}, errors.New("invalid jwt format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return TenantClaims{}, err
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr.Alg != "HS256" {
		return TenantClaims{}, errors.New("unsupported jwt alg")
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || subtle.ConstantTimeCompare(gotSig, expectedSig) != 1 {
		return TenantClaims{}, errors.New("invalid jwt signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return TenantClaims{}, err
	}
	var rawClaims struct {
		Subject  string   `json:"sub"`
		Tenant   string   `json:"tenant"`
		TenantID string   `json:"tenant_id"`
		Roles    []string `json:"roles"`
		Exp      int64    `json:"exp"`
	}
	if err := json.Unmarshal(payloadBytes, &rawClaims); err != nil {
		return TenantClaims{}, err
	}
	if rawClaims.Exp > 0 && now.Unix() >= rawClaims.Exp {
		return TenantClaims{}, errors.New("jwt expired")
	}
	tenant := rawClaims.Tenant
	if tenant == "" {
		tenant = rawClaims.TenantID
	}
	return TenantClaims{
		Subject:  rawClaims.Subject,
		TenantID: tenant,
		Roles:    rawClaims.Roles,
	}, nil
}
