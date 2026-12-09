package lambda

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
)

type pendingInvocation struct {
	id      string
	payload []byte
	done    chan invocationResult
}

type invocationResult struct {
	body  []byte
	isErr bool
}

// RuntimeShim exposes an AWS_LAMBDA_RUNTIME_API-compatible local HTTP server
// so unmodified AWS Lambda containers can execute behind Knative HTTP requests.
type RuntimeShim struct {
	seq      atomic.Uint64
	queue    chan pendingInvocation
	mu       sync.Mutex
	inflight map[string]chan invocationResult
}

// NewRuntimeShim creates a RuntimeShim with a buffered invocation queue.
func NewRuntimeShim(queueSize int) *RuntimeShim {
	if queueSize <= 0 {
		queueSize = 64
	}
	return &RuntimeShim{
		queue:    make(chan pendingInvocation, queueSize),
		inflight: make(map[string]chan invocationResult),
	}
}

// RuntimeHandler returns the http.Handler serving the AWS Lambda Runtime API
// (/2018-06-01/runtime/invocation/...).
func (s *RuntimeShim) RuntimeHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2018-06-01/runtime/invocation/next", s.handleNext)
	mux.HandleFunc("POST /2018-06-01/runtime/invocation/{id}/response", s.handleResponse)
	mux.HandleFunc("POST /2018-06-01/runtime/invocation/{id}/error", s.handleError)
	return mux
}

// InvokeHandler returns the public http.Handler that forwards incoming HTTP
// payloads into the Lambda runtime queue and waits for the runtime response.
func (s *RuntimeShim) InvokeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, "failed to read body", http.StatusBadRequest)
			return
		}

		id := fmt.Sprintf("pulsefn-req-%d", s.seq.Add(1))
		done := make(chan invocationResult, 1)

		s.mu.Lock()
		s.inflight[id] = done
		s.mu.Unlock()

		select {
		case s.queue <- pendingInvocation{id: id, payload: body, done: done}:
		case <-r.Context().Done():
			s.removeInflight(id)
			http.Error(w, "request canceled", http.StatusRequestTimeout)
			return
		}

		select {
		case res := <-done:
			if res.isErr {
				w.WriteHeader(http.StatusInternalServerError)
			} else {
				w.WriteHeader(http.StatusOK)
			}
			_, _ = w.Write(res.body)
		case <-r.Context().Done():
			s.removeInflight(id)
			http.Error(w, "invocation timeout", http.StatusGatewayTimeout)
		}
	})
}

func (s *RuntimeShim) handleNext(w http.ResponseWriter, r *http.Request) {
	select {
	case inv := <-s.queue:
		w.Header().Set("Lambda-Runtime-Aws-Request-Id", inv.id)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(inv.payload)
	case <-r.Context().Done():
		w.WriteHeader(http.StatusRequestTimeout)
	}
}

func (s *RuntimeShim) handleResponse(w http.ResponseWriter, r *http.Request) {
	s.finishInvocation(w, r, false)
}

func (s *RuntimeShim) handleError(w http.ResponseWriter, r *http.Request) {
	s.finishInvocation(w, r, true)
}

func (s *RuntimeShim) finishInvocation(w http.ResponseWriter, r *http.Request, isErr bool) {
	id := r.PathValue("id")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	ch, ok := s.inflight[id]
	if ok {
		delete(s.inflight, id)
	}
	s.mu.Unlock()

	if !ok {
		http.Error(w, "unknown invocation id", http.StatusNotFound)
		return
	}

	ch <- invocationResult{body: body, isErr: isErr}
	w.WriteHeader(http.StatusAccepted)
}

func (s *RuntimeShim) removeInflight(id string) {
	s.mu.Lock()
	delete(s.inflight, id)
	s.mu.Unlock()
}
