package check

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type deskEntryShot struct {
	Time  string   `json:"time"`
	Sum   string   `json:"sum"`
	Took  string   `json:"took"`
	Calls []string `json:"calls"`
	More  string   `json:"more"`
	Files []string `json:"files"`
}

type deskSceneShot struct {
	Expected    []string        `json:"expected"`
	Entries     []deskEntryShot `json:"entries"`
	MindButtons []string        `json:"mindButtons"`
}

// At a desk works too close together join into one entry rather than drifting
// below their rows, works with room beside their prose stay separate, and a
// collapsed chain of thoughts keeps all its works merged in one entry whose
// click opens every merged call in order.
func TestTheDeskColumnSaysTheWorkOfEachRun(t *testing.T) {
	var got struct {
		Crowd       deskSceneShot `json:"crowd"`
		Apart       deskSceneShot `json:"apart"`
		Folded      deskSceneShot `json:"folded"`
		CrowdCalls  []string      `json:"crowdCalls"`
		FoldedCalls []string      `json:"foldedCalls"`
	}
	runWideFixture(t, "tlinedesk.html", &got)

	checkMatchesExpected := func(name string, s deskSceneShot) {
		t.Helper()
		sums := make([]string, len(s.Entries))
		for i, e := range s.Entries {
			sums[i] = e.Sum
		}
		if !slices.Equal(sums, s.Expected) {
			t.Errorf("%s: drawn entry summaries %v do not match deskGroups %v", name, sums, s.Expected)
		}
	}
	checkMatchesExpected("crowd", got.Crowd)
	checkMatchesExpected("apart", got.Apart)
	checkMatchesExpected("folded", got.Folded)

	// 1. Crowd: 4 runs between one-line replies merge into 1 entry.
	if len(got.Crowd.Entries) != 1 {
		t.Fatalf("crowd entries drawn: %+v, want 1 merged entry", got.Crowd.Entries)
	}
	c := got.Crowd.Entries[0]
	if c.Sum != "16 commands · 8 files" || c.Took != "38s" || !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(c.Time) {
		t.Errorf("the merged crowd entry reads %q %q %q", c.Time, c.Sum, c.Took)
	}
	if strings.Join(c.Calls, " | ") != "make step0 | git status --short | go vet ./..." || c.More != "+13 more calls" {
		t.Errorf("the calls of the merged crowd entry: %v, %q", c.Calls, c.More)
	}
	if strings.Join(c.Files, " ") != "md.js* hl.js" {
		t.Errorf("the files of the merged crowd entry: %v", c.Files)
	}
	var wantCrowd []string
	for n := 0; n < 4; n++ {
		wantCrowd = append(wantCrowd,
			fmt.Sprintf("Bash make step%d", n),
			"Bash git status --short",
			"Bash go vet ./...",
			"Bash ls",
			"Edit /srv/proj/web/src/md.js",
			"Read /srv/proj/web/src/hl.js",
		)
	}
	if !slices.Equal(got.CrowdCalls, wantCrowd) {
		t.Errorf("clicking merged crowd entry opened %v, want %v", got.CrowdCalls, wantCrowd)
	}

	// 2. Apart: works separated by multi-paragraph prose stay separate entries.
	if len(got.Apart.Entries) != 2 {
		t.Fatalf("apart entries drawn: %+v, want 2 separate entries", got.Apart.Entries)
	}
	a0, a1 := got.Apart.Entries[0], got.Apart.Entries[1]
	if a0.Sum != "4 commands · 2 files" || a0.Took != "8s" || !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(a0.Time) {
		t.Errorf("the first apart entry reads %q %q %q", a0.Time, a0.Sum, a0.Took)
	}
	if strings.Join(a0.Calls, " | ") != "make step0 | git status --short | go vet ./..." || a0.More != "+1 more call" {
		t.Errorf("the calls of the first apart entry: %v, %q", a0.Calls, a0.More)
	}
	if strings.Join(a0.Files, " ") != "md.js* hl.js" {
		t.Errorf("the files of the first apart entry: %v — the written one marked", a0.Files)
	}
	if a1.Sum != "2 web" || a1.Took != "5s" || strings.Join(a1.Calls, " | ") != "WebSearch preact hooks | WebSearch css flex nowrap" ||
		a1.More != "" || len(a1.Files) != 0 {
		t.Errorf("the second apart entry reads %+v", a1)
	}

	// 3. Folded: 7 works between collapsed thoughts merge into 1 entry beside the head thought.
	if !slices.Equal(got.Folded.MindButtons, []string{"Show more (7)"}) {
		t.Errorf("folded mind chain buttons = %v, want [Show more (7)]", got.Folded.MindButtons)
	}
	if len(got.Folded.Entries) != 1 {
		t.Fatalf("folded entries drawn: %+v, want 1 merged entry", got.Folded.Entries)
	}
	f := got.Folded.Entries[0]
	if f.Sum != "6 files · 5 commands · 3 web" || f.Took != "20s" || !regexp.MustCompile(`^\d{2}:\d{2}$`).MatchString(f.Time) {
		t.Errorf("the folded entry reads %q %q %q", f.Time, f.Sum, f.Took)
	}
	if strings.Join(f.Calls, " | ") != "make front | WebSearch preact layout effect | git diff --stat" ||
		f.More != "+5 more calls" {
		t.Errorf("the calls of the folded entry: %v, %q", f.Calls, f.More)
	}
	if strings.Join(f.Files, " ") != "timeline.js* feed.css* tokens.css labels.js +1" {
		t.Errorf("the files of the folded entry: %v", f.Files)
	}
	wantFolded := []string{
		"Bash make front",
		"Read /srv/proj/web/src/timeline.js",
		"WebSearch preact layout effect",
		"Edit /srv/proj/web/src/feed.css",
		"Read /srv/proj/web/src/tokens.css",
		"Bash git diff --stat",
		"WebFetch https://example.com/spec",
		"Bash go vet ./...",
		"Edit /srv/proj/web/src/timeline.js",
		"WebSearch css flex nowrap",
		"Read /srv/proj/web/src/labels.js",
		"Bash make test-web",
		"Bash git status --short",
		"Read /srv/proj/web/src/calls.js",
	}
	if !slices.Equal(got.FoldedCalls, wantFolded) {
		t.Errorf("clicking merged folded entry opened %v, want %v", got.FoldedCalls, wantFolded)
	}
}
