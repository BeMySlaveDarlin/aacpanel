package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	showcaseHome = "7c1f0e2d-0000-4000-8000-00000000000%d"
	showcaseHour = "2026-09-10T10:00:00Z"
)

func showcaseID(n int) string { return fmt.Sprintf(showcaseHome, n) }

func TestUsageProjectsSumUpToTheContourPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(1), "probe", "/opt/probe/panel", 100, 10)
	seedSession(t, ctx, pool, showcaseID(2), "probe", "/opt/probe/panel/web", 200, 20)
	seedSession(t, ctx, pool, showcaseID(3), "probe", "/tmp/scratchpad", 40, 4)

	f := showcaseFilter()
	rows, err := s.UsageBreakdownFor(ctx, f, UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown by project: %v", err)
	}
	var total int64
	for _, r := range rows {
		total += r.Input
	}
	byContour, err := s.UsageBreakdownFor(ctx, f, UsageByContour, 0)
	if err != nil {
		t.Fatalf("the breakdown by contour: %v", err)
	}
	if len(byContour) != 1 || byContour[0].Input != total {
		t.Fatalf("%d by project, %+v by contour — the sums must add up", total, byContour)
	}
	last := rows[len(rows)-1]
	if !last.Outside {
		t.Fatalf("the last row is %+v, and it must be \"outside the map\"", last)
	}
	if last.Input != 40 {
		t.Errorf("%d tokens outside the map, wanted 40 — the scratchpad's usage", last.Input)
	}
}

func TestUsageOutsideRowStandsEvenAtZeroPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(4), "probe", "/opt/probe/panel", 100, 10)

	rows, err := s.UsageBreakdownFor(ctx, showcaseFilter(), UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown: %v", err)
	}
	last := rows[len(rows)-1]
	if !last.Outside {
		t.Fatalf("the last row is %+v, wanted \"outside the map\" as a zero row", last)
	}
	if last.Label != "" {
		t.Errorf("label %q — the server does not draw it, it has a flag for that", last.Label)
	}
	if last.Input != 0 {
		t.Errorf("%d tokens outside the map, yet there is nothing outside the map", last.Input)
	}
}

func TestUsageProjectTakesTheLongestPrefixPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(5), "probe", "/opt/probe/panel/web/src", 100, 10)

	rows, err := s.UsageBreakdownFor(ctx, showcaseFilter(), UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown: %v", err)
	}
	for _, r := range rows {
		if r.Outside {
			continue
		}
		if r.Key != "/opt/probe/panel/web" {
			t.Fatalf("project %q, wanted the longest matching prefix", r.Key)
		}
	}
}

func TestUsageFiltersAreCountedOnTheServerPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(6), "probe", "/opt/probe/panel", 100, 10)
	seedSession(t, ctx, pool, showcaseID(7), "probe", "/tmp/scratchpad", 40, 4)

	all, err := s.UsageSummaryFor(ctx, showcaseFilter())
	if err != nil {
		t.Fatalf("the summary: %v", err)
	}
	if all.Input != 140 {
		t.Fatalf("input without a filter is %d, wanted 140", all.Input)
	}

	f := showcaseFilter()
	f.Project = "/opt/probe/panel"
	one, err := s.UsageSummaryFor(ctx, f)
	if err != nil {
		t.Fatalf("the summary by project: %v", err)
	}
	if one.Input != 100 {
		t.Errorf("input by project is %d, wanted 100: the filter must be applied here", one.Input)
	}

	f = showcaseFilter()
	f.Outside = true
	outside, err := s.UsageSummaryFor(ctx, f)
	if err != nil {
		t.Fatalf("the summary outside the map: %v", err)
	}
	if outside.Input != 40 {
		t.Errorf("input outside the map is %d, wanted 40", outside.Input)
	}
}

func TestUsageCacheHitUsesTheFullDenominatorPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedSession(t, ctx, pool, showcaseID(8), "probe", "/tmp/cache", 10, 1)
	mustExec(t, ctx, pool, `UPDATE usage_1h SET cache_read = 700, cache_creation = 290
	                         WHERE session_id = $1`, showcaseID(8))

	sum, err := s.UsageSummaryFor(ctx, showcaseFilter())
	if err != nil {
		t.Fatalf("the summary: %v", err)
	}
	if got := sum.Hit; got < 0.69 || got > 0.71 {
		t.Errorf("cache efficiency %.3f, wanted about 0.70 — the denominator covers the whole input", got)
	}
}

func TestUsageDaySeriesCutsDaysInTheZonePG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedSession(t, ctx, pool, showcaseID(9), "probe", "/tmp/zone", 10, 1)
	mustExec(t, ctx, pool, `UPDATE usage_1h SET bucket = $2 WHERE session_id = $1`,
		showcaseID(9), time.Date(2026, 9, 10, 22, 0, 0, 0, time.UTC))

	f := showcaseFilter()
	f.Zone = "Asia/Tokyo"
	points, err := s.UsageSeriesFor(ctx, f, "day")
	if err != nil {
		t.Fatalf("the series by day: %v", err)
	}
	if len(points) != 1 {
		t.Fatalf("%d points, wanted one", len(points))
	}
	if got := points[0].At.UTC(); got.Day() != 10 || got.Hour() != 15 {
		t.Errorf("the day started at %s, wanted the 10th at 15:00 UTC — midnight of the 11th at +09", got)
	}
}

func TestUsageToolsKeepTheTailCountedPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedSession(t, ctx, pool, showcaseID(1), "probe", "/tmp/tools", 10, 1)
	for i, name := range []string{"Bash", "Read", "Edit", "Grep", "mcp__long__name"} {
		mustExec(t, ctx, pool, `
			INSERT INTO usage_tools_1h (session_id, bucket, agent, tool, calls, errors)
			VALUES ($1, $2, '', $3, $4, 1)`,
			showcaseID(1), showcaseHour, name, 100-i*10)
	}

	tools, err := s.UsageToolsFor(ctx, showcaseFilter(), 2)
	if err != nil {
		t.Fatalf("the tools: %v", err)
	}
	if len(tools.Top) != 2 || tools.Top[0].Tool != "Bash" {
		t.Fatalf("top %+v, wanted two names with Bash in front", tools.Top)
	}
	if tools.RestNames != 3 {
		t.Errorf("%d names in the tail, wanted three", tools.RestNames)
	}
	if tools.Calls != 400 {
		t.Errorf("%d calls in all, wanted 400 — over every name, not over the shown ones", tools.Calls)
	}
}

func TestUsageOutsideExpandsToDirectoriesPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(2), "probe", "/tmp/scratchpad", 40, 4)
	seedSession(t, ctx, pool, showcaseID(3), "probe", "/root", 10, 1)

	f := showcaseFilter()
	f.Outside = true
	rows, err := s.UsageBreakdownFor(ctx, f, UsageByCWD, 0)
	if err != nil {
		t.Fatalf("the expansion: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("%d directories, wanted two: %+v", len(rows), rows)
	}
	if rows[0].Key != "/tmp/scratchpad" {
		t.Errorf("%q came first, wanted the most expensive directory", rows[0].Key)
	}
}

func TestUsageWithoutFilterAnswersPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(1), "probe", "/opt/probe/panel", 100, 10)

	f := showcaseFilter()
	f.Contours = nil

	if _, err := s.UsageSummaryFor(ctx, f); err != nil {
		t.Errorf("the summary without a filter: %v", err)
	}
	if _, err := s.UsageSeriesFor(ctx, f, "hour"); err != nil {
		t.Errorf("the series without a filter: %v", err)
	}
	if _, err := s.UsageSeriesFor(ctx, f, "day"); err != nil {
		t.Errorf("the daily series without a filter: %v", err)
	}
	if _, err := s.UsageModelsFor(ctx, f); err != nil {
		t.Errorf("the models without a filter: %v", err)
	}
	if _, err := s.UsageToolsFor(ctx, f, 5); err != nil {
		t.Errorf("the tools without a filter: %v", err)
	}
	if _, err := s.UsageBreakdownFor(ctx, f, UsageByProject, 0); err != nil {
		t.Errorf("the breakdown without a filter: %v", err)
	}
}

func TestUsageSubShareCountsTheWholeInboundPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedSession(t, ctx, pool, showcaseID(1), "probe", "/tmp/fan-out", 10, 100)
	mustExec(t, ctx, pool, `
		INSERT INTO usage_1h (session_id, bucket, model, agent, answers,
		                      input_tokens, output_tokens, cache_read)
		VALUES ($1, $2, 'claude-opus-5', 'agent-A', 3, 90, 900, 9900)`,
		showcaseID(1), showcaseHour)

	sum, err := s.UsageSummaryFor(ctx, showcaseFilter())
	if err != nil {
		t.Fatalf("the summary: %v", err)
	}
	if sum.Inbound != 10000 {
		t.Fatalf("total input %d, wanted 10000 — the input plus the cache", sum.Inbound)
	}
	if got := sum.SubShareIn(); got < 0.98 || got > 1.0 {
		t.Errorf("the subagents' share of the input is %.3f, wanted 0.99 — against the whole input, not against the column", got)
	}
	byColumn := float64(sum.Sub.Input) / float64(sum.Input)
	if byColumn > 0.95 {
		t.Fatalf("the probe is built wrong: by the column the share is %.2f, and it has to differ from the total one", byColumn)
	}
}

func TestUsageQueriesAskForAFreshPlan(t *testing.T) {
	src, err := os.ReadFile("usageq.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.Contains(line, "...)") || strings.Contains(line, "planEachTime") {
			continue
		}
		if strings.Contains(line, "pgx.QueryExecModeExec") {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		t.Errorf("the query goes out without planEachTime; from the sixth execution it will cost twice as much:\n%s",
			strings.TrimSpace(line))
	}
}

func TestUsageBreakdownOrdersByTheNumberItShowsPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(1), "probe", "/opt/probe/panel", 1000, 10)
	seedSession(t, ctx, pool, showcaseID(2), "probe", "/opt/probe/panel/web", 10, 10)
	mustExec(t, ctx, pool, `UPDATE usage_1h SET cache_read = 100000 WHERE session_id = $1`,
		showcaseID(2))

	rows, err := s.UsageBreakdownFor(ctx, showcaseFilter(), UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("%d rows, wanted two projects and \"outside the map\"", len(rows))
	}
	if rows[0].Key != "/opt/probe/panel/web" {
		t.Errorf("%q came first, yet the largest by total input is the web: it has a hundred thousand of cache",
			rows[0].Key)
	}
	if got := rows[0].Inbound; got != 100010 {
		t.Errorf("the first row's total input is %d, wanted 100010 — the input plus the cache", got)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Inbound > rows[i-1].Inbound {
			t.Fatalf("row %d (%d) is larger than the previous one (%d) — the order is not the one in the numbers",
				i, rows[i].Inbound, rows[i-1].Inbound)
		}
	}
}

func TestUsageModelsOrderByTheWholeInboundPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedSession(t, ctx, pool, showcaseID(3), "probe", "/tmp/models", 1000, 10)
	mustExec(t, ctx, pool, `
		INSERT INTO usage_1h (session_id, bucket, model, agent, answers,
		                      input_tokens, output_tokens, cache_read)
		VALUES ($1, $2, 'claude-sonnet-5', '', 1, 10, 10, 100000)`,
		showcaseID(3), showcaseHour)

	models, err := s.UsageModelsFor(ctx, showcaseFilter())
	if err != nil {
		t.Fatalf("the models: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("%d models, wanted two", len(models))
	}
	if models[0].Model != "claude-sonnet-5" {
		t.Errorf("%q came first, yet the largest by total input is sonnet: it has a hundred thousand of cache",
			models[0].Model)
	}
	if models[0].Inbound <= models[1].Inbound {
		t.Errorf("total input %d against %d — the order is not the one in the numbers",
			models[0].Inbound, models[1].Inbound)
	}
}

func TestUsageHitArrivesReadyInEveryRowPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	seedSession(t, ctx, pool, showcaseID(4), "probe", "/opt/probe/panel", 10, 10)
	mustExec(t, ctx, pool, `UPDATE usage_1h SET cache_read = 700, cache_creation = 290
	                         WHERE session_id = $1`, showcaseID(4))

	want := 700.0 / 1000.0
	near := func(name string, got float64) {
		t.Helper()
		if got < want-0.01 || got > want+0.01 {
			t.Errorf("%s: cache efficiency %.3f, wanted %.2f — the denominator covers the whole input",
				name, got, want)
		}
	}

	sum, err := s.UsageSummaryFor(ctx, showcaseFilter())
	if err != nil {
		t.Fatalf("the summary: %v", err)
	}
	near("the summary", sum.Hit)

	points, err := s.UsageSeriesFor(ctx, showcaseFilter(), "hour")
	if err != nil || len(points) == 0 {
		t.Fatalf("the series: %v", err)
	}
	near("a point of the series", points[0].Hit)

	rows, err := s.UsageBreakdownFor(ctx, showcaseFilter(), UsageByProject, 0)
	if err != nil || len(rows) == 0 {
		t.Fatalf("the breakdown: %v", err)
	}
	near("a breakdown row", rows[0].Hit)

	models, err := s.UsageModelsFor(ctx, showcaseFilter())
	if err != nil || len(models) == 0 {
		t.Fatalf("the models: %v", err)
	}
	near("a model row", models[0].Hit)
}

func showcaseFilter() UsageFilter {
	return UsageFilter{
		From:     time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		To:       time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		Contours: []string{"probe"},
	}
}

func showcase(t *testing.T) (context.Context, *Store, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)

	s := sharedStore(t)
	pool := mustPool(t, s)

	wipe := func() {
		clean := context.Background()
		mustExec(t, clean, pool, `DELETE FROM usage_sessions WHERE session_id::text LIKE '7c1f0e2d-%'`)
		mustExec(t, clean, pool, `
			DELETE FROM profile_projects WHERE group_id IN (
				SELECT g.id FROM profile_groups g JOIN profiles p ON p.id = g.profile_id
				 WHERE p.name = 'probe')`)
		mustExec(t, clean, pool, `DELETE FROM profiles WHERE name = 'probe'`)
	}
	wipe()
	t.Cleanup(wipe)
	return ctx, s, pool
}

func seedMap(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var profile, group int
	err := pool.QueryRow(ctx, `
		INSERT INTO profiles (name, config_dir) VALUES ('probe', '/home/probe/.claude')
		RETURNING id`).Scan(&profile)
	if err != nil {
		t.Fatalf("the profile: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO profile_groups (profile_id, name) VALUES ($1, 'Probes') RETURNING id`,
		profile).Scan(&group)
	if err != nil {
		t.Fatalf("the group: %v", err)
	}
	for name, path := range map[string]string{
		"panel": "/opt/probe/panel",
		"web":   "/opt/probe/panel/web",
	} {
		mustExec(t, ctx, pool, `
			INSERT INTO profile_projects (group_id, name, path) VALUES ($1, $2, $3)`,
			group, name, path)
	}
}

func seedSession(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id, contour, cwd string, in, out int64) {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO usage_sessions (session_id, contour, cwd, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $4)`, id, contour, cwd, showcaseHour)
	mustExec(t, ctx, pool, `
		INSERT INTO usage_events_1h (session_id, bucket, agent, messages, compacts, interrupts)
		VALUES ($1, $2, '', 4, 1, 1)`, id, showcaseHour)
	mustExec(t, ctx, pool, `
		INSERT INTO usage_1h (session_id, bucket, model, agent, answers, input_tokens, output_tokens)
		VALUES ($1, $2, 'claude-opus-5', '', 2, $3, $4)`, id, showcaseHour, in, out)
}

func mustExec(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("seeding the data: %v", err)
	}
}

// seedProfile puts one profile with one group and its projects on the map, and
// returns the id of the group.
func seedProfile(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	name, configDir, prefix, group string, projects map[string]string) int {
	t.Helper()
	var profile, groupID int
	err := pool.QueryRow(ctx, `
		INSERT INTO profiles (name, config_dir, prefix) VALUES ($1, $2, $3) RETURNING id`,
		name, configDir, prefix).Scan(&profile)
	if err != nil {
		t.Fatalf("the profile %s: %v", name, err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO profile_groups (profile_id, name) VALUES ($1, $2) RETURNING id`,
		profile, group).Scan(&groupID)
	if err != nil {
		t.Fatalf("the group %s: %v", group, err)
	}
	for project, path := range projects {
		mustExec(t, ctx, pool, `
			INSERT INTO profile_projects (group_id, name, path) VALUES ($1, $2, $3)`,
			groupID, project, path)
	}
	// The database outlives the test: what a test puts on the map it takes off
	// again, or the next one fails on a name that is already taken.
	t.Cleanup(func() {
		clean := context.Background()
		mustExec(t, clean, pool, `DELETE FROM profile_projects WHERE group_id = $1`, groupID)
		mustExec(t, clean, pool, `DELETE FROM profile_groups WHERE id = $1`, groupID)
		mustExec(t, clean, pool, `DELETE FROM profiles WHERE id = $1`, profile)
	})
	return groupID
}

// contourFilter is showcaseFilter for the contours a test seeds itself.
func contourFilter(contours ...string) UsageFilter {
	f := showcaseFilter()
	f.Contours = contours
	return f
}

// The contour of a session is the name the machine gives the account, and the
// profile of the map is the name a person gave it. They are different words,
// and a session placed by name landed outside the map — which is where two
// thirds of this host used to end up.
func TestUsagePlacesASessionWhoseContourIsNotTheProfileNamePG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedProfile(t, ctx, pool, "Clients", "/home/probe/.claude-profiles/globex", "/opt/globex",
		"Backend", map[string]string{"shop": "/opt/globex/shop"})
	seedSession(t, ctx, pool, showcaseID(1), "globex", "/opt/globex/shop", 100, 10)
	seedSession(t, ctx, pool, showcaseID(2), "globex", "/tmp/worktree", 40, 4)

	rows, err := s.UsageBreakdownFor(ctx, contourFilter("globex"), UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown by project: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("%d rows, wanted the project and the row outside the map: %+v", len(rows), rows)
	}
	if rows[0].Label != "shop" || rows[0].Input != 100 {
		t.Errorf("the first row is %+v, wanted shop with its 100 tokens", rows[0])
	}
	if !rows[len(rows)-1].Outside || rows[len(rows)-1].Input != 40 {
		t.Errorf("outside the map: %+v, wanted the 40 tokens of the worktree and nothing else",
			rows[len(rows)-1])
	}
}

// A session run in a git worktree beside its repository is placed by the
// repository the agent found for it; without one the worktree is outside.
func TestUsagePlacesAWorktreeSessionByItsRepositoryPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedProfile(t, ctx, pool, "Clients", "/home/probe/.claude-profiles/globex", "/opt/globex",
		"Backend", map[string]string{"shop": "/opt/globex/shop"})
	seedSession(t, ctx, pool, showcaseID(1), "globex", "/opt/globex/shop", 100, 10)
	seedSession(t, ctx, pool, showcaseID(2), "globex", "/opt/globex/worktrees/shop-fix/web", 40, 4)
	seedSession(t, ctx, pool, showcaseID(3), "globex", "/opt/globex/worktrees/gone", 7, 1)
	mustExec(t, ctx, pool, `UPDATE usage_sessions SET checkout = '/opt/globex/shop' WHERE session_id = $1`, showcaseID(2))

	rows, err := s.UsageBreakdownFor(ctx, contourFilter("globex"), UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown by project: %v", err)
	}
	if len(rows) != 2 || rows[0].Label != "shop" || rows[0].Input != 140 {
		t.Fatalf("the project rows are %+v, wanted shop with its own 100 and the worktree's 40", rows)
	}
	if last := rows[len(rows)-1]; !last.Outside || last.Input != 7 {
		t.Errorf("outside the map: %+v, wanted the 7 tokens of the worktree with no repository", last)
	}
}

// Two profiles may each have a group called Common, and they are two groups:
// keyed by name they would be added up into one row belonging to neither.
func TestUsageKeepsTwoGroupsOfTheSameNameApartPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	globex := seedProfile(t, ctx, pool, "Clients", "/home/probe/.claude-profiles/globex", "/opt/globex",
		"Common", map[string]string{"api": "/opt/globex/api"})
	acme := seedProfile(t, ctx, pool, "The client", "/home/probe/.claude-profiles/acme", "/opt/acme",
		"Common", map[string]string{"api": "/opt/acme/api"})
	seedSession(t, ctx, pool, showcaseID(3), "globex", "/opt/globex/api", 100, 10)
	seedSession(t, ctx, pool, showcaseID(4), "acme", "/opt/acme/api", 200, 20)

	rows, err := s.UsageBreakdownFor(ctx, contourFilter("globex", "acme"), UsageByGroup, 0)
	if err != nil {
		t.Fatalf("the breakdown by group: %v", err)
	}
	named := map[string]int64{}
	for _, r := range rows {
		if r.Outside {
			continue
		}
		named[r.Key] = r.Input
	}
	if len(named) != 2 {
		t.Fatalf("%d groups, wanted two of the same name apart: %+v", len(named), rows)
	}
	if named[fmt.Sprint(globex)] != 100 || named[fmt.Sprint(acme)] != 200 {
		t.Errorf("groups %+v — each keeps the usage of its own profile", named)
	}

	// And the filter of a group reaches one of them, not both.
	f := contourFilter("globex", "acme")
	f.Group = fmt.Sprint(acme)
	one, err := s.UsageBreakdownFor(ctx, f, UsageByProject, 0)
	if err != nil {
		t.Fatalf("the breakdown inside a group: %v", err)
	}
	if len(one) != 2 || one[0].Label != "api" || one[0].Input != 200 {
		t.Errorf("inside the group of the client: %+v, wanted its api alone", one)
	}
}

func TestUsageFiltersWithoutMapMatchAllMethodsPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	profID := 0
	if err := pool.QueryRow(ctx, `SELECT id FROM profiles WHERE name = 'probe'`).Scan(&profID); err != nil {
		t.Fatal(err)
	}
	var acc1, acc2 int
	if err := pool.QueryRow(ctx, `INSERT INTO accounts (profile_id, agent, name) VALUES ($1, 'claude', 'u1') RETURNING id`, profID).Scan(&acc1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO accounts (profile_id, agent, name) VALUES ($1, 'claude', 'u2') RETURNING id`, profID).Scan(&acc2); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		clean := context.Background()
		_, _ = pool.Exec(clean, `DELETE FROM account_spans WHERE account_id IN ($1, $2)`, acc1, acc2)
		_, _ = pool.Exec(clean, `DELETE FROM accounts WHERE id IN ($1, $2)`, acc1, acc2)
	})

	seedSession(t, ctx, pool, showcaseID(1), "probe", "/opt/probe/panel", 100, 10)
	seedSession(t, ctx, pool, showcaseID(2), "other", "/opt/probe/panel/web", 200, 20)
	seedSession(t, ctx, pool, showcaseID(3), "probe", "/tmp/outside-u", 40, 4)
	mustExec(t, ctx, pool, `UPDATE usage_sessions SET checkout = '/opt/probe/panel' WHERE session_id = $1`, showcaseID(3))
	seedSession(t, ctx, pool, showcaseID(4), "other", "/tmp/really-out", 30, 3)

	hour, _ := time.Parse(time.RFC3339, showcaseHour)
	for _, span := range []struct {
		acc int
		sid string
	}{{acc1, showcaseID(1)}, {acc1, showcaseID(3)}, {acc2, showcaseID(2)}} {
		mustExec(t, ctx, pool, `INSERT INTO account_spans (account_id, conversation, session, since, until) VALUES ($1, $2, 's', $3, $4)`,
			span.acc, span.sid, hour, hour.Add(time.Hour))
	}
	mustExec(t, ctx, pool, `INSERT INTO usage_tools_1h (session_id, bucket, agent, tool, calls, errors) VALUES ($1, $2, '', 'Read', 5, 0), ($3, $2, '', 'Bash', 9, 1)`,
		showcaseID(1), showcaseHour, showcaseID(2))

	base := UsageFilter{
		From: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
	}
	cases := []struct {
		name      string
		f         UsageFilter
		wantInput int64
		wantCalls int64
		wantSess  int64
	}{
		{"empty", base, 370, 14, 4},
		{"account only", func() UsageFilter { f := base; f.Account = acc1; return f }(), 140, 5, 2},
		{"contour only", func() UsageFilter { f := base; f.Contours = []string{"other"}; return f }(), 230, 9, 2},
		{"session only", func() UsageFilter { f := base; f.Session = showcaseID(2); return f }(), 200, 9, 1},
		{"invalid session", func() UsageFilter { f := base; f.Session = "not-a-uuid"; return f }(), 0, 0, 0},
		{"contour + account", func() UsageFilter { f := base; f.Contours = []string{"probe"}; f.Account = acc2; return f }(), 0, 0, 0},
		{"outside map", func() UsageFilter { f := base; f.Outside = true; return f }(), 30, 0, 1},
		{"project + account", func() UsageFilter { f := base; f.Project = "/opt/probe/panel"; f.Account = acc1; return f }(), 140, 5, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum, err := s.UsageSummaryFor(ctx, tc.f)
			if err != nil {
				t.Fatalf("summary: %v", err)
			}
			if sum.Input != tc.wantInput || sum.Sessions != tc.wantSess {
				t.Errorf("summary = (input=%d sessions=%d), want (%d %d)", sum.Input, sum.Sessions, tc.wantInput, tc.wantSess)
			}
			for _, step := range []string{"hour", "day"} {
				pts, err := s.UsageSeriesFor(ctx, tc.f, step)
				if err != nil {
					t.Fatalf("series %s: %v", step, err)
				}
				var got int64
				for _, p := range pts {
					got += p.Input
				}
				if got != tc.wantInput {
					t.Errorf("series %s input = %d, want %d", step, got, tc.wantInput)
				}
			}
			models, err := s.UsageModelsFor(ctx, tc.f)
			if err != nil {
				t.Fatalf("models: %v", err)
			}
			var mIn int64
			for _, m := range models {
				mIn += m.Input
			}
			if mIn != tc.wantInput {
				t.Errorf("models input = %d, want %d", mIn, tc.wantInput)
			}
			tools, err := s.UsageToolsFor(ctx, tc.f, 5)
			if err != nil {
				t.Fatalf("tools: %v", err)
			}
			if tools.Calls != tc.wantCalls {
				t.Errorf("tools calls = %d, want %d", tools.Calls, tc.wantCalls)
			}
			for _, by := range []string{UsageByContour, UsageByGroup, UsageByProject, UsageBySession, UsageByCWD} {
				rows, err := s.UsageBreakdownFor(ctx, tc.f, by, 0)
				if err != nil {
					t.Fatalf("breakdown %s: %v", by, err)
				}
				var bIn int64
				for _, r := range rows {
					bIn += r.Input
				}
				if bIn != tc.wantInput {
					t.Errorf("breakdown %s input = %d, want %d", by, bIn, tc.wantInput)
				}
			}
		})
	}

	// Verify non-map scope queries omit profile_projects entirely.
	fAcc := base
	fAcc.Account = acc1
	cte, frm, wh, args := fAcc.scope("usage_1h", "u")
	if cte != "" {
		t.Fatalf("scope for account-only returned CTE: %s", cte)
	}
	rows, err := pool.Query(ctx, "EXPLAIN SELECT count(*) FROM "+frm+" WHERE "+wh, planEachTime(args)...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if strings.Contains(plan.String(), "profile_projects") {
		t.Errorf("account-only scope touched profile_projects:\n%s", plan.String())
	}

	// Verify UsageBreakdownFor(by=contour) without map filters skips profile_projects.
	bdWhere, bdArgs := base.hourFilters("u", []any{base.From.UTC(), base.To.UTC()})
	bdRows, err := pool.Query(ctx, fmt.Sprintf(`EXPLAIN WITH per AS (SELECT u.session_id FROM usage_1h u WHERE %s GROUP BY 1), sess AS (SELECT per.*, s.contour, s.agent, s.cwd, ''::text AS project, ''::text AS path, ''::text AS project_session FROM per JOIN usage_sessions s USING (session_id)) SELECT sess.contour FROM sess GROUP BY 1`, bdWhere), planEachTime(bdArgs)...)
	if err != nil {
		t.Fatal(err)
	}
	defer bdRows.Close()
	var bdPlan strings.Builder
	for bdRows.Next() {
		var line string
		if err := bdRows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		bdPlan.WriteString(line)
		bdPlan.WriteByte('\n')
	}
	if strings.Contains(bdPlan.String(), "profile_projects") {
		t.Errorf("breakdown contour touched profile_projects:\n%s", bdPlan.String())
	}
}
