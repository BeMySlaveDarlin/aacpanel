package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAlertCLISuccessAndStdin(t *testing.T) {
	var got struct {
		Source string `json:"source"`
		Level  string `json:"level"`
		Body   string `json:"body"`
		Link   string `json:"link"`
	}
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/service-alerts" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42}`))
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	var out, stderr bytes.Buffer
	code := runAlert([]string{"--source", "nightly-backup", "--level", "critical", "--link", "https://status.example/1", "-"}, strings.NewReader("line 1\nline 2"), &out, &stderr)
	if code != 0 || strings.TrimSpace(out.String()) != "42" || stderr.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	if got.Source != "nightly-backup" || got.Level != "critical" || got.Body != "line 1\nline 2" || got.Link != "https://status.example/1" {
		t.Fatalf("sent payload = %+v", got)
	}
}

func TestAlertCLIExitCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"ok", http.StatusOK, `{"id":7}`, 0},
		{"created", http.StatusCreated, `{"id":8}`, 0},
		{"bad request", http.StatusBadRequest, "line one\nline two\n", 2},
		{"too large", http.StatusRequestEntityTooLarge, "request body is too large", 2},
		{"rate limited", http.StatusTooManyRequests, "rate limit exceeded", 1},
		{"unavailable", http.StatusServiceUnavailable, "no database", 1},
		{"server error", http.StatusInternalServerError, "boom", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(panel.Close)
			t.Setenv("AACP_PANEL_URL", panel.URL)

			var out, stderr bytes.Buffer
			got := runAlert([]string{"--source", "nightly-backup", "--level", "warning", "disk check"}, nil, &out, &stderr)
			if got != tc.want {
				t.Fatalf("exit=%d, want %d (out=%q err=%q)", got, tc.want, out.String(), stderr.String())
			}
			if tc.want != 0 {
				lines := strings.TrimRight(stderr.String(), "\n")
				if lines == "" || strings.Contains(lines, "\n") {
					t.Fatalf("stderr must be a single line, got %q", stderr.String())
				}
			}
		})
	}

	t.Setenv("AACP_PANEL_URL", "http://127.0.0.1:1")
	var out, stderr bytes.Buffer
	if got := runAlert([]string{"--source", "nightly-backup", "--level", "warning", "down"}, nil, &out, &stderr); got != 1 || stderr.Len() == 0 {
		t.Fatalf("unreachable panel gave exit=%d err=%q, want 1", got, stderr.String())
	}

	for _, args := range [][]string{
		nil,
		{"--source", "nightly-backup"},
		{"--level", "warning", "hi"},
		{"--source", "nightly-backup", "--level", "warning"},
		{"--source", "nightly-backup", "--level", "warning", "a", "b"},
		{"--unknown", "x"},
	} {
		out.Reset()
		stderr.Reset()
		if got := runAlert(args, nil, &out, &stderr); got != 2 || stderr.Len() == 0 {
			t.Errorf("runAlert(%v) exit=%d err=%q, want 2", args, got, stderr.String())
		}
	}
}
