package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/launcher"
)

func TestRunAgyModelsFiltersGeminiAndHandlesBadInput(t *testing.T) {
	var out, errs bytes.Buffer
	if code := runAgyModels(strings.NewReader("{"), &out, &errs); code != 2 {
		t.Fatalf("bad JSON exit = %d, want 2 (stderr: %s)", code, errs.String())
	}

	fake := filepath.Join(t.TempDir(), "agy")
	script := "#!/bin/sh\nprintf 'gemini-4-neon-high  Gemini 4 Neon (High)\\nclaude-opus-5-5-high  Claude Opus 5.5 (High)\\n'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", fake)

	out.Reset()
	errs.Reset()
	body, _ := json.Marshal(launcher.AgyModelsSpec{Dir: t.TempDir()})
	if code := runAgyModels(bytes.NewReader(body), &out, &errs); code != 0 {
		t.Fatalf("runAgyModels exit = %d, stderr = %s", code, errs.String())
	}
	var rep launcher.AgyModelsReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v (%s)", err, out.String())
	}
	if rep.Error != "" || len(rep.Models) != 1 || rep.Models[0].Model != "gemini-4-neon" {
		t.Fatalf("unexpected report: %+v", rep)
	}
}
