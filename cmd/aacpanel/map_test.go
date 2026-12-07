package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/host"
	"aacpanel/internal/store"
)

func tree() []store.Profile {
	return []store.Profile{
		{
			ID: 1, Name: "personal", Launch: json.RawMessage(`{"model":"opus"}`),
			Groups: []store.ProfileGroup{
				{ID: 10, Name: "Services", Projects: []store.ProfileProject{
					{ID: 100, GroupID: 10, Name: "aacpanel", Path: "/srv/proj/Beta/service/aacpanel",
						Launch: json.RawMessage(`{"effort":"low"}`)},
					{ID: 101, GroupID: 10, Name: "the main host session", Path: "/home/u", Session: "home"},
				}},
				{ID: 11, Name: "Empty"},
			},
		},
		{
			ID: 2, Name: "work",
			Groups: []store.ProfileGroup{
				{ID: 20, Name: "CLIENT", Projects: []store.ProfileProject{
					{ID: 200, GroupID: 20, Name: "the work contour panel", Path: "/srv/proj/Labs/aacpanel"},
				}},
			},
		},
		{ID: 3, Name: "empty"},
	}
}

// codex is offered in a project of a contour whose codex home is the home of
// its first account — no home the host lists pairs with it — only where an
// account of codex is bound to the project, by itself, its group or its
// contour, a contour with a directory of its own or none alike: otherwise its
// start is refused. A contour with a codex home the host lists starts codex
// on it.
func TestCodexIsOfferedWhereItsStartHasAHome(t *testing.T) {
	account := "/home/u/.aacpanel/contours/team/codex/accounts/c1"
	contour := func(dir, codex string, bound map[string]int) store.Profile {
		return store.Profile{ID: 4, Name: "team", ConfigDir: dir, CodexHome: codex, Bindings: bound,
			Groups: []store.ProfileGroup{
				{ID: 40, Name: "Bound", Bindings: map[string]int{"codex": 7}, Projects: []store.ProfileProject{
					{ID: 400, GroupID: 40, Name: "by-group", Path: "/srv/proj/a"},
				}},
				{ID: 41, Name: "Loose", Projects: []store.ProfileProject{
					{ID: 410, GroupID: 41, Name: "unbound", Path: "/srv/proj/b"},
					{ID: 411, GroupID: 41, Name: "by-project", Path: "/srv/proj/c", Bindings: map[string]int{"codex": 7}},
					{ID: 412, GroupID: 41, Name: "claude-bound", Path: "/srv/proj/d", Bindings: map[string]int{"claude": 3}},
				}},
			}}
	}
	offs := func(p store.Profile) map[string]bool {
		out := map[string]bool{}
		for _, g := range profileMap([]store.Profile{p}, "/home/u")[0].Groups {
			for _, pr := range g.Projects {
				out[pr.Name] = pr.CodexOff != ""
				if pr.CodexOff != "" && !strings.Contains(pr.CodexOff, "contour team") {
					t.Errorf("%s is off saying %q", pr.Name, pr.CodexOff)
				}
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		p    store.Profile
		want map[string]bool
	}{
		"accounts alone": {contour("", account, nil),
			map[string]bool{"by-group": false, "unbound": true, "by-project": false, "claude-bound": true}},
		"a directory of its own": {contour("/home/u/.claude-team", account, nil),
			map[string]bool{"by-group": false, "unbound": true, "by-project": false, "claude-bound": true}},
		"bound at the contour": {contour("", account, map[string]int{"codex": 7}),
			map[string]bool{"by-group": false, "unbound": false, "by-project": false, "claude-bound": false}},
		"a home the host lists": {contour("", "/home/u/.codex-profiles/team", nil),
			map[string]bool{"by-group": false, "unbound": false, "by-project": false, "claude-bound": false}},
	} {
		if got := offs(c.p); !maps.Equal(got, c.want) {
			t.Errorf("%s: codex off %v, meant %v", name, got, c.want)
		}
	}
}

func TestProfileMapShape(t *testing.T) {
	out := profileMap(tree(), "/home/u")

	if len(out) != 2 {
		t.Fatalf("%d profiles, expected 2 (an empty profile does not go into the tree): %+v", len(out), out)
	}
	if out[0].Profile != "personal" || out[1].Profile != "work" {
		t.Errorf("the top level is not named by profile: %q, %q", out[0].Profile, out[1].Profile)
	}
	if len(out[0].Groups) != 1 {
		t.Errorf("an empty group got into the tree: %+v", out[0].Groups)
	}

	projects := out[0].Groups[0].Projects
	if len(projects) != 2 {
		t.Fatalf("%d projects, expected 2", len(projects))
	}
	if projects[0].Session != "aacpanel" {
		t.Errorf("the session name taken from the directory gave %q", projects[0].Session)
	}
	if projects[1].Session != "home" {
		t.Errorf("the explicit session name was lost: %q — the home session would be named after its directory", projects[1].Session)
	}
	if projects[0].ID != 100 {
		t.Errorf("the project id did not arrive: %+v", projects[0])
	}

	raw, err := json.Marshal(out[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"profile"`, `"groups"`, `"name"`, `"projects"`, `"path"`, `"session"`, `"comment"`, `"id"`} {
		if !strings.Contains(string(raw), field) {
			t.Errorf("the tree has no %s field: %s", field, raw)
		}
	}
}

func TestLocateProject(t *testing.T) {
	list := tree()

	t.Run("by id", func(t *testing.T) {
		found, err := locateProject(list, 200, "", "", nil, nil)
		if err != nil || found == nil {
			t.Fatalf("the project was not found by id: %v", err)
		}
		if found.project.Path != "/srv/proj/Labs/aacpanel" || found.profile.Name != "work" {
			t.Errorf("the wrong project was found: %+v", found)
		}
	})

	t.Run("an id absent from the map is a refusal, not a search further", func(t *testing.T) {
		if _, err := locateProject(list, 999, "", "aacpanel", nil, nil); err == nil {
			t.Error("an id that does not exist silently led to a search by name")
		}
	})

	t.Run("by working directory", func(t *testing.T) {
		found, err := locateProject(list, 0, "/srv/proj/Labs/aacpanel/", "", nil, nil)
		if err != nil || found == nil {
			t.Fatalf("the project was not found by directory: %v", err)
		}
		if found.project.ID != 200 {
			t.Errorf("by directory project %d was found", found.project.ID)
		}
	})

	t.Run("by session name", func(t *testing.T) {
		found, err := locateProject(list, 0, "", "home", nil, nil)
		if err != nil || found == nil {
			t.Fatalf("the project was not found by session name: %v", err)
		}
		if found.project.ID != 101 {
			t.Errorf("by name project %d was found", found.project.ID)
		}
	})

	t.Run("by directory name", func(t *testing.T) {
		found, err := locateProject(list, 0, "", "u", nil, nil)
		if err != nil || found == nil {
			t.Fatalf("the project was not found by directory name: %v", err)
		}
		if found.project.ID != 101 {
			t.Errorf("by directory name project %d was found", found.project.ID)
		}
	})

	t.Run("an ambiguous name is a refusal with a list", func(t *testing.T) {
		_, err := locateProject(list, 0, "", "aacpanel", nil, nil)
		if err == nil {
			t.Fatal("an ambiguous name opened the first project that turned up")
		}
		for _, want := range []string{"personal", "work"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q does not carry profile %q — there is nothing to choose from", err, want)
			}
		}
	})

	roots := []string{"/srv/proj", "/home/u"}
	worktrees := map[string]string{"/srv/proj/Labs/aacpanel-fix": "/srv/proj/Labs/aacpanel"}
	owner := []struct {
		name, cwd string
		want      int
	}{
		{"a worktree kept inside the project", "/srv/proj/Labs/aacpanel/.claude/worktrees/fix", 200},
		{"a directory inside the project", "/srv/proj/Beta/service/aacpanel/web", 100},
		{"a git worktree kept beside the repository", "/srv/proj/Labs/aacpanel-fix", 200},
		{"a directory inside such a worktree", "/srv/proj/Labs/aacpanel-fix/web", 200},
	}
	for _, c := range owner {
		t.Run(c.name+" belongs to its project and is resumed where it ran", func(t *testing.T) {
			found, err := locateProject(list, 0, c.cwd, "fix", worktrees, roots)
			if err != nil || found == nil {
				t.Fatalf("the project of %s was not found: %v", c.cwd, err)
			}
			if found.project.ID != c.want || found.at != c.cwd {
				t.Errorf("project %d at %q, expected %d at %q", found.project.ID, found.at, c.want, c.cwd)
			}
		})
	}

	t.Run("the home directory owns nothing under it", func(t *testing.T) {
		found, err := locateProject(list, 0, "/home/u/.local/state/bench/worktree", "worktree", worktrees, roots)
		if err != nil || found != nil {
			t.Errorf("a directory under home went to %+v (%v) — it would start in the home session's contour", found, err)
		}
	})

	t.Run("not found is not a refusal", func(t *testing.T) {
		found, err := locateProject(list, 0, "", "no-such-name", nil, nil)
		if err != nil || found != nil {
			t.Errorf("a name that was not found gave %v / %+v — a quiet do not know was expected", err, found)
		}
	})
}

// A live session is placed in the project a resume of it would carry. The
// screens read that from the snapshot instead of guessing by the name, and a
// session run in a worktree does not share its name with the project.
func TestLiveSessionsCarryTheirProject(t *testing.T) {
	roots := []string{"/srv/proj", "/home/u"}
	worktrees := map[string]string{"/srv/proj/Labs/aacpanel-fix": "/srv/proj/Labs/aacpanel"}
	payload := []byte(`{"at":7,"sessions":[` +
		`{"session":"fingerprint","cwd":"/srv/proj/Labs/aacpanel-fix","tokens":5},` +
		`{"session":"aacpanel-2","cwd":"/srv/proj/Beta/service/aacpanel/web"},` +
		`{"session":"home","cwd":"/elsewhere"},` +
		`{"session":"stray","cwd":"/srv/proj/Stray"},` +
		`{"session":"aacpanel","cwd":"/elsewhere"}]}`)

	var out struct {
		At       int                          `json:"at"`
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(sessionsByProject(payload, tree(), worktrees, roots), &out); err != nil {
		t.Fatalf("the snapshot was not parsed: %v", err)
	}
	if out.At != 7 || len(out.Sessions) != 5 {
		t.Fatalf("the snapshot lost its fields: at %d, %d sessions", out.At, len(out.Sessions))
	}

	want := map[string]int{"fingerprint": 200, "aacpanel-2": 100, "home": 101, "stray": 0, "aacpanel": 0}
	for _, row := range out.Sessions {
		name := textField(row, "session")
		raw, ok := row["project"]
		if !ok {
			t.Errorf("%s: no project word at all — the screen falls back to its own guess", name)
			continue
		}
		var got *struct {
			ID      int    `json:"id"`
			Group   string `json:"group"`
			Session string `json:"session"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: the project was not parsed: %v", name, err)
		}
		id := 0
		if got != nil {
			id = got.ID
		}
		if id != want[name] {
			t.Errorf("%s went to project %d, expected %d", name, id, want[name])
		}
		if name == "fingerprint" && (got == nil || got.Group != "CLIENT" || got.Session != "aacpanel") {
			t.Errorf("the worktree session lost the group or the session name of its project: %+v", got)
		}
	}
	if string(out.Sessions[0]["tokens"]) != "5" {
		t.Errorf("the rest of the row was lost: %s", out.Sessions[0]["tokens"])
	}
}

func hostServer(t *testing.T, snapshot string) (*Server, string) {
	t.Helper()
	srv, root := profilesServer(t)
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(snapshot), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.host = host.NewReader(path)
	return srv, root
}

func hostMap(t *testing.T, srv *Server) []profileNode {
	t.Helper()
	w := httptest.NewRecorder()
	srv.apiHost(w, httptest.NewRequest(http.MethodGet, "/api/host", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}
	var out struct {
		Profiles []profileNode `json:"profileMap"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("the snapshot was not parsed: %v", err)
	}
	return out.Profiles
}

func TestHostMapComesFromDBPG(t *testing.T) {
	const snapshot = `{"at":1}`

	t.Run("an empty map means no field at all", func(t *testing.T) {
		srv, _ := hostServer(t, snapshot)
		if profiles := hostMap(t, srv); len(profiles) != 0 {
			t.Fatalf("with an empty map the snapshot still carries something: %+v", profiles)
		}
	})

	t.Run("a filled map gives the tree", func(t *testing.T) {
		srv, root := hostServer(t, snapshot)
		id := fillMap(t, srv, root)

		profiles := hostMap(t, srv)
		if len(profiles) != 1 {
			t.Fatalf("%d profiles, expected one: %+v", len(profiles), profiles)
		}
		if profiles[0].Profile != "personal" {
			t.Errorf("the top level is named %q, not by profile", profiles[0].Profile)
		}
		if len(profiles[0].Groups) != 1 || len(profiles[0].Groups[0].Projects) != 1 {
			t.Fatalf("the tree is wrong: %+v", profiles)
		}
		got := profiles[0].Groups[0].Projects[0]
		if got.ID != id {
			t.Errorf("project id %d, expected %d — the panel will not be able to ask to open it", got.ID, id)
		}
		if got.Session != "aacpanel" {
			t.Errorf("session name %q — by it the screen matches live sessions with projects", got.Session)
		}
	})

	t.Run("a live session in a worktree beside the repository carries its project", func(t *testing.T) {
		srv, root := hostServer(t, snapshot)
		id := fillMap(t, srv, root)
		repo, worktree := filepath.Join(root, "aacpanel"), filepath.Join(root, "aacpanel-fix")
		srv.host = host.NewReader(snapshotWith(t, `{"at":1,"sessions":[{"session":"fix","cwd":"`+worktree+`"}],`+
			`"projects":{"at":1,"dirs":[{"path":"`+worktree+`","kind":"project","git":true,"worktreeOf":"`+repo+`"}]}}`))

		w := httptest.NewRecorder()
		srv.apiHost(w, httptest.NewRequest(http.MethodGet, "/api/host", nil))
		var out struct {
			Sessions []struct {
				Project *struct {
					ID int `json:"id"`
				} `json:"project"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("the snapshot was not parsed: %v", err)
		}
		if len(out.Sessions) != 1 || out.Sessions[0].Project == nil || out.Sessions[0].Project.ID != id {
			t.Errorf("the worktree session went out as %s — the screens show it outside the map", w.Body.String())
		}
	})

	// The walk of the projects stops at a directory that looks like a
	// project, and a folder of worktrees under one is never walked: the agent
	// names the repository of a live session's worktree on the session
	// itself. A worktree of a repository the map does not hold is of no
	// project.
	t.Run("a live session in a worktree the walk did not reach carries the project of its repository", func(t *testing.T) {
		srv, root := hostServer(t, snapshot)
		id := fillMap(t, srv, root)
		repo := filepath.Join(root, "aacpanel")
		worktree := filepath.Join(root, "Labs", "worktrees", "aacpanel-fix")
		stranger := filepath.Join(root, "Labs", "worktrees", "shop-fix")
		srv.host = host.NewReader(snapshotWith(t, `{"at":1,"sessions":[`+
			`{"session":"fix","cwd":"`+worktree+`","checkout":"`+repo+`"},`+
			`{"session":"shop","cwd":"`+stranger+`","checkout":"`+filepath.Join(root, "Labs", "shop")+`"}],`+
			`"projects":{"at":1,"dirs":[{"path":"`+filepath.Join(root, "Labs")+`","kind":"project"}]}}`))

		w := httptest.NewRecorder()
		srv.apiHost(w, httptest.NewRequest(http.MethodGet, "/api/host", nil))
		var out struct {
			Sessions []struct {
				Session string `json:"session"`
				Project *struct {
					ID int `json:"id"`
				} `json:"project"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("the snapshot was not parsed: %v", err)
		}
		got := map[string]*struct {
			ID int `json:"id"`
		}{}
		for _, s := range out.Sessions {
			got[s.Session] = s.Project
		}
		if got["fix"] == nil || got["fix"].ID != id {
			t.Errorf("the worktree session went out as %s — the screens show it outside the map", w.Body.String())
		}
		if got["shop"] != nil {
			t.Errorf("a worktree of a repository the map does not hold was given project %d", got["shop"].ID)
		}
	})
}

func fillMap(t *testing.T, srv *Server, root string) int {
	t.Helper()
	name, dir := "personal", filepath.Join(root, "aacpanel")
	profile, err := srv.db.CreateProfile(t.Context(), store.ProfileEdit{
		Name: &name, ConfigDir: &root, Launch: json.RawMessage(`{"model":"opus"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	group := "Services"
	g, err := srv.db.CreateGroup(t.Context(), profile.ID, store.GroupEdit{Name: &group})
	if err != nil {
		t.Fatal(err)
	}
	project := "aacpanel"
	p, err := srv.db.CreateProject(t.Context(), g.ID, store.ProjectEdit{
		Name: &project, Path: &dir, Launch: json.RawMessage(`{"effort":"high"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// A session opened in a project of the map under a name of its own comes up
// under it, not under the project's: the executor makes it free.
func TestSessionOpenOfAProjectTakesTheNameAskedPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	id := fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "session probe started"})
	srv.exec, srv.auth = client, &auth.Service{}
	w := post(t, srv, `{"kind":"session.open","target":"probe","params":{"project":`+strconv.Itoa(id)+`}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}
	if got := <-fake.got; got.Project == nil || got.Project.Session != "probe" || got.Target != "probe" {
		t.Errorf("the executor was asked to open %+v", got)
	}
}

func TestSessionOpenCarriesProjectToExecutorPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	id := fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "session aacpanel started"})
	srv.exec, srv.auth = client, &auth.Service{}

	w := post(t, srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(id)+`}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}

	got := <-fake.got
	if got.Project == nil {
		t.Fatal("a name without a project went to the executor — there is nothing left on the host to find it with")
	}
	if want := filepath.Join(root, "aacpanel"); got.Project.Path != want {
		t.Errorf("path %q, expected %q", got.Project.Path, want)
	}
	if got.Project.Session != "aacpanel" {
		t.Errorf("session name %q", got.Project.Session)
	}
	var launch map[string]any
	if err := json.Unmarshal(got.Project.Launch, &launch); err != nil {
		t.Fatalf("the launch parameters were not parsed: %v", err)
	}
	if launch["model"] != "opus" {
		t.Errorf("the profile parameters were not poured in: %v", launch)
	}
	if launch["effort"] != "high" {
		t.Errorf("the project parameters were lost: %v", launch)
	}

	list, err := srv.db.Actions(t.Context(), store.ActionsReq{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("the action did not reach the action log")
	}
	if raw, _ := json.Marshal(list[0].Params); !strings.Contains(string(raw), filepath.Join(root, "aacpanel")) {
		t.Errorf("the action log has no path: %s", raw)
	}
}

func TestProjectPathIsCheckedBeforeExecutorPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	id := fillMap(t, srv, root)
	client, fake := startFakeExec(t, action.Response{OK: true})
	srv.exec, srv.auth = client, &auth.Service{}

	if err := srv.db.UseProjectRoots([]string{filepath.Join(t.TempDir(), "other")}); err != nil {
		t.Fatal(err)
	}

	w := post(t, srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(id)+`}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, expected 400: %s", w.Code, w.Body.String())
	}
	select {
	case got := <-fake.got:
		t.Fatalf("the request went to the executor after all: %+v", got)
	default:
	}
}

func TestProfileMapPutsDefaultProfileFirst(t *testing.T) {
	work := store.Profile{
		ID: 1, Name: "work", Prefix: "/srv/proj/Labs", Sort: 0,
		Groups: []store.ProfileGroup{{ID: 10, Name: "CLIENT", Projects: []store.ProfileProject{
			{ID: 100, GroupID: 10, Name: "the work contour panel", Path: "/srv/proj/Labs/aacpanel"},
		}}},
	}
	other := store.Profile{
		ID: 2, Name: "acme", Prefix: "/srv/proj/Acme", Sort: 1,
		Groups: []store.ProfileGroup{{ID: 20, Name: "Infra", Projects: []store.ProfileProject{
			{ID: 200, GroupID: 20, Name: "infra", Path: "/srv/proj/Acme/infra"},
		}}},
	}
	home := store.Profile{
		ID: 3, Name: "personal", Sort: 2,
		Groups: []store.ProfileGroup{{ID: 30, Name: "Services", Projects: []store.ProfileProject{
			{ID: 300, GroupID: 30, Name: "the main host session", Path: "/home/u", Session: "home"},
		}}},
	}

	list := []store.Profile{work, other, home}
	out := profileMap(list, "/home/u")
	if len(out) != 3 {
		t.Fatalf("%d profiles, expected 3: %+v", len(out), out)
	}
	if out[0].Profile != "personal" {
		t.Errorf("the first profile is %q: sessions whose contour is not recognised land on it, "+
			"and the main host session would go to the wrong profile", out[0].Profile)
	}
	if out[1].Profile != "work" || out[2].Profile != "acme" {
		t.Errorf("the order of the other profiles was rearranged: %q, %q", out[1].Profile, out[2].Profile)
	}
	if list[0].Name != "work" || list[2].Name != "personal" {
		t.Errorf("the map was rearranged in place: %q … %q", list[0].Name, list[2].Name)
	}
}

// The contour kept in the default config directory of the owner is marked
// default, wherever the map puts it and whatever it is called: the screens take
// it for the personal one. A tilde reads as the owner's home.
func TestProfileMapMarksTheContourOfTheDefaultConfig(t *testing.T) {
	list := tree()
	list[0].ConfigDir = "/home/u/.claude-profiles/lab"
	list[1].Prefix, list[1].ConfigDir = "/srv/proj/Labs", "~/.claude/"
	out := profileMap(list, "/home/u")
	if len(out) != 2 || out[0].Profile != "personal" || out[1].Profile != "work" {
		t.Fatalf("the map came out as %+v", out)
	}
	if out[0].Default || !out[1].Default {
		t.Errorf("default is marked on %v and %v, expected on the contour in ~/.claude only, not on the first",
			out[0].Default, out[1].Default)
	}
	if got := profileMap(list, ""); got[0].Default || got[1].Default {
		t.Error("with no home known a contour is marked default all the same")
	}
}

func TestProfileMapAddressesContourByID(t *testing.T) {
	list := tree()
	list[0].ConfigDir = "/home/u/.claude"
	out := profileMap(list, "/home/u")
	if len(out) == 0 {
		t.Fatal("the tree is empty")
	}
	if out[0].ID != list[0].ID {
		t.Errorf("a node without the id of its map entry: %+v", out[0])
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), ".claude") {
		t.Errorf("the config directory went out into the tree: %s", raw)
	}
}

// The map tells the sheet of New what to offer: every project names the agent
// it starts, claude said in full, and a contour the codex home it has — none
// where the host has none, so the sheet switches codex off for its projects.
func TestProfileMapNamesTheAgentAndTheCodexHome(t *testing.T) {
	list := tree()
	list[0].Groups[0].Projects[0].Launch = json.RawMessage(`{"effort":"low","agent":"codex"}`)
	list[0].CodexHome = "/home/u/.codex"
	store.FillEffective(list)

	out := profileMap(list, "/home/u")
	if len(out) != 2 {
		t.Fatalf("the map came out as %+v", out)
	}
	projects := out[0].Groups[0].Projects
	if projects[0].Agent != "codex" || projects[1].Agent != "claude" || out[1].Groups[0].Projects[0].Agent != "claude" {
		t.Errorf("the agents went out as %q, %q, %q: the codex project and two of claude were meant",
			projects[0].Agent, projects[1].Agent, out[1].Groups[0].Projects[0].Agent)
	}
	if out[0].CodexHome != "/home/u/.codex" || out[1].CodexHome != "" {
		t.Errorf("the codex homes went out as %q and %q", out[0].CodexHome, out[1].CodexHome)
	}
	raw, err := json.Marshal(out[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"agent":"claude"`) || strings.Contains(string(raw), "codexHome") {
		t.Errorf("a contour without codex went out as %s", raw)
	}
}

// The codex home of a contour comes from the collector's word about the host,
// and reaches the map the screens draw from.
func TestTheMapCarriesTheCodexHomeTheCollectorFoundPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	fillMap(t, srv, root)
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[{"name":"personal","configDir":"`+root+
		`","codexHome":"/home/u/.codex"}]}`))

	profiles := hostMap(t, srv)
	if len(profiles) != 1 || len(profiles[0].Groups) != 1 {
		t.Fatalf("the map came out as %+v", profiles)
	}
	if profiles[0].CodexHome != "/home/u/.codex" {
		t.Errorf("the contour went out with the codex home %q", profiles[0].CodexHome)
	}
	if got := profiles[0].Groups[0].Projects[0].Agent; got != "claude" {
		t.Errorf("a project that names no agent went out as %q", got)
	}
}

// A contour whose claude home moved into the panel's root keeps on the map
// the link the move left at the old place, while the host's registry may
// name the home of its account, the collector listing that home under the
// contour's name: the row is the contour's all the same. The map carries its
// codex home, so New offers codex where an account of codex is bound; the
// home is no account of the host the map lacks; and it is not the host's own,
// so an account of claude is bound at the contour. A row of the name whose
// directory is no home of the contour's account stays apart. The start goes
// as the sheet offers it: codex on the account of codex the contour binds,
// and agy refused for want of an account of its own.
func TestAContourWhoseHomeMovedKeepsItsRowOfTheHostPG(t *testing.T) {
	srv, root := hostServer(t, `{"at":1}`)
	var fake *fakeExec
	srv.exec, fake = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	srv.auth = &auth.Service{}
	mux := profilesMux(srv)
	home := func(contour, agent string) string {
		return "/home/u/.aacpanel/contours/" + contour + "/" + agent + "/accounts/" + contour
	}
	// A contour named in Cyrillic: its name is a directory of the panel's root
	// all the same.
	const algo = "\u0410\u043b\u0433\u043e"
	contours, projects, claude := map[string]int{}, map[string]int{}, map[string]int{}
	for name, old := range map[string]string{"Evirma": "evirma", algo: "algo"} {
		if err := os.MkdirAll(filepath.Join(root, old), 0o755); err != nil {
			t.Fatal(err)
		}
		contour := idOf(t, profilePost(t, mux, "/api/profiles",
			`{"name":"`+name+`","configDir":"/home/u/.claude-profiles/`+old+`"}`), "profile")
		group := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Work"}`), "group")
		projects[name] = idOf(t, profilePost(t, mux, "/api/groups/"+strconv.Itoa(group)+"/projects",
			`{"name":"`+old+`","path":"`+root+"/"+old+`"}`), "project")
		at := "/api/profiles/" + strconv.Itoa(contour)
		codex := idOf(t, profilePost(t, mux, at+"/accounts", `{"agent":"codex","name":"`+name+`"}`), "account")
		if code, body := profileCode(t, mux, http.MethodPut, at+"/bindings/codex", `{"account":`+strconv.Itoa(codex)+`}`); code != http.StatusOK {
			t.Fatalf("binding codex at %s gave %d %s", name, code, body)
		}
		contours[name] = contour
		claude[name] = idOf(t, profilePost(t, mux, at+"/accounts", `{"agent":"claude","name":"`+name+`"}`), "account")
	}
	row := func(name, dir string) string {
		return `{"name":"` + name + `","configDir":"` + dir + `","auth":"token","codexHome":"` + home(name, "codex") + `"}`
	}

	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[`+
		row("Evirma", home("Evirma", "claude"))+`,`+row(algo, home(algo, "claude"))+`]}`))
	served := map[string]profileNode{}
	for _, c := range hostMap(t, srv) {
		served[c.Profile] = c
	}
	for name := range contours {
		c := served[name]
		if c.CodexHome != home(name, "codex") {
			t.Errorf("contour %s went out with the codex home %q, meant %q", name, c.CodexHome, home(name, "codex"))
		}
		for _, g := range c.Groups {
			for _, p := range g.Projects {
				if p.CodexOff != "" || p.Bound["codex"] == 0 {
					t.Errorf("project %s of %s went out with codex off (%q), bound %v", p.Name, name, p.CodexOff, p.Bound)
				}
			}
		}
	}
	if accounts := profileGet(t, mux, "/api/profiles")["accounts"].([]any); len(accounts) != 0 {
		t.Errorf("the moved homes went out as accounts of the host the map lacks: %v", accounts)
	}
	for name, contour := range contours {
		if code, body := profileCode(t, mux, http.MethodPut, "/api/profiles/"+strconv.Itoa(contour)+"/bindings/claude",
			`{"account":`+strconv.Itoa(claude[name])+`}`); code != http.StatusOK {
			t.Errorf("the claude account of %s was refused at its moved contour: %d %s", name, code, body)
		}
	}
	for name, project := range projects {
		open := func(agent string) *httptest.ResponseRecorder {
			return post(t, srv, `{"kind":"session.open","target":"`+agent+`","params":{"project":`+strconv.Itoa(project)+
				`,"agent":"`+agent+`"}}`)
		}
		if w := open("codex"); w.Code != http.StatusOK {
			t.Errorf("codex of %s was refused: %d %s", name, w.Code, w.Body.String())
		} else if got := asked(t, fake, action.SessionOpen).Project; got == nil || got.Account == nil ||
			*got.Account != (action.AccountRef{Contour: name, Agent: "codex", Name: name}) {
			t.Errorf("codex of %s went as %+v", name, got)
		}
		if w := open("agy"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account bound") {
			t.Errorf("agy of %s with no account of its own gave %d %s", name, w.Code, w.Body.String())
		}
	}
	notAsked(t, fake, action.SessionOpen)

	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[`+row("Evirma", "/home/u/.claude-other")+`]}`))
	for _, c := range hostMap(t, srv) {
		if c.CodexHome != "" {
			t.Errorf("contour %s took the codex home %q of a row whose directory is none of its homes", c.Profile, c.CodexHome)
		}
	}
	if accounts := profileGet(t, mux, "/api/profiles")["accounts"].([]any); len(accounts) != 1 {
		t.Errorf("a row of the name whose directory is none of the contour's homes went out as %v", accounts)
	}
}
