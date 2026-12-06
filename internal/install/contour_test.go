package install

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/stream"
)

// mapPanel is the panel's local listener as the move of a contour speaks to
// it: the map with its accounts and bindings, and every request that changes
// it, by method, path and body.
type mapPanel struct {
	mu       sync.Mutex
	view     mapView
	next     int
	down     bool
	requests []string
	// stale is how many bindings the panel refuses first, as it does while
	// the collector's snapshot says the home is the host's own still.
	stale int
	// busy are the accounts the panel refuses to delete, with why, as it
	// does while the executor finds a process on the home.
	busy map[int]string
}

func (p *mapPanel) handler() http.Handler {
	mux := http.NewServeMux()
	profile := func(r *http.Request) *mapContour {
		id, _ := strconv.Atoi(r.PathValue("id"))
		for i := range p.view.Profiles {
			if p.view.Profiles[i].ID == id {
				return &p.view.Profiles[i]
			}
		}
		return nil
	}
	mux.HandleFunc("GET /api/profiles", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(p.view)
	})
	mux.HandleFunc("POST /api/profiles/{id}/accounts", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Agent, Name string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		p.next++
		a := mapAccount{ID: 100 + p.next, Agent: body.Agent, Name: body.Name}
		c := profile(r)
		c.Accounts = append(c.Accounts, a)
		_ = json.NewEncoder(w).Encode(map[string]any{"account": a})
	})
	mux.HandleFunc("PUT /api/profiles/{id}/bindings/{agent}", func(w http.ResponseWriter, r *http.Request) {
		if p.stale > 0 {
			p.stale--
			http.Error(w, "conflict with an existing entry: the claude home of contour work is the host's own still", http.StatusConflict)
			return
		}
		var body struct{ Account int }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		c := profile(r)
		if c.Bindings == nil {
			c.Bindings = map[string]int{}
		}
		c.Bindings[r.PathValue("agent")] = body.Account
		_, _ = w.Write([]byte("{}"))
	})
	mux.HandleFunc("DELETE /api/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		if why, ok := p.busy[id]; ok {
			http.Error(w, why, http.StatusConflict)
			return
		}
		for i := range p.view.Profiles {
			c := &p.view.Profiles[i]
			c.Accounts = slices.DeleteFunc(c.Accounts, func(a mapAccount) bool { return a.ID == id })
			for agent, bound := range c.Bindings {
				if bound == id {
					delete(c.Bindings, agent)
				}
			}
		}
		_, _ = w.Write([]byte("{}"))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.down {
			http.Error(w, "starting", http.StatusBadGateway)
			return
		}
		if r.Method != http.MethodGet {
			raw, _ := io.ReadAll(r.Body)
			p.requests = append(p.requests, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(raw)))
			r.Body = io.NopCloser(strings.NewReader(string(raw)))
		}
		mux.ServeHTTP(w, r)
	})
}

func (p *mapPanel) changes() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

// contourRig is an install on a root of the panel's own whose host lists two
// homes of a working contour, besides the personal ones: claude's
// ~/.claude-work, which the wrapper's registry names too, and codex's
// ~/.codex-profiles/work, whose sign-in the home ~/.codex-profiles/other
// shares by a link. The install wired both, the panel's map has contour work
// of ~/.claude-work, and nothing runs on the machine.
type contourRig struct {
	*rig
	root, hostEnv, registry string
	claude, codex, other    string
	hostWas, registryWas    string
	transcript              string
	panel                   *mapPanel
}

func newContourRig(t *testing.T) *contourRig {
	t.Helper()
	g := &contourRig{rig: newLayoutRig(t)}
	g.root = g.in.paths().Root()
	g.write(filepath.Join(g.root, "layout"), "1\n", 0o600)
	g.hostEnv = g.in.hostEnvPath()
	w := g.in.wiring()

	g.claude = filepath.Join(g.home, ".claude-work")
	settings, _, err := Wire([]byte(sharedSettings), w)
	if err != nil {
		t.Fatal(err)
	}
	server, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"aacpanel": PanelServer(w)}, "numStartups": 7})
	if err != nil {
		t.Fatal(err)
	}
	g.transcript = filepath.Join("projects", "-home-u-site", "5e1f0c2a-0000-4000-8000-000000000001.jsonl")
	for rel, body := range map[string]string{
		".credentials.json":          `{"claudeAiOauth":{"accessToken":"sk-ant-oat-test"}}`,
		".claude.json":               string(server),
		"settings.json":              string(settings),
		"policy-limits.json":         `{"limits":[]}`,
		"backups/.claude.json.1":     "{}",
		"history.jsonl":              `{"display":"hi"}` + "\n",
		g.transcript:                 `{"type":"user","message":"before the move"}` + "\n",
		"plugins/installed.json":     `{"plugins":{}}`,
		"projects/-home-u-site/x.md": "memory",
	} {
		g.write(filepath.Join(g.claude, rel), body, 0o600)
	}
	if err := os.Symlink(filepath.Join(g.home, ".claude", "skills"), filepath.Join(g.claude, "skills")); err != nil {
		t.Fatal(err)
	}

	g.codex = filepath.Join(g.home, ".codex-profiles", "work")
	g.other = filepath.Join(g.home, ".codex-profiles", "other")
	hooks, config, _, err := WireCodex(nil, []byte(sharedConfig), codexHooksFile(g.codex), w)
	if err != nil {
		t.Fatal(err)
	}
	if config, _, err = WireCodexServer(config, CodexServer(w)); err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"auth.json":                   `{"tokens":{"access_token":"codex-test"}}`,
		"hooks.json":                  string(hooks),
		"config.toml":                 string(config),
		"sessions/2026/12/02/r.jsonl": `{"type":"session_meta"}` + "\n",
		"state_5.sqlite":              "sqlite",
	} {
		g.write(filepath.Join(g.codex, rel), body, 0o600)
	}
	g.write(filepath.Join(g.other, "config.toml"), sharedConfig, 0o600)
	if err := os.Symlink(filepath.Join(g.codex, "auth.json"), filepath.Join(g.other, "auth.json")); err != nil {
		t.Fatal(err)
	}

	g.registry = filepath.Join(g.home, ".claude-profiles", "registry")
	g.registryWas = "# profile|prefix|config|token\nwork|/home/u/work|~/.claude-work|-\n"
	g.write(g.registry, g.registryWas, 0o644)
	g.hostWas = "AACP_HOST=lab\n" +
		"AACP_CLAUDE_HOME=~/.claude:~/.claude-work\n" +
		"# the homes of codex, one daemon each\n" +
		"AACP_CODEX_HOMES=" + filepath.Join(g.home, ".codex") + ":" + g.codex + ":" + g.other + "\n" +
		"AACP_CLAUDE_REGISTRY=~/.claude-profiles/registry\n"
	g.write(g.hostEnv, g.hostWas, 0o644)

	g.panel = &mapPanel{view: mapView{Profiles: []mapContour{
		{ID: 1, Name: "personal", ConfigDir: filepath.Join(g.home, ".claude")},
		{ID: 2, Name: "work", ConfigDir: g.claude},
	}}}
	srv := httptest.NewServer(g.panel.handler())
	t.Cleanup(srv.Close)
	g.in.Local = srv.URL

	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = "/proc" })
	g.says([]string{"systemctl", "--user", "restart", execService}, "")
	g.says([]string{"sudo", "-n", "bash", filepath.Join(g.clone, "deploy/install/root.sh"), "restart-agent", "--user", "u"}, "")
	return g
}

// contour runs an action of contour the way the command does, and gives what
// it said.
func (g *contourRig) contour(action, dir string) ([]string, error) {
	g.t.Helper()
	steps, err := g.in.ContourSteps(action, dir)
	if err != nil {
		return nil, err
	}
	lines := g.said()
	err = Perform(g.r, steps)
	return *lines, err
}

// tree is every entry under dir by its path under it: a link by its target,
// a directory by its mode, a file by its mode and bytes.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			to, err := os.Readlink(p)
			out[rel] = "link " + to
			return err
		case info.IsDir():
			out[rel] = "dir " + info.Mode().Perm().String()
		default:
			raw, err := os.ReadFile(p)
			out[rel] = info.Mode().Perm().String() + " " + string(raw)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// machine is the home as the move may touch it, without the installer's own
// record of the run.
func (g *contourRig) machine() map[string]string {
	g.t.Helper()
	out := tree(g.t, g.home)
	own, _ := filepath.Rel(g.home, g.in.f().InstallDir)
	for p := range out {
		if p == own || strings.HasPrefix(p, own+"/") {
			delete(out, p)
		}
	}
	return out
}

func (g *contourRig) agent(name string) contourhome.Agent {
	g.t.Helper()
	a, err := contourhome.Of(g.root, "work", name)
	if err != nil {
		g.t.Fatal(err)
	}
	return a
}

// contourLines are the lines of the manifest a move of a contour left.
func (g *contourRig) contourLines() []string {
	var out []string
	for _, l := range g.lines() {
		if strings.Contains(l, "/.claude-work") || strings.Contains(l, "codex-profiles") || strings.Contains(l, "/contours") ||
			strings.HasPrefix(l, "profile account") {
			out = append(out, l)
		}
	}
	return out
}

// The plan says where the home goes, what the account keeps, what lists it,
// the codex home of the contour to move next, and what the move leaves to the
// registry's owner, and changes nothing.
func TestContourPlanChangesNothing(t *testing.T) {
	g := newContourRig(t)
	before := g.machine()
	said, err := g.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if d := diff(before, g.machine()); len(d) > 0 {
		t.Errorf("the plan changed the machine: %v", d)
	}
	text := strings.Join(said, "\n")
	for _, want := range []string{
		"claude of contour work (the map)",
		"~/.claude-work → ~/.aacpanel/contours/work/claude/shared, renamed on its file system",
		".claude.json, .credentials.json, backups, policy-limits.json — goes to ~/.aacpanel/contours/work/claude/accounts/work",
		"host.env AACP_CLAUDE_HOME: ~/.claude-work taken out",
		"the codex home of contour work, ~/.codex-profiles/work, stays the host's: ./install.sh contour apply " +
			"~/.codex-profiles/work moves it next",
		"⚠ the wrapper's registry ~/.claude-profiles/registry names ~/.claude-work",
		"restarted: " + execService,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "apply stops") {
		t.Errorf("the plan sees a reason to stop:\n%s", text)
	}
	if got := g.panel.changes(); len(got) > 0 {
		t.Errorf("the plan changed the map: %v", got)
	}
}

// apply moves claude's home of the contour into shared/ by rename: the
// account keeps its own — the sign-in, .claude.json, the policies, the
// backups — every other entry is a link to shared/, and the old place is a
// link to the account's home, so a transcript of before the move resumes
// through the account's home at the path it had. host.env lists the home no
// more and the registry is left to its owner; the executor and the collector
// restart, and the map gets the account bound at the contour once, however
// often the move runs. verify holds after it.
// An apply with nobody to ask stops before it moves anything and names both
// flags that answer the name of the first account; --yes takes the name the
// question suggests, the contour's.
func TestContourApplyWithNobodyToAskTakesTheAccountByFlagOrYes(t *testing.T) {
	g := newContourRig(t)
	g.r.Answers = map[string]string{}
	said, err := g.contour("apply", "~/.claude-work")
	if err == nil || !strings.Contains(err.Error(), "pass --account <value> or --yes") {
		t.Fatalf("an apply with nobody to ask: %v\n%s", err, strings.Join(said, "\n"))
	}
	if st, err := os.Lstat(g.claude); err != nil || !st.IsDir() {
		t.Fatalf("the stop moved the home: %v, %v", st, err)
	}
	g.r.Yes = true
	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if to, err := os.Readlink(g.claude); err != nil || to != g.agent("claude").Account("work") {
		t.Errorf("under --yes ~/.claude-work is %q, %v; want a link to the account named after the contour", to, err)
	}
}

// claude makes sessions/ in the home of the account at the start of any run
// on it, and the executor the move restarts probes the account's limits with
// one at once: the home stays in line with shared/ after it, as verify
// checks, though the home moved had no sessions/ of its own.
func TestARunOfClaudeAfterTheMoveKeepsTheHomeInLine(t *testing.T) {
	g := newContourRig(t)
	g.r.Answers = map[string]string{"--account": "work"}
	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	// What claude does at its start, with the home as its CLAUDE_CONFIG_DIR.
	key := filepath.Join(g.agent("claude").Account("work"), "sessions", "13305.1b6e.key")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	g.write(key, `{"peerToken":"t"}`, 0o600)
	said, _ := g.contour("verify", "~/.claude-work")
	if !slices.Contains(said, "✓ the home of account work is in line with shared/") {
		t.Errorf("verify after a run of claude on the home:\n%s", strings.Join(said, "\n"))
	}
}

// TestContourVerifyCountsTheChecksThatDoNotHold: verify ends with how many
// of its checks failed, the noun and the verb agreeing with the count.
func TestContourVerifyCountsTheChecksThatDoNotHold(t *testing.T) {
	g := newContourRig(t)
	g.r.Answers = map[string]string{"--account": "work"}
	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	home := g.agent("claude").Account("work")
	if err := os.Remove(filepath.Join(home, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	_, err := g.contour("verify", "~/.claude-work")
	failedWith(t, err, "1 check of the move does not hold")
	g.write(filepath.Join(home, ".claude.json"), "{}", 0o600)
	_, err = g.contour("verify", "~/.claude-work")
	failedWith(t, err, "2 checks of the move do not hold")
}

func TestContourApplyMovesClaudesHome(t *testing.T) {
	g := newContourRig(t)
	transcript := g.read(filepath.Join(g.claude, g.transcript))
	g.r.Answers = map[string]string{"--account": "main"}
	said, err := g.contour("apply", "~/.claude-work")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	a := g.agent("claude")
	home := a.Account("main")
	if to, err := os.Readlink(g.claude); err != nil || to != home {
		t.Fatalf("~/.claude-work is %q, %v; want a link to %s", to, err, home)
	}
	for _, name := range []string{".credentials.json", ".claude.json", "policy-limits.json", "backups"} {
		if st, err := os.Lstat(filepath.Join(home, name)); err != nil || st.Mode()&fs.ModeSymlink != 0 {
			t.Errorf("the account's own %s is %v, %v in its home", name, st, err)
		}
		if there(filepath.Join(a.Shared(), name)) {
			t.Errorf("the account's own %s stayed in shared/", name)
		}
	}
	for _, name := range []string{"settings.json", "history.jsonl", "projects", "plugins", "skills"} {
		if to, err := os.Readlink(filepath.Join(home, name)); err != nil || to != filepath.Join(a.Shared(), name) {
			t.Errorf("%s of the account's home is %q, %v; want a link to shared/", name, to, err)
		}
	}
	if st, err := os.Lstat(filepath.Join(a.Shared(), g.transcript)); err != nil || !st.Mode().IsRegular() {
		t.Errorf("the transcript is %v, %v in shared/", st, err)
	}
	if got := g.read(filepath.Join(home, g.transcript)); got != transcript {
		t.Errorf("the transcript reads %q through the account's home", got)
	}
	if got := g.read(filepath.Join(g.claude, ".credentials.json")); !strings.Contains(got, "sk-ant-oat-test") {
		t.Errorf("the sign-in reads %q at the old place", got)
	}
	host := g.read(g.hostEnv)
	if want := strings.Replace(g.hostWas, "AACP_CLAUDE_HOME=~/.claude:~/.claude-work", "AACP_CLAUDE_HOME=~/.claude", 1); host != want {
		t.Errorf("host.env is\n%s\nwant\n%s", host, want)
	}
	if got := g.read(g.registry); got != g.registryWas {
		t.Errorf("the registry was changed:\n%s", got)
	}
	text := strings.Join(said, "\n")
	if !strings.Contains(text, "the wrapper's registry ~/.claude-profiles/registry still names ~/.claude-work") {
		t.Errorf("apply does not say what the registry's owner does:\n%s", text)
	}
	for _, c := range []string{"systemctl --user restart " + execService, "restart-agent --user u"} {
		if !slices.ContainsFunc(g.m.Ran, func(r string) bool { return strings.Contains(r, c) }) {
			t.Errorf("%q did not run: %v", c, g.m.Ran)
		}
	}
	want := []string{`POST /api/profiles/2/accounts {"agent":"claude","name":"main"}`, `PUT /api/profiles/2/bindings/claude {"account":101}`}
	if got := g.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("the map was asked %q, want %q", got, want)
	}

	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("apply again: %v\n%s", err, strings.Join(said, "\n"))
	}
	if said, err := g.contour("verify", g.claude); err != nil {
		t.Fatalf("verify: %v\n%s", err, strings.Join(said, "\n"))
	}
	if got := g.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("a move run again asked the map %q, want only %q", got, want)
	}
}

// The panel refuses the binding while the collector's snapshot is the one of
// before the move; apply asks again until the snapshot knows the move.
func TestContourApplyBindsOnceTheSnapshotKnowsTheMove(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	g.panel.stale = 2
	if said, err := g.contour("apply", g.claude); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := g.panel.view.Profiles[1].Bindings["claude"]; got == 0 || g.panel.stale != 0 {
		t.Errorf("contour work is bound to %d after %d refusals left", got, g.panel.stale)
	}
}

// The codex home of the contour is named in the plan of claude's alone, while
// host.env lists it and the host serves codex.
func TestContourPlanNamesTheCodexHomeOfTheContourOnce(t *testing.T) {
	g := newContourRig(t)
	const named = "the codex home of contour work"
	says := func(dir string) bool {
		t.Helper()
		said, err := g.contour("plan", dir)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(strings.Join(said, "\n"), named)
	}
	if says(g.codex) {
		t.Error("the plan of the codex home names itself as the home to move next")
	}
	for _, host := range []string{
		"AACP_CLAUDE_HOME=~/.claude:~/.claude-work\nAACP_CODEX_HOMES=" + g.other + "\n",
		"AACP_AGENTS=claude\nAACP_CLAUDE_HOME=~/.claude:~/.claude-work\nAACP_CODEX_HOMES=" + g.codex + "\n",
	} {
		g.write(g.hostEnv, host, 0o644)
		if says(g.claude) {
			t.Errorf("over host.env\n%s\nthe plan names a codex home of the contour", host)
		}
	}
}

// The plan of the move of the last home a list of host.env names says the
// host reads the personal contour's home then, as with no list at all.
func TestContourPlanSaysTheHomeAnEmptyListReads(t *testing.T) {
	g := newContourRig(t)
	g.write(g.hostEnv, "AACP_HOST=lab\nAACP_CLAUDE_HOME=~/.claude-work\nAACP_CODEX_HOMES="+g.codex+"\n", 0o644)
	for dir, want := range map[string]string{
		g.claude: "host.env AACP_CLAUDE_HOME: ~/.claude-work taken out, a copy of the file kept for a rollback; " +
			"the list is empty then, and the host reads ~/.claude, the personal contour's own, as with no list at all",
		g.codex: "host.env AACP_CODEX_HOMES: ~/.codex-profiles/work taken out, a copy of the file kept for a rollback; " +
			"the list is empty then, and the host reads ~/.codex, the personal contour's own, as with no list at all",
	} {
		said, err := g.contour("plan", dir)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(said, "· "+want) {
			t.Errorf("the plan of %s says:\n%s", dir, strings.Join(said, "\n"))
		}
	}
}

// apply moves codex's home the same way, the account named after the contour
// unless named otherwise: auth.json is the account's own, sessions/ a link
// to shared/, and another home whose sign-in is a link to the moved one reads
// it as before. The map gets the account of codex in the same contour.
func TestContourApplyMovesCodexsHome(t *testing.T) {
	g := newContourRig(t)
	auth := g.read(filepath.Join(g.codex, "auth.json"))
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	a := g.agent("codex")
	home := a.Account("work")
	if to, err := os.Readlink(g.codex); err != nil || to != home {
		t.Fatalf("the codex home is %q, %v; want a link to %s", to, err, home)
	}
	if st, err := os.Lstat(filepath.Join(home, "auth.json")); err != nil || !st.Mode().IsRegular() {
		t.Errorf("auth.json of the account is %v, %v", st, err)
	}
	if to, err := os.Readlink(filepath.Join(home, "sessions")); err != nil || to != filepath.Join(a.Shared(), "sessions") {
		t.Errorf("sessions/ of the account's home is %q, %v", to, err)
	}
	if got := g.read(filepath.Join(g.other, "auth.json")); got != auth {
		t.Errorf("the home sharing the sign-in reads %q", got)
	}
	if host := g.read(g.hostEnv); !strings.Contains(host, "AACP_CODEX_HOMES="+filepath.Join(g.home, ".codex")+":"+g.other+"\n") {
		t.Errorf("host.env is\n%s", host)
	}
	config := g.read(codexConfigFile(a.Shared()))
	for _, trusted := range []string{codexHooksFile(a.Shared()), codexHooksFile(home)} {
		if !strings.Contains(config, trusted) {
			t.Errorf("config.toml trusts no hooks at %s:\n%s", trusted, config)
		}
	}
	want := []string{`POST /api/profiles/2/accounts {"agent":"codex","name":"work"}`, `PUT /api/profiles/2/bindings/codex {"account":101}`}
	if got := g.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("the map was asked %q, want %q", got, want)
	}
}

// A contour renamed on the map keeps its codex home: the home goes under the
// map's contour its claude home stands for, paired the way the host pairs
// them — by the name the registry gives the claude home, else by the name the
// installer would give it — and the account of codex goes on that contour.
func TestContourMovesCodexUnderTheMapsContourOfItsClaudeHome(t *testing.T) {
	const renamed = "Office"
	t.Run("apply", func(t *testing.T) {
		g := newContourRig(t)
		g.panel.view.Profiles[1].Name = renamed
		g.r.Yes = true
		if said, err := g.contour("apply", g.codex); err != nil {
			t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
		}
		a, err := contourhome.Of(g.root, renamed, "codex")
		if err != nil {
			t.Fatal(err)
		}
		if to, err := os.Readlink(g.codex); err != nil || to != a.Account(renamed) {
			t.Errorf("the codex home is %q, %v; want a link to %s", to, err, a.Account(renamed))
		}
		want := []string{`POST /api/profiles/2/accounts {"agent":"codex","name":"` + renamed + `"}`,
			`PUT /api/profiles/2/bindings/codex {"account":101}`}
		if got := g.panel.changes(); !slices.Equal(got, want) {
			t.Errorf("the map was asked %q, want %q", got, want)
		}
	})
	t.Run("by the registry's name", func(t *testing.T) {
		g := newContourRig(t)
		g.panel.view.Profiles[1].Name = renamed
		biz := filepath.Join(g.home, ".codex-profiles", "biz")
		if err := os.Rename(g.codex, biz); err != nil {
			t.Fatal(err)
		}
		g.write(g.registry, "biz|/home/u/work|~/.claude-work|-\n", 0o644)
		g.write(g.hostEnv, strings.Replace(g.hostWas, g.codex, biz, 1), 0o644)
		g.plansCodexOf(biz, renamed)
	})
	t.Run("by the installer's name", func(t *testing.T) {
		g := newContourRig(t)
		g.panel.view.Profiles[1].Name = renamed
		g.write(g.hostEnv, strings.Replace(g.hostWas, "AACP_CLAUDE_REGISTRY=~/.claude-profiles/registry\n", "", 1), 0o644)
		g.plansCodexOf(g.codex, renamed)
	})
}

// plansCodexOf checks that the plan of the codex home at dir moves it into
// the map's contour of the name.
func (g *contourRig) plansCodexOf(dir, contour string) {
	g.t.Helper()
	said, err := g.contour("plan", dir)
	if err != nil {
		g.t.Fatal(err)
	}
	if all := strings.Join(said, "\n"); !strings.Contains(all, "codex of contour "+contour+" (the map)") {
		g.t.Errorf("the plan of %s says:\n%s", dir, all)
	}
}

// codex keys the trust of a hook by the path it reads hooks.json at, and a
// start by hand or a wrapper still reads the hooks of a moved home at its old
// place: the move trusts them there as shared/ holds them after it, and an
// update trusts them there again when that trust went stale.
func TestContourTrustsTheHooksAtTheOldPlace(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	a := g.agent("codex")
	trusted := func(at string) bool {
		_, changed, err := TrustCodexHooks([]byte(g.read(codexHooksFile(a.Shared()))),
			[]byte(g.read(codexConfigFile(a.Shared()))), codexHooksFile(at))
		return err == nil && !changed
	}
	for _, at := range []string{a.Account("work"), g.codex} {
		if !trusted(at) {
			t.Errorf("after the move codex reads the hooks at %s untrusted", at)
		}
	}

	lines := strings.Split(g.read(codexConfigFile(a.Shared())), "\n")
	old := false
	for i, l := range lines {
		if strings.HasPrefix(l, "[") {
			old = strings.Contains(l, codexHooksFile(g.codex)+":")
		} else if old && strings.HasPrefix(l, "trusted_hash") {
			lines[i] = `trusted_hash = "sha256:stale"`
		}
	}
	g.write(codexConfigFile(a.Shared()), strings.Join(lines, "\n"), 0o600)
	if trusted(g.codex) {
		t.Fatal("the trust at the old place did not go stale")
	}
	if err := g.do(g.in.contoursStep()); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{a.Account("work"), g.codex} {
		if !trusted(at) {
			t.Errorf("after an update codex reads the hooks at %s untrusted", at)
		}
	}
}

// rollback walks both moves back: the homes, host.env and the files the
// wiring rewrote are as they were, byte for byte, the account goes off the
// map, the directories the moves made go and the record with them. A
// contour that has another account of the agent on the map does not roll
// back: that account's sign-in would go with its home. The refusal lifts the
// way it says, the account deleted on the panel's screens; the home the
// deletion keeps, its sign-in in it, goes into the installer's backups with
// the rollback, which names where.
func TestContourRollbackGivesTheHomesBack(t *testing.T) {
	g := newContourRig(t)
	claudeWas, codexWas := tree(t, g.claude), tree(t, g.codex)
	g.r.Yes = true
	for _, dir := range []string{g.claude, g.codex} {
		if said, err := g.contour("apply", dir); err != nil {
			t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
		}
	}
	second := g.agent("codex").Account("second")
	if _, err := g.agent("codex").Make("second"); err != nil {
		t.Fatal(err)
	}
	g.panel.mu.Lock()
	g.panel.view.Profiles[1].Accounts = append(g.panel.view.Profiles[1].Accounts, mapAccount{ID: 150, Agent: "codex", Name: "second"})
	g.panel.mu.Unlock()
	moved := tree(t, g.root)
	refused := func(want string) {
		t.Helper()
		said, err := g.contour("rollback", g.codex)
		var f *Failed
		if !errors.As(err, &f) || !slices.ContainsFunc(f.Fix, func(l string) bool { return strings.Contains(l, want) }) {
			t.Errorf("a rollback with account second gave %v, want a fix with %q\n%s", err, want, strings.Join(said, "\n"))
		} else if slices.ContainsFunc(f.Fix, func(l string) bool { return strings.Contains(l, "contour apply") }) {
			t.Errorf("the refusal of a rollback asks for apply: %q", f.Fix)
		}
		if d := diff(moved, tree(t, g.root)); len(d) > 0 {
			t.Errorf("a refused rollback changed the root: %v", d)
		}
	}
	refused("Delete accounts second of contour work on the panel's Accounts screen")
	g.panel.mu.Lock()
	g.panel.down = true
	g.panel.mu.Unlock()
	refused("Start the panel")
	g.panel.mu.Lock()
	g.panel.down = false
	g.panel.view.Profiles[1].Accounts = slices.DeleteFunc(g.panel.view.Profiles[1].Accounts, func(a mapAccount) bool { return a.ID == 150 })
	g.panel.mu.Unlock()
	g.write(filepath.Join(second, "auth.json"), `{"who":"second"}`, 0o600)
	if _, err := g.agent("claude").Make("second"); err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(g.agent("claude").Account("second"), ".credentials.json"), `{"who":"second"}`, 0o600)

	kept := filepath.Join(g.in.f().InstallDir, "backups", "contour-accounts")
	for _, dir := range []string{g.codex, g.claude} {
		said, err := g.contour("rollback", dir)
		if err != nil {
			t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
		}
		at := g.in.short(filepath.Join(kept, url.PathEscape(dir)))
		if !slices.ContainsFunc(said, func(l string) bool {
			return strings.Contains(l, "the homes of the deleted accounts second are kept in "+at+"/")
		}) {
			t.Errorf("the rollback of %s does not say where the home of account second went:\n%s", dir, strings.Join(said, "\n"))
		}
	}
	for dir, file := range map[string]string{g.codex: "auth.json", g.claude: ".credentials.json"} {
		signIn, _ := filepath.Glob(filepath.Join(kept, url.PathEscape(dir), "*", "second", file))
		if len(signIn) != 1 || g.read(signIn[0]) != `{"who":"second"}` {
			t.Errorf("the sign-in of account second of %s is not kept: %v", dir, signIn)
			continue
		}
		for at := filepath.Dir(filepath.Dir(signIn[0])); at != filepath.Dir(kept); at = filepath.Dir(at) {
			if info, err := os.Stat(at); err != nil {
				t.Error(err)
			} else if info.Mode().Perm() != 0o700 {
				t.Errorf("%s keeps a sign-in open to others: %v", at, info.Mode())
			}
		}
	}
	for dir, was := range map[string]map[string]string{g.claude: claudeWas, g.codex: codexWas} {
		if d := diff(was, tree(t, dir)); len(d) > 0 {
			t.Errorf("%s is not as it was: %v", dir, d)
		}
	}
	if got := g.read(g.hostEnv); got != g.hostWas {
		t.Errorf("host.env is\n%s\nwant\n%s", got, g.hostWas)
	}
	if there(filepath.Join(g.root, contourhome.Dir)) {
		t.Errorf("the root keeps %v", tree(t, filepath.Join(g.root, contourhome.Dir)))
	}
	if lines := g.contourLines(); len(lines) > 0 {
		t.Errorf("the manifest keeps %v", lines)
	}
	if got := g.panel.changes(); !slices.Contains(got, "DELETE /api/accounts/101 ") || !slices.Contains(got, "DELETE /api/accounts/102 ") {
		t.Errorf("the accounts did not go off the map: %v", got)
	}
}

// A rollback of a home leaves the accounts of agy of its contour, which no
// contour rollback moves, and says where they are and what takes them out.
func TestContourRollbackNamesTheAccountsOfAgyItLeaves(t *testing.T) {
	g := newContourRig(t)
	g.r.Answers = map[string]string{"--account": "work"}
	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	agy := g.agent("agy")
	if _, err := agy.Make("w"); err != nil {
		t.Fatal(err)
	}
	said, err := g.contour("rollback", "~/.claude-work")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	want := "· contour work keeps its accounts of agy w in " + g.in.f().Short(filepath.Join(agy.Dir, "accounts")) +
		": no contour rollback moves them; ./install.sh migrate rollback takes them off the map and keeps their homes in the installer's backups"
	if !slices.Contains(said, want) {
		t.Errorf("the rollback said\n%s\nwant the line\n%s", strings.Join(said, "\n"), want)
	}
	if !there(agy.Account("w")) {
		t.Error("a contour rollback moved a home of agy")
	}
}

// A host description changed since the move keeps the change: the home goes
// back into its list at its place, and the rest stays as it is now.
func TestContourRollbackKeepsALaterChangeOfHostEnv(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	changed := strings.Replace(g.read(g.hostEnv), "AACP_HOST=lab", "AACP_HOST=lab2", 1)
	g.write(g.hostEnv, changed, 0o644)
	if said, err := g.contour("rollback", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got, want := g.read(g.hostEnv), strings.Replace(g.hostWas, "AACP_HOST=lab", "AACP_HOST=lab2", 1); got != want {
		t.Errorf("host.env is\n%s\nwant\n%s", got, want)
	}
}

// hooks.json of codex changed since the move stays as it is, and codex reads
// it at the old place once shared/ moves back: the rollback wires and trusts
// the panel's hooks there, or codex runs none of them.
func TestContourRollbackWiresCodexAtTheOldPlace(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	hooks := codexHooksFile(g.agent("codex").Shared())
	var o map[string]any
	if err := json.Unmarshal([]byte(g.read(hooks)), &o); err != nil {
		t.Fatal(err)
	}
	o["hooks"].(map[string]any)["Stop"] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "notify-send done"}}}}
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	g.write(hooks, string(raw), 0o600)
	if err := g.do(g.in.contoursStep()); err != nil {
		t.Fatal(err)
	}
	if said, err := g.contour("rollback", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if !strings.Contains(g.read(codexHooksFile(g.codex)), "notify-send done") {
		t.Errorf("the person's hook is gone:\n%s", g.read(codexHooksFile(g.codex)))
	}
	if !g.in.codexWired(g.codex) {
		t.Errorf("codex reads the panel's hooks at %s unwired or untrusted:\n%s\n%s", g.codex,
			g.read(codexHooksFile(g.codex)), g.read(codexConfigFile(g.codex)))
	}
}

// config.toml of codex changed since the move stays as it is, and the trust
// the move wrote there for the hooks of shared/ and of the homes of the
// accounts goes with the directories the rollback takes away; the trust of a
// hook read anywhere else stays, and the panel's hooks at the old place are
// trusted.
func TestContourRollbackTakesTheMovesTrustOutOfAKeptConfig(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	a := g.agent("codex")
	under := func(raw string) (keys []string) {
		for _, l := range strings.Split(raw, "\n") {
			if key, ok := stateKey(l); ok && withinRoot(a.Dir, key) {
				keys = append(keys, key)
			}
		}
		return keys
	}
	config := codexConfigFile(a.Shared())
	if len(under(g.read(config))) == 0 {
		t.Fatalf("the move trusted no hook under %s:\n%s", a.Dir, g.read(config))
	}
	theirs := `[hooks.state."/srv/proj/.codex/hooks.json:stop:0:0"]`
	g.write(config, g.read(config)+"\n"+theirs+"\ntrusted_hash = \"sha256:0\"\n", 0o600)

	said, err := g.contour("rollback", g.codex)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	back := g.read(codexConfigFile(g.codex))
	if keys := under(back); len(keys) > 0 {
		t.Errorf("the trust of hooks under %s outlived the rollback: %v\n%s", a.Dir, keys, strings.Join(said, "\n"))
	}
	if !strings.Contains(back, theirs) {
		t.Errorf("the trust of a hook read elsewhere is gone:\n%s", back)
	}
	if !g.in.codexWired(g.codex) {
		t.Errorf("codex reads the panel's hooks at %s unwired or untrusted:\n%s", g.codex, back)
	}
}

// The steps of apply are laid out before the contour is named, and each says
// what it did: the wiring is headed by what it is until the name is known,
// and the restarts name what restarted.
func TestContourApplyStepsSayWhatTheyDo(t *testing.T) {
	g := newContourRig(t)
	steps, err := g.in.ContourSteps("apply", g.codex)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Title != strings.TrimSpace(s.Title) {
			t.Errorf("a step is headed %q", s.Title)
		}
	}
	g.r.Yes = true
	if err := Perform(g.r, steps); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{execService + " restarted", g.in.agent() + " restarted"} {
		if !slices.Contains(g.r.Changes(), want) {
			t.Errorf("the changes of the run %q lack %q", g.r.Changes(), want)
		}
	}
}

// An update rewires what the accounts of a contour share and mends a link
// of shared/ an agent wrote by the path of an account's home, which breaks
// for every account once that home is gone; each file it rewrote and each
// link it mended is among the changes of the run.
func TestAnUpdateMendsAndNamesTheContours(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	a := g.agent("codex")
	g.write(filepath.Join(a.Shared(), "packages", "app-server-daemon", "v2", "codex"), "bin", 0o700)
	current := filepath.Join(a.Shared(), "packages", "app-server-daemon", "current")
	if err := os.Symlink(filepath.Join(a.Account("work"), "packages", "app-server-daemon", "v2"), current); err != nil {
		t.Fatal(err)
	}
	step := g.in.contoursStep()
	if done, _ := step.Done(g.r); done {
		t.Fatal("the contours step holds itself done with a link into the home")
	}
	hooks, _, _, err := UnwireCodex([]byte(g.read(codexHooksFile(a.Shared()))), nil, codexHooksFile(a.Shared()))
	if err != nil {
		t.Fatal(err)
	}
	g.write(codexHooksFile(a.Shared()), string(hooks), 0o600)
	g.r = &Run{Manifest: g.r.Manifest, Journal: g.r.Journal, Shell: g.r.Shell, Clock: g.r.Clock, Place: g.r.Place}
	if err := g.do(step); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(current); err != nil || to != "v2" {
		t.Errorf("the link is %q, %v; want v2", to, err)
	}
	want := []string{codexHooksFile(a.Shared()), current}
	if got := g.r.Changes(); !slices.Equal(got, want) {
		t.Errorf("the changes of the run are %q, want %q", got, want)
	}
}

// The copies the guard set aside in the contour leave the root with the
// rollback, into the installer's backups: the root keeps nothing of the
// contour, and the copies are not lost.
func TestContourRollbackKeepsTheGuardsCopies(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	g.write(filepath.Join(g.agent("codex").Detached("work"), "session_index.jsonl.20261203T120000Z"), "aside\n", 0o600)
	said, err := g.contour("rollback", g.codex)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if there(filepath.Join(g.root, contourhome.Dir)) {
		t.Errorf("the root keeps %v", tree(t, filepath.Join(g.root, contourhome.Dir)))
	}
	kept, _ := filepath.Glob(filepath.Join(g.in.f().InstallDir, "backups", "*", url.PathEscape(g.codex), "*", "work",
		"session_index.jsonl.20261203T120000Z"))
	if len(kept) != 1 || g.read(kept[0]) != "aside\n" {
		t.Errorf("the guard's copy is kept at %q", kept)
	}
	if !slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "set aside") }) {
		t.Errorf("the rollback does not say where the copies went:\n%s", strings.Join(said, "\n"))
	}
}

// codexDaemon puts a daemon of codex on a home, its socket linked from the
// home as codex links it, and a codex program whose stop ends that daemon;
// stopped says how codex was told to stop, empty while it was not.
func (g *contourRig) codexDaemon(home string) (srv *codextest.Server, stopped func() string) {
	g.t.Helper()
	srv = codextest.New(g.t)
	if err := os.MkdirAll(filepath.Dir(codex.SocketPath(home)), 0o700); err != nil {
		g.t.Fatal(err)
	}
	if err := os.Symlink(srv.Socket(), codex.SocketPath(home)); err != nil {
		g.t.Fatal(err)
	}
	dir := g.t.TempDir()
	said := filepath.Join(dir, "said")
	program := filepath.Join(dir, "codex")
	g.write(program, "#!/bin/sh\nprintf '%s %s' \"$CODEX_HOME\" \"$*\" > "+said+".tmp && mv "+said+".tmp "+said+"\n", 0o700)
	g.m.Vars["AACP_CODEX"] = program
	done := make(chan struct{})
	g.t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if _, err := os.Stat(said); err == nil {
				srv.Close()
				return
			}
		}
	}()
	return srv, func() string {
		raw, _ := os.ReadFile(said)
		return string(raw)
	}
}

// The daemon of a codex home lives in a unit of its own, so apply stops it
// itself, with codex's own command under the home's CODEX_HOME, and the
// plan says so rather than calling the daemon a session at work. A daemon
// that holds a thread stops the move, the thread named.
func TestContourApplyStopsTheCodexDaemon(t *testing.T) {
	g := newContourRig(t)
	srv, stopped := g.codexDaemon(g.codex)
	g.write(filepath.Join(procRoot, "555", "cmdline"), "codex\x00app-server\x00daemon\x00", 0o600)
	g.write(filepath.Join(procRoot, "555", "environ"), "CODEX_HOME="+g.codex+"\x00", 0o600)
	g.write(filepath.Join(procRoot, "555", "comm"), "codex\n", 0o600)
	said, err := g.contour("plan", g.codex)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(said, "\n")
	if !strings.Contains(text, "apply stops it first") || strings.Contains(text, "pid 555") {
		t.Errorf("the plan says of the daemon:\n%s", text)
	}
	if err := os.RemoveAll(filepath.Join(procRoot, "555")); err != nil {
		t.Fatal(err)
	}

	before := g.machine()
	thread := "019a0000-0000-7000-8000-00000000abcd"
	srv.Add(codextest.Thread{ID: thread})
	g.r.Yes = true
	said, err = g.contour("apply", g.codex)
	var f *Failed
	if !errors.As(err, &f) || !strings.Contains(f.Diagnosis, codex.SessionName(thread)) {
		t.Fatalf("apply on a daemon with a thread gave %v\n%s", err, strings.Join(said, "\n"))
	}
	// No session of the panel holds the thread: it was closed a moment ago,
	// and the daemon lets it go by itself.
	if fix := strings.Join(f.Fix, "\n"); !strings.Contains(fix, "Wait a few minutes") || strings.Contains(fix, "Close the sessions") {
		t.Errorf("apply on a daemon with a closed thread asks %q", fix)
	}
	daemon := "the codex daemon of " + g.in.short(g.codex) + " "
	if want := daemon + "still holds " + codex.SessionName(thread) + ", closed a moment ago, and lets go of it within a few minutes"; !strings.Contains(f.Diagnosis, want) {
		t.Errorf("the refusal reads %q, want %q", f.Diagnosis, want)
	}
	// A thread a session of the panel holds is a live one, and the refusal
	// names both.
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	live := "019a0000-0000-7000-8000-00000000beef"
	srv.Add(codextest.Thread{ID: live})
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stream.StatePath(live), []byte(`{"agent":"codex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = g.contour("apply", g.codex)
	want := daemon + "holds the threads of the live sessions " + codex.SessionName(live) + "; it still holds " +
		codex.SessionName(thread) + ", closed a moment ago"
	if !errors.As(err, &f) || !strings.Contains(f.Diagnosis, want) {
		t.Errorf("apply on a daemon with a live and a closed thread gave %v, want %q", err, want)
	}
	srv.Unload(live)
	another := "019a0000-0000-7000-8000-00000000cafe"
	srv.Add(codextest.Thread{ID: another})
	_, err = g.contour("apply", g.codex)
	want = ", closed a moment ago, and lets go of them within a few minutes"
	if !errors.As(err, &f) || !strings.Contains(f.Diagnosis, want) || !strings.Contains(f.Diagnosis, codex.SessionName(another)) {
		t.Errorf("apply on a daemon with two closed threads gave %v, want %q", err, want)
	}
	srv.Unload(another)
	if got := stopped(); got != "" {
		t.Errorf("a daemon with a thread was told to stop: %q", got)
	}
	if d := diff(before, g.machine()); len(d) > 0 {
		t.Errorf("a refused move changed the home: %v", d)
	}

	srv.Unload(thread)
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := stopped(); got != g.codex+" app-server daemon stop" {
		t.Errorf("codex was told to stop as %q", got)
	}
}

// The updater codex sets beside a daemon outlives the daemon's stop and
// waits for one that never comes back: a home with only the updater left
// moves all the same, the updater stopped first, and that of another home
// stays.
func TestContourApplyStopsALeftUpdater(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	_, alive := codextest.Updater(t, g.codex)
	_, theirs := codextest.Updater(t, t.TempDir())
	said, err := g.contour("apply", g.codex)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	for i := 0; alive() && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if alive() {
		t.Error("the updater of the home outlived the move")
	}
	if !theirs() {
		t.Error("the updater of another home went too")
	}
	if !slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "the updater left of the codex daemon") }) {
		t.Errorf("apply does not say it stopped the updater:\n%s", strings.Join(said, "\n"))
	}
}

// rollback stops the daemon on the home of the account the same way: codex
// would write into the home while it moves back.
func TestContourRollbackStopsTheCodexDaemon(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	home := g.agent("codex").Account("work")
	_, stopped := g.codexDaemon(home)
	if said, err := g.contour("rollback", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := stopped(); got != home+" app-server daemon stop" {
		t.Errorf("codex was told to stop as %q", got)
	}
}

// The home a deleted account left goes with a rollback, but not from under a
// process at work on it, and the daemon of codex on it is stopped first: it
// would write into the home while it moves.
func TestContourRollbackStopsWhatWorksOnTheHomeOfADeletedAccount(t *testing.T) {
	g := newContourRig(t)
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	second := g.agent("codex").Account("second")
	if _, err := g.agent("codex").Make("second"); err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(procRoot, "4242", "environ"), "HOME="+g.home+"\x00CODEX_HOME="+second+"\x00", 0o600)
	g.write(filepath.Join(procRoot, "4242", "comm"), "codex\n", 0o600)
	moved := tree(t, g.root)
	_, err := g.contour("rollback", g.codex)
	var f *Failed
	if !errors.As(err, &f) || !strings.Contains(f.Diagnosis, "at work on it") {
		t.Errorf("a rollback with a process at work on the home of a deleted account gave %v", err)
	}
	if d := diff(moved, tree(t, g.root)); len(d) > 0 {
		t.Errorf("a refused rollback changed the root: %v", d)
	}
	if err := os.RemoveAll(filepath.Join(procRoot, "4242")); err != nil {
		t.Fatal(err)
	}

	_, stopped := g.codexDaemon(second)
	if said, err := g.contour("rollback", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := stopped(); got != second+" app-server daemon stop" {
		t.Errorf("codex was told to stop as %q", got)
	}
}

// A home does not move while a process works on it — its configuration in
// the environment, or a file of it open — nor across file systems, and the
// refusal changes nothing: no directory in the root, no line of the move.
func TestContourApplyRefusesWhatWouldBreak(t *testing.T) {
	for name, set := range map[string]func(g *contourRig){
		"a session on the home": func(g *contourRig) {
			g.write(filepath.Join(procRoot, "4242", "environ"), "HOME="+g.home+"\x00CLAUDE_CONFIG_DIR="+g.claude+"\x00", 0o600)
			g.write(filepath.Join(procRoot, "4242", "comm"), "claude\n", 0o600)
		},
		"a file of the home open": func(g *contourRig) {
			g.write(filepath.Join(procRoot, "77", "environ"), "HOME="+g.home+"\x00", 0o600)
			if err := os.MkdirAll(filepath.Join(procRoot, "77", "fd"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(g.claude, "history.jsonl"), filepath.Join(procRoot, "77", "fd", "3")); err != nil {
				t.Fatal(err)
			}
		},
		"another file system": func(g *contourRig) {
			rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
			t.Cleanup(func() { rename = os.Rename })
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newContourRig(t)
			set(g)
			before := g.machine()
			g.r.Yes = true
			said, err := g.contour("apply", g.claude)
			var f *Failed
			if !errors.As(err, &f) {
				t.Fatalf("apply gave %v\n%s", err, strings.Join(said, "\n"))
			}
			if d := diff(before, g.machine()); len(d) > 0 {
				t.Errorf("a refused move changed the home: %v", d)
			}
			if there(filepath.Join(g.root, contourhome.Dir)) {
				t.Errorf("a refused move left %v", tree(t, filepath.Join(g.root, contourhome.Dir)))
			}
			if lines := g.contourLines(); len(lines) > 0 {
				t.Errorf("a refused move left the lines %v", lines)
			}
			if got := g.panel.changes(); len(got) > 0 {
				t.Errorf("a refused move asked the map %v", got)
			}
		})
	}
}

// Only a home of a working contour the host lists moves, and only into a
// root of the panel's own.
func TestContourTakesOnlyAHomeOfAWorkingContour(t *testing.T) {
	g := newContourRig(t)
	for dir, why := range map[string]string{
		"~/.claude":                     "personal contour",
		filepath.Join(g.home, ".codex"): "personal contour",
		"~/.gemini":                     "personal contour",
		"~/.claude-other":               "lists no home",
		"relative":                      "no absolute path",
	} {
		if _, err := g.in.ContourSteps("apply", dir); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("a move of %s gave %v, want %q", dir, err, why)
		}
	}
	for _, action := range []string{"verify", "rollback"} {
		if _, err := g.in.ContourSteps(action, g.claude); err == nil || !strings.Contains(err.Error(), "was not moved") {
			t.Errorf("%s of a home not moved gave %v", action, err)
		}
	}
	g.in.S.Facts.Layout = 0
	if _, err := g.in.ContourSteps("plan", g.claude); err == nil || !strings.Contains(err.Error(), "migrate apply") {
		t.Errorf("a move on layout 0 gave %v", err)
	}
}

// The panel down after the restarts leaves the account to verify, which puts
// it on the map once the panel answers.
func TestContourVerifyPutsTheAccountOnTheMap(t *testing.T) {
	g := newContourRig(t)
	g.panel.down = true
	g.r.Yes = true
	said, err := g.contour("apply", g.claude)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if text := strings.Join(said, "\n"); !strings.Contains(text, "account work is not on the map yet") {
		t.Errorf("apply does not say the map is left:\n%s", text)
	}
	if !slices.ContainsFunc(g.r.Reminders(), func(l string) bool { return strings.Contains(l, "contour verify ~/.claude-work") }) {
		t.Errorf("the run reminds of %v", g.r.Reminders())
	}
	if _, err := g.contour("verify", g.claude); err == nil {
		t.Error("verify holds with the account off the map")
	}
	g.panel.down = false
	if said, err := g.contour("verify", g.claude); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	want := []string{`POST /api/profiles/2/accounts {"agent":"claude","name":"work"}`, `PUT /api/profiles/2/bindings/claude {"account":101}`}
	if got := g.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("the map was asked %q, want %q", got, want)
	}
}

// installWired gives the old homes of the contour the person's own settings
// and has the install wire them, as a run of ./install.sh does before the
// move: the lines of claude's settings, server and codex's hooks and server
// on the manifest, at the old places.
func (g *contourRig) installWired() {
	g.t.Helper()
	g.write(filepath.Join(g.claude, "settings.json"), sharedSettings, 0o600)
	g.write(filepath.Join(g.claude, ".claude.json"), `{"numStartups":7}`, 0o600)
	g.write(codexConfigFile(g.codex), sharedConfig, 0o600)
	if err := os.Remove(codexHooksFile(g.codex)); err != nil {
		g.t.Fatal(err)
	}
	g.claudeMachine()
	err := g.do(&Step{ID: "accounts", Title: "Accounts", Undo: UndoKind, Apply: func(r *Run) error {
		if err := g.in.wireSettings(r, g.claude); err != nil {
			return err
		}
		if err := g.in.wireMCP(r, g.claude); err != nil {
			return err
		}
		return g.in.wireCodex(r, g.codex)
	}})
	if err != nil {
		g.t.Fatal(err)
	}
	for _, kind := range []Kind{JSON, MCP, Codex, CodexMCP} {
		if !slices.ContainsFunc(g.lines(), func(l string) bool { return strings.HasPrefix(l, string(kind)+" ") }) {
			g.t.Fatalf("the install recorded no %s line: %v", kind, g.lines())
		}
	}
}

// Uninstall after a move takes the panel out of the moved homes once, through
// shared/ and the account's home as the contours kept are unwired, with
// claude's own program: the lines the install wrote at the old places are
// not walked through the links, which would turn a link of the account's
// home into a file of its own. Kept, the contours keep their homes in line
// with shared/ and the links at the old places keep leading into them;
// deleted, they take those links with them.
func TestUninstallAfterTheMoveOfAContour(t *testing.T) {
	for _, purge := range []bool{false, true} {
		t.Run(map[bool]string{false: "the contours kept", true: "the contours deleted"}[purge], func(t *testing.T) {
			g := newContourRig(t)
			g.installWired()
			g.r.Yes = true
			for _, dir := range []string{g.claude, g.codex} {
				if said, err := g.contour("apply", dir); err != nil {
					t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
				}
			}
			native := g.nativeClaude()
			remove := MCPRemove(native)
			g.says(remove, "")
			g.m.Effects[Command(remove[0], remove[1:]...)] = func(c Cmd) error {
				for _, kv := range c.Env {
					if home, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
						return g.mcpEntry(filepath.Join(home, ".claude.json"), mcpServer{})
					}
				}
				return nil
			}
			entries, err := ReadManifest(g.r.Manifest.Path)
			if err != nil {
				t.Fatal(err)
			}
			rm := NewRemoval(g.m, g.in.f(), entries, t.TempDir())
			if purge {
				err = rm.Choose([]string{Contours.ID}, "", true)
			} else {
				err = rm.Choose(nil, "", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			var plan []string
			for _, row := range rm.Plan() {
				plan = append(plan, row.Text)
			}
			for _, w := range []string{"the links at ~/.claude-work, ~/.codex-profiles/work lead into it, and go with it",
				"deleted, it takes what ~/.codex-profiles/other/auth.json leads to: a home whose sign-in is one of them is left signed out"} {
				if !slices.ContainsFunc(plan, func(l string) bool { return strings.Contains(l, w) }) {
					t.Errorf("the plan does not say %q:\n%s", w, strings.Join(plan, "\n"))
				}
			}
			ran := len(g.m.Ran)
			if err := g.do(&Step{ID: "u-agents", Title: "Agent settings", Apply: rm.unwire}); err != nil {
				t.Fatal(err)
			}
			claude, codex := g.agent("claude"), g.agent("codex")
			if !purge {
				g.unwired(contourAgent{Agent: claude, Homes: []string{claude.Account("work")}}, contourAgent{Agent: codex, Homes: []string{codex.Account("work")}})
				var removes []string
				for i, c := range g.m.Ran[ran:] {
					if strings.HasSuffix(c, " mcp remove aacpanel -s user") {
						removes = append(removes, c+" "+strings.Join(g.m.Envs[ran+i], " "))
					}
				}
				if want := []string{strings.Join(remove, " ") + " CLAUDE_CONFIG_DIR=" + claude.Account("work")}; !slices.Equal(removes, want) {
					t.Errorf("the server was taken out by %q, want %q", removes, want)
				}
				for _, a := range []contourhome.Agent{claude, codex} {
					if look, err := a.Look("work"); err != nil || !look.Clean() {
						t.Errorf("the home of %s is apart from shared/: %+v, %v", a.Name, look, err)
					}
				}
			} else if got := g.m.Ran[ran:]; slices.ContainsFunc(got, func(c string) bool { return strings.Contains(c, " mcp ") }) {
				t.Errorf("the removal ran claude on contours it deletes: %v", got)
			}

			if err := g.do(rm.LastStep()); err != nil {
				t.Fatal(err)
			}
			for _, old := range []string{g.claude, g.codex} {
				_, err := os.Lstat(old)
				switch {
				case purge && !errors.Is(err, fs.ErrNotExist):
					t.Errorf("%s stays with the contours deleted: %v", old, err)
				case !purge && err != nil:
					t.Errorf("%s went with the contours kept: %v", old, err)
				}
			}
			if !purge {
				if got := g.read(filepath.Join(g.claude, ".credentials.json")); !strings.Contains(got, "sk-ant-oat-test") {
					t.Errorf("the sign-in reads %q through the old place", got)
				}
				if got := g.read(filepath.Join(g.other, "auth.json")); !strings.Contains(got, "codex-test") {
					t.Errorf("the home sharing codex's sign-in reads %q", got)
				}
			}
		})
	}
}

// A contour the wrapper's registry signs in with a token of its own moves
// without it: the installer never reads or carries a token. The account the
// move makes goes on the map on a token with none, so its sessions stand
// rather than start on the sign-in of the home, and the plan and the result
// say so and name the put on the Accounts screen, printing no token. The
// registry may name the old place or, pointed there by its owner before a
// verify, the home of the account. A contour the registry signs in by its
// home is told nothing, and its account goes on the map on its home.
func TestAContourOnATokenMovesToAnAccountOnATokenWithNone(t *testing.T) {
	onToken := func(t *testing.T, config string) *contourRig {
		g := newContourRig(t)
		g.write(filepath.Join(g.home, ".claude-profiles", "work.token"), "fake-oat-Token_0123456789abcdefABCDEF-one\n", 0o600)
		g.registryWas = "# profile|prefix|config|token\nwork|/home/u/work|" + config + "|~/.claude-profiles/work.token\n"
		g.write(g.registry, g.registryWas, 0o644)
		return g
	}
	g := onToken(t, "~/.claude-work")
	plan, err := g.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(plan, "\n"); !strings.Contains(text, "account work goes on the map on a token, "+
		"and the sessions of account work do not start until its token is put on the Accounts screen") {
		t.Errorf("the plan does not say the sessions stand until the token is put:\n%s", text)
	}
	g.r.Answers = map[string]string{"--account": "main"}
	said, err := g.contour("apply", "~/.claude-work")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if text := strings.Join(said, "\n"); !strings.Contains(text, "the sessions of account main do not start until its token is put on the Accounts screen") {
		t.Errorf("the result does not say the sessions stand until the token is put:\n%s", text)
	}
	if got := g.panel.changes(); !slices.Contains(got, `POST /api/profiles/2/accounts {"agent":"claude","auth":"token","name":"main"}`) {
		t.Errorf("the map was asked %q: the account goes on a token", got)
	}
	later := g.r.Reminders()
	if !slices.ContainsFunc(later, func(r string) bool {
		return strings.Contains(r, "Put the token of account main on the Accounts screen: its sessions do not start until then")
	}) {
		t.Errorf("the end of the run does not remind of the token: %q", later)
	}
	for _, out := range append(append(plan, said...), later...) {
		if strings.Contains(out, "fake-oat-Token") {
			t.Fatal("the installer printed the token")
		}
	}

	late := onToken(t, "~/.claude-work")
	late.panel.down = true
	late.r.Yes = true
	if said, err := late.contour("apply", late.claude); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	late.write(late.registry, "work|/home/u/work|~/.aacpanel/contours/work/claude/accounts/work|~/.claude-profiles/work.token\n", 0o644)
	late.panel.down = false
	if said, err := late.contour("verify", late.claude); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := late.panel.changes(); !slices.Contains(got, `POST /api/profiles/2/accounts {"agent":"claude","auth":"token","name":"work"}`) {
		t.Errorf("a verify after the registry was pointed at the home asked the map %q", got)
	}

	plain := newContourRig(t)
	plan, err = plain.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(plan, "\n"); strings.Contains(text, "Accounts screen") {
		t.Errorf("a contour on its home is told to put a token:\n%s", text)
	}
}
