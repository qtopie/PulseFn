package main

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type pendingInvocation struct {
	id     string
	body   []byte
	respCh chan invocationResult
}

type invocationResult struct {
	body   []byte
	isErr  bool
	status int
}

// Shim bridges external Knative HTTP invocations to the AWS Lambda Runtime Interface API.
type Shim struct {
	queue    chan *pendingInvocation
	seq      atomic.Uint64
	mu       sync.Mutex
	inFlight map[string]*pendingInvocation
	timeout  time.Duration
}

// NewShim creates a Lambda Runtime API bridge.
func NewShim(timeout time.Duration) *Shim {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Shim{
		queue:    make(chan *pendingInvocation, 64),
		inFlight: make(map[string]*pendingInvocation),
		timeout:  timeout,
	}
}

// IngressHandler serves external HTTP requests (Knative / KEDA) and awaits the Lambda handler response.
func (s *Shim) IngressHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 6<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(body) == 0 {
			body = []byte(`{}`)
		}
		id := fmt.Sprintf("req-%d", s.seq.Add(1))
		inv := &pendingInvocation{
			id:     id,
			body:   body,
			respCh: make(chan invocationResult, 1),
		}
		s.mu.Lock()
		s.inFlight[id] = inv
		s.mu.Unlock()

		select {
		case s.queue <- inv:
		case <-r.Context().Done():
			s.remove(id)
			http.Error(w, "request cancelled", http.StatusRequestTimeout)
			return
		}

		timer := time.NewTimer(s.timeout)
		defer timer.Stop()

		select {
		case res := <-inv.respCh:
			s.remove(id)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.status)
			_, _ = w.Write(res.body)
		case <-timer.C:
			s.remove(id)
			http.Error(w, "lambda handler timeout", http.StatusGatewayTimeout)
		case <-r.Context().Done():
			s.remove(id)
		}
	})
	return mux
}

// RuntimeAPIHandler implements the AWS Lambda Runtime Interface API (/2018-06-01/runtime/...).
func (s *Shim) RuntimeAPIHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2018-06-01/runtime/invocation/next", func(w http.ResponseWriter, r *http.Request) {
		select {
		case inv := <-s.queue:
			w.Header().Set("Lambda-Runtime-Aws-Request-Id", inv.id)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(inv.body)
		case <-r.Context().Done():
			w.WriteHeader(http.StatusRequestTimeout)
		}
	})
	mux.HandleFunc("POST /2018-06-01/runtime/invocation/{id}/response", func(w http.ResponseWriter, r *http.Request) {
		s.complete(w, r, false)
	})
	mux.HandleFunc("POST /2018-06-01/runtime/invocation/{id}/error", func(w http.ResponseWriter, r *http.Request) {
		s.complete(w, r, true)
	})
	return mux
}

func (s *Shim) complete(w http.ResponseWriter, r *http.Request, isErr bool) {
	id := r.PathValue("id")
	body, err := io.ReadAll(io.LimitReader(r.Body, 6<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	inv, ok := s.inFlight[id]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "unknown invocation id", http.StatusNotFound)
		return
	}
	status := http.StatusOK
	if isErr {
		status = http.StatusInternalServerError
	}
	select {
	case inv.respCh <- invocationResult{body: body, isErr: isErr, status: status}:
	default:
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"status":"accepted"}`))
}

func (s *Shim) remove(id string) {
	s.mu.Lock()
	delete(s.inFlight, id)
	s.mu.Unlock()
}
