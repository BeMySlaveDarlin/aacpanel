package store

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aacpanel/deploy/migrations"
	"aacpanel/internal/schema"
)

func TestCodexPermissionsMigration088PG(t *testing.T) {
	s := requestStore(t)
	pool, _ := s.Pool()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())

	for _, ddl := range []string{
		`CREATE TEMP TABLE profiles (id integer, launch jsonb NOT NULL) ON COMMIT DROP`,
		`CREATE TEMP TABLE profile_groups (id integer, profile_id integer NOT NULL, launch jsonb NOT NULL) ON COMMIT DROP`,
		`CREATE TEMP TABLE profile_projects (id integer, group_id integer NOT NULL, launch jsonb NOT NULL) ON COMMIT DROP`,
	} {
		if _, err := tx.Exec(t.Context(), ddl); err != nil {
			t.Fatal(err)
		}
	}

	type row struct {
		id     int
		parent int
		table  string
		before string
		want   string
	}
	cases := []row{
		// Standalone contours.
		{1, 0, "profiles", `{"codexApproval":"on-request","codexSandbox":"read-only","effort":"high"}`, `{"codexPermissionMode":"ask","effort":"high"}`},
		{2, 0, "profiles", `{"codexApproval":"on-request","codexSandbox":"workspace-write"}`, `{"codexPermissionMode":"acceptEdits"}`},
		{3, 0, "profiles", `{"codexSandbox":"read-only"}`, `{"codexPermissionMode":"ask"}`},
		{4, 0, "profiles", `{}`, `{}`},
		// Contours holding one half for split-level inheritance cases below.
		{5, 0, "profiles", `{"codexSandbox":"read-only"}`, `{"codexPermissionMode":"ask"}`},
		{6, 0, "profiles", `{"codexApproval":"never"}`, `{"codexPermissionMode":"never"}`},
		{7, 0, "profiles", `{"codexSandbox":"danger-full-access"}`, `{"codexPermissionMode":"danger-full-access"}`},
		{8, 0, "profiles", `{"codexApproval":"untrusted"}`, `{"codexPermissionMode":"untrusted"}`},
		// Groups (under plain contour 4 unless testing split inheritance).
		{10, 4, "profile_groups", `{"codexSandbox":"workspace-write"}`, `{"codexPermissionMode":"acceptEdits"}`},
		{11, 4, "profile_groups", `{"codexApproval":"on-request"}`, `{"codexPermissionMode":"acceptEdits"}`},
		{12, 4, "profile_groups", `{}`, `{}`},
		{13, 5, "profile_groups", `{}`, `{}`},
		{14, 6, "profile_groups", `{}`, `{}`},
		{15, 7, "profile_groups", `{}`, `{}`},
		{16, 8, "profile_groups", `{}`, `{}`},
		// Standalone projects under plain contour/group (4 -> 12).
		{20, 12, "profile_projects", `{"codexApproval":"never","codexSandbox":"danger-full-access"}`, `{"codexPermissionMode":"danger-full-access:never"}`},
		{21, 12, "profile_projects", `{"codexSandbox":"danger-full-access"}`, `{"codexPermissionMode":"danger-full-access"}`},
		{22, 12, "profile_projects", `{"codexApproval":"never","codexSandbox":"read-only"}`, `{"codexPermissionMode":"read-only:never"}`},
		{23, 12, "profile_projects", `{"codexApproval":"never"}`, `{"codexPermissionMode":"never"}`},
		{24, 12, "profile_projects", `{"codexApproval":"untrusted","codexSandbox":"read-only"}`, `{"codexPermissionMode":"untrusted:read-only"}`},
		{25, 12, "profile_projects", `{"codexApproval":"untrusted"}`, `{"codexPermissionMode":"untrusted"}`},
		{26, 12, "profile_projects", `{"codexPermissionMode":"auto","codexApproval":"never"}`, `{"codexPermissionMode":"auto"}`},
		{27, 12, "profile_projects", `{"codexModel":"gpt-5.5"}`, `{"codexModel":"gpt-5.5"}`},
		// Split halves across contour and project: missing half resolves from contour.
		// Contour read-only + project never -> read-only:never (not weakened to never).
		{30, 13, "profile_projects", `{"codexApproval":"never"}`, `{"codexPermissionMode":"read-only:never"}`},
		// Contour read-only + project on-request -> ask (not weakened to acceptEdits).
		{31, 13, "profile_projects", `{"codexApproval":"on-request"}`, `{"codexPermissionMode":"ask"}`},
		// Contour read-only + untouched project -> stays empty to inherit contour's ask.
		{32, 13, "profile_projects", `{"codexModel":"gpt-5.5"}`, `{"codexModel":"gpt-5.5"}`},
		// Contour never + project read-only -> read-only:never.
		{33, 14, "profile_projects", `{"codexSandbox":"read-only"}`, `{"codexPermissionMode":"read-only:never"}`},
		// Contour danger-full-access + project never -> danger-full-access:never.
		{34, 15, "profile_projects", `{"codexApproval":"never"}`, `{"codexPermissionMode":"danger-full-access:never"}`},
		// Contour untrusted + project read-only -> untrusted:read-only.
		{35, 16, "profile_projects", `{"codexSandbox":"read-only"}`, `{"codexPermissionMode":"untrusted:read-only"}`},
	}
	for _, tc := range cases {
		switch tc.table {
		case "profiles":
			if _, err := tx.Exec(t.Context(), `INSERT INTO profiles (id, launch) VALUES ($1, $2::jsonb)`, tc.id, tc.before); err != nil {
				t.Fatal(err)
			}
		case "profile_groups":
			if _, err := tx.Exec(t.Context(), `INSERT INTO profile_groups (id, profile_id, launch) VALUES ($1, $2, $3::jsonb)`, tc.id, tc.parent, tc.before); err != nil {
				t.Fatal(err)
			}
		case "profile_projects":
			if _, err := tx.Exec(t.Context(), `INSERT INTO profile_projects (id, group_id, launch) VALUES ($1, $2, $3::jsonb)`, tc.id, tc.parent, tc.before); err != nil {
				t.Fatal(err)
			}
		}
	}

	sqlBytes, err := migrations.FS.ReadFile("088_codex_permissions.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), string(sqlBytes)); err != nil {
		t.Fatal(err)
	}

	for _, tc := range cases {
		var raw []byte
		if err := tx.QueryRow(t.Context(), `SELECT launch FROM `+tc.table+` WHERE id = $1`, tc.id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("case %d (%s): got %s, want %s", tc.id, tc.before, raw, tc.want)
		}
	}
}

func TestGroupLaunchAndUnifiedBindingsPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := t.Context()

	contour := mustProfile(t, s, "work", root, 0)
	other := mustProfile(t, s, "other", filepath.Join(root, "other"), 1)
	if _, err := s.UpdateProfile(ctx, contour.ID, ProfileEdit{
		LaunchSet: map[string]any{
			"effort": "high",
			"env":    map[string]any{"A": "1", "B": "2"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	group := mustGroup(t, s, contour.ID, "Backend", 0)
	plainGroup := mustGroup(t, s, contour.ID, "Common", 1)
	proj := mustProject(t, s, group.ID, "api", filepath.Join(root, "api"), 0)
	pinned := mustProject(t, s, plainGroup.ID, "web", filepath.Join(root, "web"), 0)

	if _, err := s.UpdateGroup(ctx, group.ID, GroupEdit{
		LaunchSet: map[string]any{
			"effort":              "medium",
			"model":               "sonnet",
			"codexPermissionMode": "acceptEdits",
			"env":                 map[string]any{"B": "20", "C": "3"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, proj.ID, ProjectEdit{
		LaunchSet: map[string]any{
			"effort": "high",
			"env":    map[string]any{"C": "30"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, pinned.ID, ProjectEdit{
		LaunchSet: map[string]any{"effort": "high"},
	}); err != nil {
		t.Fatal(err)
	}

	// Unpinning the contour's effort clears the copy in Common, while skipping
	// api whose group overrides effort.
	unpinned, err := s.Unpin(ctx, contour.ID, "effort")
	if err != nil {
		t.Fatal(err)
	}
	if unpinned != 1 {
		t.Fatalf("Unpin cleared %d projects, want 1", unpinned)
	}

	// Clear api's own effort so it inherits the group's medium, then verify
	// 3-level effective resolution and key-by-key env merge.
	if _, err := s.UpdateProject(ctx, proj.ID, ProjectEdit{LaunchUnset: []string{"effort"}}); err != nil {
		t.Fatal(err)
	}
	tree := mustTree(t, s)
	FillEffective(tree)
	var gotGroup ProfileGroup
	var gotProj ProfileProject
	for _, p := range tree {
		if p.ID != contour.ID {
			continue
		}
		for _, g := range p.Groups {
			if g.ID == group.ID {
				gotGroup = g
				gotProj = g.Projects[0]
			}
		}
	}
	valOf := func(list []schema.Value, key string) schema.Value {
		for _, v := range list {
			if v.Key == key {
				return v
			}
		}
		return schema.Value{}
	}
	if v := valOf(gotGroup.Effective, "effort"); v.Value != "medium" || v.Layer != schema.LayerGroup {
		t.Errorf("group effort = %+v, want medium from group", v)
	}
	if v := valOf(gotProj.Effective, "effort"); v.Value != "medium" || v.Layer != schema.LayerGroup {
		t.Errorf("project effort = %+v, want medium from group", v)
	}
	if v := valOf(gotProj.Effective, "codexPermissionMode"); v.Value != "acceptEdits" || v.Layer != schema.LayerGroup {
		t.Errorf("project codexPermissionMode = %+v, want acceptEdits from group", v)
	}
	envVal := valOf(gotProj.Effective, "env")
	wantEnv := map[string]any{"A": "1", "B": "20", "C": "30"}
	wantFrom := map[string]string{"A": schema.LayerContour, "B": schema.LayerGroup, "C": schema.LayerProject}
	if !reflect.DeepEqual(envVal.Value, wantEnv) || !reflect.DeepEqual(envVal.From, wantFrom) {
		t.Errorf("project env = %#v (from %#v), want %#v (%#v)", envVal.Value, envVal.From, wantEnv, wantFrom)
	}

	// Unsetting effort on the group lets the project fall back to the contour.
	if _, err := s.UpdateGroup(ctx, group.ID, GroupEdit{LaunchUnset: []string{"effort"}}); err != nil {
		t.Fatal(err)
	}
	eff, err := EffectiveLaunch(json.RawMessage(`{"effort":"high"}`), json.RawMessage(`{"model":"sonnet"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(eff), `"effort":"high"`) || !strings.Contains(string(eff), `"model":"sonnet"`) {
		t.Errorf("EffectiveLaunch = %s, want contour effort + group model", eff)
	}
	journal, err := s.Journal(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	foundGroupLaunch := false
	for _, entry := range journal {
		rawChanges, _ := json.Marshal(entry.Changes)
		if entry.Entity == "group" && entry.Name == "Backend" && strings.Contains(string(rawChanges), "launch.effort") {
			foundGroupLaunch = true
			break
		}
	}
	if !foundGroupLaunch {
		t.Errorf("group launch change was not recorded in journal: %+v", journal)
	}

	// Unified Save writes launch and bindings atomically, and rolls back both
	// when a binding fails validation.
	claudeAcc, _, err := s.CreateAccount(ctx, contour.ID, AccountEdit{Agent: strp("claude"), Name: strp("work-1")})
	if err != nil {
		t.Fatal(err)
	}
	codexAcc, _, err := s.CreateAccount(ctx, contour.ID, AccountEdit{Agent: strp("codex"), Name: strp("cx-1")})
	if err != nil {
		t.Fatal(err)
	}
	foreignAcc, _, err := s.CreateAccount(ctx, other.ID, AccountEdit{Agent: strp("claude"), Name: strp("other-1")})
	if err != nil {
		t.Fatal(err)
	}

	// Invalid binding must roll back the launch change in the same call.
	if _, err := s.UpdateGroup(ctx, group.ID, GroupEdit{
		LaunchSet: map[string]any{"effort": "low"},
		Bindings:  map[string]*int{"claude": &foreignAcc.ID},
	}); err == nil {
		t.Fatal("binding a foreign contour's account succeeded")
	}
	if _, err := s.UpdateProject(ctx, proj.ID, ProjectEdit{
		LaunchSet: map[string]any{"effort": "low"},
		Bindings:  map[string]*int{"claude": &codexAcc.ID},
	}); err == nil {
		t.Fatal("binding a codex account to claude succeeded")
	}

	// Valid unified saves across contour, group, and project.
	if _, err := s.UpdateProfile(ctx, contour.ID, ProfileEdit{
		LaunchSet: map[string]any{"panelTools": false},
		Bindings:  map[string]*int{"claude": &claudeAcc.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateGroup(ctx, group.ID, GroupEdit{
		LaunchSet: map[string]any{"contextCap": 70},
		Bindings:  map[string]*int{"codex": &codexAcc.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, proj.ID, ProjectEdit{
		LaunchSet: map[string]any{"autoRestart": true},
		Bindings:  map[string]*int{"claude": &claudeAcc.ID},
	}); err != nil {
		t.Fatal(err)
	}
	// Unbind project claude via nil in unified save.
	if _, err := s.UpdateProject(ctx, proj.ID, ProjectEdit{
		Bindings: map[string]*int{"claude": nil},
	}); err != nil {
		t.Fatal(err)
	}

	tree = mustTree(t, s)
	for _, p := range tree {
		if p.ID != contour.ID {
			continue
		}
		if p.Bindings["claude"] != claudeAcc.ID {
			t.Errorf("contour bindings = %v, want claude=%d", p.Bindings, claudeAcc.ID)
		}
		for _, g := range p.Groups {
			if g.ID != group.ID {
				continue
			}
			if g.Bindings["codex"] != codexAcc.ID {
				t.Errorf("group bindings = %v, want codex=%d", g.Bindings, codexAcc.ID)
			}
			var gLaunch map[string]any
			if err := json.Unmarshal(g.Launch, &gLaunch); err != nil {
				t.Fatal(err)
			}
			if gLaunch["effort"] != nil {
				t.Errorf("rolled-back group launch persisted: %s", g.Launch)
			}
			if gLaunch["contextCap"] != float64(70) {
				t.Errorf("group launch missing contextCap: %s", g.Launch)
			}
			pr := g.Projects[0]
			if pr.Bindings["claude"] != 0 {
				t.Errorf("unbound project still has binding: %v", pr.Bindings)
			}
			var pLaunch map[string]any
			if err := json.Unmarshal(pr.Launch, &pLaunch); err != nil {
				t.Fatal(err)
			}
			if pLaunch["effort"] != nil {
				t.Errorf("rolled-back project launch persisted: %s", pr.Launch)
			}
			if pLaunch["autoRestart"] != true {
				t.Errorf("project launch missing autoRestart: %s", pr.Launch)
			}
		}
	}
}
