package executor

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/observer"
	"aacpanel/internal/stream"
)

func readAlarmFile(t *testing.T, observerDir string) (string, observer.Alarm) {
	t.Helper()
	adir := filepath.Join(filepath.Dir(observerDir), "alarms")
	id := onlyEntry(t, adir, ".json")
	raw, err := os.ReadFile(filepath.Join(adir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec observer.Alarm
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	return id, rec
}

func writeObserverLogAndExit(t *testing.T, obsDir, line string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(obsDir, "log"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(observer.Ending{Code: 0, At: at})
	if err := os.WriteFile(filepath.Join(obsDir, "exit.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Gemini MCP reconnect restarts the agy holder with the same conversation.
// Both alarms and observers must survive the restart, keep their units running,
// rebind to the replacement process, and deliver wakes to it.
func TestAgyMcpReconnectHandsOverAlarmAndObserver(t *testing.T) {
	f1 := startFakeAgyHolder(t, testAgySID, "gem")
	t.Setenv(hostcfg.ProjectRootsEnv, f1.cwd)

	e := New(nil, "")
	e.poll = 5 * time.Millisecond
	k, units, dir := keptBy(t, e)
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	k.SetClock(func() time.Time { return now })

	ctx := t.Context()
	caller1 := observer.Caller{Conversation: testAgySID, PID: f1.child, Name: "gem", Agy: true, Home: f1.home, Dir: f1.cwd}
	if _, err := k.SetAlarm(ctx, caller1, observer.AlarmAsk{Name: "check", In: "2m", Every: "5m", Note: "check PR"}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Start(ctx, caller1, observer.Spec{Name: "ci", Command: "gh run watch", Dir: f1.cwd, Wake: observer.EveryLine, Gather: 1}); err != nil {
		t.Fatal(err)
	}
	obsID := onlyEntry(t, dir, "")
	obsDir := filepath.Join(dir, obsID)

	checkedClose := false
	f1.onClose = func(agy.Request) {
		checkedClose = true
		if _, alarmRec := readAlarmFile(t, dir); alarmRec.HandoffAt.IsZero() {
			t.Error("alarm was not marked for handoff before closing agy holder")
		}
		if obsRec, err := observer.ReadRecord(obsDir); err != nil || obsRec.HandoffAt.IsZero() {
			t.Errorf("observer was not marked for handoff before closing agy holder: %+v %v", obsRec, err)
		}
		_ = f1.ln.Close()
		_ = os.RemoveAll(filepath.Join(f1.proc, strconv.Itoa(f1.holder)))
		_ = os.RemoveAll(filepath.Join(f1.proc, strconv.Itoa(f1.child)))
		_ = os.Remove(stream.StatePath(testAgySID))
		_ = os.Remove(stream.SocketPath(testAgySID))
	}

	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\nprintf '{\"session\":\"gem\",\"dir\":%q,\"agent\":4300,\"transport\":\"stream\",\"conversation\":%q}\\n'\n",
		f1.cwd, testAgySID)
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)

	if detail, err := e.Execute(ctx, action.Request{
		ID: "mcp-handoff", Kind: action.SessionMcp, Target: "gem",
		Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect},
	}); err != nil || !strings.Contains(detail, "reloading") {
		t.Fatalf("McpReconnect = %q, %v", detail, err)
	}
	if !checkedClose {
		t.Fatal("old agy holder was not closed")
	}

	// Simulate keeper ticks while the old process is gone and before the
	// replacement socket comes up, with observer output and an overdue alarm.
	writeObserverLogAndExit(t, obsDir, "ci passed", now)
	now = now.Add(3 * time.Minute)
	for range 5 {
		k.Step(ctx)
	}
	if units.wasStopped(observer.Unit(obsID)) {
		t.Fatal("observer unit was stopped while waiting for agy replacement")
	}

	// Replacement agy holder starts with a new PID and start tick for the same conversation.
	f2 := addFakeAgyHolder(t, f1.proc, f1.home, f1.cwd, testAgySID, "gem", 4300)
	writeFakeProcStat(t, f1.proc, 4300, "agy", "23456")

	k.Step(ctx)

	caller2 := observer.Caller{Conversation: testAgySID, PID: 4300, Name: "gem", Agy: true, Home: f1.home, Dir: f1.cwd}
	obsList, err := k.List(ctx, caller2)
	if err != nil || len(obsList) != 1 || obsList[0].Name != "ci" {
		t.Fatalf("replacement agy does not own observer: %+v %v", obsList, err)
	}
	alarmList, err := k.Alarms(ctx, caller2)
	if err != nil || len(alarmList) != 1 || alarmList[0].Name != "check" {
		t.Fatalf("replacement agy does not own alarm: %+v %v", alarmList, err)
	}
	f2.mu.Lock()
	reqs := append([]agy.Request{}, f2.reqs...)
	f2.mu.Unlock()
	var sawAlarm, sawObserver bool
	for _, r := range reqs {
		if r.Op != agy.OpLetter {
			continue
		}
		if strings.Contains(r.Text, "Alarm check") && strings.Contains(r.Text, "check PR") {
			sawAlarm = true
		}
		if strings.Contains(r.Text, "Observer ci") && strings.Contains(r.Text, "ci passed") {
			sawObserver = true
		}
	}
	if !sawAlarm || !sawObserver {
		t.Fatalf("replacement agy missed wakes (alarm=%v observer=%v): %+v", sawAlarm, sawObserver, reqs)
	}
}

// Claude "Restart and continue" preserves alarms and observers across the new
// stream process and delivers wakes to the replacement holder.
func TestClaudeResumeRestartHandsOverAlarmAndObserver(t *testing.T) {
	dir, h1 := streamStand(t, func(*stream.State) {})
	fakeLauncher(t, launcher.Report{Session: "demo", Agent: 6001, Transport: launcher.TransportStream, Conversation: streamSID})
	e, _ := newTest(t, "")
	k, units, obsRoot := keptBy(t, e)
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	k.SetClock(func() time.Time { return now })

	ctx := t.Context()
	if _, err := k.SetAlarm(ctx, streamCaller, observer.AlarmAsk{Name: "check", In: "2m", Every: "5m", Note: "resume work"}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Start(ctx, streamCaller, observer.Spec{Name: "ci", Command: "gh run watch", Dir: dir, Wake: observer.EveryLine, Gather: 1}); err != nil {
		t.Fatal(err)
	}
	obsID := onlyEntry(t, obsRoot, "")
	obsDir := filepath.Join(obsRoot, obsID)

	signals := withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})
	checkedBeforeClose := false
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		if pid == 5001 && !checkedBeforeClose {
			checkedBeforeClose = true
			if _, alarmRec := readAlarmFile(t, obsRoot); alarmRec.HandoffAt.IsZero() {
				t.Error("alarm was not marked for handoff before closing claude")
			}
			if obsRec, err := observer.ReadRecord(obsDir); err != nil || obsRec.HandoffAt.IsZero() {
				t.Errorf("observer was not marked for handoff before closing claude: %+v %v", obsRec, err)
			}
		}
		return signals.send(pid, sig)
	}

	if _, err := e.Execute(ctx, restartOf(dir, streamSID)); err != nil {
		t.Fatal(err)
	}
	if asked := h1.asked(); len(asked) != 1 || asked[0].Op != stream.OpClose {
		t.Fatalf("old stream holder was asked %+v", asked)
	}

	// Old process is gone; replacement is not live yet.
	h1.mu.Lock()
	_ = h1.ln.Close()
	h1.mu.Unlock()
	_ = os.Remove(stream.SocketPath(streamSID))
	procFS(t)
	_ = os.Remove(stream.StatePath(streamSID))
	writeObserverLogAndExit(t, obsDir, "tests green", now)
	now = now.Add(3 * time.Minute)
	for range 5 {
		k.Step(ctx)
	}
	if units.wasStopped(observer.Unit(obsID)) {
		t.Fatal("observer unit was stopped during claude resume-restart")
	}

	// Bring up the replacement claude stream holder with a new PID and start tick.
	holdStream(t, streamSID, 6001)
	ln2, err := net.Listen("unix", stream.SocketPath(streamSID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln2.Close() })
	var h2Mu sync.Mutex
	var h2Reqs []stream.Request
	go func() {
		for {
			conn, err := ln2.Accept()
			if err != nil {
				return
			}
			var r stream.Request
			_ = json.NewDecoder(conn).Decode(&r)
			reply := stream.Reply{OK: true}
			if r.Op == stream.OpState {
				reply.State = &stream.State{Protocol: stream.Protocol, SessionID: streamSID, PID: 6001}
			} else {
				h2Mu.Lock()
				h2Reqs = append(h2Reqs, r)
				h2Mu.Unlock()
			}
			_ = json.NewEncoder(conn).Encode(reply)
			_ = conn.Close()
		}
	}()
	procFS(t, fakeProc{pid: 6001, comm: "claude", ppid: 1, cwd: dir, start: "6666",
		args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID}})
	sessionFiles(t, fakeSession{pid: 6001, name: "demo", start: "6666", sid: streamSID})

	k.Step(ctx)

	caller2 := observer.Caller{Conversation: streamSID, PID: 6001, Name: "demo"}
	obsList, err := k.List(ctx, caller2)
	if err != nil || len(obsList) != 1 || obsList[0].Name != "ci" {
		t.Fatalf("replacement claude does not own observer: %+v %v", obsList, err)
	}
	alarmList, err := k.Alarms(ctx, caller2)
	if err != nil || len(alarmList) != 1 || alarmList[0].Name != "check" {
		t.Fatalf("replacement claude does not own alarm: %+v %v", alarmList, err)
	}
	h2Mu.Lock()
	asked2 := append([]stream.Request{}, h2Reqs...)
	h2Mu.Unlock()
	var sawAlarm, sawObserver bool
	for _, r := range asked2 {
		if r.Op != stream.OpLetter {
			continue
		}
		if strings.Contains(r.Text, "Alarm check") && strings.Contains(r.Text, "resume work") {
			sawAlarm = true
		}
		if strings.Contains(r.Text, "Observer ci") && strings.Contains(r.Text, "tests green") {
			sawObserver = true
		}
	}
	if !sawAlarm || !sawObserver {
		t.Fatalf("replacement claude missed wakes (alarm=%v observer=%v): %+v", sawAlarm, sawObserver, asked2)
	}
}

// A clean restart starts a new conversation and ends the old session's alarms
// and observers, for both Gemini and Claude.
func TestCleanRestartStillEndsAlarmsAndObservers(t *testing.T) {
	t.Run("gemini", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		t.Setenv(hostcfg.ProjectRootsEnv, f.cwd)
		e := New(nil, "")
		e.poll = 5 * time.Millisecond
		k, units, dir := keptBy(t, e)
		ctx := t.Context()

		caller := observer.Caller{Conversation: testAgySID, PID: f.child, Name: "gem", Agy: true, Home: f.home, Dir: f.cwd}
		if _, err := k.SetAlarm(ctx, caller, observer.AlarmAsk{Name: "check", In: "5m"}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Start(ctx, caller, observer.Spec{Name: "ci", Command: "gh run watch", Dir: f.cwd, Wake: observer.AtExit}); err != nil {
			t.Fatal(err)
		}
		obsID := onlyEntry(t, dir, "")

		fakeRun := filepath.Join(t.TempDir(), "systemd-run")
		script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\nprintf '{\"session\":\"gem\",\"dir\":%q,\"agent\":4300,\"transport\":\"stream\",\"conversation\":%q}\\n'\n",
			f.cwd, testAgySID2)
		if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(systemdRunEnv, fakeRun)

		if _, err := e.Execute(ctx, action.Request{
			ID: "clean-agy", Kind: action.SessionRestart, Target: "gem",
			Conversation: testAgySID, Clean: true,
		}); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			k.Step(ctx)
		}
		if !units.wasStopped(observer.Unit(obsID)) {
			t.Fatal("clean Gemini restart kept observer unit alive")
		}
		if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(dir), "alarms")); len(entries) != 0 {
			t.Fatalf("clean Gemini restart left alarms: %v", entries)
		}
	})

	t.Run("claude", func(t *testing.T) {
		dir, _ := streamStand(t, func(*stream.State) {})
		fakeLauncher(t, launcher.Report{Session: "demo", Agent: 6001, Transport: launcher.TransportStream, Conversation: senderSID})
		e, _ := newTest(t, "")
		k, units, obsRoot := keptBy(t, e)
		ctx := t.Context()

		if _, err := k.SetAlarm(ctx, streamCaller, observer.AlarmAsk{Name: "check", In: "5m"}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Start(ctx, streamCaller, observer.Spec{Name: "ci", Command: "gh run watch", Dir: dir, Wake: observer.AtExit}); err != nil {
			t.Fatal(err)
		}
		obsID := onlyEntry(t, obsRoot, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		r := restartOf(dir, "")
		r.Clean = true
		if _, err := e.Execute(ctx, r); err != nil {
			t.Fatal(err)
		}
		procFS(t)
		_ = os.Remove(stream.StatePath(streamSID))
		for range 5 {
			k.Step(ctx)
		}
		if !units.wasStopped(observer.Unit(obsID)) {
			t.Fatal("clean Claude restart kept observer unit alive")
		}
		if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(obsRoot), "alarms")); len(entries) != 0 {
			t.Fatalf("clean Claude restart left alarms: %v", entries)
		}
	})
}

// If a same-conversation restart fails before the old process exits, the
// handoff mark rolls back and the alarm rings the still-live old owner.
func TestFailedResumeRestartRollsBackHandoffToOldOwner(t *testing.T) {
	t.Run("gemini", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		e := New(nil, "")
		e.soft, e.poll = 15*time.Millisecond, 5*time.Millisecond
		k, _, dir := keptBy(t, e)
		now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
		k.SetClock(func() time.Time { return now })
		ctx := t.Context()

		caller := observer.Caller{Conversation: testAgySID, PID: f.child, Name: "gem", Agy: true, Home: f.home, Dir: f.cwd}
		if _, err := k.SetAlarm(ctx, caller, observer.AlarmAsk{Name: "check", In: "2m", Note: "still here"}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Start(ctx, caller, observer.Spec{Name: "ci", Command: "gh run watch", Dir: f.cwd, Wake: observer.EveryLine, Gather: 1}); err != nil {
			t.Fatal(err)
		}
		obsDir := filepath.Join(dir, onlyEntry(t, dir, ""))

		// Holder ignores close so waitAgyGone times out while the old process stays alive.
		f.onClose = func(agy.Request) {}

		if _, err := e.Execute(ctx, action.Request{
			ID: "mcp-fail", Kind: action.SessionMcp, Target: "gem",
			Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect},
		}); err == nil {
			t.Fatal("failed Gemini reconnect succeeded")
		}
		if _, alarmRec := readAlarmFile(t, dir); !alarmRec.HandoffAt.IsZero() {
			t.Fatalf("alarm handoff was not rolled back: %+v", alarmRec)
		}
		if obsRec, err := observer.ReadRecord(obsDir); err != nil || !obsRec.HandoffAt.IsZero() {
			t.Fatalf("observer handoff was not rolled back: %+v %v", obsRec, err)
		}

		now = now.Add(3 * time.Minute)
		k.Step(ctx)

		f.mu.Lock()
		reqs := append([]agy.Request{}, f.reqs...)
		f.mu.Unlock()
		rang := false
		for _, r := range reqs {
			if r.Op == agy.OpLetter && strings.Contains(r.Text, "Alarm check") && strings.Contains(r.Text, "still here") {
				rang = true
			}
		}
		if !rang {
			t.Fatalf("rolled-back alarm did not ring old Gemini owner: %+v", reqs)
		}
	})

	t.Run("claude", func(t *testing.T) {
		dir, holder := streamStand(t, func(*stream.State) {})
		e, _ := newTest(t, "")
		e.soft, e.poll = time.Millisecond, time.Millisecond
		k, _, obsRoot := keptBy(t, e)
		now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
		k.SetClock(func() time.Time { return now })
		ctx := t.Context()

		if _, err := k.SetAlarm(ctx, streamCaller, observer.AlarmAsk{Name: "check", In: "2m", Note: "still alive"}); err != nil {
			t.Fatal(err)
		}
		e.sendSignal = func(_ int, sig syscall.Signal) error {
			if sig == 0 {
				return nil
			}
			return syscall.EPERM
		}
		if _, err := e.Execute(ctx, restartOf(dir, streamSID)); err == nil {
			t.Fatal("failed Claude resume-restart succeeded")
		}
		if _, alarmRec := readAlarmFile(t, obsRoot); !alarmRec.HandoffAt.IsZero() {
			t.Fatalf("claude alarm handoff was not rolled back: %+v", alarmRec)
		}

		now = now.Add(3 * time.Minute)
		k.Step(ctx)

		rang := false
		for _, r := range holder.asked() {
			if r.Op == stream.OpLetter && strings.Contains(r.Text, "Alarm check") && strings.Contains(r.Text, "still alive") {
				rang = true
			}
		}
		if !rang {
			t.Fatalf("rolled-back alarm did not ring old Claude owner: %+v", holder.asked())
		}
	})

	t.Run("gemini launch failure cleans up dead owner", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		e := New(nil, "")
		e.poll = 5 * time.Millisecond
		k, units, dir := keptBy(t, e)
		ctx := t.Context()

		caller := observer.Caller{Conversation: testAgySID, PID: f.child, Name: "gem", Agy: true, Home: f.home, Dir: f.cwd}
		if _, err := k.SetAlarm(ctx, caller, observer.AlarmAsk{Name: "check", In: "5m"}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Start(ctx, caller, observer.Spec{Name: "ci", Command: "gh run watch", Dir: f.cwd, Wake: observer.AtExit}); err != nil {
			t.Fatal(err)
		}
		obsID := onlyEntry(t, dir, "")

		badRun := filepath.Join(t.TempDir(), "systemd-run")
		if err := os.WriteFile(badRun, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(systemdRunEnv, badRun)

		if _, err := e.Execute(ctx, action.Request{
			ID: "mcp-launch-fail", Kind: action.SessionMcp, Target: "gem",
			Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect},
		}); err == nil {
			t.Fatal("failed Gemini launch succeeded")
		}
		for range 5 {
			k.Step(ctx)
		}
		if !units.wasStopped(observer.Unit(obsID)) {
			t.Fatal("launch failure left orphaned observer unit running")
		}
		if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(dir), "alarms")); len(entries) != 0 {
			t.Fatalf("launch failure left orphaned alarm: %v", entries)
		}
	})
}

// Gemini MCP reconnect refuses when agy has active in-process background tasks
// or native subagents that reloading the holder would terminate, naming them.
func TestAgyMcpReconnectRefusesActiveBackgroundWork(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	collector := startFakeSeen(t)
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	if err := os.WriteFile(fakeRun, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)
	e := New(nil, "")
	ctx := t.Context()

	cases := []struct {
		name       string
		tasks      []string
		taskCount  int
		agents     []string
		agentCount int
		wants      []string
	}{
		{
			name:  "background command",
			tasks: []string{"npm test --watch"},
			wants: []string{"background work", "npm test --watch"},
		},
		{
			name:   "native subagent",
			agents: []string{"Codebase Researcher"},
			wants:  []string{"subagent", "Codebase Researcher"},
		},
		{
			name:       "both tasks and subagents with overflow",
			tasks:      []string{"go test ./...", "tail -f app.log"},
			taskCount:  4,
			agents:     []string{"Verifier"},
			agentCount: 1,
			wants:      []string{"4 background tasks", "go test ./...", "and 2 more", "1 subagent: Verifier"},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			collector.mu.Lock()
			collector.found = true
			collector.agyTasks = tc.tasks
			collector.agyTaskCount = tc.taskCount
			collector.agyAgents = tc.agents
			collector.agyAgentCount = tc.agentCount
			collector.mu.Unlock()

			_, err := e.Execute(ctx, action.Request{
				ID: fmt.Sprintf("mcp-bg-%d", i), Kind: action.SessionMcp, Target: "gem",
				Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect},
			})
			if err == nil {
				t.Fatal("McpReconnect succeeded while agy had active background work")
			}
			for _, want := range tc.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q missing %q", err.Error(), want)
				}
			}
			if got := f.lastReq(); got.Op == agy.OpClose {
				t.Fatal("refused McpReconnect closed the agy holder")
			}
		})
	}
}
