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

var defaultManifestCandidates = []string{"f.yaml", "faas.json", "f.yml", "func.yaml", "faas.yaml"}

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

// DaprSpec defines optional Dapr sidecar configuration for a function.
type DaprSpec struct {
	Enabled          bool   `json:"enabled"`
	AppID            string `json:"app_id,omitempty"`
	AppPort          int    `json:"app_port,omitempty"`
	AppProtocol      string `json:"app_protocol,omitempty"`
	LogLevel         string `json:"log_level,omitempty"`
	EnableAPILogging bool   `json:"enable_api_logging,omitempty"`
}

// KnativeEnv mirrors Knative func.yaml run.envs entries.
type KnativeEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// KnativeRunSpec mirrors Knative func.yaml run configuration.
type KnativeRunSpec struct {
	Envs []KnativeEnv `json:"envs,omitempty"`
}

// KnativeLabel mirrors Knative func.yaml deploy.labels entries.
type KnativeLabel struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// KnativeScaleOptions mirrors Knative func.yaml deploy.options.scale.
type KnativeScaleOptions struct {
	Min    *int     `json:"min,omitempty"`
	Max    *int     `json:"max,omitempty"`
	Metric string   `json:"metric,omitempty"`
	Target *float64 `json:"target,omitempty"`
}

// KnativeDeployOptions mirrors Knative func.yaml deploy.options.
type KnativeDeployOptions struct {
	Scale *KnativeScaleOptions `json:"scale,omitempty"`
}

// KnativeDeploySpec mirrors Knative func.yaml deploy configuration.
type KnativeDeploySpec struct {
	Namespace string                `json:"namespace,omitempty"`
	Labels    []KnativeLabel        `json:"labels,omitempty"`
	Options   *KnativeDeployOptions `json:"options,omitempty"`
}

// TrafficTarget defines a Knative Service revision traffic split entry.
type TrafficTarget struct {
	RevisionName   string `json:"revisionName,omitempty"`
	Tag            string `json:"tag,omitempty"`
	Percent        int    `json:"percent"`
	LatestRevision bool   `json:"latestRevision,omitempty"`
}

// FunctionManifest defines the minimal developer-facing FaaS declaration,
// natively supporting both PulseFn f.yaml and Knative Functions func.yaml.
type FunctionManifest struct {
	SpecVersion       string             `json:"specVersion,omitempty"`
	Name              string             `json:"name"`
	Runtime           string             `json:"runtime,omitempty"`
	Mode              string             `json:"mode,omitempty"`
	Image             string             `json:"image"`
	Port              int                `json:"port,omitempty"`
	MinScale          int                `json:"min_scale,omitempty"`
	MaxScale          int                `json:"max_scale,omitempty"`
	TargetConcurrency int                `json:"target_concurrency,omitempty"`
	TimeoutSeconds    int                `json:"timeout_seconds,omitempty"`
	Labels            map[string]string  `json:"labels,omitempty"`
	Env               map[string]string  `json:"env,omitempty"`
	RuntimeCls        string             `json:"runtime_class_name,omitempty"`
	NodeSelector      map[string]string  `json:"node_selector,omitempty"`
	Triggers          []TriggerSpec      `json:"triggers,omitempty"`
	Dapr              *DaprSpec          `json:"dapr,omitempty"`
	Traffic           []TrafficTarget    `json:"traffic,omitempty"`
	Run               *KnativeRunSpec    `json:"run,omitempty"`
	Deploy            *KnativeDeploySpec `json:"deploy,omitempty"`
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

func mergeKnativeFuncFields(m FunctionManifest) FunctionManifest {
	if m.Run != nil && len(m.Run.Envs) > 0 {
		if m.Env == nil {
			m.Env = make(map[string]string, len(m.Run.Envs))
		}
		for _, e := range m.Run.Envs {
			if e.Name != "" {
				if _, exists := m.Env[e.Name]; !exists {
					m.Env[e.Name] = e.Value
				}
			}
		}
	}
	if m.Deploy != nil {
		if len(m.Deploy.Labels) > 0 {
			if m.Labels == nil {
				m.Labels = make(map[string]string, len(m.Deploy.Labels))
			}
			for _, lbl := range m.Deploy.Labels {
				if lbl.Key != "" {
					if _, exists := m.Labels[lbl.Key]; !exists {
						m.Labels[lbl.Key] = lbl.Value
					}
				}
			}
		}
		if m.Deploy.Options != nil && m.Deploy.Options.Scale != nil {
			sc := m.Deploy.Options.Scale
			if m.MinScale == 0 && sc.Min != nil {
				m.MinScale = *sc.Min
			}
			if m.MaxScale == 0 && sc.Max != nil {
				m.MaxScale = *sc.Max
			}
			if m.TargetConcurrency == 0 && sc.Target != nil {
				m.TargetConcurrency = int(*sc.Target)
			}
		}
	}
	return m
}

func normalizeAndValidate(m FunctionManifest) (FunctionManifest, error) {
	m = mergeKnativeFuncFields(m)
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

// RenderHelmValues converts manifests into a Helm values YAML structure
// compatible with charts/pulsefn/values.yaml.
func RenderHelmValues(manifests []FunctionManifest) ([]byte, error) {
	fnMap := make(map[string]map[string]any, len(manifests))
	for _, raw := range manifests {
		m, err := normalizeAndValidate(raw)
		if err != nil {
			return nil, err
		}

		port := resolvePort(m)
		maxScale := m.MaxScale
		if maxScale == 0 {
			maxScale = 10
		}

		entry := map[string]any{
			"mode":     m.Mode,
			"image":    m.Image,
			"port":     port,
			"minScale": m.MinScale,
			"maxScale": maxScale,
		}
		if m.TargetConcurrency > 0 {
			entry["targetConcurrency"] = m.TargetConcurrency
		}
		if m.TimeoutSeconds > 0 {
			entry["timeoutSeconds"] = m.TimeoutSeconds
		}
		if len(m.Labels) > 0 {
			entry["labels"] = m.Labels
		}
		if len(m.Env) > 0 {
			entry["env"] = m.Env
		}
		if m.RuntimeCls != "" {
			entry["runtimeClassName"] = m.RuntimeCls
		}
		if len(m.NodeSelector) > 0 {
			entry["nodeSelector"] = m.NodeSelector
		}
		if m.Dapr != nil && m.Dapr.Enabled {
			daprEntry := map[string]any{
				"enabled": true,
			}
			if m.Dapr.AppID != "" {
				daprEntry["appId"] = m.Dapr.AppID
			}
			if m.Dapr.AppPort > 0 {
				daprEntry["appPort"] = m.Dapr.AppPort
			}
			if m.Dapr.AppProtocol != "" {
				daprEntry["appProtocol"] = m.Dapr.AppProtocol
			}
			if m.Dapr.LogLevel != "" {
				daprEntry["logLevel"] = m.Dapr.LogLevel
			}
			if m.Dapr.EnableAPILogging {
				daprEntry["enableApiLogging"] = true
			}
			entry["dapr"] = daprEntry
		}
		if m.Mode == "async" && len(m.Triggers) > 0 {
			if asyncTriggers := buildAsyncTriggers(m.Triggers); len(asyncTriggers) > 0 {
				entry["asyncTriggers"] = asyncTriggers
			}
		}
		if len(m.Traffic) > 0 {
			entry["traffic"] = m.Traffic
		}
		fnMap[m.Name] = entry
	}
	return yaml.Marshal(map[string]any{"functions": fnMap})
}

func resolvePort(m FunctionManifest) int {
	if m.Port > 0 {
		return m.Port
	}
	for _, t := range m.Triggers {
		if t.Type == "http" && t.Port > 0 {
			return t.Port
		}
	}
	return 8080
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

		port := resolvePort(m)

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
		return errors.New("usage: pulsefn <validate|render|init|dev|invoke|deploy|logs|build> [flags]")
	}
	sub := args[0]
	switch sub {
	case "init":
		return runInit(args[1:])
	case "invoke":
		return runInvoke(args[1:])
	case "dev":
		return runDev(args[1:])
	case "deploy":
		return runDeploy(args[1:])
	case "logs":
		return runLogs(args[1:])
	case "build":
		return runBuild(args[1:])
	}

	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	filePath := fs.String("f", "", "path to faas.json or f.yml manifest (auto-detected if omitted)")
	format := fs.String("format", "tfvars", "render output format: tfvars or helm")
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
		switch *format {
		case "tfvars":
			out, err := RenderTFVars([]FunctionManifest{m})
			if err != nil {
				return err
			}
			fmt.Println(string(out))
			return nil
		case "helm":
			out, err := RenderHelmValues([]FunctionManifest{m})
			if err != nil {
				return err
			}
			fmt.Print(string(out))
			return nil
		default:
			return fmt.Errorf("unsupported render format %q: must be 'tfvars' or 'helm'", *format)
		}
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
