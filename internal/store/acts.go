package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/question"
	"aacpanel/internal/request"
	"github.com/jackc/pgx/v5"
)

var ErrActClosed = errors.New("the act has already been answered or withdrawn")

const actColumns = `id, conversation, session, kind, blocking, title, body, state, created_at, closed_at, answer, answered_by, step, outputs, notice, notified, coalesce(peer,''), coalesce(peer_conversation,''), peer_seen_at, due_at, rung, rung_at`

func readAct(row pgx.Row) (act.Record, error) {
	var r act.Record
	err := row.Scan(&r.ID, &r.Conversation, &r.Session, &r.Kind, &r.Blocking, &r.Title, &r.Body, &r.State, &r.Created, &r.Closed, &r.Answer, &r.AnsweredBy, &r.Step, &r.Outputs, &r.Notice, &r.Notified, &r.Peer, &r.PeerConversation, &r.PeerSeen, &r.Due, &r.Rung, &r.RungAt)
	r.Overdue = r.Kind == "claim" && r.Open() && r.Due != nil && !time.Now().Before(*r.Due)
	return r, err
}

func (s *Store) CreateAct(ctx context.Context, conversation, session string, input act.Input) (act.Record, error) {
	input.Clean()
	if err := input.Validate(); err != nil {
		return act.Record{}, err
	}
	if input.ID != "" {
		return act.Record{}, errors.New("a withdrawal creates no act")
	}
	if input.Kind == "claim" {
		return act.Record{}, errors.New("a claim needs its recipient")
	}
	pool, err := s.Pool()
	if err != nil {
		return act.Record{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return act.Record{}, err
	}
	var step *int
	var outputs []*request.Output
	if input.Body.Chain != nil {
		n := 1
		step = &n
		outputs = make([]*request.Output, len(input.Body.Chain))
	}
	return readAct(pool.QueryRow(ctx, `INSERT INTO acts (id,conversation,session,kind,blocking,title,body,step,outputs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+actColumns, hex.EncodeToString(id[:]), conversation, session, input.Kind, *input.Blocking, input.Title, input.Body, step, outputs))
}

func (s *Store) OpenActs(ctx context.Context, conversations []string) ([]act.Record, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	if len(conversations) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `SELECT `+actColumns+` FROM acts WHERE conversation=ANY($1) AND state IN ('open','failed') ORDER BY created_at,id`, conversations)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (act.Record, error) { return readAct(row) })
}

// StandingCards are the open requests of the contour a conversation runs in,
// its own among them, by the contour each conversation was last seen under. A
// card of another contour is never told: its words belong to another account.
func (s *Store) StandingCards(ctx context.Context, conversation string) ([]act.Record, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		WITH seen AS (
			SELECT DISTINCT ON (conversation) conversation, contour FROM session_living
			 WHERE conversation = $1 OR conversation IN (SELECT conversation FROM acts WHERE kind='do' AND state IN ('open','failed'))
			 ORDER BY conversation, seen_at DESC
		)
		SELECT `+actColumns+` FROM acts WHERE kind='do' AND state IN ('open','failed') AND conversation IN (
			SELECT o.conversation FROM seen o JOIN seen me ON me.conversation = $1 AND me.contour = o.contour
			UNION SELECT $1
		) ORDER BY created_at DESC, id LIMIT $2`, conversation, request.DraftCardsMax)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (act.Record, error) { return readAct(row) })
}

func (s *Store) ActsOf(ctx context.Context, conversation string) ([]act.Record, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT `+actColumns+` FROM acts WHERE conversation=$1 OR (kind='claim' AND peer_conversation=$1) ORDER BY created_at,id`, conversation)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (act.Record, error) { return readAct(row) })
	for i := range list {
		list[i].Incoming = list[i].Kind == "claim" && list[i].PeerConversation == conversation
	}
	return list, err
}

func (s *Store) ActByID(ctx context.Context, id string) (act.Record, bool, error) {
	pool, err := s.Pool()
	if err != nil {
		return act.Record{}, false, err
	}
	r, err := readAct(pool.QueryRow(ctx, `SELECT `+actColumns+` FROM acts WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return act.Record{}, false, nil
	}
	return r, err == nil, err
}

func (s *Store) WithdrawAct(ctx context.Context, conversation, session, id string) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `UPDATE acts SET state='withdrawn',closed_at=now(),answered_by=$3 WHERE id=$1 AND conversation=$2 AND kind <> 'claim' AND state IN ('open','failed')`, id, conversation, session)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrActClosed
	}
	return nil
}

// ActAnswer holds the row until delivery, so another device cannot send a
// second answer while the executor is still accepting the first one.
type ActAnswer struct {
	Record act.Record
	tx     pgx.Tx
}

func (s *Store) LockAct(ctx context.Context, id string) (*ActAnswer, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	r, err := readAct(tx.QueryRow(ctx, `SELECT `+actColumns+` FROM acts WHERE id=$1 AND state IN ('open','failed') FOR UPDATE`, id))
	if err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrActClosed
		}
		return nil, err
	}
	return &ActAnswer{Record: r, tx: tx}, nil
}
func (a *ActAnswer) Close(ctx context.Context) { _ = a.tx.Rollback(ctx) }
func (a *ActAnswer) Withdraw(ctx context.Context, session string) error {
	if a.Record.Kind == "claim" || !a.Record.Open() {
		return ErrActClosed
	}
	if _, err := a.tx.Exec(ctx, `UPDATE acts SET state='withdrawn',closed_at=now(),answered_by=$2 WHERE id=$1`, a.Record.ID, session); err != nil {
		return err
	}
	return a.tx.Commit(ctx)
}
func (a *ActAnswer) Finish(ctx context.Context, answer, note string, answers ...question.Answer) error {
	return a.finishAnswer(ctx, answer, note, false, answers...)
}
func (a *ActAnswer) FinishUndelivered(ctx context.Context, answer, note string, answers ...question.Answer) error {
	return a.finishAnswer(ctx, answer, note, true, answers...)
}
func (a *ActAnswer) finishAnswer(ctx context.Context, answer, note string, undelivered bool, answers ...question.Answer) error {
	if err := a.Record.ValidateAnswer(answer, note, answers...); err != nil {
		return err
	}
	state := "answered"
	if answer == "cant" || answer == "decline" {
		state = "declined"
	}
	reply := act.Answer{Outcome: answer, Note: strings.TrimSpace(note), Answers: answers, Undelivered: undelivered}
	if a.Record.Kind == "ask" && answer != "decline" {
		state, reply = "answered", act.Answer{Answers: answers, Undelivered: undelivered}
	} else if a.Record.Kind == "secret" {
		reply.Outcome = ""
	}
	return a.finish(ctx, state, reply)
}
func (a *ActAnswer) SaveSecret(ctx context.Context, path string) error {
	return a.saveSecret(ctx, path, false)
}
func (a *ActAnswer) SaveSecretUndelivered(ctx context.Context, path string) error {
	return a.saveSecret(ctx, path, true)
}
func (a *ActAnswer) saveSecret(ctx context.Context, path string, undelivered bool) error {
	if a.Record.Kind != "secret" || path == "" {
		return errors.New("a saved secret needs its act and path")
	}
	return a.finish(ctx, "answered", act.Answer{Path: path, Undelivered: undelivered})
}
func (a *ActAnswer) finish(ctx context.Context, state string, answer act.Answer) error {
	if _, err := a.tx.Exec(ctx, `UPDATE acts SET state=$2,closed_at=now(),answer=$3,answered_by='person' WHERE id=$1`, a.Record.ID, state, answer); err != nil {
		return err
	}
	return a.tx.Commit(ctx)
}

// Saving from the Secrets screen settles requests by name across conversations.
func (s *Store) AnswerSecrets(ctx context.Context, name, path string) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `UPDATE acts SET state='answered',closed_at=now(),answer=jsonb_build_object('path',$2::text),answered_by='person' WHERE kind='secret' AND state='open' AND body->>'name'=$1`, name, path)
	return err
}

func (s *Store) OpenSecretActs(ctx context.Context, name string) ([]act.Record, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT `+actColumns+` FROM acts WHERE kind='secret' AND state='open' AND body->>'name'=$1 ORDER BY created_at,id`, name)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (act.Record, error) { return readAct(row) })
}

// LockChain also admits a closed chain with an undelivered notice or terminals.
func (s *Store) LockChain(ctx context.Context, id string) (*ActAnswer, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	r, err := readAct(tx.QueryRow(ctx, `SELECT `+actColumns+` FROM acts WHERE id=$1 AND step IS NOT NULL FOR UPDATE`, id))
	if err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrActClosed
		}
		return nil, err
	}
	return &ActAnswer{Record: r, tx: tx}, nil
}

func (a *ActAnswer) SaveChain(ctx context.Context) error {
	r := a.Record
	_, err := a.tx.Exec(ctx, `UPDATE acts SET conversation=$2,session=$3,step=$4,outputs=$5,state=$6,closed_at=$7,notice=$8,notified=$9,answered_by=$10,answer=$11 WHERE id=$1`,
		r.ID, r.Conversation, r.Session, r.Step, r.Outputs, r.State, r.Closed, r.Notice, r.Notified, r.AnsweredBy, r.Answer)
	if err != nil {
		return err
	}
	return a.tx.Commit(ctx)
}

// ActiveChains lists the chains the poll has work on: a step that runs or is
// about to start, a command window with an opening push left, an undelivered
// notice, or a terminal its step no longer needs. An output saves its term
// only while it has one, so the key's presence
// is the test for a terminal.
func (s *Store) ActiveChains(ctx context.Context) ([]act.Record, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT `+actColumns+` FROM acts WHERE step IS NOT NULL AND ((state='open' AND coalesce(body->'steps'->(step-1)->>'from','') <> '' AND coalesce(outputs->(step-1)->>'windowOpened','false') <> 'true') OR (state='open' AND outputs @? '$[*] ? (@.state == "running" || (@.state == "pending" && @.term != ""))') OR notice IS NOT NULL OR (state NOT IN ('open','failed') AND outputs @? '$[*].term') OR (state IN ('open','failed') AND outputs @? '$[*] ? (exists(@.term) && @.state != "running" && @.state != "pending")')) ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (act.Record, error) { return readAct(row) })
}

// QueueNotice is saved in the same transaction as the step it describes.
func (a *ActAnswer) QueueNotice() {
	r := &a.Record
	var id [16]byte
	rand.Read(id[:])
	state := r.State
	if r.Cancelled() {
		state = "cancelled"
	}
	text := request.Summary(r.ID, r.Title, r.Body.Chain, r.Outputs, *r.Step, r.Notified, state)
	if r.Cancelled() && r.Answer.Note != "" {
		text += "\n\nTheir reason:\n" + r.Answer.Note
	}
	r.Notice = &act.Notice{ID: act.MessageID(hex.EncodeToString(id[:])), Text: text}
	r.Notified = *r.Step - 1
	if !r.Open() {
		r.Notified = *r.Step
	}
}

func (a *ActAnswer) WithdrawChain(now time.Time, session string) {
	a.Record.State, a.Record.Closed, a.Record.AnsweredBy, a.Record.Notice = "withdrawn", &now, session, nil
}

// CancelChain closes the chain for the person, withdrawn as the session's own
// withdrawal is. The session did not take it back and may be waiting on it,
// so the summary that tells it is queued with the close.
func (a *ActAnswer) CancelChain(now time.Time, note string) {
	r := &a.Record
	// The failed step was in the summary of its failure and has not run since.
	if r.State == "failed" {
		r.Notified = *r.Step
	}
	r.State, r.Closed, r.AnsweredBy, r.Answer = "withdrawn", &now, "person", &act.Answer{Outcome: act.Cancel, Note: note}
	a.QueueNotice()
}
