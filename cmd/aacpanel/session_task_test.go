package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"aacpanel/internal/host"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func TestSessionTaskEndpointPG(t *testing.T) {
	s, root := profilesServer(t)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.UseProjectRoots([]string{root}); err != nil {
		t.Fatal(err)
	}
	pname, gname := "Work", "Services"
	prof, err := s.db.CreateProfile(t.Context(), store.ProfileEdit{Name: &pname, ConfigDir: &root})
	if err != nil {
		t.Fatal(err)
	}
	grp, err := s.db.CreateGroup(t.Context(), prof.ID, store.GroupEdit{Name: &gname})
	if err != nil {
		t.Fatal(err)
	}
	dirA := filepath.Join(root, "proj-a")
	dirB := filepath.Join(root, "proj-b")
	nameA, nameB := "proj-a", "proj-b"
	projA, err := s.db.CreateProject(t.Context(), grp.ID, store.ProjectEdit{Name: &nameA, Path: &dirA})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := s.db.CreateProject(t.Context(), grp.ID, store.ProjectEdit{Name: &nameB, Path: &dirB})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{projA.ID, projB.ID} {
		if _, err := pool.Exec(t.Context(), `UPDATE profile_projects SET task_writer='panel' WHERE id=$1`, pid); err != nil {
			t.Fatal(err)
		}
	}

	makeTask := func(pid int, title string) taskreg.Task {
		t.Helper()
		tk, err := s.db.WriteTask(t.Context(), pid, 0, taskreg.Actor{Conversation: "conv-other", Name: "other"}, taskreg.Edit{Title: &title})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	touch := func(pid int, num int64, actor, actorName string, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO task_events(project_id,task_number,kind,at,precision,actor,actor_name,origin,payload)
			VALUES($1,$2,'changed',$3,'instant',$4,$5,'panel','{}')`, pid, num, at, actor, actorName); err != nil {
			t.Fatal(err)
		}
	}
	closeTask := func(pid int, num int64) {
		t.Helper()
		st := "done"
		if _, err := s.db.WriteTask(t.Context(), pid, num, taskreg.Actor{Conversation: "conv-close", Name: "closer"}, taskreg.Edit{Status: &st}); err != nil {
			t.Fatal(err)
		}
	}

	t1 := makeTask(projA.ID, "Open task one")
	t2 := makeTask(projA.ID, "Closed task two")
	closeTask(projA.ID, t2.Number)
	t3 := makeTask(projB.ID, "Foreign project task")
	now := time.Now().UTC()

	ask := func(session map[string]any) *store.SessionTask {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"at": now.Unix(), "sessions": []any{session}})
		s.host = host.NewReader(snapshotWith(t, string(raw)))
		w := httptest.NewRecorder()
		s.apiSessionTask(w, httptest.NewRequest(http.MethodGet, "/api/session/task?name="+session["session"].(string), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var out struct {
			Task *store.SessionTask `json:"task"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Task
	}

	// 1. Active step mentions #1 in its own project -> via: "step".
	got := ask(map[string]any{
		"session": "lead", "sessionId": "sid-1", "cwd": dirA,
		"checklist": map[string]any{"items": []any{
			map[string]any{"text": "Fix #1 now", "status": "active", "since": now.Format(time.RFC3339)},
		}},
	})
	if got == nil || got.Number != t1.Number || got.ProjectID != projA.ID || got.Via != "step" {
		t.Fatalf("step ref got %+v", got)
	}

	// 2. Active step mentions non-existent #999, no recent events -> nil.
	got = ask(map[string]any{
		"session": "lead", "sessionId": "sid-1", "cwd": dirA,
		"checklist": map[string]any{"items": []any{
			map[string]any{"text": "Fix #999 now", "status": "active"},
		}},
	})
	if got != nil {
		t.Fatalf("missing number got %+v, want nil", got)
	}

	// 3. Another project has same #1 and same session name -> ignored.
	touch(projB.ID, t3.Number, "sid-1", "lead", now.Add(-time.Minute))
	got = ask(map[string]any{"session": "lead", "sessionId": "sid-1", "cwd": dirA})
	if got != nil {
		t.Fatalf("foreign project task leaked: %+v", got)
	}

	// 4. Event older than 72 hours -> nil.
	touch(projA.ID, t1.Number, "sid-1", "lead", now.Add(-73*time.Hour))
	got = ask(map[string]any{"session": "lead", "sessionId": "sid-1", "cwd": dirA})
	if got != nil {
		t.Fatalf("stale event leaked: %+v", got)
	}

	// 5. Latest touched task is closed (t2), earlier open task (t1) is returned by actor_name.
	touch(projA.ID, t1.Number, "old-sid", "lead", now.Add(-2*time.Hour))
	touch(projA.ID, t2.Number, "sid-2", "lead", now.Add(-time.Minute))
	got = ask(map[string]any{"session": "lead", "sessionId": "sid-2", "cwd": dirA})
	if got == nil || got.Number != t1.Number || got.Via != "touched" {
		t.Fatalf("expected earlier open task by actor_name, got %+v", got)
	}

	// Missing name returns 400.
	w := httptest.NewRecorder()
	s.apiSessionTask(w, httptest.NewRequest(http.MethodGet, "/api/session/task", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing name status=%d, want 400", w.Code)
	}
}
