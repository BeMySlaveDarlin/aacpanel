package check

import (
	"strings"
	"testing"
)

type thoughtCol struct {
	ColText  string `json:"colText"`
	MindRows int    `json:"mindRows"`
}

type thoughtSheet struct {
	Title string `json:"title"`
	Sub   string `json:"sub"`
	Nodes []struct {
		Still    bool   `json:"still"`
		Expanded string `json:"expanded"`
		Name     string `json:"name"`
		Arg      string `json:"arg"`
	} `json:"nodes"`
	Bodies []string `json:"bodies"`
	Links  []string `json:"links"`
	Codes  []string `json:"codes"`
	Pres   int      `json:"pres"`
}

type fileChip struct {
	Text string `json:"text"`
	Path string `json:"path"`
}

type agyFileCheck struct {
	ReplyChips   []fileChip `json:"replyChips"`
	ReplyLinks   int        `json:"replyLinks"`
	ReplyText    string     `json:"replyText"`
	LetterChips  []fileChip `json:"letterChips"`
	ReplyOpened  string     `json:"replyOpened"`
	LetterOpened string     `json:"letterOpened"`
	ThinkChip    *fileChip  `json:"thinkChip"`
	ThinkOpened  string     `json:"thinkOpened"`
	SubChip      *fileChip  `json:"subChip"`
	SubOpened    string     `json:"subOpened"`
}

func checkAgyFileLinks(t *testing.T, where string, got agyFileCheck) {
	t.Helper()
	wantReply := []fileChip{
		{Text: "docs/lore audit.md", Path: "/srv/proj/docs/lore audit.md"},
		{Text: "README.md", Path: "/srv/proj/README.md"},
		{Text: "/etc/hosts", Path: "/etc/hosts"},
	}
	if len(got.ReplyChips) != len(wantReply) {
		t.Fatalf("%s: reply file:// chips = %+v, want %+v", where, got.ReplyChips, wantReply)
	}
	for i, w := range wantReply {
		if got.ReplyChips[i] != w {
			t.Errorf("%s: reply chip %d = %+v, want %+v", where, i, got.ReplyChips[i], w)
		}
	}
	if got.ReplyLinks != 0 || !strings.Contains(got.ReplyText, "bad (javascript:alert(1))") {
		t.Errorf("%s: unsafe scheme in reply leaked as link or dropped: links=%d text=%q", where, got.ReplyLinks, got.ReplyText)
	}
	if len(got.LetterChips) != 1 || got.LetterChips[0] != (fileChip{Text: "notes/report.md", Path: "/srv/proj/notes/report.md"}) {
		t.Errorf("%s: letter file:// chips = %+v", where, got.LetterChips)
	}
	if got.ReplyOpened != "/srv/proj/docs/lore audit.md" {
		t.Errorf("%s: tapping file:// chip in answer opened %q", where, got.ReplyOpened)
	}
	if got.LetterOpened != "/srv/proj/notes/report.md" {
		t.Errorf("%s: tapping file:// chip in letter opened %q", where, got.LetterOpened)
	}
	if got.ThinkChip == nil || *got.ThinkChip != (fileChip{Text: "docs/lore audit.md", Path: "/srv/proj/docs/lore audit.md"}) {
		t.Errorf("%s: thinking file:// chip = %+v", where, got.ThinkChip)
	}
	if got.ThinkOpened != "/srv/proj/docs/lore audit.md" {
		t.Errorf("%s: tapping file:// chip in thinking opened %q", where, got.ThinkOpened)
	}
	if got.SubChip == nil || *got.SubChip != (fileChip{Text: "docs/sub.md", Path: "/srv/proj/docs/sub.md"}) {
		t.Errorf("%s: subchat file:// chip = %+v", where, got.SubChip)
	}
	if got.SubOpened != "/srv/proj/docs/sub.md" {
		t.Errorf("%s: tapping file:// chip in subchat opened %q", where, got.SubOpened)
	}
}

func checkThoughtColumnEmpty(t *testing.T, where string, col thoughtCol, forbidden ...string) {
	t.Helper()
	if col.MindRows != 0 {
		t.Errorf("%s: %d mind prose rows rendered in the column", where, col.MindRows)
	}
	for _, word := range forbidden {
		if strings.Contains(col.ColText, word) {
			t.Errorf("%s: thought text %q leaked into the prose column: %q", where, word, col.ColText)
		}
	}
}

func checkMixedThinkingSheet(t *testing.T, got thoughtSheet) {
	t.Helper()
	if got.Title != "Thinking" || !strings.HasPrefix(got.Sub, "3 thoughts") || !strings.Contains(got.Sub, "320 tokens") {
		t.Errorf("thinking sheet head = %q / %q, want Thinking / 3 thoughts · 320 tokens", got.Title, got.Sub)
	}
	if len(got.Nodes) != 3 {
		t.Fatalf("thinking sheet has %d nodes, want 3 (two recorded + one silent): %+v", len(got.Nodes), got.Nodes)
	}
	if got.Nodes[0].Still || !got.Nodes[1].Still || got.Nodes[2].Still {
		t.Errorf("thinking node order drifted (expected recorded, silent, recorded): %+v", got.Nodes)
	}
	if !strings.Contains(got.Nodes[1].Arg, "320 tokens") || !strings.Contains(got.Nodes[1].Arg, "text not recorded") {
		t.Errorf("silent thought arg = %q", got.Nodes[1].Arg)
	}
	if len(got.Bodies) != 2 || !strings.Contains(got.Bodies[0], "First thought") || !strings.Contains(got.Bodies[1], "Second thought") {
		t.Errorf("thinking bodies out of order or missing: %+v", got.Bodies)
	}
	if len(got.Links) != 1 || got.Links[0] != "https://example.com/spec" {
		t.Errorf("markdown link lost in thinking sheet: %v", got.Links)
	}
	if got.Pres < 1 || !contains("web/src/screens/chat/feed.js", got.Codes) || !contains("inline_sym", got.Codes) {
		t.Errorf("markdown code or path lost in thinking sheet: pres=%d codes=%v", got.Pres, got.Codes)
	}
}

// Thoughts with text stay off the prose column and join the thinking badge on
// the timeline across Claude, Codex, Gemini and subagent feeds, on both phone
// and desktop; tapping the badge opens their markdown text in order.
func TestThoughtsStandOnTheTimelineAndOpenTheirText(t *testing.T) {
	src := srcFiles(t)["src/screens/chat/rows.js"]
	if strings.Contains(src, `item.role === "mind"`) || strings.Contains(src, "mmind") {
		t.Error("rows.js still keeps the dead mind prose rendering branch")
	}

	t.Run("phone", func(t *testing.T) {
		var got struct {
			Wide      bool       `json:"wide"`
			ClaudeCol thoughtCol `json:"claudeCol"`
			Badges    [][]struct {
				Cls, Num, Label string
			} `json:"badges"`
			MixedThink   thoughtSheet `json:"mixedThink"`
			OpenedFile   string       `json:"openedFile"`
			ThoughtOnly  thoughtSheet `json:"thoughtOnly"`
			CodexCol     thoughtCol   `json:"codexCol"`
			CodexThought thoughtSheet `json:"codexThought"`
			AgyCol       thoughtCol   `json:"agyCol"`
			AgyThought   thoughtSheet `json:"agyThought"`
			AgyFiles     agyFileCheck `json:"agyFiles"`
			SubCol       thoughtCol   `json:"subCol"`
			SubThought   thoughtSheet `json:"subThought"`
		}
		runFixture(t, "thought.html", &got)

		checkThoughtColumnEmpty(t, "phone/claude", got.ClaudeCol, "First thought", "Second thought", "Standalone thought")
		if len(got.Badges) != 2 {
			t.Fatalf("phone stacks = %+v, want 2 (mixed run + thought-only run)", got.Badges)
		}
		if len(got.Badges[0]) < 2 || !strings.Contains(got.Badges[0][0].Cls, "k-think") || got.Badges[0][0].Num != "3" {
			t.Errorf("first phone stack thinking badge = %+v, want k-think with count 3", got.Badges[0])
		}
		if len(got.Badges[1]) != 1 || !strings.Contains(got.Badges[1][0].Cls, "k-think") || got.Badges[1][0].Num != "1" {
			t.Errorf("thought-only phone stack = %+v, want single k-think badge with count 1", got.Badges[1])
		}
		checkMixedThinkingSheet(t, got.MixedThink)
		if got.OpenedFile != "web/src/screens/chat/feed.js" {
			t.Errorf("path click inside thinking opened %q, want web/src/screens/chat/feed.js", got.OpenedFile)
		}
		if got.ThoughtOnly.Title != "Thinking" || got.ThoughtOnly.Sub != "1 thought" ||
			len(got.ThoughtOnly.Bodies) != 1 || !strings.Contains(got.ThoughtOnly.Bodies[0], "Standalone thought") {
			t.Errorf("thought-only phone sheet = %+v", got.ThoughtOnly)
		}

		checkThoughtColumnEmpty(t, "phone/codex", got.CodexCol, "Codex reasoning")
		if len(got.CodexThought.Bodies) != 1 || !strings.Contains(got.CodexThought.Bodies[0], "Codex reasoning") {
			t.Errorf("codex phone thought sheet = %+v", got.CodexThought)
		}
		checkThoughtColumnEmpty(t, "phone/agy", got.AgyCol, "Gemini thought")
		if len(got.AgyThought.Bodies) != 1 || !strings.Contains(got.AgyThought.Bodies[0], "Gemini thought") {
			t.Errorf("agy phone thought sheet = %+v", got.AgyThought)
		}
		checkAgyFileLinks(t, "phone/agy", got.AgyFiles)
		checkThoughtColumnEmpty(t, "phone/subchat", got.SubCol, "Subagent thinking")
		if len(got.SubThought.Bodies) != 1 || !strings.Contains(got.SubThought.Bodies[0], "Subagent thinking") {
			t.Errorf("subchat phone thought sheet = %+v", got.SubThought)
		}
	})

	t.Run("desktop", func(t *testing.T) {
		var got struct {
			Wide      bool       `json:"wide"`
			ClaudeCol thoughtCol `json:"claudeCol"`
			Badges    []struct {
				Cls, Sum, ThinkChip string
			} `json:"badges"`
			MixedThink     thoughtSheet `json:"mixedThink"`
			OpenedFile     string       `json:"openedFile"`
			AfterFold      int          `json:"afterFold"`
			MixedAllBefore thoughtSheet `json:"mixedAllBefore"`
			MixedAllAfter  thoughtSheet `json:"mixedAllAfter"`
			ThoughtOnly    thoughtSheet `json:"thoughtOnly"`
			CodexCol       thoughtCol   `json:"codexCol"`
			CodexThought   thoughtSheet `json:"codexThought"`
			AgyCol         thoughtCol   `json:"agyCol"`
			AgyThought     thoughtSheet `json:"agyThought"`
			AgyFiles       agyFileCheck `json:"agyFiles"`
			SubCol         thoughtCol   `json:"subCol"`
			SubThought     thoughtSheet `json:"subThought"`
		}
		runWideFixture(t, "thought.html", &got)

		checkThoughtColumnEmpty(t, "desktop/claude", got.ClaudeCol, "First thought", "Second thought", "Standalone thought")
		if len(got.Badges) != 2 {
			t.Fatalf("desktop entries = %+v, want 2", got.Badges)
		}
		if !strings.Contains(got.Badges[0].ThinkChip, "thinking") || !strings.Contains(got.Badges[0].ThinkChip, "3") {
			t.Errorf("mixed desktop entry thinking chip = %q, want thinking 3", got.Badges[0].ThinkChip)
		}
		if !strings.Contains(got.Badges[1].Cls, "k-think") || got.Badges[1].Sum != "thinking" {
			t.Errorf("thought-only desktop entry = %+v, want k-think / thinking", got.Badges[1])
		}
		checkMixedThinkingSheet(t, got.MixedThink)
		if got.OpenedFile != "web/src/screens/chat/feed.js" {
			t.Errorf("path click inside desktop thinking opened %q", got.OpenedFile)
		}
		if got.AfterFold != 1 {
			t.Errorf("folding a thought left %d bodies open, want 1", got.AfterFold)
		}
		if got.MixedAllBefore.Title != "Calls" || got.MixedAllBefore.Sub != "1 call" ||
			len(got.MixedAllBefore.Nodes) != 4 || len(got.MixedAllBefore.Bodies) != 0 {
			t.Errorf("mixed calls sheet before expanding thought = %+v", got.MixedAllBefore)
		}
		if len(got.MixedAllAfter.Bodies) != 1 || !strings.Contains(got.MixedAllAfter.Bodies[0], "First thought") {
			t.Errorf("expanding thought inside mixed calls sheet = %+v", got.MixedAllAfter)
		}
		if got.ThoughtOnly.Title != "Thinking" || got.ThoughtOnly.Sub != "1 thought" ||
			len(got.ThoughtOnly.Bodies) != 1 || !strings.Contains(got.ThoughtOnly.Bodies[0], "Standalone thought") {
			t.Errorf("thought-only desktop sheet = %+v", got.ThoughtOnly)
		}

		checkThoughtColumnEmpty(t, "desktop/codex", got.CodexCol, "Codex reasoning")
		if len(got.CodexThought.Bodies) != 1 || !strings.Contains(got.CodexThought.Bodies[0], "Codex reasoning") {
			t.Errorf("codex desktop thought sheet = %+v", got.CodexThought)
		}
		checkThoughtColumnEmpty(t, "desktop/agy", got.AgyCol, "Gemini thought")
		if len(got.AgyThought.Bodies) != 1 || !strings.Contains(got.AgyThought.Bodies[0], "Gemini thought") {
			t.Errorf("agy desktop thought sheet = %+v", got.AgyThought)
		}
		checkAgyFileLinks(t, "desktop/agy", got.AgyFiles)
		checkThoughtColumnEmpty(t, "desktop/subchat", got.SubCol, "Subagent thinking")
		if len(got.SubThought.Bodies) != 1 || !strings.Contains(got.SubThought.Bodies[0], "Subagent thinking") {
			t.Errorf("subchat desktop thought sheet = %+v", got.SubThought)
		}
	})
}
