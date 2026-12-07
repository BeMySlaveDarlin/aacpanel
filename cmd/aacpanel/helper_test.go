package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/session"
	"aacpanel/internal/store"
)

// The opening conversation survives even when the map groups the new thread
// in another project, and a child close needs no collector round-trip.
func TestTheHelperChannelCrossesThePanelWithoutLosingItsCallerPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth = client, &auth.Service{}
	options := `"agent":"codex","openedBy":"` + closeThread + `","codex":{"model":"gpt-6.1-sol",` +
		`"effort":"high","sandbox":"workspace-write","writableRoots":["/srv/cache"]}`
	body := `{"kind":"session.open","params":{"path":"` + filepath.Join(root, "aacpanel") + `",` + options + `}}`
	if w := post(t, srv, body); w.Code != http.StatusOK {
		t.Fatalf("open: %d %s", w.Code, w.Body.String())
	}
	got := <-fake.got
	if got.Project.OpenedBy != closeThread || got.Project.Codex == nil || got.Project.Codex.Effort != "high" ||
		got.Project.Codex.Model != "gpt-6.1-sol" || len(got.Project.Codex.WritableRoots) != 1 {
		t.Fatalf("the executor lost the helper's caller or choices: %+v", got.Project)
	}
	var launch map[string]any
	if err := json.Unmarshal(got.Project.Launch, &launch); err != nil || launch["agent"] != "codex" {
		t.Fatalf("the map's launch lost its agent: %s", got.Project.Launch)
	}
	for _, old := range []string{`"high"`, `"workspace-write"`} {
		w := post(t, srv, strings.Replace(body, old, `"unknown"`, 1))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("an unknown helper choice was accepted: %d %s", w.Code, w.Body.String())
		}
	}
	for _, caller := range []string{"", "not-a-conversation"} {
		w := post(t, srv, `{"kind":"session.close","target":"codex-beef0001","params":{"caller":"`+caller+`"}}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("an invalid caller was accepted: %d %s", w.Code, w.Body.String())
		}
	}
	if w := post(t, srv, `{"kind":"session.close","target":"codex-beef0001","params":{"caller":"`+closeThread+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("close before a snapshot: %d %s", w.Code, w.Body.String())
	}
	got = <-fake.got
	if got.Caller != closeThread || got.Target != "codex-beef0001" || got.Conversation != closeThread {
		t.Fatalf("the child close lost its scope: %+v", got)
	}
	if w := post(t, srv, `{"kind":"session.answer","target":"codex-beef0001","params":{"caller":"`+closeThread+`","ask":"toolu_q","picks":[[1]]}}`); w.Code != http.StatusOK {
		t.Fatalf("child answer: %d %s", w.Code, w.Body.String())
	}
	got = <-fake.got
	if got.Kind != action.SessionAnswer || got.Caller != closeThread || got.Conversation != closeThread || got.Answer == nil || got.Answer.AskID != "toolu_q" {
		t.Fatalf("the child answer lost its ownership gate: %+v", got)
	}
}

// A Claude start takes the model and the effort of the call into the launch
// of that start alone, held to what the map holds its own values to, and says
// them in the journal; codex's sandbox and roots are refused for it. Which
// options apply is decided for the agent that starts — the one the call names,
// or else the project's own — so the same call starts a codex thread with them
// all once the map says codex.
func TestAStartTakesItsOptionsForTheAgentThatStartsPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	id := fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth = client, &auth.Service{}
	open := func(t *testing.T, params string) (action.Request, map[string]any) {
		t.Helper()
		body := `{"kind":"session.open","params":{"path":"` + filepath.Join(root, "aacpanel") + `"` + params + `}}`
		if w := post(t, srv, body); w.Code != http.StatusOK {
			t.Fatalf("open with %s: %d %s", params, w.Code, w.Body.String())
		}
		var got action.Request
		select {
		case got = <-fake.got:
		case <-time.After(3 * time.Second):
			t.Fatal("the executor did not get the request")
		}
		list, err := srv.db.Actions(t.Context(), store.ActionsReq{Limit: 1})
		if err != nil || len(list) == 0 {
			t.Fatalf("the open did not reach the journal: %v", err)
		}
		return got, list[0].Params
	}
	launchOf := func(t *testing.T, got action.Request) map[string]any {
		t.Helper()
		var launch map[string]any
		if got.Project == nil || json.Unmarshal(got.Project.Launch, &launch) != nil {
			t.Fatalf("the executor got no launch: %+v", got.Project)
		}
		return launch
	}

	for _, agent := range []string{``, `,"agent":"claude"`} {
		got, journal := open(t, agent+`,"codex":{"model":"sonnet","effort":"max"}`)
		if launch := launchOf(t, got); launch["model"] != "sonnet" || launch["effort"] != "max" || got.Project.Codex != nil {
			t.Errorf("claude%s started with %v, codex options %+v: the call's model and effort were meant", agent, launch, got.Project.Codex)
		}
		if journal["model"] != "sonnet" || journal["effort"] != "max" || journal["codex"] != nil {
			t.Errorf("the journal holds %v: it does not say what claude%s started with", journal, agent)
		}
	}
	got, journal := open(t, ``)
	if launch := launchOf(t, got); launch["model"] != "opus" || launch["effort"] != "high" || journal["model"] != nil {
		t.Errorf("the next start took %v, journal %v: the map's own launch was meant", launch, journal)
	}

	for options, says := range map[string]string{
		`"effort":"ultra"`:         "ultracode is not among them",
		`"effort":"mystery"`:       `"mystery" is not one of low, medium, high, xhigh, max`,
		`"model":"gpt-6.1-sol"`:    "neither an alias nor a model id",
		`"sandbox":"read-only"`:    "sandbox and writableRoots are Codex options",
		`"writableRoots":["/srv"]`: "sandbox and writableRoots are Codex options",
	} {
		for _, agent := range []string{``, `,"agent":"claude"`} {
			body := `{"kind":"session.open","params":{"path":"` + filepath.Join(root, "aacpanel") + `"` + agent + `,"codex":{` + options + `}}}`
			if w := post(t, srv, body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), says) {
				t.Errorf("claude%s with %s: %d %q, meant 400 saying %q", agent, options, w.Code, w.Body.String(), says)
			}
		}
	}
	select {
	case got := <-fake.got:
		t.Fatalf("a refused start reached the executor: %+v", got)
	default:
	}

	if _, err := srv.db.UpdateProject(t.Context(), id, store.ProjectEdit{LaunchSet: map[string]any{"agent": "codex"}}); err != nil {
		t.Fatal(err)
	}
	got, journal = open(t, `,"codex":{"model":"gpt-6.1-sol","effort":"ultra","sandbox":"read-only"}`)
	launch := launchOf(t, got)
	if c := got.Project.Codex; c == nil || c.Model != "gpt-6.1-sol" || c.Effort != "ultra" || c.Sandbox != "read-only" ||
		launch["model"] != "opus" || launch["effort"] != "high" {
		t.Errorf("the codex project started with %+v over %v: the call's options for codex alone were meant", c, launch)
	}
	if journal["codex"] == nil || journal["model"] != nil {
		t.Errorf("the journal holds %v: it does not say what codex started with", journal)
	}
}

func TestAnAgyHelperChannelAndSleepingParentWakePG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth = client, &auth.Service{}

	// 1. session.open for an agy helper carries openedBy and Gemini start options,
	// and refuses non-Gemini models, unsupported efforts, and Codex sandbox options.
	base := `{"kind":"session.open","params":{"path":"` + filepath.Join(root, "aacpanel") +
		`","agent":"agy","openedBy":"` + closeThread + `","codex":{"model":"gemini-4-neon-low","effort":"low"}}}`
	if w := post(t, srv, base); w.Code != http.StatusOK {
		t.Fatalf("agy helper open: %d %s", w.Code, w.Body.String())
	}
	got := <-fake.got
	var launch map[string]any
	if err := json.Unmarshal(got.Project.Launch, &launch); err != nil || launch["agent"] != schema.AgentAgy {
		t.Fatalf("agy helper launch lost agent: %s", got.Project.Launch)
	}
	if got.Project.OpenedBy != closeThread || got.Project.Codex == nil ||
		got.Project.Codex.Model != "gemini-4-neon-low" || got.Project.Codex.Effort != "low" {
		t.Fatalf("agy helper lost caller or options: %+v", got.Project)
	}
	for _, bad := range []string{
		`{"model":"gpt-6.1-sol"}`,
		`{"effort":"ultra"}`,
		`{"effort":"max"}`,
		`{"sandbox":"read-only"}`,
		`{"writableRoots":["/srv"]}`,
	} {
		body := `{"kind":"session.open","params":{"path":"` + filepath.Join(root, "aacpanel") +
			`","agent":"agy","openedBy":"` + closeThread + `","codex":` + bad + `}}`
		if w := post(t, srv, body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid agy helper option %s was accepted: %d %s", bad, w.Code, w.Body.String())
		}
	}
	select {
	case req := <-fake.got:
		t.Fatalf("refused agy option reached executor: %+v", req)
	default:
	}

	// 2. Child close and answer for an agy helper carry Caller through the panel without waiting for a snapshot.
	if w := post(t, srv, `{"kind":"session.close","target":"gem-helper","params":{"caller":"`+closeThread+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("agy child close: %d %s", w.Code, w.Body.String())
	}
	got = <-fake.got
	if got.Kind != action.SessionClose || got.Target != "gem-helper" || got.Caller != closeThread || got.Conversation != closeThread {
		t.Fatalf("agy child close lost ownership scope: %+v", got)
	}
	if w := post(t, srv, `{"kind":"session.answer","target":"gem-helper","params":{"caller":"`+closeThread+`","ask":"call_ask_1","picks":[[1]]}}`); w.Code != http.StatusOK {
		t.Fatalf("agy child answer: %d %s", w.Code, w.Body.String())
	}
	got = <-fake.got
	if got.Kind != action.SessionAnswer || got.Target != "gem-helper" || got.Caller != closeThread ||
		got.Conversation != closeThread || got.Answer == nil || got.Answer.AskID != "call_ask_1" {
		t.Fatalf("agy child answer lost ownership gate: %+v", got)
	}

	// 3. A Gemini helper report wakes a sleeping agy parent via SessionThaw + SessionLetter,
	// lifts the pause, and logs the helper identity without private report text.
	s, p := pausedScene(t, true)
	p.Agent = schema.AgentAgy
	s.snap.Sessions = []livingRow{{
		LiveSession: host.LiveSession{
			Name: p.Session, SessionID: p.Conversation, CWD: s.dir,
			Agent: schema.AgentAgy, Transport: "stream",
		},
		Profile: "personal", Status: "idle", StatusAt: time.Now().Add(-time.Minute).UnixMilli(),
	}}
	s.publish()
	p = sleepTurn(t, s, p)

	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.srv.runAction(w, r.WithContext(context.WithValue(r.Context(), localKey{}, true)), true)
	}))
	t.Cleanup(panel.Close)

	report := action.HelperReport{Thread: s.row(9).Conversation, Parent: p.Conversation}
	h := session.Host{Panel: panel.URL}
	before := len(s.requests)
	const body = "The Gemini helper's complete final report"
	if err := h.Report(t.Context(), report, body); err != nil {
		t.Fatalf("agy helper report wake: %v", err)
	}
	s.drain()
	s.publish()
	sent := s.requests[before:]
	if len(sent) != 2 || sent[0].Kind != action.SessionThaw || sent[0].Conversation != p.Conversation || s.frozen[p.Conversation] {
		t.Fatalf("sleeping agy parent wake-up = %+v", sent)
	}
	delivered := sent[1]
	if delivered.Kind != action.SessionLetter || delivered.Target != p.Session || delivered.Text != body ||
		delivered.Report == nil || *delivered.Report != report || delivered.Conversation != p.Conversation {
		t.Fatalf("sleeping agy parent report delivery = %+v", delivered)
	}
	if rows, err := s.srv.sessionPauses(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("report left agy parent paused: %+v %v", rows, err)
	}
	pool, _ := s.srv.db.Pool()
	var params json.RawMessage
	if err := pool.QueryRow(t.Context(), `SELECT params FROM actions WHERE kind='session.letter' AND device_name='helper reports' ORDER BY id DESC LIMIT 1`).Scan(&params); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(params), body) || !strings.Contains(string(params), report.Thread) {
		t.Fatalf("report journal leaked private text or lost helper id: %s", params)
	}
}
