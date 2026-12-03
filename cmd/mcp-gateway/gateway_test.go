package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/qtopierw/cloudnative-devops/pkg/pulsefn"
)

func TestGateway_AggregationRoutingAndUnknownTool(t *testing.T) {
	// Mock backend MCP function exposing "ping"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("backend decode error: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: toolsListResult{
					Tools: []toolDefinition{{Name: "ping", Description: "probe tool"}},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  map[string]any{"content": []map[string]string{{"type": "text", "text": "pong"}}},
			})
		}
	}))
	defer backend.Close()

	gw := NewGateway(pulsefn.NewLogger("mcp-gateway-test"))
	gw.RegisterBackend("sync-http-probe", backend.URL)
	gwSrv := httptest.NewServer(pulsefn.WrapHandler(gw.Handler()))
	defer gwSrv.Close()

	// 1. tools/list aggregation
	listBody, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list"})
	resp, err := http.Post(gwSrv.URL+"/mcp", "application/json", bytes.NewReader(listBody))
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var listResp struct {
		Result toolsListResult `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode tools/list failed: %v", err)
	}
	if len(listResp.Result.Tools) != 1 || listResp.Result.Tools[0].Name != "ping" {
		t.Fatalf("unexpected aggregated tools: %+v", listResp.Result.Tools)
	}

	// 2. tools/call routing to registered backend
	callBody, _ := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"ping","arguments":{}}`),
	})
	callResp, err := http.Post(gwSrv.URL+"/mcp", "application/json", bytes.NewReader(callBody))
	if err != nil {
		t.Fatalf("tools/call failed: %v", err)
	}
	defer func() { _ = callResp.Body.Close() }()

	var callRPC rpcResponse
	if err := json.NewDecoder(callResp.Body).Decode(&callRPC); err != nil {
		t.Fatalf("decode tools/call failed: %v", err)
	}
	if callRPC.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", callRPC.Error)
	}

	// 3. Unknown tool returns JSON-RPC -32601
	unkBody, _ := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"nonexistent","arguments":{}}`),
	})
	unkResp, err := http.Post(gwSrv.URL+"/mcp", "application/json", bytes.NewReader(unkBody))
	if err != nil {
		t.Fatalf("unknown tools/call failed: %v", err)
	}
	defer func() { _ = unkResp.Body.Close() }()

	var unkRPC rpcResponse
	if err := json.NewDecoder(unkResp.Body).Decode(&unkRPC); err != nil {
		t.Fatalf("decode unknown tools/call failed: %v", err)
	}
	if unkRPC.Error == nil || unkRPC.Error.Code != -32601 {
		t.Fatalf("expected -32601 error, got: %+v", unkRPC.Error)
	}
}
