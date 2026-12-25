package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/heavy"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

type reviveScene struct {
	t                 *testing.T
	srv               *Server
	exec              *fakeExec
	r                 *reviver
	project           store.ProfileProject
	dir               string
	snap              livingSnapshot
	requests          []action.Request
	started           []store.LivingSession
	hold, refusePause bool
	reads             int
	measurements      int
	measure           func() *action.Headroom
	journalFrom       int64
	frozen            map[string]bool
}

func newReviveScene(t *testing.T) *reviveScene {
	t.Helper()
	srv, fake, dir := switchServer(t, "stream", "stream")
	srv.hostName = t.Name()
	profiles, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := &reviveScene{t: t, srv: srv, exec: fake, dir: dir, project: profiles[0].Groups[0].Projects[0], snap: livingSnapshot{BootID: "new", At: time.Now().Unix(), Sessions: []livingRow{}}, frozen: map[string]bool{}}
	pool, _ := srv.db.Pool()
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(max(id),0) FROM actions`).Scan(&s.journalFrom); err != nil {
		t.Fatal(err)
	}
	s.r = &reviver{srv: srv, boot: "new", config: reviveConfig{Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5, Wait: 35 * time.Millisecond, Alive: 35 * time.Millisecond, Poll: time.Millisecond}}
	s.r.read = func(time.Time) (livingSnapshot, error) { s.drain(); s.reads++; s.publish(); return s.snap, nil }
	s.r.measure = func(context.Context) (*action.Headroom, error) {
		s.drain()
		s.measurements++
		if s.measure != nil {
			return s.measure(), nil
		}
		return &action.Headroom{BootID: "new", High: 1000, Measure: heavy.Measure{Available: 1000}}, nil
	}
	s.srv.sleeper = &reviver{srv: srv, config: s.r.config, read: s.r.read, measure: s.r.measure, sleep: true}
	s.publish()
	return s
}

func (s *reviveScene) row(n int) store.LivingSession {
	return store.LivingSession{Conversation: fmt.Sprintf("%08d-0000-4000-8000-%012d", n, n), Session: fmt.Sprintf("lab-%d", n), CWD: s.dir, ProjectID: s.project.ID, Agent: "claude", Transport: "stream"}
}

func (s *reviveScene) publish() {
	s.t.Helper()
	raw, err := json.Marshal(s.snap)
	if err != nil {
		s.t.Fatal(err)
	}
	s.srv.host = host.NewReader(snapshotWith(s.t, string(raw)))
}

func (s *reviveScene) drain() {
	s.t.Helper()
	for {
		select {
		case req := <-s.exec.got:
			if req.Ask != "" {
				continue
			}
			s.requests = append(s.requests, req)
			if s.exec.failures[req.Kind] != "" {
				continue
			}
			if req.Kind == action.SessionFreeze || req.Kind == action.SessionThaw {
				s.frozen[req.Conversation] = req.Kind == action.SessionFreeze
			}
			if req.Kind == action.SessionResume {
				// Claude resumes silently; a thread of codex goes on in its daemon
				// with no message of the panel's.
				if (req.Device == "reboot recovery" || req.Device == "session wake") && ((!req.Silent && req.Agent != action.ResumeCodex) || req.Text != "") {
					s.t.Errorf("recovery sent an opening message: %+v", req)
				}
				row := store.LivingSession{Conversation: req.Resume, Session: req.Target, CWD: s.dir}
				s.started = append(s.started, row)
				if !s.hold {
					s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: req.Target, SessionID: req.Resume, CWD: s.dir}})
				}
			}
			if req.Kind == action.SessionClose {
				delete(s.frozen, req.Conversation)
				live := s.snap.Sessions[:0]
				for _, row := range s.snap.Sessions {
					if row.SessionID != req.Conversation {
						live = append(live, row)
					}
				}
				s.snap.Sessions = live
			}
			if req.Kind == action.SessionSend && !s.refusePause {
				for i := range s.snap.Sessions {
					if s.snap.Sessions[i].Name != req.Target {
						continue
					}
					switch {
					case strings.Contains(req.Text, `from="pause over"`):
						s.snap.Sessions[i].Pause = nil
					case strings.Contains(req.Text, `from="pause with no end"`):
						s.snap.Sessions[i].Pause = &pauseAlarm{ID: "0123456789abcdef", Name: action.PauseNoEndAlarm, Next: time.Now().Add(time.Hour).Format(time.RFC3339)}
					case strings.Contains(req.Text, `from="pause"`):
						_, tail, _ := strings.Cut(req.Text, `until="`)
						until, _, _ := strings.Cut(tail, `"`)
						s.snap.Sessions[i].Pause = &pauseAlarm{ID: "0123456789abcdef", Name: action.PauseAlarm, Next: until}
					}
				}
			}
		default:
			return
		}
	}
}

func (s *reviveScene) remember(rows []store.LivingSession) {
	s.t.Helper()
	hostID, err := s.srv.db.HostID(s.t.Context(), s.srv.hostName)
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.srv.db.KeepLiving(s.t.Context(), hostID, "old", time.Now().Add(-time.Hour), rows); err != nil {
		s.t.Fatal(err)
	}
}

func TestRecoveryFiltersTheLastBootCensusPG(t *testing.T) {
	s := newReviveScene(t)
	root, child, outside, alive, thread := s.row(1), s.row(2), s.row(3), s.row(4), s.row(5)
	child.Parent = "lead"
	outside.Outside = true
	thread.Agent, thread.Contour = "codex", "personal"
	s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: "renamed", SessionID: alive.Conversation, CWD: s.dir}})
	s.publish()
	rows := []store.LivingSession{root, child, outside, alive, thread}
	s.remember(rows)
	pool, _ := s.srv.db.Pool()
	// The service persists exactly the rows the host supplied, including pauses.
	if err := s.srv.keepLiving(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var count int
	hostID, _ := s.srv.db.HostID(t.Context(), s.srv.hostName)
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_living WHERE boot_id='new' AND host_id=$1`, hostID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("fresh census: %d %v", count, err)
	}
	// A child and a thread of codex come back with the root: only outside
	// sessions and conversations already live are left.
	total, raised, failed := s.r.recover(t.Context(), rows)
	if total != 3 || raised != 3 || len(failed) != 0 {
		t.Fatalf("filtered recovery: %d %d %v", total, raised, failed)
	}
	resumed := map[string]action.Request{}
	for _, req := range s.requests {
		if req.Kind == action.SessionResume {
			resumed[req.Resume] = req
		}
	}
	if _, ok := resumed[child.Conversation]; !ok {
		t.Errorf("the child was not resumed: %+v", s.requests)
	}
	if req, ok := resumed[thread.Conversation]; !ok || req.Agent != action.ResumeCodex || req.Contour != "personal" {
		t.Errorf("the thread of codex was resumed as %+v, want through the daemon of its contour", req)
	}
	profiles, _ := s.srv.db.Profiles(t.Context())
	if _, err := s.srv.db.UpdateProfile(t.Context(), profiles[0].ID, store.ProfileEdit{LaunchSet: map[string]any{"reviveAfterReboot": false}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.r.candidates(t.Context(), rows); err != nil || len(got) != 0 {
		t.Fatalf("disabled contour: %+v %v", got, err)
	}
	unmapped := s.row(10)
	unmapped.ProjectID = 0
	unmapped.ConfigDir = profiles[0].ConfigDir
	if got, err := s.r.candidates(t.Context(), []store.LivingSession{unmapped}); err != nil || len(got) != 0 {
		t.Fatalf("disabled contour without a mapped project: %+v %v", got, err)
	}
	if _, err := s.srv.db.UpdateProject(t.Context(), s.project.ID, store.ProjectEdit{LaunchSet: map[string]any{"reviveAfterReboot": true}}); err != nil {
		t.Fatal(err)
	}
	// The thread above was revived and lives; another one, gone, stands for
	// the place's override.
	gone := s.row(11)
	gone.Agent, gone.Contour = "codex", "personal"
	if got, err := s.r.candidates(t.Context(), []store.LivingSession{gone}); err != nil || len(got) != 1 {
		t.Fatalf("project override: %+v %v", got, err)
	}
}

func TestLivingCensusKeepsParentsAndPausesAndRejectsPartialReadsPG(t *testing.T) {
	s := newReviveScene(t)
	root, kid, thread := s.row(1), s.row(2), s.row(3)
	s.snap.Sessions = []livingRow{
		{LiveSession: host.LiveSession{Name: root.Session, SessionID: root.Conversation, CWD: s.dir, Transport: "stream"}, Pause: &pauseAlarm{ID: "0123456789abcdef", Name: action.PauseNoEndAlarm, Next: time.Now().Add(time.Hour).Format(time.RFC3339)}},
		{LiveSession: host.LiveSession{Name: kid.Session, SessionID: kid.Conversation, CWD: s.dir, Parent: &host.SessionRef{Session: root.Session}}},
		{LiveSession: host.LiveSession{Name: thread.Session, SessionID: thread.Conversation, CWD: s.dir, Agent: "codex"}, Profile: "work"},
	}
	s.publish()
	if err := s.srv.keepLiving(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.srv.db.LivingConversation(t.Context(), hostID, root.Conversation)
	if err != nil || kept == nil || !strings.Contains(string(kept.Pause), "pause-no-end") || kept.ProjectID != s.project.ID || kept.Transport != "stream" {
		t.Fatalf("the saved pause or place: %+v %v", kept, err)
	}
	child, err := s.srv.db.LivingConversation(t.Context(), hostID, kid.Conversation)
	if err != nil || child == nil || child.ParentConversation != root.Conversation {
		t.Fatalf("the saved parent: %+v %v", child, err)
	}
	// A thread of codex keeps the contour its home is named by, which its
	// daemon is found by, though its directory belongs to a mapped project.
	saved, err := s.srv.db.LivingConversation(t.Context(), hostID, thread.Conversation)
	if err != nil || saved == nil || saved.Contour != "work" || saved.ProjectID != s.project.ID {
		t.Fatalf("the saved thread of codex: %+v %v", saved, err)
	}
	good := s.snap
	for _, change := range []func(*livingSnapshot){
		func(s *livingSnapshot) { s.At = 0 }, func(s *livingSnapshot) { s.At -= 60 }, func(s *livingSnapshot) { s.BootID = "" },
		func(s *livingSnapshot) { s.Notes = []string{"the collector failed"} }, func(s *livingSnapshot) { s.Sessions = nil },
	} {
		s.snap = good
		change(&s.snap)
		s.publish()
		if err := s.srv.keepLiving(t.Context(), time.Now()); err == nil {
			t.Fatalf("an incomplete census replaced the live list: %+v", s.snap)
		}
	}
	s.snap = good
	s.snap.At++
	s.snap.Sessions = s.snap.Sessions[:1]
	s.snap.Sessions[0].Pause = nil
	s.snap.Sessions[0].Name = "renamed"
	s.publish()
	if err := s.srv.keepLiving(t.Context(), time.Now().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	kept, err = s.srv.db.LivingConversation(t.Context(), hostID, root.Conversation)
	if err != nil || kept == nil || kept.Session != "renamed" || len(kept.Pause) != 0 {
		t.Fatalf("the updated census: %+v %v", kept, err)
	}
}

func TestRecoveryDoesNotConfuseAReusedSessionNamePG(t *testing.T) {
	s := newReviveScene(t)
	row := s.row(1)
	s.remember([]store.LivingSession{row})
	s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: row.Session, SessionID: s.row(9).Conversation, CWD: s.dir}})
	s.publish()
	total, raised, failed := s.r.recover(t.Context(), []store.LivingSession{row})
	if total != 1 || raised != 1 || len(failed) != 0 || len(s.started) != 1 || s.started[0].Conversation != row.Conversation {
		t.Fatalf("a reused name hid its previous conversation: %d %d %v", total, raised, failed)
	}
}

func TestRecoveryWaitsForTheBatchAndHeadroomPG(t *testing.T) {
	s := newReviveScene(t)
	s.hold = true
	rows := []store.LivingSession{}
	for i := 1; i <= 7; i++ {
		rows = append(rows, s.row(i))
	}
	s.remember(rows)
	probes := 0
	s.measure = func() *action.Headroom {
		room := &action.Headroom{BootID: "new", High: 1000, Measure: heavy.Measure{Available: 1000}}
		if len(s.started) == 0 && probes == 0 {
			probes++
			room.Measure.MemoryFull = 20
			return room
		}
		if len(s.started) == 5 {
			if len(s.snap.Sessions) != 5 {
				t.Error("another batch was admitted before the previous one became live")
			}
			if probes == 1 {
				probes++
				room.Measure.Slice = 900
				return room
			}
		}
		return room
	}
	baseRead := s.r.read
	s.r.read = func(now time.Time) (livingSnapshot, error) {
		snap, err := baseRead(now)
		if len(s.started) == 5 && len(s.snap.Sessions) == 0 && s.reads >= 9 {
			for _, row := range s.started {
				s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: row.Session, SessionID: row.Conversation, CWD: s.dir}})
			}
			s.hold = false
			s.publish()
			snap = s.snap
		}
		return snap, err
	}
	total, raised, failed := s.r.recover(t.Context(), rows)
	if total != 7 || raised != 7 || len(failed) != 0 || len(s.started) != 7 || probes != 2 {
		t.Fatalf("batches: total %d raised %d started %d pressure probes %d failed %v", total, raised, len(s.started), probes, failed)
	}
	var journaled int
	pool, _ := s.srv.db.Pool()
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM actions WHERE kind='session.resume' AND device_name='reboot recovery' AND result='ok' AND id>$1`, s.journalFrom).Scan(&journaled); err != nil || journaled != 7 {
		t.Fatalf("recovery journal: %d %v", journaled, err)
	}
}

func TestRecoveryStopsWhenABatchStaysDeadPG(t *testing.T) {
	s := newReviveScene(t)
	s.hold = true
	rows := []store.LivingSession{}
	for i := 1; i <= 6; i++ {
		rows = append(rows, s.row(i))
	}
	s.remember(rows)
	total, raised, failed := s.r.recover(t.Context(), rows)
	if total != 6 || raised != 0 || len(failed) != 6 || len(s.started) != 5 {
		t.Fatalf("dead batch: %d %d %v, starts %d", total, raised, failed, len(s.started))
	}
}

func TestRecoveryStopsWhenHostPressureDoesNotFallPG(t *testing.T) {
	for _, pressure := range []string{"available", "slice", "psi"} {
		t.Run(pressure, func(t *testing.T) {
			s := newReviveScene(t)
			s.measure = func() *action.Headroom {
				room := &action.Headroom{BootID: "new", High: 1000, Measure: heavy.Measure{Available: 1000}}
				switch pressure {
				case "available":
					room.Measure.Available = 0
				case "slice":
					room.Measure.Slice = 900
				case "psi":
					room.Measure.MemoryFull = 5
				}
				return room
			}
			_, raised, failed := s.r.recover(t.Context(), []store.LivingSession{s.row(1)})
			if raised != 0 || len(failed) != 1 || len(s.started) != 0 || !strings.Contains(failed[0], "headroom did not recover") {
				t.Fatalf("host pressure: %d %v, starts %d", raised, failed, len(s.started))
			}
		})
	}
}

func TestRecoveryRestoresEveryKindOfPausePG(t *testing.T) {
	for _, kind := range []string{"future", "expired", "no end", "no process alarm"} {
		t.Run(kind, func(t *testing.T) {
			s := newReviveScene(t)
			row := s.row(1)
			alarm := pauseAlarm{ID: "old-alarm", Name: action.PauseAlarm, Next: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
			switch kind {
			case "expired":
				alarm.Next = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
			case "no end":
				alarm.Name = action.PauseNoEndAlarm
			case "no process alarm":
				s.refusePause = true
			}
			row.Pause, _ = json.Marshal(alarm)

			s.remember([]store.LivingSession{row})
			total, raised, failed := s.r.recover(t.Context(), []store.LivingSession{row})
			s.drain()
			if total != 1 || raised != 1 || len(failed) != 0 {
				t.Fatalf("pause recovery: %d %d %v", total, raised, failed)
			}
			if len(s.requests) != 2 || s.requests[0].Kind != action.SessionResume || s.requests[1].Kind != action.SessionSend {
				t.Fatalf("pause actions: %+v", s.requests)
			}
			text := s.requests[1].Text
			switch kind {
			case "future":
				if !strings.Contains(text, `until="`+alarm.Next+`"`) {
					t.Fatal(text)
				}
			case "expired":
				if !strings.Contains(text, `from="pause over"`) || strings.Contains(text, "alarm_set") {
					t.Fatalf("expired pause did not Continue: %s", text)
				}
			case "no end":
				if !strings.Contains(text, `from="pause with no end"`) {
					t.Fatal(text)
				}
			}
			pool, _ := s.srv.db.Pool()
			var resume bool
			if err := pool.QueryRow(t.Context(), `SELECT (params->>'resume')::boolean FROM actions WHERE kind='project.pause' ORDER BY id DESC LIMIT 1`).Scan(&resume); err != nil || resume != (kind == "expired") {
				t.Fatalf("pause journal: resume %v %v", resume, err)
			}
		})
	}
}

func TestArchivedChildResumesUnderItsLiveParentPG(t *testing.T) {
	for _, state := range []string{"live", "dead", "name reused"} {
		t.Run(state, func(t *testing.T) {
			s := newReviveScene(t)
			row := s.row(1)
			row.Parent = "lead"
			row.ParentConversation = s.row(2).Conversation
			s.remember([]store.LivingSession{row})
			if state != "dead" {
				id := row.ParentConversation
				if state == "name reused" {
					id = s.row(3).Conversation
				}
				s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: "lead", SessionID: id, CWD: s.dir}})
			}
			s.publish()
			w := post(t, s.srv, fmt.Sprintf(`{"kind":"session.resume","target":"lab-1","params":{"session":%q}}`, row.Conversation))
			if w.Code != http.StatusOK {
				t.Fatalf("resume: %d %s", w.Code, w.Body.String())
			}
			req := <-s.exec.got
			parent := ""
			if state == "live" {
				parent = "lead"
			}
			if req.Project == nil || req.Project.Parent != parent {
				t.Fatalf("resumed child: %+v", req.Project)
			}
			if state != "live" && !strings.Contains(w.Body.String(), "resumed without a parent") {
				t.Fatalf("the missing parent was not reported: %s", w.Body.String())
			}
		})
	}
}

func TestArchivedCodexChildResumesUnderItsLiveParentPG(t *testing.T) {
	s := newReviveScene(t)
	row := s.row(1)
	row.Agent = "codex"
	row.Parent = "lead"
	row.ParentConversation = s.row(2).Conversation
	s.remember([]store.LivingSession{row})
	s.snap.Sessions = append(s.snap.Sessions, livingRow{LiveSession: host.LiveSession{Name: "lead", SessionID: row.ParentConversation, CWD: s.dir}})
	s.publish()
	w := post(t, s.srv, fmt.Sprintf(`{"kind":"session.resume","target":%q,"params":{"session":%q,"agent":"codex","contour":"work"}}`, row.Session, row.Conversation))
	if w.Code != http.StatusOK {
		t.Fatalf("codex resume: %d %s", w.Code, w.Body.String())
	}
	if req := <-s.exec.got; req.Parent != "lead" {
		t.Fatalf("codex resume lost its parent: %+v", req)
	}
}

func TestRunRevivalMarksFinishPG(t *testing.T) {
	finishedAt := func(t *testing.T, srv *Server, hostID int, boot string) *time.Time {
		t.Helper()
		pool, _ := srv.db.Pool()
		var finished *time.Time
		if err := pool.QueryRow(t.Context(), `SELECT revival_finished_at FROM session_boots WHERE host_id=$1 AND boot_id=$2`, hostID, boot).Scan(&finished); err != nil {
			t.Fatalf("querying revival_finished_at for %s: %v", boot, err)
		}
		return finished
	}

	t.Run("finished without failures", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		row1 := s.row(1)
		s.remember([]store.LivingSession{row1})
		s.snap = livingSnapshot{
			BootID:   "boot-ok",
			At:       time.Now().Unix(),
			Sessions: []livingRow{{LiveSession: host.LiveSession{Name: row1.Session, SessionID: row1.Conversation, CWD: s.dir}}},
		}
		s.publish()
		s.exec.resp = action.Response{
			OK:       true,
			Headroom: &action.Headroom{BootID: "boot-ok", High: 1000, Measure: heavy.Measure{Available: 1000}},
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		s.srv.runRevival(ctx, reviveConfig{Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5, Wait: 35 * time.Millisecond, Alive: 35 * time.Millisecond, Poll: time.Millisecond})

		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		if finishedAt(t, s.srv, hostID, "boot-ok") == nil {
			t.Fatal("revival_finished_at is NULL after completed recovery")
		}
	})

	t.Run("finished with failures", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		row1, row2 := s.row(1), s.row(2)
		s.remember([]store.LivingSession{row1, row2})
		s.snap = livingSnapshot{
			BootID:   "boot-fail",
			At:       time.Now().Unix(),
			Sessions: []livingRow{{LiveSession: host.LiveSession{Name: row1.Session, SessionID: row1.Conversation, CWD: s.dir}}},
		}
		s.publish()
		s.exec.resp = action.Response{
			OK:       true,
			Headroom: &action.Headroom{BootID: "boot-fail", High: 1000, Measure: heavy.Measure{Available: 1000}},
		}
		s.exec.failures = map[action.Kind]string{action.SessionResume: "resume refused"}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		s.srv.runRevival(ctx, reviveConfig{Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5, Wait: 35 * time.Millisecond, Alive: 35 * time.Millisecond, Poll: time.Millisecond})

		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		if finishedAt(t, s.srv, hostID, "boot-fail") == nil {
			t.Fatal("revival_finished_at is NULL after recovery with failures")
		}
		if _, err := s.srv.db.KeepLiving(t.Context(), hostID, "boot-after-fail", time.Now().Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.srv.db.ClaimRevival(t.Context(), hostID, "boot-after-fail")
		if err != nil || !claimed || len(rows) != 1 || rows[0].Conversation != row1.Conversation {
			t.Fatalf("finished boot with failures carried over row2: %+v claimed=%v err=%v", rows, claimed, err)
		}
	})

	t.Run("interrupted by context cancellation", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		row1, row2 := s.row(1), s.row(2)
		s.remember([]store.LivingSession{row1, row2})
		s.snap = livingSnapshot{BootID: "boot-cut", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.publish()
		s.exec.resp = action.Response{
			OK:       true,
			Headroom: &action.Headroom{BootID: "boot-cut", High: 1000, Measure: heavy.Measure{Available: 1000, MemoryFull: 20}},
		}

		runCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			s.srv.runRevival(runCtx, reviveConfig{Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5, Wait: time.Minute, Alive: time.Minute, Poll: time.Millisecond})
			close(done)
		}()

		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		seenHeadroom := 0
		for seenHeadroom < 2 {
			select {
			case req := <-s.exec.got:
				if req.Ask == action.AskHeadroom {
					seenHeadroom++
				}
			case <-timeout.C:
				t.Fatal("timed out waiting for recovery capacity probe")
			}
		}
		cancel()
		for {
			select {
			case <-done:
				goto stopped
			case <-s.exec.got:
			case <-timeout.C:
				t.Fatal("runRevival did not stop after cancellation")
			}
		}
	stopped:

		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		pool, _ := s.srv.db.Pool()
		var claimed bool
		var finished *time.Time
		if err := pool.QueryRow(t.Context(), `SELECT claimed, revival_finished_at FROM session_boots WHERE host_id=$1 AND boot_id='boot-cut'`, hostID).Scan(&claimed, &finished); err != nil {
			t.Fatal(err)
		}
		if !claimed || finished != nil {
			t.Fatalf("boot-cut state = (claimed=%v, finished=%v), want (true, nil)", claimed, finished)
		}
		if _, _, again, err := s.srv.db.ClaimRevival(t.Context(), hostID, "boot-cut"); err != nil || again {
			t.Fatalf("second claim on boot-cut = (%v, %v), want (false, nil)", again, err)
		}
		if _, err := s.srv.db.KeepLiving(t.Context(), hostID, "boot-next", time.Now().Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, nextClaimed, err := s.srv.db.ClaimRevival(t.Context(), hostID, "boot-next")
		if err != nil || !nextClaimed || len(rows) != 2 {
			t.Fatalf("boot-next after interrupted boot-cut: %+v claimed=%v err=%v", rows, nextClaimed, err)
		}
	})
}

func TestRunRevivalDelayAndAtOncePG(t *testing.T) {
	finishedAt := func(t *testing.T, srv *Server, hostID int, boot string) *time.Time {
		t.Helper()
		pool, _ := srv.db.Pool()
		var finished *time.Time
		if err := pool.QueryRow(t.Context(), `SELECT revival_finished_at FROM session_boots WHERE host_id=$1 AND boot_id=$2`, hostID, boot).Scan(&finished); err != nil {
			t.Fatalf("querying revival_finished_at for %s: %v", boot, err)
		}
		return finished
	}
	attemptedMap := func(t *testing.T, srv *Server, hostID int, boot string) map[string]bool {
		t.Helper()
		pool, _ := srv.db.Pool()
		rows, err := pool.Query(t.Context(), `SELECT conversation, attempted_at IS NOT NULL FROM session_revivals WHERE host_id=$1 AND boot_id=$2`, hostID, boot)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var conv string
			var attempted bool
			if err := rows.Scan(&conv, &attempted); err != nil {
				t.Fatal(err)
			}
			out[conv] = attempted
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	startRun := func(t *testing.T, s *reviveScene, boot string, delay time.Duration, initialUptime time.Duration) (ctx context.Context, cancel context.CancelFunc, done chan struct{}, mu *sync.Mutex, uptime, polls *atomic.Int64) {
		t.Helper()
		var lock sync.Mutex
		var up, cnt atomic.Int64
		up.Store(int64(initialUptime))
		baseRead := s.r.read
		r := &reviver{
			srv: s.srv,
			config: reviveConfig{
				Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5,
				Wait: time.Second, Alive: time.Second, Poll: time.Millisecond, Delay: delay,
			},
			read: func(now time.Time) (livingSnapshot, error) {
				lock.Lock()
				defer lock.Unlock()
				return baseRead(now)
			},
			measure: func(context.Context) (*action.Headroom, error) {
				cnt.Add(1)
				lock.Lock()
				s.drain()
				lock.Unlock()
				return &action.Headroom{
					BootID:  boot,
					Uptime:  time.Duration(up.Load()),
					High:    1000,
					Measure: heavy.Measure{Available: 1000},
				}, nil
			},
		}
		runCtx, cancelFn := context.WithCancel(t.Context())
		doneCh := make(chan struct{})
		go func() {
			s.srv.runRevivalWith(runCtx, r)
			close(doneCh)
		}()
		return runCtx, cancelFn, doneCh, &lock, &up, &cnt
	}
	waitUntil := func(t *testing.T, msg string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for: %s", msg)
	}
	waitDone := func(t *testing.T, done chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("runRevivalWith did not exit")
		}
	}

	t.Run("waits for host uptime before resuming normal sessions", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		r1, r2 := s.row(1), s.row(2)
		s.remember([]store.LivingSession{r1, r2})
		s.snap = livingSnapshot{BootID: "boot-wait", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.publish()

		_, cancel, done, mu, uptime, polls := startRun(t, s, "boot-wait", 10*time.Minute, 2*time.Minute)
		defer cancel()

		waitUntil(t, "uptime wait polling", func() bool { return polls.Load() >= 4 })
		mu.Lock()
		startedBefore := len(s.started)
		mu.Unlock()
		if startedBefore != 0 {
			t.Fatalf("sessions started before uptime reached delay: %d", startedBefore)
		}
		if !s.srv.pauseMu.TryLock() {
			t.Fatal("pauseMu remained locked while waiting for host uptime")
		}
		s.srv.pauseMu.Unlock()
		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		if finishedAt(t, s.srv, hostID, "boot-wait") != nil {
			t.Fatal("revival_finished_at set before uptime wait finished")
		}

		uptime.Store(int64(10 * time.Minute))
		waitDone(t, done)

		mu.Lock()
		startedAfter := len(s.started)
		mu.Unlock()
		if startedAfter != 2 {
			t.Fatalf("started after threshold = %d, want 2", startedAfter)
		}
		if finishedAt(t, s.srv, hostID, "boot-wait") == nil {
			t.Fatal("revival_finished_at is NULL after completing delayed recovery")
		}
	})

	t.Run("reviveAtOnce root starts before threshold while its child waits", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		if _, err := s.srv.db.UpdateProject(t.Context(), s.project.ID, store.ProjectEdit{LaunchSet: map[string]any{"reviveAtOnce": true}}); err != nil {
			t.Fatal(err)
		}
		profiles, err := s.srv.db.Profiles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		otherName, otherDir := "other", filepath.Join(filepath.Dir(s.dir), "other")
		if err := os.MkdirAll(otherDir, 0o755); err != nil {
			t.Fatal(err)
		}
		otherProj, err := s.srv.db.CreateProject(t.Context(), profiles[0].Groups[0].ID, store.ProjectEdit{
			Name: &otherName, Path: &otherDir, Launch: json.RawMessage(`{"reviveAtOnce":false}`),
		})
		if err != nil {
			t.Fatal(err)
		}

		lead := s.row(1)
		lead.Busy = true
		kid := s.row(2)
		kid.Parent = lead.Session
		kid.ParentConversation = lead.Conversation
		worker := s.row(3)
		worker.ProjectID = otherProj.ID
		worker.CWD = otherDir

		s.remember([]store.LivingSession{lead, kid, worker})
		s.snap = livingSnapshot{BootID: "boot-phases", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.publish()

		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		_, cancel, done, mu, uptime, polls := startRun(t, s, "boot-phases", 10*time.Minute, time.Minute)
		defer cancel()

		waitUntil(t, "phase 1 root started and waitDelay polling", func() bool {
			mu.Lock()
			n := len(s.started)
			mu.Unlock()
			return n == 1 && polls.Load() >= 4
		})
		basePolls := polls.Load()
		waitUntil(t, "more polls while waiting below threshold", func() bool { return polls.Load() >= basePolls+3 })

		mu.Lock()
		phase1 := append([]store.LivingSession(nil), s.started...)
		mu.Unlock()
		if len(phase1) != 1 || phase1[0].Conversation != lead.Conversation {
			t.Fatalf("phase 1 started = %+v, want only %s", phase1, lead.Conversation)
		}
		mu.Lock()
		leadSends := 0
		for _, req := range s.requests {
			if req.Kind == action.SessionSend && req.Target == lead.Session && action.IsPanelMessage(req.Text) {
				leadSends++
			}
		}
		mu.Unlock()
		if leadSends != 1 {
			t.Fatalf("a root revived at once mid-turn got %d continuation messages before the threshold, want 1", leadSends)
		}
		attempts := attemptedMap(t, s.srv, hostID, "boot-phases")
		if !attempts[lead.Conversation] || attempts[kid.Conversation] || attempts[worker.Conversation] {
			t.Fatalf("attempts mid-wait = %+v, want only lead true", attempts)
		}
		if finishedAt(t, s.srv, hostID, "boot-phases") != nil {
			t.Fatal("revival_finished_at set before phase 2")
		}

		uptime.Store(int64(10 * time.Minute))
		waitDone(t, done)

		mu.Lock()
		all := append([]store.LivingSession(nil), s.started...)
		mu.Unlock()
		if len(all) != 3 {
			t.Fatalf("total started = %d, want 3 (%+v)", len(all), all)
		}
		if finishedAt(t, s.srv, hostID, "boot-phases") == nil {
			t.Fatal("revival_finished_at is NULL after phase 2")
		}
	})

	t.Run("service restart mid-wait resumes only unattempted sessions", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		if _, err := s.srv.db.UpdateProject(t.Context(), s.project.ID, store.ProjectEdit{LaunchSet: map[string]any{"reviveAtOnce": true}}); err != nil {
			t.Fatal(err)
		}
		profiles, err := s.srv.db.Profiles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		otherName, otherDir := "other", filepath.Join(filepath.Dir(s.dir), "other")
		if err := os.MkdirAll(otherDir, 0o755); err != nil {
			t.Fatal(err)
		}
		otherProj, err := s.srv.db.CreateProject(t.Context(), profiles[0].Groups[0].ID, store.ProjectEdit{
			Name: &otherName, Path: &otherDir, Launch: json.RawMessage(`{"reviveAtOnce":false}`),
		})
		if err != nil {
			t.Fatal(err)
		}

		lead := s.row(1)
		kid := s.row(2)
		kid.Parent = lead.Session
		kid.ParentConversation = lead.Conversation
		worker := s.row(3)
		worker.ProjectID = otherProj.ID
		worker.CWD = otherDir

		s.remember([]store.LivingSession{lead, kid, worker})
		s.snap = livingSnapshot{BootID: "boot-restart", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.publish()

		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}

		_, cancel1, done1, mu1, _, polls1 := startRun(t, s, "boot-restart", 10*time.Minute, time.Minute)
		waitUntil(t, "phase 1 finished and phase 2 waiting", func() bool {
			mu1.Lock()
			n := len(s.started)
			mu1.Unlock()
			if n != 1 || polls1.Load() < 4 {
				return false
			}
			if !s.srv.pauseMu.TryLock() {
				return false
			}
			s.srv.pauseMu.Unlock()
			return true
		})
		cancel1()
		waitDone(t, done1)

		attempts := attemptedMap(t, s.srv, hostID, "boot-restart")
		if !attempts[lead.Conversation] || attempts[kid.Conversation] || attempts[worker.Conversation] {
			t.Fatalf("attempts after run 1 = %+v", attempts)
		}
		if finishedAt(t, s.srv, hostID, "boot-restart") != nil {
			t.Fatal("revival_finished_at set after interrupted run 1")
		}

		// Clear live snapshot so lead is absent from census: run 2 must still skip
		// lead because attempted_at is already recorded.
		s.snap = livingSnapshot{BootID: "boot-restart", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.started = nil
		s.publish()

		_, cancel2, done2, mu2, uptime2, polls2 := startRun(t, s, "boot-restart", 10*time.Minute, 3*time.Minute)
		defer cancel2()
		waitUntil(t, "run 2 polling below threshold", func() bool { return polls2.Load() >= 4 })
		mu2.Lock()
		before2 := len(s.started)
		mu2.Unlock()
		if before2 != 0 {
			t.Fatalf("run 2 started %d sessions below threshold", before2)
		}

		uptime2.Store(int64(10 * time.Minute))
		waitDone(t, done2)

		mu2.Lock()
		resumed2 := append([]store.LivingSession(nil), s.started...)
		mu2.Unlock()
		if len(resumed2) != 2 {
			t.Fatalf("run 2 resumed %d sessions (%+v), want only kid and worker", len(resumed2), resumed2)
		}
		for _, r := range resumed2 {
			if r.Conversation == lead.Conversation {
				t.Fatalf("run 2 re-resumed lead despite attempted_at")
			}
		}
		attempts = attemptedMap(t, s.srv, hostID, "boot-restart")
		if !attempts[lead.Conversation] || !attempts[kid.Conversation] || !attempts[worker.Conversation] {
			t.Fatalf("attempts after run 2 = %+v, want all true", attempts)
		}
		if finishedAt(t, s.srv, hostID, "boot-restart") == nil {
			t.Fatal("revival_finished_at is NULL after run 2 completed")
		}

		s.started = nil
		s.snap.Sessions = []livingRow{}
		s.publish()
		_, cancel3, done3, mu3, _, _ := startRun(t, s, "boot-restart", 10*time.Minute, 15*time.Minute)
		defer cancel3()
		waitDone(t, done3)
		mu3.Lock()
		resumed3 := len(s.started)
		mu3.Unlock()
		if resumed3 != 0 {
			t.Fatalf("run 3 after finished boot resumed %d sessions", resumed3)
		}
	})

	t.Run("delay zero resumes everything immediately", func(t *testing.T) {
		s := newReviveScene(t)
		s.srv.push = notify.New(nil, "")
		s.remember([]store.LivingSession{s.row(1), s.row(2)})
		s.snap = livingSnapshot{BootID: "boot-zero", At: time.Now().Unix(), Sessions: []livingRow{}}
		s.publish()

		_, cancel, done, mu, _, _ := startRun(t, s, "boot-zero", 0, 0)
		defer cancel()
		waitDone(t, done)

		mu.Lock()
		started := len(s.started)
		mu.Unlock()
		if started != 2 {
			t.Fatalf("delay=0 started %d sessions, want 2", started)
		}
		hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
		if err != nil {
			t.Fatal(err)
		}
		if finishedAt(t, s.srv, hostID, "boot-zero") == nil {
			t.Fatal("revival_finished_at is NULL after delay=0 recovery")
		}
	})
}

func TestLivingCensusCapturesActivityStepAndWorkPG(t *testing.T) {
	s := newReviveScene(t)
	busyRow, bgRow, waitRow, permRow, quietRow := s.row(1), s.row(2), s.row(3), s.row(4), s.row(5)
	bgRow.Agent = "codex"
	s.snap.Sessions = []livingRow{
		{
			LiveSession: host.LiveSession{Name: busyRow.Session, SessionID: busyRow.Conversation, CWD: s.dir, Transport: "stream"},
			Status:      "busy",
			Checklist: &livingChecklist{Items: []struct {
				Text   string `json:"text"`
				Status string `json:"status"`
			}{
				{Text: "check logs", Status: "done"},
				{Text: "  deploy staging ", Status: "active"},
			}},
			Work: json.RawMessage(`{"tasks":1,"agents":1,"names":["build server","reviewer-agent"]}`),
		},
		{
			LiveSession: host.LiveSession{Name: bgRow.Session, SessionID: bgRow.Conversation, CWD: s.dir, Agent: "codex"},
			Profile:     "work",
			Status:      "busy",
			TurnOver:    true,
			Work:        json.RawMessage(`{"tasks":1,"agents":0,"observers":1,"names":["watch CI"]}`),
			Processes:   2,
		},
		{
			LiveSession: host.LiveSession{Name: waitRow.Session, SessionID: waitRow.Conversation, CWD: s.dir, Transport: "stream"},
			Status:      "waiting",
			Ask:         json.RawMessage(`{"text":"Which env?"}`),
		},
		{
			LiveSession: host.LiveSession{Name: permRow.Session, SessionID: permRow.Conversation, CWD: s.dir, Transport: "stream"},
			Status:      "busy",
			Permission:  json.RawMessage(`{"tool":"Bash"}`),
		},
		{
			LiveSession: host.LiveSession{Name: quietRow.Session, SessionID: quietRow.Conversation, CWD: s.dir, Transport: "stream"},
			Status:      "idle",
			Work:        json.RawMessage(`{"tasks":1,"wakes":1,"alarms":1}`),
		},
	}
	s.publish()
	if err := s.srv.keepLiving(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	hostID, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	mustLiving := func(conv string) *store.LivingSession {
		t.Helper()
		got, err := s.srv.db.LivingConversation(t.Context(), hostID, conv)
		if err != nil || got == nil {
			t.Fatalf("LivingConversation(%s) = %+v, %v", conv, got, err)
		}
		return got
	}
	gotBusy := mustLiving(busyRow.Conversation)
	if !gotBusy.Busy || gotBusy.Waiting || gotBusy.ActiveStep != "deploy staging" ||
		!slices.Equal(gotBusy.Work, []string{"build server", "reviewer-agent"}) {
		t.Fatalf("busy row saved %+v", gotBusy)
	}
	gotBG := mustLiving(bgRow.Conversation)
	if gotBG.Busy || gotBG.Waiting || gotBG.ActiveStep != "" ||
		!slices.Equal(gotBG.Work, []string{"watch CI", "2 background terminals"}) {
		t.Fatalf("turnOver bg row saved %+v", gotBG)
	}
	gotWait := mustLiving(waitRow.Conversation)
	if !gotWait.Waiting || gotWait.Busy {
		t.Fatalf("waiting ask row saved %+v", gotWait)
	}
	gotPerm := mustLiving(permRow.Conversation)
	if !gotPerm.Waiting || gotPerm.Busy {
		t.Fatalf("waiting permission row saved %+v", gotPerm)
	}
	gotQuiet := mustLiving(quietRow.Conversation)
	if gotQuiet.Busy || gotQuiet.Waiting || len(gotQuiet.Work) != 0 {
		t.Fatalf("quiet wake-only row saved %+v", gotQuiet)
	}
}

func TestRecoveryContinuesInterruptedAndSkipsQuietAndWaitingPG(t *testing.T) {
	s := newReviveScene(t)
	seenAt := time.Date(2026, 5, 1, 14, 35, 0, 0, time.Local)
	stamp := seenAt.Local().Format("15:04 (UTC-07:00)")
	tTrue, tFalse := true, false

	midTurn := s.row(1)
	midTurn.Busy = true
	midTurn.ActiveStep = "ship release"
	midTurn.Work = []string{"make check"}
	midTurn.SeenAt = seenAt

	bgOnly := s.row(2)
	bgOnly.Work = []string{"ci watcher"}
	bgOnly.SeenAt = seenAt

	quiet := s.row(3)

	waiting := s.row(4)
	waiting.Busy = true
	waiting.Waiting = true
	waiting.Work = []string{"bg"}

	paused := s.row(5)
	paused.Busy = true
	paused.Pause, _ = json.Marshal(pauseAlarm{
		ID:   "old-alarm",
		Name: action.PauseNoEndAlarm,
		Next: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})

	saved := s.row(6)
	saved.ShutdownSaved = &tTrue
	saved.SeenAt = seenAt

	unsaved := s.row(7)
	unsaved.Busy = true
	unsaved.ShutdownSaved = &tFalse
	unsaved.SeenAt = seenAt

	rows := []store.LivingSession{midTurn, bgOnly, quiet, waiting, paused, saved, unsaved}
	s.remember(rows)

	total, raised, failed := s.r.recover(t.Context(), rows)
	s.drain()
	if total != 7 || raised != 7 || len(failed) != 0 {
		t.Fatalf("recovery counts = total:%d raised:%d failed:%v", total, raised, failed)
	}

	sends := map[string][]action.Request{}
	for _, req := range s.requests {
		if req.Kind == action.SessionSend {
			sends[req.Target] = append(sends[req.Target], req)
		}
	}

	if got := sends[midTurn.Session]; len(got) != 1 {
		t.Fatalf("midTurn sends = %+v, want 1", got)
	} else {
		if got[0].Device != "reboot recovery" || !action.IsPanelMessage(got[0].Text) {
			t.Fatalf("midTurn send origin/envelope unexpected: %+v", got[0])
		}
		for _, want := range []string{
			`<panel-message from="reboot recovery">`,
			"interrupted mid-turn by a host shutdown at " + stamp + ".",
			"Active checklist step: ship release.",
			"make check",
			"Check the state and continue from where you stopped.",
		} {
			if !strings.Contains(got[0].Text, want) {
				t.Errorf("midTurn continuation missing %q:\n%s", want, got[0].Text)
			}
		}
	}

	if got := sends[bgOnly.Session]; len(got) != 1 ||
		!strings.Contains(got[0].Text, "interrupted by a host shutdown at "+stamp) ||
		!strings.Contains(got[0].Text, "ci watcher") {
		t.Fatalf("bgOnly sends = %+v", got)
	}
	if len(sends[quiet.Session]) != 0 {
		t.Errorf("quiet session received unexpected send: %+v", sends[quiet.Session])
	}
	if len(sends[waiting.Session]) != 0 {
		t.Errorf("waiting session received unexpected send: %+v", sends[waiting.Session])
	}
	if got := sends[paused.Session]; len(got) != 1 ||
		!strings.Contains(got[0].Text, `from="pause with no end"`) ||
		strings.Contains(got[0].Text, `from="reboot recovery"`) {
		t.Fatalf("paused session sends = %+v", got)
	}
	if got := sends[saved.Session]; len(got) != 1 ||
		!strings.Contains(got[0].Text, "saved its state before the planned host shutdown") {
		t.Fatalf("saved shutdown session sends = %+v", got)
	}
	if got := sends[unsaved.Session]; len(got) != 1 ||
		!strings.Contains(got[0].Text, "before it finished saving.") {
		t.Fatalf("unsaved shutdown session sends = %+v", got)
	}
}

func TestKeepLivingRepeatedLateAndServiceRestartPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	const (
		convA    = "91111111-1111-4111-8111-111111111111"
		convB    = "92222222-2222-4222-8222-222222222222"
		convLate = "93333333-3333-4333-8333-333333333333"
		accHome  = "/home/u/.aacpanel/contours/work/claude/accounts/one"
		boot1    = "restart-boot-1"
		boot2    = "restart-boot-2"
	)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_living WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_boots WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM account_spans WHERE conversation IN ($1,$2,$3)`, convA, convB, convLate)
	})
	// Isolate from earlier package tests that share the same hostName.
	if _, err := pool.Exec(ctx, `DELETE FROM session_living WHERE host_id=$1`, hostID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM session_boots WHERE host_id=$1`, hostID); err != nil {
		t.Fatal(err)
	}

	type rowVer struct{ xmin, ctid string }
	livingMap := func(boot string) map[string]struct {
		v    rowVer
		live bool
	} {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT conversation, xmin::text, ctid::text, live FROM session_living WHERE host_id=$1 AND boot_id=$2`, hostID, boot)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]struct {
			v    rowVer
			live bool
		}{}
		for rows.Next() {
			var id string
			var r struct {
				v    rowVer
				live bool
			}
			if err := rows.Scan(&id, &r.v.xmin, &r.v.ctid, &r.live); err != nil {
				t.Fatal(err)
			}
			out[id] = r
		}
		return out
	}
	bootVer := func(boot string) rowVer {
		t.Helper()
		var v rowVer
		if err := pool.QueryRow(ctx, `SELECT xmin::text, ctid::text FROM session_boots WHERE host_id=$1 AND boot_id=$2`, hostID, boot).Scan(&v.xmin, &v.ctid); err != nil {
			t.Fatal(err)
		}
		return v
	}
	spanMap := func() map[string]rowVer {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT conversation, xmin::text, ctid::text FROM account_spans WHERE conversation IN ($1,$2,$3)`, convA, convB, convLate)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]rowVer{}
		for rows.Next() {
			var id string
			var v rowVer
			if err := rows.Scan(&id, &v.xmin, &v.ctid); err != nil {
				t.Fatal(err)
			}
			out[id] = v
		}
		return out
	}
	publish := func(srv *Server, boot string, at time.Time, sessions string) {
		t.Helper()
		srv.host = hostWith(t, `{"bootId":"`+boot+`","sessionsAt":`+strconv.FormatInt(at.Unix(), 10)+`,"sessions":[`+sessions+`]}`)
	}
	sessJSON := func(name, id string) string {
		return `{"session":"` + name + `","sessionId":"` + id + `","cwd":"` + sc.dir + `","configDir":"` + accHome + `"}`
	}
	assertUntouched := func(label, boot string, bBefore rowVer, lBefore map[string]struct {
		v    rowVer
		live bool
	}, sBefore map[string]rowVer) {
		t.Helper()
		if bAfter := bootVer(boot); bAfter != bBefore {
			t.Fatalf("%s touched session_boots: before=%+v after=%+v", label, bBefore, bAfter)
		}
		lAfter := livingMap(boot)
		if len(lAfter) != len(lBefore) {
			t.Fatalf("%s changed session_living count: before=%d after=%d", label, len(lBefore), len(lAfter))
		}
		for id, v := range lBefore {
			if lAfter[id] != v {
				t.Fatalf("%s touched session_living %s: before=%+v after=%+v", label, id, v, lAfter[id])
			}
		}
		sAfter := spanMap()
		if len(sAfter) != len(sBefore) {
			t.Fatalf("%s changed account_spans count: before=%d after=%d", label, len(sBefore), len(sAfter))
		}
		for id, v := range sBefore {
			if sAfter[id] != v {
				t.Fatalf("%s touched account_spans %s: before=%+v after=%+v", label, id, v, sAfter[id])
			}
		}
	}

	t1 := time.Now().UTC().Truncate(time.Second)
	both := sessJSON("a", convA) + `,` + sessJSON("b", convB)
	publish(sc.srv, boot1, t1, both)
	if err := sc.srv.keepLiving(ctx, t1); err != nil {
		t.Fatal(err)
	}
	b1 := bootVer(boot1)
	l1 := livingMap(boot1)
	s1 := spanMap()
	if len(l1) != 2 || len(s1) != 2 {
		t.Fatalf("seed counts: living=%d spans=%d, want 2/2", len(l1), len(s1))
	}

	// Same snapshot twice writes nothing across all three tables.
	if err := sc.srv.keepLiving(ctx, t1); err != nil {
		t.Fatal(err)
	}
	assertUntouched("same-process repeat", boot1, b1, l1, s1)

	// Late snapshot with an unseen conversation writes nothing across all three tables.
	publish(sc.srv, boot1, t1.Add(-5*time.Second), both+`,`+sessJSON("late", convLate))
	if err := sc.srv.keepLiving(ctx, t1); err != nil {
		t.Fatal(err)
	}
	assertUntouched("same-process late", boot1, b1, l1, s1)

	// Simulate service restart (empty in-memory living state).
	fresh := &Server{db: sc.srv.db, hostName: sc.srv.hostName}
	publish(fresh, boot1, t1, both)
	if err := fresh.keepLiving(ctx, t1); err != nil {
		t.Fatal(err)
	}
	assertUntouched("post-restart repeat", boot1, b1, l1, s1)

	publish(fresh, boot1, t1.Add(-5*time.Second), both+`,`+sessJSON("late", convLate))
	if err := fresh.keepLiving(ctx, t1); err != nil {
		t.Fatal(err)
	}
	assertUntouched("post-restart late", boot1, b1, l1, s1)

	// Fresh snapshot after restart closes convB and keeps convA live.
	t2 := t1.Add(5 * time.Second)
	publish(fresh, boot1, t2, sessJSON("a", convA))
	if err := fresh.keepLiving(ctx, t2); err != nil {
		t.Fatal(err)
	}
	l2 := livingMap(boot1)
	if !l2[convA].live || l2[convB].live {
		t.Fatalf("post-restart fresh = %+v, want A live and B closed", l2)
	}
	// A subsequent snapshot leaves already-closed convB untouched.
	t3 := t1.Add(10 * time.Second)
	publish(fresh, boot1, t3, sessJSON("a", convA))
	if err := fresh.keepLiving(ctx, t3); err != nil {
		t.Fatal(err)
	}
	if l3 := livingMap(boot1); l3[convB] != l2[convB] {
		t.Fatalf("closed convB rewritten after restart: before=%+v after=%+v", l2[convB], l3[convB])
	}

	// Simulate service restart mid-recovery on a new boot: pending revival survives and completes.
	t4 := t1.Add(15 * time.Second)
	publish(fresh, boot2, t4, ``)
	if err := fresh.keepLiving(ctx, t4); err != nil {
		t.Fatal(err)
	}
	_, revived, claimed, err := fresh.db.ClaimRevival(ctx, hostID, boot2)
	if err != nil || !claimed || len(revived) != 1 || revived[0].Conversation != convA {
		t.Fatalf("ClaimRevival(boot2) = (len=%d claimed=%v err=%v), want [convA]", len(revived), claimed, err)
	}
	restarted := &Server{db: sc.srv.db, hostName: sc.srv.hostName}
	pendingRows, pending, err := restarted.db.PendingRevival(ctx, hostID, boot2)
	if err != nil || !pending || len(pendingRows) != 1 || pendingRows[0].Conversation != convA {
		t.Fatalf("PendingRevival after restart = (%+v %v %v), want [convA]", pendingRows, pending, err)
	}
	t5 := t1.Add(20 * time.Second)
	publish(restarted, boot2, t5, ``)
	if err := restarted.keepLiving(ctx, t5); err != nil {
		t.Fatal(err)
	}
	pendingRows, pending, err = restarted.db.PendingRevival(ctx, hostID, boot2)
	if err != nil || !pending || len(pendingRows) != 1 || pendingRows[0].Conversation != convA {
		t.Fatalf("keepLiving cleared pending revival: (%+v %v %v)", pendingRows, pending, err)
	}
	if ok, err := restarted.db.MarkRevivalAttempted(ctx, hostID, boot2, convA); err != nil || !ok {
		t.Fatalf("MarkRevivalAttempted = (%v, %v)", ok, err)
	}
	pendingRows, pending, err = restarted.db.PendingRevival(ctx, hostID, boot2)
	if err != nil || !pending || len(pendingRows) != 0 {
		t.Fatalf("PendingRevival after attempt = (%+v %v %v), want empty pending", pendingRows, pending, err)
	}
	if err := restarted.db.FinishRevival(ctx, hostID, boot2); err != nil {
		t.Fatal(err)
	}
	if pendingRows, pending, err = restarted.db.PendingRevival(ctx, hostID, boot2); err != nil || pending || len(pendingRows) != 0 {
		t.Fatalf("PendingRevival after finish = (%+v %v %v), want closed", pendingRows, pending, err)
	}
}
