package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// LivingSession keeps the last census separately from the metric archive:
// rollups cannot distinguish a conversation closed before a host stopped.
type LivingSession struct {
	Conversation                                       string
	Session                                            string
	ProjectID                                          int
	Project, Contour, ConfigDir, CWD, Transport, Agent string
	Parent, ParentConversation                         string
	OpenedBy                                           string
	Outside                                            bool
	Pause                                              json.RawMessage
	Busy                                               bool
	Waiting                                            bool
	ActiveStep                                         string
	Work                                               []string
	ShutdownSaved                                      *bool
	BootID                                             string
	SeenAt                                             time.Time
}

// KeepLiving replaces one boot's census atomically and reports whether the
// snapshot was accepted. Repeated or late snapshots write nothing; absent
// conversations stay available for a manual resume, but cannot be revived
// after a reboot.
func (s *Store) KeepLiving(ctx context.Context, host int, boot string, at time.Time, live []LivingSession) (bool, error) {
	accepted, _, _, err := s.keepLiving(ctx, host, boot, at, live)
	return accepted, err
}

func (s *Store) keepLiving(ctx context.Context, host int, boot string, at time.Time, live []LivingSession) (bool, int64, int64, error) {
	pool, err := s.Pool()
	if err != nil {
		return false, 0, 0, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, 0, 0, err
	}
	defer tx.Rollback(context.Background())
	// All census writers for this host agree on the order of its boots.
	if _, err = tx.Exec(ctx, `SELECT id FROM hosts WHERE id=$1 FOR UPDATE`, host); err != nil {
		return false, 0, 0, err
	}
	var latestBoot string
	err = tx.QueryRow(ctx, `SELECT boot_id FROM session_boots WHERE host_id=$1 ORDER BY id DESC LIMIT 1`, host).Scan(&latestBoot)
	if err != nil && err != pgx.ErrNoRows {
		return false, 0, 0, err
	}
	if err == nil && latestBoot == boot {
		tag, err := tx.Exec(ctx, `UPDATE session_boots SET snapshot_at=$3 WHERE host_id=$1 AND boot_id=$2 AND snapshot_at < $3`, host, boot, at)
		if err != nil {
			return false, 0, 0, err
		}
		if tag.RowsAffected() == 0 {
			return false, 0, 0, nil
		}
	} else {
		// Reject a late census for an older boot once a newer boot exists.
		tag, err := tx.Exec(ctx, `INSERT INTO session_boots (host_id,boot_id,snapshot_at) VALUES ($1,$2,$3)
			ON CONFLICT (host_id,boot_id) DO NOTHING`, host, boot, at)
		if err != nil {
			return false, 0, 0, err
		}
		if tag.RowsAffected() == 0 {
			return false, 0, 0, nil
		}
	}

	// Keep ids non-nil so an empty census passes '{}' rather than NULL;
	// NULL makes NOT (conversation = ANY($3)) unknown and leaves closed
	// sessions live for reboot revival.
	ids := make([]string, 0, len(live))
	rows := make([]LivingSession, 0, len(live))
	for _, row := range live {
		if row.Conversation == "" {
			continue
		}
		ids = append(ids, row.Conversation)
		rows = append(rows, row)
	}

	batch := &pgx.Batch{}
	batch.Queue(`UPDATE session_living SET live=false WHERE host_id=$1 AND boot_id=$2 AND live AND NOT (conversation = ANY($3::text[]))`, host, boot, ids)
	for _, row := range rows {
		work := row.Work
		if work == nil {
			work = []string{}
		}
		batch.Queue(`INSERT INTO session_living
			(host_id,boot_id,conversation,session,project_id,project,contour,config_dir,cwd,transport,agent,
			parent,parent_conversation,outside,pause,busy,waiting,active_step,work,shutdown_saved,seen_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
			ON CONFLICT (host_id,boot_id,conversation) DO UPDATE SET session=excluded.session,project_id=excluded.project_id,
			project=excluded.project,contour=excluded.contour,config_dir=excluded.config_dir,cwd=excluded.cwd,
			transport=excluded.transport,agent=excluded.agent,parent=excluded.parent,
			parent_conversation=excluded.parent_conversation,outside=excluded.outside,pause=excluded.pause,
			busy=excluded.busy,waiting=excluded.waiting,active_step=excluded.active_step,work=excluded.work,
			shutdown_saved=excluded.shutdown_saved,seen_at=excluded.seen_at,live=true`,
			host, boot, row.Conversation, row.Session, row.ProjectID, row.Project, row.Contour, row.ConfigDir, row.CWD,
			row.Transport, row.Agent, row.Parent, row.ParentConversation, row.Outside, row.Pause,
			row.Busy, row.Waiting, row.ActiveStep, work, row.ShutdownSaved, at)
	}
	br := tx.SendBatch(ctx, batch)
	tag, err := br.Exec()
	if err != nil {
		_ = br.Close()
		return false, 0, 0, err
	}
	closed := tag.RowsAffected()
	var upserted int64
	for range rows {
		tag, err := br.Exec()
		if err != nil {
			_ = br.Close()
			return false, 0, 0, err
		}
		upserted += tag.RowsAffected()
	}
	if err = br.Close(); err != nil {
		return false, 0, 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, 0, 0, err
	}
	return true, closed, upserted, nil
}

// MarkShutdownSaved records which conversations of a boot saved before a
// planned host shutdown so recovery can report saved vs interrupted accurately.
func (s *Store) MarkShutdownSaved(ctx context.Context, host int, boot string, saved map[string]bool) error {
	if len(saved) == 0 {
		return nil
	}
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `SELECT id FROM hosts WHERE id=$1 FOR UPDATE`, host); err != nil {
		return err
	}
	if boot == "" {
		err = tx.QueryRow(ctx, `SELECT boot_id FROM session_boots WHERE host_id=$1 ORDER BY id DESC LIMIT 1`, host).Scan(&boot)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
	}
	for conversation, isSaved := range saved {
		if conversation == "" {
			continue
		}
		if _, err = tx.Exec(ctx, `UPDATE session_living SET shutdown_saved=$4 WHERE host_id=$1 AND boot_id=$2 AND conversation=$3`,
			host, boot, conversation, isSaved); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

const livingColumns = `conversation,session,project_id,project,contour,config_dir,cwd,transport,agent,
	parent,parent_conversation,outside,pause,busy,waiting,active_step,work,shutdown_saved,boot_id,seen_at`

func scanLiving(row pgx.CollectableRow) (LivingSession, error) {
	var s LivingSession
	err := row.Scan(&s.Conversation, &s.Session, &s.ProjectID, &s.Project, &s.Contour, &s.ConfigDir, &s.CWD, &s.Transport,
		&s.Agent, &s.Parent, &s.ParentConversation, &s.Outside, &s.Pause,
		&s.Busy, &s.Waiting, &s.ActiveStep, &s.Work, &s.ShutdownSaved, &s.BootID, &s.SeenAt)
	return s, err
}

// ClaimRevival marks a boot before any host action and persists its revival
// list in the same transaction. A deployment or a crash during recovery cannot
// start a second set of processes on the transcripts; the lookup walks back
// through unclaimed boots to the closest claimed boot so neither unfinished
// recoveries nor boots cut short before claiming lose unraised conversations.
func (s *Store) ClaimRevival(ctx context.Context, host int, boot string) (previous string, live []LivingSession, claimed bool, err error) {
	pool, err := s.Pool()
	if err != nil {
		return "", nil, false, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", nil, false, err
	}
	defer tx.Rollback(context.Background())
	// Serialize with KeepLiving on the host row in the same lock order.
	if _, err = tx.Exec(ctx, `SELECT id FROM hosts WHERE id=$1 FOR UPDATE`, host); err != nil {
		return "", nil, false, err
	}
	var id int64
	err = tx.QueryRow(ctx, `UPDATE session_boots SET claimed=true WHERE host_id=$1 AND boot_id=$2 AND NOT claimed RETURNING id`, host, boot).Scan(&id)
	if err == pgx.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	var prevID int64
	var prevClaimed, prevFinished bool
	err = tx.QueryRow(ctx, `SELECT id, boot_id, claimed, revival_finished_at IS NOT NULL FROM session_boots WHERE host_id=$1 AND id<$2 ORDER BY id DESC LIMIT 1`, host, id).Scan(&prevID, &previous, &prevClaimed, &prevFinished)
	if err == pgx.ErrNoRows {
		if _, err = tx.Exec(ctx, `UPDATE session_boots SET revival_finished_at=now() WHERE host_id=$1 AND boot_id=$2`, host, boot); err != nil {
			return "", nil, false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return "", nil, false, err
		}
		return "", nil, true, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	// Unclaimed boots died before recovery could claim them, so walk back
	// through them to the closest claimed boot (or the beginning of history).
	anchorID, anchorBoot, anchorFinished := prevID, previous, prevFinished
	if !prevClaimed {
		anchorID, anchorBoot, anchorFinished = 0, "", true
		err = tx.QueryRow(ctx, `SELECT id, boot_id, revival_finished_at IS NOT NULL FROM session_boots WHERE host_id=$1 AND id<$2 AND claimed ORDER BY id DESC LIMIT 1`, host, prevID).Scan(&anchorID, &anchorBoot, &anchorFinished)
		if err != nil && err != pgx.ErrNoRows {
			return "", nil, false, err
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO session_revivals (host_id, boot_id, conversation, source_boot_id)
		SELECT host_id, $2, conversation, source_boot_id
		FROM (
			SELECT DISTINCT ON (l.conversation)
				l.host_id,
				l.conversation,
				l.boot_id AS source_boot_id,
				l.live
			FROM session_living l
			JOIN session_boots b ON b.host_id=l.host_id AND b.boot_id=l.boot_id
			WHERE l.host_id=$1 AND b.id>=$3 AND b.id<$4
			ORDER BY l.conversation, b.id DESC
		) latest
		WHERE latest.live`, host, boot, anchorID, id); err != nil {
		return "", nil, false, err
	}
	if anchorBoot != "" && !anchorFinished {
		if _, err = tx.Exec(ctx, `INSERT INTO session_revivals (host_id, boot_id, conversation, source_boot_id)
			SELECT r.host_id, $2, r.conversation, r.source_boot_id
			FROM session_revivals r
			WHERE r.host_id=$1 AND r.boot_id=$3
			  AND NOT EXISTS (
				SELECT 1 FROM session_living l
				JOIN session_boots b ON b.host_id=l.host_id AND b.boot_id=l.boot_id
				WHERE l.host_id=r.host_id AND l.conversation=r.conversation
				  AND b.id>=$4 AND b.id<$5
			  )`, host, boot, anchorBoot, anchorID, id); err != nil {
			return "", nil, false, err
		}
	}
	rows, err := tx.Query(ctx, `SELECT `+livingColumns+` FROM session_living
		WHERE host_id=$1 AND (boot_id, conversation) IN (
			SELECT source_boot_id, conversation FROM session_revivals WHERE host_id=$1 AND boot_id=$2
		)
		ORDER BY session, conversation`, host, boot)
	if err != nil {
		return "", nil, false, err
	}
	live, err = pgx.CollectRows(rows, scanLiving)
	if err != nil {
		return "", nil, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", nil, false, err
	}
	return previous, live, true, nil
}

// FinishRevival records that a boot completed its recovery pass, so
// conversations left unraised do not carry over to the next boot.
func (s *Store) FinishRevival(ctx context.Context, host int, boot string) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `UPDATE session_boots SET revival_finished_at=coalesce(revival_finished_at, now()) WHERE host_id=$1 AND boot_id=$2 AND claimed`, host, boot)
	return err
}

// PendingRevival returns the unattempted conversations of an open claimed boot
// so a service restart mid-recovery resumes only what has not been tried yet.
func (s *Store) PendingRevival(ctx context.Context, host int, boot string) (live []LivingSession, pending bool, err error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, false, err
	}
	var open bool
	err = pool.QueryRow(ctx, `SELECT claimed AND revival_finished_at IS NULL FROM session_boots WHERE host_id=$1 AND boot_id=$2`, host, boot).Scan(&open)
	if err == pgx.ErrNoRows || (err == nil && !open) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := pool.Query(ctx, `SELECT `+livingColumns+` FROM session_living
		WHERE host_id=$1 AND (boot_id, conversation) IN (
			SELECT source_boot_id, conversation FROM session_revivals
			WHERE host_id=$1 AND boot_id=$2 AND attempted_at IS NULL
		)
		ORDER BY session, conversation`, host, boot)
	if err != nil {
		return nil, false, err
	}
	live, err = pgx.CollectRows(rows, scanLiving)
	if err != nil {
		return nil, false, err
	}
	return live, true, nil
}

// MarkRevivalAttempted records that recovery is about to try resuming a
// conversation in this boot so a service restart will not try it a second time.
func (s *Store) MarkRevivalAttempted(ctx context.Context, host int, boot, conversation string) (bool, error) {
	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx, `UPDATE session_revivals SET attempted_at=now() WHERE host_id=$1 AND boot_id=$2 AND conversation=$3 AND attempted_at IS NULL`, host, boot, conversation)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// LivingConversation finds the parent and place of an archived conversation,
// even when it was too short to reach a metric rollup.
func (s *Store) LivingConversation(ctx context.Context, host int, conversation string) (*LivingSession, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT `+livingColumns+` FROM session_living WHERE host_id=$1 AND conversation=$2 ORDER BY seen_at DESC LIMIT 1`, host, conversation)
	if err != nil {
		return nil, err
	}
	row, err := pgx.CollectOneRow(rows, scanLiving)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &row, err
}

// LivingProjects returns the last project recorded for each conversation,
// across boots and including conversations no longer live.
func (s *Store) LivingProjects(ctx context.Context, host int, conversations []string) (map[string]int, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT ON (conversation) conversation,project_id
		FROM session_living WHERE host_id=$1 AND conversation=ANY($2)
		ORDER BY conversation,seen_at DESC`, host, conversations)
	if err != nil {
		return nil, err
	}
	projects := make(map[string]int)
	var conversation string
	var project int
	_, err = pgx.ForEachRow(rows, []any{&conversation, &project}, func() error {
		projects[conversation] = project
		return nil
	})
	return projects, err
}

// LivingConversationsOf returns conversations last recorded in this project;
// a record from an older boot must not reclaim one that moved elsewhere.
func (s *Store) LivingConversationsOf(ctx context.Context, host, project int) ([]string, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT conversation FROM (
		SELECT DISTINCT ON (conversation) conversation,project_id
		FROM session_living WHERE host_id=$1 ORDER BY conversation,seen_at DESC
	) latest WHERE project_id=$2 ORDER BY conversation`, host, project)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// LivingParent keeps the latest recorded opener-parent link of a conversation.
type LivingParent struct {
	Parent             string
	ParentConversation string
	Outside            bool
}

// LivingParents returns the latest recorded parent link for each conversation,
// across boots on this host.
func (s *Store) LivingParents(ctx context.Context, host int, conversations []string) (map[string]LivingParent, error) {
	out := make(map[string]LivingParent)
	if len(conversations) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT ON (conversation) conversation, parent, parent_conversation, outside
		FROM session_living WHERE host_id=$1 AND conversation=ANY($2)
		ORDER BY conversation, seen_at DESC`, host, conversations)
	if err != nil {
		return nil, err
	}
	var conversation string
	var p LivingParent
	_, err = pgx.ForEachRow(rows, []any{&conversation, &p.Parent, &p.ParentConversation, &p.Outside}, func() error {
		out[conversation] = p
		return nil
	})
	return out, err
}
