package knfunc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// SPEC-KNFN-002: CloudEvents v1.0 Binary & Structured bidirectional handling
func TestCloudEventHandler_BinaryAndStructured(t *testing.T) {
	h := NewCloudEventHandler(func(_ context.Context, ev CloudEvent) (*CloudEvent, error) {
		return &CloudEvent{
			ID:     "resp-" + ev.ID,
			Source: "pulsefn/echo",
			Type:   ev.Type + ".reply",
			Data:   ev.Data,
		}, nil
	})

	// 1. Binary Mode
	binReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{"msg":"hi"}`)))
	binReq.Header.Set("Content-Type", "application/json")
	binReq.Header.Set("Ce-Specversion", "1.0")
	binReq.Header.Set("Ce-Id", "123")
	binReq.Header.Set("Ce-Source", "test/client")
	binReq.Header.Set("Ce-Type", "order.created")

	binResp := httptest.NewRecorder()
	h.ServeHTTP(binResp, binReq)
	if binResp.Code != http.StatusOK {
		t.Fatalf("binary mode failed: %d %s", binResp.Code, binResp.Body.String())
	}
	if binResp.Header().Get("Ce-Id") != "resp-123" || binResp.Header().Get("Ce-Type") != "order.created.reply" {
		t.Fatalf("unexpected binary response headers: %+v", binResp.Header())
	}

	// 2. Structured Mode
	structured, _ := json.Marshal(CloudEvent{
		SpecVersion: "1.0",
		ID:          "456",
		Source:      "test/structured",
		Type:        "order.paid",
		Data:        json.RawMessage(`{"amount":99}`),
	})
	strReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(structured))
	strReq.Header.Set("Content-Type", "application/cloudevents+json")

	strResp := httptest.NewRecorder()
	h.ServeHTTP(strResp, strReq)
	if strResp.Code != http.StatusOK {
		t.Fatalf("structured mode failed: %d %s", strResp.Code, strResp.Body.String())
	}
	if strResp.Header().Get("Ce-Id") != "resp-456" || strResp.Body.String() != `{"amount":99}` {
		t.Fatalf("unexpected structured response: headers=%+v body=%s", strResp.Header(), strResp.Body.String())
	}

	// 3. Invalid request
	badReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	badResp := httptest.NewRecorder()
	h.ServeHTTP(badResp, badReq)
	if badResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-cloudevent request, got %d", badResp.Code)
	}
}
