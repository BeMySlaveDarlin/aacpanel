package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

func TestClaudeStreamResetKeepsIdentityLinksAndTransfersOwnership(t *testing.T) {
	f := onTheStream(t, false)
	const nextSID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	const parentSID = "12121212-3434-4567-89ab-cdef01234567"
	f.resetSID = nextSID
	f.state.Name = "demo"

	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	place := mcp.Place{ConfigDir: filepath.Join(os.Getenv("HOME"), ".claude"), Dir: "/opt/x"}
	if _, err := role.Keep(role.Dir(), place, "demo", "backend owner", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: place, Name: "demo", SessionID: streamSID, PID: 5001},
		[]checklist.Item{{Text: "finish reset", Status: checklist.Active}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	parentBody, _ := json.Marshal(stream.ProcessParent{Start: "5555", Session: "lead"})
	if err := stream.Keep(stream.ProcessParentPath(5001), parentBody); err != nil {
		t.Fatal(err)
	}
	ownKey, err := processOwnerKey(5001)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(ownKey, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		SessionID:    streamSID,
		Agent:        "claude",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("child-1", stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	r := req(action.SessionReset, "demo")
	r.Conversation = streamSID
	r.Text = action.PanelMessage(action.PanelSessionReset, "Continue from the saved handoff.")
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("stream reset failed: %v", err)
	}
	if !strings.Contains(detail, nextSID) {
		t.Errorf("detail = %q, want %s", detail, nextSID)
	}
	// The report names what the panel said, not the envelope it said it in.
	if !strings.Contains(detail, "opening message: Continue from the saved handoff.") || strings.Contains(detail, "panel-message") {
		t.Errorf("detail = %q, want the words of the opening message without the envelope", detail)
	}
	if ownership == nil || ownership.From != streamSID || ownership.Conversation != nextSID || ownership.Name != "demo" {
		t.Fatalf("ownership = %+v", ownership)
	}
	got := only(t, f)
	if got.Op != stream.OpReset || got.Text != r.Text || got.Force {
		t.Errorf("holder received %+v, want OpReset with intent", got)
	}

	// New socket answers, old socket is gone, and findOneLiveSession sees the new ID via HeldByPID.
	st, err := stream.Ask(context.Background(), nextSID, stream.Request{Op: stream.OpState})
	if err != nil || !st.OK || st.State == nil || st.State.SessionID != nextSID || st.State.Name != "demo" {
		t.Fatalf("new socket state = %+v %v", st, err)
	}
	if _, err := os.Stat(stream.SocketPath(streamSID)); !os.IsNotExist(err) {
		t.Errorf("old socket stayed: %v", err)
	}
	live, err := findOneLiveSession("demo")
	if err != nil || live.SessionID != nextSID {
		t.Fatalf("findOneLiveSession(demo) = (%+v, %v), want sessionId %s", live, err, nextSID)
	}

	// Name, role, checklist, parent, own opening record, and child ownership all survive.
	if gotRole := role.Read(role.Dir(), place, "demo"); gotRole == nil || gotRole.Role != "backend owner" {
		t.Errorf("role lost: %+v", gotRole)
	}
	if gotList := checklist.Read(checklist.Dir(), place, "demo"); gotList == nil || len(gotList.Items) != 1 || gotList.Items[0].Text != "finish reset" {
		t.Errorf("checklist lost: %+v", gotList)
	}
	if gotParent := keptParent(5001, ""); gotParent != "lead" {
		t.Errorf("parent lost: %q", gotParent)
	}
	if rec := stream.OpenedOf(ownKey); rec.SessionID != nextSID || rec.Conversation != parentSID {
		t.Errorf("own opening record = %+v", rec)
	}
	if childOwner := stream.OwnerOf("child-1"); childOwner.Conversation != nextSID || childOwner.Name != "demo" {
		t.Errorf("child owner = %+v", childOwner)
	}
}

func TestClaudeTmuxResetClearsWaitsForNewSessionIDAndTypesIntent(t *testing.T) {
	const oldSID = "11111111-1111-4111-8111-111111111111"
	const newSID = "22222222-2222-4222-8222-222222222222"
	const parentSID = "33333333-3333-4333-8333-333333333333"

	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cwd := t.TempDir()
	procFS(t,
		fakeProc{pid: 5002, comm: "tmux: server", ppid: 1, cwd: cwd, start: "5500", args: []string{"tmux"}},
		fakeProc{pid: 5003, comm: "claude", ppid: 5002, cwd: cwd, start: "5555", args: []string{"claude", "-n", "demo"}},
	)
	sessionsDir := t.TempDir()
	writeSess := func(sid string) {
		sessionFilesIn(t, sessionsDir, fakeSession{pid: 5003, name: "demo", start: "5555", sid: sid, cwd: cwd})
	}
	writeSess(oldSID)
	t.Setenv(sessionsEnv, sessionsDir)

	// Fake tmux script that faithfully reflects pasted text in the Claude composer
	// and clears it on Enter, updating <pid>.json to newSID once /clear is submitted.
	tmuxDir := t.TempDir()
	tmuxLog := filepath.Join(tmuxDir, "argv")
	screenFile := filepath.Join(tmuxDir, "screen")
	if err := os.WriteFile(screenFile, []byte(trayIdleScreen), 0o644); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessionsDir, "5003.json")
	newSessRaw, _ := json.Marshal(map[string]any{
		"pid": 5003, "sessionId": newSID, "cwd": cwd, "name": "demo", "procStart": "5555", "kind": "interactive", "status": "idle",
	})
	newSessFile := filepath.Join(tmuxDir, "new-session.json")
	if err := os.WriteFile(newSessFile, newSessRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	idleFile := filepath.Join(tmuxDir, "idle-screen")
	if err := os.WriteFile(idleFile, []byte(trayIdleScreen), 0o644); err != nil {
		t.Fatal(err)
	}
	tmuxBin := filepath.Join(tmuxDir, "tmux")
	script := `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a" >> ` + `'` + tmuxLog + `'` + `; done
printf -- '--\n' >> ` + `'` + tmuxLog + `'` + `
if [ "$1" = -L ]; then shift 2; fi
case "$1" in
  list-panes) printf '5003 demo:0.0\n' ;;
  capture-pane) cat ` + `'` + screenFile + `'` + ` ;;
  send-keys)
    shift
    while [ $# -gt 0 ]; do
      case "$1" in
        -t) shift 2 ;;
        -l|--) shift ;;
        *) break ;;
      esac
    done
    text="$1"
    case "$text" in
      *"/clear"*)
        printf '● Started.\n\n────────────────────────────────────────\n❯ /clear \n────────────────────────────────────────\n' > ` + `'` + screenFile + `'` + `
        touch ` + `'` + filepath.Join(tmuxDir, "armed") + `'` + `
        ;;
      *"Continue from"*)
        printf '● Started.\n\n────────────────────────────────────────\n❯ Continue from the saved handoff.\n────────────────────────────────────────\n' > ` + `'` + screenFile + `'` + `
        touch ` + `'` + filepath.Join(tmuxDir, "intent") + `'` + `
        ;;
      "$(printf '\r')"|$(printf '\r'))
        if [ -f ` + `'` + filepath.Join(tmuxDir, "armed") + `'` + ` ]; then
          cp ` + `'` + idleFile + `'` + ` ` + `'` + screenFile + `'` + `
          cp ` + `'` + newSessFile + `'` + ` ` + `'` + sessFile + `'` + `
          rm -f ` + `'` + filepath.Join(tmuxDir, "armed") + `'` + `
        elif [ -f ` + `'` + filepath.Join(tmuxDir, "intent") + `'` + ` ]; then
          {
            printf '❯ Continue from the saved handoff.\n'
            cat ` + `'` + idleFile + `'` + `
          } > ` + `'` + screenFile + `'` + `
          rm -f ` + `'` + filepath.Join(tmuxDir, "intent") + `'` + `
        else
          cp ` + `'` + idleFile + `'` + ` ` + `'` + screenFile + `'` + `
        fi
        ;;
    esac
    ;;
esac
exit 0
`
	if err := os.WriteFile(tmuxBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, tmuxBin)

	place := mcp.Place{ConfigDir: filepath.Join(os.Getenv("HOME"), ".claude"), Dir: cwd}
	if _, err := role.Keep(role.Dir(), place, "demo", "tmux worker", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: place, Name: "demo", SessionID: oldSID, PID: 5003},
		[]checklist.Item{{Text: "keep checklist", Status: checklist.Active}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	parentBody, _ := json.Marshal(stream.ProcessParent{Start: "5555", Session: "lead"})
	if err := stream.Keep(stream.ProcessParentPath(5003), parentBody); err != nil {
		t.Fatal(err)
	}
	ownKey, err := processOwnerKey(5003)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(ownKey, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		SessionID:    oldSID,
		Agent:        "claude",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("tmux-child", stream.SessionOwner{Name: "demo", Conversation: oldSID}); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	e.poll = 20 * time.Millisecond
	r := req(action.SessionReset, "demo")
	r.Conversation = oldSID
	r.Text = "Continue from the saved handoff."
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("tmux reset failed: %v", err)
	}
	if !strings.Contains(detail, newSID) {
		t.Errorf("detail = %q, want %s", detail, newSID)
	}
	if strings.Contains(detail, "WARNING:") {
		t.Errorf("detail carried unexpected warning: %q", detail)
	}
	if ownership == nil || ownership.From != oldSID || ownership.Conversation != newSID || ownership.Name != "demo" {
		t.Fatalf("ownership = %+v", ownership)
	}

	rawLog, err := os.ReadFile(tmuxLog)
	if err != nil {
		t.Fatal(err)
	}
	logStr := string(rawLog)
	clearIdx := strings.Index(logStr, "/clear")
	intentIdx := strings.Index(logStr, r.Text)
	if clearIdx < 0 || intentIdx < 0 || intentIdx < clearIdx {
		t.Fatalf("expected /clear before intent in tmux log:\n%s", logStr)
	}
	if gotRole := role.Read(role.Dir(), place, "demo"); gotRole == nil || gotRole.Role != "tmux worker" {
		t.Errorf("role lost: %+v", gotRole)
	}
	if gotList := checklist.Read(checklist.Dir(), place, "demo"); gotList == nil || len(gotList.Items) != 1 {
		t.Errorf("checklist lost: %+v", gotList)
	}
	if gotParent := keptParent(5003, ""); gotParent != "lead" {
		t.Errorf("parent lost: %q", gotParent)
	}
	if rec := stream.OpenedOf(ownKey); rec.SessionID != newSID || rec.Conversation != parentSID {
		t.Errorf("own opening record = %+v", rec)
	}
	if childOwner := stream.OwnerOf("tmux-child"); childOwner.Conversation != newSID {
		t.Errorf("child owner = %+v", childOwner)
	}
}

// A reset the service gave no first message takes the session's saved restart
// message, signed as the reset's, and one the service signed goes as it is.
func TestCodexResetSignsWhatItPicksAndKeepsWhatTheServiceSigned(t *testing.T) {
	signed := action.PanelMessage(action.PanelSessionReset, "Read the handoff")
	for _, tc := range []struct{ name, text, want string }{
		{"picked", "", action.PanelMessage(action.PanelSessionReset, "fallback")},
		{"signed", signed, signed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			_, name, err := open(t, e, p, `{"agent":"codex"}`)
			if err != nil {
				t.Fatal(err)
			}
			old := e.codex.Find(name)[0]
			if err := sessionintent.Keep(sessionintent.Dir(), codexPlace(old), name, sessionintent.Values{sessionintent.Restart: "fallback"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := e.Restart(t.Context(), action.Request{Kind: action.SessionReset, Target: name, Project: p,
				Conversation: old.ID, Agent: action.ResumeCodex, Text: tc.text}); err != nil {
				t.Fatal(err)
			}
			if turns := srv.Calls("turn/start"); len(turns) != 1 || turnText(t, turns[0]) != tc.want {
				t.Fatalf("the fresh thread got %s, want %q", turns, tc.want)
			}
		})
	}
}

func TestCodexResetStartsFreshThreadMovesLinksAndChecklistAndUnloadsOld(t *testing.T) {
	srv, e, p := onCodexContour(t)
	newTmuxStub(t, nil, "")
	p.Parent = "lead"
	_, name, err := open(t, e, p, `{"agent":"codex","codexModel":"gpt-old","codexEffort":"high","codexPermissionMode":"ask","intent":"work"}`)
	if err != nil {
		t.Fatal(err)
	}
	old := e.codex.Find(name)[0]
	if err := old.Link.Rename(t.Context(), old.ID, "cve fix"); err != nil {
		t.Fatal(err)
	}
	owner := stream.SessionOwner{Name: "lead", Conversation: streamSID}
	if err := stream.KeepOwner(old.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := role.Keep(role.Dir(), codexPlace(old), name, "codex worker", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := sessionintent.Keep(sessionintent.Dir(), codexPlace(old), name, sessionintent.Values{sessionintent.Restart: "fallback"}); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{
		Place: codexPlace(old), Name: name, SessionID: old.ID, Codex: true,
	}, []checklist.Item{
		{Text: "write handoff", Status: checklist.Done},
		{Text: "continue work", Status: checklist.Active},
	}, "keep going", time.Now()); err != nil {
		t.Fatal(err)
	}
	childID, err := old.Link.Start(t.Context(), codex.Begin{
		CWD: p.Path, Hold: true, Name: "child", Parent: name,
		Owner: stream.SessionOwner{Name: name, Conversation: old.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := action.Request{
		Kind:         action.SessionReset,
		Target:       name,
		Project:      p,
		Conversation: old.ID,
		Agent:        action.ResumeCodex,
		Text:         "Continue from the handoff “Saved”: read it with handoff_read key=h1.",
	}
	detail, ownership, err := e.Restart(t.Context(), r)
	if err != nil {
		t.Fatalf("codex reset failed: %v", err)
	}
	if !strings.Contains(detail, "old thread was unloaded") {
		t.Errorf("detail = %q", detail)
	}
	turns := srv.Calls("turn/start")
	if len(turns) != 2 || !strings.Contains(string(turns[1]), "handoff_read key=h1") {
		t.Fatalf("first turn of replacement did not carry handoff: %s", turns)
	}
	newID := paramsOf(t, turns[1])["threadId"].(string)
	newName := codex.SessionName(newID)
	if ownership == nil || ownership.From != old.ID || ownership.Conversation != newID || ownership.Name != newName {
		t.Fatalf("ownership = %+v", ownership)
	}
	// Old thread is unloaded right away.
	if srv.Subscribed(old.ID) || heldMark(t, old.ID) {
		t.Error("old thread stayed subscribed or held after reset")
	}
	// New thread keeps same daemon, display name, parent, opener, role, intents, checklist, and child ownership.
	replacement := e.codex.Find(newName)
	if len(replacement) != 1 || replacement[0].Link != old.Link || !heldMark(t, newID) {
		t.Fatalf("replacement not held on same daemon: %+v", replacement)
	}
	settings, err := old.Link.RestartSettings(newID)
	if err != nil || settings.Name != "cve fix" || settings.Parent != "lead" {
		t.Fatalf("replacement settings = %+v, err=%v", settings, err)
	}
	if stream.OwnerOf(newID) != owner {
		t.Errorf("replacement owner = %+v, want %+v", stream.OwnerOf(newID), owner)
	}
	if gotRole := role.Read(role.Dir(), codexPlace(replacement[0]), newName); gotRole == nil || gotRole.Role != "codex worker" {
		t.Errorf("role did not move to %s: %+v", newName, gotRole)
	}
	if gotIntent, err := sessionintent.Read(sessionintent.Dir(), codexPlace(replacement[0]), newName); err != nil || gotIntent[sessionintent.Restart] != "fallback" {
		t.Errorf("sessionintent did not move to %s: %+v %v", newName, gotIntent, err)
	}
	if gotList := checklist.ReadThread(checklist.Dir(), newID); gotList == nil || len(gotList.Items) != 2 || gotList.Items[1].Text != "continue work" {
		t.Errorf("checklist did not move to %s: %+v", newID, gotList)
	}
	if checklist.ReadThread(checklist.Dir(), old.ID) != nil {
		t.Error("old thread checklist stayed behind")
	}
	childSettings, err := old.Link.RestartSettings(childID)
	if err != nil || childSettings.Parent != newName ||
		stream.OwnerOf(childID) != (stream.SessionOwner{Name: newName, Conversation: newID}) {
		t.Errorf("child did not follow reset: %+v owner=%+v err=%v", childSettings, stream.OwnerOf(childID), err)
	}
}

func TestAgyResetSwitchesACPInSameHolderAndTransfersOwnership(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	f.state.Parent = "lead"
	f.writeSummary()

	const parentSID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	place := mcp.Place{ConfigDir: f.home, Dir: f.cwd}
	if _, err := role.Keep(role.Dir(), place, "gem", "gemini reviewer", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: place, Name: "gem", SessionID: testAgySID, PID: f.child},
		[]checklist.Item{{Text: "reset agy", Status: checklist.Active}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "gem",
		SessionID:    testAgySID,
		Agent:        agy.Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("agy-child", stream.SessionOwner{Name: "gem", Conversation: testAgySID}); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	r := req(action.SessionReset, "gem")
	r.Agent = action.ResumeAgy
	r.Conversation = testAgySID
	r.Text = "Continue from the handoff “Saved”: read it with handoff_read key=h2."
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("agy reset failed: %v", err)
	}
	if !strings.Contains(detail, testAgySID2) {
		t.Errorf("detail = %q, want %s", detail, testAgySID2)
	}
	if ownership == nil || ownership.From != testAgySID || ownership.Conversation != testAgySID2 || ownership.Name != "gem" {
		t.Fatalf("ownership = %+v", ownership)
	}
	gotReq := f.lastReq()
	if gotReq.Op != agy.OpReset || gotReq.Text != r.Text {
		t.Fatalf("last holder request = %+v, want OpReset with %q", gotReq, r.Text)
	}

	// New socket answers with same name, parent, PID; old socket is gone.
	st, err := agy.Do(context.Background(), testAgySID2, agy.Request{Op: agy.OpState})
	if err != nil || !st.OK || st.State == nil || st.State.Name != "gem" || st.State.Parent != "lead" || st.State.PID != f.child {
		t.Fatalf("new agy socket state = %+v %v", st, err)
	}
	if _, err := os.Stat(stream.SocketPath(testAgySID)); !os.IsNotExist(err) {
		t.Errorf("old agy socket stayed: %v", err)
	}
	if rec := stream.OpenedOf(testAgySID2); rec.Conversation != parentSID || rec.SessionID != testAgySID2 {
		t.Errorf("agy opening record = %+v", rec)
	}
	if _, err := os.Stat(stream.OpenedPath(testAgySID)); !os.IsNotExist(err) {
		t.Errorf("old agy opening record stayed: %v", err)
	}
	if childOwner := stream.OwnerOf("agy-child"); childOwner.Conversation != testAgySID2 || childOwner.Name != "gem" {
		t.Errorf("child owner = %+v", childOwner)
	}
	if gotRole := role.Read(role.Dir(), place, "gem"); gotRole == nil || gotRole.Role != "gemini reviewer" {
		t.Errorf("role lost: %+v", gotRole)
	}
	if gotList := checklist.Read(checklist.Dir(), place, "gem"); gotList == nil || len(gotList.Items) != 1 {
		t.Errorf("checklist lost: %+v", gotList)
	}
}

func TestAgyTmuxResetIsRefused(t *testing.T) {
	stand := setupAgyTmuxStand(t, "gem-tmux", testAgySID, "")
	e, _ := newTest(t, "")
	r := req(action.SessionReset, "gem-tmux")
	r.Agent = action.ResumeAgy
	r.Conversation = stand.sid
	_, _, err := e.Restart(context.Background(), r)
	if err == nil || !strings.Contains(err.Error(), "move it to the stream") {
		t.Fatalf("agy tmux reset = %v, want stream refusal", err)
	}
}

func TestClaudeStreamResetWarningKeepsOwnershipTransfer(t *testing.T) {
	f := onTheStream(t, false)
	const nextSID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	const parentSID = "12121212-3434-4567-89ab-cdef01234567"
	f.resetSID = nextSID
	f.resetWarn = "the opening message was not sent: broken pipe"
	f.state.Name = "demo"

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ownKey, err := processOwnerKey(5001)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(ownKey, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		SessionID:    streamSID,
		Agent:        "claude",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("child-warn", stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	r := req(action.SessionReset, "demo")
	r.Conversation = streamSID
	r.Text = "Continue after reset"
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("post-switch warning turned into total failure: %v", err)
	}
	if !strings.Contains(detail, "WARNING: the opening message was not sent") {
		t.Errorf("detail = %q, want warning", detail)
	}
	if strings.Contains(detail, "opening message:") {
		t.Errorf("detail falsely claims opening message was sent: %q", detail)
	}
	if ownership == nil || ownership.From != streamSID || ownership.Conversation != nextSID {
		t.Fatalf("ownership = %+v, want transfer to %s", ownership, nextSID)
	}
	if rec := stream.OpenedOf(ownKey); rec.SessionID != nextSID {
		t.Errorf("own opening record did not move: %+v", rec)
	}
	if childOwner := stream.OwnerOf("child-warn"); childOwner.Conversation != nextSID {
		t.Errorf("child owner did not move: %+v", childOwner)
	}
}

func TestCodexResetUnloadFailureIsSuccessWithWarning(t *testing.T) {
	srv, e, p := onCodexContour(t)
	newTmuxStub(t, nil, "")
	p.Parent = "lead"
	_, name, err := open(t, e, p, `{"agent":"codex","codexModel":"gpt-old","codexEffort":"high","codexPermissionMode":"ask","intent":"work"}`)
	if err != nil {
		t.Fatal(err)
	}
	old := e.codex.Find(name)[0]
	if _, err := role.Keep(role.Dir(), codexPlace(old), name, "codex worker", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{
		Place: codexPlace(old), Name: name, SessionID: old.ID, Codex: true,
	}, []checklist.Item{{Text: "keep going", Status: checklist.Active}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("codex-child", stream.SessionOwner{Name: name, Conversation: old.ID}); err != nil {
		t.Fatal(err)
	}

	// Refuse thread/unsubscribe so unloading the old thread fails AFTER the replacement started.
	srv.Refuse("thread/unsubscribe")

	r := action.Request{
		Kind:         action.SessionReset,
		Target:       name,
		Project:      p,
		Conversation: old.ID,
		Agent:        action.ResumeCodex,
		Text:         "Continue from handoff.",
	}
	detail, ownership, err := e.Restart(t.Context(), r)
	if err != nil {
		t.Fatalf("unload failure after replacement started turned into hard error: %v", err)
	}
	if !strings.Contains(detail, "WARNING: old thread") || !strings.Contains(detail, "could not be unloaded") {
		t.Errorf("detail = %q, want unload warning", detail)
	}
	if strings.Contains(detail, "old thread was unloaded") {
		t.Errorf("detail falsely claims old thread was unloaded: %q", detail)
	}
	if ownership == nil || ownership.From != old.ID || ownership.Conversation == "" || ownership.Conversation == old.ID {
		t.Fatalf("ownership = %+v", ownership)
	}
	newID := ownership.Conversation
	newName := ownership.Name
	if len(e.codex.Find(newName)) != 1 {
		t.Fatalf("replacement thread %s is not live", newName)
	}
	if gotRole := role.Read(role.Dir(), codexPlace(e.codex.Find(newName)[0]), newName); gotRole == nil || gotRole.Role != "codex worker" {
		t.Errorf("role lost on unload warning: %+v", gotRole)
	}
	if gotList := checklist.ReadThread(checklist.Dir(), newID); gotList == nil || len(gotList.Items) != 1 {
		t.Errorf("checklist lost on unload warning: %+v", gotList)
	}
	if childOwner := stream.OwnerOf("codex-child"); childOwner.Conversation != newID || childOwner.Name != newName {
		t.Errorf("child owner lost on unload warning: %+v", childOwner)
	}
}

func TestAgyResetWarningKeepsOwnershipTransfer(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	f.resetWarn = "the opening message was not sent: prompt refused"
	f.writeSummary()

	const parentSID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "gem",
		SessionID:    testAgySID,
		Agent:        agy.Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("agy-child-warn", stream.SessionOwner{Name: "gem", Conversation: testAgySID}); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	r := req(action.SessionReset, "gem")
	r.Agent = action.ResumeAgy
	r.Conversation = testAgySID
	r.Text = "Continue after reset"
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("agy post-switch warning turned into total failure: %v", err)
	}
	if !strings.Contains(detail, "WARNING: the opening message was not sent") {
		t.Errorf("detail = %q, want warning", detail)
	}
	if strings.Contains(detail, "opening message:") {
		t.Errorf("detail falsely claims opening message was sent: %q", detail)
	}
	if ownership == nil || ownership.From != testAgySID || ownership.Conversation != testAgySID2 {
		t.Fatalf("ownership = %+v", ownership)
	}
	if rec := stream.OpenedOf(testAgySID2); rec.SessionID != testAgySID2 || rec.Conversation != parentSID {
		t.Errorf("agy opening record did not move: %+v", rec)
	}
	if childOwner := stream.OwnerOf("agy-child-warn"); childOwner.Conversation != testAgySID2 {
		t.Errorf("agy child owner did not move: %+v", childOwner)
	}
}

func TestStreamAndAgyResetRefuseOldHolderProtocol(t *testing.T) {
	t.Run("claude stream protocol 2", func(t *testing.T) {
		f := onTheStream(t, false)
		// Overwrite the holder state file with protocol 2 (pre-OpReset deployed holder).
		sum := stream.Summary{Protocol: 2, Name: "demo", SessionID: streamSID, PID: 5001, Holder: os.Getpid()}
		raw, _ := json.Marshal(sum)
		if err := os.WriteFile(stream.StatePath(streamSID), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		e, _ := newTest(t, "")
		r := req(action.SessionReset, "demo")
		r.Conversation = streamSID
		_, _, err := e.Restart(context.Background(), r)
		if err == nil || !strings.Contains(err.Error(), "older stream holder") {
			t.Fatalf("protocol 2 stream reset = %v, want older stream holder refusal", err)
		}
		if len(f.asked()) != 0 {
			t.Errorf("holder was called despite protocol < ResetSince: %+v", f.asked())
		}
	})

	t.Run("agy protocol 1", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		f.mu.Lock()
		f.state.Protocol = 1
		f.mu.Unlock()
		f.writeSummary()

		e, _ := newTest(t, "")
		r := req(action.SessionReset, "gem")
		r.Agent = action.ResumeAgy
		r.Conversation = testAgySID
		_, _, err := e.Restart(context.Background(), r)
		if err == nil || !strings.Contains(err.Error(), "older Gemini holder") {
			t.Fatalf("protocol 1 agy reset = %v, want older Gemini holder refusal", err)
		}
	})
}

func TestStreamResetPartialPassOwnersFailureStillReturnsOwnershipTransfer(t *testing.T) {
	f := onTheStream(t, false)
	const nextSID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	f.resetSID = nextSID
	f.state.Name = "demo"

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := stream.KeepOwner("child-blocked", stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner("child-ok", stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
		t.Fatal(err)
	}
	// Block renaming child-blocked.json.tmp so PassOwners returns a partial error.
	if err := os.MkdirAll(filepath.Join(stream.OpenedPath("child-blocked")+".tmp", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}

	e, _ := newTest(t, "")
	r := req(action.SessionReset, "demo")
	r.Conversation = streamSID
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("partial PassOwners error failed reset: %v", err)
	}
	if !strings.Contains(detail, "WARNING:") {
		t.Errorf("detail = %q, want WARNING for failed child record", detail)
	}
	if ownership == nil || ownership.From != streamSID || ownership.Conversation != nextSID || ownership.Name != "demo" {
		t.Fatalf("ownership = %+v, want non-nil transfer so doAction still updates DB", ownership)
	}
	if got := stream.OwnerOf("child-ok"); got.Conversation != nextSID {
		t.Errorf("child-ok did not move despite partial error: %+v", got)
	}
}

func TestAllLiveSessionsReadsHolderDirOnce(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cwd := t.TempDir()
	sessionsDir := t.TempDir()
	t.Setenv(sessionsEnv, sessionsDir)

	specs := []struct {
		pid          int
		name         string
		oldID, newID string
	}{
		{6101, "s1", "11111111-1111-4111-8111-111111111101", "aaaaaaaa-1111-4111-8111-111111111101"},
		{6102, "s2", "11111111-1111-4111-8111-111111111102", "aaaaaaaa-1111-4111-8111-111111111102"},
		{6103, "s3", "11111111-1111-4111-8111-111111111103", "aaaaaaaa-1111-4111-8111-111111111103"},
	}
	procs := make([]fakeProc, 0, len(specs))
	files := make([]fakeSession, 0, len(specs))
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, sp := range specs {
		procs = append(procs, fakeProc{pid: sp.pid, comm: "claude", ppid: 1, cwd: cwd, start: "5555", args: []string{"claude", "-p", "--session-id", sp.oldID}})
		files = append(files, fakeSession{pid: sp.pid, name: sp.name, start: "5555", sid: sp.oldID, cwd: cwd})
		raw, _ := json.Marshal(stream.Summary{
			Protocol: stream.Protocol, Name: sp.name, SessionID: sp.newID, PID: sp.pid, Holder: os.Getpid(),
		})
		if err := os.WriteFile(stream.StatePath(sp.newID), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	procFS(t, procs...)
	sessionFilesIn(t, sessionsDir, files...)

	origAll, origSingle := allHeldByPID, heldByPID
	t.Cleanup(func() {
		allHeldByPID = origAll
		heldByPID = origSingle
	})
	var batchCalls, singleCalls int
	allHeldByPID = func() map[int]stream.Summary {
		batchCalls++
		return origAll()
	}
	heldByPID = func(pid int) (stream.Summary, bool) {
		singleCalls++
		return origSingle(pid)
	}

	got, err := allLiveSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(specs) {
		t.Fatalf("allLiveSessions() = %d sessions, want %d", len(got), len(specs))
	}
	byName := map[string]string{}
	for _, s := range got {
		byName[s.Name] = s.SessionID
	}
	for _, sp := range specs {
		if byName[sp.name] != sp.newID {
			t.Errorf("session %s id = %q, want switched holder id %q", sp.name, byName[sp.name], sp.newID)
		}
	}
	if batchCalls != 1 || singleCalls != 0 {
		t.Fatalf("holder dir reads: batchCalls=%d singleCalls=%d, want (1, 0)", batchCalls, singleCalls)
	}
}
