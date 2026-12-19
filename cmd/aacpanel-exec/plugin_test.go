package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/plugin"
)

func TestRunPluginNewAndCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	var out, errs bytes.Buffer
	if code := runPlugin([]string{"new", "-dir", dir, "demo"}, &out, &errs); code != 0 {
		t.Fatalf("plugin new exit=%d out=%s err=%s", code, out.String(), errs.String())
	}

	out.Reset()
	errs.Reset()
	if code := runPlugin([]string{"check", dir}, &out, &errs); code != 0 {
		t.Fatalf("plugin check exit=%d out=%s err=%s", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "PASS") {
		t.Fatalf("expected PASS in check output: %s", out.String())
	}
}

func TestRunPluginCheckFailsOnInvalidManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), []byte(`{"apiVersion":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := runPlugin([]string{"check", dir}, &out, &errs); code != 1 {
		t.Fatalf("plugin check exit=%d, want 1 (out=%s err=%s)", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "id") {
		t.Fatalf("expected missing id in output: %s", out.String())
	}
}

func TestRunPluginUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"check"}, {"new"}, {"check", "-timeout", "0s", "."}, {"dev"}, {"dev", "."}, {"dev", "--contour", "acme"}, {"dev", ".", "--contour", "acme", "--interval", "0s"}} {
		var out, errs bytes.Buffer
		if code := runPlugin(args, &out, &errs); code != 2 {
			t.Errorf("runPlugin(%v) exit=%d, want 2", args, code)
		}
	}
}

func TestReorderDevArgs(t *testing.T) {
	got := reorderDevArgs([]string{"./my-plugin", "--contour", "Evirma", "--interval=200ms"})
	want := []string{"--contour", "Evirma", "--interval=200ms", "./my-plugin"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("reorderDevArgs = %v, want %v", got, want)
	}
}
