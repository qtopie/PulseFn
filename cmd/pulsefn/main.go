// Package main implements the lightweight PulseFn CLI for validating minimal
// function manifests and rendering Terraform variable payloads.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
)

// FunctionManifest defines the minimal developer-facing FaaS declaration.
type FunctionManifest struct {
	Name       string            `json:"name"`
	Mode       string            `json:"mode"`
	Image      string            `json:"image"`
	Port       int               `json:"port,omitempty"`
	MinScale   int               `json:"min_scale,omitempty"`
	MaxScale   int               `json:"max_scale,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	RuntimeCls string            `json:"runtime_class_name,omitempty"`
}

// ValidateManifest checks required fields and invariants on a FunctionManifest.
func ValidateManifest(m FunctionManifest) error {
	if m.Name == "" {
		return errors.New("manifest missing required field: name")
	}
	if m.Image == "" {
		return errors.New("manifest missing required field: image")
	}
	if m.Mode == "" {
		m.Mode = "sync"
	}
	if m.Mode != "sync" && m.Mode != "async" {
		return fmt.Errorf("invalid mode %q: must be 'sync' or 'async'", m.Mode)
	}
	return nil
}

// RenderTFVars converts manifests into a Terraform -var-file JSON structure
// compatible with terraform/environments/pulsefn-local.
func RenderTFVars(manifests []FunctionManifest) ([]byte, error) {
	fnMap := make(map[string]map[string]any, len(manifests))
	for _, m := range manifests {
		if m.Mode == "" {
			m.Mode = "sync"
		}
		if err := ValidateManifest(m); err != nil {
			return nil, err
		}
		port := m.Port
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
		if len(m.Labels) > 0 {
			entry["labels"] = m.Labels
		}
		if len(m.Env) > 0 {
			entry["env"] = m.Env
		}
		if m.RuntimeCls != "" {
			entry["runtime_class_name"] = m.RuntimeCls
		}
		fnMap[m.Name] = entry
	}
	return json.MarshalIndent(map[string]any{"functions": fnMap}, "", "  ")
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: pulsefn <validate|render> -f <manifest.json>")
	}
	sub := args[0]
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	filePath := fs.String("f", "", "path to JSON function manifest")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *filePath == "" {
		return errors.New("-f <manifest.json> is required")
	}

	raw, err := os.ReadFile(*filePath)
	if err != nil {
		return err
	}
	var m FunctionManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if err := ValidateManifest(m); err != nil {
		return err
	}

	switch sub {
	case "validate":
		fmt.Printf("valid: %s (mode=%s)\n", m.Name, m.Mode)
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
