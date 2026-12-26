package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/codex"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/stream"
)

func homeExecEnv(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	rt, err := os.MkdirTemp("", "hx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_HOME_SESSION", "mainhost")
	procFS(t)
	return home, rt
}

func isHomeRefused(err error) bool {
	return err != nil && strings.Contains(err.Error(), "runs in the home directory")
}

func TestHomeGuardCodex(t *testing.T) {
	srv, e, p := onCodexContour(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(projectRootsEnv, home)
	t.Setenv("AACP_HOME_SESSION", "mainhost")
	p.Path = home
	// Start a main Codex thread in HOME.
	_, mainName, err := open(t, e, p, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	found := e.codex.Find(mainName)
	if len(found) != 1 {
		t.Fatalf("expected 1 codex thread for %q, got %+v", mainName, found)
	}
	mainID := found[0].ID
	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionClose, Target: mainName}); !isHomeRefused(err) {
		t.Fatalf("closing lone codex home thread gave %v, want home refusal", err)
	}
	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionClose, Target: mainName, Conversation: mainID}); !isHomeRefused(err) {
		t.Fatalf("closing codex home thread by conversation gave %v, want home refusal", err)
	}
	// Helper opened in HOME via session_open can be closed.
	if err := stream.KeepOpened(mainID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: streamSID},
		Session:      mainName, SessionID: mainID, Agent: "codex",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionClose, Target: mainName}); err != nil {
		t.Fatalf("closing codex helper in home failed: %v", err)
	}
	_ = srv
}

func TestHomeGuardAgy(t *testing.T) {
	home, _ := homeExecEnv(t)
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	claudeCfg := filepath.Join(home, ".claude")
	procFS(t, fakeProc{
		pid: 8801, comm: "claude", ppid: 1, cwd: home, start: "444",
		args: []string{"claude", "-n", "mainhost"},
		env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
	})
	_ = addFakeAgyHolder(t, procDir(), t.TempDir(), home, testAgySID, "gem-home", 7701)
	e, _ := newTest(t, "")
	signals := withSignals(t, e, map[int]bool{7701: true}, map[int]int{7701: 1})

	// Cross-agent tie: a Claude session in HOME named "mainhost" lets gem-home close.
	if err := e.checkCloseHome(home, "gem-home", "", false, false); err != nil {
		t.Fatalf("second session in home beside mainhost claude was refused: %v", err)
	}
	// A helper named mainhost does not displace gem-home as the main session.
	if err := stream.KeepOpened("process-8801-444", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: streamSID},
		Session:      "mainhost", Agent: "claude",
	}); err != nil {
		t.Fatal(err)
	}
	// Now gem-home is the lone non-helper session in HOME: Close and Kill are refused.
	for _, r := range []action.Request{
		{ID: "c1", Kind: action.SessionClose, Target: "gem-home"},
		{ID: "k1", Kind: action.SessionKill, Target: "gem-home"},
		{ID: "c2", Kind: action.SessionClose, Target: "gem-home", Conversation: testAgySID},
		{ID: "k2", Kind: action.SessionKill, Target: "gem-home", Conversation: testAgySID},
	} {
		if _, err := e.Execute(context.Background(), r); !isHomeRefused(err) {
			t.Errorf("%s on lone agy home session gave %v, want home refusal", r.ID, err)
		}
	}
	if len(signals.sent) != 0 {
		t.Fatalf("refused close/kill sent signals: %v", signals.sent)
	}

	// Helper agy session in HOME is allowed to close/kill.
	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: streamSID},
		Session:      "gem-home", SessionID: testAgySID, Agent: agy.Agent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.checkCloseHome(home, "gem-home", "", isHelperID(testAgySID), false); err != nil {
		t.Fatalf("agy helper in home was refused: %v", err)
	}
}

func TestHomeGuardAgyTmuxAndOut(t *testing.T) {
	home, _ := homeExecEnv(t)
	procFS(t, fakeProc{
		pid: 9201, comm: "agy", ppid: 1, cwd: home, start: "222",
		args: []string{"agy", "--conversation", testAgySID2},
	})
	ts := agyTmux{PID: 9101, ProcStart: "111", Name: "gem-tmux", SessionID: testAgySID, CWD: home}
	e, _ := newTest(t, "")
	if err := e.checkCloseHome(ts.CWD, ts.Name, "", isHelperAgyTmux(ts), false); !isHomeRefused(err) {
		t.Fatalf("agy tmux home session gave %v, want home refusal", err)
	}
	// Outside agy in HOME refuses close.
	agyHome := filepath.Join(home, ".gemini")
	lock := makeAgyPresenceLock(t, agyHome, testAgySID2)
	attachProcFD(t, 9201, "3", lock)
	signals := withSignals(t, e, map[int]bool{9201: true}, map[int]int{9201: 1})
	if _, err := e.Execute(context.Background(), action.Request{
		ID: "out-home", Kind: action.SessionClose, Target: "gem-out",
		Agent: action.ResumeAgy, Conversation: testAgySID2,
	}); !isHomeRefused(err) {
		t.Fatalf("outside agy home session gave %v, want home refusal", err)
	}
	if len(signals.sent) != 0 {
		t.Fatalf("refused outside close sent signals: %v", signals.sent)
	}
	_ = codex.Agent
}

func TestHomeGuardClaudeHelper(t *testing.T) {
	home, _ := homeExecEnv(t)
	claudeCfg := filepath.Join(home, ".claude")
	procFS(t, fakeProc{
		pid: 8801, comm: "claude", ppid: 1, cwd: home, start: "444",
		args: []string{"claude", "-n", "cl-home"},
		env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
	})
	t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
	sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{
		pid: 8801, name: "cl-home", start: "444", sid: streamSID, cwd: home,
	})
	e, _ := newTest(t, "")
	signals := withSignals(t, e, map[int]bool{8801: true}, map[int]int{8801: 1})
	if _, err := e.Execute(context.Background(), action.Request{
		ID: "cl-main", Kind: action.SessionClose, Target: "cl-home",
	}); !isHomeRefused(err) {
		t.Fatalf("closing non-helper claude home session gave %v, want home refusal", err)
	}
	if len(signals.sent) != 0 {
		t.Fatalf("refused claude home close sent signals: %v", signals.sent)
	}
	if err := stream.KeepOpened("process-8801-444", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: testAgySID},
		Session:      "cl-home", SessionID: streamSID, Agent: "claude",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Execute(context.Background(), action.Request{
		ID: "cl-helper", Kind: action.SessionClose, Target: "cl-home",
	}); err != nil {
		t.Fatalf("closing claude helper in home failed: %v", err)
	}
}

func TestHomeProjectsDefaultAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct {
		env, wantAgent, wantContour string
	}{
		{"", "", ""},
		{"claude,codex,agy", "", ""},
		{"codex", "codex", registry.Personal},
		{"agy,codex", "agy", registry.Personal},
	} {
		t.Setenv(registry.AgentsEnv, tc.env)
		list, err := projects()
		if err != nil || len(list) != 1 {
			t.Fatalf("projects(%q): %v %+v", tc.env, err, list)
		}
		var launch map[string]string
		if len(list[0].Launch) > 0 {
			_ = json.Unmarshal(list[0].Launch, &launch)
		}
		if launch["agent"] != tc.wantAgent || list[0].Contour != tc.wantContour {
			t.Errorf("projects(%q) launch=%s contour=%q, want agent=%q contour=%q",
				tc.env, list[0].Launch, list[0].Contour, tc.wantAgent, tc.wantContour)
		}
	}
}
