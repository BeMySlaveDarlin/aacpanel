package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

const claimPeerID = "44444444-4444-4444-8444-444444444444"
const claimOpenerID = "55555555-5555-4555-8555-555555555555"

func newClaimsServer(t *testing.T) (*Server, *parentQuestionExecutor) {
	t.Helper()
	p := newPollProbe(t, t.Context(), t.Name())
	p.srv.host = hostWith(t, `{"sessions":[{"sessionId":"`+requestConversation+`","session":"sentinel","cwd":"/srv/claim-sender"},{"sessionId":"`+claimPeerID+`","session":"claim-peer","cwd":"/srv/claim-peer","configDir":"/account/claims"},{"sessionId":"`+questionForeignID+`","session":"claim-foreign"},{"sessionId":"`+claimOpenerID+`","session":"claim-opener"}]}`)
	e := parentQuestionClient(t, p.srv, nil)
	pool, _ := p.db.Pool()
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM acts WHERE kind='claim' AND peer='claim-peer'`) })
	return p.srv, e
}

func claimPost(t *testing.T, s *Server, target string, params map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"kind": action.SessionLetter, "target": target, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return post(t, s, string(raw))
}

func sentClaim(t *testing.T, s *Server, expects string, due *int) act.Record {
	t.Helper()
	params := map[string]any{"from": requestConversation, "text": "Ship the release\nKeep the text.", "expects": expects}
	if due != nil {
		params["due"] = *due
	}
	w := claimPost(t, s, "claim-peer", params)
	if w.Code != http.StatusOK {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
	var reply struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Claim.ID == "" {
		t.Fatalf("claim: %s %v", w.Body.String(), err)
	}
	return reply.Claim
}

func TestClaimLettersValidateTheirSidesAndCloseAfterDeliveryPG(t *testing.T) {
	s, e := newClaimsServer(t)
	minute := 1
	row := sentClaim(t, s, "done", &minute)
	if row.Title != "Ship the release" || row.Peer != "claim-peer" || row.Due == nil {
		t.Fatalf("claim: %+v", row)
	}
	sent := e.sent()
	if len(sent) != 1 || sent[0].From != requestConversation || sent[0].Text != row.ClaimLetter("Ship the release\nKeep the text.", time.Now()) {
		t.Fatalf("letter: %+v", sent)
	}
	for _, params := range []map[string]any{
		{"from": claimPeerID, "text": "Work", "expects": "reply", "re": row.ID},
		{"from": questionForeignID, "text": "Ready", "re": row.ID},
	} {
		w := claimPost(t, s, "", params)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusConflict {
			t.Fatalf("invalid reply: %d %s", w.Code, w.Body.String())
		}
	}
	w := claimPost(t, s, "claim-foreign", map[string]any{"from": claimPeerID, "text": "Ready", "re": row.ID})
	if w.Code != http.StatusConflict {
		t.Fatalf("wrong to: %d %s", w.Code, w.Body.String())
	}
	if len(e.sent()) != 1 {
		t.Fatal("invalid claim reply reached the executor")
	}
	for _, outcome := range []string{"reply", "done"} {
		w = claimPost(t, s, "", map[string]any{"from": claimPeerID, "text": "Progress", "re": row.ID, "outcome": outcome})
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", outcome, w.Code, w.Body.String())
		}
		lease, err := s.db.LockClaim(t.Context(), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := "open"
		if outcome == "done" {
			want = "answered"
		}
		if lease.Record.State != want {
			t.Fatalf("%s closed incorrectly: %+v", outcome, lease.Record)
		}
		lease.Close(t.Context())
	}
	sent = e.sent()
	if sent[2].Target != "sentinel" || sent[2].Text != row.Reply("done", "Progress") {
		t.Fatalf("reply letter: %+v", sent[2])
	}
	w = claimPost(t, s, "", map[string]any{"from": claimPeerID, "text": "Again", "re": row.ID})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "answered") {
		t.Fatalf("closed reply: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Acts []act.Record `json:"acts"`
	}
	w = httptest.NewRecorder()
	s.apiActs(w, httptest.NewRequest(http.MethodGet, "/api/acts?session="+claimPeerID, nil))
	if json.Unmarshal(w.Body.Bytes(), &payload) != nil || len(payload.Acts) != 1 || !payload.Acts[0].Incoming {
		t.Fatalf("incoming acts: %s", w.Body.String())
	}
}

func TestClaimDeliveryFailureLeavesNoNewClaimAndKeepsAnAnswerOpenPG(t *testing.T) {
	s, _ := newClaimsServer(t)
	good := s.exec
	failed, _ := startFakeExec(t, action.Response{OK: false, Error: "no letter input"})
	s.exec = failed
	w := claimPost(t, s, "claim-peer", map[string]any{"from": requestConversation, "text": "Work", "expects": "reply"})
	if w.Code != http.StatusBadGateway {
		t.Fatalf("refusal: %d %s", w.Code, w.Body.String())
	}
	rows, err := s.db.OpenClaims(t.Context(), []string{"claim-peer"})
	if err != nil || len(rows) != 0 {
		t.Fatalf("rejected claim survived: %+v %v", rows, err)
	}
	s.exec = good
	row := sentClaim(t, s, "reply", nil)
	s.exec = failed
	w = claimPost(t, s, "", map[string]any{"from": claimPeerID, "text": "Ready", "re": row.ID})
	if w.Code != http.StatusBadGateway {
		t.Fatalf("answer refusal: %d %s", w.Code, w.Body.String())
	}
	rows, err = s.db.OpenClaims(t.Context(), []string{"claim-peer"})
	if err != nil || len(rows) != 1 || rows[0].ID != row.ID {
		t.Fatalf("failed answer closed: %+v %v", rows, err)
	}
}

func TestClaimSnapshotAndWithdrawalsStaySeparateFromThePersonsMovePG(t *testing.T) {
	s, e := newClaimsServer(t)
	row := sentClaim(t, s, "reply", nil)
	legacy := chainAPI(t, s, map[string]any{"conversation": requestConversation, "id": row.ID, "withdraw": true})
	if legacy.Code != http.StatusConflict {
		t.Fatalf("a request operation withdrew a claim: %d %s", legacy.Code, legacy.Body.String())
	}
	raw, _ := s.host.JSON()
	var data struct {
		Sessions []struct {
			Session string        `json:"session"`
			Claims  sessionClaims `json:"claims"`
			Waiting []waitingItem `json:"waiting"`
		} `json:"sessions"`
	}
	payload := s.sessionsWaiting(t.Context(), raw)
	if err := json.Unmarshal(payload, &data); err != nil {
		t.Fatal(err)
	}
	for _, session := range data.Sessions {
		if session.Claims.Out == nil || session.Claims.In == nil {
			t.Fatalf("missing empty lists: %s", payload)
		}
		for _, item := range session.Waiting {
			if item.ID == row.ID {
				t.Fatal("a claim is the person's move")
			}
		}
		if session.Session == "sentinel" && (len(session.Claims.Out) != 1 || session.Claims.Out[0].Peer != "claim-peer") {
			t.Fatalf("outgoing snapshot: %+v", session)
		}
		if session.Session == "claim-peer" && (len(session.Claims.In) != 1 || session.Claims.In[0].From != "sentinel") {
			t.Fatalf("incoming snapshot: %+v", session)
		}
	}
	w := claimPost(t, s, "", map[string]any{"from": requestConversation, "re": row.ID, "outcome": "withdraw", "text": "No longer needed"})
	if w.Code != http.StatusOK {
		t.Fatalf("sender withdrawal: %d %s", w.Code, w.Body.String())
	}
	row = sentClaim(t, s, "done", nil)
	w = post(t, s, `{"kind":"act.withdraw","target":"sentinel","params":{"act":"`+row.ID+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("person withdrawal: %d %s", w.Code, w.Body.String())
	}
	lease, err := s.db.LockClaim(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Record.State != "withdrawn" || lease.Record.AnsweredBy != "person" {
		t.Fatalf("person mark: %+v", lease.Record)
	}
	lease.Close(t.Context())
	sent := e.sent()
	if len(sent) != 5 || sent[3].Claim != row.ID || sent[3].Text != "The person withdrew claim "+row.ID+" from sentinel." || sent[4].Text != "The person withdrew your claim "+row.ID+" to claim-peer." {
		t.Fatalf("withdrawal letters: %+v", sent)
	}
	blocking := false
	other, err := s.db.CreateAct(t.Context(), requestConversation, "sentinel", act.Input{Kind: "do", Title: "Other", Body: act.Body{Steps: "Do it"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := s.db.Pool()
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM acts WHERE id=$1`, other.ID) })
	w = post(t, s, `{"kind":"act.withdraw","target":"sentinel","params":{"act":"`+other.ID+`"}}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("non-claim withdrawal: %d", w.Code)
	}
}

func TestClaimLadderWaitsTellsTheParentOnceAndStopsOnClosurePG(t *testing.T) {
	s, e := newClaimsServer(t)
	e.opening = &action.Opening{Name: "claim-opener", Conversation: claimOpenerID, Letters: true}
	minute := 1
	row := sentClaim(t, s, "reply", &minute)
	start := len(e.sent())
	poll := func(at time.Time, want int) {
		t.Helper()
		if err := s.pollClaims(t.Context(), at); err != nil {
			t.Fatal(err)
		}
		if got := len(e.sent()) - start; got != want {
			t.Fatalf("at %s: got %d letters, want %d: %+v", at, got, want, e.sent())
		}
	}
	poll(row.Due.Add(-time.Second), 0)
	poll(*row.Due, 1)
	poll(row.Due.Add(4*time.Minute), 1)
	poll(row.Due.Add(5*time.Minute+time.Second), 3)
	poll(row.Due.Add(5*time.Minute+time.Second), 3)
	sent := e.sent()[start:]
	if sent[0].Target != "claim-peer" || sent[1].Target != "claim-opener" || sent[2].Target != "sentinel" || !strings.Contains(sent[2].Text, "The parent claim-opener was told.") || !strings.Contains(sent[2].Text, "overdue for 5 min;") || !strings.Contains(sent[2].Text, "The person is told in 5 min.") || !strings.Contains(sent[1].Text, "due 5 min ago.") {
		t.Fatalf("ladder letters: %+v", sent)
	}
	for i, letter := range sent {
		if letter.Claim != row.ID || letter.MessageID == "" || (i > 0 && letter.MessageID == sent[i-1].MessageID) {
			t.Fatalf("rung identity: %+v", letter)
		}
	}
	w := claimPost(t, s, "", map[string]any{"from": claimPeerID, "text": "Ready", "re": row.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body.String())
	}
	poll(row.Due.Add(20*time.Minute), 4)
}

func TestClaimLadderSkipsTheParentWhenDisabledOrAbsentPG(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		name := "absent"
		if disabled {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			s, e := newClaimsServer(t)
			if disabled {
				e.opening = &action.Opening{Name: "claim-opener", Conversation: claimOpenerID, Letters: true}
				pool, _ := s.db.Pool()
				var profile int
				if err := pool.QueryRow(t.Context(), `INSERT INTO profiles(name,config_dir,prefix,launch) VALUES ($1,'/account/claims','/srv/claims','{"parentQuestions":false,"parentQuestionWait":2}') RETURNING id`, t.Name()).Scan(&profile); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM profiles WHERE id=$1`, profile) })
			}
			store := &pushStore{taken: make(chan time.Time, 8)}
			s.push = notify.New(store, "")
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); s.push.Run(ctx) }()
			t.Cleanup(func() { cancel(); <-done })
			minute := 1
			row := sentClaim(t, s, "done", &minute)
			noDue := sentClaim(t, s, "reply", nil)
			if err := s.pollClaims(t.Context(), *row.Due); err != nil {
				t.Fatal(err)
			}
			lease, err := s.db.LockClaim(t.Context(), row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if lease.Record.Rung != 1 {
				t.Fatalf("first rung: %+v", lease.Record)
			}
			lease.Close(t.Context())
			wait := 5 * time.Minute
			if disabled {
				wait = 2 * time.Minute
			}
			if err := s.pollClaims(t.Context(), row.Due.Add(wait)); err != nil {
				t.Fatal(err)
			}
			taken(t, store, time.Second, "the overdue claim")
			sent := e.sent()
			if len(sent) != 4 || sent[2].Target != "claim-peer" || sent[3].Target != "sentinel" || !strings.Contains(sent[3].Text, "The person is told now.") {
				t.Fatalf("skipped parent: %+v", sent)
			}
			lease, err = s.db.LockClaim(t.Context(), row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if lease.Record.Rung != 3 {
				t.Fatalf("parent not skipped: %+v", lease.Record)
			}
			lease.Close(t.Context())
			lease, err = s.db.LockClaim(t.Context(), noDue.ID)
			if err != nil {
				t.Fatal(err)
			}
			if lease.Record.Rung != 0 {
				t.Fatal("claim without due escalated")
			}
			lease.Close(t.Context())
			if err := s.pollClaims(t.Context(), row.Due.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if len(e.sent()) != 4 {
				t.Fatal("a rung was delivered twice")
			}
			nothingTaken(t, store, 20*time.Millisecond, "a repeated ladder pass")
		})
	}
}

func TestClaimDueInheritsFromTheRecipientAndAnExplicitDueWinsPG(t *testing.T) {
	s, _ := newClaimsServer(t)
	pool, _ := s.db.Pool()
	var profile, group, project int
	if err := pool.QueryRow(t.Context(), `INSERT INTO profiles(name,config_dir,prefix,launch) VALUES ($1,'/account/claims','/srv/claims','{"claimDue":7}') RETURNING id`, t.Name()).Scan(&profile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM profile_projects WHERE id=$1`, project)
		pool.Exec(context.Background(), `DELETE FROM profile_groups WHERE id=$1`, group)
		pool.Exec(context.Background(), `DELETE FROM profiles WHERE id=$1`, profile)
	})
	if err := pool.QueryRow(t.Context(), `INSERT INTO profile_groups(profile_id,name) VALUES ($1,'work') RETURNING id`, profile).Scan(&group); err != nil {
		t.Fatal(err)
	}
	if row := sentClaim(t, s, "reply", nil); row.Body.Due == nil || *row.Body.Due != 7 {
		t.Fatalf("contour due: %+v", row)
	}
	if err := pool.QueryRow(t.Context(), `INSERT INTO profile_projects(group_id,name,path,session_name,launch) VALUES ($1,'peer','/srv/claim-peer','claim-peer','{"claimDue":3}') RETURNING id`, group).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if row := sentClaim(t, s, "reply", nil); row.Body.Due == nil || *row.Body.Due != 3 {
		t.Fatalf("project due: %+v", row)
	}
	explicit := 2
	if row := sentClaim(t, s, "reply", &explicit); row.Body.Due == nil || *row.Body.Due != 2 {
		t.Fatalf("explicit due: %+v", row)
	}
}

func TestClaimLadderPushesAfterTheParentsWaitAndConsumesFailedDeliveryPG(t *testing.T) {
	s, e := newClaimsServer(t)
	e.opening = &action.Opening{Name: "claim-opener", Conversation: claimOpenerID, Letters: true}
	store := &pushStore{taken: make(chan time.Time, 8)}
	s.push = notify.New(store, "")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.push.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	minute := 1
	row := sentClaim(t, s, "reply", &minute)
	if err := s.pollClaims(t.Context(), row.Due.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	nothingTaken(t, store, 20*time.Millisecond, "the parent's wait")
	if err := s.pollClaims(t.Context(), row.Due.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	taken(t, store, time.Second, "the unanswered parent stage")
	if err := s.pollClaims(t.Context(), row.Due.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nothingTaken(t, store, 20*time.Millisecond, "a completed ladder")
	failed, _ := startFakeExec(t, action.Response{OK: false, Error: "no input"})
	s.exec = failed
	row, err := s.db.CreateClaim(t.Context(), requestConversation, "sentinel", "claim-peer", claimPeerID, "Undelivered reminder", act.ClaimInput{Expects: "reply", Due: &minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.pollClaims(t.Context(), *row.Due); err != nil {
		t.Fatal(err)
	}
	lease, err := s.db.LockClaim(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Record.Rung != 1 {
		t.Fatal("a failed delivery did not consume its rung")
	}
	lease.Close(t.Context())
}

func TestClaimProtocolHeaderDoesNotTakeTheLettersTextAllowancePG(t *testing.T) {
	s, e := newClaimsServer(t)
	text := strings.Repeat("x", action.TextMax)
	w := claimPost(t, s, "claim-peer", map[string]any{"from": requestConversation, "text": text, "expects": "reply"})
	if w.Code != http.StatusOK {
		t.Fatalf("maximum letter: %d %s", w.Code, w.Body.String())
	}
	sent := e.sent()
	if len(sent) != 1 || !strings.HasSuffix(sent[0].Text, "\n\n"+text) {
		t.Fatal("the claim protocol cut the letter")
	}
}

func TestClaimLettersKeepTheOrdinaryLettersReachPG(t *testing.T) {
	s, _ := newClaimsServer(t)
	s.host = hostWith(t, `{"sessions":[{"sessionId":"`+requestConversation+`","session":"sentinel","outside":true},{"sessionId":"`+claimPeerID+`","session":"claim-peer","outside":true}]}`)
	sentClaim(t, s, "reply", nil)
	s.host = hostWith(t, `{"sessions":[{"sessionId":"`+requestConversation+`","session":"sentinel"},{"sessionId":"`+claimPeerID+`","session":"claim-peer","agent":"codex","outside":true}]}`)
	w := claimPost(t, s, "claim-peer", map[string]any{"from": requestConversation, "text": "Work", "expects": "reply"})
	if w.Code != http.StatusConflict {
		t.Fatalf("a claim reached an independent codex: %d %s", w.Code, w.Body.String())
	}
}

// claimState reads a claim's state and who settled it.
func claimState(t *testing.T, s *Server, id string) (string, string) {
	t.Helper()
	lease, err := s.db.LockClaim(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(t.Context())
	return lease.Record.State, lease.Record.AnsweredBy
}

const claimSenderOnly = `{"sessions":[{"sessionId":"` + requestConversation + `","session":"sentinel","cwd":"/srv/claim-sender"}]}`
const claimBoth = `{"sessions":[{"sessionId":"` + requestConversation + `","session":"sentinel","cwd":"/srv/claim-sender"},{"sessionId":"` + claimPeerID + `","session":"claim-peer","cwd":"/srv/claim-peer","configDir":"/account/claims"}]}`

func assertClosedClaimLetter(t *testing.T, letters []action.Request, row act.Record) {
	t.Helper()
	var matched []action.Request
	for _, l := range letters {
		if l.Kind == action.SessionLetter && l.Claim == row.ID && l.Target == row.Session {
			matched = append(matched, l)
		}
	}
	if len(matched) != 1 {
		t.Fatalf("expected 1 closed-claim letter for %s to %s, got %+v (all=%+v)", row.ID, row.Session, matched, letters)
	}
	l := matched[0]
	if l.From != "" || l.MessageID == "" {
		t.Fatalf("closed-claim letter must be a deduplicated panel letter: %+v", l)
	}
	for _, want := range []string{row.ID, row.Title, row.Peer, "closed"} {
		if !strings.Contains(l.Text, want) {
			t.Fatalf("closed-claim letter missing %q: %s", want, l.Text)
		}
	}
}

func TestClaimWithdrawalReachesNoGoneRecipientAndStillClosesPG(t *testing.T) {
	s, e := newClaimsServer(t)
	row := sentClaim(t, s, "done", nil)
	s.host = hostWith(t, claimSenderOnly)
	w := claimPost(t, s, "", map[string]any{"from": requestConversation, "text": "Taking it back", "re": row.ID, "outcome": "withdraw"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "is gone") {
		t.Fatalf("withdrawal: %d %s", w.Code, w.Body.String())
	}
	if len(e.sent()) != 1 {
		t.Fatalf("a letter went to a gone recipient: %+v", e.sent())
	}
	if state, by := claimState(t, s, row.ID); state != "withdrawn" || by != "sentinel" {
		t.Fatalf("withdrawn claim: %s by %s", state, by)
	}
}

func TestClaimsOfARecipientGoneForAnHourAreDeclinedPG(t *testing.T) {
	s, e := newClaimsServer(t)
	state := func(row act.Record) string {
		got, _ := claimState(t, s, row.ID)
		return got
	}

	dropped := sentClaim(t, s, "done", nil)
	start := time.Now()
	s.host = hostWith(t, claimSenderOnly)
	for _, at := range []time.Duration{0, 59 * time.Minute} {
		if err := s.sweepOrphanClaims(t.Context(), start.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if got := state(dropped); got != "open" {
		t.Fatalf("closed before the hour: %s", got)
	}
	before := len(e.sent())
	if err := s.sweepOrphanClaims(t.Context(), start.Add(61*time.Minute)); err != nil {
		t.Fatal(err)
	}
	lease, err := s.db.LockClaim(t.Context(), dropped.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Record.State != "declined" || lease.Record.AnsweredBy != "panel" ||
		lease.Record.Answer == nil || lease.Record.Answer.Outcome != "cant" {
		lease.Close(t.Context())
		t.Fatalf("claim of a recipient gone for an hour: %+v answer=%+v", lease.Record, lease.Record.Answer)
	}
	lease.Close(t.Context())
	assertClosedClaimLetter(t, e.sent()[before:], dropped)

	// A recipient back for a while starts the hour over from when it was last seen.
	s.host = hostWith(t, claimBoth)
	back := sentClaim(t, s, "reply", nil)
	start = time.Now()
	s.host = hostWith(t, claimSenderOnly)
	if err := s.sweepOrphanClaims(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	s.host = hostWith(t, claimBoth)
	if err := s.sweepOrphanClaims(t.Context(), start.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.host = hostWith(t, claimSenderOnly)
	for _, at := range []time.Duration{40 * time.Minute, 61 * time.Minute, 89 * time.Minute} {
		if err := s.sweepOrphanClaims(t.Context(), start.Add(at)); err != nil {
			t.Fatal(err)
		}
		if got := state(back); got != "open" {
			t.Fatalf("claim of a recipient back within the hour (%s): %s", at, got)
		}
	}
	before = len(e.sent())
	if err := s.sweepOrphanClaims(t.Context(), start.Add(91*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := state(back); got != "declined" {
		t.Fatalf("claim of a recipient gone an hour after it came back: %s", got)
	}
	assertClosedClaimLetter(t, e.sent()[before:], back)

	s.host = hostWith(t, claimBoth)
	kept := sentClaim(t, s, "done", nil)
	s.host = hostWith(t, `{"sessions":[]}`)
	if err := s.sweepOrphanClaims(t.Context(), start.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := state(kept); got != "open" {
		t.Fatalf("an empty snapshot declined a claim: %s", got)
	}
}

func TestClaimDeclinesAndNotifiesSenderOnSessionClosePG(t *testing.T) {
	senderOutgoing := func(s *Server) []claimItem {
		raw, err := s.host.JSON()
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Sessions []struct {
				Session string        `json:"session"`
				Claims  sessionClaims `json:"claims"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(s.sessionsWaiting(t.Context(), raw), &data); err != nil {
			t.Fatal(err)
		}
		for _, sess := range data.Sessions {
			if sess.Session == "sentinel" {
				return sess.Claims.Out
			}
		}
		t.Fatalf("sentinel missing from sessionsWaiting: %+v", data.Sessions)
		return nil
	}

	assertDeclined := func(t *testing.T, s *Server, e *parentQuestionExecutor, row act.Record, before int) {
		t.Helper()
		lease, err := s.db.LockClaim(t.Context(), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Close(t.Context())
		if lease.Record.State != "declined" || lease.Record.AnsweredBy != "panel" ||
			lease.Record.Answer == nil || lease.Record.Answer.Outcome != "cant" {
			t.Fatalf("closed claim = %+v answer=%+v, want declined/cant by panel", lease.Record, lease.Record.Answer)
		}
		assertClosedClaimLetter(t, e.sent()[before:], row)
	}

	t.Run("direct close", func(t *testing.T) {
		s, e := newClaimsServer(t)
		row := sentClaim(t, s, "done", nil)
		if out := senderOutgoing(s); len(out) != 1 || out[0].Peer != "claim-peer" {
			t.Fatalf("initial outgoing claims = %+v", out)
		}
		before := len(e.sent())
		if w := post(t, s, `{"kind":"session.close","target":"claim-peer","params":{}}`); w.Code != http.StatusOK {
			t.Fatalf("close: %d %s", w.Code, w.Body.String())
		}
		assertDeclined(t, s, e, row, before)
		if out := senderOutgoing(s); len(out) != 0 {
			t.Fatalf("outgoing claims after close = %+v, want empty", out)
		}
	})

	t.Run("direct kill", func(t *testing.T) {
		s, e := newClaimsServer(t)
		row := sentClaim(t, s, "reply", nil)
		before := len(e.sent())
		if w := post(t, s, `{"kind":"session.kill","target":"claim-peer","params":{}}`); w.Code != http.StatusOK {
			t.Fatalf("kill: %d %s", w.Code, w.Body.String())
		}
		assertDeclined(t, s, e, row, before)
	})

	t.Run("child session_close", func(t *testing.T) {
		s, e := newClaimsServer(t)
		pool, _ := s.db.Pool()
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE kind='claim' AND peer='claim-opener'`)
		})
		childClaim := sentClaim(t, s, "done", nil)
		w := claimPost(t, s, "claim-opener", map[string]any{"from": requestConversation, "text": "Parent work\nDetails", "expects": "done"})
		if w.Code != http.StatusOK {
			t.Fatalf("parent claim: %d %s", w.Code, w.Body.String())
		}
		var parentReply struct {
			Claim act.Record `json:"claim"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &parentReply); err != nil {
			t.Fatal(err)
		}
		before := len(e.sent())
		if w := post(t, s, `{"kind":"session.close","target":"claim-peer","params":{"caller":"`+claimOpenerID+`"}}`); w.Code != http.StatusOK {
			t.Fatalf("child close: %d %s", w.Code, w.Body.String())
		}
		assertDeclined(t, s, e, childClaim, before)
		if state, _ := claimState(t, s, parentReply.Claim.ID); state != "open" {
			t.Fatalf("parent claim declined by child close: %s", state)
		}
	})

	t.Run("self session_close", func(t *testing.T) {
		s, e := newClaimsServer(t)
		row := sentClaim(t, s, "done", nil)
		before := len(e.sent())
		if w := post(t, s, `{"kind":"session.close","target":"","params":{"conversation":"`+claimPeerID+`"}}`); w.Code != http.StatusOK {
			t.Fatalf("self close: %d %s", w.Code, w.Body.String())
		}
		assertDeclined(t, s, e, row, before)
	})

	t.Run("sleep close keeps claim open", func(t *testing.T) {
		s, e := newClaimsServer(t)
		row := sentClaim(t, s, "done", nil)
		before := len(e.sent())
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/actions", strings.NewReader(`{"kind":"session.close","target":"claim-peer","params":{"conversation":"`+claimPeerID+`","sleeping":true}}`))
		req = req.WithContext(context.WithValue(req.Context(), sleepActionKey{}, true))
		s.runAction(w, req, true)
		if w.Code != http.StatusOK {
			t.Fatalf("sleep close: %d %s", w.Code, w.Body.String())
		}
		if state, _ := claimState(t, s, row.ID); state != "open" {
			t.Fatalf("sleep close declined claim: %s", state)
		}
		for _, req := range e.sent()[before:] {
			if req.Kind == action.SessionLetter {
				t.Fatalf("sleep close sent unexpected letter: %+v", req)
			}
		}
	})

	t.Run("failed close keeps claim open", func(t *testing.T) {
		s, e := newClaimsServer(t)
		row := sentClaim(t, s, "done", nil)
		before := len(e.sent())
		failed, _ := startFakeExec(t, action.Response{OK: false, Error: "session busy"})
		s.exec = failed
		if w := post(t, s, `{"kind":"session.close","target":"claim-peer","params":{}}`); w.Code == http.StatusOK {
			t.Fatalf("expected failed close, got 200")
		}
		if state, _ := claimState(t, s, row.ID); state != "open" {
			t.Fatalf("failed close declined claim: %s", state)
		}
		if len(e.sent()) != before {
			t.Fatalf("failed close sent letter: %+v", e.sent()[before:])
		}
	})

	t.Run("sleeping session close", func(t *testing.T) {
		s, e := newClaimsServer(t)
		s.hostName = "claims-sleep-host"
		row := sentClaim(t, s, "done", nil)
		hostID, err := s.db.HostID(t.Context(), s.hostName)
		if err != nil {
			t.Fatal(err)
		}
		pool, _ := s.db.Pool()
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM session_pauses WHERE host_id=$1 AND conversation=$2`, hostID, claimPeerID)
		})
		snapBytes, _ := json.Marshal(host.LiveSession{Name: "claim-peer", SessionID: claimPeerID, CWD: "/srv/claim-peer", Transport: "stream"})
		if err := s.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
			LivingSession: store.LivingSession{Conversation: claimPeerID, Session: "claim-peer", CWD: "/srv/claim-peer", Transport: "stream"},
			Snapshot:      snapBytes,
			Sleeping:      true,
			CommandAt:     time.Now().Add(-time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		s.host = hostWith(t, claimSenderOnly)
		before := len(e.sent())
		if w := post(t, s, `{"kind":"session.close","target":"claim-peer","params":{}}`); w.Code != http.StatusOK {
			t.Fatalf("sleeping close: %d %s", w.Code, w.Body.String())
		}
		assertDeclined(t, s, e, row, before)
	})

	t.Run("prepared close", func(t *testing.T) {
		srv, fake, dir := restartServer(t)
		pool, _ := srv.db.Pool()
		now := time.Now().UTC().Truncate(time.Second)
		rawSnap, err := json.Marshal(map[string]any{
			"at":         now.Add(2 * time.Second).Unix(),
			"sessionsAt": now.Add(2 * time.Second).Unix(),
			"sessions": []restartSession{
				{LiveSession: host.LiveSession{Name: "sentinel", SessionID: requestConversation, CWD: "/srv/claim-sender"}, Status: "idle"},
				{LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: switchSID, CWD: dir, Transport: "stream"}, Status: "idle"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.host = host.NewReader(snapshotWith(t, string(rawSnap)))
		w := claimPost(t, srv, "aacpanel-2", map[string]any{"from": requestConversation, "text": "Finish audit\nDetails", "expects": "done"})
		if w.Code != http.StatusOK {
			t.Fatalf("send claim: %d %s", w.Code, w.Body.String())
		}
		var reply struct {
			Claim act.Record `json:"claim"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id=$1`, reply.Claim.ID) })
		<-fake.got // initial claim letter

		if err := srv.db.BeginPreparation(t.Context(), switchSID, "aacpanel-2", store.PrepareClose, now); err != nil {
			t.Fatal(err)
		}
		if accepted, err := srv.db.ReadyRestartCycle(t.Context(), switchSID, "", now.Add(time.Second)); err != nil || !accepted {
			t.Fatalf("ReadyRestartCycle = (%v, %v)", accepted, err)
		}
		if err := srv.restartOnce(t.Context(), now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		var reqs []action.Request
		for len(fake.got) > 0 {
			req := <-fake.got
			if req.Ask == "" {
				reqs = append(reqs, req)
			}
		}
		if len(reqs) != 2 || reqs[0].Kind != action.SessionClose || reqs[0].Target != "aacpanel-2" {
			t.Fatalf("prepared close requests = %+v, want [SessionClose, SessionLetter]", reqs)
		}
		lease, err := srv.db.LockClaim(t.Context(), reply.Claim.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Close(t.Context())
		if lease.Record.State != "declined" || lease.Record.AnsweredBy != "panel" ||
			lease.Record.Answer == nil || lease.Record.Answer.Outcome != "cant" {
			t.Fatalf("prepared close claim = %+v answer=%+v", lease.Record, lease.Record.Answer)
		}
		assertClosedClaimLetter(t, reqs[1:], reply.Claim)
	})
}

func TestOrphanClaimCountdownSurvivesServerRestartPG(t *testing.T) {
	s1, e := newClaimsServer(t)
	row := sentClaim(t, s1, "done", nil)
	start := time.Now()
	initLease, err := s1.db.LockClaim(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if initLease.Record.PeerSeen == nil {
		initLease.Close(t.Context())
		t.Fatal("CreateClaim did not record peer_seen_at")
	}
	initLease.Close(t.Context())
	if err := s1.sweepOrphanClaims(t.Context(), start.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s1.host = hostWith(t, claimSenderOnly)
	if err := s1.sweepOrphanClaims(t.Context(), start.Add(40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if state, _ := claimState(t, s1, row.ID); state != "open" {
		t.Fatalf("declined early at +40m: %s", state)
	}

	// Simulate a service restart: fresh Server with no in-memory orphan state.
	s2 := &Server{db: s1.db, host: s1.host, exec: s1.exec, hostName: s1.hostName}
	for _, at := range []time.Duration{40 * time.Minute, 69 * time.Minute} {
		if err := s2.sweepOrphanClaims(t.Context(), start.Add(at)); err != nil {
			t.Fatal(err)
		}
		if state, _ := claimState(t, s2, row.ID); state != "open" {
			t.Fatalf("declined before 1h from last seen (+%s): %s", at, state)
		}
	}
	before := len(e.sent())
	if err := s2.sweepOrphanClaims(t.Context(), start.Add(71*time.Minute)); err != nil {
		t.Fatal(err)
	}
	lease, err := s2.db.LockClaim(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(t.Context())
	if lease.Record.State != "declined" || lease.Record.AnsweredBy != "panel" ||
		lease.Record.Answer == nil || lease.Record.Answer.Outcome != "cant" {
		t.Fatalf("orphan claim after restart and 1h absent: %+v answer=%+v", lease.Record, lease.Record.Answer)
	}
	assertClosedClaimLetter(t, e.sent()[before:], row)
}
