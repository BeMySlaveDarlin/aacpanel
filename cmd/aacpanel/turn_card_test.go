package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/notify"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/store"
)

func TestTurnPutsTheAskIntoTheFeedPG(t *testing.T) {
	p := newPollProbe(t, t.Context(), "turn-card-phone")
	pool, err := p.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	host, err := p.db.HostID(t.Context(), "turn-card-host")
	if err != nil {
		t.Fatal(err)
	}
	const near, far = "aaaaaaaa-1111-4111-8111-000000000001", "aaaaaaaa-1111-4111-8111-000000000002"
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, "DELETE FROM acts WHERE conversation=ANY($1)", []string{requestConversation, near, far})
		pool.Exec(ctx, "DELETE FROM text_questions WHERE conversation=$1", requestConversation)
		pool.Exec(ctx, "DELETE FROM hosts WHERE id=$1", host)
	})
	if _, err := p.db.KeepLiving(t.Context(), host, "turn-card-boot", time.Now(), []store.LivingSession{
		{Conversation: requestConversation, Session: "sentinel", Contour: "work"},
		{Conversation: near, Session: "near", Contour: "work"},
		{Conversation: far, Session: "far", Contour: "home"},
	}); err != nil {
		t.Fatal(err)
	}
	blocking := false
	for conversation, title := range map[string]string{near: "Merge PR 5", far: "A card of another account"} {
		if _, err := p.db.CreateAct(t.Context(), conversation, title, act.Input{Kind: "do", Title: title, Blocking: &blocking,
			Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Press the button"}}}}); err != nil {
			t.Fatal(err)
		}
	}
	pushes := &pushStore{taken: make(chan time.Time, 16)}
	p.srv.push = notify.New(pushes, "")
	ctx, cancel := context.WithCancel(t.Context())
	pushDone, execDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(pushDone); p.srv.push.Run(ctx) }()
	q := &questionExecutor{action: "Merge PR 7"}
	path := socketPath(t, "card.sock")
	server := action.NewServer(path, q, time.Second)
	ln, err := server.Listen()
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer close(execDone); server.Run(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-pushDone; <-execDone })
	p.srv.exec = action.NewClient(path, time.Second)

	const text = "Publish? The checks passed."
	own := func() []act.Record {
		t.Helper()
		rows, err := p.db.ActsOf(t.Context(), requestConversation)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	for i, tc := range []struct {
		verdict string
		block   bool
	}{{"", true}, {personrequest.DraftAgent, true}, {personrequest.DraftNone, false}} {
		q.draft = personrequest.Draft{Verdict: tc.verdict}
		if got := turnRequest(t, p.srv, fmt.Sprintf("12345678-2222-4222-8222-%012d", i), text); got.Block != tc.block || len(own()) != 0 {
			t.Fatalf("draft %q: %+v, %d acts; want block %v and no act", tc.verdict, got, len(own()), tc.block)
		}
	}
	if len(q.drafted.Cards) != 1 || q.drafted.Cards[0].Title != "Merge PR 5" || q.drafted.Action != "Merge PR 7" {
		t.Fatalf("the draft was told of %+v; want the open card of its own contour alone", q.drafted)
	}

	q.draft = personrequest.Draft{Verdict: personrequest.DraftCard, Title: "Merge PR 7", Steps: []personrequest.Step{{Who: "you", Text: "Merge it", Command: "gh pr merge 7"}, {Who: "agent", Text: "Watch it"}}}
	before := q.drafts.Load()
	for range 2 {
		if got := turnRequest(t, p.srv, "12345678-2222-4222-8222-999999999999", text); got.Block {
			t.Fatalf("a turn whose ask is a card was held: %+v", got)
		}
	}
	rows := own()
	if len(rows) != 1 || rows[0].Body.Source != act.SourcePanel || !rows[0].Chain() || rows[0].Body.Chain[0].Command != "gh pr merge 7" || q.drafts.Load()-before != 1 {
		t.Fatalf("the card: %+v after %d drafts", rows, q.drafts.Load()-before)
	}
	taken(t, pushes, time.Second, "the drafted card")

	before = q.drafts.Load()
	if got := turnRequest(t, p.srv, "12345678-2222-4222-8222-888888888888", text); got.Block || q.drafts.Load() != before {
		t.Fatalf("a session with its own open card: %+v, %d drafts", got, q.drafts.Load()-before)
	}
}
