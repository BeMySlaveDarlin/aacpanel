package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

const cancelByName = `{"kind":"session.prepare.cancel","target":"aacpanel-2"}`
const cancelByConversation = `{"kind":"session.prepare.cancel","target":"aacpanel-2","params":{"conversation":"` + switchSID + `"}}`

func cancelRow(dir string) restartSession {
	return restartSession{LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: switchSID, CWD: dir, Transport: "stream"}, Status: "idle"}
}

func keepCycle(t *testing.T, srv *Server, c store.RestartCycle) {
	t.Helper()
	if err := srv.db.KeepRestartCycle(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

func onlyCycle(t *testing.T, srv *Server) store.RestartCycle {
	t.Helper()
	cycles, err := srv.db.RestartCycles(t.Context())
	if err != nil || len(cycles) != 1 {
		t.Fatalf("cycles: %+v %v", cycles, err)
	}
	return cycles[0]
}

func detailOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var reply struct {
		OK     bool   `json:"ok"`
		Logged bool   `json:"logged"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != http.StatusOK || err != nil || !reply.OK || !reply.Logged {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	return reply.Detail
}

// The preparation that hangs is often the one the panel never got to ask for:
// it is found by its conversation, live or not, or by the name of its session.
func TestCancelFindsThePreparationPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	now := time.Now().Truncate(time.Second)
	row := cancelRow(dir)
	row.Status = "busy"
	restartSnapshot(t, srv, row, now)

	if w := post(t, srv, cancelByName); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "nothing is being prepared for aacpanel-2") {
		t.Fatalf("nothing to cancel: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{
		`{"kind":"session.prepare.cancel"}`,
		`{"kind":"session.prepare.cancel","target":"aacpanel-2","params":{"conversation":7}}`,
	} {
		if w := post(t, srv, body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}

	if w := post(t, srv, `{"kind":"session.restart","target":"aacpanel-2","params":{"prepare":true}}`); w.Code != http.StatusOK {
		t.Fatalf("restart: %d %s", w.Code, w.Body.String())
	}
	if err := srv.restartOnce(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if got := detailOf(t, post(t, srv, cancelByName)); !strings.Contains(got, "restart is cancelled before the session was asked") {
		t.Fatalf("a queued restart: %q", got)
	}
	if c := onlyCycle(t, srv); !c.Done || c.CancelledAt == nil || !c.Manual {
		t.Fatalf("cancelled cycle: %+v", c)
	}
	if w := post(t, srv, cancelByName); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "nothing is being prepared") {
		t.Fatalf("a second cancel: %d %s", w.Code, w.Body.String())
	}
	raw, err := srv.hostSnapshot(t.Context())
	if err != nil || strings.Contains(string(raw), "restartPhase") || strings.Contains(string(raw), `"restarting":true`) {
		t.Fatalf("the row still prepares: %s %v", raw, err)
	}
	row.Status = "idle"
	restartSnapshot(t, srv, row, now)
	if err := srv.restartOnce(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	noPreparationAction(t, fake)

	// The name alone does not choose between two; the conversation does, and
	// needs no live session.
	for _, conversation := range []string{switchSID, "gone"} {
		if err := srv.db.BeginPreparation(t.Context(), conversation, "aacpanel-2", store.PrepareClose, now); err != nil {
			t.Fatal(err)
		}
	}
	if w := post(t, srv, cancelByName); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "name the one to cancel") {
		t.Fatalf("two of the name: %d %s", w.Code, w.Body.String())
	}
	if got := detailOf(t, post(t, srv, `{"kind":"session.prepare.cancel","params":{"conversation":"gone"}}`)); !strings.Contains(got, "close is cancelled") {
		t.Fatalf("a conversation out of the snapshot: %q", got)
	}
	cycles, err := srv.db.RestartCycles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cycles {
		if c.Done != (c.Conversation == "gone") {
			t.Fatalf("the wrong cycle was cancelled: %+v", cycles)
		}
	}
}

func TestCancelIsJournaledLikeThePreparationsPG(t *testing.T) {
	srv, _, dir := restartServer(t)
	restartSnapshot(t, srv, cancelRow(dir), time.Now())
	keepCycle(t, srv, store.RestartCycle{Conversation: switchSID, Session: "aacpanel-2", CommandAt: time.Now(), Manual: true, Finish: store.PrepareReset})
	detail := detailOf(t, post(t, srv, cancelByConversation))
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var target, result, said, conversation string
	if err := pool.QueryRow(t.Context(), `SELECT target, result, detail, params->>'conversation' FROM actions
		WHERE kind='session.prepare.cancel' ORDER BY id DESC LIMIT 1`).Scan(&target, &result, &said, &conversation); err != nil {
		t.Fatal(err)
	}
	if target != "aacpanel-2" || result != store.ActionOK || said != detail || conversation != switchSID {
		t.Fatalf("journal: %s %s %q %s", target, result, said, conversation)
	}
}

// heldExec carries a restart out for as long as the test holds it.
type heldExec struct{ started, release chan struct{} }

func (e heldExec) Execute(_ context.Context, req action.Request) (string, error) {
	if req.Kind == action.SessionRestart {
		close(e.started)
		<-e.release
	}
	return "done", nil
}

// The tick keeps the cycles while the host carries its step out. A cancel does
// not hang on it: it says that it came too late, or that it has to be repeated.
func TestCancelDoesNotWaitOutAStepOfTheCyclePG(t *testing.T) {
	was := cancelPatience
	cancelPatience = 100 * time.Millisecond
	t.Cleanup(func() { cancelPatience = was })
	srv, _, dir := restartServer(t)
	held := heldExec{started: make(chan struct{}), release: make(chan struct{})}
	srv.exec = startConvertExecServer(t, held)
	now := time.Now().Truncate(time.Second)
	restartSnapshot(t, srv, cancelRow(dir), now)
	ready := now.Add(-time.Second)
	saved := store.RestartCycle{Conversation: switchSID, Session: "aacpanel-2", CommandAt: now.Add(-time.Minute),
		Commanded: true, ReadyAt: &ready, Manual: true}
	keepCycle(t, srv, saved)

	over := make(chan error, 1)
	go func() { over <- srv.restartOnce(t.Context(), now) }()
	<-held.started
	w := post(t, srv, cancelByConversation)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "carrying out the restart of aacpanel-2") {
		t.Fatalf("a restart on its way: %d %s", w.Code, w.Body.String())
	}
	if c := onlyCycle(t, srv); c.Done || c.CancelledAt != nil {
		t.Fatalf("a refused cancel changed the cycle: %+v", c)
	}
	close(held.release)
	if err := <-over; err != nil {
		t.Fatal(err)
	}
	if c := onlyCycle(t, srv); !c.Done || c.CancelledAt != nil {
		t.Fatalf("the restart did not go through: %+v", c)
	}

	keepCycle(t, srv, saved)
	srv.pauseMu.Lock()
	w = post(t, srv, cancelByConversation)
	srv.pauseMu.Unlock()
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "try again") || strings.Contains(w.Body.String(), "too late") {
		t.Fatalf("another action holds the cycles: %d %s", w.Code, w.Body.String())
	}

	// A holder that lets go in time only delays the cancel.
	cancelPatience = 10 * time.Second
	srv.pauseMu.Lock()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- post(t, srv, cancelByConversation) }()
	select {
	case w := <-answered:
		t.Fatalf("the cancel ran beside the tick: %d %s", w.Code, w.Body.String())
	case <-time.After(3 * cancelRetry):
	}
	srv.pauseMu.Unlock()
	detailOf(t, <-answered)
	if c := onlyCycle(t, srv); c.CancelledAt == nil {
		t.Fatalf("the waited cancel did not hold: %+v", c)
	}
}

// Once the replacement stands there is no session to give back: the cancel
// only stops closing the old one, and says which two are open.
func TestCancelOfAConversionThatOpenedItsReplacementPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	now := time.Now().Truncate(time.Second)
	row := cancelRow(dir)
	restartSnapshot(t, srv, row, now)
	if err := srv.db.BeginConvert(t.Context(), switchSID, "aacpanel-2", schema.AgentCodex, false, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	tried := now.Add(-convertCloseRetry - time.Second)
	keepCycle(t, srv, store.RestartCycle{Conversation: switchSID, Session: "aacpanel-2", CommandAt: now.Add(-time.Minute),
		Commanded: true, AttemptedAt: &tried, Attempts: 1, Manual: true, Finish: store.PrepareConvert, RecoveredSession: "codex-1a2b3c4d"})

	got := detailOf(t, post(t, srv, cancelByConversation))
	if !strings.Contains(got, "codex-1a2b3c4d") || !strings.Contains(got, "both sessions stay open") {
		t.Fatalf("detail: %q", got)
	}
	if targets, err := srv.db.ConvertTargets(t.Context()); err != nil || len(targets) != 0 {
		t.Fatalf("the target of the conversion stayed: %+v %v", targets, err)
	}
	if err := srv.restartOnce(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	noPreparationAction(t, fake)
}

// A session that was asked to prepare hears that it goes on, in the envelope
// the command came in, and its readiness after that is answered for what it is.
func TestCancelTellsTheSessionItAskedPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct{ finish, name, origin string }{
		{store.PrepareRestart, "restart", "context restart"},
		{store.PrepareClose, "close", "session close"},
		{store.PrepareFinalize, "wrap-up", "session wrap up"},
		{store.PrepareReset, "context reset", "session reset"},
		{store.PrepareConvert, "conversion", "session convert"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := cancelRow(dir)
			// The stream takes a message into the turn that saves.
			row.Status = "busy"
			restartSnapshot(t, srv, row, now)
			if err := srv.db.BeginPreparation(t.Context(), switchSID, "aacpanel-2", tc.finish, now); err != nil {
				t.Fatal(err)
			}
			c := onlyCycle(t, srv)
			c.Commanded = true
			keepCycle(t, srv, c)
			if got := detailOf(t, post(t, srv, cancelByConversation)); !strings.Contains(got, tc.name+" is cancelled; the session is told") {
				t.Fatalf("detail: %q", got)
			}
			req := preparationRequest(t, fake)
			if req.Kind != action.SessionSend || req.Target != "aacpanel-2" || req.Device != tc.origin ||
				!strings.HasPrefix(req.Text, `<panel-message from="`+tc.origin+`">`) {
				t.Fatalf("message: %+v", req)
			}
			for _, want := range []string{"has cancelled the " + tc.name, "the context it has", "do not call session_ready",
				"Go on with the work", "only if it is still needed"} {
				if !strings.Contains(req.Text, want) {
					t.Errorf("the message does not say %q: %s", want, req.Text)
				}
			}
			if w := readyPost(t, srv, true, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "cancelled the "+tc.name) {
				t.Fatalf("readiness after the cancel: %d %s", w.Code, w.Body.String())
			}
			if c := onlyCycle(t, srv); !c.Done || c.ReadyAt != nil {
				t.Fatalf("late readiness revived the cycle: %+v", c)
			}
		})
	}
}

// A message lands where the session stands now: over an open question it would
// answer it, a paused session would wake to it. The cancel holds either way.
func TestCancelIsSilentWhereAMessageWouldHarmPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name, why string
		edit      func(*restartSession)
		at        time.Time
		pause     bool
		fail      bool
	}{
		{name: "a question", why: "a question is open", edit: func(s *restartSession) { s.Ask = json.RawMessage(`{"count":1}`) }},
		{name: "a permission", why: "waits for a permission", edit: func(s *restartSession) { s.Permission = json.RawMessage(`{"tool":"Bash"}`) }},
		{name: "a dialog", why: "waits for the person", edit: func(s *restartSession) { s.Waiting = "dialog open" }},
		{name: "a pause of the panel", why: "paused", pause: true},
		{name: "a pause of its own", why: "paused", edit: func(s *restartSession) { s.Pause = &pauseAlarm{} }},
		{name: "a turn in tmux", why: "a turn in tmux", edit: func(s *restartSession) { s.Transport, s.Status = "tmux", "busy" }},
		{name: "gone", why: "not live", edit: func(s *restartSession) { s.SessionID = "other" }},
		{name: "a stale snapshot", why: "out of date", at: now.Add(-time.Minute)},
		{name: "a refused message", why: "the holder is gone", fail: true},
		{name: "idle in tmux", edit: func(s *restartSession) { s.Transport = "tmux" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, at := cancelRow(dir), now
			if tc.edit != nil {
				tc.edit(&row)
			}
			if !tc.at.IsZero() {
				at = tc.at
			}
			restartSnapshot(t, srv, row, at)
			if tc.pause {
				if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{CommandAt: now, Snapshot: json.RawMessage(`{}`),
					LivingSession: store.LivingSession{Conversation: switchSID, Session: "aacpanel-2"}}); err != nil {
					t.Fatal(err)
				}
				defer srv.db.DropSessionPause(t.Context(), hostID, switchSID)
			}
			fake.failures = nil
			if tc.fail {
				fake.failures = map[action.Kind]string{action.SessionSend: "the holder is gone"}
			}
			if err := srv.db.BeginPreparation(t.Context(), switchSID, "aacpanel-2", store.PrepareRestart, now); err != nil {
				t.Fatal(err)
			}
			c := onlyCycle(t, srv)
			c.Commanded = true
			keepCycle(t, srv, c)
			got := detailOf(t, post(t, srv, cancelByConversation))
			if c := onlyCycle(t, srv); !c.Done || c.CancelledAt == nil {
				t.Fatalf("the cancel did not hold: %+v", c)
			}
			if tc.why == "" {
				if req := preparationRequest(t, fake); req.Kind != action.SessionSend || !strings.Contains(got, "is told to go on") {
					t.Fatalf("an idle terminal was not told: %q %+v", got, req)
				}
				return
			}
			if !strings.Contains(got, "was not told") || !strings.Contains(got, tc.why) {
				t.Fatalf("detail: %q, want the reason %q", got, tc.why)
			}
			if tc.fail {
				preparationRequest(t, fake)
			}
			noPreparationAction(t, fake)
		})
	}
}

// A restart at the cap cancelled by the person stays off on its conversation,
// however long it runs on; one they asked for leaves the cap to its own rule.
func TestTheCapDoesNotRepeatACancelledRestartPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	list, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.UpdateProfile(t.Context(), list[0].ID, store.ProfileEdit{LaunchSet: map[string]any{
		"autoRestart": true, "contextCap": 80,
	}}); err != nil {
		t.Fatal(err)
	}
	pct, known := 79.0, true
	row := cancelRow(dir)
	row.Pct, row.Limit, row.LimitKnown = &pct, 1000000, &known
	now := time.Now().Truncate(time.Second)
	tick := func(at time.Time) {
		t.Helper()
		restartSnapshot(t, srv, row, at)
		if err := srv.restartOnce(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	automatic := func() bool {
		t.Helper()
		restartSnapshot(t, srv, row, time.Now())
		w := httptest.NewRecorder()
		srv.apiRestartPolicy(w, httptest.NewRequest(http.MethodGet, "/api/session/restart-policy?conversation="+switchSID, nil))
		var policy struct {
			Automatic bool `json:"automatic"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &policy); w.Code != http.StatusOK || err != nil {
			t.Fatalf("policy: %d %s", w.Code, w.Body.String())
		}
		return policy.Automatic
	}
	if !automatic() {
		t.Fatal("the session at the cap has no automatic restart to cancel")
	}
	tick(now)
	if req := preparationRequest(t, fake); req.Text != restartMessage(restartCommand) {
		t.Fatalf("command: %+v", req)
	}
	detailOf(t, post(t, srv, cancelByConversation))
	preparationRequest(t, fake)
	for _, later := range []time.Duration{restartEvery, restartResumed + time.Minute, 24 * time.Hour} {
		tick(now.Add(later))
		noPreparationAction(t, fake)
	}
	if automatic() {
		t.Fatal("the stamp promises a restart the person cancelled")
	}
	// The cancel is hours old, as the policy reads it against the clock.
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE session_restarts
		SET commanded_at = commanded_at - interval '3 hours', cancelled_at = cancelled_at - interval '3 hours'`); err != nil {
		t.Fatal(err)
	}
	if automatic() {
		t.Fatal("the stamp promises a restart again hours after the person cancelled it")
	}

	if w := post(t, srv, `{"kind":"session.restart","target":"aacpanel-2","params":{"prepare":true}}`); w.Code != http.StatusOK {
		t.Fatalf("the person asks again: %d %s", w.Code, w.Body.String())
	}
	asked := onlyCycle(t, srv)
	if asked.Done || !asked.Manual || asked.CancelledAt != nil {
		t.Fatalf("the new preparation: %+v", asked)
	}
	tick(now)
	if req := preparationRequest(t, fake); req.Text != restartMessage(manualRestartCommand) {
		t.Fatalf("the new command: %+v", req)
	}
	// The person cancels what has hung for hours, and the cap has to leave the
	// session alone for as long as after a restart asked for just now.
	if _, err := pool.Exec(t.Context(), "UPDATE session_restarts SET commanded_at = commanded_at - interval '3 hours'"); err != nil {
		t.Fatal(err)
	}
	detailOf(t, post(t, srv, cancelByConversation))
	preparationRequest(t, fake)
	tick(now.Add(restartEvery))
	noPreparationAction(t, fake)
	if automatic() {
		t.Fatal("the stamp promises a restart right after the person cancelled one")
	}
	tick(now.Add(restartResumed + time.Minute))
	if req := preparationRequest(t, fake); req.Text != restartMessage(restartCommand) {
		t.Fatalf("a cancelled restart of the person held the cap off: %+v", req)
	}
}

// A wrap-up the person cancelled is no saved session, and no reason to restart
// it at the next tick either.
func TestTheCapWaitsAfterACancelledWrapUpPG(t *testing.T) {
	srv, fake, dir := restartServer(t)
	list, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.UpdateProfile(t.Context(), list[0].ID, store.ProfileEdit{LaunchSet: map[string]any{
		"autoRestart": true, "contextCap": 80,
	}}); err != nil {
		t.Fatal(err)
	}
	pct, known := 79.0, true
	row := cancelRow(dir)
	row.Pct, row.Limit, row.LimitKnown = &pct, 1000000, &known
	now := time.Now().Truncate(time.Second)
	tick := func(at time.Time) {
		t.Helper()
		restartSnapshot(t, srv, row, at)
		if err := srv.restartOnce(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	restartSnapshot(t, srv, row, now)
	if w := post(t, srv, `{"kind":"session.finalize","target":"aacpanel-2"}`); w.Code != http.StatusOK {
		t.Fatalf("wrap-up: %d %s", w.Code, w.Body.String())
	}
	detailOf(t, post(t, srv, cancelByConversation))
	tick(now.Add(restartEvery))
	noPreparationAction(t, fake)
	tick(now.Add(restartResumed + time.Minute))
	if req := preparationRequest(t, fake); req.Text != restartMessage(restartCommand) {
		t.Fatalf("the cap after a cancelled wrap-up: %+v", req)
	}
}

func TestTheServiceOffersTheCancelItAnswersPG(t *testing.T) {
	srv, fake, _ := restartServer(t)
	offered := func(kinds ...action.Kind) bool {
		t.Helper()
		fake.resp = action.Response{OK: true, Kinds: kinds}
		w := httptest.NewRecorder()
		srv.apiExecStatus(w, httptest.NewRequest(http.MethodGet, "/api/exec", nil))
		return strings.Contains(w.Body.String(), `"session.prepare.cancel"`)
	}
	if !offered(action.SessionSend) {
		t.Fatal("the screens are not told of the cancel")
	}
	if offered(action.StackUp) {
		t.Fatal("a host without sessions offers the cancel")
	}
	if action.Valid(action.SessionPrepareCancel) {
		t.Fatal("the cancel is offered to the executor")
	}
}
