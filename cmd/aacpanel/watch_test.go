package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
)

func TestWatcherReadsWhatTheAgentWrote(t *testing.T) {
	path := snapshotWith(t, `{
		"at": 1788814000,
		"sessionsAt": 1788814000,
		"sessions": [
			{"session": "aacpanel", "sessionId": "4d89ed41", "cwd": "/srv/proj/aacpanel",
			 "profile": "personal", "status": "waiting", "statusUpdatedAt": 1788813894909,
			 "waitingFor": "input needed", "transport": "stream",
			 "ask": {"toolUseId":"toolu_q", "header": "Method", "text": "What do we bring the stack down with?", "count": 2, "at": "2026-09-08T03:00:00Z"}}
		],
		"limits": {"profile": "personal",
			"fiveHour": {"pct": 82, "resetsAt": 1788815400},
			"contours": [
				{"profile": "personal", "fiveHour": {"pct": 82, "resetsAt": 1788815400},
				 "sevenDay": {"pct": 48, "resetsAt": 1789059600}},
				{"profile": "work", "fiveHour": {"pct": 13, "resetsAt": 1788816000}}
			]}
	}`)

	w := newWatcher(&Server{host: host.NewReader(path)}, nil)
	var cur notify.World
	w.readSnapshot(t.Context(), &cur)

	if len(cur.Sessions) != 1 {
		t.Fatalf("the sessions were read wrong: %+v", cur.Sessions)
	}
	s := cur.Sessions[0]
	if s.ID != "4d89ed41" || s.Name != "aacpanel" || s.Profile != "personal" || s.CWD != "/srv/proj/aacpanel" {
		t.Errorf("the session was misread: %+v", s)
	}
	if s.Status != "waiting" || s.WaitingFor != "input needed" || s.StatusAt != 1788813894909 {
		t.Errorf("what the session waits for was lost: %+v", s)
	}
	if s.Transport != "stream" {
		t.Errorf("how the session is kept was lost — the push of its end would not say its holder died: %q", s.Transport)
	}
	if s.Ask == nil || s.Ask.ID != "toolu_q" || s.Ask.Header != "Method" || s.Ask.Text != "What do we bring the stack down with?" ||
		s.Ask.Count != 2 || s.Ask.At != "2026-09-08T03:00:00Z" {
		t.Errorf("the question of the session was lost: %+v", s.Ask)
	}

	if !cur.LimitsSeen {
		t.Fatal("the limits block was not seen — the panel will decide the spend is unknown")
	}
	want := map[string]int{"personal:5h": 82, "personal:7d": 48, "work:5h": 13}
	got := map[string]int{}
	for _, l := range cur.Limits {
		got[l.Contour+":"+l.Window] = l.Pct
	}
	if len(got) != len(want) {
		t.Fatalf("%d windows were read, expected %d: %+v", len(got), len(want), got)
	}
	for key, pct := range want {
		if got[key] != pct {
			t.Errorf("window %s: %d%%, expected %d%%", key, got[key], pct)
		}
	}
}

// The windows of accounts are read beside the contours', each with its
// account, and keyed for the person's choice by the contour's key, so a
// contour quieted quiets its accounts; an account of a contour off the map
// keeps its home for a key.
func TestWatcherReadsTheLimitsOfAccountsUnderTheirContourPG(t *testing.T) {
	srv, root := profilesServer(t)
	work := filepath.Join(root, "work")
	profilePost(t, profilesMux(srv), "/api/profiles", `{"name":"work","configDir":"`+work+`"}`)
	home := "/home/u/.aacpanel/contours/work/claude/accounts/one"
	acme := "/home/u/.aacpanel/contours/acme/claude/accounts/two"
	srv.host = host.NewReader(snapshotWith(t, `{"at": 1788814000, "sessionsAt": 1788814000,
		"limits": {"contours": [], "accounts": [
			{"profile": "work", "agent": "claude", "account": "one", "configDir": "`+home+`",
			 "fiveHour": {"pct": 85, "resetsAt": 1788815400}, "sevenDay": {"pct": 40.4, "resetsAt": 1789059600}},
			{"profile": "work", "agent": "codex", "account": "cx", "configDir": "/home/u/.aacpanel/contours/work/codex/accounts/cx",
			 "fiveHour": {"pct": 95, "resetsAt": 1788815400}},
			{"profile": "acme", "agent": "claude", "account": "two", "configDir": "`+acme+`",
			 "sevenDay": {"pct": 12, "resetsAt": 1789059600}}
		]}}`))
	var cur notify.World
	newWatcher(srv, nil).readSnapshot(t.Context(), &cur)
	want := []notify.Limit{
		{Contour: "work", Account: "one", ConfigDir: work, Window: "5h", Pct: 85, ResetsAt: 1788815400},
		{Contour: "work", Account: "one", ConfigDir: work, Window: "7d", Pct: 40, ResetsAt: 1789059600},
		{Agent: "codex", Contour: "work", Account: "cx", ConfigDir: work, Window: "5h", Pct: 95, ResetsAt: 1788815400},
		{Contour: "acme", Account: "two", ConfigDir: acme, Window: "7d", Pct: 12, ResetsAt: 1789059600},
	}
	if !cur.LimitsSeen || !slices.Equal(cur.Limits, want) {
		t.Errorf("the limits read are\n%+v\nwant\n%+v", cur.Limits, want)
	}
}

func TestWatcherLimitsCodexGeminiMergeAndQuietPG(t *testing.T) {
	srv, root := profilesServer(t)
	personal := filepath.Join(root, "personal")
	work := filepath.Join(root, "work")
	mux := profilesMux(srv)
	profilePost(t, mux, "/api/profiles", `{"name":"personal","configDir":"`+personal+`"}`)
	profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+work+`"}`)
	profilePost(t, mux, "/api/profiles", `{"name":"lab","configDir":""}`)
	profiles, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var labKey string
	for _, p := range profiles {
		if p.Name == "lab" {
			labKey = quietKey(p)
		}
	}
	if labKey == "" {
		t.Fatal("lab contour key missing")
	}

	itoa := func(v int64) string { return strconv.FormatInt(v, 10) }
	now := time.Now().Truncate(time.Second)
	reset := now.Add(time.Hour).Unix()
	srv.host = host.NewReader(snapshotWith(t, `{
		"at": `+itoa(now.Unix())+`,
		"sessionsAt": `+itoa(now.Unix())+`,
		"sessions": [
			{"session": "cx-1", "sessionId": "cx-id", "agent": "codex", "transport": "stream", "status": "idle"},
			{"session": "ag-1", "sessionId": "ag-id", "agent": "agy", "transport": "stream", "status": "idle"}
		],
		"limits": {
			"contours": [
				{"profile": "personal", "configDir": "`+personal+`",
				 "fiveHour": {"pct": 81, "resetsAt": `+itoa(reset)+`},
				 "codex": {"signIn": "sharedcx", "windows": [{"pct": 83, "resetsAt": `+itoa(reset)+`, "windowMins": 300}, {"pct": 20, "resetsAt": `+itoa(reset+86400)+`, "windowMins": 10080}],
				           "sevenDay": {"pct": 20, "resetsAt": `+itoa(reset+86400)+`}},
				 "gemini": {"fiveHour": {"pct": 88, "resetsAt": `+itoa(reset)+`}}},
				{"profile": "work", "configDir": "`+work+`",
				 "codex": {"signIn": "sharedcx", "windows": [{"pct": 83, "resetsAt": `+itoa(reset)+`, "windowMins": 300}]},
				 "gemini": {"fiveHour": {"pct": 88, "resetsAt": `+itoa(reset)+`}}},
				{"profile": "lab",
				 "gemini": {"fiveHour": {"pct": 88, "resetsAt": `+itoa(reset)+`}}}
			],
			"accounts": [
				{"profile": "lab", "agent": "agy", "account": "g1", "configDir": "/home/u/.aacpanel/contours/lab/agy/accounts/g1",
				 "fiveHour": {"pct": 88, "resetsAt": `+itoa(reset)+`}},
				{"profile": "lab", "agent": "codex", "account": "c1", "configDir": "/home/u/.aacpanel/contours/lab/codex/accounts/c1",
				 "signIn": "sharedcx", "windows": [{"pct": 83, "resetsAt": `+itoa(reset)+`, "windowMins": 300}]}
			]
		}
	}`))

	var cur notify.World
	newWatcher(srv, nil).readSnapshot(t.Context(), &cur)
	cur.Now = now
	if len(cur.Sessions) != 2 || cur.Sessions[0].Agent != "codex" || cur.Sessions[1].Agent != "agy" {
		t.Fatalf("session agents lost: %+v", cur.Sessions)
	}

	tr := notify.NewTracker(nil)
	tr.Step(t.Context(), notify.Report{Seen: []string{notify.DomainVision}})
	msgs := tr.Step(t.Context(), notify.Look(notify.World{Now: now}, cur))
	if len(msgs) != 3 {
		t.Fatalf("got %d pushes, want 3 (claude, merged codex, merged gemini): %+v", len(msgs), msgs)
	}
	rounded := ((reset + 1800) / 3600) * 3600
	byPrefix := map[string]notify.Message{}
	for _, m := range msgs {
		switch {
		case m.Tag == "limit:5h:personal:"+itoa(reset):
			byPrefix["claude"] = m
		case m.Tag == "limit:codex:5h:sharedcx:"+itoa(rounded):
			byPrefix["codex"] = m
		case m.Tag == "limit:agy:5h:host:"+itoa(rounded):
			byPrefix["gemini"] = m
		}
	}
	if len(byPrefix) != 3 {
		t.Fatalf("unexpected tags: %+v", msgs)
	}
	if byPrefix["codex"].Title != "Codex 5-hour limit · personal, work, lab" {
		t.Errorf("codex title = %q, want merged personal, work, lab", byPrefix["codex"].Title)
	}
	if byPrefix["gemini"].Title != "Gemini 5-hour limit · personal, work, lab" {
		t.Errorf("gemini title = %q, want merged personal, work, lab", byPrefix["gemini"].Title)
	}
	if (notify.Prefs{Limits: []string{personal, work}}).Allows(byPrefix["gemini"]) == false {
		t.Error("gemini push silenced before lab contour was muted")
	}
	if (notify.Prefs{Limits: []string{personal, work, labKey}}).Allows(byPrefix["gemini"]) {
		t.Error("gemini push not silenced when all three contours are muted")
	}
	if (notify.Prefs{Limits: []string{personal, work, labKey}}).Allows(byPrefix["codex"]) {
		t.Error("codex push not silenced when all three contours are muted")
	}
}

// A session on the home of an account, a claude one or a codex thread, is
// keyed for the person's choice of pushes by its contour's key, so a contour
// quieted quiets the sessions of its accounts; a session elsewhere keeps its
// own directory.
func TestWatcherQuietsTheSessionsOfAccountsByTheirContourPG(t *testing.T) {
	srv, root := profilesServer(t)
	work := filepath.Join(root, "work")
	profilePost(t, profilesMux(srv), "/api/profiles", `{"name":"work","configDir":"`+work+`"}`)
	srv.host = host.NewReader(snapshotWith(t, `{"at": 1788814000, "sessionsAt": 1788814000, "sessions": [
		{"session": "a", "sessionId": "s-a", "configDir": "/home/u/.aacpanel/contours/work/claude/accounts/one", "status": "idle"},
		{"session": "codex-0000a1b2", "sessionId": "019a1f00-0000-7000-8000-00000000a1b2", "agent": "codex",
		 "configDir": "/home/u/.aacpanel/contours/work/codex/accounts/cx", "status": "idle"},
		{"session": "b", "sessionId": "s-b", "configDir": "/srv/elsewhere", "status": "idle"}
	]}`))
	var cur notify.World
	newWatcher(srv, nil).readSnapshot(t.Context(), &cur)
	got := map[string]string{}
	for _, s := range cur.Sessions {
		got[s.Name] = s.ConfigDir
	}
	want := map[string]string{"a": work, "codex-0000a1b2": work, "b": "/srv/elsewhere"}
	if len(got) != len(want) {
		t.Fatalf("the sessions read are %v", got)
	}
	for name, key := range want {
		if got[name] != key {
			t.Errorf("session %s is quieted by %q, want %q", name, got[name], key)
		}
	}
}

// A codex thread is named by the tail of its id, and the watcher reads the
// name its card shows beside it, which titles its pushes: the name the panel
// gave the thread, else the session of the project it runs in; a thread no
// project holds and a claude session have none but their own.
func TestWatcherReadsTheNameACodexThreadIsShownBy(t *testing.T) {
	path := snapshotWith(t, `{
		"at": 1788814000,
		"sessionsAt": 1788814000,
		"sessions": [
			{"session": "codex-0000abcd", "sessionId": "019a1f00-0000-7000-8000-00000000abcd", "cwd": "/srv/proj/shop",
			 "agent": "codex", "title": "cart review", "status": "idle"},
			{"session": "codex-0000ef01", "sessionId": "019a1f00-0000-7000-8000-00000000ef01", "cwd": "/srv/elsewhere",
			 "agent": "codex", "status": "idle"},
			{"session": "lab", "sessionId": "4d89ed41", "cwd": "/srv/proj/lab", "title": "not a codex", "status": "idle"}
		]
	}`)
	w := newWatcher(&Server{host: host.NewReader(path)}, nil)
	var cur notify.World
	w.readSnapshot(t.Context(), &cur)
	got := map[string]string{}
	for _, s := range cur.Sessions {
		got[s.Name] = s.Shown
	}
	want := map[string]string{"codex-0000abcd": "cart review", "codex-0000ef01": "", "lab": ""}
	if len(got) != len(want) {
		t.Fatalf("the sessions read are %v", got)
	}
	for name, shown := range want {
		if got[name] != shown {
			t.Errorf("%s is shown as %q, expected %q", name, got[name], shown)
		}
	}

	places := &mapPlaces{list: tree()}
	if got := places.session("/home/u", "codex-0000abcd"); got != "home" {
		t.Errorf("a thread in the directory of a project reads as %q, expected its session", got)
	}
	if got := places.session("/srv/elsewhere", "codex-0000ef01"); got != "" {
		t.Errorf("a thread no project holds reads as %q", got)
	}
}

func TestWatcherTakesFractionalPercent(t *testing.T) {
	path := snapshotWith(t, `{
		"at": 1788862979,
		"sessionsAt": 1788862979,
		"limits": {"profile": "personal",
			"sevenDay": {"pct": 55.00000000000001, "resetsAt": 1789059600},
			"contours": [
				{"profile": "personal", "sevenDay": {"pct": 55.00000000000001, "resetsAt": 1789059600}},
				{"profile": "work", "fiveHour": {"pct": 28.499, "resetsAt": 1788865200}}
			]}
	}`)

	w := newWatcher(&Server{host: host.NewReader(path)}, nil)
	var cur notify.World
	w.readSnapshot(t.Context(), &cur)

	if cur.AgentErr != "" {
		t.Fatalf("a snapshot with a fractional percent was not read: %s", cur.AgentErr)
	}
	if !cur.LimitsSeen {
		t.Fatal("the limits block was not seen")
	}
	want := map[string]int{"personal:7d": 55, "work:5h": 28}
	got := map[string]int{}
	for _, l := range cur.Limits {
		got[l.Contour+":"+l.Window] = l.Pct
	}
	if len(got) != len(want) {
		t.Fatalf("%d windows were read, expected %d: %+v", len(got), len(want), got)
	}
	for key, pct := range want {
		if got[key] != pct {
			t.Errorf("window %s: %d%%, expected %d%%", key, got[key], pct)
		}
	}
}

// The releases of codex the collector carries reach the look of the host, and
// a snapshot without them is not read as a host whose daemons say nothing:
// the reason told of a release would be forgotten and told again.
func TestWatcherReadsTheReleasesOfCodex(t *testing.T) {
	read := func(body string) notify.World {
		w := newWatcher(&Server{host: host.NewReader(snapshotWith(t, body))}, nil)
		var cur notify.World
		w.readSnapshot(t.Context(), &cur)
		return cur
	}

	cur := read(`{"at": 1788814000, "sessionsAt": 1788814000, "codexReleases": [
		{"at": 1788813000, "contour": "personal", "codexHome": "/home/u/.codex", "release": "0.163.0", "reference": "0.162.1"}
	]}`)
	want := []notify.Codex{{Contour: "personal", Release: "0.163.0", Reference: "0.162.1"}}
	if !cur.CodexSeen || !slices.Equal(cur.Codex, want) {
		t.Errorf("the releases read as %+v (seen %v), meant %+v", cur.Codex, cur.CodexSeen, want)
	}

	cur = read(`{"at":1788814000,"codexReleases":[{"contour":"personal","release":"0.163.0","reference":"0.162.1"}],
 "programs":{"codex":{"version":"0.163.0","checkedVersion":"0.163.0","verdict":"passed","detail":"protocol checked"}}}`)
	if len(cur.Codex) != 1 || cur.Codex[0].Verdict != "passed" || cur.Codex[0].Detail != "protocol checked" {
		t.Fatalf("contract verdict lost: %+v", cur.Codex)
	}
	cur = read(`{"at":1788814000,"codexReleases":[],"programs":{"codex":{"version":"0.162.1","checkedVersion":"0.163.0","verdict":"failed","detail":"field missing"}}}`)
	if len(cur.Codex) != 1 || cur.Codex[0].Verdict != "failed" || cur.Codex[0].Release != "0.163.0" {
		t.Fatalf("a rolled-back release lost its failure: %+v", cur.Codex)
	}

	if cur := read(`{"at": 1788814000, "sessionsAt": 1788814000, "codexReleases": []}`); !cur.CodexSeen {
		t.Error("an empty list of releases was not seen")
	}
	if cur := read(`{"at": 1788814000, "sessionsAt": 1788814000}`); cur.CodexSeen {
		t.Error("a snapshot without the releases was read as one that has none")
	}
}

func TestWatcherReadsTheReleasesOfAgy(t *testing.T) {
	read := func(body string) notify.World {
		w := newWatcher(&Server{host: host.NewReader(snapshotWith(t, body))}, nil)
		var cur notify.World
		w.readSnapshot(t.Context(), &cur)
		return cur
	}
	cur := read(`{"at": 1788814000, "sessionsAt": 1788814000, "agyReleases": [
		{"at": 1788813000, "contour": "personal", "agyHome": "/home/u/.gemini", "release": "1.6.0", "reference": "1.5.25"}
	]}`)
	want := []notify.Agy{{Contour: "personal", Release: "1.6.0", Reference: "1.5.25"}}
	if !cur.AgySeen || !slices.Equal(cur.Agy, want) {
		t.Errorf("agy releases read as %+v (seen %v), want %+v", cur.Agy, cur.AgySeen, want)
	}
	if cur := read(`{"at": 1788814000, "sessionsAt": 1788814000, "agyReleases": []}`); !cur.AgySeen {
		t.Error("an empty list of agy releases was not seen")
	}
	if cur := read(`{"at": 1788814000, "sessionsAt": 1788814000}`); cur.AgySeen {
		t.Error("a snapshot without agyReleases set AgySeen")
	}
}

func TestWatcherTellsBlindnessFromEmptiness(t *testing.T) {
	w := newWatcher(&Server{host: host.NewReader(snapshotWith(t, "") + ".missing")}, nil)
	var cur notify.World
	w.readSnapshot(t.Context(), &cur)

	if cur.AgentErr == "" {
		t.Fatal("a missing snapshot was read as an empty host")
	}
	if len(cur.Sessions) > 0 {
		t.Errorf("sessions arrived from a snapshot that does not exist: %+v", cur.Sessions)
	}
}

func TestPanelDidCoversTheStackContainers(t *testing.T) {
	w := newWatcher(&Server{}, nil)
	w.stackOf = map[string]string{
		"aacpanel": "aacpanel", "aacpanel-db": "aacpanel", "foreign": "other",
	}

	w.Expect(action.StackDown, "aacpanel")
	did := w.panelDid(time.Now())

	for _, key := range []string{"stack:aacpanel", "container:aacpanel", "container:aacpanel-db"} {
		if !did[key] {
			t.Errorf("our own action did not cover %s — a push will come about what the person did themselves", key)
		}
	}
	if did["container:foreign"] {
		t.Error("bringing one stack down silenced a container of another")
	}
}

func TestPanelDidForgetsOldDoings(t *testing.T) {
	w := newWatcher(&Server{}, nil)
	w.Expect(action.ContainerStop, "aacpanel-db")

	if did := w.panelDid(time.Now().Add(panelDidFor + time.Minute)); did["container:aacpanel-db"] {
		t.Fatal("the panel remembers its own action past the deadline — a fall of the same container will stay silent")
	}
	if len(w.did) != 0 {
		t.Errorf("a stale mark stayed in memory: %v", w.did)
	}
}

func TestWatcherReadsAllOpenAlertsAndCertSubjectPG(t *testing.T) {
	db := sharedDB(t)
	pool, err := db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cleanup := func() {
		_, _ = pool.Exec(ctx, "DELETE FROM alerts")
	}
	cleanup()
	t.Cleanup(cleanup)

	var ruleID int
	if err := pool.QueryRow(ctx, "SELECT id FROM rules WHERE subject = 'stack.running_pct' LIMIT 1").Scan(&ruleID); err != nil {
		t.Fatal(err)
	}
	for i := range 204 {
		if _, err := pool.Exec(ctx, `INSERT INTO alerts (rule_id, subject, severity, opened_at, payload)
			VALUES ($1, $2, 'warning', now() - make_interval(secs => $3), '{}')`,
			ruleID, "watch-open-"+string(rune('a'+i%26))+"-"+time.Duration(i).String(), i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO alerts (rule_id, subject, severity, opened_at, payload)
		VALUES ($1, 'cert.example.org · abcdef0123456789', 'warning', now() - interval '10 minutes',
		        '{"subjectName":"cert.example.org","threshold":14,"op":"<=","unit":"days","forSec":10}')`, ruleID); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if _, err := pool.Exec(ctx, `INSERT INTO alerts (rule_id, subject, severity, closed_at, payload)
			VALUES ($1, $2, 'info', now() - interval '1 hour', '{}')`,
			ruleID, "watch-closed-"+time.Duration(i).String()); err != nil {
			t.Fatal(err)
		}
	}

	w := newWatcher(&Server{db: db}, nil)
	var cur notify.World
	w.readStore(ctx, &cur)
	if cur.DBErr != "" {
		t.Fatalf("readStore error: %s", cur.DBErr)
	}
	if len(cur.Alerts) != 205 {
		t.Fatalf("watcher saw %d open alerts, want all 205", len(cur.Alerts))
	}
	sawCert := false
	for _, a := range cur.Alerts {
		if a.Subject == "cert.example.org" {
			sawCert = true
			if a.Threshold != 14 || a.Op != "<=" || a.Unit != "days" || a.ForSec != 10 {
				t.Errorf("certificate alert payload fields lost: %+v", a)
			}
		}
		if a.Subject == "cert.example.org · abcdef0123456789" {
			t.Errorf("watcher exposed certificate fingerprint instead of domain: %+v", a)
		}
	}
	if !sawCert {
		t.Error("watcher did not include certificate alert beyond the 200-row cap")
	}
}
