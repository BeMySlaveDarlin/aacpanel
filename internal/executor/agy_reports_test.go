package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/session"
	"aacpanel/internal/stream"
)

// fakeAgyOpenUnit installs a fake systemd-run script that writes the received
// launcher.Spec to specFile and reports a newly started stream agy holder.
func fakeAgyOpenUnit(t *testing.T, dir, sessionName, conversation string) string {
	t.Helper()
	specFile := filepath.Join(t.TempDir(), "agy-spec.json")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := fmt.Sprintf(
		"#!/bin/sh\ncat > %q\nprintf '{\"session\":%q,\"dir\":%q,\"agent\":4201,\"transport\":\"stream\",\"conversation\":%q}\\n'\n",
		specFile, sessionName, dir, conversation,
	)
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)
	return specFile
}

// One Claude stream parent opens a Gemini (agy) helper, sends its task by
// letter, receives automatic turn reports (completed, failed, interrupted,
// deduplicated, and >32 KiB file-backed), answers a blocking question, and
// closes the child while foreign callers are refused.
func TestAnAgyHelperStartsInAutoStreamModeAndReportsEveryTurnToItsOpeningSession(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	parent := onTheStream(t, true)
	home := os.Getenv("HOME")
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	t.Setenv(hostcfg.ProjectRootsEnv, home)
	projDir := filepath.Join(home, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	specFile := fakeAgyOpenUnit(t, projDir, "gem-helper", testAgySID)
	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	wasSweep := agyReportSweep
	agyReportSweep = 20 * time.Millisecond
	t.Cleanup(func() {
		agyReportSweep = wasSweep
		cancel()
		e.WaitAgyReports()
	})

	// Open agy helper from Claude stream parent: map says tmux + map intent,
	// helper must override to stream + auto mode + no opening message.
	_, sessName, err := e.Open(ctx, action.Request{
		ID: "open-helper", Kind: action.SessionOpen, Target: "gem-helper",
		Project: &action.Project{
			Path: projDir, Session: "gem-helper", Contour: "personal",
			Parent: "demo", OpenedBy: streamSID,
			Codex:  &action.CodexLaunch{Model: "gemini-4-neon-low", Effort: "low"},
			Launch: json.RawMessage(`{"agent":"agy","agyTransport":"tmux","intent":"map task"}`),
		},
	})
	if err != nil || sessName != "gem-helper" {
		t.Fatalf("open agy helper = %q, %v", sessName, err)
	}
	rawSpec, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatal(err)
	}
	var spec launcher.Spec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Agy == nil || spec.Agy.Mode != agy.ModeAuto || spec.Agy.Model != "gemini-4-neon-low" ||
		spec.Agy.Effort != "low" || spec.Agy.Intent != "" || spec.IntentKey != "" || spec.Parent != "demo" {
		t.Fatalf("helper spec = %+v (agy=%+v)", spec, spec.Agy)
	}
	rec := stream.OpenedOf(testAgySID)
	if rec.Conversation != streamSID || rec.Agent != agy.Agent || rec.Session != "gem-helper" {
		t.Fatalf("opening record = %+v", rec)
	}

	// Bring up the fake agy holder for the opened conversation and start the report watcher.
	helper := addFakeAgyHolder(t, procDir(), filepath.Join(home, ".gemini"), projDir, testAgySID, "gem-helper", 4201)
	e.StartAgyReports(ctx)

	// Parent sends task by letter: framed as parent's task, not a stranger's request.
	if _, err := e.Execute(ctx, action.Request{
		ID: "task-1", Kind: action.SessionLetter, Target: "gem-helper", From: streamSID, Text: "audit the parser",
	}); err != nil {
		t.Fatalf("parent letter to agy helper: %v", err)
	}
	taskReq := helper.lastReq()
	if taskReq.Op != agy.OpLetter ||
		!strings.Contains(taskReq.Text, "Your parent session demo, which opened you") ||
		!strings.Contains(taskReq.Text, "audit the parser") ||
		!strings.Contains(taskReq.Text, "stay open for follow-ups") ||
		!strings.Contains(taskReq.Text, "do not send a duplicate report") ||
		strings.Contains(taskReq.Text, "weigh it as a request") {
		t.Fatalf("parent task framing = %+v", taskReq)
	}

	// Deliver completed, failed, interrupted, and >32 KiB turn reports through the real spool + wake socket.
	long := strings.Repeat("a complete Gemini report with Unicode: λ\n", 2500)
	owner := stream.SessionOwner{Name: "demo", Conversation: streamSID}
	cases := []struct{ status, failure, text string }{
		{"completed", "", "the final answer"},
		{"failed", "quota exhausted", "partial findings"},
		{"interrupted", "", "stopped here"},
		{"completed", "", long},
	}
	for i, c := range cases {
		turn := fmt.Sprintf("turn-%d", i+1)
		rep := agy.TurnReport{
			Session: testAgySID, Name: "gem-helper", Owner: owner,
			Turn: turn, Status: c.status, Error: c.failure, Text: c.text,
		}
		if err := agy.SubmitReport(rep); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "report "+turn, func() bool { return len(parent.asked()) >= i+1 })
		got := parent.asked()[i]
		if got.Op != stream.OpLetter || !strings.Contains(got.Text, "Gemini helper gem-helper") ||
			!strings.Contains(got.Text, c.status) || !strings.Contains(got.Text, c.failure) {
			t.Fatalf("report %d = %+v", i, got)
		}
		if i < 3 {
			if !strings.Contains(got.Text, c.text) {
				t.Fatalf("report %d missing text %q: %s", i, c.text, got.Text)
			}
		} else {
			prefix := "Read the full report at "
			_, tail, ok := strings.Cut(got.Text, prefix)
			path, _, _ := strings.Cut(tail, "\n")
			body, err := os.ReadFile(path)
			if !ok || err != nil || !strings.HasSuffix(string(body), long) {
				t.Fatalf("large report was not delivered by file: %s (%v)", got.Text, err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0o600 || len(got.Text) >= reportInlineMax {
				t.Fatalf("large report file mode=%v letterLen=%d", info.Mode().Perm(), len(got.Text))
			}
		}
	}
	if len(parent.asked()) != 4 {
		t.Fatalf("expected 4 helper letters, got %d", len(parent.asked()))
	}

	// Owner can answer the helper's ask_question; a live foreign caller is refused by checkChild.
	foreignSID := "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	addFakeAgyHolder(t, procDir(), filepath.Join(home, ".gemini"), projDir, foreignSID, "gem-stranger", 4209)
	helper.mu.Lock()
	helper.state.Ask = &agy.Ask{
		SessionID: testAgySID, ToolUseID: "ask-1",
		Questions: []agy.AskQuestion{{ID: "q1", Text: "Proceed?", Options: []agy.AskOption{{Label: "Yes"}, {Label: "No"}}}},
	}
	helper.mu.Unlock()
	ans := &action.Answer{AskID: "ask-1", Picks: [][]int{{1}}}
	if _, err := e.Execute(ctx, action.Request{
		ID: "ans-foreign", Kind: action.SessionAnswer, Target: "gem-helper", Caller: foreignSID, Answer: ans,
	}); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("foreign caller answered helper question: %v", err)
	}
	if _, err := e.Execute(ctx, action.Request{
		ID: "ans-owner", Kind: action.SessionAnswer, Target: "gem-helper", Caller: streamSID, Answer: ans,
	}); err != nil {
		t.Fatalf("owner failed to answer helper question: %v", err)
	}
	if got := helper.lastReq(); got.Op != agy.OpAnswer || got.ToolUseID != "ask-1" {
		t.Fatalf("helper answer op = %+v", got)
	}

	// Foreign caller cannot close the helper; owner closes it cleanly.
	if _, err := e.Execute(ctx, action.Request{
		ID: "close-foreign", Kind: action.SessionClose, Target: "gem-helper", Caller: foreignSID,
	}); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("foreign caller closed agy helper: %v", err)
	}
	if _, ok := agy.ByConversation(testAgySID); !ok {
		t.Fatal("refused foreign close killed the helper")
	}
	if _, err := e.Execute(ctx, action.Request{
		ID: "close-owner", Kind: action.SessionClose, Target: "gem-helper", Caller: streamSID,
	}); err != nil {
		t.Fatalf("owner close of agy helper: %v", err)
	}
	if got := helper.lastReq(); got.Op != agy.OpClose || got.AfterTurn {
		t.Fatalf("owner close sent %+v, want immediate OpClose", got)
	}
}

func TestAVisualParentGrantsNoAgyReportOrChildClose(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	parent := onTheStream(t, false)
	home := os.Getenv("HOME")
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	t.Setenv(hostcfg.ProjectRootsEnv, home)
	projDir := filepath.Join(home, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeAgyOpenUnit(t, projDir, "gem-grouped", testAgySID)

	e := New(nil, "")
	if _, _, err := e.Open(t.Context(), action.Request{
		ID: "open-grouped", Kind: action.SessionOpen, Target: "gem-grouped",
		Project: &action.Project{
			Path: projDir, Session: "gem-grouped", Contour: "personal",
			Parent: "demo", // visual parent only, no OpenedBy
			Launch: json.RawMessage(`{"agent":"agy"}`),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := stream.OwnerOf(testAgySID); got.Conversation != "" {
		t.Fatalf("visual parent recorded an owner: %+v", got)
	}
	addFakeAgyHolder(t, procDir(), filepath.Join(home, ".gemini"), projDir, testAgySID, "gem-grouped", 4201)

	if _, err := e.Execute(t.Context(), action.Request{
		ID: "close-visual", Kind: action.SessionClose, Target: "gem-grouped", Caller: streamSID,
	}); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("visual parent closed non-helper agy: %v", err)
	}
	if err := e.reportAgyTurn(t.Context(), agy.TurnReport{
		Session: testAgySID, Name: "gem-grouped", Turn: "t1", Status: "completed", Text: "not yours",
	}); err != nil {
		t.Fatal(err)
	}
	if len(parent.asked()) != 0 {
		t.Fatalf("visual parent received a report: %+v", parent.asked())
	}
}

func TestAnAgyHelperDeliversReportsToAgyAndCodexParents(t *testing.T) {
	// 1. Live agy parent receives its Gemini helper's report and can close it.
	parentAgy := startFakeAgyHolder(t, testAgySID2, "gem-parent")
	childAgy := addFakeAgyHolder(t, parentAgy.proc, parentAgy.home, parentAgy.cwd, testAgySID, "gem-child", 4202)
	strangerSID := "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	addFakeAgyHolder(t, parentAgy.proc, parentAgy.home, parentAgy.cwd, strangerSID, "gem-stranger", 4208)
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "gem-parent", Conversation: testAgySID2},
		Session:      "gem-child", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}
	e := New(nil, "")
	if err := e.reportAgyTurn(t.Context(), agy.TurnReport{
		Session: testAgySID, Name: "gem-child",
		Owner: stream.SessionOwner{Name: "gem-parent", Conversation: testAgySID2},
		Turn:  "t1", Status: "completed", Text: "done for agy parent",
	}); err != nil {
		t.Fatalf("report to agy parent: %v", err)
	}
	got := parentAgy.lastReq()
	if got.Op != agy.OpLetter || !strings.Contains(got.Text, "A turn report from your Gemini helper, opened by you.") ||
		!strings.Contains(got.Text, "done for agy parent") {
		t.Fatalf("agy parent received %+v", got)
	}
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "cl-foreign", Kind: action.SessionClose, Target: "gem-child", Caller: strangerSID,
	}); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("foreign caller closed agy child: %v", err)
	}
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "cl-parent", Kind: action.SessionClose, Target: "gem-child", Caller: testAgySID2,
	}); err != nil {
		t.Fatalf("agy parent close of agy child: %v", err)
	}
	if childAgy.lastReq().Op != agy.OpClose {
		t.Fatalf("agy child did not receive OpClose")
	}

	// 2. Live Codex parent receives its Gemini helper's report via turn/start.
	srv, ce, p := onCodexContour(t)
	_, codexParent, err := open(t, ce, p, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	codexID := ce.codex.Find(codexParent)[0].ID
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: codexParent, Conversation: codexID},
		Session:      "gem-for-codex", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ce.reportAgyTurn(t.Context(), agy.TurnReport{
		Session: testAgySID, Name: "gem-for-codex",
		Owner: stream.SessionOwner{Name: codexParent, Conversation: codexID},
		Turn:  "t2", Status: "completed", Text: "done for codex parent",
	}); err != nil {
		t.Fatalf("report to codex parent: %v", err)
	}
	if len(srv.Calls("turn/start")) != 1 {
		t.Fatalf("expected 1 turn/start on codex parent, got %d", len(srv.Calls("turn/start")))
	}
	turn := paramsOf(t, srv.Calls("turn/start")[0])
	raw, _ := json.Marshal(turn["input"])
	if turn["threadId"] != codexID ||
		!strings.Contains(string(raw), "A turn report from your Gemini helper, opened by you.") ||
		!strings.Contains(string(raw), "done for codex parent") {
		t.Fatalf("codex parent received %v", turn)
	}
}

func TestAnAgyReportDoesNotReachATmuxOrGoneParent(t *testing.T) {
	panel := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(panel.Close)
	t.Setenv(session.PanelEnv, panel.URL)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	procFS(t, fakeProc{pid: 5002, comm: "claude", ppid: 1, cwd: "/opt/x", start: "5556", args: []string{"claude"}})
	sessionFiles(t, fakeSession{pid: 5002, name: "console", start: "5556", sid: senderSID})
	e := New(nil, "")
	r := agy.TurnReport{
		Session: testAgySID, Name: "gem-helper", Turn: "t1", Status: "completed", Text: "done",
		Owner: stream.SessionOwner{Name: "console", Conversation: senderSID},
	}
	if err := e.reportAgyTurn(t.Context(), r); err == nil || !strings.Contains(err.Error(), "tmux") {
		t.Fatalf("tmux parent received an agy report: %v", err)
	}
	procFS(t)
	if err := e.reportAgyTurn(t.Context(), r); err == nil {
		t.Fatal("gone parent received an agy report")
	}
}

func TestAnAgyReportForASleepingOrFrozenParentUsesThePanelsLetterPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	procFS(t)
	sessionFiles(t)

	type panelReq struct {
		Kind, Target string
		Params       struct {
			Text   string
			Report action.HelperReport
		}
	}
	var got []panelReq
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req panelReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		got = append(got, req)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"logged":true}`))
	}))
	t.Cleanup(panel.Close)
	t.Setenv(session.PanelEnv, panel.URL)

	// 1. Absent sleeping parent routes through panel's session.letter with HelperReport.
	r := agy.TurnReport{
		Session: testAgySID, Name: "gem-helper", Turn: "turn-sleep", Status: "completed",
		Text:  "The complete Gemini answer",
		Owner: stream.SessionOwner{Name: "parent", Conversation: streamSID},
	}
	if err := New(nil, "").reportAgyTurn(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != "session.letter" || got[0].Target != "" ||
		got[0].Params.Report.Thread != testAgySID || got[0].Params.Report.Parent != streamSID ||
		!strings.Contains(got[0].Params.Text, "The complete Gemini answer") {
		t.Fatalf("absent parent report = %+v", got)
	}

	// 2. Frozen cgroup agy parent is treated as sleeping (not live) and wakes via panel.
	frozenParent := startFakeAgyHolder(t, testAgySID2, "gem-sleeping")
	t.Setenv(session.PanelEnv, panel.URL)
	root := t.TempDir()
	beforeRoot := cgroupRoot
	cgroupRoot = root
	t.Cleanup(func() { cgroupRoot = beforeRoot })
	group := "/user.slice/user-1001.slice/user@1001.service/aacp.slice/" + AgentsSlice + "/run-agy.service"
	cgDir := filepath.Join(root, group)
	if err := os.MkdirAll(cgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frozenParent.proc, strconv.Itoa(frozenParent.holder), "cgroup"), []byte("0::"+group+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgDir, "cgroup.events"), []byte("populated 1\nfrozen 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rFrozen := agy.TurnReport{
		Session: testAgySID, Name: "gem-helper", Turn: "turn-frozen", Status: "completed",
		Text:  "Wake frozen parent",
		Owner: stream.SessionOwner{Name: "gem-sleeping", Conversation: testAgySID2},
	}
	if err := New(nil, "").reportAgyTurn(t.Context(), rFrozen); err != nil {
		t.Fatalf("report for frozen agy parent: %v", err)
	}
	if len(got) != 2 || got[1].Params.Report.Parent != testAgySID2 || !strings.Contains(got[1].Params.Text, "Wake frozen parent") {
		t.Fatalf("frozen agy parent did not route to panel wake: %+v", got)
	}

	// 3. When the panel delivers the report after waking the parent, helperReportLetter
	// checks the persistent opening proof, uses the renamed helper's Gemini identity,
	// and refuses mismatched parents.
	wokenClaude := onTheStream(t, true)
	helper := addFakeAgyHolder(t, procDir(), t.TempDir(), t.TempDir(), testAgySID, "gem-old", 4203)
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "demo", Conversation: streamSID},
		Session:      "gem-old", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}
	e := New(nil, "")
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "ren", Kind: action.SessionRename, Target: "gem-old", Rename: "gem-new",
	}); err != nil {
		t.Fatalf("rename agy helper: %v", err)
	}
	if rec := stream.OpenedOf(testAgySID); rec.Session != "gem-new" {
		t.Fatalf("rename did not sync OpenedSession.Session: %+v", rec)
	}
	// Remove the live helper so helperReportLetter must read the synced OpenedSession.Session.
	_ = helper.ln.Close()
	_ = os.Remove(stream.StatePath(testAgySID))

	req := action.Request{
		ID: "rep-ok", Kind: action.SessionLetter, Target: "demo", Conversation: streamSID,
		Text:   "The woken parent's report",
		Report: &action.HelperReport{Thread: testAgySID, Parent: streamSID},
	}
	if _, err := e.Execute(t.Context(), req); err != nil {
		t.Fatalf("helperReportLetter to woken claude: %v", err)
	}
	if delivered := only(t, wokenClaude); delivered.Op != stream.OpLetter ||
		!strings.Contains(delivered.Text, `from-name="gem-new"`) ||
		!strings.Contains(delivered.Text, "The woken parent's report") {
		t.Fatalf("woken claude received %+v", delivered)
	}
	// Mismatched parent conversation is refused.
	req.Report = &action.HelperReport{Thread: testAgySID, Parent: senderSID}
	req.Conversation = senderSID
	if _, err := e.Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "opening") {
		t.Fatalf("mismatched parent received report: %v", err)
	}
}

func TestPassOwnersTransfersAgyChildrenAcrossRestarts(t *testing.T) {
	// 1. Codex parent fresh restart moves visual parent (OpParent) and transfers
	// ownership of its live agy child to the new Codex thread.
	srv, ce, p := onCodexContour(t)
	rt, err := os.MkdirTemp("/tmp", "agycodex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)

	_, oldName, err := open(t, ce, p, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	oldID := ce.codex.Find(oldName)[0].ID
	child := addFakeAgyHolder(t, proc, t.TempDir(), p.Path, testAgySID, "gem-child", 4204)
	child.mu.Lock()
	child.state.Parent = oldName
	child.mu.Unlock()
	child.writeSummary()
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: oldName, Conversation: oldID},
		Session:      "gem-child", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}

	p.Launch = json.RawMessage(`{"agent":"codex"}`)
	_, transfer, err := ce.Restart(t.Context(), action.Request{
		ID: "codex-rs", Kind: action.SessionRestart, Target: oldName, Project: p,
		Agent: action.ResumeCodex, Conversation: oldID, Clean: true,
	})
	if err != nil || transfer == nil || transfer.From != oldID || transfer.Conversation == oldID {
		t.Fatalf("codex restart transfer = %+v, err=%v", transfer, err)
	}
	newID := transfer.Conversation
	newName := transfer.Name
	if child.state.Parent != newName {
		t.Fatalf("codex restart did not move agy child visual parent: got %q, want %q", child.state.Parent, newName)
	}
	if got := stream.OwnerOf(testAgySID); got.Conversation != newID {
		t.Fatalf("codex restart did not transfer agy child owner: %+v, want %s", got, newID)
	}
	// Even if a spooled report still carries the old owner, reportAgyTurn re-reads
	// stream.OwnerOf and delivers to the new Codex parent.
	if err := ce.reportAgyTurn(t.Context(), agy.TurnReport{
		Session: testAgySID, Name: "gem-child",
		Owner: stream.SessionOwner{Name: oldName, Conversation: oldID},
		Turn:  "after-restart", Status: "completed", Text: "reached new codex parent",
	}); err != nil {
		t.Fatalf("report after codex restart: %v", err)
	}
	var landedOnNew bool
	for _, call := range srv.Calls("turn/start") {
		turn := paramsOf(t, call)
		raw, _ := json.Marshal(turn["input"])
		if turn["threadId"] == newID && strings.Contains(string(raw), "reached new codex parent") {
			landedOnNew = true
		}
	}
	if !landedOnNew {
		t.Fatalf("report did not land on new codex parent %s", newID)
	}
	// The old thread may already be gone from the daemon's list when the close
	// is asked: then the caller is refused as not live before ownership is
	// read. Either refusal keeps the child; the transfer itself is held by
	// OwnerOf above and by the new parent's close below.
	if _, err := ce.Execute(t.Context(), action.Request{
		ID: "cl-old", Kind: action.SessionClose, Target: "gem-child", Caller: oldID,
	}); err == nil || !(strings.Contains(err.Error(), "not opened") || strings.Contains(err.Error(), "is not live")) {
		t.Fatalf("old codex parent closed transferred child: %v", err)
	}
	if _, err := ce.Execute(t.Context(), action.Request{
		ID: "cl-new", Kind: action.SessionClose, Target: "gem-child", Caller: newID,
	}); err != nil {
		t.Fatalf("new codex parent failed to close transferred child: %v", err)
	}

	// 2. agy helper fresh restart preserves its opening parent on the new conversation id.
	helper := startFakeAgyHolder(t, testAgySID, "gem-helper")
	t.Setenv(hostcfg.ProjectRootsEnv, helper.cwd)
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: streamSID},
		Session:      "gem-helper", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}
	fakeAgyOpenUnit(t, helper.cwd, "gem-helper", testAgySID2)
	ae := New(nil, "")
	ae.poll = 5 * time.Millisecond
	if _, _, err := ae.Restart(t.Context(), action.Request{
		ID: "agy-helper-rs", Kind: action.SessionRestart, Target: "gem-helper",
		Agent: action.ResumeAgy, Conversation: testAgySID,
	}); err != nil {
		t.Fatalf("agy helper restart: %v", err)
	}
	if got := stream.OpenedOf(testAgySID2); got.Conversation != streamSID || got.Agent != agy.Agent {
		t.Fatalf("agy helper restart lost opening parent: %+v", got)
	}
}

// fakeExecACP plays a minimal JSON-RPC 2.0 ACP server for real agy.Run holder
// tests inside package executor.
func fakeExecACP() int {
	send := func(obj any) {
		raw, _ := json.Marshal(obj)
		fmt.Println(string(raw))
	}
	sessionResult := func(sid string) map[string]any {
		return map[string]any{
			"sessionId": sid,
			"models": map[string]any{
				"currentModelId": "gemini-4-neon-low",
				"availableModels": []map[string]any{
					{"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
				},
			},
			"modes": map[string]any{
				"currentModeId": "auto",
				"availableModes": []map[string]any{
					{"id": "auto", "name": "Auto"},
				},
			},
		}
	}
	appendTranscript := func(sid string, lines ...string) {
		home := os.Getenv("EXEC_FAKE_HOME")
		if home == "" || len(lines) == 0 {
			return
		}
		tp := agy.TranscriptPath(home, sid)
		_ = os.MkdirAll(filepath.Dir(tp), 0o700)
		f, err := os.OpenFile(tp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(strings.Join(lines, "\n") + "\n")
		_ = f.Close()
	}
	appendPromptLog := func(text string) {
		logPath := os.Getenv("EXEC_FAKE_PROMPT_LOG")
		if logPath == "" {
			return
		}
		raw, _ := json.Marshal(text)
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		_, _ = f.Write(append(raw, '\n'))
		_ = f.Close()
	}
	retryErrs := 0
	r := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) == nil && msg.Method != "" {
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0", "id": msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentInfo":       map[string]any{"name": "Antigravity ACP Server", "version": "1.5.25"},
						},
					})
				case "session/new":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": sessionResult(testAgySID)})
				case "session/resume":
					var p struct {
						SessionID string `json:"sessionId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": sessionResult(p.SessionID)})
				case "session/set_config_option":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"configOptions": []any{}}})
				case "session/prompt":
					var p struct {
						SessionID string             `json:"sessionId"`
						Prompt    []agy.ContentBlock `json:"prompt"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					text := ""
					if len(p.Prompt) > 0 {
						text = p.Prompt[0].Text
					}
					appendPromptLog(text)
					reply := "reply: " + text
					switch {
					case text == "model-error-end-turn":
						appendTranscript(p.SessionID,
							`{"type":"USER_INPUT","status":"DONE","content":"run task"}`,
							`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"run_command","args":{"CommandLine":"git commit -m \"step done\""}}]}`,
							`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0."}`,
							`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument.","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{"items":[]}}}]}`,
						)
						reply = "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n"
					case action.IsPanelMessage(text) && strings.Contains(text, `from="`+action.PanelModelRetry+`"`):
						if os.Getenv("EXEC_FAKE_RETRY_MODE") == "error" && retryErrs < 3 {
							retryErrs++
							appendTranscript(p.SessionID,
								`{"type":"USER_INPUT","status":"DONE","content":"retry"}`,
								`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument.","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{"items":[]}}}]}`,
							)
							reply = "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n"
						} else {
							appendTranscript(p.SessionID,
								`{"type":"USER_INPUT","status":"DONE","content":"retry"}`,
								`{"type":"PLANNER_RESPONSE","status":"DONE","content":"recovered after retry"}`,
							)
							reply = "recovered after retry"
						}
					case strings.HasPrefix(text, "large-"):
						reply = strings.Repeat(text+" Unicode λ\n", 2500)
					}
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": reply},
							},
						},
					})
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				case "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					return 0
				}
			}
		}
		if err != nil {
			return 0
		}
	}
}

func startRealAgyHolder(t *testing.T, dir, home, sid string, resumed bool) (context.CancelFunc, <-chan error) {
	return startRealAgyHolderEnv(t, dir, home, sid, resumed)
}

func startRealAgyHolderEnv(t *testing.T, dir, home, sid string, resumed bool, extraEnv ...string) (context.CancelFunc, <-chan error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(t.TempDir(), "ready.json")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	env := append(os.Environ(), "EXEC_FAKE_ACP=1", "EXEC_FAKE_HOME="+home)
	env = append(env, extraEnv...)
	go func() {
		done <- agy.Run(ctx, agy.Spec{
			Name:      "gem-helper",
			Dir:       dir,
			Home:      home,
			Contour:   "personal",
			SessionID: sid,
			Resumed:   resumed,
			Argv:      []string{self},
			Env:       env,
			ReadyPath: readyPath,
		})
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(readyPath); err == nil && len(raw) > 0 {
			var r agy.Ready
			if json.Unmarshal(raw, &r) == nil {
				if r.Error != "" {
					t.Fatalf("real agy holder failed to start: %s", r.Error)
				}
				if r.SessionID != testAgySID {
					t.Fatalf("real agy holder started with sid %q, want %q", r.SessionID, testAgySID)
				}
				return cancel, done
			}
		}
		select {
		case err := <-done:
			t.Fatalf("real agy holder exited before ready: %v", err)
		case <-time.After(15 * time.Millisecond):
		}
	}
	t.Fatal("timed out waiting for real agy holder ready file")
	return cancel, done
}

func extractReportTurnID(t *testing.T, letter string) string {
	t.Helper()
	_, tail, ok := strings.Cut(letter, "ended turn ")
	if !ok {
		t.Fatalf("letter missing turn id: %s", letter)
	}
	id, _, ok := strings.Cut(tail, ":")
	if !ok || id == "" {
		t.Fatalf("letter malformed turn id: %s", letter)
	}
	return id
}

func extractReportPath(t *testing.T, letter string) string {
	t.Helper()
	_, tail, ok := strings.Cut(letter, "Read the full report at ")
	if !ok {
		t.Fatalf("letter missing report path: %s", letter)
	}
	path, _, _ := strings.Cut(tail, "\n")
	if path == "" {
		t.Fatalf("empty report path in letter: %s", letter)
	}
	return path
}

// Two real agy.Run holder processes for the same SessionID (initial start and
// resumed start) deliver their first turns and >32 KiB reports through the real
// spool and Unix wake socket into one running executor without colliding on
// turn IDs or overwriting each other's saved report files.
func TestAResumedAgyHelperDeliversReportsAcrossHolderRuns(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	parent := onTheStream(t, true)
	dir := t.TempDir()
	home := t.TempDir()

	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "demo", Conversation: streamSID},
		Session:      "gem-helper", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}

	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	wasSweep := agyReportSweep
	agyReportSweep = 20 * time.Millisecond
	t.Cleanup(func() {
		agyReportSweep = wasSweep
		cancel()
		e.WaitAgyReports()
	})
	e.StartAgyReports(ctx)

	// Run 1: fresh holder process for testAgySID.
	_, done1 := startRealAgyHolder(t, dir, home, "", false)
	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "first-holder-task"}); err != nil || !rep.OK {
		t.Fatalf("run 1 letter: %+v %v", rep, err)
	}
	waitFor(t, "run 1 inline report", func() bool { return len(parent.asked()) >= 1 })
	letter1 := parent.asked()[0].Text
	if !strings.Contains(letter1, "reply: first-holder-task") {
		t.Fatalf("run 1 letter = %s", letter1)
	}
	turnID1 := extractReportTurnID(t, letter1)

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "large-run-1"}); err != nil || !rep.OK {
		t.Fatalf("run 1 large letter: %+v %v", rep, err)
	}
	waitFor(t, "run 1 large report", func() bool { return len(parent.asked()) >= 2 })
	path1 := extractReportPath(t, parent.asked()[1].Text)

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpClose}); err != nil || !rep.OK {
		t.Fatalf("run 1 close: %+v %v", rep, err)
	}
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("run 1 holder exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run 1 holder did not exit")
	}

	// Run 2: resumed holder process for the SAME SessionID on the SAME executor.
	_, done2 := startRealAgyHolder(t, dir, home, testAgySID, true)
	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "resumed-holder-task"}); err != nil || !rep.OK {
		t.Fatalf("run 2 letter: %+v %v", rep, err)
	}
	waitFor(t, "run 2 inline report", func() bool { return len(parent.asked()) >= 3 })
	letter2 := parent.asked()[2].Text
	if !strings.Contains(letter2, "reply: resumed-holder-task") {
		t.Fatalf("run 2 letter = %s", letter2)
	}
	turnID2 := extractReportTurnID(t, letter2)

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "large-run-2"}); err != nil || !rep.OK {
		t.Fatalf("run 2 large letter: %+v %v", rep, err)
	}
	waitFor(t, "run 2 large report", func() bool { return len(parent.asked()) >= 4 })
	path2 := extractReportPath(t, parent.asked()[3].Text)

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpClose}); err != nil || !rep.OK {
		t.Fatalf("run 2 close: %+v %v", rep, err)
	}
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("run 2 holder exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run 2 holder did not exit")
	}

	if turnID1 == turnID2 {
		t.Fatalf("resumed holder reused turn id %q across holder processes", turnID1)
	}
	if path1 == path2 {
		t.Fatalf("resumed holder reused large report path %q across holder processes", path1)
	}
	body1, err := os.ReadFile(path1)
	if err != nil || !strings.Contains(string(body1), "large-run-1") || strings.Contains(string(body1), "large-run-2") {
		t.Fatalf("run 1 large report file was lost or overwritten: err=%v len=%d", err, len(body1))
	}
	body2, err := os.ReadFile(path2)
	if err != nil || !strings.Contains(string(body2), "large-run-2") {
		t.Fatalf("run 2 large report file invalid: err=%v len=%d", err, len(body2))
	}
	if len(parent.asked()) != 4 {
		t.Fatalf("expected 4 delivered reports across both holder runs, got %d", len(parent.asked()))
	}
}

func readExecPromptLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read prompt log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var text string
		if err := json.Unmarshal([]byte(line), &text); err != nil {
			t.Fatalf("decode prompt log line %q: %v", line, err)
		}
		out = append(out, text)
	}
	return out
}

func TestAgyFailedTurnReportShowsErrorAndLastStep(t *testing.T) {
	body, err := agyReportBody(agy.TurnReport{
		Session:  testAgySID,
		Name:     "gem-helper",
		Turn:     "turn-err",
		Status:   "failed",
		Retried:  true,
		Error:    "transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument.",
		LastStep: `run_command: git commit -m "step done"`,
	})
	if err != nil {
		t.Fatalf("agyReportBody error = %v", err)
	}
	if !strings.Contains(body, "ended turn turn-err: failed.") || strings.Contains(body, ": completed") {
		t.Fatalf("unexpected report status header: %s", body)
	}
	if !strings.Contains(body, "The model interrupted the turn; the panel retried once.") ||
		!strings.Contains(body, "Last completed step: run_command: git commit -m \"step done\"") ||
		!strings.Contains(body, "InvalidArgument") ||
		!strings.Contains(body, "The turn has no agent message.") {
		t.Fatalf("unexpected failed report body: %s", body)
	}

	okBody, err := agyReportBody(agy.TurnReport{
		Session: testAgySID,
		Name:    "gem-helper",
		Turn:    "turn-ok",
		Status:  "completed",
		Retried: true,
		Text:    "recovered after retry",
	})
	if err != nil {
		t.Fatalf("agyReportBody completed error = %v", err)
	}
	if !strings.Contains(okBody, "ended turn turn-ok: completed.\nThe model interrupted the turn; the panel retried once.\n\nrecovered after retry") {
		t.Fatalf("unexpected retried completed body: %s", okBody)
	}

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	parent := onTheStream(t, true)
	dir := t.TempDir()
	home := t.TempDir()
	promptLog := filepath.Join(t.TempDir(), "prompts.jsonl")

	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "demo", Conversation: streamSID},
		Session:      "gem-helper", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}

	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	wasSweep := agyReportSweep
	agyReportSweep = 20 * time.Millisecond
	t.Cleanup(func() {
		agyReportSweep = wasSweep
		cancel()
		e.WaitAgyReports()
	})
	e.StartAgyReports(ctx)

	_, done := startRealAgyHolderEnv(t, dir, home, "", false,
		"EXEC_FAKE_RETRY_MODE=error",
		"EXEC_FAKE_PROMPT_LOG="+promptLog,
	)
	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "model-error-end-turn"}); err != nil || !rep.OK {
		t.Fatalf("letter model-error-end-turn: %+v %v", rep, err)
	}
	waitFor(t, "failed model error report", func() bool { return len(parent.asked()) >= 1 })
	if len(parent.asked()) != 1 {
		t.Fatalf("parent received %d reports, want 1 final report (%+v)", len(parent.asked()), parent.asked())
	}
	prompts := readExecPromptLog(t, promptLog)
	if len(prompts) != 2 {
		t.Fatalf("prompts sent = %d, want exactly 2 (initial + 1 retry): %+v", len(prompts), prompts)
	}
	letter := parent.asked()[0].Text
	if !strings.Contains(letter, ": failed.") || strings.Contains(letter, ": completed") {
		t.Fatalf("parent received non-failed status for model error: %s", letter)
	}
	if !strings.Contains(letter, "The model interrupted the turn; the panel retried once.") ||
		!strings.Contains(letter, "InvalidArgument") ||
		!strings.Contains(letter, `Last completed step: run_command: git commit -m "step done"`) ||
		strings.Contains(letter, "checklist") ||
		!strings.Contains(letter, "The turn has no agent message.") {
		t.Fatalf("failed turn letter missing error/retry/last-step or leaked unexecuted call: %s", letter)
	}

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpClose}); err != nil || !rep.OK {
		t.Fatalf("close holder: %+v %v", rep, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("holder exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not exit")
	}
}

func TestAgyModelErrorAutoRetryReportsCompletedWithNote(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	parent := onTheStream(t, true)
	dir := t.TempDir()
	home := t.TempDir()
	promptLog := filepath.Join(t.TempDir(), "prompts.jsonl")

	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "demo", Conversation: streamSID},
		Session:      "gem-helper", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}

	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	wasSweep := agyReportSweep
	agyReportSweep = 20 * time.Millisecond
	t.Cleanup(func() {
		agyReportSweep = wasSweep
		cancel()
		e.WaitAgyReports()
	})
	e.StartAgyReports(ctx)

	_, done := startRealAgyHolderEnv(t, dir, home, "", false, "EXEC_FAKE_PROMPT_LOG="+promptLog)
	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpLetter, Text: "model-error-end-turn"}); err != nil || !rep.OK {
		t.Fatalf("letter model-error-end-turn: %+v %v", rep, err)
	}
	waitFor(t, "completed retried report", func() bool { return len(parent.asked()) >= 1 })
	if len(parent.asked()) != 1 {
		t.Fatalf("parent received %d reports, want 1 final report (%+v)", len(parent.asked()), parent.asked())
	}
	prompts := readExecPromptLog(t, promptLog)
	if len(prompts) != 2 {
		t.Fatalf("prompts sent = %d, want 2: %+v", len(prompts), prompts)
	}
	if !action.IsPanelMessage(prompts[1]) ||
		!strings.Contains(prompts[1], `<panel-message from="`+action.PanelModelRetry+`">`) ||
		!strings.Contains(prompts[1], "InvalidArgument") ||
		!strings.Contains(prompts[1], `run_command: git commit -m "step done"`) {
		t.Fatalf("unexpected retry prompt sent to holder:\n%s", prompts[1])
	}
	letter := parent.asked()[0].Text
	if !strings.Contains(letter, ": completed.") || strings.Contains(letter, "failed") || strings.Contains(letter, "⚠") {
		t.Fatalf("expected clean completed status after retry, got: %s", letter)
	}
	if !strings.Contains(letter, "The model interrupted the turn; the panel retried once.") ||
		!strings.Contains(letter, "recovered after retry") {
		t.Fatalf("completed report missing retry note or reply: %s", letter)
	}

	if rep, err := agy.Do(ctx, testAgySID, agy.Request{Op: agy.OpClose}); err != nil || !rep.OK {
		t.Fatalf("close holder: %+v %v", rep, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("holder exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not exit")
	}
}
