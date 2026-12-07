package checklist

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionfile"
)

const sid = "5a0c7d1e-2b3f-4a5b-8c6d-7e8f9a0b1c2d"

var t0 = time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)

// lab is the place most tests keep a checklist in.
var lab = mcp.Place{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab"}

// bound is a session in lab started without a name; named is one started
// with it.
func bound(id string, pid int) mcp.Binding { return mcp.Binding{Place: lab, SessionID: id, PID: pid} }

func named(name, id string, pid int) mcp.Binding {
	return mcp.Binding{Place: lab, Name: name, SessionID: id, PID: pid}
}

func keep(t *testing.T, dir string, at time.Time, items ...Item) *Checklist {
	t.Helper()
	p, err := Keep(dir, bound(sid, 4242), items, "", at)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A step at work says since when, and a step done says when it ended: the
// time is the one the step took its status at, and it stays while the step
// keeps its text and its status, however often the list is sent again.
func TestAStepKeepsItsTimeWhileItsTextAndStatusStay(t *testing.T) {
	dir := t.TempDir()
	t1, t2 := t0.Add(10*time.Minute), t0.Add(25*time.Minute)

	keep(t, dir, t0, Item{Text: "read the code", Status: Active}, Item{Text: "write the tests", Status: Pending})
	keep(t, dir, t1, Item{Text: "read the code", Status: Done}, Item{Text: "write the tests", Status: Active})
	got := keep(t, dir, t2, Item{Text: "read the code", Status: Done}, Item{Text: "write the tests", Status: Active},
		Item{Text: "mutate", Status: Pending}, Item{Text: "the old idea", Status: Dropped})

	want := []string{t1.Format(Stamp), t1.Format(Stamp), "", ""}
	for i, it := range got.Items {
		if it.Since != want[i] {
			t.Errorf("step %q (%s) says since %q, meant %q", it.Text, it.Status, it.Since, want[i])
		}
	}
	if got.At != t2.Format(Stamp) || got.PID != 4242 || got.SessionID != sid ||
		got.ConfigDir != lab.ConfigDir || got.Dir != lab.Dir {
		t.Errorf("the checklist is stamped %+v", got)
	}
	if on := Read(dir, lab, ""); on == nil || len(on.Items) != 4 || on.Items[1].Since != t1.Format(Stamp) {
		t.Errorf("the file holds %+v", on)
	}

	// Said otherwise, it is another step: the time starts again.
	got = keep(t, dir, t2.Add(time.Minute), Item{Text: "read the code again", Status: Done})
	if got.Items[0].Since != t2.Add(time.Minute).Format(Stamp) {
		t.Errorf("a step said otherwise kept the time of another: %+v", got.Items[0])
	}
}

// The checklist is the session's — its place and its name — and not the
// conversation's: a session started again under its name — another
// conversation, another process — reads the checklist the one before it left
// and goes on with it, the times of its steps kept, and the checklist then
// says who sent it last. Another session of the directory, under another
// name, starts with none and keeps its own beside it; another directory, or
// the same directory under another account, is another place.
func TestTheChecklistBelongsToTheSessionAndOutlivesItsConversation(t *testing.T) {
	dir := t.TempDir()
	if _, err := Keep(dir, named("lab", sid, 4242), []Item{{Text: "read the code", Status: Done},
		{Text: "write the tests", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}

	const restarted = "6b1d8e2f-3c4a-4b5c-9d7e-8f9a0b1c2d3e"
	if on := Adopt(dir, named("lab", restarted, 5151)); on == nil || on.SessionID != sid || on.Name != "lab" {
		t.Fatalf("the session started again under its name does not find its checklist: %+v", on)
	}
	got, err := Keep(dir, named("lab", restarted, 5151), []Item{{Text: "read the code", Status: Done},
		{Text: "write the tests", Status: Done}, {Text: "mutate", Status: Active}}, "", t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != restarted || got.PID != 5151 || got.Name != "lab" || got.Items[0].Since != t0.Format(Stamp) {
		t.Errorf("the checklist after a restart is %+v", got)
	}

	review := named("lab-review", "7c2e9f3a-4d5b-4c6d-8e7f-9a0b1c2d3e4f", 6262)
	if on := Adopt(dir, review); on != nil {
		t.Errorf("another session of the directory found the checklist of this one: %+v", on)
	}
	if _, err := Keep(dir, review, []Item{{Text: "review the change", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, lab, "lab"); on == nil || len(on.Items) != 3 || on.SessionID != restarted {
		t.Errorf("the checklist of another session took the place of this one: %+v", on)
	}
	if on := Read(dir, lab, "lab-review"); on == nil || len(on.Items) != 1 || on.Name != "lab-review" {
		t.Errorf("the other session keeps %+v", on)
	}
	if on := Read(dir, lab, ""); on != nil {
		t.Errorf("a session without a name reads the checklist of a named one: %+v", on)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("two sessions keep %d files: %v", len(entries), entries)
	}

	for _, other := range []mcp.Place{{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab-2"}, {ConfigDir: "/srv/claude-work", Dir: "/srv/proj/lab"}} {
		if on := Read(dir, other, "lab"); on != nil {
			t.Errorf("%+v reads the checklist of another place: %+v", other, on)
		}
	}
}

// A session started without a name is told by its place alone: another
// session started there without one — another conversation, another process
// — reads the checklist the one before it left and goes on with it.
func TestASessionWithoutANameKeepsTheChecklistOfItsPlace(t *testing.T) {
	dir := t.TempDir()
	keep(t, dir, t0, Item{Text: "read the code", Status: Done}, Item{Text: "write the tests", Status: Active})

	const restarted = "6b1d8e2f-3c4a-4b5c-9d7e-8f9a0b1c2d3e"
	if on := Read(dir, mcp.Place{ConfigDir: "/srv/claude/", Dir: "/srv/proj/./lab"}, ""); on == nil || on.SessionID != sid {
		t.Fatalf("the place written another way does not find its checklist: %+v", on)
	}
	got, err := Keep(dir, bound(restarted, 5151), []Item{{Text: "read the code", Status: Done},
		{Text: "write the tests", Status: Done}, {Text: "mutate", Status: Active}}, "", t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != restarted || got.PID != 5151 || got.Items[0].Since != t0.Format(Stamp) {
		t.Errorf("the checklist after a restart is %+v", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the restart left a second file: %v", entries)
	}

	for _, other := range []mcp.Place{{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab-2"}, {ConfigDir: "/srv/claude-work", Dir: "/srv/proj/lab"}} {
		if on := Read(dir, other, ""); on != nil {
			t.Errorf("%+v reads the checklist of another place: %+v", other, on)
		}
	}
}

// The name of the file is a hash of the account, the repository and the name
// of the session, or of the first two alone for a session without a name —
// for lab, which no checkout holds, the repository is its directory: the
// collector and the hook compute it too, from the same paths and name, so it
// is pinned here.
func TestTheNameOfTheChecklistIsTheHashOfTheSession(t *testing.T) {
	if got := File(lab, "lab"); got != "f7138acc90830a36ac4a7481c26dfb18.json" {
		t.Errorf("the checklist of the session lab in %+v is named %q", lab, got)
	}
	if got := File(lab, ""); got != "d2ba143628e62863dae2533062199cf6.json" {
		t.Errorf("the checklist of a session without a name in %+v is named %q", lab, got)
	}
	if File(lab, "lab-review") == File(lab, "lab") {
		t.Error("two sessions of one place share a file")
	}
	if File(mcp.Place{ConfigDir: "/srv/claude//", Dir: "/srv/proj/lab/"}, "lab") != File(lab, "lab") {
		t.Error("a place written with slashes to spare is another place")
	}
	for _, p := range []mcp.Place{{ConfigDir: "srv/claude", Dir: "/srv/proj/lab"}, {ConfigDir: "/srv/claude"}, {}} {
		if File(p, "lab") != "" {
			t.Errorf("%+v is taken for a place", p)
		}
	}
}

// A file whose place or session is not the one asked for is not its
// checklist, whatever its name.
func TestAFileOfAnotherSessionIsNotTheChecklist(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		file string
		on   Checklist
	}{
		{File(lab, ""), Checklist{ConfigDir: "/srv/claude", Dir: "/srv/proj/other"}},
		{File(lab, ""), Checklist{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab", Name: "lab"}},
		{File(lab, "lab"), Checklist{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab", Name: "lab-review"}},
		{File(lab, "lab"), Checklist{ConfigDir: "/srv/claude", Dir: "/srv/proj/lab"}},
		{File(lab, "lab"), Checklist{ConfigDir: "/srv/claude", Repo: "/srv/proj/other", Dir: "/srv/proj/other", Name: "lab"}},
		{File(lab, "lab"), Checklist{ConfigDir: "/srv/claude-work", Repo: "/srv/proj/lab", Dir: "/srv/proj/lab", Name: "lab"}},
	} {
		c.on.At, c.on.Items = t0.Format(Stamp), []Item{{Text: "x", Status: Active}}
		body, _ := json.Marshal(c.on)
		if err := os.WriteFile(filepath.Join(dir, c.file), body, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"", "lab"} {
			if on := Read(dir, lab, name); on != nil {
				t.Errorf("the session %q read the checklist of %+v", name, c.on)
			}
		}
	}
}

// A server that does not tell the sessions of a place apart keeps
// writing the one checklist of the place, under the conversation that sent it
// last. A named session with no checklist of its own takes it over while
// that conversation is its own — as its checklist, the file of the place gone
// — and leaves it where it is when the conversation is another's.
func TestANamedSessionTakesOverTheChecklistOfItsPlaceOnlyWhenItSentIt(t *testing.T) {
	dir := t.TempDir()
	const theirs = "7c2e9f3a-4d5b-4c6d-8e7f-9a0b1c2d3e4f"
	if _, err := Keep(dir, bound(theirs, 99), []Item{{Text: "another session's", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	for _, b := range []mcp.Binding{named("lab", sid, 4242), named("lab", "", 4242)} {
		if on := Adopt(dir, b); on != nil {
			t.Errorf("%+v took over the checklist another conversation sent: %+v", b, on)
		}
	}
	if Read(dir, lab, "") == nil || Read(dir, lab, "lab") != nil {
		t.Error("the checklist of another conversation was moved")
	}

	if _, err := Keep(dir, bound(sid, 4242), []Item{{Text: "read the code", Status: Active}}, "waits on CI", t0); err != nil {
		t.Fatal(err)
	}
	got := Adopt(dir, named("lab", sid, 4242))
	if got == nil || got.Name != "lab" || got.Note != "waits on CI" || got.Items[0].Since != t0.Format(Stamp) {
		t.Fatalf("the session took over %+v", got)
	}
	if on := Read(dir, lab, "lab"); on == nil || on.SessionID != sid {
		t.Errorf("the checklist taken over is not on disk as the session's: %+v", on)
	}
	if _, err := os.Stat(filepath.Join(dir, File(lab, ""))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file of the place stayed after it was taken over: %v", err)
	}
}

func TestAnEmptyListClearsTheChecklist(t *testing.T) {
	dir := t.TempDir()
	keep(t, dir, t0, Item{Text: "one", Status: Active})
	if p := keep(t, dir, t0); p != nil {
		t.Errorf("an empty list was kept as a checklist: %+v", p)
	}
	if _, err := os.Stat(filepath.Join(dir, File(lab, ""))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file of a cleared checklist is still there: %v", err)
	}
	if p := keep(t, dir, t0); p != nil {
		t.Errorf("clearing a checklist that is not there failed: %+v", p)
	}
}

// The text of a step is one line on a phone; what the tool does not take is
// refused with what to change, and nothing is written.
func TestCleanSqueezesTheTextAndRefusesWhatItDoesNotTake(t *testing.T) {
	items, note, err := Clean([]Item{{Text: "  read\n the   code ", Status: Active, Since: "made up"}}, " waits\non CI ")
	if err != nil || items[0].Text != "read the code" || note != "waits on CI" || items[0].Since != "" {
		t.Errorf("clean gave %+v %q %v", items, note, err)
	}

	many := make([]Item, MaxItems+1)
	for i := range many {
		many[i] = Item{Text: "step", Status: Pending}
	}
	for name, c := range map[string]struct {
		items []Item
		note  string
		says  string
	}{
		"too many steps":    {many, "", "at most 40"},
		"an empty step":     {[]Item{{Text: " \n ", Status: Pending}}, "", "step 1 has no text"},
		"a step too long":   {[]Item{{Text: strings.Repeat("é", MaxText+1), Status: Pending}}, "", "longer than 200"},
		"an unknown status": {[]Item{{Text: "x", Status: "in_progress"}}, "", `"in_progress", not one of pending, active, done, dropped`},
		"a note too long":   {[]Item{{Text: "x", Status: Done}}, strings.Repeat("n", MaxNote+1), "note is longer than 300"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := Keep(dir, bound(sid, 1), c.items, c.note, t0)
			var refused Refusal
			if !errors.As(err, &refused) || !strings.Contains(refused.Why, c.says) {
				t.Errorf("refused with %v, meant a refusal saying %q", err, c.says)
			}
			if Read(dir, lab, "") != nil {
				t.Error("a refused checklist was written")
			}
		})
	}

	exact := []Item{{Text: strings.Repeat("é", MaxText), Status: Pending}}
	if _, _, err := Clean(exact, strings.Repeat("n", MaxNote)); err != nil {
		t.Errorf("a step at the limit was refused: %v", err)
	}
}

// A place that is not one — a path that is not absolute — keeps no checklist,
// and a conversation id that is not one is not written into a checklist
// either. A session whose conversation is not known yet keeps its checklist
// all the same: the conversation is not the key.
func TestKeepWritesOnlyForAPlace(t *testing.T) {
	dir := t.TempDir()
	one := []Item{{Text: "x", Status: Active}}
	for name, b := range map[string]mcp.Binding{
		"a relative directory":       {Place: mcp.Place{ConfigDir: "/srv/claude", Dir: "proj/lab"}, SessionID: sid},
		"no account":                 {Place: mcp.Place{Dir: "/srv/proj/lab"}, SessionID: sid},
		"no place at all":            {SessionID: sid},
		"a conversation that climbs": {Place: lab, SessionID: "../escape"},
	} {
		if _, err := Keep(dir, b, one, "", t0); err == nil {
			t.Errorf("%s: the checklist was kept", name)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("something was written for them: %v", entries)
	}
	if p, err := Keep(dir, mcp.Binding{Place: lab, PID: 7}, one, "", t0); err != nil || p.SessionID != "" || Read(dir, lab, "") == nil {
		t.Errorf("a session with no conversation yet: %+v %v", p, err)
	}
}

// The file is replaced by a rename, and nothing of the write is left beside it.
func TestKeepLeavesOnlyTheChecklist(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "checklists")
	keep(t, dir, t0, Item{Text: "one", Status: Active})
	keep(t, dir, t0, Item{Text: "one", Status: Done})
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != File(lab, "") {
		t.Errorf("the directory holds %v %v", entries, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the checklists directory is open to others: %v %v", info.Mode(), err)
	}
}

// filed writes a checklist the way a server that keeps one checklist a
// conversation does: named by the conversation, with no place in it.
func filed(t *testing.T, dir, id, at string, items ...Item) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"sessionId": id, "pid": 99, "at": at, "items": items})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// transcriptOf puts the transcript of a conversation where claude keeps it:
// under the account, in the directory of the project.
func transcriptOf(t *testing.T, place mcp.Place, id string) {
	t.Helper()
	project := filepath.Join(place.ConfigDir, "projects", projectSlug(place.Dir))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A checklist filed under a conversation is taken over by its place: the one
// whose project holds the transcript of that conversation, under the same
// account. The newest of them becomes the checklist of the place, with its
// times; the files taken over go, and a checklist of another place stays
// where it is.
func TestAChecklistFiledUnderAConversationIsTakenOverByItsPlace(t *testing.T) {
	dir, config := t.TempDir(), t.TempDir()
	here := mcp.Place{ConfigDir: config, Dir: "/srv/proj/lab"}
	const older, newer, elsewhere = "11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	transcriptOf(t, here, older)
	transcriptOf(t, here, newer)
	transcriptOf(t, mcp.Place{ConfigDir: config, Dir: "/srv/proj/other"}, elsewhere)
	filed(t, dir, older, "2026-09-28T09:00:00Z", Item{Text: "the old checklist", Status: Active})
	filed(t, dir, newer, "2026-09-28T10:00:00Z", Item{Text: "read the code", Status: Done, Since: "2026-09-28T09:30:00Z"},
		Item{Text: "write the tests", Status: Active, Since: "2026-09-28T09:45:00Z"})
	filed(t, dir, elsewhere, "2026-09-28T11:00:00Z", Item{Text: "another place", Status: Active})

	got := Adopt(dir, mcp.Binding{Place: here})
	if got == nil || got.SessionID != newer || len(got.Items) != 2 || got.Items[1].Since != "2026-09-28T09:45:00Z" ||
		got.ConfigDir != config || got.Dir != here.Dir {
		t.Fatalf("the place took over %+v", got)
	}
	if on := Read(dir, here, ""); on == nil || on.At != "2026-09-28T10:00:00Z" {
		t.Errorf("the checklist taken over is not on disk as the place's: %+v", on)
	}
	for id, left := range map[string]bool{older: false, newer: false, elsewhere: true} {
		if _, err := os.Stat(filepath.Join(dir, id+".json")); (err == nil) != left {
			t.Errorf("%s: left %v, meant %v", id, err == nil, left)
		}
	}

	// A place with a checklist of its own takes nothing over.
	filed(t, dir, older, "2026-09-28T12:00:00Z", Item{Text: "late", Status: Active})
	if again := Adopt(dir, mcp.Binding{Place: here}); again == nil || again.SessionID != newer {
		t.Errorf("a place with a checklist took another over: %+v", again)
	}
	if _, err := os.Stat(filepath.Join(dir, older+".json")); err != nil {
		t.Errorf("a file the place did not take over went: %v", err)
	}

	// A place with nothing filed under its conversations has no checklist.
	if none := Adopt(dir, mcp.Binding{Place: mcp.Place{ConfigDir: config, Dir: "/srv/proj/empty"}}); none != nil {
		t.Errorf("an empty place took over %+v", none)
	}
}

// A named session takes over only the checklist filed under its own
// conversation: the one filed under another conversation of the place is
// another session's as likely as its own.
func TestANamedSessionTakesOverOnlyWhatItsConversationFiled(t *testing.T) {
	dir, config := t.TempDir(), t.TempDir()
	here := mcp.Place{ConfigDir: config, Dir: "/srv/proj/lab"}
	const mine, theirs = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	transcriptOf(t, here, mine)
	transcriptOf(t, here, theirs)
	filed(t, dir, mine, "2026-09-28T09:00:00Z", Item{Text: "mine", Status: Active})
	filed(t, dir, theirs, "2026-09-28T10:00:00Z", Item{Text: "theirs", Status: Active})

	if got := Adopt(dir, mcp.Binding{Place: here, Name: "lab-review", SessionID: sid}); got != nil {
		t.Errorf("a session with nothing filed under its conversation took over %+v", got)
	}
	got := Adopt(dir, mcp.Binding{Place: here, Name: "lab", SessionID: mine})
	if got == nil || got.Items[0].Text != "mine" || got.Name != "lab" || Read(dir, here, "lab") == nil {
		t.Fatalf("the session took over %+v", got)
	}
	for id, left := range map[string]bool{mine: false, theirs: true} {
		if _, err := os.Stat(filepath.Join(dir, id+".json")); (err == nil) != left {
			t.Errorf("%s: left %v, meant %v", id, err == nil, left)
		}
	}
}

func TestSweepTakesOnlyWhatIsOld(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for name, age := range map[string]time.Duration{
		"old.json":       MaxAge + time.Hour,
		"fresh.json":     time.Hour,
		".checklist-123": MaxAge + time.Hour,
		"old-other.txt":  MaxAge + time.Hour,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if gone := Sweep(dir, now); gone != 2 {
		t.Errorf("%d files swept, meant the old checklist and the unfinished write", gone)
	}
	for name, left := range map[string]bool{"old.json": false, ".checklist-123": false, "fresh.json": true, "old-other.txt": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != left {
			t.Errorf("%s: left %v, meant %v", name, err == nil, left)
		}
	}
	if Sweep(filepath.Join(dir, "none"), now) != 0 {
		t.Error("a directory that is not there swept something")
	}
}

const (
	thread      = "019a1f00-0000-7000-8000-00000000abcd"
	otherThread = "019a1f00-0000-7000-8000-00000000ef01"
)

// threadOf is a thread of codex as the server finds it at a call: the home of
// its codex, the directory codex started the server in, the codex holding it.
func threadOf(id, home, dir string, pid int) mcp.Binding {
	return mcp.Binding{Place: mcp.Place{ConfigDir: home, Dir: dir}, Name: "codex-" + id[len(id)-8:],
		SessionID: id, PID: pid, Codex: true}
}

// A thread of codex keeps the checklist of its thread, whatever its place is
// called by: a step sent again keeps its time when the server of the thread
// names the home and the directory by other paths, and another thread of the
// same directory keeps a checklist of its own. A session of the place reads
// neither.
func TestACodexThreadKeepsTheChecklistOfItsThread(t *testing.T) {
	dir := t.TempDir()
	if _, err := Keep(dir, threadOf(thread, "/srv/codex", "/srv/proj/lab", 800),
		[]Item{{Text: "read the code", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	moved := threadOf(thread, "/srv/real/codex", "/srv/real/proj/lab", 801)
	got, err := Keep(dir, moved, []Item{{Text: "read the code", Status: Active}, {Text: "write the tests", Status: Pending}},
		"", t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.Items[0].Since != t0.Format(Stamp) || got.SessionID != thread || got.PID != 801 || got.Name != "codex-0000abcd" ||
		got.ConfigDir != "/srv/real/codex" || got.Dir != "/srv/real/proj/lab" {
		t.Errorf("the checklist of the thread is %+v", got)
	}
	if on := ReadThread(dir, thread); on == nil || len(on.Items) != 2 {
		t.Errorf("the thread reads %+v", on)
	}
	if on := Adopt(dir, threadOf(thread, "/srv/codex", "/srv/proj/lab", 800)); on == nil || len(on.Items) != 2 {
		t.Errorf("the thread at its next call reads %+v", on)
	}

	if on := Adopt(dir, threadOf(otherThread, "/srv/codex", "/srv/proj/lab", 800)); on != nil {
		t.Errorf("another thread of the directory found the checklist of this one: %+v", on)
	}
	for _, name := range []string{"", "codex-0000abcd"} {
		if on := Read(dir, mcp.Place{ConfigDir: "/srv/codex", Dir: "/srv/proj/lab"}, name); on != nil {
			t.Errorf("a session of the place named %q reads the checklist of the thread: %+v", name, on)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != ThreadFile(thread) {
		t.Errorf("one thread keeps %v", entries)
	}
	if _, err := Keep(dir, moved, []Item{}, "", t0); err != nil || ReadThread(dir, thread) != nil {
		t.Errorf("an empty list leaves the checklist of the thread: %v", err)
	}
}

// The file of a thread is named by the thread, which the collector reads it
// by, so the name is pinned here; what is no id of a thread has no file.
func TestTheFileOfAThreadIsNamedByTheThread(t *testing.T) {
	if got := ThreadFile(thread); got != "codex-019a1f00-0000-7000-8000-00000000abcd.json" {
		t.Errorf("the checklist of thread %s is named %q", thread, got)
	}
	for _, bad := range []string{"", "../" + thread, "codex-0000abcd", thread + "/x"} {
		if got := ThreadFile(bad); got != "" {
			t.Errorf("%q is taken for a thread: %q", bad, got)
		}
	}
	dir := t.TempDir()
	b := threadOf(thread, "/srv/codex", "/srv/proj/lab", 800)
	b.SessionID = "5a0c7d1e"
	if _, err := Keep(dir, b, []Item{{Text: "x", Status: Active}}, "", t0); err == nil {
		t.Error("a thread that is no id of one kept a checklist")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("something was written for it: %v", entries)
	}
}

// A file under the name of a thread is the thread's only while it names that
// thread; and a thread takes over no checklist of its place, even one its id
// was written into.
func TestAThreadReadsOnlyItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	body, _ := json.Marshal(Checklist{ConfigDir: "/srv/codex", Dir: "/srv/proj/lab", SessionID: otherThread,
		At: t0.Format(Stamp), Items: []Item{{Text: "x", Status: Active}}})
	if err := os.WriteFile(filepath.Join(dir, ThreadFile(thread)), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if on := ReadThread(dir, thread); on != nil {
		t.Errorf("the thread read the checklist of another: %+v", on)
	}

	placed := mcp.Place{ConfigDir: "/srv/codex", Dir: "/srv/proj/lab"}
	if _, err := Keep(dir, mcp.Binding{Place: placed, SessionID: otherThread, PID: 7},
		[]Item{{Text: "y", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	if on := Adopt(dir, threadOf(otherThread, "/srv/codex", "/srv/proj/lab", 800)); on != nil {
		t.Errorf("the thread took over the checklist of its place: %+v", on)
	}
	if Read(dir, placed, "") == nil {
		t.Error("the checklist of the place is gone")
	}
}

// gitIn runs git in dir for a test, as a person of its own and with nothing
// of the machine's configuration.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org"},
		args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// checkout is a repository with one commit and a worktree of it made by git
// itself, under a fresh directory with its links resolved, as git writes the
// paths into the worktree.
func checkout(t *testing.T) (main, worktree string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, worktree = filepath.Join(root, "lab"), filepath.Join(root, "lab-fix")
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, main, "init", "--quiet")
	gitIn(t, main, "commit", "--quiet", "--allow-empty", "-m", "first")
	gitIn(t, main, "worktree", "add", "--quiet", "-b", "fix", worktree)
	return main, worktree
}

// The checklist of a session is kept by its repository, under the key of its
// role: the session that sent it in the main checkout reads it in a worktree
// of it and goes on with it there, the times of its steps kept, and the main
// checkout reads what the worktree sent. A session of another name reads none
// in either; a session without a name keeps the one of the repository. A
// directory no checkout holds is a repository of its own.
func TestTheChecklistIsKeptByTheRepository(t *testing.T) {
	main, worktree := checkout(t)
	dir := t.TempDir()
	at := func(d string) mcp.Place { return mcp.Place{ConfigDir: "/srv/claude", Dir: d} }
	in := func(d, name, id string, pid int) mcp.Binding {
		return mcp.Binding{Place: at(d), Name: name, SessionID: id, PID: pid}
	}
	const restarted = "6b1d8e2f-3c4a-4b5c-9d7e-8f9a0b1c2d3e"

	key := sessionfile.Name("/srv/claude", filepath.Join(main, ".git"), "lab")
	if File(at(main), "lab") != key || File(at(worktree), "lab") != key || File(at(main), "lab") != role.File(at(main), "lab") {
		t.Errorf("the checklist of lab is %q in the checkout and %q in the worktree, meant %q, the key of its role",
			File(at(main), "lab"), File(at(worktree), "lab"), key)
	}

	if _, err := Keep(dir, in(main, "lab", sid, 4242), []Item{{Text: "read the code", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	on := Adopt(dir, in(worktree, "lab", restarted, 5151))
	if on == nil || on.SessionID != sid || on.Repo != filepath.Join(main, ".git") || on.Dir != main {
		t.Fatalf("the session in the worktree found %+v", on)
	}
	if _, err := Keep(dir, in(worktree, "lab", restarted, 5151), []Item{{Text: "read the code", Status: Active},
		{Text: "write the tests", Status: Pending}}, "", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(main), "lab"); on == nil || on.SessionID != restarted || on.Dir != worktree ||
		len(on.Items) != 2 || on.Items[0].Since != t0.Format(Stamp) {
		t.Errorf("the checkout reads what the worktree sent as %+v", on)
	}

	for _, d := range []string{main, worktree} {
		if on := Read(dir, at(d), "lab-review"); on != nil {
			t.Errorf("another session in %s read the checklist of lab: %+v", d, on)
		}
	}
	if on := Adopt(dir, in(worktree, "lab-review", "7c2e9f3a-4d5b-4c6d-8e7f-9a0b1c2d3e4f", 6262)); on != nil {
		t.Errorf("another session in the worktree took over %+v", on)
	}

	if _, err := Keep(dir, in(worktree, "", restarted, 5151), []Item{{Text: "nameless", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(main), ""); on == nil || on.Items[0].Text != "nameless" {
		t.Errorf("a session without a name in the checkout reads %+v", on)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("two sessions of one repository keep %v", entries)
	}

	plain, other := t.TempDir(), t.TempDir()
	if File(at(plain), "lab") != sessionfile.Name("/srv/claude", plain, "lab") {
		t.Errorf("a directory no checkout holds keeps the checklist as %q", File(at(plain), "lab"))
	}
	if _, err := Keep(dir, in(plain, "lab", sid, 4242), []Item{{Text: "plain", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(plain), "lab"); on == nil || on.Repo != plain || on.Items[0].Text != "plain" {
		t.Errorf("the directory no checkout holds reads %+v", on)
	}
	if on := Read(dir, at(other), "lab"); on != nil {
		t.Errorf("another directory read the checklist of a plain one: %+v", on)
	}
}

// byDir writes a checklist the way a server keying checklists by the
// directory does: under the account, the directory and the name, with no
// repository in it.
func byDir(t *testing.T, dir string, b mcp.Binding, items ...Item) string {
	t.Helper()
	path := filepath.Join(dir, Keys(b.Place, b.Name)[1].File)
	body, _ := json.Marshal(map[string]any{"configDir": b.Place.ConfigDir, "dir": b.Place.Dir, "name": b.Name,
		"sessionId": b.SessionID, "pid": b.PID, "at": t0.Format(Stamp), "items": items})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A checklist kept by the directory — the file the server a live session was
// started with writes until the session starts again — is the session's
// while it keeps none under its repository, and only from that directory. The
// session's next write lands under the repository, with the times of its
// steps, and the file by the directory goes; the server's first read takes it
// over the same way; a cleared checklist leaves neither, so the old one does
// not come back. A checklist under the repository is read before one by the
// directory.
func TestAChecklistKeptByTheDirectoryIsReadUntilTheSessionWritesAgain(t *testing.T) {
	main, worktree := checkout(t)
	dir := t.TempDir()
	at := func(d string) mcp.Place { return mcp.Place{ConfigDir: "/srv/claude", Dir: d} }
	session := mcp.Binding{Place: at(worktree), Name: "lab", SessionID: sid, PID: 4242}
	gone := func(path string) bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) }

	old := byDir(t, dir, session, Item{Text: "read the code", Status: Active, Since: "2026-09-28T09:00:00Z"})
	if old == filepath.Join(dir, File(session.Place, "lab")) {
		t.Fatal("the file by the directory is the file under the repository: the test checks nothing")
	}
	if on := Read(dir, at(worktree), "lab"); on == nil || on.Items[0].Text != "read the code" || on.Repo != "" {
		t.Fatalf("the checklist kept by the directory reads %+v", on)
	}
	if on := Read(dir, at(main), "lab"); on != nil {
		t.Errorf("the checkout read the checklist the worktree keeps by its directory: %+v", on)
	}

	got, err := Keep(dir, session, []Item{{Text: "read the code", Status: Active}, {Text: "write the tests", Status: Pending}},
		"", t0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Items[0].Since != "2026-09-28T09:00:00Z" || got.Repo != filepath.Join(main, ".git") {
		t.Errorf("the write after the file by the directory is %+v", got)
	}
	if !gone(old) {
		t.Error("the file by the directory stayed after the session wrote under its repository")
	}
	if on := Read(dir, at(main), "lab"); on == nil || len(on.Items) != 2 {
		t.Errorf("the checkout does not read what the session wrote: %+v", on)
	}

	byDir(t, dir, session, Item{Text: "an older list", Status: Active})
	if on := Read(dir, at(worktree), "lab"); on == nil || len(on.Items) != 2 {
		t.Errorf("the file by the directory was read before the one under the repository: %+v", on)
	}

	review := mcp.Binding{Place: at(worktree), Name: "lab-review", SessionID: sid, PID: 4343}
	reviewOld := byDir(t, dir, review, Item{Text: "review", Status: Active})
	if on := Adopt(dir, review); on == nil || on.Items[0].Text != "review" || on.Repo != filepath.Join(main, ".git") {
		t.Fatalf("the server took over %+v", on)
	}
	if !gone(reviewOld) || Read(dir, at(main), "lab-review") == nil {
		t.Error("the checklist taken over is not under the repository alone")
	}

	if _, err := Keep(dir, session, nil, "", t0); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(worktree), "lab"); on != nil {
		t.Errorf("a cleared checklist came back from the file by the directory: %+v", on)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != File(review.Place, "lab-review") {
		t.Errorf("the checklists left %v", entries)
	}

	plain := mcp.Binding{Place: at(t.TempDir()), Name: "lab", SessionID: sid, PID: 4242}
	path := byDir(t, dir, plain, Item{Text: "plain", Status: Active})
	if on := Adopt(dir, plain); on == nil || on.Repo != plain.Place.Dir {
		t.Errorf("a directory no checkout holds took over %+v", on)
	}
	if on := Read(dir, plain.Place, "lab"); gone(path) || on == nil || on.Repo != plain.Place.Dir {
		t.Errorf("the one file of a directory no checkout holds is %+v", on)
	}
}

// A renamed session takes its checklist along under the new name, from under
// its repository and from a file kept by its directory alike; the old name
// keeps none, and a name with no checklist moves nothing.
func TestARenamedSessionFindsItsChecklistUnderTheNewName(t *testing.T) {
	main, worktree := checkout(t)
	dir := t.TempDir()
	at := func(d string) mcp.Place { return mcp.Place{ConfigDir: "/srv/claude", Dir: d} }
	gone := func(path string) bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) }

	lab := mcp.Binding{Place: at(worktree), Name: "lab", SessionID: sid, PID: 4242}
	if _, err := Keep(dir, lab, []Item{{Text: "read the code", Status: Active}}, "", t0); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, File(lab.Place, "lab"))
	if err := Move(dir, at(worktree), "lab", "lab-pilot"); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(main), "lab-pilot"); on == nil || on.Name != "lab-pilot" || on.Items[0].Text != "read the code" {
		t.Errorf("the renamed session reads %+v", on)
	}
	if Read(dir, at(worktree), "lab") != nil || !gone(old) {
		t.Error("the old name kept the checklist")
	}

	review := mcp.Binding{Place: at(worktree), Name: "review", SessionID: sid, PID: 4343}
	reviewOld := byDir(t, dir, review, Item{Text: "review", Status: Active})
	if err := Move(dir, at(worktree), "review", "review-2"); err != nil {
		t.Fatal(err)
	}
	if on := Read(dir, at(main), "review-2"); on == nil || on.Repo != filepath.Join(main, ".git") || on.Items[0].Text != "review" {
		t.Errorf("the checklist kept by the directory moved as %+v", on)
	}
	if !gone(reviewOld) {
		t.Error("the file by the directory stayed after the move")
	}

	before, _ := os.ReadDir(dir)
	if err := Move(dir, at(worktree), "nobody", "somebody"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadDir(dir); len(after) != len(before) || Read(dir, at(worktree), "somebody") != nil {
		t.Errorf("a name with no checklist moved something: %v", after)
	}
}

// A Codex thread reset replaces its thread id while keeping the same task
// checklist: MoveThread rewrites the file under the new thread id and drops
// the old one, and is a no-op when no checklist exists.
func TestMoveThreadMovesCodexChecklist(t *testing.T) {
	dir := t.TempDir()
	const oldID = "0199c3a2-7f10-7b2e-9c41-6e1d5afc0001"
	const newID = "0199c3a2-7f10-7b2e-9c41-6e1d5afc0002"
	gone := func(path string) bool { _, err := os.Stat(path); return errors.Is(err, os.ErrNotExist) }

	if _, err := Keep(dir, threadOf(oldID, "/srv/codex", "/srv/proj/lab", 801), []Item{
		{Text: "write handoff", Status: Done},
		{Text: "verify reset", Status: Active},
	}, "resetting context", t0); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(dir, ThreadFile(oldID))
	if err := MoveThread(dir, oldID, newID); err != nil {
		t.Fatal(err)
	}
	got := ReadThread(dir, newID)
	if got == nil || got.SessionID != newID || len(got.Items) != 2 ||
		got.Items[0].Text != "write handoff" || got.Items[0].Status != Done ||
		got.Items[1].Text != "verify reset" || got.Items[1].Status != Active ||
		got.Note != "resetting context" {
		t.Fatalf("moved checklist = %+v", got)
	}
	if ReadThread(dir, oldID) != nil || !gone(oldPath) {
		t.Error("old thread checklist file was not removed")
	}

	// Moving a thread with no checklist creates nothing.
	if err := MoveThread(dir, "0199c3a2-7f10-7b2e-9c41-6e1d5afc9999", "0199c3a2-7f10-7b2e-9c41-6e1d5afc8888"); err != nil {
		t.Fatal(err)
	}
	if ReadThread(dir, "0199c3a2-7f10-7b2e-9c41-6e1d5afc8888") != nil {
		t.Error("MoveThread created a checklist where none existed")
	}
}

func TestCopyAndRemoveAcrossAgentKeys(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	claudeB := mcp.Binding{Place: mcp.Place{ConfigDir: "/srv/claude", Dir: work}, Name: "shop", SessionID: sid, PID: 100}
	codexB := mcp.Binding{Place: mcp.Place{ConfigDir: "/srv/codex", Dir: work}, Name: "codex-0000abcd", SessionID: "22222222-2222-4222-8222-222222222222", Codex: true}
	agyB := mcp.Binding{Place: mcp.Place{ConfigDir: "/srv/agy", Dir: work}, Name: "shop", SessionID: "33333333-3333-4333-8333-333333333333", Agy: true}

	src, err := Keep(dir, claudeB, []Item{{Text: "Ship convert", Status: Active}}, "nearly there", t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Copy(dir, src, codexB); err != nil {
		t.Fatal(err)
	}
	gotCodex := ReadThread(dir, codexB.SessionID)
	if gotCodex == nil || len(gotCodex.Items) != 1 || gotCodex.Items[0].Since != src.Items[0].Since || gotCodex.Note != "nearly there" || gotCodex.ConfigDir != "/srv/codex" {
		t.Fatalf("codex copy mismatch: %+v", gotCodex)
	}
	if err := Remove(dir, claudeB); err != nil {
		t.Fatal(err)
	}
	if Read(dir, claudeB.Place, claudeB.Name) != nil {
		t.Error("old claude checklist still exists after Remove")
	}

	if _, err := Copy(dir, gotCodex, agyB); err != nil {
		t.Fatal(err)
	}
	gotAgy := Read(dir, agyB.Place, agyB.Name)
	if gotAgy == nil || len(gotAgy.Items) != 1 || gotAgy.Items[0].Text != "Ship convert" || gotAgy.Items[0].Since != src.Items[0].Since || gotAgy.ConfigDir != "/srv/agy" {
		t.Fatalf("agy copy mismatch: %+v", gotAgy)
	}
	if err := Remove(dir, codexB); err != nil {
		t.Fatal(err)
	}
	if ReadThread(dir, codexB.SessionID) != nil {
		t.Error("old codex thread checklist still exists after Remove")
	}
}
