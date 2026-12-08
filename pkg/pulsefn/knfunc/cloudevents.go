// Package knfunc provides first-class Knative Functions (CloudEvents v1.0)
// adapters for PulseFn workloads without requiring external SDK lock-in.
package knfunc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maxEventBodyBytes = 4 << 20 // 4 MiB

// CloudEvent represents a standard CloudEvents v1.0 envelope.
type CloudEvent struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
}

// CloudEventHandlerFunc is the standard Knative CloudEvent function signature.
type CloudEventHandlerFunc func(ctx context.Context, ev CloudEvent) (*CloudEvent, error)

// DecodeCloudEvent parses an HTTP request in either CloudEvents Structured Mode
// (application/cloudevents+json) or Binary Mode (ce-* HTTP headers).
func DecodeCloudEvent(r *http.Request) (CloudEvent, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxEventBodyBytes))
	if err != nil {
		return CloudEvent{}, fmt.Errorf("read request body: %w", err)
	}

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/cloudevents+json") {
		var ev CloudEvent
		if err := json.Unmarshal(body, &ev); err != nil {
			return CloudEvent{}, fmt.Errorf("decode structured cloudevent: %w", err)
		}
		if ev.SpecVersion == "" || ev.ID == "" || ev.Type == "" || ev.Source == "" {
			return CloudEvent{}, errors.New("structured cloudevent missing required attributes")
		}
		return ev, nil
	}

	specVer := r.Header.Get("Ce-Specversion")
	if specVer == "" {
		return CloudEvent{}, errors.New("missing CloudEvents attributes (neither structured nor ce-specversion header)")
	}

	ev := CloudEvent{
		SpecVersion:     specVer,
		ID:              r.Header.Get("Ce-Id"),
		Source:          r.Header.Get("Ce-Source"),
		Type:            r.Header.Get("Ce-Type"),
		DataContentType: r.Header.Get("Content-Type"),
		Data:            body,
	}
	if ev.ID == "" || ev.Type == "" || ev.Source == "" {
		return CloudEvent{}, errors.New("binary cloudevent missing ce-id, ce-type, or ce-source")
	}
	return ev, nil
}

// NewCloudEventHandler wraps a CloudEventHandlerFunc as a standard http.Handler.
func NewCloudEventHandler(fn CloudEventHandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev, err := DecodeCloudEvent(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		resp, err := fn(r.Context(), ev)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if resp == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if resp.SpecVersion == "" {
			resp.SpecVersion = "1.0"
		}
		if resp.DataContentType == "" {
			resp.DataContentType = "application/json"
		}

		w.Header().Set("Ce-Specversion", resp.SpecVersion)
		w.Header().Set("Ce-Id", resp.ID)
		w.Header().Set("Ce-Type", resp.Type)
		w.Header().Set("Ce-Source", resp.Source)
		w.Header().Set("Content-Type", resp.DataContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(resp.Data)
	})
}
