package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/taskreg"
	"github.com/jackc/pgx/v5"
)

// SaveReason maps an active session_restarts finish value to the reason stored
// in a handoff's transfer stamp. An empty value means the session wrote the
// handoff on its own.
func SaveReason(finish string) string {
	finish = strings.TrimSpace(finish)
	if finish == "" {
		return taskreg.ReasonOwn
	}
	if strings.HasPrefix(finish, "convert to ") {
		return finish
	}
	for _, prefix := range []string{"convert:", "convert_", "convert-"} {
		if target, ok := strings.CutPrefix(finish, prefix); ok && strings.TrimSpace(target) != "" {
			return "convert to " + strings.TrimSpace(target)
		}
	}
	return finish
}

// PendingSaveReason returns why the panel asked conversation to save, or
// taskreg.ReasonOwn when no active preparation cycle is waiting on it.
func (s *Store) PendingSaveReason(ctx context.Context, conversation string) (reason string, err error) {
	defer func() { err = Unavailable(err) }()
	if strings.TrimSpace(conversation) == "" {
		return taskreg.ReasonOwn, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return "", err
	}
	var finish, targetAgent string
	err = pool.QueryRow(ctx, `SELECT r.finish, COALESCE(c.target_agent, '')
		FROM session_restarts r
		LEFT JOIN session_converts c ON c.conversation = r.conversation
		WHERE r.conversation=$1 AND NOT r.done`, conversation).Scan(&finish, &targetAgent)
	if errors.Is(err, pgx.ErrNoRows) {
		return taskreg.ReasonOwn, nil
	}
	if err != nil {
		return "", err
	}
	if finish == PrepareConvert && strings.TrimSpace(targetAgent) != "" {
		return "convert to " + strings.TrimSpace(targetAgent), nil
	}
	return SaveReason(finish), nil
}

// WriteHandoffWithContext stores a handoff together with its captured transfer
// stamp and session journal. Nil stamp and empty journal behave identically to
// a plain WriteHandoff.
func (s *Store) WriteHandoffWithContext(ctx context.Context, project int, actor taskreg.Actor, cwd string, in taskreg.HandoffInput, stamp *taskreg.TransferStamp, journal string) (h taskreg.Handoff, err error) {
	defer func() { err = Unavailable(err) }()
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Markdown) == "" || actor.Conversation == "" || actor.Name == "" {
		return h, badRequest("a handoff needs a title, markdown and author")
	}
	pool, err := s.Pool()
	if err != nil {
		return h, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return h, err
	}
	defer tx.Rollback(ctx)
	if err = lockTaskProject(ctx, tx, project); err != nil {
		return h, err
	}
	rows, err := tx.Query(ctx, `SELECT e.task_number,e.kind FROM task_events e WHERE e.project_id=$1 AND e.actor=$2
        AND e.at > COALESCE((SELECT max(at) FROM project_handoffs WHERE project_id=$1 AND session=$2 AND deleted_at IS NULL),'-infinity'::timestamptz)
        ORDER BY e.task_number,e.id`, project, actor.Conversation)
	if err != nil {
		return h, err
	}
	groups := map[string][]int64{"created": {}, "closed": {}, "touched": {}}
	numbers := []int64{}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var n int64
		var kind string
		if e := row.Scan(&n, &kind); e != nil {
			return struct{}{}, e
		}
		group := "touched"
		if kind == "created" || kind == "closed" {
			group = kind
		}
		if !slices.Contains(groups[group], n) {
			groups[group] = append(groups[group], n)
		}
		if !slices.Contains(numbers, n) {
			numbers = append(numbers, n)
		}
		return struct{}{}, nil
	})
	if err != nil {
		return h, err
	}
	token := make([]byte, 16)
	if _, err = rand.Read(token); err != nil {
		return h, err
	}
	var at time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
		return h, err
	}
	at = at.UTC()
	key := hex.EncodeToString(token)
	body, _ := json.Marshal(in.Markdown)
	tasks, _ := json.Marshal(groups)

	var storedStamp *taskreg.TransferStamp
	stampJSON := []byte("null")
	if stamp != nil {
		copied := *stamp
		if copied.WrittenAt.IsZero() {
			copied.WrittenAt = at
		} else {
			copied.WrittenAt = copied.WrittenAt.UTC()
		}
		if strings.TrimSpace(copied.Reason) == "" {
			copied.Reason = taskreg.ReasonOwn
		}
		stampJSON, err = json.Marshal(copied)
		if err != nil {
			return h, err
		}
		storedStamp = &copied
	}

	h = taskreg.Handoff{
		File:        "panel-" + key,
		Key:         key,
		Session:     actor.Conversation,
		SessionName: actor.Name,
		Kind:        "session",
		At:          &at,
		Date:        at.Format(time.DateOnly),
		Title:       in.Title,
		CWD:         cwd,
		Git:         json.RawMessage(`null`),
		Tasks:       tasks,
		TaskNumbers: numbers,
		Body:        body,
		Next:        in.Next,
	}
	// Marshal source without Stamp or Journal so both are stored once in their
	// dedicated columns and never leaked via source/source_json to task or hook payloads.
	raw, err := json.Marshal(h)
	if err != nil {
		return h, err
	}
	h.Source = raw
	h.Stamp = storedStamp
	h.Journal = journal
	_, err = tx.Exec(ctx, `INSERT INTO project_handoffs(project_id,file,key,session,session_name,kind,at,date,title,cwd,tasks,task_numbers,body,source,source_json,next_step,stamp,journal)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		project, h.File, key, h.Session, h.SessionName, h.Kind, at, h.Date, h.Title, cwd, tasks, numbers, body, string(raw), raw, in.Next, stampJSON, journal)
	if err != nil {
		return h, err
	}
	return h, tx.Commit(ctx)
}
