package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/taskreg"
	"github.com/jackc/pgx/v5"
)

// Stand-up item statuses in reading order: finished work first, dropped work last.
const (
	SummaryStatusDone       = "done"
	SummaryStatusInProgress = "in_progress"
	SummaryStatusWaiting    = "waiting"
	SummaryStatusNew        = "new"
	SummaryStatusCancelled  = "cancelled"
)

var SummaryStatuses = []string{
	SummaryStatusDone,
	SummaryStatusInProgress,
	SummaryStatusWaiting,
	SummaryStatusNew,
	SummaryStatusCancelled,
}

func SummaryStatusRank(status string) int {
	if i := slices.Index(SummaryStatuses, status); i >= 0 {
		return i
	}
	return len(SummaryStatuses)
}

const (
	SummaryPeriodToday     = "today"
	SummaryPeriodYesterday = "yesterday"
	SummaryPeriodWeek      = "week"
	SummaryPeriodSinceLast = "since_last"
	SummaryPeriodRange     = "range"
	SummaryPeriodDays      = "days"
)

const summaryMaxWindows = 31

type TimeWindow struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

type TaskSummaryQuery struct {
	ContourID int
	Mode      string
	Windows   []TimeWindow
	Days      []string
	Now       time.Time
}

type ResolvedSummaryPeriod struct {
	Mode         string       `json:"mode"`
	Key          string       `json:"-"`
	From         time.Time    `json:"from"`
	Until        time.Time    `json:"until"`
	Windows      []TimeWindow `json:"-"`
	Days         []string     `json:"days"`
	LastVoicedAt *time.Time   `json:"-"`
}

type SummaryStats struct {
	TotalEvents        int `json:"totalEvents"`
	UnvoicedEvents     int `json:"unvoicedEvents"`
	UnvoicedTasks      int `json:"unvoicedTasks"`
	AlreadyVoicedTasks int `json:"alreadyVoicedTasks"`
}

type TaskSummary struct {
	ID         int64             `json:"id"`
	ContourID  int               `json:"contourId"`
	PeriodMode string            `json:"periodMode"`
	From       time.Time         `json:"from"`
	Until      time.Time         `json:"until"`
	Days       []string          `json:"days"`
	Agent      string            `json:"agent"`
	Model      string            `json:"model"`
	Effort     string            `json:"effort"`
	Text       string            `json:"text"`
	CreatedAt  time.Time         `json:"createdAt"`
	Items      []TaskSummaryItem `json:"items"`
}

type TaskSummaryItem struct {
	ID        int64                 `json:"id"`
	Position  int                   `json:"position"`
	ProjectID int                   `json:"projectId"`
	Project   string                `json:"project"`
	Status    string                `json:"status"`
	Text      string                `json:"text"`
	VoicedAt  *time.Time            `json:"voicedAt"`
	Tasks     []TaskSummaryItemTask `json:"tasks"`
}

type TaskSummaryItemTask struct {
	ProjectID      int        `json:"projectId"`
	Project        string     `json:"project"`
	Number         int64      `json:"number"`
	Title          string     `json:"title"`
	ExternalRefs   []string   `json:"externalRefs"`
	ThroughEventID int64      `json:"-"`
	ThroughEventAt *time.Time `json:"-"`
}

type TaskSummaryItemInput struct {
	ProjectID int
	Project   string
	Status    string
	Text      string
	Tasks     []TaskSummaryItemTask
}

type SummaryTaskRef struct {
	ProjectID      int
	Project        string
	Number         int64
	Title          string
	CurrentStatus  string
	Blocked        bool
	Issues         []string
	ThroughEventID int64
	ThroughEventAt time.Time
}

type SummarySource struct {
	Contour      string
	Period       ResolvedSummaryPeriod
	Projects     []SummaryProjectInput
	TaskRefs     map[string]SummaryTaskRef
	ProjectOrder map[int]int
	ProjectIDs   map[string]int
	ProjectNames map[int]string
	SessionNames []string
	Fingerprint  string
	MaxEventID   int64
	Stats        SummaryStats
	Empty        bool
}

type SummaryProjectInput struct {
	Project string             `json:"project"`
	Tasks   []SummaryTaskInput `json:"tasks"`
}

// SummaryTaskInput is what the model receives for one task: opaque ref for
// linking back to the registry, work status and chronological events without
// internal task numbers, session names or timestamps.
type SummaryTaskInput struct {
	Ref           string            `json:"ref"`
	Title         string            `json:"title"`
	CurrentStatus string            `json:"currentStatus"`
	Blocked       bool              `json:"blocked,omitempty"`
	PriorReported bool              `json:"priorActivityAlreadyReported,omitempty"`
	Issues        []string          `json:"issues,omitempty"`
	Events        []SummaryActivity `json:"events"`
}

type SummaryActivity struct {
	Kind    string                     `json:"kind"`
	From    string                     `json:"from,omitempty"`
	To      string                     `json:"to,omitempty"`
	Changes map[string]json.RawMessage `json:"changes,omitempty"`
}

type SummaryEvent struct {
	projectID     int
	projectOrder  int
	Project       string        `json:"project"`
	Number        int64         `json:"number"`
	Title         string        `json:"title"`
	CurrentStatus string        `json:"currentStatus"`
	Blocked       bool          `json:"blocked,omitempty"`
	Issues        []string      `json:"issues"`
	Event         taskreg.Event `json:"event"`
}

type summaryTaskKey struct {
	project int
	number  int64
}

func validSummaryMode(mode string) bool {
	switch mode {
	case SummaryPeriodToday, SummaryPeriodYesterday, SummaryPeriodWeek,
		SummaryPeriodSinceLast, SummaryPeriodRange, SummaryPeriodDays:
		return true
	}
	return false
}

func normalizeWindows(in []TimeWindow) ([]TimeWindow, error) {
	if len(in) == 0 || len(in) > summaryMaxWindows {
		return nil, badRequest("a summary needs between 1 and %d period intervals", summaryMaxWindows)
	}
	sorted := make([]TimeWindow, len(in))
	for i, w := range in {
		if w.From.IsZero() || w.Until.IsZero() || !w.From.Before(w.Until) {
			return nil, badRequest("each summary interval must end after it starts")
		}
		sorted[i] = TimeWindow{From: w.From.UTC(), Until: w.Until.UTC()}
	}
	slices.SortFunc(sorted, func(a, b TimeWindow) int {
		if c := a.From.Compare(b.From); c != 0 {
			return c
		}
		return a.Until.Compare(b.Until)
	})
	merged := []TimeWindow{sorted[0]}
	for _, w := range sorted[1:] {
		last := &merged[len(merged)-1]
		if !w.From.After(last.Until) {
			if w.Until.After(last.Until) {
				last.Until = w.Until
			}
			continue
		}
		merged = append(merged, w)
	}
	return merged, nil
}

func cleanDays(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, d := range in {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	slices.Sort(out)
	return out
}

func (s *Store) contourLastVoicedAt(ctx context.Context, contourID int) (*time.Time, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var at *time.Time
	err = pool.QueryRow(ctx, `SELECT max(i.voiced_at)
		FROM task_summary_items i
		JOIN task_summaries s ON s.id = i.summary_id
		WHERE s.contour_id = $1 AND i.voiced_at IS NOT NULL`, contourID).Scan(&at)
	if err != nil {
		return nil, err
	}
	if at != nil {
		utc := at.UTC()
		return &utc, nil
	}
	return nil, nil
}

func (s *Store) resolveSummaryPeriod(ctx context.Context, q TaskSummaryQuery) (ResolvedSummaryPeriod, error) {
	if q.ContourID <= 0 {
		return ResolvedSummaryPeriod{}, badRequest("a summary needs a contour")
	}
	mode := q.Mode
	if mode == "" {
		mode = SummaryPeriodRange
	}
	if !validSummaryMode(mode) {
		return ResolvedSummaryPeriod{}, badRequest("unknown summary period %q", mode)
	}
	lastVoiced, err := s.contourLastVoicedAt(ctx, q.ContourID)
	if err != nil {
		return ResolvedSummaryPeriod{}, err
	}
	now := q.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if mode == SummaryPeriodSinceLast {
		var windows []TimeWindow
		if lastVoiced != nil {
			until := now
			if !lastVoiced.Before(until) {
				until = lastVoiced.Add(time.Second)
			}
			windows = []TimeWindow{{From: *lastVoiced, Until: until}}
		} else if len(q.Windows) > 0 {
			windows, err = normalizeWindows(q.Windows)
			if err != nil {
				return ResolvedSummaryPeriod{}, err
			}
		} else {
			windows = []TimeWindow{{From: now.Add(-24 * time.Hour), Until: now}}
		}
		return ResolvedSummaryPeriod{
			Mode:         mode,
			Key:          SummaryPeriodSinceLast,
			From:         windows[0].From,
			Until:        windows[len(windows)-1].Until,
			Windows:      windows,
			Days:         []string{},
			LastVoicedAt: lastVoiced,
		}, nil
	}
	windows, err := normalizeWindows(q.Windows)
	if err != nil {
		return ResolvedSummaryPeriod{}, err
	}
	days := []string{}
	var key string
	if mode == SummaryPeriodDays {
		days = cleanDays(q.Days)
		parts := make([]string, len(windows))
		for i, w := range windows {
			parts[i] = w.From.Format(time.RFC3339Nano) + ".." + w.Until.Format(time.RFC3339Nano)
		}
		key = "days:" + strings.Join(parts, ",")
	} else {
		if len(windows) != 1 {
			return ResolvedSummaryPeriod{}, badRequest("only the days period accepts multiple intervals")
		}
		key = "range:" + windows[0].From.Format(time.RFC3339Nano) + ".." + windows[0].Until.Format(time.RFC3339Nano)
	}
	return ResolvedSummaryPeriod{
		Mode:         mode,
		Key:          key,
		From:         windows[0].From,
		Until:        windows[len(windows)-1].Until,
		Windows:      windows,
		Days:         days,
		LastVoicedAt: lastVoiced,
	}, nil
}

// TaskSummarySource loads period events for a contour, excludes events already
// covered by a voiced summary item, seeds markdown diffs from the voiced
// baseline, and compacts records into the model's byte budget.
func (s *Store) TaskSummarySource(ctx context.Context, q TaskSummaryQuery) (out SummarySource, err error) {
	defer func() { err = Unavailable(err) }()
	period, err := s.resolveSummaryPeriod(ctx, q)
	if err != nil {
		return out, err
	}
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	var contourName string
	err = pool.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1`, q.ContourID).Scan(&contourName)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	out.Contour = contourName
	out.Period = period

	// Voiced watermarks per task: any event at or before max(through_event_id)
	// has already been read aloud on a stand-up and must not repeat.
	voicedThrough := map[summaryTaskKey]int64{}
	vrows, err := pool.Query(ctx, `SELECT it.project_id, it.task_number, max(it.through_event_id)
		FROM task_summary_item_tasks it
		JOIN task_summary_items i ON i.id = it.item_id
		JOIN task_summaries s ON s.id = i.summary_id
		WHERE s.contour_id = $1 AND i.voiced_at IS NOT NULL
		GROUP BY it.project_id, it.task_number`, q.ContourID)
	if err != nil {
		return out, err
	}
	for vrows.Next() {
		var k summaryTaskKey
		var maxID int64
		if err = vrows.Scan(&k.project, &k.number, &maxID); err != nil {
			vrows.Close()
			return out, err
		}
		voicedThrough[k] = maxID
	}
	vrows.Close()
	if err = vrows.Err(); err != nil {
		return out, err
	}

	starts := make([]time.Time, len(period.Windows))
	ends := make([]time.Time, len(period.Windows))
	for i, w := range period.Windows {
		starts[i], ends[i] = w.From, w.Until
	}
	var rows pgx.Rows
	if len(period.Windows) == 1 {
		rows, err = pool.Query(ctx, `SELECT p.id, p.name, g.sort, g.id, p.sort,
			t.number, t.title, t.status, t.external_refs,
			EXISTS(
				SELECT 1 FROM unnest(t.blocked_by) AS b(num)
				LEFT JOIN project_tasks bl ON bl.project_id = t.project_id AND bl.number = b.num
				WHERE bl.number IS NULL OR bl.deleted_at IS NOT NULL OR bl.status NOT IN ('done', 'cancelled')
			) AS blocked,
			e.id, e.kind, e.at, e.precision, e.actor, e.actor_name, e.origin, e.payload
			FROM task_events e
			JOIN project_tasks t ON t.project_id = e.project_id AND t.number = e.task_number
			JOIN profile_projects p ON p.id = t.project_id
			JOIN profile_groups g ON g.id = p.group_id
			WHERE g.profile_id = $1 AND e.at >= $2 AND e.at < $3
			ORDER BY e.at, e.id`, q.ContourID, starts[0], ends[0])
	} else {
		rows, err = pool.Query(ctx, `SELECT p.id, p.name, g.sort, g.id, p.sort,
			t.number, t.title, t.status, t.external_refs,
			EXISTS(
				SELECT 1 FROM unnest(t.blocked_by) AS b(num)
				LEFT JOIN project_tasks bl ON bl.project_id = t.project_id AND bl.number = b.num
				WHERE bl.number IS NULL OR bl.deleted_at IS NOT NULL OR bl.status NOT IN ('done', 'cancelled')
			) AS blocked,
			e.id, e.kind, e.at, e.precision, e.actor, e.actor_name, e.origin, e.payload
			FROM task_events e
			JOIN project_tasks t ON t.project_id = e.project_id AND t.number = e.task_number
			JOIN profile_projects p ON p.id = t.project_id
			JOIN profile_groups g ON g.id = p.group_id
			WHERE g.profile_id = $1
				AND EXISTS (
					SELECT 1 FROM unnest($2::timestamptz[], $3::timestamptz[]) AS w(s, e_end)
					WHERE e.at >= w.s AND e.at < w.e_end
				)
			ORDER BY e.at, e.id`, q.ContourID, starts, ends)
	}
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type projSort struct {
		gSort, gID, pSort, pID int
	}
	projSorts := map[int]projSort{}
	allEvents := []SummaryEvent{}
	for rows.Next() {
		var row SummaryEvent
		var gSort, gID, pSort int
		e := &row.Event
		if err = rows.Scan(&row.projectID, &row.Project, &gSort, &gID, &pSort,
			&row.Number, &row.Title, &row.CurrentStatus, &row.Issues, &row.Blocked,
			&e.ID, &e.Kind, &e.At, &e.Precision, &e.Actor, &e.ActorName, &e.Origin, &e.Payload); err != nil {
			return out, err
		}
		e.At = e.At.UTC()
		if row.Issues == nil {
			row.Issues = []string{}
		}
		projSorts[row.projectID] = projSort{gSort, gID, pSort, row.projectID}
		allEvents = append(allEvents, row)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}

	// Assign deterministic project ranks matching the profile map order.
	projIDList := make([]int, 0, len(projSorts))
	for id := range projSorts {
		projIDList = append(projIDList, id)
	}
	slices.SortFunc(projIDList, func(a, b int) int {
		sa, sb := projSorts[a], projSorts[b]
		for _, pair := range [][2]int{{sa.gSort, sb.gSort}, {sa.gID, sb.gID}, {sa.pSort, sb.pSort}, {sa.pID, sb.pID}} {
			if pair[0] != pair[1] {
				return pair[0] - pair[1]
			}
		}
		return 0
	})
	orderMap := map[int]int{}
	for i, id := range projIDList {
		orderMap[id] = i
	}
	for i := range allEvents {
		allEvents[i].projectOrder = orderMap[allEvents[i].projectID]
	}

	// Filter to unvoiced events and identify tasks that need a body-diff seed.
	unvoiced := make([]SummaryEvent, 0, len(allEvents))
	allTasks := map[summaryTaskKey]bool{}
	unvoicedTasks := map[summaryTaskKey]bool{}
	priorReported := map[summaryTaskKey]bool{}
	seedKeys := map[summaryTaskKey]int64{}
	for _, row := range allEvents {
		key := summaryTaskKey{row.projectID, row.Number}
		allTasks[key] = true
		cutoff := voicedThrough[key]
		if row.Event.ID <= cutoff {
			continue
		}
		unvoiced = append(unvoiced, row)
		unvoicedTasks[key] = true
		if cutoff > 0 {
			priorReported[key] = true
			seedKeys[key] = cutoff
		}
	}

	seedBodies := map[summaryTaskKey]string{}
	if len(seedKeys) > 0 {
		pids := make([]int, 0, len(seedKeys))
		nums := make([]int64, 0, len(seedKeys))
		vmax := make([]int64, 0, len(seedKeys))
		for k, v := range seedKeys {
			pids = append(pids, k.project)
			nums = append(nums, k.number)
			vmax = append(vmax, v)
		}
		srows, err := pool.Query(ctx, `SELECT DISTINCT ON (e.project_id, e.task_number)
			e.project_id, e.task_number, e.payload->'changes'->>'body'
			FROM unnest($1::int[], $2::bigint[], $3::bigint[]) AS k(pid, tnum, vmax)
			JOIN task_events e ON e.project_id = k.pid AND e.task_number = k.tnum
			WHERE e.id <= k.vmax AND jsonb_typeof(e.payload->'changes'->'body') = 'string'
			ORDER BY e.project_id, e.task_number, e.id DESC`, pids, nums, vmax)
		if err != nil {
			return out, err
		}
		for srows.Next() {
			var k summaryTaskKey
			var body string
			if err = srows.Scan(&k.project, &k.number, &body); err != nil {
				srows.Close()
				return out, err
			}
			seedBodies[k] = body
		}
		srows.Close()
		if err = srows.Err(); err != nil {
			return out, err
		}
	}

	// Collect all contour project names/orders so item resolution knows every project
	// in the contour, even when only a subset had activity.
	allOrder, allIDs, allNames, err := s.contourProjectOrder(ctx, q.ContourID)
	if err != nil {
		return out, err
	}

	built, err := buildSummarySource(unvoiced, priorReported, seedBodies, len(allEvents), len(allTasks)-len(unvoicedTasks))
	if err != nil {
		return out, err
	}
	built.Contour = contourName
	built.Period = period
	for id, rank := range allOrder {
		built.ProjectOrder[id] = rank
	}
	for lower, id := range allIDs {
		built.ProjectIDs[lower] = id
	}
	for id, name := range allNames {
		built.ProjectNames[id] = name
	}
	return built, nil
}

func (s *Store) contourProjectOrder(ctx context.Context, contourID int) (map[int]int, map[string]int, map[int]string, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := pool.Query(ctx, `SELECT p.id, p.name
		FROM profile_projects p
		JOIN profile_groups g ON g.id = p.group_id
		WHERE g.profile_id = $1
		ORDER BY g.sort, g.id, p.sort, p.id`, contourID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	order := map[int]int{}
	byLower := map[string]int{}
	names := map[int]string{}
	i := 0
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, nil, err
		}
		order[id] = i
		byLower[strings.ToLower(strings.TrimSpace(name))] = id
		names[id] = name
		i++
	}
	return order, byLower, names, rows.Err()
}

const summaryRecordsBudget = 240 << 10

func buildSummarySource(events []SummaryEvent, priorReported map[summaryTaskKey]bool, seedBodies map[summaryTaskKey]string, totalEvents, alreadyVoicedTasks int) (out SummarySource, err error) {
	out.ProjectOrder = map[int]int{}
	out.ProjectIDs = map[string]int{}
	out.ProjectNames = map[int]string{}
	out.TaskRefs = map[string]SummaryTaskRef{}
	out.SessionNames = []string{}
	out.Projects = []SummaryProjectInput{}
	out.Stats = SummaryStats{
		TotalEvents:        totalEvents,
		UnvoicedEvents:     len(events),
		AlreadyVoicedTasks: alreadyVoicedTasks,
	}

	raw, err := json.Marshal(events)
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(raw)
	out.Fingerprint = hex.EncodeToString(sum[:])
	out.Empty = len(events) == 0

	seenSession := map[string]bool{}
	seenTask := map[summaryTaskKey]bool{}
	for _, row := range events {
		seenTask[summaryTaskKey{row.projectID, row.Number}] = true
		if row.Event.ID > out.MaxEventID {
			out.MaxEventID = row.Event.ID
		}
		if name := strings.TrimSpace(row.Event.ActorName); name != "" && !seenSession[name] {
			seenSession[name] = true
			out.SessionNames = append(out.SessionNames, name)
		}
		out.ProjectOrder[row.projectID] = row.projectOrder
		out.ProjectIDs[strings.ToLower(strings.TrimSpace(row.Project))] = row.projectID
		out.ProjectNames[row.projectID] = row.Project
	}
	out.Stats.UnvoicedTasks = len(seenTask)
	if out.Empty {
		return out, nil
	}

	// Cache identity covers the recorded bodies; only the model's copy is shortened.
	for _, limit := range []int{800, 300, 100, 0} {
		projects, refs, err := compactSummaryProjects(events, priorReported, seedBodies, limit)
		if err != nil {
			return out, err
		}
		encoded, err := json.Marshal(projects)
		if err != nil {
			return out, err
		}
		if len(encoded) <= summaryRecordsBudget {
			out.Projects = projects
			out.TaskRefs = refs
			return out, nil
		}
	}
	return out, badRequest("the period has too much activity for a summary; choose a shorter period")
}

func compactSummaryProjects(events []SummaryEvent, priorReported map[summaryTaskKey]bool, seedBodies map[summaryTaskKey]string, limit int) ([]SummaryProjectInput, map[string]SummaryTaskRef, error) {
	bodies := map[summaryTaskKey]string{}
	for k, v := range seedBodies {
		bodies[k] = v
	}

	type projBucket struct {
		id    int
		order int
		name  string
		tasks []SummaryTaskInput
		index map[summaryTaskKey]int
	}
	byProject := map[int]*projBucket{}
	refByKey := map[summaryTaskKey]string{}
	refs := map[string]SummaryTaskRef{}

	// Assign deterministic project and task order before emitting opaque refs.
	sortedProjects := make([]int, 0)
	projectOrder := map[int]int{}
	projectName := map[int]string{}
	tasksPerProject := map[int][]summaryTaskKey{}
	seenTask := map[summaryTaskKey]bool{}
	for _, row := range events {
		if _, ok := projectOrder[row.projectID]; !ok {
			projectOrder[row.projectID] = row.projectOrder
			projectName[row.projectID] = row.Project
			sortedProjects = append(sortedProjects, row.projectID)
		}
		key := summaryTaskKey{row.projectID, row.Number}
		if !seenTask[key] {
			seenTask[key] = true
			tasksPerProject[row.projectID] = append(tasksPerProject[row.projectID], key)
		}
	}
	slices.SortFunc(sortedProjects, func(a, b int) int {
		if projectOrder[a] != projectOrder[b] {
			return projectOrder[a] - projectOrder[b]
		}
		if c := strings.Compare(projectName[a], projectName[b]); c != 0 {
			return c
		}
		return a - b
	})
	refSeq := 0
	for _, pid := range sortedProjects {
		keys := tasksPerProject[pid]
		slices.SortFunc(keys, func(a, b summaryTaskKey) int {
			if a.number < b.number {
				return -1
			}
			if a.number > b.number {
				return 1
			}
			return 0
		})
		for _, k := range keys {
			refSeq++
			refByKey[k] = "t" + itoa(refSeq)
		}
		byProject[pid] = &projBucket{
			id:    pid,
			order: projectOrder[pid],
			name:  projectName[pid],
			index: map[summaryTaskKey]int{},
		}
	}

	for _, row := range events {
		key := summaryTaskKey{row.projectID, row.Number}
		var payload struct {
			Changes map[string]json.RawMessage `json:"changes"`
			From    string                     `json:"from"`
			To      string                     `json:"to"`
			Status  string                     `json:"status"`
		}
		if err := json.Unmarshal(row.Event.Payload, &payload); err != nil {
			return nil, nil, err
		}
		changes := map[string]json.RawMessage{}
		for k, v := range payload.Changes {
			changes[k] = v
		}
		var body string
		if len(changes["body"]) > 0 && changes["body"][0] == '"' &&
			json.Unmarshal(changes["body"], &body) == nil {
			previous, seen := bodies[key]
			bodies[key] = body
			text := body
			if seen && strings.HasPrefix(body, previous) {
				text = body[len(previous):]
			} else if start := strings.LastIndex(body, "\n## "); start >= 0 {
				text = body[start+1:]
			}
			delete(changes, "body")
			if limit > 0 {
				runes := []rune(strings.TrimSpace(text))
				text = string(runes)
				if len(runes) > limit {
					text = string(runes[:limit]) + "…"
				}
				changes["appendedText"], _ = json.Marshal(text)
			}
		}
		// Strip internal registry fields that leak task numbers, URLs or noise.
		delete(changes, "order")
		delete(changes, "blockedBy")
		delete(changes, "external")

		activity := SummaryActivity{Kind: row.Event.Kind}
		if payload.From != payload.To {
			activity.From, activity.To = payload.From, payload.To
			delete(changes, "status")
		} else if row.Event.Kind == "closed" && payload.From == "" && payload.To == "" && payload.Status != "" {
			// Imported closures record only their terminal status, including cancellation.
			activity.To = payload.Status
		}
		if len(changes) > 0 {
			activity.Changes = changes
		}

		ref := refByKey[key]
		bucket := byProject[row.projectID]
		idx, found := bucket.index[key]
		if !found {
			idx = len(bucket.tasks)
			bucket.index[key] = idx
			bucket.tasks = append(bucket.tasks, SummaryTaskInput{
				Ref:           ref,
				Title:         row.Title,
				CurrentStatus: row.CurrentStatus,
				Blocked:       row.Blocked,
				PriorReported: priorReported[key],
				Issues:        slices.Clone(row.Issues),
			})
			refs[ref] = SummaryTaskRef{
				ProjectID:      row.projectID,
				Project:        row.Project,
				Number:         row.Number,
				Title:          row.Title,
				CurrentStatus:  row.CurrentStatus,
				Blocked:        row.Blocked,
				Issues:         slices.Clone(row.Issues),
				ThroughEventID: row.Event.ID,
				ThroughEventAt: row.Event.At,
			}
		} else {
			cur := refs[ref]
			if row.Event.ID >= cur.ThroughEventID {
				cur.ThroughEventID = row.Event.ID
				cur.ThroughEventAt = row.Event.At
				refs[ref] = cur
			}
		}
		bucket.tasks[idx].Events = append(bucket.tasks[idx].Events, activity)
	}

	out := make([]SummaryProjectInput, 0, len(sortedProjects))
	for _, pid := range sortedProjects {
		bucket := byProject[pid]
		// Keep tasks sorted by deterministic ref order inside each project.
		slices.SortFunc(bucket.tasks, func(a, b SummaryTaskInput) int {
			if len(a.Ref) != len(b.Ref) {
				return len(a.Ref) - len(b.Ref)
			}
			return strings.Compare(a.Ref, b.Ref)
		})
		if len(bucket.tasks) > 0 {
			out = append(out, SummaryProjectInput{
				Project: bucket.name,
				Tasks:   bucket.tasks,
			})
		}
	}
	return out, refs, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// LatestTaskSummary returns the cached or in-progress summary for a contour and
// period. An unvoiced summary is invalidated when new activity arrives; a
// summary with voiced items stays visible across reloads so checkmarks are
// never lost, with stale=true when newer unvoiced activity exists.
func (s *Store) LatestTaskSummary(ctx context.Context, contourID int, period ResolvedSummaryPeriod, fingerprint string, maxEventID int64) (out *TaskSummary, stale bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, false, err
	}
	// Exact cache hit first: same contour, period and unvoiced event set.
	var id int64
	err = pool.QueryRow(ctx, `SELECT id FROM task_summaries
		WHERE contour_id = $1 AND period_key = $2 AND fingerprint = $3
		ORDER BY created_at DESC, id DESC LIMIT 1`, contourID, period.Key, fingerprint).Scan(&id)
	if err == nil {
		row, loadErr := s.loadTaskSummary(ctx, id)
		return row, false, loadErr
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}

	// Otherwise look at the newest summary for this period key: keep it visible
	// while its voiced marks matter, instead of dropping the screen on reload.
	var storedMax int64
	err = pool.QueryRow(ctx, `SELECT id, max_event_id FROM task_summaries
		WHERE contour_id = $1 AND period_key = $2
		ORDER BY created_at DESC, id DESC LIMIT 1`, contourID, period.Key).Scan(&id, &storedMax)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	row, err := s.loadTaskSummary(ctx, id)
	if err != nil || row == nil {
		return nil, false, err
	}
	voicedCount := 0
	for _, item := range row.Items {
		if item.VoicedAt != nil {
			voicedCount++
		}
	}
	hasNew := maxEventID > storedMax
	if period.Key == SummaryPeriodSinceLast {
		// Once every item of the previous stand-up has been voiced and new
		// activity arrived afterwards, start fresh for the next stand-up.
		if len(row.Items) > 0 && voicedCount == len(row.Items) && hasNew {
			return nil, false, nil
		}
		return row, hasNew, nil
	}
	if voicedCount == 0 {
		return nil, false, nil
	}
	return row, hasNew, nil
}

func (s *Store) loadTaskSummary(ctx context.Context, summaryID int64) (*TaskSummary, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var row TaskSummary
	err = pool.QueryRow(ctx, `SELECT id, contour_id, period_mode, period_start, period_end, period_days,
		agent, model, effort, text, created_at
		FROM task_summaries WHERE id = $1`, summaryID).Scan(
		&row.ID, &row.ContourID, &row.PeriodMode, &row.From, &row.Until, &row.Days,
		&row.Agent, &row.Model, &row.Effort, &row.Text, &row.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.From = row.From.UTC()
	row.Until = row.Until.UTC()
	row.CreatedAt = row.CreatedAt.UTC()
	if row.Days == nil {
		row.Days = []string{}
	}
	items, err := s.loadTaskSummaryItems(ctx, summaryID)
	if err != nil {
		return nil, err
	}
	row.Items = items
	return &row, nil
}

func (s *Store) loadTaskSummaryItems(ctx context.Context, summaryID int64) ([]TaskSummaryItem, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT id, position, COALESCE(project_id, 0), project_name, status, text, voiced_at
		FROM task_summary_items
		WHERE summary_id = $1
		ORDER BY position, id`, summaryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TaskSummaryItem{}
	byID := map[int64]int{}
	for rows.Next() {
		var it TaskSummaryItem
		if err := rows.Scan(&it.ID, &it.Position, &it.ProjectID, &it.Project, &it.Status, &it.Text, &it.VoicedAt); err != nil {
			return nil, err
		}
		if it.VoicedAt != nil {
			u := it.VoicedAt.UTC()
			it.VoicedAt = &u
		}
		it.Tasks = []TaskSummaryItemTask{}
		byID[it.ID] = len(items)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	trows, err := pool.Query(ctx, `SELECT it.item_id, it.project_id, COALESCE(p.name, ''), it.task_number,
		COALESCE(t.title, ''), COALESCE(t.external_refs, '{}'), it.through_event_id, it.through_event_at
		FROM task_summary_item_tasks it
		JOIN task_summary_items i ON i.id = it.item_id
		LEFT JOIN profile_projects p ON p.id = it.project_id
		LEFT JOIN project_tasks t ON t.project_id = it.project_id AND t.number = it.task_number
		WHERE i.summary_id = $1
		ORDER BY it.item_id, it.project_id, it.task_number`, summaryID)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var itemID int64
		var link TaskSummaryItemTask
		if err := trows.Scan(&itemID, &link.ProjectID, &link.Project, &link.Number,
			&link.Title, &link.ExternalRefs, &link.ThroughEventID, &link.ThroughEventAt); err != nil {
			return nil, err
		}
		if link.ExternalRefs == nil {
			link.ExternalRefs = []string{}
		}
		if link.ThroughEventAt != nil {
			u := link.ThroughEventAt.UTC()
			link.ThroughEventAt = &u
		}
		if idx, ok := byID[itemID]; ok {
			items[idx].Tasks = append(items[idx].Tasks, link)
		}
	}
	return items, trows.Err()
}

func (s *Store) SaveTaskSummary(ctx context.Context, contourID int, source SummarySource, agent, model, effort, text string, items []TaskSummaryItemInput) (out TaskSummary, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	days := source.Period.Days
	if days == nil {
		days = []string{}
	}
	var summaryID int64
	err = tx.QueryRow(ctx, `INSERT INTO task_summaries
		(contour_id, period_start, period_end, period_key, period_mode, period_days, fingerprint, agent, model, effort, max_event_id, text)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id`,
		contourID, source.Period.From, source.Period.Until, source.Period.Key, source.Period.Mode,
		days, source.Fingerprint, agent, model, effort, source.MaxEventID, text).Scan(&summaryID)
	if err != nil {
		return out, err
	}
	for pos, item := range items {
		var projID any
		if item.ProjectID > 0 {
			projID = item.ProjectID
		}
		var itemID int64
		err = tx.QueryRow(ctx, `INSERT INTO task_summary_items
			(summary_id, position, project_id, project_name, status, text)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			summaryID, pos, projID, item.Project, item.Status, item.Text).Scan(&itemID)
		if err != nil {
			return out, err
		}
		for _, link := range item.Tasks {
			if link.ProjectID <= 0 || link.Number <= 0 {
				continue
			}
			_, err = tx.Exec(ctx, `INSERT INTO task_summary_item_tasks
				(item_id, project_id, task_number, through_event_id, through_event_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (item_id, project_id, task_number) DO NOTHING`,
				itemID, link.ProjectID, link.Number, link.ThroughEventID, link.ThroughEventAt)
			if err != nil {
				return out, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	loaded, err := s.loadTaskSummary(ctx, summaryID)
	if err != nil {
		return out, err
	}
	if loaded == nil {
		return out, ErrNotFound
	}
	return *loaded, nil
}

func (s *Store) SetTaskSummaryItemVoiced(ctx context.Context, itemID int64, voiced bool) (item TaskSummaryItem, lastVoiced *time.Time, err error) {
	defer func() { err = Unavailable(err) }()
	if itemID <= 0 {
		return item, nil, badRequest("a summary item id is required")
	}
	pool, err := s.Pool()
	if err != nil {
		return item, nil, err
	}
	var summaryID int64
	var contourID int
	err = pool.QueryRow(ctx, `UPDATE task_summary_items i
		SET voiced_at = CASE WHEN $2 THEN clock_timestamp() ELSE NULL END
		FROM task_summaries s
		WHERE i.id = $1 AND s.id = i.summary_id
		RETURNING i.summary_id, s.contour_id`, itemID, voiced).Scan(&summaryID, &contourID)
	if errors.Is(err, pgx.ErrNoRows) {
		return item, nil, ErrNotFound
	}
	if err != nil {
		return item, nil, err
	}
	items, err := s.loadTaskSummaryItems(ctx, summaryID)
	if err != nil {
		return item, nil, err
	}
	for _, it := range items {
		if it.ID == itemID {
			item = it
			break
		}
	}
	lastVoiced, err = s.contourLastVoicedAt(ctx, contourID)
	return item, lastVoiced, err
}

func (s *Store) MarkTaskSummaryAllVoiced(ctx context.Context, summaryID int64, voiced bool) (items []TaskSummaryItem, lastVoiced *time.Time, err error) {
	defer func() { err = Unavailable(err) }()
	if summaryID <= 0 {
		return nil, nil, badRequest("a summary id is required")
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, nil, err
	}
	var contourID int
	err = pool.QueryRow(ctx, `SELECT contour_id FROM task_summaries WHERE id = $1`, summaryID).Scan(&contourID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if _, err = pool.Exec(ctx, `UPDATE task_summary_items
		SET voiced_at = CASE WHEN $2 THEN COALESCE(voiced_at, clock_timestamp()) ELSE NULL END
		WHERE summary_id = $1`, summaryID, voiced); err != nil {
		return nil, nil, err
	}
	items, err = s.loadTaskSummaryItems(ctx, summaryID)
	if err != nil {
		return nil, nil, err
	}
	lastVoiced, err = s.contourLastVoicedAt(ctx, contourID)
	return items, lastVoiced, err
}
