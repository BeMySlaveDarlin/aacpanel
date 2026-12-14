package check

import (
	"regexp"
	"strings"
	"testing"
)

type thoughtCol struct {
	ColText       string   `json:"colText"`
	Minds         []string `json:"minds"`
	Tags          []string `json:"tags"`
	MindIcons     int      `json:"mindIcons"`
	MindLinks     []string `json:"mindLinks"`
	MindCodes     []string `json:"mindCodes"`
	MindPres      int      `json:"mindPres"`
	TimelineMarks int      `json:"timelineMarks"`
	TimelineText  string   `json:"timelineText"`
	TlThinkChips  int      `json:"tlThinkChips"`
}

type callsSheetShot struct {
	Title string `json:"title"`
	Sub   string `json:"sub"`
	Text  string `json:"text"`
	Nodes []struct {
		Still bool   `json:"still"`
		Name  string `json:"name"`
		Arg   string `json:"arg"`
	} `json:"nodes"`
	ThinkBodies int `json:"thinkBodies"`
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

func TestThoughtWithTextIsReadAsTextNotAsACounter(t *testing.T) {
	src := srcFiles(t)["src/screens/chat/rows.js"]
	if src == "" {
		t.Fatal("src/screens/chat/rows.js not found")
	}

	at := strings.Index(src, `item.role === "mind"`)
	if at < 0 {
		t.Fatal("there is no branch for a thought with text at all — the thought falls into " +
			"the common reply rendering and stands there as an answer bubble")
	}
	row := src[at:]
	if end := strings.Index(row, "\n    if (item.role"); end > 0 {
		row = row[:end]
	}

	if !regexp.MustCompile(`render\(item\.text[,)]`).MatchString(row) {
		t.Error("the thought text is not rendered through markdown — yet it is the same prose " +
			"as the model's answer")
	}
	if !strings.Contains(row, "msg ai mmind") {
		t.Error("the thought row has lost its class: it is not set as an answer, or it cannot be " +
			"told from one")
	}
	if !strings.Contains(row, "item.cut") {
		t.Error("a truncated thought says nothing about the truncation — the shortened text " +
			"lies about what the model was thinking")
	}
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

func checkSingleMindFeed(t *testing.T, where string, col thoughtCol, wantText string) {
	t.Helper()
	if len(col.Minds) != 1 || !strings.Contains(col.Minds[0], wantText) {
		t.Errorf("%s: mind rows = %q, want 1 row containing %q", where, col.Minds, wantText)
	}
	if len(col.Tags) != 1 || col.Tags[0] != "thinking" {
		t.Errorf("%s: thinking tags = %q, want [thinking]", where, col.Tags)
	}
	if col.MindIcons != 0 {
		t.Errorf("%s: thinking row carries %d icons, want 0", where, col.MindIcons)
	}
	if col.TimelineMarks != 0 || col.TlThinkChips != 0 {
		t.Errorf("%s: thought-only feed drew timeline marks=%d chips=%d (%q)",
			where, col.TimelineMarks, col.TlThinkChips, col.TimelineText)
	}
	if strings.Contains(col.TimelineText, wantText) {
		t.Errorf("%s: thought text %q duplicated on timeline: %q", where, wantText, col.TimelineText)
	}
}

func checkClaudeThoughtColumn(t *testing.T, where string, col thoughtCol, openedFile string) {
	t.Helper()
	if len(col.Minds) != 3 {
		t.Fatalf("%s: mind rows = %q, want 3", where, col.Minds)
	}
	for i, want := range []string{"First thought", "Second thought", "Standalone thought"} {
		if !strings.Contains(col.Minds[i], want) {
			t.Errorf("%s: mind[%d] = %q, want %q", where, i, col.Minds[i], want)
		}
		if strings.Contains(col.TimelineText, want) {
			t.Errorf("%s: thought text %q duplicated on timeline: %q", where, want, col.TimelineText)
		}
	}
	// Two thoughts with a tool run between them share one "thinking" word, and
	// the later standalone thought after a user message gets its own.
	if len(col.Tags) != 2 || col.Tags[0] != "thinking" || col.Tags[1] != "thinking" {
		t.Errorf("%s: thinking tags = %q, want two [thinking thinking] over the two runs", where, col.Tags)
	}
	if col.MindIcons != 0 {
		t.Errorf("%s: thinking rows carry %d icons — a mark on every paragraph unwinds the feed", where, col.MindIcons)
	}
	if len(col.MindLinks) != 1 || col.MindLinks[0] != "https://example.com/spec" {
		t.Errorf("%s: markdown link lost in thought column: %v", where, col.MindLinks)
	}
	if col.MindPres < 1 || !contains("web/src/screens/chat/feed.js", col.MindCodes) || !contains("inline_sym", col.MindCodes) {
		t.Errorf("%s: markdown code or path lost in thought column: pres=%d codes=%v", where, col.MindPres, col.MindCodes)
	}
	if openedFile != "web/src/screens/chat/feed.js" {
		t.Errorf("%s: path click inside thought opened %q, want web/src/screens/chat/feed.js", where, openedFile)
	}
	if col.TlThinkChips != 0 {
		t.Errorf("%s: dead .tlthink chip still rendered (%d)", where, col.TlThinkChips)
	}
}

// Thoughts with text stay in the prose column across Claude, Codex, Gemini and
// subagent feeds on phone and desktop alike — marked with one "thinking" word
// per run, without icons, with markdown and file:// chips, and never duplicated
// onto the timeline — while silent thinking blocks without text stay on the
// timeline badge.
func TestAThoughtCarriesOneWordOverItsRunAndNoIcon(t *testing.T) {
	parallel(t)
	t.Run("phone", func(t *testing.T) {
		parallel(t)
		var got struct {
			Wide       bool       `json:"wide"`
			ClaudeCol  thoughtCol `json:"claudeCol"`
			OpenedFile string     `json:"openedFile"`
			Badges     [][]struct {
				Cls, Num, Label string
			} `json:"badges"`
			CallsSheet callsSheetShot `json:"callsSheet"`
			CodexCol   thoughtCol     `json:"codexCol"`
			AgyCol     thoughtCol     `json:"agyCol"`
			AgySubCol  thoughtCol     `json:"agySubCol"`
			AgyFiles   agyFileCheck   `json:"agyFiles"`
			SubCol     thoughtCol     `json:"subCol"`
		}
		runFixture(t, "thought.html", &got)

		checkClaudeThoughtColumn(t, "phone/claude", got.ClaudeCol, got.OpenedFile)
		if len(got.Badges) != 1 {
			t.Fatalf("phone stacks = %+v, want 1 (only the Bash + silent think run)", got.Badges)
		}
		if len(got.Badges[0]) != 2 || !strings.Contains(got.Badges[0][0].Cls, "k-think") || got.Badges[0][0].Num != "1" ||
			!strings.Contains(got.Badges[0][1].Cls, "k-bash") || got.Badges[0][1].Num != "1" {
			t.Errorf("phone stack badges = %+v, want [k-think:1, k-bash:1]", got.Badges[0])
		}
		if got.CallsSheet.Title != "Calls" || got.CallsSheet.ThinkBodies != 0 || len(got.CallsSheet.Nodes) != 1 ||
			!got.CallsSheet.Nodes[0].Still || !strings.Contains(got.CallsSheet.Nodes[0].Arg, "320 tokens") ||
			!strings.Contains(got.CallsSheet.Nodes[0].Arg, "text not recorded") {
			t.Errorf("silent think phone sheet = %+v, want single silent node", got.CallsSheet)
		}
		if strings.Contains(got.CallsSheet.Text, "First thought") || strings.Contains(got.CallsSheet.Text, "Second thought") {
			t.Errorf("recorded thought text leaked into calls sheet: %q", got.CallsSheet.Text)
		}

		checkSingleMindFeed(t, "phone/codex", got.CodexCol, "Codex reasoning stays in the column.")
		checkSingleMindFeed(t, "phone/agy", got.AgyCol, "Gemini thought before the reply")
		checkSingleMindFeed(t, "phone/agy-sub", got.AgySubCol, "Subagent checking")
		checkAgyFileLinks(t, "phone/agy", got.AgyFiles)
		checkSingleMindFeed(t, "phone/subchat", got.SubCol, "Subagent thinking stays in the column too.")
	})

	t.Run("desktop", func(t *testing.T) {
		parallel(t)
		var got struct {
			Wide       bool       `json:"wide"`
			ClaudeCol  thoughtCol `json:"claudeCol"`
			OpenedFile string     `json:"openedFile"`
			Entries    []struct {
				Cls, Sum string
			} `json:"entries"`
			CallsSheet callsSheetShot `json:"callsSheet"`
			CodexCol   thoughtCol     `json:"codexCol"`
			AgyCol     thoughtCol     `json:"agyCol"`
			AgySubCol  thoughtCol     `json:"agySubCol"`
			AgyFiles   agyFileCheck   `json:"agyFiles"`
			SubCol     thoughtCol     `json:"subCol"`
		}
		runWideFixture(t, "thought.html", &got)

		checkClaudeThoughtColumn(t, "desktop/claude", got.ClaudeCol, got.OpenedFile)
		if len(got.Entries) != 1 || got.Entries[0].Sum != "1 command" {
			t.Fatalf("desktop timeline entries = %+v, want single entry [1 command]", got.Entries)
		}
		if got.CallsSheet.Title != "Calls" || got.CallsSheet.Sub != "1 call" || got.CallsSheet.ThinkBodies != 0 ||
			len(got.CallsSheet.Nodes) != 2 || got.CallsSheet.Nodes[0].Still || !got.CallsSheet.Nodes[1].Still ||
			!strings.Contains(got.CallsSheet.Nodes[1].Arg, "320 tokens") ||
			!strings.Contains(got.CallsSheet.Nodes[1].Arg, "text not recorded") {
			t.Errorf("desktop calls sheet = %+v, want Bash + silent think node", got.CallsSheet)
		}
		if strings.Contains(got.CallsSheet.Text, "First thought") || strings.Contains(got.CallsSheet.Text, "Second thought") {
			t.Errorf("recorded thought text leaked into desktop calls sheet: %q", got.CallsSheet.Text)
		}

		checkSingleMindFeed(t, "desktop/codex", got.CodexCol, "Codex reasoning stays in the column.")
		checkSingleMindFeed(t, "desktop/agy", got.AgyCol, "Gemini thought before the reply")
		checkSingleMindFeed(t, "desktop/agy-sub", got.AgySubCol, "Subagent checking")
		checkAgyFileLinks(t, "desktop/agy", got.AgyFiles)
		checkSingleMindFeed(t, "desktop/subchat", got.SubCol, "Subagent thinking stays in the column too.")
	})
}
