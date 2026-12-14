package contourrules

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanText(t *testing.T) {
	got, err := CleanText("  Keep migrations reversible.\r\nNever edit vendor files.  ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "Keep migrations reversible.\nNever edit vendor files."
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	if _, err := CleanText("   \n\t "); err == nil {
		t.Error("empty text was accepted")
	}
	if _, err := CleanText("bad\x00rule"); err == nil {
		t.Error("NUL byte was accepted")
	}
	maxValid := strings.Repeat("é", MaxText) // multibyte UTF-8: MaxText runes > MaxText bytes
	if got, err := CleanText(maxValid); err != nil || utf8.RuneCountInString(got) != MaxText {
		t.Errorf("exact MaxText multibyte runes failed: got len %d, err %v", utf8.RuneCountInString(got), err)
	}
	if _, err := CleanText(strings.Repeat("a", MaxText+1)); err == nil {
		t.Error("text longer than MaxText runes was accepted")
	}
}

func TestHashAndFormat(t *testing.T) {
	if Hash(nil) != "" || Hash([]string{}) != "" {
		t.Error("empty rules produced non-empty hash")
	}
	if Format("work", nil) != "" {
		t.Error("empty rules formatted non-empty string")
	}
	h1 := Hash([]string{"a", "b"})
	h2 := Hash([]string{"a\nb"})
	if h1 == "" || h1 == h2 {
		t.Errorf("hash collision or empty: h1=%q h2=%q", h1, h2)
	}
	if got, want := Format("work", []string{"first", "second"}), "## Contour rules (work)\nFollow these rules in every session of this contour:\n1. first\n2. second"; got != want {
		t.Errorf("Format =\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatBounded(t *testing.T) {
	rules := []string{
		strings.Repeat("a", 80),
		strings.Repeat("b", 80),
		strings.Repeat("c", 80),
		strings.Repeat("d", 80),
	}
	got := FormatBounded("work", rules, 280)
	if n := utf8.RuneCountInString(got); n > 280 {
		t.Fatalf("FormatBounded exceeded budget: %d > 280:\n%s", n, got)
	}
	if !strings.Contains(got, "1. "+rules[0]) || !strings.Contains(got, `contour_rules(action="list")`) {
		t.Fatalf("FormatBounded missed expected prefix/hint:\n%s", got)
	}
	if strings.Contains(got, rules[3]) {
		t.Fatalf("FormatBounded kept tail rule past budget:\n%s", got)
	}

	// Single huge rule exceeding budget falls back to the list pointer.
	huge := []string{strings.Repeat("x", 450)}
	fb := FormatBounded("work", huge, 140)
	if utf8.RuneCountInString(fb) > 140 || !strings.Contains(fb, `contour_rules(action="list")`) {
		t.Fatalf("FormatBounded fallback failed (%d runes): %s", utf8.RuneCountInString(fb), fb)
	}
}

func TestHTTPClients(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/contour-rules/session":
			var in SessionLookup
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in.Agent != "codex" || in.CodexHome != "/home/u/.codex" {
				t.Errorf("unexpected lookup body: %+v", in)
			}
			_ = json.NewEncoder(w).Encode(ActiveSet{ContourID: 2, Contour: "work", Hash: "deadbeef", Rules: []string{"Rule one"}})
		case "/api/contour-rules/tool":
			var in ToolRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in.Conversation != "conv-1" || in.Action != "list" {
				t.Errorf("unexpected tool request: %+v", in)
			}
			_ = json.NewEncoder(w).Encode(ToolResponse{Contour: "work", Rules: nil})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	set, err := Lookup(context.Background(), srv.URL, SessionLookup{Agent: "codex", CodexHome: "/home/u/.codex", CWD: "/srv/proj"})
	if err != nil || set.Contour != "work" || len(set.Rules) != 1 || set.Rules[0] != "Rule one" {
		t.Fatalf("Lookup = %+v, err=%v", set, err)
	}
	res, err := CallTool(context.Background(), srv.URL, ToolRequest{Conversation: "conv-1", Action: "list"})
	if err != nil || res.Contour != "work" || res.Rules == nil || len(res.Rules) != 0 {
		t.Fatalf("CallTool = %+v, err=%v", res, err)
	}
}
