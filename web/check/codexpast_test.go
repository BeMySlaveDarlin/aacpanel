package check

import (
	"os"
	"strings"
	"testing"
)

// A thread of codex in the archive stands beside a conversation of claude and
// reads by the word of its agent in the colour of its agent, as a live thread
// does, with its model and the tokens it spent in place of the words of the
// person and the fill of the context, which the archive of codex does not
// keep. Its resume goes to the daemon of its home — the thread by its id and
// the contour of its home — and the gate says so; it opens the feed of its
// rollout by its id.
func TestAThreadOfCodexInTheArchiveReadsAsCodexResumesAndOpens(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	type line struct {
		Word        string `json:"word"`
		Agent       string `json:"agent"`
		About       string `json:"about"`
		Runs        string `json:"runs"`
		Line2       string `json:"line2"`
		Time        string `json:"time"`
		HasSettings bool   `json:"hasSettings"`
		HasSegs     bool   `json:"hasSegs"`
		Ctx         string `json:"ctx"`
		Resume      bool   `json:"resume"`
	}
	type sent struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	}
	type openRow struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	var got struct {
		Phone []line `json:"phone"`
		Desk  []struct {
			Word  string `json:"word"`
			Agent string `json:"agent"`
			Num   string `json:"num"`
			Model string `json:"model"`
		} `json:"desk"`
		Shelf         []string  `json:"shelf"`
		ShelfAgy      []string  `json:"shelfAgy"`
		ShelfAgyEmpty int       `json:"shelfAgyEmpty"`
		Effect        string    `json:"effect"`
		Sent          []sent    `json:"sent"`
		AgyEffect     string    `json:"agyEffect"`
		AgySent       []sent    `json:"agySent"`
		Opened        []openRow `json:"opened"`
		Feed          []string  `json:"feed"`
		Asked         []string  `json:"asked"`
		AgyOpened     []openRow `json:"agyOpened"`
		AgyFeed       []string  `json:"agyFeed"`
		AgyAsked      []string  `json:"agyAsked"`
	}
	runWideFixture(t, "codexpast.html", &got)

	const thread = "01a120b0-28ab-7600-8dfe-714b9a8a82d7"
	const agyID = "22222222-2222-4222-8222-222222222222"
	if len(got.Phone) != 3 {
		t.Fatalf("the phone's archive shows %d lines: %+v", len(got.Phone), got.Phone)
	}
	claude, codex, agy := got.Phone[0], got.Phone[1], got.Phone[2]
	for i, c := range got.Phone {
		if c.HasSettings || c.HasSegs || !strings.HasPrefix(c.Line2, "closed") || c.Time == "" || !strings.Contains(c.Line2, c.Time) {
			t.Errorf("closed phone card %d should have no settings or segment bar and keep closed+time on line2: %+v", i, c)
		}
	}
	// Every card says who ran it; Claude/Gemini show peak while Codex shows spent tokens.
	if claude.Word != "Claude" || !strings.Contains(claude.About, "login page") || claude.Ctx != "peak 40%" {
		t.Errorf("the conversation of claude reads %+v", claude)
	}
	if codex.Word != "Codex" || codex.Agent != "codex" {
		t.Errorf("the thread of codex is not signed by its agent: %+v", codex)
	}
	if !strings.Contains(codex.Runs, "gpt-6-astra") || strings.Contains(codex.Runs, "Extra") ||
		!strings.Contains(codex.Runs, "29.4m tokens") || codex.Ctx != "29.4m tokens" || strings.Contains(codex.Ctx, "peak") || !codex.Resume {
		t.Errorf("the thread of codex reads %+v: its model and tokens without effort or peak were meant", codex)
	}
	if agy.Word != "Gemini" || agy.Agent != "agy" ||
		!strings.Contains(agy.About, "Gemini router") || !strings.Contains(agy.Runs, "gemini-4-pro") ||
		strings.Contains(agy.Runs, "High") || !strings.Contains(agy.Runs, "peak 35%") || agy.Ctx != "peak 35%" || !agy.Resume {
		t.Errorf("the archived Gemini conversation reads %+v", agy)
	}

	if len(got.Desk) != 3 || got.Desk[1].Word != "Codex" ||
		got.Desk[1].Num != "29.4m" || !strings.Contains(got.Desk[1].Model, "gpt-6-astra") || got.Desk[0].Word != "" ||
		got.Desk[2].Word != "Gemini" || got.Desk[2].Agent != "agy" || got.Desk[2].Num != "35%" ||
		!strings.Contains(got.Desk[2].Model, "gemini-4-pro") {
		t.Errorf("the archive panel of the desktop reads %+v", got.Desk)
	}
	if len(got.Shelf) != 1 || got.Shelf[0] != thread {
		t.Errorf("the shelf of closed conversations holds %v: a thread that spent tokens has something in it", got.Shelf)
	}
	if len(got.ShelfAgy) != 1 || got.ShelfAgy[0] != agyID || got.ShelfAgyEmpty != 0 {
		t.Errorf("the shelf of Gemini conversations holds %v (empty count %d)", got.ShelfAgy, got.ShelfAgyEmpty)
	}

	if !strings.Contains(got.Effect, "codex daemon") {
		t.Errorf("the gate says %q before a resume of codex", got.Effect)
	}
	if len(got.Sent) != 2 {
		t.Fatalf("the resumes sent %+v", got.Sent)
	}
	for i, s := range got.Sent {
		if s.Kind != "session.resume" || s.Params["session"] != thread || s.Params["agent"] != "codex" ||
			s.Params["contour"] != "acme" {
			t.Errorf("resume %d went as %+v: the thread, agent codex and the contour of its home were meant", i, s)
		}
	}
	if !strings.Contains(got.AgyEffect, "Gemini holder") {
		t.Errorf("the gate says %q before a resume of Gemini", got.AgyEffect)
	}
	if len(got.AgySent) != 2 {
		t.Fatalf("the Gemini resumes sent %+v", got.AgySent)
	}
	for i, s := range got.AgySent {
		if s.Kind != "session.resume" || s.Params["session"] != agyID || s.Params["agent"] != "agy" ||
			s.Params["contour"] != "acme" {
			t.Errorf("Gemini resume %d went as %+v: session, agent agy and contour acme were meant", i, s)
		}
	}

	if len(got.Opened) != 1 || got.Opened[0].ID != thread {
		t.Errorf("the line opened %+v", got.Opened)
	}
	if len(got.Feed) != 1 || got.Feed[0] != "The router lives in src/router." {
		t.Errorf("the feed of the thread reads %v", got.Feed)
	}
	if len(got.Asked) == 0 || !strings.Contains(got.Asked[0], "id="+thread) {
		t.Errorf("the feed was asked as %v: by the id of the thread was meant", got.Asked)
	}
	if len(got.AgyOpened) != 1 || got.AgyOpened[0].ID != agyID ||
		len(got.AgyFeed) != 1 || got.AgyFeed[0] != "Gemini checked the router." ||
		len(got.AgyAsked) != 1 || !strings.Contains(got.AgyAsked[0], "id="+agyID) {
		t.Errorf("opening archived Gemini gave opened=%+v feed=%v asked=%v", got.AgyOpened, got.AgyFeed, got.AgyAsked)
	}
}
