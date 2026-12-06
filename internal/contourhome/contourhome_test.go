package contourhome

import (
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

var (
	older = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer = older.Add(time.Hour)
)

func write(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// tree is every path under root with what it is: a link by its target, a
// file by its content, a directory by its mode.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			out[path] = "-> " + to
			return err
		case info.IsDir():
			out[path] = info.Mode().String()
		default:
			raw, err := os.ReadFile(path)
			out[path] = string(raw)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// linked tells whether the account's entry of the name is the guard's link.
func linked(t *testing.T, a Agent, account, name string) bool {
	t.Helper()
	to, err := os.Readlink(filepath.Join(a.Account(account), name))
	return err == nil && to == filepath.Join(a.Shared(), name)
}

// contour is the agent's directory of a contour in a panel's root, with
// shared/ holding what the accounts of the agent share — and beside it the
// same agent in another contour, another agent in this one and the panel's
// configuration, which no guard of this one may touch.
func contour(t *testing.T, agent string) (string, Agent) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	a, err := Of(root, "work", agent)
	if err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"settings.json":               `{"model":"opus"}`,
		"CLAUDE.md":                   "# rules\n",
		"history.jsonl":               "{}\n",
		"projects/-src-app/c1.jsonl":  "{}\n",
		"plugins/store/known.json":    "{}",
		"plugins/cache/a/plugin.json": `{"v":1}`,
		"plugins/cache/b/plugin.json": `{"v":1}`,
	} {
		write(t, filepath.Join(a.Shared(), rel), body, older)
	}
	other := map[string]string{"claude": "codex", "codex": "claude"}[agent]
	for _, rel := range []string{"contours/side/" + agent + "/shared/x", "contours/work/" + other + "/shared/x", "config/host/host.env"} {
		write(t, filepath.Join(root, rel), "not this contour's", older)
	}
	return root, a
}

var stamped = regexp.MustCompile(`\.\d{8}T\d{6}\.\d{9}Z$`)

// backups is what the guard kept for the account, by the path in its home.
func backups(t *testing.T, a Agent, account string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for path, body := range tree(t, a.Detached(account)) {
		rel, _ := filepath.Rel(a.Detached(account), path)
		if strings.HasSuffix(rel, ".settling") {
			t.Errorf("the guard left %s aside", rel)
		}
		if st, err := os.Lstat(path); err != nil || st.IsDir() {
			continue
		}
		if !stamped.MatchString(rel) {
			t.Errorf("a backup %s has no stamp", rel)
		}
		out[stamped.ReplaceAllString(rel, "")] = body
	}
	return out
}

// TestANewAccountLinksAllShared: a new account is made for the user alone
// with a link to every entry of shared/ and nothing of what the agent keeps
// for an account of its own, a stray copy of which in shared/ it does not
// link either.
func TestANewAccountLinksAllShared(t *testing.T) {
	_, a := contour(t, "claude")
	write(t, filepath.Join(a.Shared(), ".claude.json"), "{}", older)

	r, err := a.Make("one")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CLAUDE.md", "history.jsonl", "plugins", "projects", "sessions", "settings.json"}
	if !slices.Equal(r.Linked, want) || len(r.Unlinked)+len(r.Returned)+len(r.Detached)+len(r.Foreign) > 0 {
		t.Errorf("making the account did %+v, want %q linked", r, want)
	}
	if got := names(t, a.Account("one")); !slices.Equal(got, want) {
		t.Errorf("the account holds %q, want %q", got, want)
	}
	for _, name := range want {
		if !linked(t, a, "one", name) {
			t.Errorf("%s is not a link to shared/", name)
		}
	}
	if st, err := os.Stat(a.Account("one")); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the account is %v, %v: made for the user alone", st.Mode(), err)
	}
	if got := read(t, filepath.Join(a.Account("one"), "plugins", "cache", "a", "plugin.json")); got != `{"v":1}` {
		t.Errorf("the account reads %q through its link", got)
	}
}

// TestSQLiteCompanionsStayWithTheirDatabase: SQLite writes the log of a
// database of shared/ beside it in shared/, whatever link opened it. A home
// links the database and not its companions, a link to one an older guard
// made goes, and a companion of the account's own stays.
func TestSQLiteCompanionsStayWithTheirDatabase(t *testing.T) {
	_, a := contour(t, "codex")
	for _, name := range []string{"state_5.sqlite", "state_5.sqlite-wal", "state_5.sqlite-shm", "logs_2.sqlite-journal"} {
		write(t, filepath.Join(a.Shared(), name), "db", older)
	}
	r, err := a.Make("one")
	if err != nil {
		t.Fatal(err)
	}
	acc := a.Account("one")
	if !linked(t, a, "one", "state_5.sqlite") {
		t.Errorf("the database is not linked: %+v", r)
	}
	for _, name := range []string{"state_5.sqlite-wal", "state_5.sqlite-shm", "logs_2.sqlite-journal"} {
		if _, err := os.Lstat(filepath.Join(acc, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is in the home: %v", name, err)
		}
	}

	if err := os.Symlink(filepath.Join(a.Shared(), "state_5.sqlite-wal"), filepath.Join(acc, "state_5.sqlite-wal")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(acc, "mine.db-wal"), "own", older)
	look, err := a.Look("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(look.Unlinked, []string{"state_5.sqlite-wal"}) || len(look.Linked) > 0 {
		t.Errorf("a look over an old link to a log says %+v", look)
	}
	if _, err := a.Guard("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(acc, "state_5.sqlite-wal")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the old link to the log stays: %v", err)
	}
	if got := read(t, filepath.Join(acc, "mine.db-wal")); got != "own" {
		t.Errorf("the account's own log reads %q", got)
	}
	if look, err := a.Look("one"); err != nil || !look.Clean() {
		t.Errorf("after the guard a look says %+v (%v)", look, err)
	}
}

// TestADetachedFileComesBack: a file claude wrote over a link by rename —
// the same as the shared one, newer, older, or new to shared/ — becomes a
// link again, and each copy that differs is either shared or in the backup.
func TestADetachedFileComesBack(t *testing.T) {
	_, a := contour(t, "claude")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	acc := a.Account("one")
	detach := func(name, body string, at time.Time) {
		if err := os.Remove(filepath.Join(acc, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		write(t, filepath.Join(acc, name), body, at)
	}
	detach("history.jsonl", "{}\n", newer)
	detach("settings.json", `{"model":"fable"}`, newer)
	detach("CLAUDE.md", "# stale\n", older.Add(-time.Hour))
	detach("keybindings.json", "[]", newer)

	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CLAUDE.md", "history.jsonl", "keybindings.json", "settings.json"}; !slices.Equal(r.Linked, want) {
		t.Errorf("linked %q, want %q", r.Linked, want)
	}
	if want := []string{"keybindings.json", "settings.json"}; !slices.Equal(slices.Sorted(slices.Values(r.Returned)), want) {
		t.Errorf("returned %q, want %q", r.Returned, want)
	}
	if want := []string{"CLAUDE.md", "settings.json"}; !slices.Equal(slices.Sorted(slices.Values(r.Detached)), want) {
		t.Errorf("detached %q, want %q", r.Detached, want)
	}
	for _, name := range []string{"CLAUDE.md", "history.jsonl", "keybindings.json", "settings.json"} {
		if !linked(t, a, "one", name) {
			t.Errorf("%s is not a link to shared/ again", name)
		}
	}
	for name, want := range map[string]string{
		"history.jsonl": "{}\n", "settings.json": `{"model":"fable"}`, "CLAUDE.md": "# rules\n", "keybindings.json": "[]",
	} {
		if got := read(t, filepath.Join(a.Shared(), name)); got != want {
			t.Errorf("shared %s is %q, want %q", name, got, want)
		}
	}
	if got, want := backups(t, a, "one"), map[string]string{"settings.json": `{"model":"opus"}`, "CLAUDE.md": "# stale\n"}; !maps.Equal(got, want) {
		t.Errorf("the backup holds %v, want %v", got, want)
	}
}

// TestCodexPluginsMergeIntoShared: the plugins/ codex makes as a directory
// of the account's merges into shared/ — new entries move, equal ones go,
// a conflict keeps both copies — and becomes a link; what codex keeps for
// the account of its own stays as it is.
func TestCodexPluginsMergeIntoShared(t *testing.T) {
	_, a := contour(t, "codex")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	acc := a.Account("one")
	if err := os.Remove(filepath.Join(acc, "plugins")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(acc, "plugins", "store", "known.json"), "{}", newer)
	write(t, filepath.Join(acc, "plugins", "store", "new.json"), `{"n":1}`, newer)
	write(t, filepath.Join(acc, "plugins", "cache", "a", "plugin.json"), `{"v":2}`, newer)
	write(t, filepath.Join(acc, "plugins", "cache", "b", "plugin.json"), `{"v":0}`, older.Add(-time.Hour))
	write(t, filepath.Join(acc, "plugins", "cache", "c", "plugin.json"), `{"v":1}`, newer)
	own := map[string]string{"auth.json": `{"token":"one"}`, "auth.json.tmp-1": "{", "app-server-x": "daemon", "ipc/s": "socket"}
	for rel, body := range own {
		write(t, filepath.Join(acc, rel), body, newer)
	}

	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Linked, []string{"plugins"}) || len(r.Foreign) > 0 || len(r.Unlinked) > 0 {
		t.Errorf("the guard did %+v", r)
	}
	if want := []string{"plugins/cache/a/plugin.json", "plugins/cache/c", "plugins/store/new.json"}; !slices.Equal(slices.Sorted(slices.Values(r.Returned)), want) {
		t.Errorf("returned %q, want %q", r.Returned, want)
	}
	if want := []string{"plugins/cache/a/plugin.json", "plugins/cache/b/plugin.json"}; !slices.Equal(slices.Sorted(slices.Values(r.Detached)), want) {
		t.Errorf("detached %q, want %q", r.Detached, want)
	}
	if !linked(t, a, "one", "plugins") {
		t.Error("plugins/ of the account is not a link to shared/")
	}
	for rel, want := range map[string]string{
		"plugins/store/known.json":    "{}",
		"plugins/store/new.json":      `{"n":1}`,
		"plugins/cache/a/plugin.json": `{"v":2}`,
		"plugins/cache/b/plugin.json": `{"v":1}`,
		"plugins/cache/c/plugin.json": `{"v":1}`,
	} {
		if got := read(t, filepath.Join(a.Shared(), rel)); got != want {
			t.Errorf("shared %s is %q, want %q", rel, got, want)
		}
	}
	if got, want := backups(t, a, "one"), map[string]string{"plugins/cache/a/plugin.json": `{"v":1}`, "plugins/cache/b/plugin.json": `{"v":0}`}; !maps.Equal(got, want) {
		t.Errorf("the backup holds %v, want %v", got, want)
	}
	for rel, want := range own {
		at := filepath.Join(acc, rel)
		if st, err := os.Lstat(at); err != nil || st.Mode()&fs.ModeSymlink != 0 || read(t, at) != want {
			t.Errorf("codex's own %s was touched: %v", rel, err)
		}
	}
}

// TestClaudesOwnStays: what claude keeps for the account — its sign-in, its
// .claude.json and the temporary it writes it through — is neither linked nor
// carried into shared/; a link leading elsewhere stays and is named; a link
// whose entry left shared/ goes.
func TestClaudesOwnStays(t *testing.T) {
	_, a := contour(t, "claude")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	acc := a.Account("one")
	own := map[string]string{".credentials.json": "one", ".claude.json": `{"a":1}`, ".claude.json.tmp.7.1": `{"a":`, "backups/.claude.json.1": "{}"}
	for rel, body := range own {
		write(t, filepath.Join(acc, rel), body, newer)
	}
	elsewhere := filepath.Join(t.TempDir(), "disk")
	if err := os.Symlink(elsewhere, filepath.Join(acc, "scratch")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(a.Shared(), "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}

	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Unlinked, []string{"CLAUDE.md"}) || !slices.Equal(r.Foreign, []string{"scratch"}) ||
		len(r.Linked)+len(r.Returned)+len(r.Detached) > 0 {
		t.Errorf("the guard did %+v", r)
	}
	for rel, want := range own {
		at := filepath.Join(acc, rel)
		if st, err := os.Lstat(at); err != nil || st.Mode()&fs.ModeSymlink != 0 || read(t, at) != want {
			t.Errorf("claude's own %s was touched: %v", rel, err)
		}
		if _, err := os.Lstat(filepath.Join(a.Shared(), rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("claude's own %s went into shared/: %v", rel, err)
		}
	}
	if to, err := os.Readlink(filepath.Join(acc, "scratch")); err != nil || to != elsewhere {
		t.Errorf("the link leading elsewhere is %q (%v)", to, err)
	}
}

// TestAGuardKeepsToItsContour: a look tells what the guard then does and
// changes nothing; the guard writes in the agent's directory of the contour
// alone; a guard run again does nothing.
func TestAGuardKeepsToItsContour(t *testing.T) {
	root, a := contour(t, "claude")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	acc := a.Account("one")
	for _, name := range []string{"settings.json", "history.jsonl"} {
		if err := os.Remove(filepath.Join(acc, name)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(acc, "settings.json"), `{"model":"fable"}`, newer)
	write(t, filepath.Join(acc, "history.jsonl"), "{}\n{}\n", older.Add(-time.Hour))
	write(t, filepath.Join(acc, "todo.md"), "new", newer)
	write(t, filepath.Join(a.Shared(), "agents", "x.md"), "agent", newer)

	outside := func() map[string]string {
		all := tree(t, filepath.Dir(root))
		maps.DeleteFunc(all, func(path, _ string) bool { return path == a.Dir || strings.HasPrefix(path, a.Dir+"/") })
		return all
	}
	before, inside := outside(), tree(t, a.Dir)
	look, err := a.Look("one")
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, a.Dir); !maps.Equal(inside, after) {
		t.Errorf("a look changed the contour:\nbefore %v\nafter  %v", inside, after)
	}
	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if r.Clean() || !slices.Equal(look.Linked, r.Linked) || !slices.Equal(look.Unlinked, r.Unlinked) || !slices.Equal(look.Returned, r.Returned) ||
		!slices.Equal(look.Detached, r.Detached) || !slices.Equal(look.Foreign, r.Foreign) ||
		!slices.Equal(look.Merged, r.Merged) || !slices.Equal(look.Mended, r.Mended) {
		t.Errorf("a look says %+v, the guard did %+v", look, r)
	}
	if after := outside(); !maps.Equal(before, after) {
		t.Errorf("the guard wrote outside the agent's directory of the contour:\nbefore %v\nafter  %v", before, after)
	}

	again := tree(t, a.Dir)
	if r, err := a.Guard("one"); err != nil || !r.Clean() {
		t.Errorf("a guard run again did %+v (%v)", r, err)
	}
	if after := tree(t, a.Dir); !maps.Equal(again, after) {
		t.Errorf("a guard run again changed the contour:\nbefore %v\nafter  %v", again, after)
	}
}

// TestAWriteDuringTheGuardStays: the agent writes a name again while the
// guard compares what it wrote there before — a file, or a file in the
// directory codex makes — and the new write stays where it lies, with no link
// over it, until the next guard settles it.
func TestAWriteDuringTheGuardStays(t *testing.T) {
	for _, c := range []struct{ agent, name, rel string }{
		{"claude", "settings.json", "settings.json"},
		{"codex", "plugins", "plugins/store/known.json"},
	} {
		t.Run(c.agent, func(t *testing.T) {
			_, a := contour(t, c.agent)
			if _, err := a.Make("one"); err != nil {
				t.Fatal(err)
			}
			acc := a.Account("one")
			if err := os.Remove(filepath.Join(acc, c.name)); err != nil {
				t.Fatal(err)
			}
			// A copy equal to the shared one: the guard drops it after
			// comparing.
			write(t, filepath.Join(acc, c.rel), read(t, filepath.Join(a.Shared(), c.rel)), newer)
			again := filepath.Join(acc, c.rel)
			wrote := false
			compare = func(a string, ai fs.FileInfo, b string, bi fs.FileInfo) (bool, error) {
				same, err := equal(a, ai, b, bi)
				if !wrote {
					wrote = true
					write(t, again, `{"written":"meanwhile"}`, newer.Add(time.Hour))
				}
				return same, err
			}
			t.Cleanup(func() { compare = equal })

			r, err := a.Guard("one")
			if err != nil {
				t.Fatal(err)
			}
			if !wrote {
				t.Fatal("the guard compared nothing")
			}
			if slices.Contains(r.Linked, c.name) {
				t.Errorf("the guard says it linked %s over the write", c.name)
			}
			if st, err := os.Lstat(filepath.Join(acc, c.name)); err != nil || st.Mode()&fs.ModeSymlink != 0 {
				t.Errorf("a link went over the write: %v", err)
			}
			if got := read(t, again); got != `{"written":"meanwhile"}` {
				t.Errorf("the write is %q", got)
			}

			compare = equal
			if _, err := a.Guard("one"); err != nil {
				t.Fatal(err)
			}
			if !linked(t, a, "one", c.name) {
				t.Errorf("the next guard did not link %s", c.name)
			}
			if got := read(t, filepath.Join(a.Shared(), c.rel)); got != `{"written":"meanwhile"}` {
				t.Errorf("the next guard left shared %s %q", c.rel, got)
			}
			if r, err := a.Guard("one"); err != nil || !r.Clean() {
				t.Errorf("a third guard did %+v (%v)", r, err)
			}
		})
	}
}

// TestGuardsOfAnAgentTakeTurns: accounts of an agent share shared/, so a
// guard waits while another guard of the agent holds its directory.
func TestGuardsOfAnAgentTakeTurns(t *testing.T) {
	_, a := contour(t, "claude")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(a.Account("one"), "settings.json")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(a.Account("one"), "settings.json"), `{"model":"fable"}`, newer)
	held, err := os.OpenFile(filepath.Join(a.Dir, ".guard.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := a.Guard("one")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a guard ran while another held the agent's directory (%v)", err)
	case <-time.After(200 * time.Millisecond):
	}
	held.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !linked(t, a, "one", "settings.json") {
		t.Error("the guard did not finish after the other let go")
	}
}

// TestNamesAreEntries: a contour, an account or an agent that is not one
// entry of a directory is refused, and a guard of an account not made says
// so.
func TestNamesAreEntries(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct{ contour, agent string }{{"..", "claude"}, {"a/b", "claude"}, {"", "claude"}, {"work", "gemini"}, {"work", "../claude"}} {
		if _, err := Of(root, c.contour, c.agent); err == nil {
			t.Errorf("a contour %q of %q is not refused", c.contour, c.agent)
		}
	}
	if _, err := Of("root", "work", "claude"); err == nil {
		t.Error("a relative root is not refused")
	}
	a, err := Of(root, "work", "claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"..", "x/y", ""} {
		if _, err := a.Make(account); err == nil {
			t.Errorf("an account %q is not refused", account)
		}
	}
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Guard("two"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a guard of an account not made says %v", err)
	}
	if _, err := a.Look("two"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a look at an account not made says %v", err)
	}
}

// Parse reads the names off the path of a home alone: shared/, detached/, an
// agent with no homes, a hidden name, a directory beside contours/ or a
// relative path name no home.
func TestParseReadsTheNamesOfAHome(t *testing.T) {
	contour, agent, account, ok := Parse("/srv/root/contours/work/claude/accounts/one/")
	if !ok || contour != "work" || agent != "claude" || account != "one" {
		t.Errorf("the home reads as %q %q %q (%v)", contour, agent, account, ok)
	}
	for _, dir := range []string{
		"/srv/root/contours/work/claude/shared",
		"/srv/root/contours/work/claude/detached/one",
		"/srv/root/contours/work/gemini/accounts/one",
		"/srv/root/contours/.work/claude/accounts/one",
		"/srv/root/contours/work/claude/accounts/.one",
		"/srv/root/boxes/work/claude/accounts/one",
		"srv/contours/work/claude/accounts/one",
		"/home/u/.claude",
	} {
		if c, a, n, ok := Parse(dir); ok {
			t.Errorf("%s reads as the home of %q %q %q", dir, c, a, n)
		}
	}
}

// TestAHomeIsAdoptedAndReleased: a home renamed into shared/ whole becomes
// the home of its first account — what the agent keeps for an account, its
// temporaries too, moves into the account's home, and every other entry is a
// link. A release takes a write of the agent's over a link back into shared/
// first, then the account's own, and leaves shared/ the one home again; it
// refuses while the agent has another account.
func TestAHomeIsAdoptedAndReleased(t *testing.T) {
	_, a := contour(t, "claude")
	for rel, body := range map[string]string{
		".credentials.json":      `{"claudeAiOauth":{}}`,
		".claude.json":           `{"numStartups":3}`,
		".claude.json.tmp.41.7":  "{}",
		"backups/.claude.json.1": "{}",
		"rate-limits.json":       "{}",
	} {
		write(t, filepath.Join(a.Shared(), rel), body, older)
	}
	was := tree(t, a.Shared())
	moved, r, err := a.Adopt("main")
	if err != nil {
		t.Fatal(err)
	}
	mine := []string{".claude.json", ".claude.json.tmp.41.7", ".credentials.json", "backups", "rate-limits.json"}
	if !slices.Equal(moved, mine) {
		t.Errorf("the account took %v, want %v", moved, mine)
	}
	if want := []string{"CLAUDE.md", "history.jsonl", "plugins", "projects", "sessions", "settings.json"}; !slices.Equal(r.Linked, want) {
		t.Errorf("the home links %v, want %v", r.Linked, want)
	}
	if got := names(t, a.Shared()); slices.ContainsFunc(got, a.Owns) {
		t.Errorf("shared/ keeps the account's own: %v", got)
	}
	if got := read(t, filepath.Join(a.Account("main"), ".credentials.json")); got != `{"claudeAiOauth":{}}` {
		t.Errorf("the sign-in of the account is %q", got)
	}

	if _, err := a.Make("second"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Release("main"); err == nil || !strings.Contains(err.Error(), "second") {
		t.Errorf("a release beside another account gave %v", err)
	}
	if err := os.RemoveAll(a.Account("second")); err != nil {
		t.Fatal(err)
	}

	settings := filepath.Join(a.Account("main"), "settings.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	write(t, settings, `{"model":"sonnet"}`, newer)
	returned, err := a.Release("main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(returned, mine) {
		t.Errorf("the release gave back %v, want %v", returned, mine)
	}
	if there := names(t, filepath.Join(a.Dir, "accounts")); len(there) > 0 {
		t.Errorf("the accounts left are %v", there)
	}
	was[filepath.Join(a.Shared(), "settings.json")] = `{"model":"sonnet"}`
	if got := tree(t, a.Shared()); !maps.Equal(got, was) {
		t.Errorf("shared/ is\n%v\nwant\n%v", got, was)
	}
}

// symlink makes a link at the path, and the directory it lies in.
func symlink(t *testing.T, to, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

// touchLink sets the time of the link itself, not of what it leads to.
func touchLink(t *testing.T, at string, when time.Time) {
	t.Helper()
	ts := unix.NsecToTimespec(when.UnixNano())
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, at, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		t.Fatal(err)
	}
}

// TestALinkByTheHomeIsMendedIntoShared: codex installs its daemon while
// packages/ is a directory of the account's, and links the current release
// by the path of the account's home. The guard brings the link into shared/
// leading there by a relative path, so it holds once the homes are gone and
// when shared/ moves away under another name; a link into what the account
// keeps of its own and one leading elsewhere stay. A second account's copy
// of the same install, mended, is the shared one and leaves no backup; a
// third account's newer release is mended as it replaces the shared link.
func TestALinkByTheHomeIsMendedIntoShared(t *testing.T) {
	root, a := contour(t, "codex")
	current := filepath.Join("packages", "app-server-daemon", "current")
	install := func(account, release string) string {
		t.Helper()
		if _, err := a.Make(account); err != nil {
			t.Fatal(err)
		}
		home := a.Account(account)
		if err := os.Remove(filepath.Join(home, "packages")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		releases := filepath.Join(home, "packages", "app-server-daemon", "releases")
		write(t, filepath.Join(releases, release, "codex"), "daemon "+release, older)
		symlink(t, filepath.Join(releases, release), filepath.Join(home, current))
		return home
	}
	guard := func(account string) Result {
		t.Helper()
		before := tree(t, a.Dir)
		look, err := a.Look(account)
		if err != nil {
			t.Fatal(err)
		}
		if after := tree(t, a.Dir); !maps.Equal(before, after) {
			t.Errorf("a look at %s changed the contour", account)
		}
		r, err := a.Guard(account)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(look.Mended, r.Mended) {
			t.Errorf("a look at %s says %q mended, the guard mended %q", account, look.Mended, r.Mended)
		}
		return r
	}

	home := install("work2", "0.173.0")
	auth, elsewhere := filepath.Join(home, "auth.json"), filepath.Join(t.TempDir(), "disk")
	symlink(t, auth, filepath.Join(home, "packages", "auth"))
	symlink(t, elsewhere, filepath.Join(home, "packages", "disk"))
	if r := guard("work2"); !slices.Equal(r.Mended, []string{current}) {
		t.Errorf("the guard of work2 mended %q, want %q", r.Mended, current)
	}
	for rel, want := range map[string]string{current: "releases/0.173.0", "packages/auth": auth, "packages/disk": elsewhere} {
		if to, err := os.Readlink(filepath.Join(a.Shared(), rel)); err != nil || to != want {
			t.Errorf("shared %s leads to %q (%v), want %q", rel, to, err, want)
		}
	}

	install("work3", "0.173.0")
	if r := guard("work3"); len(r.Detached)+len(r.Mended) > 0 {
		t.Errorf("the same install of work3 did %+v", r)
	}
	if got := backups(t, a, "work3"); len(got) > 0 {
		t.Errorf("the same install of work3 left the backup %v", got)
	}

	install("work4", "0.174.0")
	touchLink(t, filepath.Join(a.Shared(), current), older)
	touchLink(t, filepath.Join(a.Account("work4"), current), newer)
	if r := guard("work4"); !slices.Equal(r.Mended, []string{current}) || !slices.Contains(r.Returned, current) {
		t.Errorf("the newer release of work4 did %+v", r)
	}
	if got, want := backups(t, a, "work4"), map[string]string{current: "-> releases/0.173.0"}; !maps.Equal(got, want) {
		t.Errorf("the backup of work4 holds %v, want %v", got, want)
	}

	if err := os.RemoveAll(filepath.Join(a.Dir, "accounts")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(a.Shared(), current, "codex")); got != "daemon 0.174.0" {
		t.Errorf("with the homes gone the current release is %q", got)
	}
	moved := filepath.Join(root, "home")
	if err := os.Rename(a.Shared(), moved); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(moved, current, "codex")); got != "daemon 0.174.0" {
		t.Errorf("with shared/ moved the current release is %q", got)
	}
}

// TestMendPointsBrokenLinksIntoShared: a link of shared/ an agent wrote by
// the path of a home that is gone now leads into shared/ again after a mend,
// and after a guard of any account; a link into an account's own entry, one
// into another agent's account, a relative one and one leading elsewhere
// stay. A mend or a guard run again does nothing.
func TestMendPointsBrokenLinksIntoShared(t *testing.T) {
	root, a := contour(t, "codex")
	gone := a.Account("gone")
	daemon := filepath.Join("packages", "app-server-daemon")
	write(t, filepath.Join(a.Shared(), daemon, "releases", "0.173.0", "codex"), "daemon", older)
	stay := map[string]string{
		"packages/auth":  filepath.Join(gone, "auth.json"),
		"packages/home":  gone,
		"packages/other": filepath.Join(root, Dir, "work", "claude", "accounts", "gone", "packages"),
		"packages/rel":   "app-server-daemon/releases",
		"packages/disk":  filepath.Join(t.TempDir(), "disk"),
	}
	for rel, to := range stay {
		symlink(t, to, filepath.Join(a.Shared(), rel))
	}
	broken := func() {
		t.Helper()
		for rel, to := range map[string]string{
			filepath.Join(daemon, "current"): filepath.Join(gone, daemon, "releases", "0.173.0"),
			"tools":                          filepath.Join(gone, daemon),
		} {
			at := filepath.Join(a.Shared(), rel)
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			symlink(t, to, at)
		}
	}
	want := []string{filepath.Join(daemon, "current"), "tools"}
	check := func(how string, mended []string) {
		t.Helper()
		if !slices.Equal(mended, want) {
			t.Errorf("%s mended %q, want %q", how, mended, want)
		}
		for _, rel := range []string{filepath.Join(daemon, "current"), filepath.Join("tools", "releases", "0.173.0")} {
			if got := read(t, filepath.Join(a.Shared(), rel, "codex")); got != "daemon" {
				t.Errorf("after %s shared %s holds %q", how, rel, got)
			}
		}
		for rel, want := range stay {
			if to, err := os.Readlink(filepath.Join(a.Shared(), rel)); err != nil || to != want {
				t.Errorf("after %s shared %s leads to %q (%v), want %q", how, rel, to, err, want)
			}
		}
	}

	broken()
	mended, err := a.Mend()
	if err != nil {
		t.Fatal(err)
	}
	check("a mend", mended)
	if again, err := a.Mend(); err != nil || len(again) > 0 {
		t.Errorf("a mend run again mended %q (%v)", again, err)
	}

	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	broken()
	look, err := a.Look("one")
	if err != nil {
		t.Fatal(err)
	}
	if look.Clean() {
		t.Errorf("a look with links to mend says %+v: nothing to do", look)
	}
	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	check("a guard", r.Mended)
	if !slices.Equal(look.Mended, r.Mended) {
		t.Errorf("a look says %q mended, the guard mended %q", look.Mended, r.Mended)
	}
	if r, err := a.Guard("one"); err != nil || !r.Clean() {
		t.Errorf("a guard run again did %+v (%v)", r, err)
	}
}

// TestAMendKeepsTheAgentsWrite: the agent writes a link again or takes it
// out after the mend read it, or takes out what the walk listed and has not
// reached yet: its write stays, and the mend goes on.
func TestAMendKeepsTheAgentsWrite(t *testing.T) {
	for _, c := range []struct {
		name      string
		meanwhile func(a Agent, at string) error
		want      string
		mended    bool
	}{
		{"written again", func(_ Agent, at string) error {
			if err := os.Remove(at); err != nil {
				return err
			}
			return os.Symlink("releases/0.174.0", at)
		}, "releases/0.174.0", false},
		{"taken out", func(_ Agent, at string) error { return os.Remove(at) }, "", false},
		{"taken out ahead", func(a Agent, at string) error {
			if err := os.Remove(filepath.Join(filepath.Dir(at), "zz")); err != nil {
				return err
			}
			return os.RemoveAll(filepath.Join(a.Shared(), "packages", "z"))
		}, "releases/0.173.0", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, a := contour(t, "codex")
			gone := a.Account("gone")
			daemon := filepath.Join(a.Shared(), "packages", "app-server-daemon")
			current := filepath.Join(daemon, "current")
			write(t, filepath.Join(daemon, "releases", "0.173.0", "codex"), "daemon", older)
			symlink(t, filepath.Join(gone, "packages", "app-server-daemon", "releases", "0.173.0"), current)
			symlink(t, filepath.Join(gone, "packages", "app-server-daemon", "releases"), filepath.Join(daemon, "zz"))
			write(t, filepath.Join(a.Shared(), "packages", "z", "x"), "x", older)
			wrote := false
			readlink = func(path string) (string, error) {
				to, err := os.Readlink(path)
				if path == current && !wrote {
					wrote = true
					if err := c.meanwhile(a, current); err != nil {
						t.Fatal(err)
					}
				}
				return to, err
			}
			t.Cleanup(func() { readlink = os.Readlink })

			mended, err := a.Mend()
			if err != nil {
				t.Fatal(err)
			}
			if !wrote {
				t.Fatal("the mend read no link")
			}
			if got := slices.Contains(mended, "packages/app-server-daemon/current"); got != c.mended {
				t.Errorf("the mend says %q mended", mended)
			}
			to, err := os.Readlink(current)
			if c.want == "" {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the link the agent took out is back, leading to %q (%v)", to, err)
				}
			} else if to != c.want {
				t.Errorf("the link leads to %q (%v), want %q", to, err, c.want)
			}
			if _, err := os.Lstat(filepath.Join(a.Dir, ".mending")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the mend left its spare link: %v", err)
			}
		})
	}
}

// TestJournalsMergeLineByLine: each daemon of codex's accounts keeps the
// names of its threads in session_index.jsonl, and two copies of it are
// merged: the lines of the account's the shared copy lacks are appended in
// their order, the shared lines stay as they are, nothing is detached, and a
// line the agent appends to the shared copy meanwhile stays. A last line
// left without its end on either side is not glued to the next one.
func TestJournalsMergeLineByLine(t *testing.T) {
	const name = "session_index.jsonl"
	one, two, three, four, five := `{"id":"1","thread_name":"one"}`, `{"id":"2","thread_name":"two"}`,
		`{"id":"3","thread_name":"three"}`, `{"id":"4","thread_name":"four"}`, `{"id":"5","thread_name":"five"}`
	for _, c := range []struct{ name, shared, account, meanwhile, want string }{
		{"lines without their end", one + "\n" + two, three + "\n" + one + "\n" + four, "",
			one + "\n" + two + "\n" + three + "\n" + four + "\n"},
		{"a line appended meanwhile", one + "\n" + two + "\n", three + "\n" + one + "\n", five + "\n",
			one + "\n" + two + "\n" + five + "\n" + three + "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, a := contour(t, "codex")
			common := filepath.Join(a.Shared(), name)
			write(t, common, c.shared, older)
			if _, err := a.Make("work2"); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(a.Account("work2"), name)
			if err := os.Remove(at); err != nil {
				t.Fatal(err)
			}
			write(t, at, c.account, newer)
			look, err := a.Look("work2")
			if err != nil {
				t.Fatal(err)
			}
			appended := false
			readAll = func(path string) ([]byte, error) {
				raw, err := os.ReadFile(path)
				if path == common && !appended {
					appended = true
					f, err := os.OpenFile(common, os.O_WRONLY|os.O_APPEND, 0)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := f.WriteString(c.meanwhile); err != nil {
						t.Fatal(err)
					}
					f.Close()
				}
				return raw, err
			}
			t.Cleanup(func() { readAll = os.ReadFile })

			r, err := a.Guard("work2")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Merged, []string{name}) || len(r.Returned)+len(r.Detached) > 0 || !slices.Equal(look.Merged, r.Merged) {
				t.Errorf("the guard did %+v, a look said %+v", r, look)
			}
			if got := read(t, common); got != c.want {
				t.Errorf("the shared journal is\n%s\nwant\n%s", got, c.want)
			}
			if !linked(t, a, "work2", name) {
				t.Errorf("%s is not a link to shared/ again", name)
			}
			if got := backups(t, a, "work2"); len(got) > 0 {
				t.Errorf("the backup holds %v", got)
			}
			if r, err := a.Guard("work2"); err != nil || !r.Clean() {
				t.Errorf("a guard run again did %+v (%v)", r, err)
			}
		})
	}
}

// TestClaudesDaemonIsTheAccounts: the daemon of claude --bg keeps its key,
// its roster, its log, the background sessions it starts again and the
// workers it runs in the home, and two accounts' daemons on one of each
// would take each other's sessions or run each worker twice. Homes laid out
// when these were shared lose their links to them: the first home guarded
// takes what shared/ held in its link's place, the others start their own,
// and a new home has no link to them.
func TestClaudesDaemonIsTheAccounts(t *testing.T) {
	_, a := contour(t, "claude")
	daemon := map[string]string{"daemon/pipe.key": "key", "daemon/roster.json": `{"s":1}`,
		"daemon.json": `{"scheduled":[]}`, "daemon.lock": "4100", "daemon.log": "started\n",
		"daemon.status.json": `{"supervisorPid":4100}`, "jobs/j1/state.json": `{"id":"j1"}`}
	for rel, body := range daemon {
		write(t, filepath.Join(a.Shared(), rel), body, older)
	}
	unshared := []string{"daemon", "daemon.json", "daemon.lock", "daemon.log", "daemon.status.json", "jobs"}
	for _, account := range []string{"one", "two"} {
		if _, err := a.Make(account); err != nil {
			t.Fatal(err)
		}
		for _, name := range unshared {
			at := filepath.Join(a.Account(account), name)
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(a.Shared(), name), at)
		}
	}

	before := tree(t, a.Dir)
	look, err := a.Look("one")
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, a.Dir); !maps.Equal(before, after) {
		t.Error("a look changed the contour")
	}
	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Unlinked, unshared) || !slices.Equal(look.Unlinked, unshared) || len(r.Linked)+len(r.Returned)+len(r.Detached) > 0 {
		t.Errorf("the guard of one did %+v, a look said %+v", r, look)
	}
	for rel, want := range daemon {
		at := filepath.Join(a.Account("one"), rel)
		top := filepath.Join(a.Account("one"), strings.SplitN(rel, "/", 2)[0])
		if st, err := os.Lstat(top); err != nil || st.Mode()&fs.ModeSymlink != 0 || read(t, at) != want {
			t.Errorf("one's %s is not its own with what shared/ held: %v", rel, err)
		}
	}
	for _, name := range unshared {
		if _, err := os.Lstat(filepath.Join(a.Shared(), name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("shared/ still has %s: %v", name, err)
		}
	}

	r, err = a.Guard("two")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Unlinked, unshared) {
		t.Errorf("the guard of two did %+v", r)
	}
	if _, err := a.Make("three"); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"one", "two", "three"} {
		if account != "one" {
			for _, name := range unshared {
				if _, err := os.Lstat(filepath.Join(a.Account(account), name)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s has %s: %v", account, name, err)
				}
			}
		}
		if r, err := a.Guard(account); err != nil || !r.Clean() {
			t.Errorf("a guard of %s run again did %+v (%v)", account, r, err)
		}
	}
}

// TestMendReadsTheOldPlaceOfAHome: the move into the contour leaves a link
// where the home was, and a session started by the old path writes its
// links by it. A link of shared/ into a home by its old place is mended as
// one by the home's own path — read past the links of the home to shared/
// on the way — and one into the account's own entry by the old place stays.
func TestMendReadsTheOldPlaceOfAHome(t *testing.T) {
	_, a := contour(t, "codex")
	daemon := filepath.Join("packages", "app-server-daemon")
	write(t, filepath.Join(a.Shared(), daemon, "releases", "0.173.0", "codex"), "daemon", older)
	if _, err := a.Make("work"); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(t.TempDir(), ".codex-profiles", "work")
	symlink(t, a.Account("work"), old)
	current := filepath.Join(daemon, "current")
	symlink(t, filepath.Join(old, daemon, "releases", "0.173.0"), filepath.Join(a.Shared(), current))
	auth := filepath.Join(old, "auth.json")
	symlink(t, auth, filepath.Join(a.Shared(), "packages", "auth"))

	mended, err := a.Mend()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(mended, []string{current}) {
		t.Errorf("the mend mended %q, want %q", mended, current)
	}
	for rel, want := range map[string]string{current: "releases/0.173.0", "packages/auth": auth} {
		if to, err := os.Readlink(filepath.Join(a.Shared(), rel)); err != nil || to != want {
			t.Errorf("shared %s leads to %q (%v), want %q", rel, to, err, want)
		}
	}
}

// TestMendLeavesTheUsersLink: an entry of a home the user pointed elsewhere
// is not shared/'s, and a link of shared/ through it stays as the user wrote
// it while shared/ has nothing in its place; one through an entry of the
// home linked to shared/ is mended.
func TestMendLeavesTheUsersLink(t *testing.T) {
	_, a := contour(t, "claude")
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(t.TempDir(), "disk")
	write(t, filepath.Join(disk, "notes.md"), "mine", older)
	symlink(t, disk, filepath.Join(a.Account("one"), "data"))
	users := filepath.Join(a.Account("one"), "data", "notes.md")
	symlink(t, users, filepath.Join(a.Shared(), "notes.md"))
	symlink(t, filepath.Join(a.Account("one"), "plugins", "store"), filepath.Join(a.Shared(), "store"))

	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Mended, []string{"store"}) || !slices.Equal(r.Foreign, []string{"data"}) {
		t.Errorf("the guard did %+v", r)
	}
	if to, err := os.Readlink(filepath.Join(a.Shared(), "notes.md")); err != nil || to != users {
		t.Errorf("the user's link leads to %q (%v), want %q", to, err, users)
	}
	if got := read(t, filepath.Join(a.Shared(), "notes.md")); got != "mine" {
		t.Errorf("the user's link reads %q", got)
	}
	if to, err := os.Readlink(filepath.Join(a.Shared(), "store")); err != nil || to != "plugins/store" {
		t.Errorf("the link through the home's link to shared/ leads to %q (%v)", to, err)
	}
}

// daemonOn listens where the codex daemon of the home does, until the test
// stops it. The socket lies in a short directory of its own: a unix socket
// takes 108 bytes of path at most.
func daemonOn(t *testing.T, home string) (stop func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	symlink(t, filepath.Join(dir, "s"), CodexSocket(home))
	return func() { _ = ln.Close() }
}

// TestJournalsAreLinkedBeforeTheDaemon: codex's daemon that finds no journal
// starts one of the account's, so shared/ gets each journal, empty, before
// any home is made or guarded, and the home links it; a look tells the link
// and makes nothing. A home that holds a journal of its own while shared/
// has none brings it into shared/ whole.
func TestJournalsAreLinkedBeforeTheDaemon(t *testing.T) {
	_, a := contour(t, "codex")
	const index, history = "session_index.jsonl", "history.jsonl"
	r, err := a.Make("one")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{index, history} {
		if !slices.Contains(r.Linked, name) || !linked(t, a, "one", name) {
			t.Errorf("a new home does not link %s: %+v", name, r)
		}
	}
	if got := read(t, filepath.Join(a.Shared(), index)); got != "" {
		t.Errorf("shared/%s is %q, made empty", index, got)
	}

	for _, at := range []string{filepath.Join(a.Shared(), index), filepath.Join(a.Account("one"), index)} {
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, a.Dir)
	look, err := a.Look("one")
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, a.Dir); !maps.Equal(before, after) {
		t.Error("a look changed the contour")
	}
	if r, err = a.Guard("one"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Linked, []string{index}) || !slices.Equal(look.Linked, r.Linked) || !linked(t, a, "one", index) {
		t.Errorf("the guard did %+v, a look said %+v", r, look)
	}

	for _, at := range []string{filepath.Join(a.Shared(), history), filepath.Join(a.Account("one"), history)} {
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(a.Account("one"), history), "typed\n", older)
	if r, err = a.Guard("one"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Returned, []string{history}) || len(r.Detached) > 0 {
		t.Errorf("the home's own history did %+v", r)
	}
	if got := read(t, filepath.Join(a.Shared(), history)); got != "typed\n" || !linked(t, a, "one", history) {
		t.Errorf("shared/%s is %q", history, got)
	}
}

// TestARunOfClaudeWritesThroughTheLinkOfSessions: claude makes sessions/ in
// its configuration directory at the start of every run of it and keeps the
// key its sessions message each other by there. shared/ has the directory
// before any home is made, so the run writes through the link and the home
// stays in line with shared/; once the key is gone, the release takes the
// empty directory along and gives the home back as it was.
func TestARunOfClaudeWritesThroughTheLinkOfSessions(t *testing.T) {
	_, a := contour(t, "claude")
	r, err := a.Make("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Linked, "sessions") || !linked(t, a, "one", "sessions") {
		t.Fatalf("a new home does not link sessions/: %+v", r)
	}
	// What claude does at its start, with the home as its CLAUDE_CONFIG_DIR.
	key := filepath.Join(a.Account("one"), "sessions", "4242.5e1f.key")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, key, `{"peerToken":"t"}`, older)
	look, err := a.Look("one")
	if err != nil || !look.Clean() {
		t.Errorf("a run of claude put the home out of line: %+v, %v", look, err)
	}
	if read(t, filepath.Join(a.Shared(), "sessions", "4242.5e1f.key")) == "" {
		t.Error("the key of the run is not in shared/sessions")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Release("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(a.Shared(), "sessions")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the empty sessions/ the guard seeded stayed after the release: %v", err)
	}
}

// TestAJournalWaitsForTheDaemon: a copy of a journal the account's daemon
// writes is held open by it, and stays where it is while the daemon runs;
// once it stops, the copy merges into shared/. history.jsonl, which codex
// trims from its oldest line, never merges: of two copies the newer wins.
func TestAJournalWaitsForTheDaemon(t *testing.T) {
	_, a := contour(t, "codex")
	const index, history = "session_index.jsonl", "history.jsonl"
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(a.Shared(), index), "1\n", older)
	own := func(name, body string) {
		t.Helper()
		at := filepath.Join(a.Account("one"), name)
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
		write(t, at, body, newer)
	}
	own(index, "2\n")
	own(history, "typed late\n")
	stop := daemonOn(t, a.Account("one"))

	before := tree(t, a.Dir)
	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Held, []string{history, index}) && !slices.Equal(r.Held, []string{index, history}) ||
		len(r.Merged)+len(r.Returned)+len(r.Detached) > 0 {
		t.Errorf("with the daemon running the guard did %+v", r)
	}
	if after := tree(t, a.Dir); !maps.Equal(before, after) {
		t.Error("with the daemon running the guard changed the contour")
	}

	stop()
	if r, err = a.Guard("one"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Merged, []string{index}) || !slices.Equal(r.Returned, []string{history}) ||
		!slices.Equal(r.Detached, []string{history}) || len(r.Held) > 0 {
		t.Errorf("with the daemon gone the guard did %+v", r)
	}
	if got := read(t, filepath.Join(a.Shared(), index)); got != "1\n2\n" {
		t.Errorf("shared/%s is %q", index, got)
	}
	if got := read(t, filepath.Join(a.Shared(), history)); got != "typed late\n" {
		t.Errorf("shared/%s is %q", history, got)
	}
	if got, want := backups(t, a, "one"), map[string]string{history: "{}\n"}; !maps.Equal(got, want) {
		t.Errorf("the backup holds %v, want %v", got, want)
	}
}

// TestACodexHomeIsReleasedAsItWas: the journals the guard seeded for the
// links of a home go with it on a release, and shared/ is the home it was;
// a journal that holds lines stays.
func TestACodexHomeIsReleasedAsItWas(t *testing.T) {
	_, a := contour(t, "codex")
	write(t, filepath.Join(a.Shared(), "auth.json"), "{}", older)
	was := tree(t, a.Shared())
	if _, _, err := a.Adopt("main"); err != nil {
		t.Fatal(err)
	}
	if !linked(t, a, "main", "session_index.jsonl") {
		t.Fatal("the adopted home does not link session_index.jsonl")
	}
	if _, err := a.Release("main"); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, a.Shared()); !maps.Equal(got, was) {
		t.Errorf("shared/ is\n%v\nwant\n%v", got, was)
	}
}

// TestClaudesHistoryIsLinkedBeforeAStart: claude writes what was typed into
// history.jsonl of its home, and a home that finds no link starts its own;
// shared/ has it before any home is made, empty if need be. Two copies are
// two versions, not halves: claude prunes its own past the days it keeps,
// and the newer copy wins.
func TestClaudesHistoryIsLinkedBeforeAStart(t *testing.T) {
	_, a := contour(t, "claude")
	const history = "history.jsonl"
	common := filepath.Join(a.Shared(), history)
	if err := os.Remove(common); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	if !linked(t, a, "one", history) || read(t, common) != "" {
		t.Fatalf("a new home does not link an empty shared %s", history)
	}
	write(t, common, "shared\n", older)
	at := filepath.Join(a.Account("one"), history)
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	write(t, at, "pruned\n", newer)
	r, err := a.Guard("one")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Merged) > 0 || !slices.Equal(r.Returned, []string{history}) || read(t, common) != "pruned\n" {
		t.Errorf("two copies of the history did %+v, the shared one reads %q", r, read(t, common))
	}
}
