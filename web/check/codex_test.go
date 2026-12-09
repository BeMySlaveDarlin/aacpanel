package check

import (
	"os"
	"strings"
	"testing"
)

// agentWord is the word that opens the quiet line of a live session's model,
// as a fixture reads it: what it says, whose it is and its tip.
type agentWord struct {
	Text  string `json:"text"`
	Agent string `json:"agent"`
	Tip   string `json:"tip"`
}

// A codex thread stands on the lists beside claude sessions, told from them
// by the word that opens the line of its model: Codex, where theirs says
// Claude; it lives on the daemon, not on the stream. The
// panel offers it exactly what the host does for codex: words and files into
// its turn, named in the queue of a busy thread so they can be taken back, how
// it thinks and what it may do, a stop of the turn, the answer to what it
// asks, a restart and a close. Everything claude's — its pickers, the commands, the
// shell, the terminal, the move, the window, Remote Control — is not there,
// and the screen does not ask the host about any of it. The close says what it
// does to codex wherever it is offered: the desktop row, the pie of the phone's card and
// the session panel, and the sheet of the gate behind each of them, which has
// no kill under it — the host does not kill codex.
func TestACodexThreadIsOfferedOnlyWhatTheHostDoesForIt(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	var got struct {
		DeskMarks    []string        `json:"deskMarks"`
		DeskFacts    []string        `json:"deskFacts"`
		DeskAgent    agentWord       `json:"deskAgent"`
		DeskActs     []rowAct        `json:"deskActs"`
		DeskSay      string          `json:"deskSay"`
		ClaudeMarks  []string        `json:"claudeMarks"`
		ClaudeAgent  agentWord       `json:"claudeAgent"`
		ClaudeActs   int             `json:"claudeActs"`
		PhoneTags    []string        `json:"phoneTags"`
		PhoneState   string          `json:"phoneState"`
		PhoneSince   string          `json:"phoneSince"`
		PhoneAgents  []agentWord     `json:"phoneAgents"`
		PhoneButtons int             `json:"phoneButtons"`
		PhoneActions []pieItem       `json:"phoneActions"`
		PhoneClose   string          `json:"phoneClose"`
		HeadMarks    []string        `json:"headMarks"`
		HeadSub      string          `json:"headSub"`
		HeadAgent    agentWord       `json:"headAgent"`
		Tabs         []string        `json:"tabs"`
		Place        string          `json:"place"`
		ClaudeTools  map[string]bool `json:"claudeTools"`
		StopLabel    string          `json:"stopLabel"`
		StopOff      *bool           `json:"stopOff"`
		SlashList    bool            `json:"slashList"`
		SlashLabel   string          `json:"slashLabel"`
		BangLabel    string          `json:"bangLabel"`
		PasteToast   string          `json:"pasteToast"`
		Clipped      bool            `json:"clipped"`
		Band         []string        `json:"band"`
		Placeholder  string          `json:"placeholder"`
		FileSent     []struct {
			Target string   `json:"target"`
			Text   string   `json:"text"`
			Files  []string `json:"files"`
		} `json:"fileSent"`
		Send []struct {
			Kind   string         `json:"kind"`
			Target string         `json:"target"`
			Params map[string]any `json:"params"`
		} `json:"send"`
		Queued   bool `json:"queued"`
		TakeBack bool `json:"takeBack"`
		Unqueued []struct {
			Target string         `json:"target"`
			Params map[string]any `json:"params"`
		} `json:"unqueued"`
		Gone         bool     `json:"gone"`
		Panel        []string `json:"panel"`
		PanelStopOff *bool    `json:"panelStopOff"`
		StopSent     []string `json:"stopSent"`
		PanelClose   *struct {
			Note string `json:"note"`
			Off  bool   `json:"off"`
		} `json:"panelClose"`
		PanelCloseSheet *gateSheet `json:"panelCloseSheet"`
		DeskCloseSheet  *gateSheet `json:"deskCloseSheet"`
		PhoneCloseSheet *gateSheet `json:"phoneCloseSheet"`
		Asked           []string   `json:"asked"`
	}
	runWideFixture(t, "codexsessions.html", &got)

	const name = "codex-5afc361b"
	plainSend := "send to session " + name

	// Who runs it opens the line of its model, on both lists and in the
	// header; no mark beside the name says it a second time.
	codexWord := func(where string, w agentWord) {
		t.Helper()
		if w.Text != "Codex" || w.Agent != "codex" {
			t.Errorf("%s opens with %+v, expected the word Codex, painted as codex's", where, w)
		}
	}
	codexWord("the line under the desktop row", got.DeskAgent)
	if !strings.Contains(got.DeskAgent.Tip, "codex thread") {
		t.Errorf("the word Codex on the desktop row has the tip %q, expected what the panel does to a codex thread", got.DeskAgent.Tip)
	}
	if len(got.DeskFacts) != 1 || got.DeskFacts[0] != "Codex gpt-6-astra Extra" {
		t.Errorf("the desktop card of the codex thread runs on %v, expected Codex and then its model and effort", got.DeskFacts)
	}
	if len(got.DeskMarks) != 0 {
		t.Errorf("the desktop row of the codex thread is marked %v beside the name: who runs it opens the line of its model", got.DeskMarks)
	}
	if got.ClaudeAgent.Text != "Claude" || got.ClaudeAgent.Agent != "claude" || got.ClaudeAgent.Tip != "" {
		t.Errorf("the claude row beside it opens with %+v, expected the word Claude with no tip", got.ClaudeAgent)
	}
	if len(got.ClaudeMarks) != 0 || got.ClaudeActs != 0 {
		t.Errorf("the claude row beside it carries marks %v and %d actions: it is unmarked, and its actions are its pie",
			got.ClaudeMarks, got.ClaudeActs)
	}
	var deskActs []string
	for _, act := range got.DeskActs {
		deskActs = append(deskActs, act.Label)
	}
	deskJoined := strings.Join(deskActs, ",")
	for _, want := range []string{"Open", "Pin the group", "Pause…", "MCP servers", "Skills", "Role…", "Session messages…", "Copy the session ID", "Copy the resume command", "Stand under…", "Stop the turn", "Reset context", "Restart the session", "Close the session"} {
		if !strings.Contains(deskJoined, want) {
			t.Errorf("the SessionTools list of the codex thread's desktop card misses %q in %v", want, deskActs)
		}
	}
	if got.DeskSay != "allow" {
		t.Errorf("the desktop row of a waiting codex thread says %q", got.DeskSay)
	}
	if strings.Join(got.PhoneTags, ",") != "stream,daemon" {
		t.Errorf("the phone marks the rows %v, expected the claude session on the stream and the codex thread on the daemon", got.PhoneTags)
	}
	if got.PhoneState != "allow" {
		t.Errorf("the phone row of a waiting codex thread says %q", got.PhoneState)
	}
	if got.PhoneSince != "Codex gpt-6-astra Extra" {
		t.Errorf("under the state of the codex thread on the phone stands %q, expected who runs it and on which model", got.PhoneSince)
	}
	if len(got.PhoneAgents) != 2 {
		t.Fatalf("the phone shows %d rows with a line under the state: %+v", len(got.PhoneAgents), got.PhoneAgents)
	}
	codexWord("the line under the state on the phone", got.PhoneAgents[1])
	if got.PhoneAgents[0].Text != "Claude" || got.PhoneAgents[0].Agent != "claude" {
		t.Errorf("the claude row on the phone opens with %+v, expected the word Claude", got.PhoneAgents[0])
	}
	codexWord("the line under the name in the header", got.HeadAgent)
	if !strings.HasPrefix(got.HeadSub, "Codex · gpt-6-astra · working") {
		t.Errorf("the line under the name in the header reads %q, expected who runs it, its model and how it stands", got.HeadSub)
	}
	if len(got.HeadMarks) != 0 {
		t.Errorf("the header of the conversation carries the marks %v beside the name", got.HeadMarks)
	}

	offs := map[string]bool{}
	for _, it := range got.PhoneActions {
		offs[it.Key] = it.Off
	}
	if got.PhoneButtons != 0 || strings.Join(pieKeys(got.PhoneActions), ",") != "close,restart,convert,pause,pin,more,stop" ||
		!offs["pause"] || !offs["pin"] || offs["restart"] || offs["close"] || offs["stop"] {
		t.Errorf("the pie of the phone's card offers %+v beside %d buttons, expected a pause and a pin unknown to this host, "+
			"Restart, Close and the stop of the turn it waits in", got.PhoneActions, got.PhoneButtons)
	} else {
		saysCodexClose(t, "the close in the pie of the phone's card", got.PhoneClose)
	}

	// The conversation: the feed and its files, no terminal, no move.
	if strings.Join(got.Tabs, ",") != "Feed" {
		t.Errorf("the conversation of a codex thread is watched with %v, expected the feed alone, with Files beside the view tabs", got.Tabs)
	}
	if !strings.Contains(got.Place, "daemon") {
		t.Errorf("the session button says %q — the thread lives on the daemon", got.Place)
	}
	for tool, shown := range got.ClaudeTools {
		if shown && tool != "commands" {
			t.Errorf("the conversation of a codex thread shows claude's %s", tool)
		}
	}

	// The composer: codex's band, the stop of a busy turn, and a field that
	// says what claude's does while a turn runs: a message goes into the turn.
	if strings.Join(got.Band, ",") != "clip,think,perm,thread" {
		t.Errorf("the band under the field of a codex thread holds %v, expected the paperclip, how it thinks, what it may do and the thread", got.Band)
	}
	if got.Placeholder != "Write to "+name {
		t.Errorf("the field of a busy codex thread says %q, expected the words of claude's busy field", got.Placeholder)
	}
	if got.StopOff == nil || *got.StopOff || !strings.Contains(got.StopLabel, "stop the work of session "+name) {
		t.Errorf("an empty composer of a busy codex thread offers the stop %q (off %v)", got.StopLabel, got.StopOff)
	}
	if got.SlashList || got.SlashLabel != plainSend {
		t.Errorf("a slash typed to codex opens the list of commands (%v) or sends as %q", got.SlashList, got.SlashLabel)
	}
	if got.BangLabel != plainSend {
		t.Errorf("a leading ! typed to codex goes out as %q, expected a plain message", got.BangLabel)
	}
	if !got.Clipped || got.PasteToast != "" {
		t.Errorf("a pasted file is attached %v, and the toast says %q", got.Clipped, got.PasteToast)
	}
	if len(got.FileSent) != 1 || got.FileSent[0].Target != name || got.FileSent[0].Text != "here it is" ||
		strings.Join(got.FileSent[0].Files, ",") != "shot.png" {
		t.Errorf("the file went out as %+v, expected session.file with the words and shot.png", got.FileSent)
	}
	if len(got.Send) != 1 || got.Send[0].Target != name || got.Send[0].Params["text"] != "and now say it in one word" {
		t.Fatalf("the message went out as %+v", got.Send)
	}
	id, _ := got.Send[0].Params["messageId"].(string)
	if len(id) != 36 || len(got.Send[0].Params) != 2 {
		t.Errorf("the message to codex carries %v, expected its words and the name it is taken back by", got.Send[0].Params)
	}
	if !got.Queued || !got.TakeBack {
		t.Errorf("the message sent stands in the feed %v, with the buttons to take it back %v", got.Queued, got.TakeBack)
	}
	if len(got.Unqueued) != 1 || got.Unqueued[0].Target != name || got.Unqueued[0].Params["messageId"] != id || !got.Gone {
		t.Errorf("taking it back sent %+v and left the row %v, expected session.unqueue by the name it went with", got.Unqueued, !got.Gone)
	}

	// The session dropdown: desktop panel with lifecycle bar, domain columns and CLI copy bar.
	if strings.Join(got.Panel, ",") != "Restart the session,Pause…,Stop the turn,Reset context,Close the session,Convert to Claude Code,Convert to Gemini,MCP servers,Skills,Pin the group,Stand under…,Rename…,Role…,Session messages…,Copy the session ID,Copy the resume command" {
		t.Errorf("the session dropdown of a codex thread lists %v", got.Panel)
	}
	if got.PanelStopOff == nil || *got.PanelStopOff || strings.Join(got.StopSent, ",") != name {
		t.Errorf("the stop of a busy codex turn is off %v and sent to %v", got.PanelStopOff, got.StopSent)
	}
	if got.PanelClose == nil || got.PanelClose.Off {
		t.Errorf("the session panel of a codex thread closes it with %+v, expected a close that presses", got.PanelClose)
	} else {
		saysCodexClose(t, "the close in the session panel", got.PanelClose.Note)
	}

	// Each close asks on the sheet of the gate, in codex's words and with no
	// kill under it, and the press sends the close of the thread.
	for where, sheet := range map[string]*gateSheet{
		"the session panel": got.PanelCloseSheet, "the desktop row": got.DeskCloseSheet,
		"the phone's card": got.PhoneCloseSheet,
	} {
		checkCodexCloseSheet(t, where, name, sheet)
	}

	for _, path := range got.Asked {
		for _, never := range []string{"/api/session/switch", "/api/session/window", "/api/session/commands",
			"/api/session/status", "/api/session/btw"} {
			if path == never {
				t.Errorf("the screen asked %s about a codex thread: the host does none of it for codex", path)
			}
		}
	}
}

// On a phone the conversation of a codex thread has the name alone in its
// heading, and the line under it opens with Codex and the model it runs; a
// composer with codex's own band under it — the paperclip, how it thinks and
// what it may do — and nothing of claude's,
// and in the header's tools nothing but where it lives, its id, the stop
// of its turn and its close, which says and asks what a close does to codex. Waiting on a command, it shows the card with the answers codex
// gave, every one of them and in its order, and a press sends the number of
// the answer with the request it belongs to.
func TestACodexThreadOnAPhoneTakesTextAndAnswersItsPermission(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	var got struct {
		HeadExtra   []string  `json:"headExtra"`
		Agent       agentWord `json:"agent"`
		Sub         string    `json:"sub"`
		Strip       bool      `json:"strip"`
		ClaudeTools []string  `json:"claudeTools"`
		Band        []string  `json:"band"`
		Placeholder string    `json:"placeholder"`
		Tools       []string  `json:"tools"`
		StopOff     *bool     `json:"stopOff"`
		StopWhy     string    `json:"stopWhy"`
		Close       *struct {
			Note string `json:"note"`
			Off  bool   `json:"off"`
		} `json:"close"`
		CloseSheet   *gateSheet `json:"closeSheet"`
		RestartSheet *gateSheet `json:"restartSheet"`
		ResumeCopied []string   `json:"resumeCopied"`
		Permit       struct {
			Tool    string `json:"tool"`
			Action  string `json:"action"`
			Options []struct {
				N       string `json:"n"`
				Text    string `json:"text"`
				Lasting bool   `json:"lasting"`
			} `json:"options"`
		} `json:"permit"`
		ComposerUnder bool `json:"composerUnder"`
		Selected      struct {
			Feed, Model, Typing bool
			Head                []string
		} `json:"selected"`
		BusyPlaceholder string   `json:"busyPlaceholder"`
		Attach          []string `json:"attach"`
		PermitSent      []struct {
			Target string         `json:"target"`
			Params map[string]any `json:"params"`
		} `json:"permitSent"`
	}
	runFixture(t, "codexchat.html", &got)

	if len(got.HeadExtra) != 0 {
		t.Errorf("the heading carries %v beside the dot and the name", got.HeadExtra)
	}
	// A handle dragged past the edge of the feed takes the feed and nothing
	// of the head or the composer around it.
	if !got.Selected.Feed || len(got.Selected.Head) != 0 || got.Selected.Model || !got.Selected.Typing {
		t.Errorf("a selection from the head past the composer holds the feed %v, the head's %v, the model %v; "+
			"the field selectable %v", got.Selected.Feed, got.Selected.Head, got.Selected.Model, got.Selected.Typing)
	}
	if got.Agent.Text != "Codex" || got.Agent.Agent != "codex" || !strings.HasPrefix(got.Sub, "Codex · gpt-6-astra ·") {
		t.Errorf("the line under the name reads %q and opens with %+v, expected Codex, painted as codex's, and its model",
			got.Sub, got.Agent)
	}
	if !got.Strip || strings.Join(got.Band, ",") != "clip,think,perm,thread" || len(got.ClaudeTools) != 0 {
		t.Errorf("the composer of a codex thread has the band %v of %v and claude's tools %v, expected the paperclip, "+
			"how it thinks and what it may do", got.Strip, got.Band, got.ClaudeTools)
	}
	if got.Placeholder != "Write to codex-5afc361b" {
		t.Errorf("the field says %q", got.Placeholder)
	}
	if got.BusyPlaceholder != "Write to codex-5afc361b" {
		t.Errorf("the field of a busy thread with two queued says %q, expected the words of claude's busy field",
			got.BusyPlaceholder)
	}
	if strings.Join(got.Attach, ",") != "Camera,Photos,Files" {
		t.Errorf("the paperclip of a codex thread opens %v, expected where files come from, as claude's does", got.Attach)
	}
	if strings.Join(got.Tools, ",") != "Find in the conversation,With codex,MCP servers,Skills,Role…,Session messages…,Copy the session ID,Copy the resume command,Stand under…,Stop the turn,Reset context,Restart the session,Convert session,Close the session" {
		t.Errorf("the tools of a codex thread list %v", got.Tools)
	}
	if got.Close == nil || got.Close.Off {
		t.Errorf("the tools of a codex thread close it with %+v, expected a close that presses", got.Close)
	} else {
		saysCodexClose(t, "the close in the tools on a phone", got.Close.Note)
	}
	checkCodexCloseSheet(t, "the tools on a phone", "codex-5afc361b", got.CloseSheet)
	checkCodexRestartSheet(t, "the tools on a phone", "codex-5afc361b", "clean", got.RestartSheet)
	if strings.Join(got.ResumeCopied, ",") != "cd /srv/shop && codex resume 0199c3a2-7f10-7b2e-9c41-6e1d5afc361b" {
		t.Errorf("the tools on a phone copied %q", got.ResumeCopied)
	}
	if got.StopOff == nil || !*got.StopOff || got.StopWhy != "codex is not running a turn" {
		t.Errorf("the stop of an idle thread is off %v and says %q", got.StopOff, got.StopWhy)
	}

	want := []string{
		"Yes",
		"Yes, and don't ask again for commands that start with `touch late.txt`",
		"No, and stop: tell Codex what to do differently",
	}
	if len(got.Permit.Options) != len(want) {
		t.Fatalf("the card shows %d answers, codex gave %d: %+v", len(got.Permit.Options), len(want), got.Permit.Options)
	}
	for i, o := range got.Permit.Options {
		if o.Text != want[i] || o.N != []string{"1", "2", "3"}[i] {
			t.Errorf("answer %d of the card is %s %q, expected %d %q", i+1, o.N, o.Text, i+1, want[i])
		}
	}
	if !got.Permit.Options[1].Lasting || got.Permit.Options[0].Lasting || got.Permit.Options[2].Lasting {
		t.Errorf("the answer marked from now on: %+v — only the one that stops codex asking", got.Permit.Options)
	}
	if got.Permit.Tool != "Bash" || got.Permit.Action != "touch late.txt" {
		t.Errorf("the card asks about %q with %q", got.Permit.Tool, got.Permit.Action)
	}
	if !got.ComposerUnder {
		t.Errorf("the composer is missing under the permission form")
	}
	if len(got.PermitSent) != 1 || got.PermitSent[0].Target != "codex-5afc361b" ||
		got.PermitSent[0].Params["option"] != float64(2) || got.PermitSent[0].Params["dialog"] != "req-7" {
		t.Errorf("the second answer went out as %+v, expected option 2 of request req-7", got.PermitSent)
	}
}

// rowAct is an action in the corner of a desktop row: what it is called and
// its tip.
type rowAct struct {
	Label string `json:"label"`
	Tip   string `json:"tip"`
}

// gateSheet is the sheet the gate put up for a press, as a fixture reads it:
// what it says follows, its own button, the harsher actions under it, and
// what its own button sent.
type gateSheet struct {
	Trouble string   `json:"trouble"`
	Title   string   `json:"title"`
	Effect  string   `json:"effect"`
	OK      string   `json:"ok"`
	Harsher []string `json:"harsher"`
	Choices []string `json:"choices"`
	Sent    []struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"sent"`
}

// saysCodexClose checks that a line beside a close of a codex thread tells
// what a close does to codex rather than to claude.
func saysCodexClose(t *testing.T, where, note string) {
	t.Helper()
	for _, want := range []string{"turn at work breaks off", "lets the thread go", "codex resume", "tmux"} {
		if !strings.Contains(note, want) {
			t.Errorf("%s says %q, expected what a close does to codex: %q is missing", where, note, want)
		}
	}
	for _, claude := range []string{"archive", "history", "process"} {
		if strings.Contains(note, claude) {
			t.Errorf("%s says %q: %q is what a close does to claude", where, note, claude)
		}
	}
}

// checkCodexCloseSheet checks the sheet of the gate behind a close of a codex
// thread: codex's words, its own button for a plain close, no kill under it,
// and the close of the thread sent by the press.
func checkCodexCloseSheet(t *testing.T, where, name string, sheet *gateSheet) {
	t.Helper()
	if sheet == nil || sheet.Trouble != "" {
		t.Errorf("the close in %s put up no sheet: %+v", where, sheet)
		return
	}
	for _, want := range []string{"turn codex is running breaks off", "lets the thread go", "codex resume", "tmux"} {
		if !strings.Contains(sheet.Effect, want) {
			t.Errorf("the sheet of the close in %s says %q: %q is missing", where, sheet.Effect, want)
		}
	}
	if strings.Contains(sheet.Effect, "transcript") {
		t.Errorf("the sheet of the close in %s promises to wait for a transcript: %q", where, sheet.Effect)
	}
	if sheet.OK != "Close" {
		t.Errorf("the sheet of the close in %s presses %q, expected Close", where, sheet.OK)
	}
	if len(sheet.Harsher) != 0 {
		t.Errorf("the sheet of the close in %s offers %v under it: the host does not kill codex", where, sheet.Harsher)
	}
	if len(sheet.Sent) != 1 || sheet.Sent[0].Kind != "session.close" || sheet.Sent[0].Target != name {
		t.Errorf("the close in %s sent %+v, expected session.close of %s", where, sheet.Sent, name)
	}
}

func checkCodexRestartSheet(t *testing.T, where, name, mode string, sheet *gateSheet) {
	t.Helper()
	if sheet == nil || sheet.Trouble != "" {
		t.Errorf("the restart in %s put up no sheet: %+v", where, sheet)
		return
	}
	for _, want := range []string{"fresh thread", "same directory", "same parent", "reload", "conversation"} {
		if !strings.Contains(sheet.Effect, want) {
			t.Errorf("the restart in %s says %q: missing %q", where, sheet.Effect, want)
		}
	}
	if sheet.OK != "Restart" || len(sheet.Choices) != 3 || len(sheet.Harsher) != 0 {
		t.Errorf("the restart in %s offers %+v, expected three restart modes", where, sheet)
		return
	}
	for i, wants := range [][]string{
		{"Clean restart", "empty context", "no first message", "archive", "Interrupts the running turn", "daemon unloads"},
		{"Restart and continue", "Unload and reload this same thread", "conversation intact", "ends background terminals", "daemon keeps running"},
		{"Restart as auto-restart", "save its work", "wait for readiness", "restart message", "five minutes"},
	} {
		for _, want := range wants {
			if !strings.Contains(sheet.Choices[i], want) {
				t.Errorf("the restart choice %d in %s omits %q: %s", i, where, want, sheet.Choices[i])
			}
		}
	}
	if len(sheet.Sent) != 1 || sheet.Sent[0].Kind != "session.restart" || sheet.Sent[0].Target != name || len(sheet.Sent[0].Params) != 1 || sheet.Sent[0].Params[mode] != true {
		t.Errorf("the restart in %s sent %+v, expected session.restart by the thread's name with %s", where, sheet.Sent, mode)
	}
}

func TestCodexRestartWaitsForItsReplacementAndExplainsUnavailableActions(t *testing.T) {
	type button struct {
		Off  bool
		Note string
	}
	var got struct {
		Restarts     map[string]*gateSheet
		ResumeCopied []string
		Waiting      struct {
			Started, Busy, OldStillHere, GoneAlone, WrongParent, WrongDirectory, WrongContour, Finished, BusyAfter bool
			BeforeOrder, AfterOrder                                                                                []string
		}
		Continued struct {
			Sheet                        *gateSheet
			Waiting, Finished, BusyAfter bool
		}
		Unavailable []struct {
			Why               string
			Phone, Tool, Menu *button
			Sent              int
			Gate              bool
		}
	}
	runWideFixture(t, "codexsessions.html", &got)
	for _, choice := range []struct{ where, mode string }{
		{"desktop row", "clean"}, {"phone row", "resume"}, {"desktop tools", "prepare"}, {"waiting row", "clean"},
	} {
		checkCodexRestartSheet(t, choice.where, "codex-5afc361b", choice.mode, got.Restarts[choice.where])
	}
	checkCodexRestartSheet(t, "continued row", "codex-5afc361b", "resume", got.Continued.Sheet)
	if !got.Continued.Waiting || !got.Continued.Finished || got.Continued.BusyAfter {
		t.Errorf("continue did not settle after a fresh snapshot of the same thread: %+v", got.Continued)
	}
	if strings.Join(got.ResumeCopied, ",") != "cd /srv/shop && CODEX_HOME=/home/u/.codex-profiles/acme codex resume 0199c3a2-7f10-7b2e-9c41-6e1d5afc361b" {
		t.Errorf("the desktop tools copied %q, expected the contour's Codex home from the map", got.ResumeCopied)
	}
	w := got.Waiting
	if !w.Started || !w.Busy || !w.OldStillHere || !w.GoneAlone || !w.WrongParent || !w.WrongDirectory || !w.WrongContour || !w.Finished || w.BusyAfter {
		t.Errorf("the restart did not wait for a new thread in the old thread's place: %+v", w)
	}
	if strings.Join(w.BeforeOrder, ",") != "shop,codex-5afc361b" || strings.Join(w.AfterOrder, ",") != "shop,codex-77777777" {
		t.Errorf("the phone tree moved from %v to %v, expected the replacement under shop", w.BeforeOrder, w.AfterOrder)
	}
	if len(got.Unavailable) != 3 {
		t.Fatalf("expected outside, tmux and unknown restart checks, got %+v", got.Unavailable)
	}
	for _, unavailable := range got.Unavailable {
		if unavailable.Sent != 0 || unavailable.Gate {
			t.Errorf("the %s restart sent an action or opened the gate: %+v", unavailable.Why, unavailable)
		}
		for where, act := range map[string]*button{"phone": unavailable.Phone, "tools": unavailable.Tool, "menu": unavailable.Menu} {
			if unavailable.Why == "outside" {
				if act != nil {
					t.Errorf("%s offers to restart an outside thread: %+v", where, act)
				}
				continue
			}
			want := "the host does not know"
			if unavailable.Why == "tmux" {
				want = "Codex terminal"
			}
			if act == nil || !act.Off || !strings.Contains(act.Note, want) {
				t.Errorf("the %s restart in %s is unexplained or available: %+v", unavailable.Why, where, act)
			}
		}
	}
}

func TestCodexResumeCommandUsesTheThreadsDirectoryAndHome(t *testing.T) {
	cases := []struct {
		name     string
		row      map[string]any
		snapshot map[string]any
		want     string
	}{
		{"no id", map[string]any{"cwd": "/srv/shop"}, nil, ""},
		{"no directory", map[string]any{"sessionId": "thread"}, nil, "codex resume thread"},
		{"personal home", map[string]any{"sessionId": "thread", "cwd": "/srv/shop", "codexHome": "/home/u/.codex"},
			map[string]any{"host": map[string]string{"home": "/home/u"}}, "cd /srv/shop && codex resume thread"},
		{"explicit home without host facts", map[string]any{"sessionId": "thread", "codexHome": "/srv/work/.codex"}, nil,
			"CODEX_HOME=/srv/work/.codex codex resume thread"},
		{"home from contour", map[string]any{"sessionId": "thread", "profile": "work"},
			map[string]any{"profileMap": []any{map[string]string{"profile": "other", "codexHome": "/wrong"},
				map[string]string{"profile": "work", "codexHome": "/srv/codex-work"}}},
			"CODEX_HOME=/srv/codex-work codex resume thread"},
		{"quoted paths", map[string]any{"sessionId": "thread", "cwd": "/srv/owner's project", "codexHome": "/srv/codex $(false)"}, nil,
			`cd '/srv/owner'\''s project' && CODEX_HOME='/srv/codex $(false)' codex resume thread`},
		{"tilde home", map[string]any{"sessionId": "thread", "codexHome": "~/.codex-profiles/work"}, nil,
			`CODEX_HOME="$HOME"/.codex-profiles/work codex resume thread`},
	}
	calls := make([][]any, 0, len(cases))
	for _, c := range cases {
		calls = append(calls, []any{c.row, c.snapshot})
	}
	got := runModuleJS(t, "src/screens/chat/sessiontools.js", "codexResumeOf", calls)
	for i, c := range cases {
		if got[i] != c.want {
			t.Errorf("%s: got %q, expected %q", c.name, got[i], c.want)
		}
	}
}
