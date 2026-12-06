// Package main implements the lightweight PulseFn CLI for validating minimal
// function manifests (faas.json / f.yml) and rendering Terraform variable payloads.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"

	"sigs.k8s.io/yaml"
)

var defaultManifestCandidates = []string{"faas.json", "f.yml", "faas.yaml"}

// TriggerSpec defines a declarative trigger (http, cloudevents, sqs, or generic keda).
type TriggerSpec struct {
	Type        string            `json:"type"`
	Port        int               `json:"port,omitempty"`
	Broker      string            `json:"broker,omitempty"`
	Filter      map[string]string `json:"filter,omitempty"`
	QueueURL    string            `json:"queue_url,omitempty"`
	AWSRegion   string            `json:"aws_region,omitempty"`
	QueueLength int               `json:"queue_length,omitempty"`
	KedaType    string            `json:"keda_type,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	AuthRef     string            `json:"auth_ref,omitempty"`
}

// FunctionManifest defines the minimal developer-facing FaaS declaration.
type FunctionManifest struct {
	Name              string            `json:"name"`
	Mode              string            `json:"mode,omitempty"`
	Image             string            `json:"image"`
	Port              int               `json:"port,omitempty"`
	MinScale          int               `json:"min_scale,omitempty"`
	MaxScale          int               `json:"max_scale,omitempty"`
	TargetConcurrency int               `json:"target_concurrency,omitempty"`
	TimeoutSeconds    int               `json:"timeout_seconds,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	RuntimeCls        string            `json:"runtime_class_name,omitempty"`
	NodeSelector      map[string]string `json:"node_selector,omitempty"`
	Triggers          []TriggerSpec     `json:"triggers,omitempty"`
}

// ResolveManifestPath returns explicit if non-empty, otherwise probes defaultManifestCandidates.
func ResolveManifestPath(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	for _, candidate := range defaultManifestCandidates {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no manifest specified and none found among %v", defaultManifestCandidates)
}

// LoadManifest reads a JSON or YAML manifest file while preserving exact map key casing.
func LoadManifest(path string) (FunctionManifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return FunctionManifest{}, err
	}
	var m FunctionManifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return FunctionManifest{}, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	return m, nil
}

func normalizeAndValidate(m FunctionManifest) (FunctionManifest, error) {
	if m.Name == "" {
		return m, errors.New("manifest missing required field: name")
	}
	if m.Image == "" {
		return m, errors.New("manifest missing required field: image")
	}

	hasSync := false
	hasAsync := false
	for i, t := range m.Triggers {
		switch t.Type {
		case "http", "cloudevents":
			hasSync = true
		case "sqs":
			hasAsync = true
			if t.QueueURL == "" {
				return m, fmt.Errorf("triggers[%d] (sqs): queue_url is required", i)
			}
			if t.AWSRegion == "" {
				return m, fmt.Errorf("triggers[%d] (sqs): aws_region is required", i)
			}
		case "keda":
			hasAsync = true
			if t.KedaType == "" {
				return m, fmt.Errorf("triggers[%d] (keda): keda_type is required", i)
			}
		default:
			return m, fmt.Errorf("triggers[%d]: unsupported trigger type %q", i, t.Type)
		}
	}

	if hasSync && hasAsync {
		return m, errors.New("cannot mix sync triggers (http/cloudevents) and async triggers (sqs/keda) in one function")
	}

	if m.Mode == "" {
		if hasAsync {
			m.Mode = "async"
		} else {
			m.Mode = "sync"
		}
	}
	if m.Mode != "sync" && m.Mode != "async" {
		return m, fmt.Errorf("invalid mode %q: must be 'sync' or 'async'", m.Mode)
	}
	if m.Mode == "sync" && hasAsync {
		return m, errors.New("mode 'sync' cannot be used with async triggers (sqs/keda)")
	}
	if m.Mode == "async" && hasSync {
		return m, errors.New("mode 'async' cannot be used with sync triggers (http/cloudevents)")
	}

	return m, nil
}

// ValidateManifest checks required fields, trigger compatibility, and invariants.
func ValidateManifest(m FunctionManifest) error {
	_, err := normalizeAndValidate(m)
	return err
}

func buildAsyncTriggers(triggers []TriggerSpec) []map[string]any {
	out := make([]map[string]any, 0, len(triggers))
	for _, t := range triggers {
		meta := make(map[string]string, len(t.Metadata)+3)
		for k, v := range t.Metadata {
			meta[k] = v
		}

		var kedaType string
		switch t.Type {
		case "sqs":
			kedaType = "aws-sqs-queue"
			meta["queueURL"] = t.QueueURL
			meta["awsRegion"] = t.AWSRegion
			qLen := t.QueueLength
			if qLen <= 0 {
				qLen = 5
			}
			meta["queueLength"] = strconv.Itoa(qLen)
		case "keda":
			kedaType = t.KedaType
		default:
			continue
		}

		item := map[string]any{
			"type":     kedaType,
			"metadata": meta,
		}
		if t.AuthRef != "" {
			item["authenticationRef"] = map[string]string{"name": t.AuthRef}
		}
		out = append(out, item)
	}
	return out
}

// RenderTFVars converts manifests into a Terraform -var-file JSON structure
// compatible with terraform/environments/pulsefn-local.
func RenderTFVars(manifests []FunctionManifest) ([]byte, error) {
	fnMap := make(map[string]map[string]any, len(manifests))
	for _, raw := range manifests {
		m, err := normalizeAndValidate(raw)
		if err != nil {
			return nil, err
		}

		port := m.Port
		if port == 0 {
			for _, t := range m.Triggers {
				if t.Type == "http" && t.Port > 0 {
					port = t.Port
					break
				}
			}
		}
		if port == 0 {
			port = 8080
		}

		maxScale := m.MaxScale
		if maxScale == 0 {
			maxScale = 10
		}

		entry := map[string]any{
			"mode":      m.Mode,
			"image":     m.Image,
			"port":      port,
			"min_scale": m.MinScale,
			"max_scale": maxScale,
		}
		if m.TargetConcurrency > 0 {
			entry["target_concurrency"] = m.TargetConcurrency
		}
		if len(m.Labels) > 0 {
			entry["labels"] = m.Labels
		}
		if len(m.Env) > 0 {
			entry["env"] = m.Env
		}
		if m.RuntimeCls != "" {
			entry["runtime_class_name"] = m.RuntimeCls
		}
		if len(m.NodeSelector) > 0 {
			entry["node_selector"] = m.NodeSelector
		}
		if m.Mode == "async" && len(m.Triggers) > 0 {
			if asyncTriggers := buildAsyncTriggers(m.Triggers); len(asyncTriggers) > 0 {
				entry["async_triggers"] = asyncTriggers
			}
		}
		fnMap[m.Name] = entry
	}
	return json.MarshalIndent(map[string]any{"functions": fnMap}, "", "  ")
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: pulsefn <validate|render> [-f <faas.json|f.yml>]")
	}
	sub := args[0]
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	filePath := fs.String("f", "", "path to faas.json or f.yml manifest (auto-detected if omitted)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	resolvedPath, err := ResolveManifestPath(*filePath)
	if err != nil {
		return err
	}
	m, err := LoadManifest(resolvedPath)
	if err != nil {
		return err
	}
	m, err = normalizeAndValidate(m)
	if err != nil {
		return err
	}

	switch sub {
	case "validate":
		fmt.Printf("valid: %s (mode=%s, file=%s)\n", m.Name, m.Mode, resolvedPath)
		return nil
	case "render":
		out, err := RenderTFVars([]FunctionManifest{m})
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q", sub)
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "pulsefn error: %v\n", err)
		os.Exit(1)
	}
}
