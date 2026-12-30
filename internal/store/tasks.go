package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/taskreg"
	"github.com/jackc/pgx/v5"
)

type TaskFilter struct {
	ContourID      int
	ProjectID      int
	Statuses       []string
	Tags           []string
	Next           bool
	Tag            string
	Text           string
	External       string
	IncludeDeleted bool
	Limit          int
	Offset         int
	From           *time.Time
	Until          *time.Time
}

type TaskPage struct {
	Tasks  []taskreg.Task `json:"tasks"`
	Total  int            `json:"total"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

const taskJoins = ` FROM project_tasks t JOIN profile_projects p ON p.id=t.project_id
	JOIN profile_groups g ON g.id=p.group_id JOIN profiles c ON c.id=g.profile_id `
const taskColumns = `t.project_id,p.name,p.path,c.id,c.name,t.number,t.title,t.status,t.priority,t.position,t.tags,t.blocked_by,
	t.external,t.external_refs,t.external_url,t.created_at,t.updated_at,t.closed_at,t.created_by,t.closed_by,t.touched_by,t.session,
	t.body,t.markdown,t.source_json,t.imported_at,t.deleted_at,
	(SELECT max(e.at) FROM task_events e WHERE e.project_id=t.project_id AND e.task_number=t.number),
	COALESCE((SELECT e.actor FROM task_events e WHERE e.project_id=t.project_id AND e.task_number=t.number ORDER BY e.at DESC,e.id DESC LIMIT 1),'')`

func taskWhere(f TaskFilter) (string, []any, error) {
	parts := []string{"true"}
	args := []any{}
	add := func(expr string, value any) {
		args = append(args, value)
		parts = append(parts, fmt.Sprintf(expr, len(args)))
	}
	if f.ContourID < 0 || f.ProjectID < 0 || f.Offset < 0 {
		return "", nil, badRequest("task ids and offsets must not be negative")
	}
	if f.ContourID > 0 {
		add("c.id=$%d", f.ContourID)
	}
	if f.ProjectID > 0 {
		add("p.id=$%d", f.ProjectID)
	}
	if !f.IncludeDeleted {
		parts = append(parts, "t.deleted_at IS NULL")
	}
	if len(f.Statuses) > 0 {
		for _, status := range f.Statuses {
			if !slices.Contains([]string{"open", "deferred", "done", "cancelled"}, status) {
				return "", nil, badRequest("unknown task status %q", status)
			}
		}
		add("t.status=ANY($%d::text[])", f.Statuses)
	}
	if f.Next {
		parts = append(parts, `t.status='open' AND NOT EXISTS(SELECT 1 FROM unnest(t.blocked_by) AS b(number) LEFT JOIN project_tasks blocker ON blocker.project_id=t.project_id AND blocker.number=b.number WHERE blocker.number IS NULL OR blocker.deleted_at IS NOT NULL OR blocker.status NOT IN ('done','cancelled'))`)
	}
	if len(f.Tags) > 0 {
		add("t.tags @> $%d::text[]", f.Tags)
	}
	if f.Tag != "" {
		add("$%d=ANY(t.tags)", f.Tag)
	}
	if f.Text != "" {
		add("strpos(lower(t.number::text || E'\\n' || t.title || E'\\n' || t.markdown),lower($%d))>0", f.Text)
	}
	if f.External != "" {
		add("upper($%d)=ANY(t.external_refs)", f.External)
	}
	if (f.From == nil) != (f.Until == nil) {
		return "", nil, badRequest("both period boundaries are required")
	}
	if f.From != nil {
		if !f.From.Before(*f.Until) {
			return "", nil, badRequest("the period must end after it starts")
		}
		args = append(args, *f.From, *f.Until)
		parts = append(parts, fmt.Sprintf(`EXISTS(SELECT 1 FROM task_events e WHERE e.project_id=t.project_id AND e.task_number=t.number AND e.at >= $%d AND e.at < $%d)`, len(args)-1, len(args)))
	}
	return " WHERE " + strings.Join(parts, " AND "), args, nil
}

func scanTask(row pgx.CollectableRow) (taskreg.Task, error) {
	var t taskreg.Task
	err := row.Scan(&t.ProjectID, &t.Project, &t.ProjectPath, &t.ContourID, &t.Contour, &t.Number, &t.Title, &t.Status, &t.Priority, &t.Order, &t.Tags, &t.BlockedBy,
		&t.External, &t.ExternalRefs, &t.ExternalURL, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt, &t.CreatedBy, &t.ClosedBy, &t.TouchedBy, &t.Session,
		&t.Body, &t.Markdown, &t.Source, &t.ImportedAt, &t.DeletedAt, &t.LastEventAt, &t.LastActor)
	taskTimesUTC(t.CreatedAt, t.UpdatedAt, t.ClosedAt, &t.ImportedAt, t.DeletedAt, t.LastEventAt)
	taskreg.Enrich(&t, nil, time.Now())
	return t, err
}

func taskTimesUTC(values ...*time.Time) {
	for _, value := range values {
		if value != nil {
			*value = value.UTC()
		}
	}
}

func (s *Store) Tasks(ctx context.Context, f TaskFilter) (out TaskPage, err error) {
	defer func() { err = Unavailable(err) }()
	out = TaskPage{Tasks: []taskreg.Task{}, Limit: f.Limit, Offset: f.Offset}
	if out.Limit <= 0 {
		out.Limit = 100
	}
	if out.Limit > 500 {
		out.Limit = 500
	}
	where, args, err := taskWhere(f)
	if err != nil {
		return out, err
	}
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	if err = pool.QueryRow(ctx, `SELECT count(*)`+taskJoins+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	args = append(args, out.Limit, out.Offset)
	rows, err := pool.Query(ctx, `SELECT `+taskColumns+taskJoins+where+fmt.Sprintf(` ORDER BY c.sort,c.id,g.sort,g.id,p.sort,p.id,CASE t.priority WHEN 'HIGH' THEN 0 WHEN 'MEDIUM' THEN 1 WHEN 'LOW' THEN 2 ELSE 3 END,t.position NULLS LAST,t.number LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return out, err
	}
	out.Tasks, err = pgx.CollectRows(rows, scanTask)
	return out, err
}

func (s *Store) Task(ctx context.Context, project int, number int64) (out taskreg.Detail, err error) {
	defer func() { err = Unavailable(err) }()
	out.Events = []taskreg.Event{}
	out.Handoffs = []taskreg.Handoff{}
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	out.Task, err = scanTask(rowOnly{pool.QueryRow(ctx, `SELECT `+taskColumns+taskJoins+` WHERE t.project_id=$1 AND t.number=$2`, project, number)})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	out.Events, err = s.taskEvents(ctx, project, number, nil, nil)
	if err != nil {
		return out, err
	}
	rows, err := pool.Query(ctx, `SELECT `+handoffSummaryColumns+`
		FROM project_handoffs WHERE project_id=$1 AND $2=ANY(task_numbers) ORDER BY at DESC NULLS LAST,file`, project, number)
	if err != nil {
		return out, err
	}
	out.Handoffs, err = pgx.CollectRows(rows, scanHandoff)
	return out, err
}

func (s *Store) taskEvents(ctx context.Context, project int, number int64, from, until *time.Time) ([]taskreg.Event, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT id,kind,at,precision,actor,origin,payload,actor_name FROM task_events
		WHERE project_id=$1 AND task_number=$2 AND ($3::timestamptz IS NULL OR at >= $3) AND ($4::timestamptz IS NULL OR at < $4) ORDER BY at,id`, project, number, from, until)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (taskreg.Event, error) {
		var e taskreg.Event
		err := row.Scan(&e.ID, &e.Kind, &e.At, &e.Precision, &e.Actor, &e.Origin, &e.Payload, &e.ActorName)
		e.At = e.At.UTC()
		return e, err
	})
}

// SessionTask is the brief task reference returned for a session card.
type SessionTask struct {
	ProjectID int    `json:"projectId"`
	Number    int64  `json:"number"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Via       string `json:"via"`
	At        string `json:"at,omitempty"`
}

// TaskBrief returns the title and status of one non-deleted task in projectID,
// or nil when no such task exists.
func (s *Store) TaskBrief(ctx context.Context, projectID int, number int64) (out *SessionTask, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var t SessionTask
	err = pool.QueryRow(ctx, `SELECT project_id, number, title, status
		FROM project_tasks
		WHERE project_id=$1 AND number=$2 AND deleted_at IS NULL`, projectID, number).Scan(
		&t.ProjectID, &t.Number, &t.Title, &t.Status,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// TaskNumber identifies one task in a project for inline link matching.
type TaskNumber struct {
	Number int64  `json:"number"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// ProjectTaskNumbers returns every non-deleted task number, title and status
// belonging to projectID.
func (s *Store) ProjectTaskNumbers(ctx context.Context, projectID int) (out []TaskNumber, err error) {
	defer func() { err = Unavailable(err) }()
	out = []TaskNumber{}
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	rows, err := pool.Query(ctx, `SELECT number, title, status
		FROM project_tasks
		WHERE project_id=$1 AND deleted_at IS NULL
		ORDER BY number`, projectID)
	if err != nil {
		return out, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (TaskNumber, error) {
		var t TaskNumber
		err := row.Scan(&t.Number, &t.Title, &t.Status)
		return t, err
	})
}

// LastTouchedOpenTask returns the latest open task in projectID that has an
// event by sessionID or sessionName since the given cutoff, using the
// task_events_period index.
func (s *Store) LastTouchedOpenTask(ctx context.Context, projectID int, sessionID, sessionName string, since time.Time) (out *SessionTask, err error) {
	defer func() { err = Unavailable(err) }()
	if sessionID == "" && sessionName == "" {
		return nil, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var t SessionTask
	var at time.Time
	err = pool.QueryRow(ctx, `SELECT t.project_id, t.number, t.title, t.status, e.at
		FROM task_events e
		JOIN project_tasks t ON t.project_id = e.project_id AND t.number = e.task_number
		WHERE e.at >= $1
			AND e.project_id = $2
			AND t.status = 'open'
			AND t.deleted_at IS NULL
			AND (($3 <> '' AND e.actor = $3) OR ($4 <> '' AND e.actor_name = $4))
		ORDER BY e.at DESC, e.id DESC
		LIMIT 1`, since, projectID, sessionID, sessionName).Scan(
		&t.ProjectID, &t.Number, &t.Title, &t.Status, &at,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Via = "touched"
	t.At = at.UTC().Format(time.RFC3339)
	return &t, nil
}

type TaskActivity struct {
	Task   taskreg.Task    `json:"task"`
	Events []taskreg.Event `json:"events"`
}
type TaskPeriodGroup struct {
	External string         `json:"external"`
	Tasks    []TaskActivity `json:"tasks"`
}
type TaskPeriod struct {
	From       time.Time         `json:"from"`
	Until      time.Time         `json:"until"`
	Groups     []TaskPeriodGroup `json:"groups"`
	TotalTasks int               `json:"totalTasks"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
}

// TasksPeriod includes every kind of activity, even on tasks currently open.
// A task naming several issues appears under each; unlinked tasks use "".
func (s *Store) TasksPeriod(ctx context.Context, f TaskFilter) (out TaskPeriod, err error) {
	if f.ContourID <= 0 || f.From == nil || f.Until == nil {
		return out, badRequest("a contour and both period boundaries are required")
	}
	out = TaskPeriod{From: *f.From, Until: *f.Until, Groups: []TaskPeriodGroup{}}
	page, err := s.Tasks(ctx, f)
	if err != nil {
		return out, err
	}
	out.TotalTasks = page.Total
	out.Limit = page.Limit
	out.Offset = page.Offset
	groups := map[string][]TaskActivity{}
	for _, t := range page.Tasks {
		events, e := s.taskEvents(ctx, t.ProjectID, t.Number, f.From, f.Until)
		if e != nil {
			return out, Unavailable(e)
		}
		refs := t.ExternalRefs
		if len(refs) == 0 {
			refs = []string{""}
		}
		for _, ref := range refs {
			groups[ref] = append(groups[ref], TaskActivity{Task: t, Events: events})
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		out.Groups = append(out.Groups, TaskPeriodGroup{External: key, Tasks: groups[key]})
	}
	return out, nil
}
