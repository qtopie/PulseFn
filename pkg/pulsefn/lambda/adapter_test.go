package lambda

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestAPIGatewayHandler(t *testing.T) {
	h := NewAPIGatewayHandler(func(_ context.Context, req APIGatewayProxyRequest) (APIGatewayProxyResponse, error) {
		if req.HTTPMethod != http.MethodPost || req.QueryStringParameters["env"] != "local" {
			return APIGatewayProxyResponse{StatusCode: http.StatusBadRequest, Body: "bad request"}, nil
		}
		return APIGatewayProxyResponse{
			StatusCode: http.StatusCreated,
			Headers:    map[string]string{"X-PulseFn-Adapter": "lambda-apigw"},
			Body:       "echo:" + req.Body,
		}, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/invoke?env=local", strings.NewReader(`{"hello":"dapr"}`))
	req.Header.Set("X-Test", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	if rec.Header().Get("X-PulseFn-Adapter") != "lambda-apigw" {
		t.Fatalf("missing response header")
	}
	if rec.Body.String() != `echo:{"hello":"dapr"}` {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestDecodeSQSEvent_CloudEventAndNative(t *testing.T) {
	cePayload := `{"id":"evt-1","data":{"Records":[{"messageId":"m-1","body":"job-ok"}]}}`
	req := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(cePayload))
	ev, err := DecodeSQSEvent(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ev.Records) != 1 || ev.Records[0].Body != "job-ok" {
		t.Fatalf("unexpected decoded records: %+v", ev.Records)
	}

	rawCE := `{"id":"evt-2","data":{"task":"build"}}`
	req2 := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(rawCE))
	ev2, err := DecodeSQSEvent(req2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ev2.Records) != 1 || ev2.Records[0].MessageID != "evt-2" {
		t.Fatalf("unexpected fallback record: %+v", ev2.Records)
	}
}

func TestShutdownDapr(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1.0/shutdown" {
			called = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	portStr := strings.Split(srv.URL, ":")[2]
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	if err := ShutdownDapr(context.Background(), port); err != nil {
		t.Fatalf("ShutdownDapr failed: %v", err)
	}
	if !called {
		t.Fatalf("expected /v1.0/shutdown to be called")
	}
}

func TestRuntimeShim_SuccessAndError(t *testing.T) {
	shim := NewRuntimeShim(8)
	rtSrv := httptest.NewServer(shim.RuntimeHandler())
	defer rtSrv.Close()
	pubSrv := httptest.NewServer(shim.InvokeHandler())
	defer pubSrv.Close()

	// Simulated AWS Lambda Runtime polling /next and posting /response or /error
	go func() {
		for range 2 {
			resp, err := http.Get(rtSrv.URL + "/2018-06-01/runtime/invocation/next")
			if err != nil {
				return
			}
			reqID := resp.Header.Get("Lambda-Runtime-Aws-Request-Id")
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if bytes.Contains(body, []byte("fail")) {
				_, _ = http.Post(rtSrv.URL+"/2018-06-01/runtime/invocation/"+reqID+"/error", "application/json", strings.NewReader(`{"errorMessage":"boom"}`))
			} else {
				out, _ := json.Marshal(map[string]string{"ok": string(body)})
				_, _ = http.Post(rtSrv.URL+"/2018-06-01/runtime/invocation/"+reqID+"/response", "application/json", bytes.NewReader(out))
			}
		}
	}()

	res1, err := http.Post(pubSrv.URL, "application/json", strings.NewReader("ping"))
	if err != nil {
		t.Fatalf("invoke 1 failed: %v", err)
	}
	b1, _ := io.ReadAll(res1.Body)
	_ = res1.Body.Close()
	if res1.StatusCode != http.StatusOK || string(b1) != `{"ok":"ping"}` {
		t.Fatalf("unexpected invoke 1 result: %d %s", res1.StatusCode, string(b1))
	}

	res2, err := http.Post(pubSrv.URL, "application/json", strings.NewReader("fail"))
	if err != nil {
		t.Fatalf("invoke 2 failed: %v", err)
	}
	_ = res2.Body.Close()
	if res2.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 for runtime error, got %d", res2.StatusCode)
	}
}
