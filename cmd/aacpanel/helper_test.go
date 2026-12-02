package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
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
