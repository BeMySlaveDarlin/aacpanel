package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionfile"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/sessionpin"
)

// The move renames every kind of file the panel keeps by the place of a
// session: a kind it does not know would stay under the old place.
func TestTheMoveKnowsEveryKindKeptByThePlaceOfASession(t *testing.T) {
	var got []string
	for _, dir := range []string{role.Dir(), checklist.Dir(), sessionpin.Dir(), sessionintent.Dir()} {
		got = append(got, filepath.Base(dir))
	}
	if !slices.Equal(got, placedKinds) {
		t.Errorf("the kinds kept by the place of a session are %q, the move renames %q", got, placedKinds)
	}
}

// stateRig is a contour rig whose map names the contour otherwise than the
// wrapper's registry does, with the files the panel keeps of the sessions of
// ~/.claude-work: those a session leaves through the panel's tools, a
// checklist kept by the directory, the checklist of a codex thread, and the
// role of a session of the personal account.
type stateRig struct {
	*contourRig
	state, proj string
	work, other mcp.Place
	thread      string
	ages        map[string]time.Time
}

func newStateRig(t *testing.T) *stateRig {
	g := &stateRig{contourRig: newContourRig(t)}
	g.panel.view.Profiles[1].Name = "Office"
	g.state = g.in.paths().State()
	g.proj = filepath.Join(g.home, "proj")
	g.write(filepath.Join(g.proj, ".git", "HEAD"), "ref: refs/heads/main\n", 0o600)
	g.work = mcp.Place{ConfigDir: g.claude, Dir: g.proj}
	g.other = mcp.Place{ConfigDir: filepath.Join(g.home, ".claude"), Dir: g.proj}
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	dir := func(kind string) string { return filepath.Join(g.state, kind) }
	for _, p := range []mcp.Place{g.work, g.other} {
		if _, err := role.Keep(dir("roles"), p, "lead", "the lead of "+p.ConfigDir, role.ByPerson, now); err != nil {
			t.Fatal(err)
		}
	}
	b := mcp.Binding{Place: g.work, Name: "lead", SessionID: "5e1f0c2a-0000-4000-8000-000000000001", PID: 42}
	if _, err := checklist.Keep(dir("checklists"), b, []checklist.Item{{Text: "ship", Status: checklist.Active}}, "", now); err != nil {
		t.Fatal(err)
	}
	if err := sessionpin.Keep(dir("pins"), g.work, "lead", true, now); err != nil {
		t.Fatal(err)
	}
	if err := sessionintent.Keep(dir("intents"), g.work, "lead", sessionintent.Values{sessionintent.Restart: "go on"}); err != nil {
		t.Fatal(err)
	}
	kept := map[string]any{"configDir": g.claude, "dir": g.proj, "name": "old", "pid": 7, "at": "2026-02-01T00:00:00Z",
		"items": []checklist.Item{{Text: "kept by the directory", Status: checklist.Pending}}}
	raw, _ := json.Marshal(kept)
	g.write(filepath.Join(dir("checklists"), sessionfile.Name(g.claude, g.proj, "old")), string(raw), 0o600)
	g.thread = "0a1b2c3d-0000-4000-8000-000000000009"
	kept = map[string]any{"configDir": g.claude, "dir": g.proj, "sessionId": g.thread, "pid": 9, "at": "2026-02-01T00:00:00Z",
		"items": []checklist.Item{{Text: "a thread's", Status: checklist.Pending}}}
	raw, _ = json.Marshal(kept)
	g.write(filepath.Join(dir("checklists"), checklist.ThreadFile(g.thread)), string(raw), 0o600)
	g.ages = map[string]time.Time{}
	for i, kind := range placedKinds {
		entries, _ := os.ReadDir(dir(kind))
		for j, e := range entries {
			at := now.Add(-time.Duration(10*i+j+1) * 24 * time.Hour)
			if err := os.Chtimes(filepath.Join(dir(kind), e.Name()), at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	return g
}

// keyed are the files of the state keyed by a config directory, by kind,
// with the age of each.
func (g *stateRig) keyed(config string) map[string][]time.Time {
	out := map[string][]time.Time{}
	for _, kind := range placedKinds {
		entries, _ := os.ReadDir(filepath.Join(g.state, kind))
		for _, e := range entries {
			var f struct {
				ConfigDir string `json:"configDir"`
				SessionID string `json:"sessionId"`
			}
			raw, _ := os.ReadFile(filepath.Join(g.state, kind, e.Name()))
			if json.Unmarshal(raw, &f) != nil || f.ConfigDir != config || f.SessionID == g.thread {
				continue
			}
			info, _ := e.Info()
			out[kind] = append(out[kind], info.ModTime())
		}
		slices.SortFunc(out[kind], time.Time.Compare)
	}
	return out
}

// sees says what a session at place p finds of what the panel keeps of it.
func (g *stateRig) sees(p mcp.Place) string {
	dir := func(kind string) string { return filepath.Join(g.state, kind) }
	var found []string
	if r := role.Read(dir("roles"), p, "lead"); r != nil {
		found = append(found, "role "+r.Role)
	}
	if c := checklist.Read(dir("checklists"), p, "lead"); c != nil {
		found = append(found, "checklist "+c.Items[0].Text)
	}
	if c := checklist.Read(dir("checklists"), p, "old"); c != nil {
		found = append(found, "checklist "+c.Items[0].Text)
	}
	if pin, err := sessionpin.Read(dir("pins"), p, "lead"); err == nil && pin != nil {
		found = append(found, "pin")
	}
	if v, err := sessionintent.Read(dir("intents"), p, "lead"); err == nil && v[sessionintent.Restart] != "" {
		found = append(found, "restart "+v[sessionintent.Restart])
	}
	return strings.Join(found, "; ")
}

// The plan counts what the move renames of the sessions of the home; apply
// renames it for shared/ of the map's contour, each file keeping its age, so
// a session on the account, one a wrapper starts at the old place, and one
// woken on the directory it slept on find what they left; a run again finds
// nothing to rename; rollback gives every file its old name back. What is
// kept of the personal account's sessions, and the checklist of a codex
// thread, kept by its thread, stay as they are.
func TestTheMoveKeepsWhatThePanelKeepsOfTheSessions(t *testing.T) {
	g := newStateRig(t)
	want := "role the lead of " + g.claude + "; checklist ship; checklist kept by the directory; pin; restart go on"
	if got := g.sees(g.work); got != want {
		t.Fatalf("before the move a session sees %q, want %q", got, want)
	}
	before := g.keyed(g.claude)
	was := g.files()
	thread := g.read(filepath.Join(g.state, "checklists", checklist.ThreadFile(g.thread)))

	said, err := g.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if line := "· 5 files the panel keeps — roles, checklists, pins, messages — of the sessions of ~/.claude-work renamed for " +
		"~/.aacpanel/contours/Office/claude/shared: the sessions of the account and of the old place find them there"; !slices.Contains(said, line) {
		t.Errorf("the plan does not say\n%s\n%s", line, strings.Join(said, "\n"))
	}

	g.r.Answers = map[string]string{"--account": "office"}
	if said, err := g.contour("apply", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	office, err := contourhome.Of(g.root, "Office", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if left := g.keyed(g.claude); len(left) > 0 {
		t.Errorf("files are keyed by the old place after the move: %v", left)
	}
	if got := g.keyed(office.Shared()); !reflect.DeepEqual(got, before) {
		t.Errorf("the files keyed by shared/ are aged %v, want those of the old place %v", got, before)
	}
	for _, p := range []mcp.Place{g.work, {ConfigDir: office.Account("office"), Dir: g.proj}} {
		if got := g.sees(p); got != want {
			t.Errorf("after the move a session on %s sees %q, want %q", p.ConfigDir, got, want)
		}
	}
	if got := g.sees(g.other); got != "role the lead of "+g.other.ConfigDir {
		t.Errorf("the personal account's session sees %q", got)
	}
	if got := g.read(filepath.Join(g.state, "checklists", checklist.ThreadFile(g.thread))); got != thread {
		t.Errorf("the checklist of a codex thread was rewritten:\n%s", got)
	}

	said, err = g.contour("apply", "~/.claude-work")
	if err != nil {
		t.Fatalf("apply again: %v\n%s", err, strings.Join(said, "\n"))
	}
	if !slices.Contains(g.r.Kept(), "What the panel keeps of the sessions") {
		t.Errorf("apply again renamed the files once more: kept %q", g.r.Kept())
	}

	if said, err := g.contour("rollback", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if d := diff(was, g.files()); len(d) > 0 {
		t.Errorf("the state is not as it was before the move: %v", d)
	}
	if got := g.sees(g.work); got != want {
		t.Errorf("after the rollback a session sees %q, want %q", got, want)
	}
}

// files are the files of the state, each by what it holds and its age.
func (g *stateRig) files() map[string]string {
	out := map[string]string{}
	for _, kind := range placedKinds {
		entries, _ := os.ReadDir(filepath.Join(g.state, kind))
		for _, e := range entries {
			var held map[string]any
			raw, _ := os.ReadFile(filepath.Join(g.state, kind, e.Name()))
			if err := json.Unmarshal(raw, &held); err != nil {
				g.t.Fatalf("%s/%s: %v", kind, e.Name(), err)
			}
			canonical, _ := json.Marshal(held)
			info, _ := e.Info()
			out[filepath.Join(kind, e.Name())] = info.ModTime().UTC().Format(time.RFC3339) + " " + string(canonical)
		}
	}
	return out
}

// A thread of codex keeps its role, its pin and its messages by its home: the
// server of the thread names the home by the lock codex holds, under shared/
// once the home moved, and the executor by the home of the account it links.
// The move of a codex home renames them for shared/ of the contour's codex,
// so the thread finds them at either, and through the old place.
func TestTheMoveOfACodexHomeKeepsWhatThePanelKeepsOfItsThreads(t *testing.T) {
	g := newStateRig(t)
	thread := codex.SessionName("0a1b2c3d-0000-4000-8000-000000000009")
	place := mcp.Place{ConfigDir: g.codex, Dir: g.proj}
	dir := func(kind string) string { return filepath.Join(g.state, kind) }
	if _, err := role.Keep(dir("roles"), place, thread, "reviews the split", role.ByPerson, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := sessionpin.Keep(dir("pins"), place, thread, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := sessionintent.Keep(dir("intents"), place, thread, sessionintent.Values{sessionintent.First: "review"}); err != nil {
		t.Fatal(err)
	}
	g.r.Yes = true
	if said, err := g.contour("apply", g.codex); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	office, err := contourhome.Of(g.root, "Office", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if left := g.keyed(g.codex); len(left) > 0 {
		t.Errorf("files of the threads are keyed by the old place after the move: %v", left)
	}
	for _, at := range []string{office.Shared(), office.Account("Office"), g.codex} {
		p := mcp.Place{ConfigDir: at, Dir: g.proj}
		r := role.Read(dir("roles"), p, thread)
		pin, _ := sessionpin.Read(dir("pins"), p, thread)
		said, _ := sessionintent.Read(dir("intents"), p, thread)
		if r == nil || r.Role != "reviews the split" || pin == nil || said[sessionintent.First] != "review" {
			t.Errorf("a thread whose home is %s finds the role %v, the pin %v and the messages %v", at, r, pin, said)
		}
	}
	if got := g.sees(g.work); !strings.HasPrefix(got, "role the lead of "+g.claude) {
		t.Errorf("the move of the codex home took what is kept of the claude sessions: %q", got)
	}
}
