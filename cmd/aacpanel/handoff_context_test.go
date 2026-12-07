package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/chat"
	"aacpanel/internal/host"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func startHandoffCollector(t *testing.T, handler func(chat.Req) any) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "chat.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req chat.Req
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				resp := handler(req)
				if resp == nil {
					return
				}
				_ = json.NewEncoder(c).Encode(resp)
			}(conn)
		}
	}()
	return sock
}

func TestHandoffWriteCapturesStampJournalAndReasonPG(t *testing.T) {
	srv, root := profilesServer(t)
	projectID := fillMap(t, srv, root)
	dir := filepath.Join(root, "aacpanel")
	if _, err := srv.db.SwitchTaskWriter(t.Context(), projectID, dir, taskreg.Snapshot{}); err != nil {
		t.Fatal(err)
	}

	const conv = "12345678-1234-4123-8123-1234567890ab"
	accountHome := filepath.Join(root, "contours", "work", "claude", "accounts", "day")
	snapRaw, _ := json.Marshal(map[string]any{
		"sessions": []map[string]any{{
			"session":   "worker-1",
			"sessionId": conv,
			"cwd":       dir,
			"agent":     "",
			"profile":   "work",
			"configDir": accountHome,
			"model":     "claude-opus-4-6",
			"role":      "handoff implementer",
		}},
	})
	srv.host = host.NewReader(snapshotWith(t, string(snapRaw)))

	sock := startHandoffCollector(t, func(req chat.Req) any {
		if req.Repo != nil && req.Repo.Op == "refs" {
			return map[string]any{"ok": true, "repo": map[string]any{
				"root": dir, "branch": "feat/handoff-journal", "branches": []any{}, "worktrees": []any{},
			}}
		}
		return map[string]any{
			"ok": true, "moreBefore": false,
			"items": []chat.Item{
				{Role: "me", Pos: 1, At: "2026-12-07T10:00:00Z", Text: "Build the handoff stamp and journal"},
				{Role: "tools", Pos: 2, At: "2026-12-07T10:01:00Z", Calls: []chat.ToolCall{{Name: "Read", Arg: "task_registry.go"}}},
				{Role: "mind", Pos: 3, At: "2026-12-07T10:01:30Z", Text: "internal thinking"},
				{Role: "asked", Pos: 4, At: "2026-12-07T10:02:00Z", Asked: []chat.Asked{{Text: "Use migration 092?", Answer: []string{"Yes"}}}},
				{Role: "mail", Pos: 5, At: "2026-12-07T10:03:00Z", Source: "session", From: "aacpanel", Text: "Use 092 for handoff."},
				{Role: "ai", Pos: 6, At: "2026-12-07T10:04:00Z", Text: "Done and tested."},
			},
		}
	})
	srv.chat = chat.New(sock)
	mux := srv.routes(srv.localGate())

	postReg := func(in taskreg.Request) []byte {
		t.Helper()
		raw, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks/registry", strings.NewReader(string(raw))))
		if w.Code != http.StatusOK {
			t.Fatalf("registry %s: %d %s", in.Operation, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}

	// Active reset preparation sets reason = "reset".
	if err := srv.db.BeginPreparation(t.Context(), conv, "worker-1", store.PrepareReset, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var written taskreg.Handoff
	if err := json.Unmarshal(postReg(taskreg.Request{
		Operation:    "handoff_write",
		Conversation: conv,
		Handoff:      taskreg.HandoffInput{Title: "Saved for reset", Markdown: "Progress notes", Next: "Resume work"},
	}), &written); err != nil {
		t.Fatal(err)
	}

	var readBack taskreg.Handoff
	if err := json.Unmarshal(postReg(taskreg.Request{
		Operation:    "handoff_read",
		Conversation: conv,
		Key:          written.Key,
	}), &readBack); err != nil {
		t.Fatal(err)
	}

	if readBack.Stamp == nil {
		t.Fatal("handoff_read returned nil stamp")
	}
	st := readBack.Stamp
	if st.Session != "worker-1" || st.Conversation != conv || st.Agent != "claude" ||
		st.Contour != "work" || st.Account != "day" || st.Model != "claude-opus-4-6" ||
		st.Role != "handoff implementer" || st.CWD != dir || st.Branch != "feat/handoff-journal" ||
		st.Reason != "reset" || st.WrittenAt.IsZero() {
		t.Fatalf("captured stamp = %+v", st)
	}
	for _, want := range []string{
		"person: Build the handoff stamp and journal",
		"question: Q: Use migration 092?\nA: Yes",
		"from aacpanel: Use 092 for handoff.",
		"assistant: Done and tested.",
	} {
		if !strings.Contains(readBack.Journal, want) {
			t.Errorf("journal missing %q:\n%s", want, readBack.Journal)
		}
	}
	if strings.Contains(readBack.Journal, "internal thinking") || strings.Contains(readBack.Journal, "task_registry.go") {
		t.Errorf("journal kept dropped items:\n%s", readBack.Journal)
	}

	// SessionStart hook context omits stamp and journal to keep hook output compact.
	var hookCtx taskreg.Context
	if err := json.Unmarshal(postReg(taskreg.Request{Operation: "context", CWD: dir}), &hookCtx); err != nil {
		t.Fatal(err)
	}
	if hookCtx.Handoff == nil || hookCtx.Handoff.Key != written.Key || hookCtx.Handoff.Stamp != nil || hookCtx.Handoff.Journal != "" {
		t.Fatalf("hook context handoff should omit stamp and journal: %+v", hookCtx.Handoff)
	}

	// Once the preparation cycle finishes, a self-initiated handoff records reason = "own".
	if err := srv.db.KeepRestartCycle(t.Context(), store.RestartCycle{
		Conversation: conv, Session: "worker-1", CommandAt: time.Now().UTC(), Manual: true, Finish: store.PrepareReset, Done: true,
	}); err != nil {
		t.Fatal(err)
	}
	var ownHandoff taskreg.Handoff
	if err := json.Unmarshal(postReg(taskreg.Request{
		Operation:    "handoff_write",
		Conversation: conv,
		Handoff:      taskreg.HandoffInput{Title: "Own checkpoint", Markdown: "Checkpoint", Next: "Keep going"},
	}), &ownHandoff); err != nil {
		t.Fatal(err)
	}
	if ownHandoff.Stamp == nil || ownHandoff.Stamp.Reason != taskreg.ReasonOwn {
		t.Fatalf("own handoff reason = %+v, want %q", ownHandoff.Stamp, taskreg.ReasonOwn)
	}
}

func TestHandoffWriteSucceedsWhenFeedFailsOrTimesOutPG(t *testing.T) {
	srv, root := profilesServer(t)
	projectID := fillMap(t, srv, root)
	dir := filepath.Join(root, "aacpanel")
	if _, err := srv.db.SwitchTaskWriter(t.Context(), projectID, dir, taskreg.Snapshot{}); err != nil {
		t.Fatal(err)
	}

	const conv = "22345678-1234-4123-8123-1234567890ab"
	snapRaw, _ := json.Marshal(map[string]any{
		"sessions": []map[string]any{{
			"session":   "worker-2",
			"sessionId": conv,
			"cwd":       dir,
			"agent":     "agy",
			"model":     "gemini-3.1-pro",
			"role":      "executor",
		}},
	})
	srv.host = host.NewReader(snapshotWith(t, string(snapRaw)))
	mux := srv.routes(srv.localGate())

	writeOne := func(t *testing.T, title string) taskreg.Handoff {
		t.Helper()
		raw, _ := json.Marshal(taskreg.Request{
			Operation:    "handoff_write",
			Conversation: conv,
			Handoff:      taskreg.HandoffInput{Title: title, Markdown: "Saved anyway", Next: "Check logs"},
		})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks/registry", strings.NewReader(string(raw))))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", title, w.Code, w.Body.String())
		}
		var h taskreg.Handoff
		if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil {
			t.Fatal(err)
		}
		return h
	}

	t.Run("collector absent", func(t *testing.T) {
		srv.chat = nil
		h := writeOne(t, "No collector")
		if h.Stamp == nil || h.Stamp.Agent != "agy" || h.Stamp.Reason != taskreg.ReasonOwn {
			t.Fatalf("stamp = %+v", h.Stamp)
		}
		if !strings.HasPrefix(h.Journal, "Journal not captured:") || !strings.Contains(h.Journal, "not answering") {
			t.Fatalf("journal = %q", h.Journal)
		}
	})

	t.Run("collector returns error", func(t *testing.T) {
		sock := startHandoffCollector(t, func(req chat.Req) any {
			return map[string]any{"ok": false, "error": "transcript unreadable"}
		})
		srv.chat = chat.New(sock)
		h := writeOne(t, "Feed error")
		if !strings.HasPrefix(h.Journal, "Journal not captured:") || !strings.Contains(h.Journal, "transcript unreadable") {
			t.Fatalf("journal = %q", h.Journal)
		}
	})

	t.Run("collector times out quickly", func(t *testing.T) {
		prev := handoffFeedTimeout
		handoffFeedTimeout = 150 * time.Millisecond
		t.Cleanup(func() { handoffFeedTimeout = prev })

		sock := startHandoffCollector(t, func(req chat.Req) any {
			time.Sleep(2 * time.Second)
			return nil
		})
		srv.chat = chat.New(sock)
		started := time.Now()
		h := writeOne(t, "Timed out")
		elapsed := time.Since(started)
		if elapsed > time.Second {
			t.Fatalf("handoff_write took %s on a hung collector, expected bounded timeout", elapsed)
		}
		if !strings.HasPrefix(h.Journal, "Journal not captured:") {
			t.Fatalf("journal = %q, want unavailable note", h.Journal)
		}
	})
}
