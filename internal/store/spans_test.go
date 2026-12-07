package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// seedAccount puts an account of claude on contour probe of seedMap.
func seedAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int {
	t.Helper()
	var id int
	if err := pool.QueryRow(ctx, `
		INSERT INTO accounts (profile_id, agent, name)
		SELECT id, 'claude', $1 FROM profiles WHERE name = 'probe' RETURNING id`, name).Scan(&id); err != nil {
		t.Fatalf("the account %s: %v", name, err)
	}
	return id
}

// seedHour puts the tokens a conversation spent in an hour.
func seedHour(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id, hour string, in int64) {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO usage_1h (session_id, bucket, model, agent, answers, input_tokens, output_tokens)
		VALUES ($1, $2, 'claude-opus-5', '', 1, $3, 0)`, id, hour, in)
}

func at(hm string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-09-10T"+hm+":00Z")
	if err != nil {
		panic(err)
	}
	return t
}

// The usage of an account is that of the hours each conversation ran on its
// home in, as the census saw them: a conversation that went on on another
// account leaves the old one the hours it ran there and none after, and a
// conversation never seen on the account is none of its usage. The hour of
// the move counts for both, the hour being the finest the tokens are kept
// by. The rows of the conversations name the session each ran under on the
// account and where the session went.
func TestTheUsageOfAnAccountIsTheHoursItsConversationsRanOnItPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	ev1, ev2 := seedAccount(t, ctx, pool, "ev1"), seedAccount(t, ctx, pool, "ev2")
	stay, moved, other := showcaseID(5), showcaseID(6), showcaseID(7)
	seedSession(t, ctx, pool, stay, "probe", "/opt/probe/panel", 100, 0)
	seedHour(t, ctx, pool, stay, "2026-09-10T11:00:00Z", 50)
	seedSession(t, ctx, pool, moved, "probe", "/opt/probe/panel/web", 200, 0)
	seedHour(t, ctx, pool, moved, "2026-09-10T12:00:00Z", 400)
	seedSession(t, ctx, pool, other, "probe", "/opt/probe/panel", 0, 0)
	seedHour(t, ctx, pool, other, "2026-09-10T11:00:00Z", 300)

	census := func(hm string, seen ...AccountSeen) {
		t.Helper()
		if err := s.KeepAccountSpans(ctx, at(hm), at(hm).Add(5*time.Second), seen); err != nil {
			t.Fatal(err)
		}
	}
	census("09:55", AccountSeen{stay, "wb-parser", ev1}, AccountSeen{moved, "infra", ev1})
	census("10:35", AccountSeen{stay, "wb-parser", ev1}, AccountSeen{moved, "infra", ev1})
	census("10:40", AccountSeen{stay, "wb-parser", ev1}, AccountSeen{moved, "infra", ev2}, AccountSeen{other, "lab", ev2})
	census("11:55", AccountSeen{stay, "wb-parser", ev1}, AccountSeen{moved, "infra", ev2}, AccountSeen{other, "lab", ev2})
	census("12:55", AccountSeen{moved, "infra", ev2})

	var spans int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_spans WHERE conversation = $1 AND account_id = $2
		AND since = $3 AND until = $4`, moved, ev1, at("09:55"), at("10:35").Add(5*time.Second)).Scan(&spans); err != nil || spans != 1 {
		t.Errorf("the span of the moved conversation on ev1 is not 09:55 to the census of 10:35 (%d, %v)", spans, err)
	}

	of := func(account int) UsageFilter {
		return UsageFilter{From: at("09:00"), To: at("13:00"), Account: account}
	}
	for _, c := range []struct {
		name     string
		account  int
		projects map[string]int64
		sessions map[string]int64
		inbound  int64
	}{
		{"ev1", ev1, map[string]int64{"panel": 150, "web": 200, "": 0}, map[string]int64{stay: 150, moved: 200}, 350},
		{"ev2", ev2, map[string]int64{"panel": 300, "web": 600, "": 0}, map[string]int64{other: 300, moved: 600}, 900},
	} {
		projects, err := s.UsageBreakdownFor(ctx, of(c.account), UsageByProject, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int64{}
		for _, r := range projects {
			got[r.Label] = r.Input
		}
		if len(got) != len(c.projects) || got["panel"] != c.projects["panel"] || got["web"] != c.projects["web"] {
			t.Errorf("%s spent %v by project, meant %v", c.name, got, c.projects)
		}
		sessions, err := s.UsageBreakdownFor(ctx, of(c.account), UsageBySession, 0)
		if err != nil {
			t.Fatal(err)
		}
		got = map[string]int64{}
		for _, r := range sessions {
			got[r.Key] = r.Input
		}
		if len(got) != len(c.sessions) {
			t.Errorf("%s spent %v by conversation, meant %v", c.name, got, c.sessions)
		}
		for key, want := range c.sessions {
			if got[key] != want {
				t.Errorf("%s: conversation %s spent %d, meant %d", c.name, key, got[key], want)
			}
		}
		sum, err := s.UsageSummaryFor(ctx, of(c.account))
		if err != nil || sum.Input != c.inbound {
			t.Errorf("%s spent %d in all (%v), meant %d", c.name, sum.Input, err, c.inbound)
		}
	}

	named, err := s.AccountSessions(ctx, ev1, []string{stay, moved, other})
	if err != nil {
		t.Fatal(err)
	}
	if got := named[stay]; got.Name != "wb-parser" || got.MovedTo != "" {
		t.Errorf("the session that stayed on ev1 reads %+v", got)
	}
	if got := named[moved]; got.Name != "infra" || got.MovedTo != "ev2" || !got.MovedAt.Equal(at("10:40")) {
		t.Errorf("the session that went to ev2 reads %+v", got)
	}
	if _, ok := named[other]; ok {
		t.Errorf("a conversation never on ev1 is named among its sessions: %+v", named[other])
	}
}

// A conversation seen again on the account it ran on before, after a span on
// another one, opens a span of its own there: the span it had in between
// stays the other account's.
func TestASpanGrowsOnlyWhileTheConversationStaysPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	ev1, ev2 := seedAccount(t, ctx, pool, "ev1"), seedAccount(t, ctx, pool, "ev2")
	conversation := showcaseID(8)
	for _, step := range []struct {
		hm      string
		account int
	}{{"10:00", ev1}, {"10:05", ev1}, {"10:10", ev2}, {"10:15", ev1}, {"10:20", ev1}} {
		if err := s.KeepAccountSpans(ctx, at(step.hm), at(step.hm).Add(5*time.Second),
			[]AccountSeen{{conversation, "lab", step.account}}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := pool.Query(ctx, `SELECT account_id, since, until FROM account_spans WHERE conversation = $1 ORDER BY since`,
		conversation)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type span struct {
		account     int
		since, till time.Time
	}
	var got []span
	for rows.Next() {
		var sp span
		if err := rows.Scan(&sp.account, &sp.since, &sp.till); err != nil {
			t.Fatal(err)
		}
		got = append(got, sp)
	}
	want := []span{
		{ev1, at("10:00"), at("10:05").Add(5 * time.Second)},
		{ev2, at("10:10"), at("10:10").Add(5 * time.Second)},
		{ev1, at("10:15"), at("10:20").Add(5 * time.Second)},
	}
	if len(got) != len(want) {
		t.Fatalf("the conversation has spans %+v, meant %+v", got, want)
	}
	for i := range want {
		if got[i].account != want[i].account || !got[i].since.Equal(want[i].since) || !got[i].till.Equal(want[i].till) {
			t.Errorf("span %d is %+v, meant %+v", i, got[i], want[i])
		}
	}
}

// A row of the breakdown says what of its inbound the subagents took, as the
// summary counts them, so the card of an account tells the subagents apart
// from the sessions that ran them.
func TestABreakdownRowTellsTheSubagentsApartPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	id := showcaseID(9)
	seedSession(t, ctx, pool, id, "probe", "/opt/probe/panel", 100, 0)
	mustExec(t, ctx, pool, `
		INSERT INTO usage_1h (session_id, bucket, model, agent, answers, input_tokens, cache_read)
		VALUES ($1, $2, 'claude-opus-5', 'a1', 1, 30, 10)`, id, showcaseHour)
	rows, err := s.UsageBreakdownFor(ctx, showcaseFilter(), UsageBySession, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Inbound != 140 || rows[0].SubInbound != 40 {
		t.Errorf("the conversation reads %+v, meant 140 inbound of which the subagents took 40", rows)
	}
}

func seedAgentAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, agent, name string) int {
	t.Helper()
	var id int
	if err := pool.QueryRow(ctx, `
		INSERT INTO accounts (profile_id, agent, name)
		SELECT id, $1, $2 FROM profiles WHERE name = 'probe' RETURNING id`, agent, name).Scan(&id); err != nil {
		t.Fatalf("the %s account %s: %v", agent, name, err)
	}
	return id
}

// Codex conversations store agent="codex" in usage_sessions, count tokens per
// thread and per codex account through account_spans, and do not cross-match
// moved sessions against claude accounts that share a session name.
func TestCodexAccountUsageAndCrossAgentIsolationPG(t *testing.T) {
	ctx, s, pool := showcase(t)
	seedMap(t, ctx, pool)
	cl1 := seedAgentAccount(t, ctx, pool, "claude", "cl1")
	cx1 := seedAgentAccount(t, ctx, pool, "codex", "cx1")
	cx2 := seedAgentAccount(t, ctx, pool, "codex", "cx2")

	const (
		cxStay  = "7c1f0e2d-0000-4000-8000-0000000000a1"
		cxMoved = "7c1f0e2d-0000-4000-8000-0000000000a2"
		clSame  = "7c1f0e2d-0000-4000-8000-0000000000a3"
	)
	for _, f := range []UsageFile{
		{
			Session: UsageSession{SessionID: cxStay, Agent: "codex", Contour: "probe", CWD: "/opt/probe/panel"},
			Rows: []UsageRow{
				{Bucket: at("10:00"), Model: "gpt-5.4", Agent: "", Answers: 1, InputTokens: 300, CacheRead: 100, OutputTokens: 40},
				{Bucket: at("10:00"), Model: "gpt-5.4", Agent: "sub-1", AgentKind: "explorer", Answers: 1, InputTokens: 50, CacheRead: 50, OutputTokens: 10},
			},
			Scan:    UsageScanPoint{Path: "/cx/stay.jsonl", Contour: "probe", Inode: 1, Size: 10},
			Rewrite: true,
			Agents:  []string{"", "sub-1"},
		},
		{
			Session: UsageSession{SessionID: cxMoved, Agent: "codex", Contour: "probe", CWD: "/opt/probe/panel/web"},
			Rows: []UsageRow{
				{Bucket: at("10:00"), Model: "gpt-5.4", Agent: "", Answers: 1, InputTokens: 200, OutputTokens: 20},
				{Bucket: at("11:00"), Model: "gpt-5.4", Agent: "", Answers: 1, InputTokens: 600, OutputTokens: 60},
			},
			Scan:    UsageScanPoint{Path: "/cx/moved.jsonl", Contour: "probe", Inode: 2, Size: 10},
			Rewrite: true,
			Agents:  []string{""},
		},
	} {
		if err := s.WriteUsageFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	seedSession(t, ctx, pool, clSame, "probe", "/opt/probe/panel", 999, 0)

	census := func(hm string, seen ...AccountSeen) {
		t.Helper()
		if err := s.KeepAccountSpans(ctx, at(hm), at(hm).Add(5*time.Second), seen); err != nil {
			t.Fatal(err)
		}
	}
	// Both claude (cl1) and codex (cx1) run a session named "panel", with claude
	// seen later than codex: codex's "panel" must NOT look moved to cl1.
	census("10:05", AccountSeen{cxStay, "panel", cx1}, AccountSeen{cxMoved, "web-refactor", cx1})
	census("11:05", AccountSeen{cxMoved, "web-refactor", cx2})
	census("11:30", AccountSeen{clSame, "panel", cl1})

	rows, err := s.UsageBreakdownFor(ctx, UsageFilter{From: at("09:00"), To: at("13:00"), Account: cx1}, UsageBySession, 0)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]UsageSlice{}
	for _, r := range rows {
		byKey[r.Key] = r
	}
	if got := byKey[cxStay]; got.Agent != "codex" || got.Inbound != 500 || got.SubInbound != 100 || got.ProjectSession != "panel" {
		t.Errorf("cx1 stay row = %+v, want codex inbound 500 sub 100 projectSession panel", got)
	}
	if got := byKey[cxMoved]; got.Agent != "codex" || got.Inbound != 200 {
		t.Errorf("cx1 moved row = %+v, want codex inbound 200 (hour 10 only)", got)
	}
	if _, ok := byKey[clSame]; ok {
		t.Errorf("claude session leaked into codex account breakdown: %+v", byKey[clSame])
	}

	named, err := s.AccountSessions(ctx, cx1, []string{cxStay, cxMoved})
	if err != nil {
		t.Fatal(err)
	}
	if got := named[cxStay]; got.Name != "panel" || got.MovedTo != "" {
		t.Errorf("codex stay session named %+v, must not treat claude session of same name as moved", got)
	}
	if got := named[cxMoved]; got.Name != "web-refactor" || got.MovedTo != "cx2" {
		t.Errorf("codex moved session named %+v, want web-refactor moved to cx2", got)
	}

	latest, err := s.LatestConversationSessions(ctx, []string{cxStay, cxMoved})
	if err != nil {
		t.Fatal(err)
	}
	if latest[cxStay] != "panel" || latest[cxMoved] != "web-refactor" {
		t.Errorf("latest conversation sessions = %v", latest)
	}
}
