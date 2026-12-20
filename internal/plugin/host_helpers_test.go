package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestValidateSettings(t *testing.T) {
	m := &Manifest{
		APIVersion: 1,
		ID:         "sample",
		Name:       "Sample",
		Version:    "0.1.0",
		Server:     ServerSpec{Command: []string{"bin/server"}},
		Settings: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"limit"},
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "minimum": 1},
			},
		},
	}
	if err := ValidateSettings(m, map[string]any{"limit": 10}); err != nil {
		t.Fatalf("expected valid settings, got %v", err)
	}
	err := ValidateSettings(m, map[string]any{"limit": 0, "extra": true})
	var verr *ValidationError
	if !errors.As(err, &verr) || len(verr.Fields) < 2 {
		t.Fatalf("expected ValidationError with field paths, got %v", err)
	}
	joined := verr.Error()
	if !strings.Contains(joined, "limit") || !strings.Contains(joined, "extra") {
		t.Fatalf("expected failing paths in %q", joined)
	}

	empty := &Manifest{APIVersion: 1, ID: "plain", Name: "Plain", Version: "0.1.0", Server: ServerSpec{Command: []string{"bin/server"}}}
	if err := ValidateSettings(empty, nil); err != nil {
		t.Fatalf("expected nil settings valid without schema, got %v", err)
	}
	if err := ValidateSettings(empty, map[string]any{"x": 1}); err == nil {
		t.Fatal("expected non-empty settings rejected without schema")
	}
}

func TestValidateViewForManifest(t *testing.T) {
	m := &Manifest{
		APIVersion: 1,
		ID:         "sample",
		Name:       "Sample",
		Version:    "0.1.0",
		Icons:      map[string]string{"pr": "icons/pr.svg"},
		Server:     ServerSpec{Command: []string{"bin/server"}},
		Views:      []ViewSpec{{ID: "prs", Title: "PRs", Kind: KindList, Tool: "view_prs"}},
	}
	raw := json.RawMessage(`{"segments":[{"icon":"missing","value":"1","view":"unknown"}]}`)
	err := ValidateViewForManifest(m, KindChip, raw)
	if err == nil || !strings.Contains(err.Error(), "segments[0].icon") || !strings.Contains(err.Error(), "segments[0].view") {
		t.Fatalf("expected cross-ref errors, got %v", err)
	}
}

func TestCommandWrapperAndDone(t *testing.T) {
	dir := t.TempDir()
	var wrappedCalled atomic.Bool
	var closedCalled atomic.Bool
	c, err := Start(context.Background(), ClientOptions{
		Dir:     dir,
		Command: []string{"sh", "-c", "exec sleep 5"},
		CommandWrapper: func(absDir, binPath string, args, env []string) (*exec.Cmd, func()) {
			wrappedCalled.Store(true)
			cmd := exec.Command(binPath, args...)
			cmd.Dir = absDir
			cmd.Env = env
			return cmd, func() {
				closedCalled.Store(true)
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !wrappedCalled.Load() {
		t.Fatal("expected CommandWrapper to be invoked")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !closedCalled.Load() {
		t.Fatal("expected onClose callback to run")
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("expected Done channel to be closed after Close")
	}
}

func TestResourceContentMetaDecode(t *testing.T) {
	var res ResourceResult
	raw := `{"contents":[{"uri":"ui://sample/main","mimeType":"text/html","text":"<p>hi</p>","_meta":{"ui":{"csp":{"connectDomains":["api.example.com"]}}}}]}`
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Contents) != 1 || res.Contents[0].Meta["ui"] == nil {
		t.Fatalf("expected _meta decoded, got %+v", res.Contents)
	}
}
