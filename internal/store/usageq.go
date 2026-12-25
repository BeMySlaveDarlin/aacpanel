package store

import (
	"context"

	"fmt"
	"github.com/jackc/pgx/v5"
	"regexp"
	"time"
)

// UsageFilter is the dashboard's shared filter.
type UsageFilter struct {
	From     time.Time
	To       time.Time
	Contours []string
	Group    string
	Project  string
	Outside  bool
	Session  string
	Zone     string
	// Account keeps the hours each conversation ran on the home of the
	// account with this id; zero is every account.
	Account int
}

var zoneRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+/-]{0,63}$`)

func (f UsageFilter) zone() (string, error) {
	if f.Zone == "" {
		return "UTC", nil
	}
	if !zoneRe.MatchString(f.Zone) {
		return "", badRequest("usage: %q does not look like an IANA time zone", f.Zone)
	}
	return f.Zone, nil
}

// mapLookupSQL finds the project of the map for a directory d.dir.
const mapLookupSQL = `
	  LEFT JOIN LATERAL (
	       SELECT p.name AS project,
	              CASE WHEN btrim(p.session_name) <> '' THEN btrim(p.session_name)
	                   ELSE regexp_replace(rtrim(p.path, '/'), '^.*/', '') END AS project_session,
	              g.name AS grp, g.id AS grp_id, p.path AS path
	         FROM profile_projects p
	         JOIN profile_groups g ON g.id = p.group_id
	         JOIN profiles pr ON pr.id = g.profile_id
	        WHERE d.dir = p.path OR d.dir LIKE p.path || '/%'
	        ORDER BY length(p.path) DESC, length(pr.prefix) DESC, pr.sort, p.id
	        LIMIT 1
	  ) m ON true`

// A session is placed on the map by its directory. The contour it carries is
// the name the machine gives the account — the directory of its configuration,
// as the wrapper registry spells it — while a profile of the map carries the
// name a person gave it, and the two are the same word only by chance: the
// account in the directory named "globex" is called "Clients" on the screen.
// Matching them by name put everything but the personal contour outside the map.
//
// A session run in a git worktree is placed by the main checkout the agent
// found for it: the worktree lies beside the repository, not inside it.
//
// A group is keyed by its id, not by its name: two profiles may both have a
// group called Common, and they are two groups.
const sessionCTE = `
	sess AS (
		SELECT s.session_id, s.contour, s.agent, s.cwd, s.started_at, s.ended_at,
		       m.project, m.project_session, m.grp, m.grp_id, m.path
		  FROM usage_sessions s
		  CROSS JOIN LATERAL (SELECT coalesce(nullif(s.checkout, ''), s.cwd) AS dir) d` + mapLookupSQL + `
		 WHERE (cardinality($3::text[]) = 0 OR s.contour = ANY($3))
		   AND ($4 = '' OR m.grp_id::text = $4)
		   AND ($5 = '' OR m.path = $5)
		   AND (NOT $6::boolean OR m.project IS NULL)
		   AND ($7 = '' OR s.session_id::text = $7)
	)`

// onAccount keeps, under an account's filter, the hours of a conversation it
// ran on the account's home in: the conversation's tokens are kept by the
// hour, and an hour it ran on two accounts counts for both, since the hour is
// the finest the tokens are told by. A conversation that went on on another
// account keeps its hours of before with the old one. alias names the table
// of hours the query reads. Omitting the clause when Account is zero lets
// Postgres de-correlate EXISTS into a semi-join when Account is set.
func (f UsageFilter) onAccount(alias string, param int) string {
	if f.Account == 0 {
		return ""
	}
	return fmt.Sprintf(`
		   AND EXISTS (SELECT 1 FROM account_spans a
		        WHERE a.account_id = $%d AND a.conversation = %s.session_id::text
		          AND a.since < %s.bucket + interval '1 hour' AND a.until > %s.bucket)`,
		param, alias, alias, alias)
}

func (f UsageFilter) mapArgs() []any {
	contours := f.Contours
	if contours == nil {
		contours = []string{}
	}
	args := []any{f.From.UTC(), f.To.UTC(), contours, f.Group, f.Project, f.Outside, f.Session}
	if f.Account != 0 {
		args = append(args, f.Account)
	}
	return args
}

func (f UsageFilter) needsMap() bool {
	return f.Group != "" || f.Project != "" || f.Outside
}

func (f UsageFilter) hourFilters(alias string, args []any) (string, []any) {
	where := alias + ".bucket >= $1 AND " + alias + ".bucket < $2"
	if f.Session != "" {
		args = append(args, f.Session)
		where += fmt.Sprintf(" AND %s.session_id::text = $%d", alias, len(args))
	}
	if f.Account != 0 {
		args = append(args, f.Account)
		where += f.onAccount(alias, len(args))
	}
	return where, args
}

// scope avoids attaching the map LATERAL lookup when no group, project or
// outside filter is active, while keeping contour, session and account filters.
func (f UsageFilter) scope(table, alias string) (cte, from, where string, args []any) {
	if f.needsMap() {
		return sessionCTE, table + " " + alias + " JOIN sess ON sess.session_id = " + alias + ".session_id",
			alias + ".bucket >= $1 AND " + alias + ".bucket < $2" + f.onAccount(alias, 8), f.mapArgs()
	}
	where, args = f.hourFilters(alias, []any{f.From.UTC(), f.To.UTC()})
	from = table + " " + alias
	if len(f.Contours) > 0 {
		args = append(args, f.Contours)
		from += " JOIN usage_sessions s ON s.session_id = " + alias + ".session_id"
		where += fmt.Sprintf(" AND s.contour = ANY($%d)", len(args))
	}
	return "", from, where, args
}

func planEachTime(args []any) []any {
	return append([]any{pgx.QueryExecModeExec}, args...)
}

// UsageTotals are one slice's numbers.
type UsageTotals struct {
	Answers       int64   `json:"answers"`
	Input         int64   `json:"input"`
	Output        int64   `json:"output"`
	CacheRead     int64   `json:"cacheRead"`
	CacheCreation int64   `json:"cacheCreation"`
	Cache1h       int64   `json:"cache1h"`
	Cache5m       int64   `json:"cache5m"`
	Thinking      int64   `json:"thinking"`
	Inbound       int64   `json:"inbound"`
	Hit           float64 `json:"hit"`
}

// SubShareIn gives the subagents' share of the input.
func (s UsageSummary) SubShareIn() float64  { return share(s.Sub.Inbound, s.Inbound) }
func (s UsageSummary) SubShareOut() float64 { return share(s.Sub.Output, s.Output) }

func share(part, whole int64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

func (t *UsageTotals) fillHit() { t.Hit = share(t.CacheRead, t.Inbound) }

// UsageSummary is the period's summary.
type UsageSummary struct {
	UsageTotals
	Sessions     int64       `json:"sessions"`
	Sub          UsageTotals `json:"sub"`
	Agents       int64       `json:"agents"`
	Kinds        int64       `json:"kinds"`
	LatencyAvgMS int64       `json:"latencyAvgMs"`
	LatencyMaxMS int64       `json:"latencyMaxMs"`
	Messages     int64       `json:"messages"`
	Compacts     int64       `json:"compacts"`
	Interrupts   int64       `json:"interrupts"`
	APIErrors    int64       `json:"apiErrors"`
}

const usageSums = `
	sum(u.answers)::bigint, sum(u.input_tokens)::bigint, sum(u.output_tokens)::bigint,
	sum(u.cache_read)::bigint, sum(u.cache_creation)::bigint,
	sum(u.cache_1h)::bigint, sum(u.cache_5m)::bigint, sum(u.thinking)::bigint,
	sum(u.input_tokens + u.cache_read + u.cache_creation)::bigint`

const usageSumsAs = `
	sum(u.answers)::bigint AS answers, sum(u.input_tokens)::bigint AS input,
	sum(u.output_tokens)::bigint AS output, sum(u.cache_read)::bigint AS cache_read,
	sum(u.cache_creation)::bigint AS cache_creation, sum(u.cache_1h)::bigint AS cache_1h,
	sum(u.cache_5m)::bigint AS cache_5m, sum(u.thinking)::bigint AS thinking,
	sum(u.input_tokens + u.cache_read + u.cache_creation)::bigint AS inbound`

// UsageSummaryFor returns the period's numbers in one query.
func (s *Store) UsageSummaryFor(ctx context.Context, f UsageFilter) (UsageSummary, error) {
	var out UsageSummary
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	cte, from, where, args := f.scope("usage_1h", "u")
	head := "WITH span AS ("
	if cte != "" {
		head = "WITH" + cte + ", span AS ("
	}
	row := pool.QueryRow(ctx, head+`
			SELECT u.session_id, u.agent, u.agent_kind, u.answers, u.input_tokens,
			       u.output_tokens, u.cache_read, u.cache_creation, u.cache_1h,
			       u.cache_5m, u.thinking, u.latency_ms_sum, u.latency_ms_max
			  FROM `+from+`
			 WHERE `+where+`
		)
		SELECT coalesce(sum(u.answers), 0)::bigint,
		       coalesce(sum(u.input_tokens), 0)::bigint,
		       coalesce(sum(u.output_tokens), 0)::bigint,
		       coalesce(sum(u.cache_read), 0)::bigint,
		       coalesce(sum(u.cache_creation), 0)::bigint,
		       coalesce(sum(u.cache_1h), 0)::bigint,
		       coalesce(sum(u.cache_5m), 0)::bigint,
		       coalesce(sum(u.thinking), 0)::bigint,
		       coalesce(sum(u.input_tokens + u.cache_read + u.cache_creation), 0)::bigint,
		       coalesce(sum(u.answers) FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.input_tokens) FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.output_tokens) FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.cache_read) FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.cache_creation) FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.input_tokens + u.cache_read + u.cache_creation)
		                FILTER (WHERE u.agent <> ''), 0)::bigint,
		       coalesce(sum(u.latency_ms_sum), 0)::bigint,
		       coalesce(max(u.latency_ms_max), 0)::bigint
		  FROM span u`, planEachTime(args)...)
	t := &out.UsageTotals
	if err := row.Scan(&t.Answers, &t.Input, &t.Output, &t.CacheRead, &t.CacheCreation,
		&t.Cache1h, &t.Cache5m, &t.Thinking, &t.Inbound,
		&out.Sub.Answers, &out.Sub.Input, &out.Sub.Output, &out.Sub.CacheRead, &out.Sub.CacheCreation,
		&out.Sub.Inbound, &out.LatencyAvgMS, &out.LatencyMaxMS); err != nil {
		return out, fmt.Errorf("usage totals: %w", Unavailable(err))
	}

	row = pool.QueryRow(ctx, head+`
			SELECT u.session_id, u.agent, u.agent_kind
			  FROM `+from+`
			 WHERE `+where+`
			 GROUP BY 1, 2, 3
		)
		SELECT count(DISTINCT session_id)::bigint,
		       count(DISTINCT agent) FILTER (WHERE agent <> '')::bigint,
		       count(DISTINCT agent_kind) FILTER (WHERE agent_kind <> '')::bigint
		  FROM span`, planEachTime(args)...)
	if err := row.Scan(&out.Sessions, &out.Agents, &out.Kinds); err != nil {
		return out, fmt.Errorf("subagent fan-out: %w", Unavailable(err))
	}

	t.fillHit()
	out.Sub.fillHit()
	if t.Answers > 0 {
		out.LatencyAvgMS /= t.Answers
	}

	cte2, events, where2, args2 := f.scope("usage_events_1h", "e")
	head2 := ""
	if cte2 != "" {
		head2 = "WITH" + cte2 + " "
	}
	row = pool.QueryRow(ctx, head2+`
		SELECT coalesce(sum(e.compacts), 0)::bigint,
		       coalesce(sum(e.interrupts + e.interrupts_tool), 0)::bigint,
		       coalesce(sum(e.api_errors), 0)::bigint,
		       coalesce(sum(e.messages), 0)::bigint
		  FROM `+events+`
		 WHERE `+where2, planEachTime(args2)...)
	if err := row.Scan(&out.Compacts, &out.Interrupts, &out.APIErrors, &out.Messages); err != nil {
		return out, fmt.Errorf("session events: %w", Unavailable(err))
	}
	return out, nil
}

// UsagePoint is a point of the time series.
type UsagePoint struct {
	At time.Time `json:"at"`
	UsageTotals
}

// UsageSeriesFor returns the series for the chart.
func (s *Store) UsageSeriesFor(ctx context.Context, f UsageFilter, step string) ([]UsagePoint, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	zone, err := f.zone()
	if err != nil {
		return nil, err
	}

	cte, from, where, args := f.scope("usage_1h", "u")
	bucket := "u.bucket"
	switch step {
	case "", "hour":
	case "day":
		args = append(args, zone)
		bucket = fmt.Sprintf("date_trunc('day', u.bucket, $%d)", len(args))
	default:
		return nil, badRequest("usage: step %q is not understood, it is hour or day", step)
	}

	query := "SELECT " + bucket + ` AS at, ` + usageSums + `
		  FROM ` + from + `
		 WHERE ` + where + `
		 GROUP BY 1 ORDER BY 1`
	if cte != "" {
		query = "WITH" + cte + " " + query
	}

	rows, err := pool.Query(ctx, query, planEachTime(args)...)
	if err != nil {
		return nil, fmt.Errorf("usage series: %w", Unavailable(err))
	}
	defer rows.Close()

	out := []UsagePoint{}
	for rows.Next() {
		var p UsagePoint
		if err := rows.Scan(&p.At, &p.Answers, &p.Input, &p.Output, &p.CacheRead,
			&p.CacheCreation, &p.Cache1h, &p.Cache5m, &p.Thinking, &p.Inbound); err != nil {
			return nil, fmt.Errorf("usage series: %w", Unavailable(err))
		}
		p.fillHit()
		p.At = p.At.UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage series: %w", Unavailable(err))
	}
	return out, nil
}

// UsageSlice is a breakdown's row.
type UsageSlice struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Contour  string `json:"contour,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Outside  bool   `json:"outside,omitempty"`
	Sessions int64  `json:"sessions"`
	// Project is the key of the project row a conversation's row is of, in
	// the breakdown by session; empty outside the map.
	Project string `json:"project,omitempty"`
	// ProjectSession is the mapped project's session name for a session row,
	// used to name codex sessions without exposing internal codex-<tail> ids.
	ProjectSession string `json:"-"`
	// Name, MovedTo and MovedAt are what the spans of an account say of a
	// conversation's row under the account's filter: the session it ran under
	// there, and the account the session runs on now where it went to another
	// one, since when. See AccountSessions.
	Name    string `json:"name,omitempty"`
	MovedTo string `json:"movedTo,omitempty"`
	MovedAt int64  `json:"movedAt,omitempty"`
	// SubInbound is the part of the inbound the subagents took, as the
	// summary counts them: every row of an agent of its own.
	SubInbound int64 `json:"subInbound"`
	UsageTotals
}

const (
	UsageByContour = "contour"
	UsageByGroup   = "group"
	UsageByProject = "project"
	UsageBySession = "session"
	UsageByCWD     = "cwd"
)

// UsageBreakdownFor returns the breakdown for a level.
func (s *Store) UsageBreakdownFor(ctx context.Context, f UsageFilter, by string, limit int) ([]UsageSlice, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var key, label string
	switch by {
	case UsageByContour:
		key, label = "sess.contour", "sess.contour"
	case UsageByGroup:
		key, label = "coalesce(sess.grp_id::text, '')", "coalesce(sess.grp, '')"
	case UsageByProject:
		key, label = "coalesce(sess.path, '')", "coalesce(sess.project, '')"
	case UsageBySession:
		key, label = "sess.session_id::text", "coalesce(sess.project, sess.cwd)"
	case UsageByCWD:
		key, label = "sess.cwd", "sess.cwd"
	default:
		return nil, badRequest("usage: breakdown %q is not understood", by)
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}

	perWhere, args := f.hourFilters("u", []any{f.From.UTC(), f.To.UTC()})
	contourCond := ""
	if len(f.Contours) > 0 {
		args = append(args, f.Contours)
		contourCond = fmt.Sprintf(" WHERE s.contour = ANY($%d)", len(args))
	}
	var middle string
	if by == UsageByContour && !f.needsMap() {
		middle = `sess AS (
			SELECT per.*, s.contour, s.agent, s.cwd,
			       ''::text AS project, ''::text AS path, ''::text AS project_session
			  FROM per JOIN usage_sessions s USING (session_id)` + contourCond + `
		)`
	} else {
		mapConds := "true"
		if f.Group != "" {
			args = append(args, f.Group)
			mapConds += fmt.Sprintf(" AND dirs.grp_id::text = $%d", len(args))
		}
		if f.Project != "" {
			args = append(args, f.Project)
			mapConds += fmt.Sprintf(" AND dirs.path = $%d", len(args))
		}
		if f.Outside {
			mapConds += " AND dirs.project IS NULL"
		}
		middle = `scoped AS (
			SELECT per.*, s.contour, s.agent, s.cwd,
			       coalesce(nullif(s.checkout, ''), s.cwd) AS dir
			  FROM per JOIN usage_sessions s USING (session_id)` + contourCond + `
		),
		dirs AS (
			SELECT d.dir, m.project, m.project_session, m.grp, m.grp_id, m.path
			  FROM (SELECT DISTINCT dir FROM scoped) d` + mapLookupSQL + `
		),
		sess AS (
			SELECT sc.*, dirs.project, dirs.project_session, dirs.grp, dirs.grp_id, dirs.path
			  FROM scoped sc JOIN dirs ON dirs.dir = sc.dir
			 WHERE ` + mapConds + `
		)`
	}
	args = append(args, limit)
	rows, err := pool.Query(ctx, fmt.Sprintf(`
		WITH per AS (
			SELECT u.session_id,`+usageSumsAs+`,
			       coalesce(sum(u.input_tokens + u.cache_read + u.cache_creation)
			                FILTER (WHERE u.agent <> ''), 0)::bigint AS sub_inbound
			  FROM usage_1h u
			 WHERE %s
			 GROUP BY 1
		),
		%s
		SELECT `+key+` AS k, min(`+label+`) AS name, min(sess.contour) AS contour,
		       bool_and(sess.project IS NULL) AS outside,
		       sum(sess.answers)::bigint, sum(sess.input)::bigint, sum(sess.output)::bigint,
		       sum(sess.cache_read)::bigint, sum(sess.cache_creation)::bigint,
		       sum(sess.cache_1h)::bigint, sum(sess.cache_5m)::bigint, sum(sess.thinking)::bigint,
		       sum(sess.inbound)::bigint,
		       count(*)::bigint, coalesce(min(sess.path), ''), sum(sess.sub_inbound)::bigint,
		       min(sess.agent), coalesce(min(sess.project_session), '')
		  FROM sess
		 GROUP BY 1
		 ORDER BY sum(sess.inbound) DESC, 1
		 LIMIT $%d`, perWhere, middle, len(args)), planEachTime(args)...)
	if err != nil {
		return nil, fmt.Errorf("usage breakdown: %w", Unavailable(err))
	}
	defer rows.Close()

	out := []UsageSlice{}
	for rows.Next() {
		var sl UsageSlice
		var project, agent, projectSession string
		if err := rows.Scan(&sl.Key, &sl.Label, &sl.Contour, &sl.Outside,
			&sl.Answers, &sl.Input, &sl.Output, &sl.CacheRead, &sl.CacheCreation,
			&sl.Cache1h, &sl.Cache5m, &sl.Thinking, &sl.Inbound, &sl.Sessions, &project, &sl.SubInbound,
			&agent, &projectSession); err != nil {
			return nil, fmt.Errorf("usage breakdown: %w", Unavailable(err))
		}
		if by == UsageBySession {
			sl.Project = project
			sl.Agent = agent
			sl.ProjectSession = projectSession
		}
		sl.fillHit()
		out = append(out, sl)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage breakdown: %w", Unavailable(err))
	}
	if by == UsageByProject || by == UsageByGroup {
		out = withOutside(out)
	}
	return out, nil
}

func withOutside(rows []UsageSlice) []UsageSlice {
	out := make([]UsageSlice, 0, len(rows)+1)
	outside := UsageSlice{Outside: true}
	for _, r := range rows {
		if r.Outside {
			outside = r
			continue
		}
		out = append(out, r)
	}
	return append(out, outside)
}

// UsageModelSlice is one model's share.
type UsageModelSlice struct {
	Model string `json:"model"`
	UsageTotals
}

// UsageModelsFor returns the models and the "main session / subagents" split.
func (s *Store) UsageModelsFor(ctx context.Context, f UsageFilter) ([]UsageModelSlice, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	cte, from, where, args := f.scope("usage_1h", "u")
	query := "SELECT u.model," + usageSums + `
		  FROM ` + from + `
		 WHERE ` + where + `
		 GROUP BY 1 ORDER BY sum(u.input_tokens + u.cache_read + u.cache_creation) DESC`
	if cte != "" {
		query = "WITH" + cte + " " + query
	}
	rows, err := pool.Query(ctx, query, planEachTime(args)...)
	if err != nil {
		return nil, fmt.Errorf("usage models: %w", Unavailable(err))
	}
	defer rows.Close()

	out := []UsageModelSlice{}
	for rows.Next() {
		var m UsageModelSlice
		if err := rows.Scan(&m.Model, &m.Answers, &m.Input, &m.Output, &m.CacheRead,
			&m.CacheCreation, &m.Cache1h, &m.Cache5m, &m.Thinking, &m.Inbound); err != nil {
			return nil, fmt.Errorf("usage models: %w", Unavailable(err))
		}
		m.fillHit()
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage models: %w", Unavailable(err))
	}
	return out, nil
}

// UsageToolRowTop is a row of the tools top.
type UsageToolRowTop struct {
	Tool   string `json:"tool"`
	Calls  int64  `json:"calls"`
	Errors int64  `json:"errors"`
}

// UsageTools is the tools top plus what did not fit into it.
type UsageTools struct {
	Top       []UsageToolRowTop `json:"top"`
	RestNames int               `json:"restNames"`
	RestCalls int64             `json:"restCalls"`
	Calls     int64             `json:"calls"`
	Errors    int64             `json:"errors"`
}

// UsageToolsFor returns the tools top for the period.
func (s *Store) UsageToolsFor(ctx context.Context, f UsageFilter, limit int) (UsageTools, error) {
	var out UsageTools
	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	if limit <= 0 {
		limit = 5
	}
	cte, from, where, args := f.scope("usage_tools_1h", "t")
	query := `SELECT t.tool, sum(t.calls)::bigint, sum(t.errors)::bigint
		  FROM ` + from + `
		 WHERE ` + where + `
		 GROUP BY 1 ORDER BY 2 DESC, 1`
	if cte != "" {
		query = "WITH" + cte + " " + query
	}
	rows, err := pool.Query(ctx, query, planEachTime(args)...)
	if err != nil {
		return out, fmt.Errorf("usage tools: %w", Unavailable(err))
	}
	defer rows.Close()

	out.Top = []UsageToolRowTop{}
	for rows.Next() {
		var t UsageToolRowTop
		if err := rows.Scan(&t.Tool, &t.Calls, &t.Errors); err != nil {
			return out, fmt.Errorf("usage tools: %w", Unavailable(err))
		}
		out.Calls += t.Calls
		out.Errors += t.Errors
		if len(out.Top) < limit {
			out.Top = append(out.Top, t)
			continue
		}
		out.RestNames++
		out.RestCalls += t.Calls
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("usage tools: %w", Unavailable(err))
	}
	return out, nil
}

// UsageContours reports which contours exist in what was collected.
func (s *Store) UsageContours(ctx context.Context) ([]string, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT contour FROM usage_sessions ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("usage contours: %w", Unavailable(err))
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("usage contours: %w", Unavailable(err))
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UsageScanAt reports when the last collection ran and how many files it covers.
func (s *Store) UsageScanAt(ctx context.Context) (time.Time, int, error) {
	pool, err := s.Pool()
	if err != nil {
		return time.Time{}, 0, err
	}
	var at *time.Time
	var files int
	err = pool.QueryRow(ctx, `
		SELECT max(scanned_at), count(*)::int FROM usage_scan WHERE missing_at IS NULL`).
		Scan(&at, &files)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("last usage scan: %w", Unavailable(err))
	}
	if at == nil {
		return time.Time{}, files, nil
	}
	return at.UTC(), files, nil
}
