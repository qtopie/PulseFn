package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateAndRenderManifest(t *testing.T) {
	valid := FunctionManifest{
		Name:  "sync-http-probe",
		Mode:  "sync",
		Image: "pulsefn/sync-http-probe:latest",
		Labels: map[string]string{
			"mcp.pulsefn.dev/enabled": "true",
		},
	}
	if err := ValidateManifest(valid); err != nil {
		t.Fatalf("expected valid manifest, got error: %v", err)
	}

	out, err := RenderTFVars([]FunctionManifest{valid})
	if err != nil {
		t.Fatalf("RenderTFVars failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if _, ok := parsed["functions"]; !ok {
		t.Fatalf("expected 'functions' key in rendered tfvars: %s", string(out))
	}

	invalid := FunctionManifest{Name: "bad", Mode: "invalid", Image: "img:latest"}
	if err := ValidateManifest(invalid); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}

func TestCLI_ValidateSubcommand(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "fn.json")
	if err := os.WriteFile(p, []byte(`{"name":"demo","mode":"async","image":"demo:v1"}`), 0o600); err != nil {
		t.Fatalf("write temp manifest: %v", err)
	}
	if err := run([]string{"validate", "-f", p}); err != nil {
		t.Fatalf("validate failed: %v", err)
	}
}
