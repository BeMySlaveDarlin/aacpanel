package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/question"
	"aacpanel/internal/request"
)

func requestStore(t *testing.T) *Store {
	t.Helper()
	return sharedStore(t)
}

func TestRequestOwnershipAndAnswerPersistencePG(t *testing.T) {
	s := requestStore(t)
	blocking := true
	r, err := s.CreateAct(t.Context(), "request-owner", "work", act.Input{Kind: "do", Title: "Restart the router", Body: act.Body{Steps: "Run reboot"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Open() || !request.ValidID(r.ID) || r.Created.IsZero() {
		t.Fatalf("created: %+v", r)
	}
	if err := s.WithdrawAct(t.Context(), "another-session", "work", r.ID); !errors.Is(err, ErrActClosed) {
		t.Fatalf("another session withdrew: %v", err)
	}
	lease, err := s.LockAct(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(context.Background())
	if err := lease.Finish(t.Context(), "cant", "The router is unreachable."); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ActsOf(t.Context(), "request-owner")
	if err != nil {
		t.Fatal(err)
	}
	var found act.Record
	for _, row := range rows {
		if row.ID == r.ID {
			found = row
		}
	}
	if found.Open() || found.State != "declined" || found.Answer == nil || found.Answer.Outcome != "cant" || found.Answer.Note != "The router is unreachable." {
		t.Fatalf("answer: %+v", found)
	}
	if other, err := s.LockAct(t.Context(), r.ID); !errors.Is(err, ErrActClosed) {
		if other != nil {
			other.Close(t.Context())
		}
		t.Fatalf("second answer: %v", err)
	}
	if err := s.WithdrawAct(t.Context(), "request-owner", "work", r.ID); !errors.Is(err, ErrActClosed) {
		t.Fatalf("withdraw answered: %v", err)
	}
}

func TestUnsentRequestRemainsOpenAndWithdrawalWinsPG(t *testing.T) {
	s := requestStore(t)
	blocking := false
	r, err := s.CreateAct(t.Context(), "request-release", "work", act.Input{Kind: "do", Title: "Sign in", Body: act.Body{Steps: "Open the browser"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.LockAct(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A second device cannot reserve the same task while its answer is in flight.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if other, err := s.LockAct(ctx, r.ID); err == nil {
		other.Close(t.Context())
		t.Fatal("two devices reserved one request")
	}
	lease.Close(t.Context())
	if err := s.WithdrawAct(t.Context(), "request-release", "work", r.ID); err != nil {
		t.Fatal(err)
	}
	if other, err := s.LockAct(t.Context(), r.ID); !errors.Is(err, ErrActClosed) {
		if other != nil {
			other.Close(t.Context())
		}
		t.Fatalf("withdrawn request answered: %v", err)
	}
}

func TestActKindsAndAnswersPG(t *testing.T) {
	s := requestStore(t)
	blocking := false
	cases := []struct {
		kind, answer, state string
		body                act.Body
	}{
		{"do", "done", "answered", act.Body{Steps: "Run it"}},
		{"do", "cant", "declined", act.Body{Steps: "Run it"}},
		{"secret", "decline", "declined", act.Body{Name: "github-token"}},
		{"secret", "save", "answered", act.Body{Name: "db.env"}},
		{"ask", "", "open", act.Body{Source: "prose", Message: "message", What: "Publish?", Questions: []question.Question{{Question: "Publish?"}}}},
		{"call", "", "open", act.Body{}},
	}
	for _, c := range cases {
		t.Run(c.kind+"/"+c.answer, func(t *testing.T) {
			conversation := "act-kinds-" + c.kind + "-" + c.answer
			row, err := s.CreateAct(t.Context(), conversation, "work", act.Input{Kind: c.kind, Title: "A turn", Body: c.body, Blocking: &blocking})
			if err != nil {
				t.Fatal(err)
			}
			lease, err := s.LockAct(t.Context(), row.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close(t.Context())
			if c.answer == "save" {
				err = lease.SaveSecret(t.Context(), "/srv/secrets/db.env")
			} else if c.answer != "" {
				err = lease.Finish(t.Context(), c.answer, " No access. ")
			} else {
				lease.Close(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.ActsOf(t.Context(), conversation)
			if err != nil || len(rows) != 1 {
				t.Fatalf("act: %+v %v", rows, err)
			}
			got := rows[0]
			if got.State != c.state || got.Open() != (got.Closed == nil) {
				t.Fatalf("state: %+v", got)
			}
			if c.answer != "" {
				if got.AnsweredBy != "person" || got.Answer == nil {
					t.Fatalf("answer: %+v", got)
				}
				if c.answer == "save" {
					if got.Answer.Path != "/srv/secrets/db.env" {
						t.Fatalf("path: %+v", got.Answer)
					}
				} else if (c.kind == "do" && got.Answer.Outcome != c.answer) || (c.kind == "secret" && got.Answer.Outcome != "") || got.Answer.Note != "No access." {
					t.Fatalf("answer body: %+v", got.Answer)
				}
				if other, err := s.LockAct(t.Context(), row.ID); !errors.Is(err, ErrActClosed) {
					if other != nil {
						other.Close(t.Context())
					}
					t.Fatalf("closed act locked: %v", err)
				}
			}
		})
	}
}

func TestSavingASecretSettlesOnlyItsOpenActsAcrossConversationsPG(t *testing.T) {
	s := requestStore(t)
	blocking := false
	ids := map[string]string{}
	for _, name := range []string{"first", "second", "declined", "other"} {
		secret := "release.env"
		if name == "other" {
			secret = "other.env"
		}
		row, err := s.CreateAct(t.Context(), "act-secret-"+name, "work", act.Input{Kind: "secret", Title: "Token", Body: act.Body{Name: secret}, Blocking: &blocking})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = row.ID
	}
	lease, err := s.LockAct(t.Context(), ids["declined"])
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Finish(t.Context(), "decline", "No."); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerSecrets(t.Context(), "release.env", "/srv/secrets/release.env"); err != nil {
		t.Fatal(err)
	}
	for name, id := range ids {
		rows, err := s.ActsOf(t.Context(), "act-secret-"+name)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %+v %v", name, rows, err)
		}
		row := rows[0]
		want := "answered"
		if name == "other" {
			want = "open"
		}
		if name == "declined" {
			want = "declined"
		}
		if row.ID != id || row.State != want {
			t.Fatalf("%s: %+v", name, row)
		}
		if want == "answered" && (row.Answer == nil || row.Answer.Path != "/srv/secrets/release.env" || row.AnsweredBy != "person") {
			t.Fatalf("saved: %+v", row)
		}
	}
}

func TestAnAskPutAwayClosesDeclinedWithoutAnswersPG(t *testing.T) {
	s := requestStore(t)
	blocking := false
	row, err := s.CreateAct(t.Context(), "act-ask-away", "work", act.Input{Kind: "ask", Title: "Who fixes it?", Blocking: &blocking,
		Body: act.Body{Source: "tool", Questions: []question.Question{{Question: "Who fixes it?", Options: []question.Option{{Label: "Max"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.LockAct(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A failed finish must not leave the row locked for the tests after it.
	t.Cleanup(func() { lease.Close(context.Background()) })
	if err := lease.Finish(t.Context(), "decline", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ActsOf(t.Context(), "act-ask-away")
	if err != nil || len(rows) != 1 {
		t.Fatalf("acts: %+v %v", rows, err)
	}
	got := rows[0]
	if got.State != "declined" || got.Closed == nil || got.AnsweredBy != "person" || got.Answer == nil ||
		got.Answer.Outcome != "decline" || len(got.Answer.Answers) != 0 {
		t.Fatalf("the question put away: %+v %+v", got, got.Answer)
	}
}

// A terminal left on a step that no longer runs is work for the poll, in an
// open chain and in a failed one alike; a chain whose steps hold no terminal is
// not.
func TestActiveChainsListATerminalItsStepNoLongerNeedsPG(t *testing.T) {
	s := requestStore(t)
	blocking := true
	exit, failed := 0, 3
	chain := func(state string, step int, first *request.Output) string {
		t.Helper()
		row, err := s.CreateAct(t.Context(), "act-chain-terms", "work", act.Input{Kind: "do", Title: "Release", Blocking: &blocking,
			Body: act.Body{Chain: []request.Step{{Who: "you", Text: "Login", Command: "login"}, {Who: "agent", Text: "Verify"}}}})
		if err != nil {
			t.Fatal(err)
		}
		lease, err := s.LockChain(t.Context(), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lease.Close(context.Background()) })
		lease.Record.State, lease.Record.Step, lease.Record.Outputs[0] = state, &step, first
		if err := lease.SaveChain(t.Context()); err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	onAgent := chain("open", 2, &request.Output{State: "done", Term: "t-1a2b3c4d", Exit: &exit, Tail: "signed in"})
	onFailure := chain("failed", 1, &request.Output{State: "failed", Term: "t-5e6f7a8b", Exit: &failed, Tail: "denied"})
	closed := chain("open", 2, &request.Output{State: "done", Exit: &exit, Tail: "signed in"})
	notStarted := chain("open", 1, nil)
	rows, err := s.ActiveChains(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, row := range rows {
		listed[row.ID] = true
	}
	if !listed[onAgent] || !listed[onFailure] || listed[closed] || listed[notStarted] {
		t.Fatalf("open on the agent's step %v, failed %v, terminal closed %v, not started %v",
			listed[onAgent], listed[onFailure], listed[closed], listed[notStarted])
	}
}

func TestActsQueriesEdgeCasesPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	const (
		convA = "acts-edge-a"
		convB = "acts-edge-b"
		convC = "acts-edge-c"
	)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE conversation = ANY($1) OR peer_conversation = ANY($1)`, []string{convA, convB, convC})
	})

	blocking := false
	openDo, err := s.CreateAct(t.Context(), convA, "sess-a", act.Input{Kind: "do", Title: "Open do", Body: act.Body{Steps: "run"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	failedChain, err := s.CreateAct(t.Context(), convA, "sess-a", act.Input{Kind: "do", Title: "Failed chain", Blocking: &blocking,
		Body: act.Body{Chain: []request.Step{{Who: "you", Text: "Step"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE acts SET state='failed' WHERE id=$1`, failedChain.ID); err != nil {
		t.Fatal(err)
	}
	closedDo, err := s.CreateAct(t.Context(), convA, "sess-a", act.Input{Kind: "do", Title: "Closed do", Body: act.Body{Steps: "done"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawAct(t.Context(), convA, "sess-a", closedDo.ID); err != nil {
		t.Fatal(err)
	}
	otherDo, err := s.CreateAct(t.Context(), convC, "sess-c", act.Input{Kind: "do", Title: "Other do", Body: act.Body{Steps: "other"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	claimBA, err := s.CreateClaim(t.Context(), convB, "sess-b", "sess-a", convA, "Incoming claim", act.ClaimInput{Expects: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	closedClaimBA, err := s.CreateClaim(t.Context(), convB, "sess-b", "sess-a", convA, "Closed incoming", act.ClaimInput{Expects: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	if lease, err := s.LockClaim(t.Context(), closedClaimBA.ID); err != nil {
		t.Fatal(err)
	} else if err := lease.FinishClaim(t.Context(), "withdraw", "sess-b"); err != nil {
		lease.Close(t.Context())
		t.Fatal(err)
	}

	if got, err := s.OpenActs(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("OpenActs(nil) = (%+v, %v), want empty", got, err)
	}
	openA, err := s.OpenActs(t.Context(), []string{convA})
	if err != nil {
		t.Fatal(err)
	}
	if len(openA) != 2 || openA[0].ID != openDo.ID || openA[1].ID != failedChain.ID {
		t.Fatalf("OpenActs(convA) = %+v, want [%s %s] (open + failed only, no closed/other/incoming claim)", openA, openDo.ID, failedChain.ID)
	}

	ofA, err := s.ActsOf(t.Context(), convA)
	if err != nil {
		t.Fatal(err)
	}
	if len(ofA) != 5 {
		t.Fatalf("ActsOf(convA) returned %d acts, want 5: %+v", len(ofA), ofA)
	}
	gotByID := map[string]act.Record{}
	for _, r := range ofA {
		gotByID[r.ID] = r
	}
	for _, id := range []string{openDo.ID, failedChain.ID, closedDo.ID, claimBA.ID, closedClaimBA.ID} {
		if _, ok := gotByID[id]; !ok {
			t.Errorf("ActsOf(convA) missing %s", id)
		}
	}
	if gotByID[otherDo.ID].ID != "" {
		t.Errorf("ActsOf(convA) leaked other conversation act %s", otherDo.ID)
	}
	if !gotByID[claimBA.ID].Incoming || !gotByID[closedClaimBA.ID].Incoming || gotByID[openDo.ID].Incoming {
		t.Errorf("ActsOf(convA) Incoming flags wrong: claim=%v closedClaim=%v do=%v",
			gotByID[claimBA.ID].Incoming, gotByID[closedClaimBA.ID].Incoming, gotByID[openDo.ID].Incoming)
	}
	for i := 1; i < len(ofA); i++ {
		if ofA[i].Created.Before(ofA[i-1].Created) || (ofA[i].Created.Equal(ofA[i-1].Created) && ofA[i].ID < ofA[i-1].ID) {
			t.Errorf("ActsOf(convA) out of order at %d", i)
		}
	}

	allClaims, err := s.AllOpenClaims(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	foundClaim, foundClosed := false, false
	for _, c := range allClaims {
		if c.ID == claimBA.ID {
			foundClaim = true
		}
		if c.ID == closedClaimBA.ID {
			foundClosed = true
		}
	}
	if !foundClaim || foundClosed {
		t.Fatalf("AllOpenClaims: open=%v closed=%v", foundClaim, foundClosed)
	}

	sec, err := s.CreateAct(t.Context(), convA, "sess-a", act.Input{Kind: "secret", Title: "Edge secret", Body: act.Body{Name: "acts-edge-secret"}, Blocking: &blocking})
	if err != nil {
		t.Fatal(err)
	}
	secs, err := s.OpenSecretActs(t.Context(), "acts-edge-secret")
	if err != nil || len(secs) != 1 || secs[0].ID != sec.ID {
		t.Fatalf("OpenSecretActs = (%+v, %v), want [%s]", secs, err, sec.ID)
	}
	if err := s.AnswerSecrets(t.Context(), "acts-edge-secret", "/tmp/edge"); err != nil {
		t.Fatal(err)
	}
	if secs, err := s.OpenSecretActs(t.Context(), "acts-edge-secret"); err != nil || len(secs) != 0 {
		t.Fatalf("OpenSecretActs after answer = (%+v, %v), want empty", secs, err)
	}

	callAt := time.Now().Truncate(time.Second)
	if err := s.CallAct(t.Context(), convA, "sess-a", callAt, false); err != nil {
		t.Fatal(err)
	}
	if unseen, err := s.UnseenCalls(t.Context()); err != nil || !unseen[convA].Equal(callAt) {
		t.Fatalf("UnseenCalls = (%v, %v), want %v", unseen[convA], err, callAt)
	}
	if err := s.SeeCalls(t.Context(), "sess-a", convA); err != nil {
		t.Fatal(err)
	}
	if unseen, err := s.UnseenCalls(t.Context()); err != nil {
		t.Fatal(err)
	} else if _, ok := unseen[convA]; ok {
		t.Fatalf("UnseenCalls still contains %s after SeeCalls", convA)
	}
}
