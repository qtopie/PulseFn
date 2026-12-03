// Package main implements the optional PulseFn MCP Aggregator Gateway.
// It acts strictly as a protocol-level discovery and routing layer with zero
// embedded business logic.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
}

type toolsListResult struct {
	Tools []toolDefinition `json:"tools"`
}

type toolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// Gateway aggregates MCP tool endpoints and proxies JSON-RPC calls.
type Gateway struct {
	mu       sync.RWMutex
	backends map[string]string // backendName -> baseURL
	toolMap  map[string]string // toolName -> backendBaseURL
	tools    []toolDefinition
	client   *http.Client
	logger   *slog.Logger
}

// NewGateway creates a new MCP Aggregator Gateway.
func NewGateway(logger *slog.Logger) *Gateway {
	return &Gateway{
		backends: make(map[string]string),
		toolMap:  make(map[string]string),
		client:   &http.Client{Timeout: 30 * time.Second},
		logger:   logger,
	}
}

// RegisterBackend registers a backend MCP function endpoint by name.
func (g *Gateway) RegisterBackend(name, baseURL string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.backends[name] = baseURL
}

// RefreshTools queries all registered backends for tools/list and rebuilds
// the routing table.
func (g *Gateway) RefreshTools(ctx context.Context) error {
	g.mu.RLock()
	snapshot := make(map[string]string, len(g.backends))
	for k, v := range g.backends {
		snapshot[k] = v
	}
	g.mu.RUnlock()

	newToolMap := make(map[string]string)
	var aggregated []toolDefinition

	for name, baseURL := range snapshot {
		tools, err := g.fetchBackendTools(ctx, baseURL)
		if err != nil {
			if g.logger != nil {
				g.logger.Warn("failed to probe backend tools", "backend", name, "err", err)
			}
			continue
		}
		for _, t := range tools {
			newToolMap[t.Name] = baseURL
			aggregated = append(aggregated, t)
		}
	}

	g.mu.Lock()
	g.toolMap = newToolMap
	g.tools = aggregated
	g.mu.Unlock()
	return nil
}

func (g *Gateway) fetchBackendTools(ctx context.Context, baseURL string) ([]toolDefinition, error) {
	payload, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/mcp", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, baseURL)
	}

	var rpcResp struct {
		Result toolsListResult `json:"result"`
		Error  *rpcError       `json:"error,omitempty"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return nil, err
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("backend error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result.Tools, nil
}

// Handler returns the HTTP handler for /mcp.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", g.handleMCP)
	return mux
}

func (g *Gateway) handleMCP(w http.ResponseWriter, r *http.Request) {
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{
					"name":    "pulsefn-mcp-gateway",
					"version": "0.1.0",
				},
			},
		})
	case "tools/list":
		_ = g.RefreshTools(r.Context())
		g.mu.RLock()
		tools := append([]toolDefinition(nil), g.tools...)
		g.mu.RUnlock()
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  toolsListResult{Tools: tools},
		})
	case "tools/call":
		g.proxyToolCall(w, r, req)
	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found"},
		})
	}
}

func (g *Gateway) proxyToolCall(w http.ResponseWriter, r *http.Request, req rpcRequest) {
	var params toolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid params: missing tool name"},
		})
		return
	}

	g.mu.RLock()
	targetURL, ok := g.toolMap[params.Name]
	g.mu.RUnlock()

	if !ok {
		_ = g.RefreshTools(r.Context())
		g.mu.RLock()
		targetURL, ok = g.toolMap[params.Name]
		g.mu.RUnlock()
	}

	if !ok {
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("tool not found: %s", params.Name)},
		})
		return
	}

	rawReq, _ := json.Marshal(req)
	proxyReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL+"/mcp", bytes.NewReader(rawReq))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32603, Message: "failed to construct proxy request"},
		})
		return
	}
	proxyReq.Header.Set("Content-Type", "application/json")

	resp, err := g.client.Do(proxyReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32603, Message: fmt.Sprintf("backend unreachable: %v", err)},
		})
		return
	}
	defer func() { _ = resp.Body.Close() }()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
