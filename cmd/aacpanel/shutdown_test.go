package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/store"
)

type recordedRequests struct {
	mu   sync.Mutex
	list []action.Request
	ch   chan action.Request
}

func collectExecRequests(t *testing.T, fake *fakeExec) *recordedRequests {
	t.Helper()
	rec := &recordedRequests{ch: make(chan action.Request, 128)}
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		for {
			select {
			case <-t.Context().Done():
				return
			case req := <-fake.got:
				if req.Ask != "" {
					continue
				}
				rec.mu.Lock()
				rec.list = append(rec.list, req)
				rec.mu.Unlock()
				rec.ch <- req
			}
		}
	}()
	return rec
}

func (r *recordedRequests) waitFor(t *testing.T, timeout time.Duration, desc string, match func([]action.Request) bool) []action.Request {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		snap := append([]action.Request(nil), r.list...)
		r.mu.Unlock()
		if match(snap) {
			return snap
		}
		select {
		case <-r.ch:
		case <-deadline.C:
			r.mu.Lock()
			snap = append([]action.Request(nil), r.list...)
			r.mu.Unlock()
			t.Fatalf("timed out waiting for %s; saw %d requests: %+v", desc, len(snap), snap)
		}
	}
}

func (r *recordedRequests) all() []action.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]action.Request(nil), r.list...)
}

type shutdownReplyJSON struct {
	OK          bool             `json:"ok"`
	Logged      bool             `json:"logged"`
	State       string           `json:"state"`
	AllReady    bool             `json:"allReady"`
	Ready       []string         `json:"ready"`
	Waiting     []string         `json:"waiting"`
	Unfinished  []string         `json:"unfinished"`
	CensusSaved bool             `json:"censusSaved"`
	CensusError string           `json:"censusError"`
	Detail      string           `json:"detail"`
	Shutdown    shutdownSnapshot `json:"shutdown"`
}

func publishShutdownSnapshot(t *testing.T, srv *Server, snap livingSnapshot) {
	t.Helper()
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	srv.host = host.NewReader(snapshotWith(t, string(raw)))
}

func postShutdownHTTP(t *testing.T, srv *Server, params action.Shutdown) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"kind": action.HostShutdown, "target": "host", "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return post(t, srv, string(raw))
}

func shutdownTestRows(dir string, at int64) livingSnapshot {
	return livingSnapshot{
		BootID: "boot-shutdown-1",
		At:     at,
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "alpha", SessionID: "11111111-1111-4111-8111-111111111111", CWD: dir, Transport: "stream"}, Status: "busy"},
			{LiveSession: host.LiveSession{Name: "beta", SessionID: "22222222-2222-4222-8222-222222222222", CWD: dir, Transport: "stream", Agent: "agy"}, Status: "busy"},
			{LiveSession: host.LiveSession{Name: "sleeper", SessionID: "33333333-3333-4333-8333-333333333333", CWD: dir, Transport: "stream"}},
			{LiveSession: host.LiveSession{Name: "foreign", SessionID: "44444444-4444-4444-8444-444444444444", CWD: dir, Outside: true}},
			{LiveSession: host.LiveSession{Name: "bg-sess", SessionID: "55555555-5555-4555-8555-555555555555", CWD: dir, Transport: "bg"}},
		},
	}
}

func markSleeping(t *testing.T, srv *Server, hostID int, conv, name, dir string) {
	t.Helper()
	rawRow, _ := json.Marshal(livingRow{LiveSession: host.LiveSession{Name: name, SessionID: conv, CWD: dir, Transport: "stream"}})
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{Conversation: conv, Session: name, CWD: dir, Transport: "stream", Agent: "claude"},
		Snapshot:      rawRow,
		Sleeping:      true,
		CommandAt:     time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHostShutdownFlowStopWarnCensusAndRevivePG(t *testing.T) {
	srv, fake, dir := switchServer(t, "stream", "stream")
	srv.hostName = t.Name()
	srv.shutdownConfig = shutdownConfig{
		unit:       80 * time.Millisecond,
		warnBefore: 65 * time.Millisecond,
		pollEvery:  5 * time.Millisecond,
		stopGrace:  5 * time.Millisecond,
	}
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	const (
		alphaConv   = "11111111-1111-4111-8111-111111111111"
		betaConv    = "22222222-2222-4222-8222-222222222222"
		sleeperConv = "33333333-3333-4333-8333-333333333333"
	)
	markSleeping(t, srv, hostID, sleeperConv, "sleeper", dir)
	baseUnix := time.Now().Unix()
	snap := shutdownTestRows(dir, baseUnix)
	publishShutdownSnapshot(t, srv, snap)
	if err := srv.keepLiving(t.Context(), time.Unix(baseUnix, 0)); err != nil {
		t.Fatal(err)
	}

	rec := collectExecRequests(t, fake)
	replyCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		replyCh <- postShutdownHTTP(t, srv, action.Shutdown{Minutes: 2, Wait: true})
	}()

	// Initial shutdown notices reach active panel sessions only.
	rec.waitFor(t, 2*time.Second, "initial shutdown notices", func(reqs []action.Request) bool {
		var alphaSent, betaSent bool
		for _, req := range reqs {
			if req.Kind != action.SessionSend {
				continue
			}
			if req.Target == "alpha" && action.IsPanelMessage(req.Text) && strings.Contains(req.Text, `from="host shutdown"`) {
				alphaSent = true
			}
			if req.Target == "beta" && action.IsPanelMessage(req.Text) && strings.Contains(req.Text, `from="host shutdown"`) {
				betaSent = true
			}
		}
		return alphaSent && betaSent
	})

	// alpha confirms readiness before warnAt; beta never calls session_ready.
	if rw := readyConversationPost(t, srv, true, alphaConv, "Saved handoff"); rw.Code != http.StatusOK {
		t.Fatalf("alpha session_ready = %d %s", rw.Code, rw.Body.String())
	}

	var w *httptest.ResponseRecorder
	select {
	case w = <-replyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("host.shutdown(wait=true) timed out")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("host.shutdown = %d %s", w.Code, w.Body.String())
	}
	var res shutdownReplyJSON
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || !res.Logged || res.State != shutdownStateDone || res.AllReady || !res.CensusSaved {
		t.Fatalf("unexpected shutdown reply: %+v (%s)", res, w.Body.String())
	}
	if !slices.Equal(res.Ready, []string{"alpha"}) || !slices.Equal(res.Unfinished, []string{"beta"}) || !strings.Contains(res.Detail, "beta") {
		t.Fatalf("ready=%v unfinished=%v detail=%q", res.Ready, res.Unfinished, res.Detail)
	}

	reqs := rec.all()
	var stopAt, warnAt int
	stopAt, warnAt = -1, -1
	for i, req := range reqs {
		switch req.Target {
		case "sleeper", "foreign", "bg-sess":
			t.Fatalf("excluded session %s received %+v", req.Target, req)
		case "alpha":
			if req.Kind == action.SessionStop || strings.Contains(req.Text, "Your turn was interrupted") {
				t.Fatalf("ready session alpha received stop/warning: %+v", req)
			}
		case "beta":
			if req.Kind == action.SessionStop && stopAt < 0 {
				stopAt = i
			}
			if req.Kind == action.SessionSend && strings.Contains(req.Text, "Your turn was interrupted") && warnAt < 0 {
				warnAt = i
			}
		}
	}
	if stopAt < 0 || warnAt <= stopAt {
		t.Fatalf("expected beta session.stop (%d) before final warning (%d); reqs=%+v", stopAt, warnAt, reqs)
	}

	// Verify a fresh keepLiving tick with a newer snapshot timestamp preserves shutdown_saved marks.
	snap.At = time.Now().Unix() + 1
	publishShutdownSnapshot(t, srv, snap)
	if err := srv.keepLiving(t.Context(), time.Unix(snap.At, 0)); err != nil {
		t.Fatal(err)
	}

	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-after", time.Unix(snap.At+2, 0), nil); err != nil {
		t.Fatal(err)
	}
	prev, revived, claimed, err := srv.db.ClaimRevival(t.Context(), hostID, "boot-after")
	if err != nil || !claimed || prev != "boot-shutdown-1" {
		t.Fatalf("ClaimRevival = %q claimed=%v len=%d err=%v", prev, claimed, len(revived), err)
	}
	byID := map[string]store.LivingSession{}
	for _, row := range revived {
		byID[row.Conversation] = row
	}
	if a := byID[alphaConv]; a.ShutdownSaved == nil || !*a.ShutdownSaved {
		t.Fatalf("alpha ShutdownSaved = %v, want true", a.ShutdownSaved)
	}
	if b := byID[betaConv]; b.ShutdownSaved == nil || *b.ShutdownSaved {
		t.Fatalf("beta ShutdownSaved = %v, want false", b.ShutdownSaved)
	}

	// Simulate reboot recovery continuation delivery for alpha (saved) and beta (unsaved).
	r := &reviver{srv: srv, boot: "boot-after", config: reviveConfig{Reserve: 1, Session: 1, SlicePercent: 90, PSI: 5, Wait: 30 * time.Millisecond, Alive: 30 * time.Millisecond, Poll: time.Millisecond}}
	r.read = func(time.Time) (livingSnapshot, error) { return snap, nil }
	srv.sleeper = &reviver{srv: srv, config: r.config, read: r.read, sleep: true}
	beforeCount := len(rec.all())
	if err := r.afterRevive(t.Context(), byID[alphaConv], snap.Sessions[0]); err != nil {
		t.Fatalf("afterRevive alpha: %v", err)
	}
	if err := r.afterRevive(t.Context(), byID[betaConv], snap.Sessions[1]); err != nil {
		t.Fatalf("afterRevive beta: %v", err)
	}
	rec.waitFor(t, 2*time.Second, "reboot continuation sends", func(all []action.Request) bool {
		if len(all) < beforeCount+2 {
			return false
		}
		var alphaMsg, betaMsg bool
		for _, req := range all[beforeCount:] {
			if req.Target == "alpha" && strings.Contains(req.Text, "saved its state before the planned host shutdown") {
				alphaMsg = true
			}
			if req.Target == "beta" && strings.Contains(req.Text, "before it finished saving.") {
				betaMsg = true
			}
		}
		return alphaMsg && betaMsg
	})
}

func TestHostShutdownAllReadyFinishesEarlyWithoutStopPG(t *testing.T) {
	srv, fake, dir := switchServer(t, "stream", "stream")
	srv.hostName = t.Name()
	srv.shutdownConfig = shutdownConfig{
		unit:       80 * time.Millisecond,
		warnBefore: 80 * time.Millisecond,
		pollEvery:  5 * time.Millisecond,
		stopGrace:  5 * time.Millisecond,
	}
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	snap := livingSnapshot{
		BootID: "boot-early",
		At:     time.Now().Unix(),
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "alpha", SessionID: "11111111-1111-4111-8111-111111111111", CWD: dir, Transport: "stream"}, Status: "busy"},
			{LiveSession: host.LiveSession{Name: "beta", SessionID: "22222222-2222-4222-8222-222222222222", CWD: dir, Transport: "stream"}, Status: "busy"},
		},
	}
	publishShutdownSnapshot(t, srv, snap)
	if err := srv.keepLiving(t.Context(), time.Unix(snap.At, 0)); err != nil {
		t.Fatal(err)
	}
	rec := collectExecRequests(t, fake)

	start := time.Now()
	replyCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		replyCh <- postShutdownHTTP(t, srv, action.Shutdown{Minutes: 5, Wait: true})
	}()

	rec.waitFor(t, 2*time.Second, "both notices sent", func(reqs []action.Request) bool {
		sent := map[string]bool{}
		for _, req := range reqs {
			if req.Kind == action.SessionSend {
				sent[req.Target] = true
			}
		}
		return sent["alpha"] && sent["beta"]
	})
	if w := readyConversationPost(t, srv, true, "11111111-1111-4111-8111-111111111111", ""); w.Code != http.StatusOK {
		t.Fatalf("alpha ready = %d %s", w.Code, w.Body.String())
	}
	if w := readyConversationPost(t, srv, true, "22222222-2222-4222-8222-222222222222", ""); w.Code != http.StatusOK {
		t.Fatalf("beta ready = %d %s", w.Code, w.Body.String())
	}

	var w *httptest.ResponseRecorder
	select {
	case w = <-replyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("early shutdown timed out")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("shutdown waited too long (%v) despite both sessions ready", elapsed)
	}
	var res shutdownReplyJSON
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.AllReady || len(res.Unfinished) != 0 || !slices.Equal(res.Ready, []string{"alpha", "beta"}) || !res.CensusSaved {
		t.Fatalf("early shutdown reply = %+v", res)
	}
	for _, req := range rec.all() {
		if req.Kind == action.SessionStop {
			t.Fatalf("unexpected SessionStop when all ready early: %+v", req)
		}
	}
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-next", time.Now().Add(2*time.Second), nil); err != nil {
		t.Fatal(err)
	}
	_, revived, _, err := srv.db.ClaimRevival(t.Context(), hostID, "boot-next")
	if err != nil || len(revived) != 2 {
		t.Fatalf("ClaimRevival = %+v, err=%v", revived, err)
	}
	for _, row := range revived {
		if row.ShutdownSaved == nil || !*row.ShutdownSaved {
			t.Fatalf("row %s ShutdownSaved = %v, want true", row.Session, row.ShutdownSaved)
		}
	}
}

func TestHostShutdownWarningRecoversSessionBeforeDeadlinePG(t *testing.T) {
	srv, fake, dir := switchServer(t, "stream", "stream")
	srv.hostName = t.Name()
	srv.shutdownConfig = shutdownConfig{
		unit:       80 * time.Millisecond,
		warnBefore: 80 * time.Millisecond,
		pollEvery:  5 * time.Millisecond,
		stopGrace:  5 * time.Millisecond,
	}
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	const betaConv = "22222222-2222-4222-8222-222222222222"
	snap := livingSnapshot{
		BootID: "boot-recover",
		At:     time.Now().Unix(),
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "beta", SessionID: betaConv, CWD: dir, Transport: "stream"}, Status: "busy"},
		},
	}
	publishShutdownSnapshot(t, srv, snap)
	if err := srv.keepLiving(t.Context(), time.Unix(snap.At, 0)); err != nil {
		t.Fatal(err)
	}
	rec := collectExecRequests(t, fake)

	replyCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		replyCh <- postShutdownHTTP(t, srv, action.Shutdown{Minutes: 2, Wait: true})
	}()

	rec.waitFor(t, 2*time.Second, "final warning after stop", func(reqs []action.Request) bool {
		for _, req := range reqs {
			if req.Kind == action.SessionSend && req.Target == "beta" && strings.Contains(req.Text, "Your turn was interrupted") {
				return true
			}
		}
		return false
	})
	if w := readyConversationPost(t, srv, true, betaConv, ""); w.Code != http.StatusOK {
		t.Fatalf("beta ready after warning = %d %s", w.Code, w.Body.String())
	}

	var w *httptest.ResponseRecorder
	select {
	case w = <-replyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown timed out after recovery warning")
	}
	var res shutdownReplyJSON
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.AllReady || !slices.Equal(res.Ready, []string{"beta"}) || len(res.Unfinished) != 0 {
		t.Fatalf("unexpected recovery reply: %+v", res)
	}
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-after", time.Now().Add(2*time.Second), nil); err != nil {
		t.Fatal(err)
	}
	_, revived, _, err := srv.db.ClaimRevival(t.Context(), hostID, "boot-after")
	if err != nil || len(revived) != 1 || revived[0].ShutdownSaved == nil || !*revived[0].ShutdownSaved {
		t.Fatalf("ClaimRevival = %+v, err=%v", revived, err)
	}
}

func TestHostShutdownAsyncCancelDuplicateAndZeroSessionsPG(t *testing.T) {
	srv, fake, dir := switchServer(t, "stream", "stream")
	srv.hostName = t.Name()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	// 1. Zero active targets finishes immediately.
	publishShutdownSnapshot(t, srv, livingSnapshot{
		BootID: "boot-empty",
		At:     time.Now().Unix(),
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "foreign", SessionID: "44444444-4444-4444-8444-444444444444", CWD: dir, Outside: true}},
			{LiveSession: host.LiveSession{Name: "bg-sess", SessionID: "55555555-5555-4555-8555-555555555555", CWD: dir, Transport: "bg"}},
		},
	})
	rec := collectExecRequests(t, fake)
	wZero := postShutdownHTTP(t, srv, action.Shutdown{Minutes: 1, Wait: true})
	if wZero.Code != http.StatusOK {
		t.Fatalf("zero-session shutdown = %d %s", wZero.Code, wZero.Body.String())
	}
	var zeroRes shutdownReplyJSON
	if err := json.Unmarshal(wZero.Body.Bytes(), &zeroRes); err != nil {
		t.Fatal(err)
	}
	if !zeroRes.AllReady || len(zeroRes.Ready) != 0 || len(zeroRes.Unfinished) != 0 || len(rec.all()) != 0 {
		t.Fatalf("unexpected zero-session reply: %+v reqs=%+v", zeroRes, rec.all())
	}

	// 2. Async start -> GET /api/shutdown & /api/host -> duplicate 409 -> cancel leaves shutdown_saved NULL.
	srv.shutdown = nil
	srv.shutdownConfig = shutdownConfig{
		unit:       time.Minute,
		warnBefore: 30 * time.Second,
		pollEvery:  50 * time.Millisecond,
		stopGrace:  10 * time.Millisecond,
	}
	snap := livingSnapshot{
		BootID: "boot-cancel",
		At:     time.Now().Unix(),
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "alpha", SessionID: "11111111-1111-4111-8111-111111111111", CWD: dir, Transport: "stream"}, Status: "busy"},
		},
	}
	publishShutdownSnapshot(t, srv, snap)
	if err := srv.keepLiving(t.Context(), time.Unix(snap.At, 0)); err != nil {
		t.Fatal(err)
	}

	wStart := postShutdownHTTP(t, srv, action.Shutdown{Minutes: 5, Wait: false})
	if wStart.Code != http.StatusOK {
		t.Fatalf("async shutdown = %d %s", wStart.Code, wStart.Body.String())
	}
	var startRes shutdownReplyJSON
	if err := json.Unmarshal(wStart.Body.Bytes(), &startRes); err != nil {
		t.Fatal(err)
	}
	if startRes.Shutdown.State != shutdownStateRunning {
		t.Fatalf("async shutdown state = %+v", startRes.Shutdown)
	}

	// GET /api/shutdown and GET /api/host expose running status.
	statusW := httptest.NewRecorder()
	srv.apiShutdown(statusW, httptest.NewRequest(http.MethodGet, "/api/shutdown", nil))
	var apiSnap shutdownSnapshot
	if err := json.Unmarshal(statusW.Body.Bytes(), &apiSnap); err != nil || apiSnap.State != shutdownStateRunning {
		t.Fatalf("GET /api/shutdown = %s (%v)", statusW.Body.String(), err)
	}
	hostW := httptest.NewRecorder()
	srv.apiHost(hostW, httptest.NewRequest(http.MethodGet, "/api/host", nil))
	var hostPayload struct {
		Shutdown *shutdownSnapshot `json:"shutdown"`
	}
	if err := json.Unmarshal(hostW.Body.Bytes(), &hostPayload); err != nil || hostPayload.Shutdown == nil || hostPayload.Shutdown.State != shutdownStateRunning {
		t.Fatalf("GET /api/host shutdown = %s (%v)", hostW.Body.String(), err)
	}

	if dupW := postShutdownHTTP(t, srv, action.Shutdown{Minutes: 5}); dupW.Code != http.StatusConflict {
		t.Fatalf("duplicate shutdown = %d %s, want 409", dupW.Code, dupW.Body.String())
	}

	cancelW := postShutdownHTTP(t, srv, action.Shutdown{Cancel: true})
	if cancelW.Code != http.StatusOK {
		t.Fatalf("cancel shutdown = %d %s", cancelW.Code, cancelW.Body.String())
	}
	var cancelRes shutdownReplyJSON
	if err := json.Unmarshal(cancelW.Body.Bytes(), &cancelRes); err != nil || cancelRes.Shutdown.State != shutdownStateCancelled {
		t.Fatalf("cancel response = %s (%v)", cancelW.Body.String(), err)
	}
	for _, req := range rec.all() {
		if req.Kind == action.SessionStop {
			t.Fatalf("cancelled shutdown sent SessionStop: %+v", req)
		}
	}
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-after-cancel", time.Now().Add(2*time.Second), nil); err != nil {
		t.Fatal(err)
	}
	// The boots of this test were never claimed, so the claim walks through
	// all of them; what matters is that the cancelled sweep stamped nobody.
	_, revived, _, err := srv.db.ClaimRevival(t.Context(), hostID, "boot-after-cancel")
	if err != nil {
		t.Fatal(err)
	}
	alpha := false
	for _, row := range revived {
		if row.ShutdownSaved != nil {
			t.Fatalf("after cancel %s ShutdownSaved = %v, want nil", row.Session, *row.ShutdownSaved)
		}
		alpha = alpha || row.Session == "alpha"
	}
	if !alpha {
		t.Fatalf("after cancel the revival list lost alpha: %+v", revived)
	}
}
