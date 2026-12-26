package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/contours"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

func TestDefaultAgentWhenUnspecifiedPG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()
	dir := filepath.Join(root, "aacpanel")
	pName, wName, gName, projName := contours.Personal, "work", "Services", "aacpanel"
	empty := ""
	personal, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &pName, ConfigDir: &empty})
	if err != nil {
		t.Fatal(err)
	}
	pg, err := srv.db.CreateGroup(ctx, personal.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	pProj, err := srv.db.CreateProject(ctx, pg.ID, store.ProjectEdit{Name: &projName, Path: &dir})
	if err != nil {
		t.Fatal(err)
	}
	// Working contour with bound codex & agy accounts to verify helperStart/pickAccount/startOn.
	work, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &wName, ConfigDir: &empty})
	if err != nil {
		t.Fatal(err)
	}
	wg, err := srv.db.CreateGroup(ctx, work.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	wDir := filepath.Join(root, "Labs")
	wProj, err := srv.db.CreateProject(ctx, wg.ID, store.ProjectEdit{Name: &projName, Path: &wDir})
	if err != nil {
		t.Fatal(err)
	}
	cxAgent, agAgent := schema.AgentCodex, schema.AgentAgy
	cx1Name, cx2Name, ag1Name := "cx1", "cx2", "ag1"
	cx1, _, err := srv.db.CreateAccount(ctx, work.ID, store.AccountEdit{Agent: &cxAgent, Name: &cx1Name})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.db.CreateAccount(ctx, work.ID, store.AccountEdit{Agent: &cxAgent, Name: &cx2Name}); err != nil {
		t.Fatal(err)
	}
	ag1, _, err := srv.db.CreateAccount(ctx, work.ID, store.AccountEdit{Agent: &agAgent, Name: &ag1Name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Bind(ctx, store.BindProject, wProj.ID, schema.AgentCodex, cx1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Bind(ctx, store.BindProject, wProj.ID, schema.AgentAgy, ag1.ID); err != nil {
		t.Fatal(err)
	}

	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth = client, &auth.Service{}
	const convID = "88888888-8888-4888-8888-888888888888"
	srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: convID, CWD: dir, Name: "aacpanel"}}}}).path)

	serves := func(agents string) {
		srv.host = host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":`+agents+`}}`))
	}
	open := func(projID int, extra string) *httptest.ResponseRecorder {
		return post(t, srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(projID)+extra+`}}`)
	}

	// Codex-only: unspecified open starts codex on personal and bound work account.
	serves(`["codex"]`)
	if w := open(pProj.ID, ``); w.Code != http.StatusOK {
		t.Fatalf("codex-only personal open: %d %s", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentCodex || got.Project.Contour != contours.Personal {
		t.Fatalf("codex-only personal open sent %+v (launch=%s)", got.Project, got.Project.Launch)
	}
	if w := open(wProj.ID, `,"account":"cx2","codex":{"model":"gpt-6.1-sol","effort":"high"}`); w.Code != http.StatusOK {
		t.Fatalf("codex-only work open with account/options: %d %s", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentCodex ||
		got.Project.Account == nil || got.Project.Account.Name != "cx2" || got.Project.Codex == nil || got.Project.Codex.Model != "gpt-6.1-sol" {
		t.Fatalf("codex-only work open sent %+v (launch=%s)", got.Project, got.Project.Launch)
	}
	// Unmapped open without agent refuses as codex (not falling through to claude).
	if w := post(t, srv, `{"kind":"session.open","target":"stray","params":{}}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "codex starts only in a project of the map") {
		t.Fatalf("codex-only unmapped open: %d %q", w.Code, w.Body.String())
	}
	// Resume of Claude archive record stays Claude and is refused as unserved.
	if w := post(t, srv, `{"kind":"session.resume","target":"aacpanel","params":{"session":"`+convID+`"}}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "claude is not among the agents") {
		t.Fatalf("codex-only claude resume: %d %q", w.Code, w.Body.String())
	}
	// profileMapFor reports codex for unspecified project agent.
	if list, err := srv.db.Profiles(ctx); err != nil {
		t.Fatal(err)
	} else {
		store.FillEffective(list)
		tree := profileMapFor(list, root, srv.defaultAgent())
		if got := tree[0].Groups[0].Projects[0].Agent; got != schema.AgentCodex {
			t.Fatalf("profileMapFor(codex) agent = %q, want codex", got)
		}
	}

	// Agy-only: unspecified open starts agy, first in list wins when multiple.
	serves(`["agy","codex"]`)
	if w := open(pProj.ID, ``); w.Code != http.StatusOK {
		t.Fatalf("agy-first personal open: %d %s", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentAgy || got.Project.Contour != contours.Personal {
		t.Fatalf("agy-first personal open sent %+v (launch=%s)", got.Project, got.Project.Launch)
	}
	if w := open(wProj.ID, `,"codex":{"model":"gemini-4-pro","effort":"high"}`); w.Code != http.StatusOK {
		t.Fatalf("agy-first work open: %d %s", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentAgy ||
		got.Project.Account == nil || got.Project.Account.Name != "ag1" || got.Project.Codex == nil || got.Project.Codex.Model != "gemini-4-pro" {
		t.Fatalf("agy-first work open sent %+v (launch=%s)", got.Project, got.Project.Launch)
	}
	// Explicit agent overrides the default order.
	if w := open(wProj.ID, `,"agent":"codex"`); w.Code != http.StatusOK {
		t.Fatalf("explicit codex override: %d %s", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentCodex {
		t.Fatalf("explicit codex override sent %+v", got.Project)
	}
	// Unmapped open without agent under agy-first refuses as Gemini.
	if w := post(t, srv, `{"kind":"session.open","target":"stray","params":{}}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Gemini starts only in a project of the map") {
		t.Fatalf("agy-first unmapped open: %d %q", w.Code, w.Body.String())
	}
	// Three agents with no explicit agent still default to claude.
	serves(`["claude","codex","agy"]`)
	if list, err := srv.db.Profiles(ctx); err != nil {
		t.Fatal(err)
	} else {
		store.FillEffective(list)
		tree := profileMapFor(list, root, srv.defaultAgent())
		if got := tree[0].Groups[0].Projects[0].Agent; got != schema.AgentClaude {
			t.Fatalf("profileMapFor(claude,codex,agy) agent = %q, want claude", got)
		}
	}
}

func TestPersonalContourWithoutClaudeDir(t *testing.T) {
	work := store.Profile{
		ID: 10, Name: "work", ConfigDir: "",
		Groups: []store.ProfileGroup{{ID: 100, Name: "G", Projects: []store.ProfileProject{{ID: 1000, Name: "w", Path: "/srv/w"}}}},
	}
	personal := store.Profile{
		ID: 20, Name: contours.Personal, ConfigDir: "",
		Groups: []store.ProfileGroup{{ID: 200, Name: "G", Projects: []store.ProfileProject{{ID: 2000, Name: "p", Path: "/srv/p"}}}},
	}
	out := profileMap([]store.Profile{work, personal}, "/home/u")
	if len(out) != 2 || out[0].Default || !out[1].Default {
		t.Fatalf("without ~/.claude expected only personal default=true, got %+v", out)
	}
	// When any contour has ~/.claude, empty-dir personal does not claim default.
	claudePersonal := store.Profile{
		ID: 30, Name: "home", ConfigDir: "/home/u/.claude",
		Groups: []store.ProfileGroup{{ID: 300, Name: "G", Projects: []store.ProfileProject{{ID: 3000, Name: "h", Path: "/home/u"}}}},
	}
	out3 := profileMap([]store.Profile{work, personal, claudePersonal}, "/home/u")
	if out3[0].Default || out3[1].Default || !out3[2].Default {
		t.Fatalf("with ~/.claude expected only claude contour default=true, got %+v", out3)
	}

	// sessionsByContour and limitsByContour map rows without configDir by profile name.
	list := []store.Profile{work, personal}
	sess := sessionsByContour([]byte(`{"sessions":[
		{"session":"cx-1","agent":"codex","profile":"personal"},
		{"session":"ag-1","agent":"agy","profile":"personal","configDir":""},
		{"session":"unknown-dir","agent":"codex","profile":"personal","configDir":"/srv/other"}
	]}`), list)
	var snap struct {
		Sessions []struct {
			Session string `json:"session"`
			Contour int    `json:"contour"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(sess, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Sessions[0].Contour != 20 || snap.Sessions[1].Contour != 20 || snap.Sessions[2].Contour != 0 {
		t.Fatalf("sessionsByContour resolved %+v, want [20, 20, 0]", snap.Sessions)
	}
	lim := limitsByContour([]byte(`{"limits":{"contours":[{"profile":"personal","codex":{"fiveHour":{"pct":10}},"gemini":{"fiveHour":{"pct":20}}}]}}`), list)
	var lsnap struct {
		Limits struct {
			Contours []struct {
				Contour int `json:"contour"`
			} `json:"contours"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(lim, &lsnap); err != nil {
		t.Fatal(err)
	}
	if len(lsnap.Limits.Contours) != 1 || lsnap.Limits.Contours[0].Contour != 20 {
		t.Fatalf("limitsByContour resolved %+v, want contour 20", lsnap.Limits.Contours)
	}
}

func TestQuietPersonalContourWithoutConfigDirPG(t *testing.T) {
	srv, _ := profilesServer(t)
	ctx := t.Context()
	pName, wName, empty := contours.Personal, "work", ""
	personal, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &pName, ConfigDir: &empty})
	if err != nil {
		t.Fatal(err)
	}
	work, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &wName, ConfigDir: &empty})
	if err != nil {
		t.Fatal(err)
	}
	pKey, wKey := quietKey(personal), quietKey(work)
	if !strings.HasPrefix(pKey, "contour:") || !strings.HasPrefix(wKey, "contour:") {
		t.Fatalf("unexpected quiet keys: %q %q", pKey, wKey)
	}

	now := time.Now().Truncate(time.Second)
	srv.host = host.NewReader(snapshotWith(t, `{
		"at": `+strconv.FormatInt(now.Unix(), 10)+`,
		"sessionsAt": `+strconv.FormatInt(now.Unix(), 10)+`,
		"sessions": [
			{"session": "cx-p", "sessionId": "cx-p-id", "agent": "codex", "profile": "personal", "cwd": "/srv/p", "status": "idle"},
			{"session": "ag-p", "sessionId": "ag-p-id", "agent": "agy", "profile": "personal", "cwd": "/srv/p", "status": "idle"},
			{"session": "cx-w", "sessionId": "cx-w-id", "agent": "codex", "profile": "work", "cwd": "/srv/w", "status": "idle"}
		]
	}`))
	var cur notify.World
	newWatcher(srv, nil).readSnapshot(ctx, &cur)
	if len(cur.Sessions) != 3 {
		t.Fatalf("got %d sessions, want 3", len(cur.Sessions))
	}
	if cur.Sessions[0].ConfigDir != pKey || cur.Sessions[1].ConfigDir != pKey || cur.Sessions[2].ConfigDir != wKey {
		t.Fatalf("session quiet keys = [%q, %q, %q], want [%q, %q, %q]",
			cur.Sessions[0].ConfigDir, cur.Sessions[1].ConfigDir, cur.Sessions[2].ConfigDir, pKey, pKey, wKey)
	}

	prefs := notify.Prefs{Sessions: []string{pKey}}
	for _, kind := range []string{notify.KindDone, notify.KindGone} {
		for _, idx := range []int{0, 1} {
			msg := notify.Message{Kind: kind, Source: notify.Source{Contour: cur.Sessions[idx].ConfigDir, Place: cur.Sessions[idx].CWD}}
			if prefs.Allows(msg) {
				t.Errorf("muted personal %s allowed %s for %s", pKey, kind, cur.Sessions[idx].Name)
			}
		}
		workMsg := notify.Message{Kind: kind, Source: notify.Source{Contour: cur.Sessions[2].ConfigDir, Place: cur.Sessions[2].CWD}}
		if !prefs.Allows(workMsg) {
			t.Errorf("muted personal %s silenced work %s", pKey, kind)
		}
	}
}

func TestProjectMoveAndUnmappedHomesWithoutClaudePG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()
	cDir := filepath.Join(root, ".claude-c")
	empty := ""
	create := func(name, cfg string) (store.Profile, store.ProfileGroup) {
		p, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &name, ConfigDir: &cfg})
		if err != nil {
			t.Fatal(err)
		}
		g, err := srv.db.CreateGroup(ctx, p.ID, store.GroupEdit{Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		return p, g
	}
	_, gA := create("alpha", empty)
	_, gB := create("beta", empty)
	_, gC := create("gamma", cDir)
	projName, projPath := "shop", filepath.Join(root, "aacpanel")
	p, err := srv.db.CreateProject(ctx, gA.ID, store.ProjectEdit{Name: &projName, Path: &projPath})
	if err != nil {
		t.Fatal(err)
	}
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "should not be called"})
	srv.exec, srv.auth = client, &auth.Service{}
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["codex"]},"profiles":[
		{"name":"alpha","codexHome":"/home/u/.codex"},
		{"name":"side","codexHome":"/home/u/.codex-side"},
		{"name":"gem","agyHome":"/home/u/.gemini-gem"}
	]}`))

	// unmappedAccounts lists codex-only and agy-only homes, skipping already-mapped alpha.
	list, err := srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotAcc := srv.unmappedAccounts(list)
	if len(gotAcc) != 2 || gotAcc[0].Name != "side" || gotAcc[0].CodexHome != "/home/u/.codex-side" ||
		gotAcc[1].Name != "gem" || gotAcc[1].AgyHome != "/home/u/.gemini-gem" {
		t.Fatalf("unmappedAccounts = %+v", gotAcc)
	}

	move := func(toGroup int) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"kind": "project.move", "target": strconv.Itoa(p.ID), "params": map[string]any{"group": toGroup}})
		return post(t, srv, string(body))
	}

	// empty -> empty under codex-only succeeds without calling executor.
	w := move(gB.ID)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "does not serve Claude") {
		t.Fatalf("move alpha->beta (codex-only): %d %s", w.Code, w.Body.String())
	}
	notAsked(t, fake, action.ProjectMove)

	// Switch to all three agents: beta (empty) -> gamma (claude) explains beta has no Claude dir.
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["claude","codex","agy"]}}`))
	w = move(gC.ID)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "has no Claude directory") {
		t.Fatalf("move beta->gamma: %d %s", w.Code, w.Body.String())
	}
	notAsked(t, fake, action.ProjectMove)

	// gamma (claude) -> alpha (empty) explains Claude history stays in gamma.
	w = move(gA.ID)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Claude history stays in gamma") {
		t.Fatalf("move gamma->alpha: %d %s", w.Code, w.Body.String())
	}
	notAsked(t, fake, action.ProjectMove)

	// A live session in the project still refuses a map-only move.
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["codex"]},"sessions":[{"session":"cx-1","cwd":"`+projPath+`"}]}`))
	if w = move(gB.ID); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "close live session cx-1") {
		t.Fatalf("live session move gave %d %s", w.Code, w.Body.String())
	}
}

func TestDefaultAgentUnit(t *testing.T) {
	p := store.Profile{
		ID: 1, Name: contours.Personal, ConfigDir: "",
		Accounts: []store.Account{
			{ID: 11, Agent: schema.AgentCodex, Name: "cx2"},
			{ID: 12, Agent: schema.AgentAgy, Name: "ag1"},
		},
		Groups: []store.ProfileGroup{{ID: 10, Name: "G", Projects: []store.ProfileProject{
			{ID: 100, Name: "app", Path: "/srv/app"},
		}}},
	}
	list := []store.Profile{p}
	store.FillEffective(list)
	found := mapProject{profile: list[0], group: "G", project: list[0].Groups[0].Projects[0]}

	for _, tc := range []struct {
		agents, want string
	}{
		{`["codex"]`, schema.AgentCodex},
		{`["agy","codex"]`, schema.AgentAgy},
		{`["claude","codex","agy"]`, schema.AgentClaude},
		{`null`, schema.AgentClaude},
	} {
		srv := &Server{host: host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":`+tc.agents+`}}`))}
		if got := srv.defaultAgent(); got != tc.want {
			t.Errorf("defaultAgent(%s) = %q, want %q", tc.agents, got, tc.want)
		}
		if got := srv.startOf("", nil); got != tc.want {
			t.Errorf("startOf(%s, nil) = %q, want %q", tc.agents, got, tc.want)
		}
		if got := srv.startOf("", &action.Project{Launch: json.RawMessage(`{}`)}); got != tc.want {
			t.Errorf("startOf(%s, empty launch) = %q, want %q", tc.agents, got, tc.want)
		}
		if got := srv.startOf("", &action.Project{Launch: json.RawMessage(`{"agent":"codex"}`)}); got != schema.AgentCodex {
			t.Errorf("explicit launch agent overridden under %s: %q", tc.agents, got)
		}
		tree := profileMapFor(list, "/home/u", srv.defaultAgent())
		if got := tree[0].Groups[0].Projects[0].Agent; got != tc.want {
			t.Errorf("profileMapFor(%s) agent = %q, want %q", tc.agents, got, tc.want)
		}
	}

	// helperStart and pickAccount honor defaultAgent when launch omits agent.
	cxSrv := &Server{host: host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["codex"]}}`))}
	want := &action.Project{Launch: json.RawMessage(`{}`)}
	journal := map[string]any{}
	if err := cxSrv.helperStart(want, map[string]any{"codex": map[string]any{"model": "gpt-6.1-sol", "effort": "high"}}, journal); err != nil {
		t.Fatalf("helperStart(codex default): %v", err)
	}
	if want.Codex == nil || want.Codex.Model != "gpt-6.1-sol" {
		t.Fatalf("helperStart(codex default) did not preserve codex options: %+v", want.Codex)
	}
	if err := cxSrv.pickAccount(want, found, map[string]any{"account": "cx2"}, journal); err != nil {
		t.Fatalf("pickAccount(codex default): %v", err)
	}
	if want.Account == nil || want.Account.Agent != schema.AgentCodex || want.Account.Name != "cx2" {
		t.Fatalf("pickAccount(codex default) got %+v", want.Account)
	}
	agSrv := &Server{host: host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["agy"]}}`))}
	wantAg := &action.Project{Launch: json.RawMessage(`{}`)}
	if err := agSrv.pickAccount(wantAg, found, map[string]any{"account": "ag1"}, map[string]any{}); err != nil {
		t.Fatalf("pickAccount(agy default): %v", err)
	}
	if wantAg.Account == nil || wantAg.Account.Agent != schema.AgentAgy || wantAg.Account.Name != "ag1" {
		t.Fatalf("pickAccount(agy default) got %+v", wantAg.Account)
	}
}

func TestUnmappedAccountsUnit(t *testing.T) {
	srv := &Server{host: host.NewReader(snapshotWith(t, `{"at":1,"host":{"agents":["codex","agy"]},"profiles":[
		{"name":"alpha","codexHome":"/home/u/.codex"},
		{"name":"side","codexHome":"/home/u/.codex-side"},
		{"name":"gem","agyHome":"/home/u/.gemini-gem"},
		{"name":"empty"}
	]}`))}
	got := srv.unmappedAccounts([]store.Profile{{ID: 1, Name: "alpha", ConfigDir: ""}})
	if len(got) != 2 || got[0].Name != "side" || got[0].CodexHome != "/home/u/.codex-side" ||
		got[1].Name != "gem" || got[1].AgyHome != "/home/u/.gemini-gem" {
		t.Fatalf("unmappedAccounts = %+v", got)
	}
}

func TestContourKeyQuietUnit(t *testing.T) {
	personal := store.Profile{ID: 3, Name: contours.Personal, ConfigDir: ""}
	work := store.Profile{ID: 4, Name: "work", ConfigDir: ""}
	places := &mapPlaces{list: []store.Profile{personal, work}}
	pKey, wKey := places.contourKeyFor("personal", ""), places.contourKeyFor("work", "")
	if pKey != "contour:3" || wKey != "contour:4" {
		t.Fatalf("contourKeyFor = (%q, %q), want (contour:3, contour:4)", pKey, wKey)
	}
	prefs := notify.Prefs{Sessions: []string{pKey}}
	for _, kind := range []string{notify.KindDone, notify.KindGone} {
		if prefs.Allows(notify.Message{Kind: kind, Source: notify.Source{Contour: pKey, Place: "/srv/p"}}) {
			t.Errorf("muted %s allowed %s", pKey, kind)
		}
		if !prefs.Allows(notify.Message{Kind: kind, Source: notify.Source{Contour: wKey, Place: "/srv/w"}}) {
			t.Errorf("muted %s silenced work %s", pKey, kind)
		}
	}
}
