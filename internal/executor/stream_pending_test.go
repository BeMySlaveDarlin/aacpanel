package executor

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/launcher"
	"aacpanel/internal/stream"
)

func decodeLauncherSpec(t *testing.T, logPath string) launcher.Spec {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("the launcher was not called: %v", err)
	}
	start := strings.Index(string(raw), "{")
	end := strings.LastIndex(string(raw), "}")
	if start < 0 || end < start {
		t.Fatalf("the launcher got no spec: %s", raw)
	}
	var spec launcher.Spec
	if err := json.Unmarshal(raw[start:end+1], &spec); err != nil {
		t.Fatalf("decode launcher spec: %v (%s)", err, raw)
	}
	return spec
}

func TestStreamRestartAndClosePendingLifecycle(t *testing.T) {
	ctx := context.Background()
	pendingSample := []byte(`{"items":[{"kind":"letter","uuid":"11111111-1111-4111-8111-111111111111","text":"carry"}]}`)

	t.Run("fresh restart preserves pending file and sets PendingFrom", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		dir, holder := streamStand(t, func(*stream.State) {})
		if err := stream.Keep(stream.PendingPath(streamSID), pendingSample); err != nil {
			t.Fatal(err)
		}
		log := fakeLauncher(t, launcher.Report{Session: "demo", Transport: launcher.TransportStream})
		e, _ := newTest(t, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		if _, _, err := e.Restart(ctx, restartOf(dir, "")); err != nil {
			t.Fatal(err)
		}
		asked := holder.asked()
		if len(asked) != 1 || asked[0].Op != stream.OpClose || asked[0].DropPending {
			t.Fatalf("fresh restart close = %+v, want OpClose{DropPending: false}", asked)
		}
		if _, err := os.Stat(stream.PendingPath(streamSID)); err != nil {
			t.Fatalf("fresh restart deleted pending file before replacement adopted it: %v", err)
		}
		spec := decodeLauncherSpec(t, log)
		if spec.Resume != "" || spec.PendingFrom != streamSID {
			t.Fatalf("launcher spec = %+v, want Resume empty and PendingFrom=%s", spec, streamSID)
		}
	})

	t.Run("resume restart keeps pending file and leaves PendingFrom empty", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		dir, holder := streamStand(t, func(*stream.State) {})
		if err := stream.Keep(stream.PendingPath(streamSID), pendingSample); err != nil {
			t.Fatal(err)
		}
		log := fakeLauncher(t, launcher.Report{Session: "demo", Transport: launcher.TransportStream})
		e, _ := newTest(t, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		if _, _, err := e.Restart(ctx, restartOf(dir, streamSID)); err != nil {
			t.Fatal(err)
		}
		asked := holder.asked()
		if len(asked) != 1 || asked[0].Op != stream.OpClose || asked[0].DropPending {
			t.Fatalf("resume restart close = %+v, want OpClose{DropPending: false}", asked)
		}
		if _, err := os.Stat(stream.PendingPath(streamSID)); err != nil {
			t.Fatalf("resume restart removed pending file: %v", err)
		}
		spec := decodeLauncherSpec(t, log)
		if spec.Resume != streamSID || spec.PendingFrom != "" {
			t.Fatalf("launcher spec = %+v, want Resume=%s and empty PendingFrom", spec, streamSID)
		}
	})

	t.Run("permanent close drops pending file", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		_, holder := streamStand(t, func(*stream.State) {})
		if err := stream.Keep(stream.PendingPath(streamSID), pendingSample); err != nil {
			t.Fatal(err)
		}
		e, _ := newTest(t, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		if _, err := e.Execute(ctx, req(action.SessionClose, "demo")); err != nil {
			t.Fatal(err)
		}
		asked := holder.asked()
		if len(asked) != 1 || asked[0].Op != stream.OpClose || !asked[0].DropPending {
			t.Fatalf("permanent close = %+v, want OpClose{DropPending: true}", asked)
		}
		if _, err := os.Stat(stream.PendingPath(streamSID)); !os.IsNotExist(err) {
			t.Fatalf("permanent close kept pending file: %v", err)
		}
	})

	t.Run("sleeping close preserves pending file", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		_, holder := streamStand(t, func(*stream.State) {})
		if err := stream.Keep(stream.PendingPath(streamSID), pendingSample); err != nil {
			t.Fatal(err)
		}
		e, _ := newTest(t, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		r := req(action.SessionClose, "demo")
		r.Sleeping = true
		if _, err := e.Execute(ctx, r); err != nil {
			t.Fatal(err)
		}
		asked := holder.asked()
		if len(asked) != 1 || asked[0].Op != stream.OpClose || asked[0].DropPending {
			t.Fatalf("sleeping close = %+v, want OpClose{DropPending: false}", asked)
		}
		if _, err := os.Stat(stream.PendingPath(streamSID)); err != nil {
			t.Fatalf("sleeping close deleted pending file: %v", err)
		}
	})

	t.Run("kill removes pending file", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		streamStand(t, func(*stream.State) {})
		if err := stream.Keep(stream.PendingPath(streamSID), pendingSample); err != nil {
			t.Fatal(err)
		}
		e, _ := newTest(t, "")
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		if _, err := e.Execute(ctx, req(action.SessionKill, "demo")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stream.PendingPath(streamSID)); !os.IsNotExist(err) {
			t.Fatalf("kill kept pending file: %v", err)
		}
	})
}
