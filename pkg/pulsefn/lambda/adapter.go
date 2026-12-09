// Package lambda provides AWS Lambda ecosystem adapters (API Gateway, SQS,
// CloudEvents) and Dapr sidecar lifecycle helpers for PulseFn workloads.
package lambda

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// APIGatewayProxyRequest mirrors the standard AWS Lambda API Gateway proxy event.
type APIGatewayProxyRequest struct {
	HTTPMethod            string            `json:"httpMethod"`
	Path                  string            `json:"path"`
	Headers               map[string]string `json:"headers"`
	QueryStringParameters map[string]string `json:"queryStringParameters"`
	Body                  string            `json:"body"`
}

// APIGatewayProxyResponse mirrors the standard AWS Lambda API Gateway proxy response.
type APIGatewayProxyResponse struct {
	StatusCode int               `json:"statusCode"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body"`
}

// SQSMessage represents a single AWS SQS record.
type SQSMessage struct {
	MessageID     string            `json:"messageId"`
	ReceiptHandle string            `json:"receiptHandle,omitempty"`
	Body          string            `json:"body"`
	Attributes    map[string]string `json:"attributes,omitempty"`
}

// SQSEvent mirrors the AWS Lambda SQS event payload.
type SQSEvent struct {
	Records []SQSMessage `json:"Records"`
}

// APIGatewayHandlerFunc is the signature for AWS Lambda API Gateway handlers.
type APIGatewayHandlerFunc func(ctx context.Context, req APIGatewayProxyRequest) (APIGatewayProxyResponse, error)

// NewAPIGatewayHandler adapts an AWS Lambda API Gateway handler into a standard http.Handler.
func NewAPIGatewayHandler(fn APIGatewayHandlerFunc) http.Handler {
	const maxLambdaBodyBytes = 4 << 20 // 4 MiB
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxLambdaBodyBytes))
		if err != nil {
			http.Error(w, "failed to read request body", http.StatusBadRequest)
			return
		}

		headers := make(map[string]string, len(r.Header))
		for k, vals := range r.Header {
			if len(vals) > 0 {
				headers[k] = strings.Join(vals, ",")
			}
		}

		query := make(map[string]string, len(r.URL.Query()))
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				query[k] = vals[0]
			}
		}

		req := APIGatewayProxyRequest{
			HTTPMethod:            r.Method,
			Path:                  r.URL.Path,
			Headers:               headers,
			QueryStringParameters: query,
			Body:                  string(bodyBytes),
		}

		resp, err := fn(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		for k, v := range resp.Headers {
			w.Header().Set(k, v)
		}
		status := resp.StatusCode
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp.Body))
	})
}

// DecodeSQSEvent decodes either a native AWS SQSEvent or a Dapr Pub/Sub CloudEvent
// wrapping an SQSEvent or raw message payload.
func DecodeSQSEvent(r *http.Request) (SQSEvent, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return SQSEvent{}, fmt.Errorf("read body: %w", err)
	}

	var ce struct {
		ID   string          `json:"id"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &ce); err == nil && len(ce.Data) > 0 {
		var sqs SQSEvent
		if err := json.Unmarshal(ce.Data, &sqs); err == nil && len(sqs.Records) > 0 {
			return sqs, nil
		}
		return SQSEvent{
			Records: []SQSMessage{{
				MessageID: ce.ID,
				Body:      string(ce.Data),
			}},
		}, nil
	}

	var sqs SQSEvent
	if err := json.Unmarshal(raw, &sqs); err != nil {
		return SQSEvent{}, fmt.Errorf("decode sqs event: %w", err)
	}
	return sqs, nil
}

// ShutdownDapr gracefully terminates the Dapr sidecar, preventing ScaledJob pods
// from remaining in Running state after the main container finishes.
func ShutdownDapr(ctx context.Context, daprHTTPPort int) error {
	if daprHTTPPort <= 0 {
		daprHTTPPort = 3500
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/v1.0/shutdown", daprHTTPPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("dapr shutdown returned status %d", resp.StatusCode)
	}
	return nil
}
