package pulsefn

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type metricKey struct {
	service string
	method  string
	path    string
	status  int
}

type metricBucket struct {
	count       uint64
	durationSum float64
}

// MetricsRegistry collects lightweight Prometheus-compatible HTTP request metrics.
type MetricsRegistry struct {
	mu      sync.Mutex
	buckets map[metricKey]*metricBucket
}

// NewMetricsRegistry creates a new MetricsRegistry.
func NewMetricsRegistry() *MetricsRegistry {
	return &MetricsRegistry{
		buckets: make(map[metricKey]*metricBucket),
	}
}

func (m *MetricsRegistry) observe(service, method, path string, status int, dur time.Duration) {
	k := metricKey{service: service, method: method, path: path, status: status}
	m.mu.Lock()
	b, ok := m.buckets[k]
	if !ok {
		b = &metricBucket{}
		m.buckets[k] = b
	}
	b.count++
	b.durationSum += dur.Seconds()
	m.mu.Unlock()
}

// Handler serves metrics in Prometheus text exposition format.
func (m *MetricsRegistry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		keys := make([]metricKey, 0, len(m.buckets))
		snap := make(map[metricKey]metricBucket, len(m.buckets))
		for k, b := range m.buckets {
			keys = append(keys, k)
			snap[k] = *b
		}
		m.mu.Unlock()

		sort.Slice(keys, func(i, j int) bool {
			if keys[i].path != keys[j].path {
				return keys[i].path < keys[j].path
			}
			return keys[i].status < keys[j].status
		})

		var sb strings.Builder
		sb.WriteString("# HELP pulsefn_http_requests_total Total HTTP requests handled.\n")
		sb.WriteString("# TYPE pulsefn_http_requests_total counter\n")
		for _, k := range keys {
			b := snap[k]
			fmt.Fprintf(&sb, "pulsefn_http_requests_total{service=%q,method=%q,path=%q,status=\"%d\"} %d\n",
				k.service, k.method, k.path, k.status, b.count)
		}
		sb.WriteString("# HELP pulsefn_http_request_duration_seconds Total HTTP request duration in seconds.\n")
		sb.WriteString("# TYPE pulsefn_http_request_duration_seconds summary\n")
		for _, k := range keys {
			b := snap[k]
			fmt.Fprintf(&sb, "pulsefn_http_request_duration_seconds_sum{service=%q,method=%q,path=%q} %.6f\n",
				k.service, k.method, k.path, b.durationSum)
			fmt.Fprintf(&sb, "pulsefn_http_request_duration_seconds_count{service=%q,method=%q,path=%q} %d\n",
				k.service, k.method, k.path, b.count)
		}

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sb.String()))
	})
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// ObservabilityMiddleware records Prometheus metrics, serves /metrics, and propagates W3C traceparent.
func ObservabilityMiddleware(serviceName string, reg *MetricsRegistry, next http.Handler) http.Handler {
	if reg == nil {
		reg = NewMetricsRegistry()
	}
	metricsHandler := reg.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			metricsHandler.ServeHTTP(w, r)
			return
		}
		tp := r.Header.Get("traceparent")
		if tp == "" {
			tp = generateTraceparent()
		}
		w.Header().Set("traceparent", tp)

		start := time.Now()
		cw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(cw, r)
		reg.observe(serviceName, r.Method, r.URL.Path, cw.status, time.Since(start))
	})
}

func generateTraceparent() string {
	var traceID [16]byte
	var spanID [8]byte
	_, _ = rand.Read(traceID[:])
	_, _ = rand.Read(spanID[:])
	return fmt.Sprintf("00-%s-%s-01", hex.EncodeToString(traceID[:]), hex.EncodeToString(spanID[:]))
}
