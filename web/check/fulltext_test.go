package check

import (
	"strings"
	"testing"
)

type fullTextRow struct {
	Text     string   `json:"text"`
	Button   string   `json:"button"`
	Warn     string   `json:"warn"`
	Error    string   `json:"error"`
	Links    []string `json:"links"`
	Codes    []string `json:"codes"`
	Pres     int      `json:"pres"`
	Headings int      `json:"headings"`
	Breaks   int      `json:"breaks"`
	CopyMd   string   `json:"copyMd"`
}

type fullTextResult struct {
	MindInColumn bool                   `json:"mindInColumn"`
	Before       map[string]fullTextRow `json:"before"`
	After        map[string]fullTextRow `json:"after"`
	Requests     []map[string]string    `json:"requests"`
}

func checkFullTextFixture(t *testing.T, got fullTextResult) {
	t.Helper()

	if got.MindInColumn {
		t.Error("cut mind row rendered in the prose column instead of the timeline")
	}

	if got.Before["ai"].Button != "Show the whole message" {
		t.Errorf("cut ai button = %q, want Show the whole message", got.Before["ai"].Button)
	}
	if !strings.Contains(got.Before["ai"].Warn, "longer than shown") {
		t.Errorf("cut ai warn = %q", got.Before["ai"].Warn)
	}
	if got.Before["mind"].Button != "Show the whole thinking" {
		t.Errorf("cut mind button = %q, want Show the whole thinking", got.Before["mind"].Button)
	}
	if got.Before["me"].Button != "Show the whole message" {
		t.Errorf("cut me button = %q, want Show the whole message", got.Before["me"].Button)
	}
	if got.Before["uncut"].Button != "" || got.Before["uncut"].Warn != "" {
		t.Errorf("uncut row must show neither button nor warning: %+v", got.Before["uncut"])
	}

	ai := got.After["ai"]
	if !strings.Contains(ai.Text, "Tail marker reached.") {
		t.Errorf("expanded ai text missed the tail: %q", ai.Text)
	}
	if ai.Button != "" || ai.Warn != "" {
		t.Errorf("expanded ai kept button or cut warning: %+v", ai)
	}
	if len(ai.Links) != 1 || ai.Links[0] != "https://example.com/guide" {
		t.Errorf("expanded ai links = %v", ai.Links)
	}
	if ai.Pres < 1 || ai.Headings < 1 || !contains("inline_code", ai.Codes) {
		t.Errorf("expanded ai did not render markdown/code in place: %+v", ai)
	}

	mind := got.After["mind"]
	if !strings.Contains(mind.Text, "verified.") || !contains("agent/chat/spots.py", mind.Codes) {
		t.Errorf("expanded mind missed full text or markdown code: %+v", mind)
	}
	if mind.Button != "" || mind.Warn != "" {
		t.Errorf("expanded mind kept button or cut warning: %+v", mind)
	}

	me := got.After["me"]
	if !strings.Contains(me.Text, "Third line loaded whole") || me.Breaks < 2 {
		t.Errorf("expanded me missed full text or hard line breaks: %+v", me)
	}
	if !strings.Contains(me.CopyMd, "Third line loaded whole") {
		t.Errorf("copy button kept truncated markdown: %q", me.CopyMd)
	}
	if me.Button != "" || me.Warn != "" {
		t.Errorf("expanded me kept button or cut warning: %+v", me)
	}

	capped := got.After["capped"]
	if !strings.Contains(capped.Text, "one megabyte cap.") {
		t.Errorf("capped ai missed loaded text: %q", capped.Text)
	}
	if capped.Button != "" {
		t.Errorf("capped ai should not keep the button: %q", capped.Button)
	}
	if !strings.Contains(capped.Warn, "cut at 1 MB") {
		t.Errorf("capped ai warn = %q, want cut at 1 MB notice", capped.Warn)
	}

	shifted := got.After["shifted"]
	if !strings.Contains(shifted.Error, "no longer at this position") {
		t.Errorf("shifted ai error = %q", shifted.Error)
	}
	if shifted.Button != "Show the whole message" {
		t.Errorf("shifted ai lost retry button: %+v", shifted)
	}

	if len(got.Requests) != 5 {
		t.Fatalf("expected 5 /api/chat/text requests, got %d: %+v", len(got.Requests), got.Requests)
	}
	mindReq := got.Requests[0]
	if mindReq["session"] != "book1" || mindReq["id"] != "11111111-2222-4333-8444-555555555555" ||
		mindReq["pos"] != "20" || mindReq["role"] != "mind" ||
		mindReq["at"] != "2026-10-10T10:00:00Z" || !strings.HasPrefix(mindReq["head"], "Thinking starts") {
		t.Errorf("mind request query drifted: %+v", mindReq)
	}
	aiReq := got.Requests[1]
	if aiReq["session"] != "book1" || aiReq["id"] != "11111111-2222-4333-8444-555555555555" ||
		aiReq["pos"] != "20" || aiReq["role"] != "ai" || aiReq["nth"] != "1" ||
		aiReq["at"] != "2026-10-10T10:00:00Z" || !strings.HasPrefix(aiReq["head"], "## Heading") {
		t.Errorf("ai request query drifted: %+v", aiReq)
	}
}

func TestCutMessageAndThinkingExpandInPlace(t *testing.T) {
	t.Run("phone", func(t *testing.T) {
		var got fullTextResult
		runFixture(t, "fulltext.html", &got)
		checkFullTextFixture(t, got)
	})
	t.Run("desktop", func(t *testing.T) {
		var got fullTextResult
		runWideFixture(t, "fulltext.html", &got)
		checkFullTextFixture(t, got)
	})
}
