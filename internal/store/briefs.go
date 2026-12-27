package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// BriefAnswer is what the person picked and wrote under one decision.
type BriefAnswer struct {
	Picks []string `json:"picks,omitempty"`
	Note  string   `json:"note,omitempty"`
}

// BriefDecisions keeps the choice notes separate from the note on the task.
type BriefDecisions struct {
	Decisions map[string]BriefAnswer `json:"decisions"`
	Note      string                 `json:"note"`
}

var ErrBriefSent = errors.New("this brief was already sent")

// BriefDraft is how far the person has got through a brief.
//
// The document itself is not here and never will be: it lives on the host with
// the collector, and what the panel keeps is only the part a person typed into
// it. A brief carries whatever the session was talking about, and the database
// of a service that faces the internet is the wrong place for that.
//
// A draft belongs to one publication of its brief, named by when the document
// first went on the shelf: a reissue under the same name keeps that time, and
// a brief removed and published again starts another. A session removes its
// briefs through the collector, which never tells the panel, so the draft of a
// removed brief stays behind until the name is published again — and then it
// is the draft of another document, which reads as empty and is replaced by the
// first answer given to the new one. Every read and write here names the
// publication it means.
type BriefDraft struct {
	DecisionAnswers *BriefDecisions `json:"answers"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	SentAt          *time.Time      `json:"sentAt,omitempty"`
}

func (d *BriefDraft) readAnswers(raw []byte) error {
	d.DecisionAnswers = &BriefDecisions{Decisions: map[string]BriefAnswer{}}
	return json.Unmarshal(raw, &d.DecisionAnswers)
}

func (d BriefDraft) Decided() int {
	n := 0
	if d.DecisionAnswers != nil {
		for _, a := range d.DecisionAnswers.Decisions {
			if len(a.Picks) > 0 {
				n++
			}
		}
	}
	return n
}

// ofPublication says whether a draft kept for the publication kept belongs to
// the publication born. A draft that names none is taken for the publication
// standing under its name: it cannot be told apart, and dropping it would
// throw away answers the person is still typing. The two writes below repeat
// the rule in SQL.
func ofPublication(kept, born string) bool {
	return kept == "" || kept == born
}

// BriefDraftOf returns the draft of one publication of a brief; a brief nobody
// has answered, or whose draft was typed into an earlier publication, comes
// back empty rather than missing.
func (s *Store) BriefDraftOf(ctx context.Context, id, born string) (draft BriefDraft, err error) {
	defer func() { err = Unavailable(err) }()

	draft = BriefDraft{}
	pool, err := s.Pool()
	if err != nil {
		return draft, err
	}
	var raw []byte
	var kept string
	var updated time.Time
	var sent *time.Time
	row := pool.QueryRow(ctx,
		`SELECT answers, born, updated_at, sent_at FROM brief_draft WHERE brief_id = $1`, id)
	if err := row.Scan(&raw, &kept, &updated, &sent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return draft, nil
		}
		return draft, err
	}
	if !ofPublication(kept, born) {
		return draft, nil
	}
	if err := draft.readAnswers(raw); err != nil {
		return BriefDraft{}, err
	}
	draft.UpdatedAt = updated
	draft.SentAt = sent
	return draft, nil
}

// BriefProgress counts decided choices for every brief,
// given as its id and the publication the shelf holds.
//
// One query for the whole list: a shelf of several dozen briefs would
// otherwise cost a round trip each to draw a single column of numbers.
func (s *Store) BriefProgress(ctx context.Context, briefs map[string]string) (out map[string]int, err error) {
	defer func() { err = Unavailable(err) }()

	out = map[string]int{}
	if len(briefs) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx,
		`SELECT brief_id, born, answers FROM brief_draft WHERE brief_id = ANY($1)`, briefIDs(briefs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, kept string
		var raw []byte
		if err := rows.Scan(&id, &kept, &raw); err != nil {
			return nil, err
		}
		if !ofPublication(kept, briefs[id]) {
			continue
		}
		var draft BriefDraft
		if err := draft.readAnswers(raw); err != nil {
			continue
		}
		out[id] = draft.Decided()
	}
	return out, rows.Err()
}

// BriefsSent returns which of the named briefs have gone into their session,
// given as their ids and the publications the shelf holds.
func (s *Store) BriefsSent(ctx context.Context, briefs map[string]string) (out map[string]bool, err error) {
	defer func() { err = Unavailable(err) }()

	out = map[string]bool{}
	if len(briefs) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx,
		`SELECT brief_id, born FROM brief_draft WHERE sent_at IS NOT NULL AND brief_id = ANY($1)`, briefIDs(briefs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, kept string
		if err := rows.Scan(&id, &kept); err != nil {
			return nil, err
		}
		if ofPublication(kept, briefs[id]) {
			out[id] = true
		}
	}
	return out, rows.Err()
}

func briefIDs(briefs map[string]string) []string {
	ids := make([]string, 0, len(briefs))
	for id := range briefs {
		ids = append(ids, id)
	}
	return ids
}

// SaveBriefDecisions keeps the answers to one publication. A sent publication
// stays closed; publishing another under its name opens a new draft.
func (s *Store) SaveBriefDecisions(ctx context.Context, id, born string, answers BriefDecisions) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(answers)
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx,
		`INSERT INTO brief_draft (brief_id, born, answers, updated_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (brief_id) DO UPDATE SET answers = EXCLUDED.answers, updated_at = now(), born = EXCLUDED.born,
		     sent_at = CASE WHEN brief_draft.born IN ('', EXCLUDED.born) THEN brief_draft.sent_at END,
		     dismissed_at = CASE WHEN brief_draft.born IN ('', EXCLUDED.born) THEN brief_draft.dismissed_at END
		 WHERE brief_draft.sent_at IS NULL OR brief_draft.born NOT IN ('', EXCLUDED.born)`,
		id, born, raw)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrBriefSent
	}
	return err
}

// BriefSend holds the row until the executor answers. A concurrent save or send
// must wait, so the text delivered and the answers marked sent stay together.
type BriefSend struct {
	Draft BriefDraft
	// Dismissed says the session was already told the brief is dismissed.
	Dismissed bool
	tx        pgx.Tx
	id, born  string
}

func (s *Store) LockBrief(ctx context.Context, id, born string) (*BriefSend, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	lease := &BriefSend{tx: tx, id: id, born: born, Draft: BriefDraft{}}
	if _, err = tx.Exec(ctx, `INSERT INTO brief_draft (brief_id, born) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, born); err != nil {
		lease.Close(ctx)
		return nil, err
	}
	var raw []byte
	var kept string
	var updated time.Time
	var sent, dismissed *time.Time
	err = tx.QueryRow(ctx, `SELECT answers, born, updated_at, sent_at, dismissed_at FROM brief_draft WHERE brief_id=$1 FOR UPDATE`, id).Scan(&raw, &kept, &updated, &sent, &dismissed)
	if err == nil && ofPublication(kept, born) {
		err = lease.Draft.readAnswers(raw)
		lease.Draft.UpdatedAt, lease.Draft.SentAt, lease.Dismissed = updated, sent, dismissed != nil
		if err == nil && sent != nil {
			err = ErrBriefSent
		}
	}
	if err != nil {
		lease.Close(ctx)
		return nil, err
	}
	return lease, nil
}

func (b *BriefSend) Close(ctx context.Context) { _ = b.tx.Rollback(ctx) }

func (b *BriefSend) Finish(ctx context.Context) error {
	raw, err := json.Marshal(b.Draft.DecisionAnswers)
	if err != nil {
		return err
	}
	if err := b.tx.QueryRow(ctx, `UPDATE brief_draft SET born=$2, answers=$3, sent_at=now() WHERE brief_id=$1 RETURNING sent_at`, b.id, b.born, raw).Scan(&b.Draft.SentAt); err != nil {
		return err
	}
	return b.tx.Commit(ctx)
}

// Dismiss marks that the session was told the brief is dismissed. A row left
// by an earlier publication of the same name becomes this one's, so the mark
// that the other was sent goes.
func (b *BriefSend) Dismiss(ctx context.Context) error {
	raw, err := json.Marshal(b.Draft.DecisionAnswers)
	if err != nil {
		return err
	}
	if _, err := b.tx.Exec(ctx, `UPDATE brief_draft SET born=$2, answers=$3, sent_at=NULL, dismissed_at=now() WHERE brief_id=$1`, b.id, b.born, raw); err != nil {
		return err
	}
	return b.tx.Commit(ctx)
}

// DropBriefDraft removes what a person typed into a brief. It follows the
// document off the shelf: answers to a brief nobody can open are a record with
// nothing behind it.
func (s *Store) DropBriefDraft(ctx context.Context, id string) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `DELETE FROM brief_draft WHERE brief_id = $1`, id)
	return err
}
