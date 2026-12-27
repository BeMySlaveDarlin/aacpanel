package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/host"
	"aacpanel/internal/store"
)

// The feed of the panel recognises the answers to a brief by their whole text
// and draws them as a card; the samples it is checked against are the ones
// read here. A reply worded otherwise than its sample is one the feed no
// longer recognises: the sample, and the feed's parser with it, change in the
// same commit as the words.
func TestBriefReplyIsTheOneTheFeedReads(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "check", "testdata", "panel-said.json"))
	if err != nil {
		t.Fatal(err)
	}
	var samples struct {
		Brief []struct {
			Input struct {
				Brief     chat.Brief       `json:"brief"`
				Draft     store.BriefDraft `json:"draft"`
				Dismissed bool             `json:"dismissed"`
			} `json:"input"`
			Text string `json:"text"`
		} `json:"brief"`
	}
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatalf("the samples do not parse: %v", err)
	}
	if len(samples.Brief) == 0 {
		t.Fatal("no samples of a brief reply: the check compares nothing")
	}
	checked := 0
	for i, sample := range samples.Brief {
		if !sample.Input.Brief.DecisionForm() {
			continue
		}
		checked++
		t.Run(fmt.Sprintf("%s/%d", sample.Input.Brief.ID, i), func(t *testing.T) {
			got := briefReply(&sample.Input.Brief, sample.Input.Draft)
			if sample.Input.Dismissed {
				got = briefDismissal(&sample.Input.Brief, *sample.Input.Draft.DecisionAnswers)
			}
			if got != sample.Text {
				t.Errorf("the brief is answered as\n%q\nand the feed reads\n%q", got, sample.Text)
			}
		})
	}
	if checked == 0 {
		t.Fatal("no samples of decision replies")
	}
}

func TestBriefsWithoutACollectorSayWhy(t *testing.T) {
	srv := &Server{}
	for _, call := range []struct {
		name string
		run  func(http.ResponseWriter, *http.Request)
	}{
		{"/api/briefs", srv.apiBriefs},
		{"/api/briefs/{id}", srv.apiBrief},
	} {
		w := httptest.NewRecorder()
		call.run(w, httptest.NewRequest(http.MethodGet, "/api/briefs", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s with no collector gave %d, expected 503", call.name, w.Code)
		}
	}
}

func TestBriefsListComesBackAsCards(t *testing.T) {
	agent := startAgent(t, map[string]any{
		"ok": true,
		"briefs": []map[string]any{
			{"id": "rollout-decisions", "title": "Prepare the rollout", "decisions": 7},
		},
	})
	srv := &Server{chat: chat.New(agent.path)}

	w := httptest.NewRecorder()
	srv.apiBriefs(w, httptest.NewRequest(http.MethodGet, "/api/briefs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Briefs []chat.BriefCard `json:"briefs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Briefs) != 1 || body.Briefs[0].Decisions != 7 {
		t.Fatalf("the shelf came back as %+v", body.Briefs)
	}
}

func TestQuestionBriefStaysOnTheShelfButCannotBeOpenedOrAnswered(t *testing.T) {
	legacy := map[string]any{"id": "legacy", "title": "Legacy", "questions": []any{map[string]any{"id": "one", "kind": "pick"}}}
	agent := startAgent(t, map[string]any{
		"ok": true, "brief": legacy, "dropped": "legacy",
		"briefs": []any{map[string]any{"id": "legacy", "title": "Legacy", "questions": 1}},
	})
	srv := &Server{chat: chat.New(agent.path)}
	w := httptest.NewRecorder()
	srv.apiBriefs(w, httptest.NewRequest(http.MethodGet, "/api/briefs", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"legacy"`) {
		t.Fatalf("the question document broke the shelf: %d %s", w.Code, w.Body.String())
	}
	for _, call := range []struct {
		method string
		run    func(http.ResponseWriter, *http.Request)
	}{
		{http.MethodGet, srv.apiBrief},
		{http.MethodPut, srv.apiBriefDraft},
		{http.MethodPost, srv.apiBriefSend},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(call.method, "/api/briefs/legacy", strings.NewReader(`{"answers":{"one":{"picks":["A"]}}}`))
		r.SetPathValue("id", "legacy")
		call.run(w, r)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "format is not supported") {
			t.Errorf("%s accepted the question form: %d %s", call.method, w.Code, w.Body.String())
		}
	}
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/briefs/legacy", nil)
	r.SetPathValue("id", "legacy")
	srv.apiBriefDrop(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("the unsupported document cannot be removed: %d %s", w.Code, w.Body.String())
	}
}

// The documents live on the host, so the shelf and a brief open with no
// database at all — what goes missing is the answers, not the reading.
func TestBriefsOpenWithoutADatabase(t *testing.T) {
	agent := startAgentSeq(t,
		map[string]any{"ok": true, "briefs": []map[string]any{
			{"id": "rollout-decisions", "title": "Prepare the rollout", "decisions": 3},
		}},
		map[string]any{"ok": true, "brief": decisionBrief(t)},
	)
	srv := &Server{chat: chat.New(agent.path)}

	w := httptest.NewRecorder()
	srv.apiBriefs(w, httptest.NewRequest(http.MethodGet, "/api/briefs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("the shelf with no database gave %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/briefs/rollout-decisions", nil)
	r.SetPathValue("id", "rollout-decisions")
	srv.apiBrief(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("a brief with no database gave %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.Reply, "0 of 3 decided") {
		t.Errorf("the reply built with no draft behind it says: %q", body.Reply)
	}

	// Saving, on the other hand, has nowhere to go and says so.
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPut, "/api/briefs/rollout-decisions",
		strings.NewReader(`{"answers":{}}`))
	r.SetPathValue("id", "rollout-decisions")
	srv.apiBriefDraft(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("saving a draft with no database gave %d, expected 503", w.Code)
	}
}

func TestBriefsListRefusesASessionThatIsNotAnID(t *testing.T) {
	agent := startAgent(t, map[string]any{"ok": true, "briefs": []any{}})
	srv := &Server{chat: chat.New(agent.path)}

	w := httptest.NewRecorder()
	srv.apiBriefs(w, httptest.NewRequest(http.MethodGet, "/api/briefs?session=sentinel", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a session name went to the collector as an id: %d", w.Code)
	}
}

func TestBriefRefusesANameThatIsNotAName(t *testing.T) {
	agent := startAgent(t, map[string]any{"ok": true})
	srv := &Server{chat: chat.New(agent.path)}

	for _, bad := range []string{"../../etc/passwd", "Seven", "", "a b"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/briefs/x", nil)
		r.SetPathValue("id", bad)
		srv.apiBrief(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("the name %q reached the collector: %d", bad, w.Code)
		}
	}
}

// Removing a brief from the panel takes the document off the shelf of the host
// and the answers to it out of the database: answers to a brief nobody can open
// are a record with nothing behind it.
func TestRemovingABriefTakesTheAnswersWithItPG(t *testing.T) {
	db := sharedDB(t)

	agent := startAgent(t, map[string]any{"ok": true, "dropped": "brief-to-remove"})
	srv := &Server{db: db, chat: chat.New(agent.path)}

	if err := db.SaveBriefDecisions(t.Context(), "brief-to-remove", "2026-09-08T03:00:00Z",
		store.BriefDecisions{Decisions: map[string]store.BriefAnswer{"order": {Picks: []string{"A"}}}}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/briefs/brief-to-remove", nil)
	r.SetPathValue("id", "brief-to-remove")
	srv.apiBriefDrop(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}

	// The panel asks for the whole of it: no directory, because the person
	// reading it removes what they are looking at.
	req := <-agent.got
	if req.DropBrief == nil || req.DropBrief.ID != "brief-to-remove" {
		t.Fatalf("what went to the collector: %+v", req.DropBrief)
	}
	if req.DropBrief.CWD != "" {
		t.Errorf("the panel named a directory (%q) and would be refused its own brief", req.DropBrief.CWD)
	}

	draft, err := db.BriefDraftOf(t.Context(), "brief-to-remove", "2026-09-08T03:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if draft.Decided() != 0 {
		t.Errorf("the answers outlived the document: %+v", draft.DecisionAnswers)
	}
}

// A name the route would refuse never reaches the collector.
func TestABriefIsNotRemovedUnderANameThatIsNotOne(t *testing.T) {
	agent := startAgent(t, map[string]any{"ok": true, "dropped": "x"})
	srv := &Server{chat: chat.New(agent.path)}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/briefs/x", nil)
	r.SetPathValue("id", "../secret")
	srv.apiBriefDrop(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	select {
	case req := <-agent.got:
		t.Errorf("the collector was asked anyway: %+v", req.DropBrief)
	default:
	}
}

// The collector and the panel must agree on the maximum decision count.
func TestADraftHoldsAnAnswerForEveryDecisionADocumentMayCarry(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "agent", "briefs.py"))
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^MAX_DECISIONS\s*=\s*(\d+)`).FindSubmatch(raw)
	if found == nil {
		t.Fatal("the collector names no decision ceiling")
	}
	count, err := strconv.Atoi(string(found[1]))
	if err != nil {
		t.Fatal(err)
	}
	doc := decisionBrief(t)
	doc.Decisions = nil
	answers := store.BriefDecisions{Decisions: map[string]store.BriefAnswer{}}
	for i := range count {
		id := fmt.Sprintf("d%d", i)
		doc.Decisions = append(doc.Decisions, chat.BriefDecision{ID: id, Options: []chat.BriefOption{{Key: "A"}, {Key: "B"}}})
		answers.Decisions[id] = store.BriefAnswer{Picks: []string{"A"}}
	}
	if _, err := cleanBriefDecisions(doc, answers); err != nil {
		t.Fatalf("a fully answered document was refused: %v", err)
	}
}

// shelfAgent stands in for the collector with a shelf of one brief, which a
// test swaps the way a session removes its brief and publishes it again: the
// collector serves both and never tells the panel which happened.
type shelfAgent struct {
	path  string
	mu    sync.Mutex
	doc   *chat.Brief
	stuck bool // the document cannot be taken off
	drops int
}

func startShelf(t *testing.T, doc *chat.Brief) *shelfAgent {
	t.Helper()
	a := &shelfAgent{path: socketPath(t, "chat.sock"), doc: doc}
	ln, err := net.Listen("unix", a.path)
	if err != nil {
		t.Fatalf("the agent socket: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				body, _ := io.ReadAll(conn)
				var req chat.Req
				_ = json.Unmarshal(body, &req)
				a.mu.Lock()
				defer a.mu.Unlock()
				doc := *a.doc
				var reply any = map[string]any{"ok": false, "error": "the fake shelf answers the shelf and a brief"}
				switch {
				case req.Briefs != nil:
					card := chat.BriefCard{ID: doc.ID, SessionID: doc.SessionID, Title: doc.Title,
						At: doc.At, FirstAt: doc.FirstAt, Decisions: len(doc.Decisions)}
					reply = map[string]any{"ok": true, "briefs": []chat.BriefCard{card}}
				case req.Brief == doc.ID:
					reply = map[string]any{"ok": true, "brief": &doc}
				case req.DropBrief != nil && a.stuck:
					reply = map[string]any{"ok": false, "error": "the brief was not removed: the disk is read-only"}
				case req.DropBrief != nil:
					a.drops++
					reply = map[string]any{"ok": true, "dropped": req.DropBrief.ID}
				}
				out, _ := json.Marshal(reply)
				_, _ = conn.Write(out)
			}()
		}
	}()
	return a
}

func (a *shelfAgent) publish(doc *chat.Brief) {
	a.mu.Lock()
	a.doc = doc
	a.mu.Unlock()
}

// briefDesk is the panel over a fake shelf and a real database, driven the
// way the brief screen drives it.
type briefDesk struct {
	t   *testing.T
	srv *Server
	id  string
}

func openBriefDesk(t *testing.T, doc *chat.Brief) (*briefDesk, *shelfAgent) {
	t.Helper()
	db := sharedDB(t)
	shelf := startShelf(t, doc)
	return &briefDesk{t: t, srv: &Server{db: db, chat: chat.New(shelf.path)}, id: doc.ID}, shelf
}

func (d *briefDesk) request(method, body string, handler func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
	d.t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/api/briefs/"+d.id, strings.NewReader(body))
	r.SetPathValue("id", d.id)
	handler(w, r)
	return w
}

func (d *briefDesk) save(answers string) int {
	d.t.Helper()
	return d.request(http.MethodPut, `{"answers":`+answers+`}`, d.srv.apiBriefDraft).Code
}

func (d *briefDesk) send() int {
	d.t.Helper()
	d.srv.host = host.NewReader(snapshotWith(d.t, `{"sessions":[{"session":"author","cwd":"/srv/proj"}]}`))
	client, _ := startFakeExec(d.t, action.Response{OK: true})
	d.srv.exec = client
	return d.request(http.MethodPost, "", d.srv.apiBriefSend).Code
}

func (d *briefDesk) open() (map[string]store.BriefAnswer, string) {
	d.t.Helper()
	w := d.request(http.MethodGet, "", d.srv.apiBrief)
	if w.Code != http.StatusOK {
		d.t.Fatalf("the brief opened with %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Draft store.BriefDraft `json:"draft"`
		Reply string           `json:"reply"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		d.t.Fatal(err)
	}
	return body.Draft.DecisionAnswers.Decisions, body.Reply
}

// card is the row of the brief on the shelf: how far it got and whether it
// went, which is also what a session starting in the project hears about.
func (d *briefDesk) card() (answered int, sent bool) {
	d.t.Helper()
	w := httptest.NewRecorder()
	d.srv.apiBriefs(w, httptest.NewRequest(http.MethodGet, "/api/briefs", nil))
	if w.Code != http.StatusOK {
		d.t.Fatalf("the shelf opened with %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Briefs []struct {
			Answered int  `json:"answered"`
			Sent     bool `json:"sent"`
		} `json:"briefs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Briefs) != 1 {
		d.t.Fatalf("the shelf came back as %s (%v)", w.Body.String(), err)
	}
	return body.Briefs[0].Answered, body.Briefs[0].Sent
}

func publishedAt(t *testing.T, id, at string) *chat.Brief {
	doc := decisionBrief(t)
	doc.ID, doc.At = id, at
	return doc
}

// A session takes its brief off the shelf and publishes one under the same
// name. The collector does both without the panel, and the new document is
// another brief: the answers the person began on the first turn up nowhere —
// not on its screen, not on the shelf, not in the text that would go into
// the session. A reissue of the new one keeps what was given to it.
func TestABriefRemovedAndPublishedAgainComesWithoutTheOldAnswersPG(t *testing.T) {
	desk, shelf := openBriefDesk(t, publishedAt(t, "published-twice", "2026-09-08T03:00:00Z"))

	if code := desk.save(`{"decisions":{"order":{"picks":["A"],"note":"lab first"},"checks":{"note":"k = 2"}}}`); code != http.StatusOK {
		t.Fatalf("the first answers were saved with %d", code)
	}
	if answers, _ := desk.open(); len(answers) != 2 {
		t.Fatalf("the draft of the first publication came back as %+v", answers)
	}

	shelf.publish(publishedAt(t, "published-twice", "2026-09-08T05:00:00Z"))

	answers, reply := desk.open()
	if len(answers) != 0 {
		t.Errorf("the brief published again opened with the answers of the removed one: %+v", answers)
	}
	if !strings.Contains(reply, "0 of 3 decided") || strings.Contains(reply, "lab first") {
		t.Errorf("the text for the session carries the removed brief's answers:\n%s", reply)
	}
	if answered, sent := desk.card(); answered != 0 || sent {
		t.Errorf("the shelf counts %d answers (sent %v) on a brief nobody has answered", answered, sent)
	}

	if code := desk.save(`{"decisions":{"checks":{"picks":["A"]}}}`); code != http.StatusOK {
		t.Fatalf("an answer to the new brief was saved with %d", code)
	}
	reissue := publishedAt(t, "published-twice", "2026-09-08T06:00:00Z")
	reissue.FirstAt = "2026-09-08T05:00:00Z"
	shelf.publish(reissue)
	answers, _ = desk.open()
	if len(answers) != 1 || len(answers["checks"].Picks) != 1 || answers["checks"].Picks[0] != "A" {
		t.Errorf("a reissue of the new brief came back with %+v, not the one answer given to it", answers)
	}
	if answered, _ := desk.card(); answered != 1 {
		t.Errorf("the shelf counts %d answers on the reissue, not the one given", answered)
	}
}

// The mark that a brief went into its session belongs to that publication
// too: the brief published again under its name is still to be answered, and
// a mark carried over would lock its fields and hide it from the session
// starting in the project.
func TestTheSentMarkOfARemovedBriefDoesNotCarryOverPG(t *testing.T) {
	desk, shelf := openBriefDesk(t, publishedAt(t, "sent-then-published-again", "2026-09-08T03:00:00Z"))

	if code := desk.save(`{"decisions":{"order":{"picks":["B"]}}}`); code != http.StatusOK {
		t.Fatalf("the first answers were saved with %d", code)
	}
	if code := desk.send(); code != http.StatusOK {
		t.Fatalf("the first brief was marked sent with %d", code)
	}

	shelf.publish(publishedAt(t, "sent-then-published-again", "2026-09-08T05:00:00Z"))

	if answered, sent := desk.card(); answered != 0 || sent {
		t.Errorf("the brief published again stands on the shelf with %d answers, sent %v", answered, sent)
	}
	if answers, _ := desk.open(); len(answers) != 0 {
		t.Errorf("the new brief took the removed one's answers with it: %+v", answers)
	}
	if code := desk.save(`{"decisions":{"checks":{"picks":["A"]}}}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if code := desk.send(); code != http.StatusOK {
		t.Fatalf("sending the new brief gave %d: the mark of the removed one held it", code)
	}

	shelf.publish(publishedAt(t, "sent-then-published-again", "2026-09-08T07:00:00Z"))
	if code := desk.save(`{"decisions":{"order":{"picks":["A"]}}}`); code != http.StatusOK {
		t.Errorf("an answer to a third publication gave %d: the sent mark of the second held it", code)
	}
	if answered, sent := desk.card(); answered != 1 || sent {
		t.Errorf("the third publication, answered once and never sent, stands with %d answers, sent %v", answered, sent)
	}
	if code := desk.save(`{"decisions":{"order":{"picks":["B"]}}}`); code != http.StatusOK {
		t.Errorf("a second answer to the third publication gave %d: the draft took the old mark on", code)
	}
}
