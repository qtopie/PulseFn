package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// StateStore abstracts Dapr state persistence for workflow definitions and executions.
type StateStore interface {
	SaveState(ctx context.Context, key string, value any) error
	GetState(ctx context.Context, key string, out any) (bool, error)
	SaveStateWithETag(ctx context.Context, key string, value any, etag string) error
	GetStateWithETag(ctx context.Context, key string, out any) (bool, string, error)
}

// EventPublisher abstracts Dapr Pub/Sub event emission for async workflow tasks.
type EventPublisher interface {
	PublishEvent(ctx context.Context, topic string, payload any) error
}

// ObjectStore abstracts large payload storage for the Claim-Check pattern.
type ObjectStore interface {
	PutObject(ctx context.Context, key string, data []byte) error
	GetObject(ctx context.Context, key string) ([]byte, error)
}

// DaprHTTPClient implements StateStore and EventPublisher against a Dapr sidecar HTTP API.
type DaprHTTPClient struct {
	baseURL    string
	stateStore string
	pubsubName string
	client     *http.Client
}

// NewDaprHTTPClient creates a DaprHTTPClient targeting baseURL (e.g. "http://127.0.0.1:3500").
func NewDaprHTTPClient(baseURL, stateStore, pubsubName string) *DaprHTTPClient {
	if baseURL == "" {
		baseURL = "http://127.0.0.1:3500"
	}
	if stateStore == "" {
		stateStore = "statestore"
	}
	if pubsubName == "" {
		pubsubName = "pubsub"
	}
	return &DaprHTTPClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		stateStore: stateStore,
		pubsubName: pubsubName,
		client:     &http.Client{Timeout: 15 * time.Second},
	}
}

// SaveState persists key/value into Dapr statestore without optimistic locking.
func (d *DaprHTTPClient) SaveState(ctx context.Context, key string, value any) error {
	return d.SaveStateWithETag(ctx, key, value, "")
}

// SaveStateWithETag persists key/value into Dapr statestore. When etag is non-empty,
// Dapr enforces first-write optimistic concurrency control.
func (d *DaprHTTPClient) SaveStateWithETag(ctx context.Context, key string, value any, etag string) error {
	entry := map[string]any{
		"key":   key,
		"value": value,
	}
	if etag != "" {
		entry["etag"] = etag
		entry["options"] = map[string]string{"concurrency": "first-write"}
	}

	payload, err := json.Marshal([]map[string]any{entry})
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/v1.0/state/%s", d.baseURL, d.stateStore)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("dapr SaveState failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// GetState retrieves key from Dapr statestore and unmarshals into out.
func (d *DaprHTTPClient) GetState(ctx context.Context, key string, out any) (bool, error) {
	ok, _, err := d.GetStateWithETag(ctx, key, out)
	return ok, err
}

// GetStateWithETag retrieves key and its Dapr ETag header from Dapr statestore.
func (d *DaprHTTPClient) GetStateWithETag(ctx context.Context, key string, out any) (bool, string, error) {
	url := fmt.Sprintf("%s/v1.0/state/%s/%s", d.baseURL, d.stateStore, key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, "", err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return false, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return false, "", nil
	}
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return false, "", fmt.Errorf("dapr GetState failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return false, "", err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, "", nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, "", err
	}
	return true, resp.Header.Get("ETag"), nil
}

// PublishEvent publishes a JSON payload to Dapr Pub/Sub.
func (d *DaprHTTPClient) PublishEvent(ctx context.Context, topic string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/v1.0/publish/%s/%s", d.baseURL, d.pubsubName, topic)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("dapr PublishEvent failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// PutObject stores a large payload in Dapr state store under an object prefix.
func (d *DaprHTTPClient) PutObject(ctx context.Context, key string, data []byte) error {
	return d.SaveState(ctx, "obj:"+key, string(data))
}

// GetObject retrieves a large payload from Dapr state store.
func (d *DaprHTTPClient) GetObject(ctx context.Context, key string) ([]byte, error) {
	var raw string
	ok, err := d.GetState(ctx, "obj:"+key, &raw)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("object %q not found", key)
	}
	return []byte(raw), nil
}
