package main

import (
	"net/http"
	"sync"
	"time"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

// TenantMetering holds invocation and compute metering statistics for a tenant.
type TenantMetering struct {
	Tenant      string  `json:"tenant"`
	Invocations int64   `json:"invocations"`
	GBSeconds   float64 `json:"gbSeconds"`
}

// MeteringTracker tracks per-tenant invocations and estimated GB-seconds.
type MeteringTracker struct {
	mu      sync.Mutex
	records map[string]*TenantMetering
}

// NewMeteringTracker creates a new MeteringTracker.
func NewMeteringTracker() *MeteringTracker {
	return &MeteringTracker{
		records: make(map[string]*TenantMetering),
	}
}

// Record adds an invocation and its estimated GB-seconds to tenant's metering counter.
func (m *MeteringTracker) Record(tenant string, duration time.Duration, memoryMB float64) {
	if tenant == "" {
		tenant = "default"
	}
	if memoryMB <= 0 {
		memoryMB = 128
	}
	gbSec := duration.Seconds() * (memoryMB / 1024.0)
	if gbSec < 0.001 {
		gbSec = 0.001
	}

	m.mu.Lock()
	rec, ok := m.records[tenant]
	if !ok {
		rec = &TenantMetering{Tenant: tenant}
		m.records[tenant] = rec
	}
	rec.Invocations++
	rec.GBSeconds += gbSec
	m.mu.Unlock()
}

// Snapshot returns a copy of all tenant metering records.
func (m *MeteringTracker) Snapshot() []TenantMetering {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TenantMetering, 0, len(m.records))
	for _, r := range m.records {
		out = append(out, *r)
	}
	return out
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// TenantRateLimiter implements per-tenant token bucket rate limiting.
type TenantRateLimiter struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	stores map[string]*tokenBucket
}

// NewTenantRateLimiter creates a rate limiter allowing rate requests/sec with burst capacity.
// If rate <= 0, rate limiting is disabled.
func NewTenantRateLimiter(rate, burst float64) *TenantRateLimiter {
	if burst < 1 && rate > 0 {
		burst = 1
	}
	return &TenantRateLimiter{
		rate:   rate,
		burst:  burst,
		stores: make(map[string]*tokenBucket),
	}
}

// Allow consumes one token for tenant, returning false if rate limited.
func (l *TenantRateLimiter) Allow(tenant string, now time.Time) bool {
	if l == nil || l.rate <= 0 {
		return true
	}
	if tenant == "" {
		tenant = "default"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.stores[tenant]
	if !ok {
		b = &tokenBucket{tokens: l.burst, last: now}
		l.stores[tenant] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

// Middleware wraps next with per-tenant rate limiting and metering.
func (s *Server) MultiTenantMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		tenant := r.Header.Get("X-Tenant-ID")
		if claims, ok := pulsefn.TenantFromContext(r.Context()); ok && claims.TenantID != "" {
			tenant = claims.TenantID
		}
		if s.limiter != nil && !s.limiter.Allow(tenant, time.Now()) {
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		if s.metering != nil {
			s.metering.Record(tenant, time.Since(start), 128)
		}
	})
}
