package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// SPEC-POLY-002: cmd/lambda-shim bridges external HTTP requests to Lambda Runtime API
func TestShim_BridgeInvocation(t *testing.T) {
	shim := NewShim(5 * time.Second)
	ingressSrv := httptest.NewServer(shim.IngressHandler())
	defer ingressSrv.Close()
	rtSrv := httptest.NewServer(shim.RuntimeAPIHandler())
	defer rtSrv.Close()

	// Simulated Lambda handler polling /next and posting /response
	done := make(chan struct{})
	go func() {
		defer close(done)
		nextResp, err := http.Get(rtSrv.URL + "/2018-06-01/runtime/invocation/next")
		if err != nil {
			return
		}
		reqID := nextResp.Header.Get("Lambda-Runtime-Aws-Request-Id")
		var payload map[string]any
		_ = json.NewDecoder(nextResp.Body).Decode(&payload)
		_ = nextResp.Body.Close()

		reply, _ := json.Marshal(map[string]any{"handled": true, "echo": payload["msg"]})
		resp, err := http.Post(rtSrv.URL+"/2018-06-01/runtime/invocation/"+reqID+"/response", "application/json", bytes.NewReader(reply))
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	extResp, err := http.Post(ingressSrv.URL+"/", "application/json", bytes.NewBufferString(`{"msg":"hello-shim"}`))
	if err != nil {
		t.Fatalf("ingress post failed: %v", err)
	}
	defer func() { _ = extResp.Body.Close() }()
	if extResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from shim, got %d", extResp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(extResp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["handled"] != true || !strings.Contains(out["echo"].(string), "hello-shim") {
		t.Fatalf("unexpected shim response: %+v", out)
	}
	<-done
}
