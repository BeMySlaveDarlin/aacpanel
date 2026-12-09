package observer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubUnits stands in for systemd units without spawning shell processes, so
// handoff tests can control observer logs and exit records deterministically.
type stubUnits struct {
	mu      sync.Mutex
	stopped []string
}

func (s *stubUnits) Start(_ context.Context, _, dir string, _ Spec) error {
	pid := os.Getpid()
	start, _ := procStart(pid)
	return os.WriteFile(filepath.Join(dir, pidFile), []byte(fmt.Sprintf("%d %s\n", pid, start)), 0o600)
}

func (s *stubUnits) Stop(_ context.Context, unit string) error {
	s.mu.Lock()
	s.stopped = append(s.stopped, unit)
	s.mu.Unlock()
	return nil
}

func (s *stubUnits) Units(context.Context) ([]string, error) { return nil, nil }

func (s *stubUnits) wasStopped(unit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.stopped, unit)
}

func onlySubdir(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 1 {
		t.Fatalf("%s holds %v, want one observer directory", dir, dirs)
	}
	return dirs[0]
}

func TestObserversAndAlarmsSurviveHandoffAndDeliverWakesToReplacement(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "observers")
	units := &stubUnits{}
	owners := &fakeOwners{alive: true}
	clock := &testClock{t: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)}
	k := NewKeeper(dir, units, owners)
	k.now = clock.now

	if _, err := k.Start(ctx, lab, Spec{Name: "ci", Command: "watch-ci", Dir: t.TempDir(), Wake: EveryLine, Gather: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.SetAlarm(ctx, lab, AlarmAsk{Name: "check", In: "1m", Note: "check status"}); err != nil {
		t.Fatal(err)
	}
	obsID := onlySubdir(t, dir)
	obsDir := filepath.Join(dir, obsID)

	owner, _ := owners.Resolve(ctx, lab)
	owners.resumed = &owner
	if err := k.SetHandoff(owner, true); err != nil {
		t.Fatal(err)
	}
	// A restart handoff stays out of SleepingAlarms so panel sleep reconciliation
	// cannot cancel an alarm while the replacement process is coming up.
	if got := k.SleepingAlarms().Alarms; len(got) != 0 {
		t.Fatalf("handoff alarm appeared in SleepingAlarms: %+v", got)
	}
	if rec, err := ReadRecord(obsDir); err != nil || rec.HandoffAt.IsZero() {
		t.Fatalf("observer handoff mark not persisted: %+v %v", rec, err)
	}
	// The still-closing process must not rebind its own observer or alarm.
	k.look(ctx)
	if rec, err := ReadRecord(obsDir); err != nil || rec.HandoffAt.IsZero() || !rec.Owner.Same(owner) {
		t.Fatalf("closing process cleared its own handoff: %+v %v", rec, err)
	}

	// Old process exits; output arrives and the command finishes while no
	// process runs the conversation, and the alarm passes its due time.
	owners.resumed = nil
	owners.die()
	if err := os.WriteFile(filepath.Join(obsDir, logFile), []byte("build green\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(obsDir, endFile), Ending{Code: 0, At: clock.now()}); err != nil {
		t.Fatal(err)
	}
	clock.move(2 * time.Minute)
	for range goneSteps + 3 {
		k.look(ctx)
	}
	if units.wasStopped(Unit(obsID)) {
		t.Fatal("observer unit was stopped during restart handoff")
	}
	if len(owners.got()) != 0 {
		t.Fatalf("wakes were sent before replacement arrived: %v", owners.got())
	}

	// Reload from disk to verify persisted handoff marks survive executor restart.
	k = NewKeeper(dir, units, owners)
	k.now = clock.now
	k.Load(ctx)

	resumed := Owner{Session: "lab", Conversation: lab.Conversation, PID: 9000, Start: "88"}
	owners.resumed, owners.alive = &resumed, true
	k.look(ctx)

	if len(owners.got()) != 2 {
		t.Fatalf("expected observer wake and overdue alarm ring, got %d wakes: %v", len(owners.got()), owners.got())
	}
	for i, w := range owners.woken {
		if !w.Same(resumed) {
			t.Errorf("wake %d went to %+v, want replacement %+v", i, w, resumed)
		}
	}
	if !strings.Contains(owners.got()[0], "build green") || !strings.Contains(owners.got()[0], "exit code 0") {
		t.Errorf("observer wake lost lines or exit status: %s", owners.got()[0])
	}
	if !strings.Contains(owners.got()[1], "Alarm check") || !strings.Contains(owners.got()[1], "It rings late") {
		t.Errorf("alarm ring was not delivered late to replacement: %s", owners.got()[1])
	}
	rec, err := ReadRecord(obsDir)
	if err != nil || !rec.HandoffAt.IsZero() || !rec.Owner.Same(resumed) {
		t.Fatalf("rebound observer record: %+v %v", rec, err)
	}
}

func TestObserverBufferedLinesBeforeHandoffReachReplacement(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "observers")
	units := &stubUnits{}
	owners := &fakeOwners{alive: true}
	clock := &testClock{t: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)}
	k := NewKeeper(dir, units, owners)
	k.now = clock.now

	if _, err := k.Start(ctx, lab, Spec{Name: "ci", Command: "watch-ci", Dir: t.TempDir(), Wake: EveryLine, Gather: 10}); err != nil {
		t.Fatal(err)
	}
	obsDir := filepath.Join(dir, onlySubdir(t, dir))
	if err := os.WriteFile(filepath.Join(obsDir, logFile), []byte("before restart\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Gather window has not elapsed yet, so the line stays buffered in memory.
	k.look(ctx)
	if len(owners.got()) != 0 {
		t.Fatalf("line flushed before gather window: %v", owners.got())
	}

	owner, _ := owners.Resolve(ctx, lab)
	if err := k.SetHandoff(owner, true); err != nil {
		t.Fatal(err)
	}
	owners.die()
	f, err := os.OpenFile(filepath.Join(obsDir, logFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("during restart\n")
	_ = f.Close()

	clock.move(15 * time.Second)
	resumed := Owner{Session: "lab", Conversation: lab.Conversation, PID: 9001, Start: "99"}
	owners.resumed, owners.alive = &resumed, true
	k.look(ctx)

	if len(owners.got()) != 1 || !owners.woken[0].Same(resumed) {
		t.Fatalf("buffered lines were not delivered to replacement: %+v %v", owners.woken, owners.got())
	}
	if !strings.Contains(owners.got()[0], "before restart") || !strings.Contains(owners.got()[0], "during restart") {
		t.Errorf("wake missing pre- or during-restart lines: %s", owners.got()[0])
	}
}

func TestHandoffRollbackAndExpiry(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "observers")
	units := &stubUnits{}
	owners := &fakeOwners{alive: true}
	clock := &testClock{t: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)}
	k := NewKeeper(dir, units, owners)
	k.now = clock.now

	if _, err := k.Start(ctx, lab, Spec{Name: "ci", Command: "watch-ci", Dir: t.TempDir(), Wake: EveryLine, Gather: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.SetAlarm(ctx, lab, AlarmAsk{Name: "check", In: "1m"}); err != nil {
		t.Fatal(err)
	}
	obsID := onlySubdir(t, dir)
	owner, _ := owners.Resolve(ctx, lab)

	// Mark then roll back: old owner stays alive and receives the alarm ring.
	if err := k.SetHandoff(owner, true); err != nil {
		t.Fatal(err)
	}
	if err := k.SetHandoff(owner, false); err != nil {
		t.Fatal(err)
	}
	clock.move(2 * time.Minute)
	k.look(ctx)
	if len(owners.got()) != 1 || !owners.woken[0].Same(owner) {
		t.Fatalf("rolled-back alarm did not ring old owner: %+v %v", owners.woken, owners.got())
	}

	// Unrebound handoff past handoffWait expires and cleans up a dead owner's observer and alarm.
	if _, err := k.SetAlarm(ctx, lab, AlarmAsk{Name: "stale", In: "10m"}); err != nil {
		t.Fatal(err)
	}
	if err := k.SetHandoff(owner, true); err != nil {
		t.Fatal(err)
	}
	owners.die()
	clock.move(handoffWait)
	for range goneSteps {
		k.look(ctx)
	}
	if !units.wasStopped(Unit(obsID)) {
		t.Fatal("expired handoff did not stop dead owner's observer unit")
	}
	if len(files(dir)) != 0 {
		t.Fatalf("expired handoff left alarms on disk: %v", files(dir))
	}
}

func TestFinishHandoffRebindsImmediatelyWhenReplacementIsVisible(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "observers")
	units := &stubUnits{}
	owners := &fakeOwners{alive: true}
	k := NewKeeper(dir, units, owners)

	if _, err := k.Start(ctx, lab, Spec{Name: "ci", Command: "watch-ci", Dir: t.TempDir(), Wake: AtExit}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.SetAlarm(ctx, lab, AlarmAsk{Name: "check", In: "5m"}); err != nil {
		t.Fatal(err)
	}
	owner, _ := owners.Resolve(ctx, lab)
	if err := k.SetHandoff(owner, true); err != nil {
		t.Fatal(err)
	}
	resumed := Owner{Session: "lab", Conversation: lab.Conversation, PID: 9002, Start: "77"}
	owners.resumed = &resumed
	k.FinishHandoff(ctx, owner)

	newCaller := Caller{Conversation: lab.Conversation, PID: 9002, Name: "lab"}
	obs, err := k.List(ctx, newCaller)
	if err != nil || len(obs) != 1 || obs[0].Name != "ci" {
		t.Fatalf("FinishHandoff did not rebind observer: %+v %v", obs, err)
	}
	alarms, err := k.Alarms(ctx, newCaller)
	if err != nil || len(alarms) != 1 || alarms[0].Name != "check" {
		t.Fatalf("FinishHandoff did not rebind alarm: %+v %v", alarms, err)
	}
}
