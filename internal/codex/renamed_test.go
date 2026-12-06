package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"aacpanel/internal/codex/codextest"
	"aacpanel/internal/contours"
	"aacpanel/internal/stream"
)

// A move of the claude home a contour pairs with renames the codex home of
// the contour while its daemon runs on: the host's registry calls it office,
// the map Office. The executor started after the move takes the threads it
// held back with the settings they were held with, and the words queued for
// them still go; nothing stays under the old name.
func TestHeldThreadsAndQueuedWordsFollowTheirHomeToItsNewName(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	srv := codextest.New(t)
	l := NewLink(srv.Home, "office")
	stop := running(t, l)
	ready(t, l)
	id, err := l.Start(t.Context(), Begin{CWD: "/srv/proj", Hold: true, Name: "worker", Model: "gpt-helper",
		Sandbox: "read-only"})
	if err != nil {
		t.Fatal(err)
	}
	until(t, "the release of office", func() bool { _, err := os.Stat(stream.CodexReleasePath("office")); return err == nil })
	queued, err := json.Marshal(outbox{Queue: []Queued{{Message: Message{ID: "m1", Text: "the next task"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := write(outboxPath("office", id), queued); err != nil {
		t.Fatal(err)
	}
	stop()
	srv.Unload(id)

	ctx, cancel := context.WithCancel(context.Background())
	ls := Start(ctx, []contours.CodexHome{{Dir: srv.Home, Contour: "Office"}}, nil)
	t.Cleanup(func() { cancel(); ls.Wait() })
	until(t, "the held thread to return", func() bool { return srv.Loads(id) == 1 && srv.Subscribed(id) })
	want := params(t, srv.Calls("thread/start")[0])
	want["threadId"], want["excludeTurns"] = id, true
	if got := params(t, srv.Calls("thread/resume")[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("the thread came back with %v, %v was meant", got, want)
	}
	until(t, "the queued words to go", func() bool {
		for _, raw := range srv.Calls("turn/start") {
			if p := params(t, raw); p["threadId"] == id && p["clientUserMessageId"] == "m1" {
				return true
			}
		}
		return false
	})
	for _, path := range []string{heldDir("office"), outboxDir("office"), stream.CodexReleasePath("office")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays under the old name: %v", path, err)
		}
	}
}

// A move of the codex home makes it the home of an account, Office/office,
// and leaves a link to it in its old place. What was kept under the name of
// the listed home goes over to the account's, the records naming the home
// they now stand for; what the account's name holds already stays. A name
// that leads to two homes is left as it is.
func TestWhatIsKeptOfACodexHomeFollowsItIntoItsAccount(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := t.TempDir()
	account := filepath.Join(root, "contours", "Office", "codex", "accounts", "office")
	personal := filepath.Join(root, ".codex")
	old := filepath.Join(root, ".codex-profiles", "office")
	for _, dir := range []string{account, personal, filepath.Dir(old)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(account, old); err != nil {
		t.Fatal(err)
	}
	keep := func(path, body string) {
		t.Helper()
		if err := write(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	const a, b = "019a0000-0000-7000-8000-00000000000a", "019a0000-0000-7000-8000-00000000000b"
	record := func(home string) string {
		return `{"at":1,"contour":"Office","codexHome":"` + home + `","release":"0.162.0"}`
	}
	keep(stream.CodexReleasePath("Office"), record(old))
	keep(LimitsPath("Office"), `{"at":1,"contour":"Office","codexHome":"`+old+`","primary":{"usedPercent":40}}`)
	keep(heldPath("Office", a), `{"sandbox":"read-only"}`)
	keep(heldPath("Office", b), `{"sandbox":"read-only"}`)
	keep(heldPath("Office/office", b), `{"sandbox":"workspace-write"}`)
	keep(outboxPath("Office", a), `{"queue":[{"text":"the next task"}]}`)
	keep(filepath.Join(closingDir("Office"), a), "")
	keep(stream.CodexReleasePath("both"), record(personal))
	keep(heldPath("both", a), "")

	adoptRenamed([]contours.CodexHome{{Dir: account, Contour: "Office", Account: "office"},
		{Dir: personal, Contour: "personal"}, {Dir: personal + "/", Contour: "spare"}})

	read := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
		return string(raw)
	}
	if got := read(heldPath("Office/office", a)); got != `{"sandbox":"read-only"}` {
		t.Errorf("the mark of the held thread reads %q under the account", got)
	}
	if got := read(heldPath("Office/office", b)); got != `{"sandbox":"workspace-write"}` {
		t.Errorf("the account's own mark reads %q", got)
	}
	if got := read(outboxPath("Office/office", a)); got != `{"queue":[{"text":"the next task"}]}` {
		t.Errorf("the queued words read %q under the account", got)
	}
	read(filepath.Join(closingDir("Office/office"), a))
	for path, want := range map[string]map[string]any{
		stream.CodexReleasePath("Office/office"): {"at": 1.0, "contour": "Office", "codexHome": account, "release": "0.162.0"},
		LimitsPath("Office/office"): {"at": 1.0, "contour": "Office", "codexHome": account,
			"primary": map[string]any{"usedPercent": 40.0}},
	} {
		var got map[string]any
		if err := json.Unmarshal([]byte(read(path)), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s reads %v, %v was meant", path, got, want)
		}
	}
	for _, path := range []string{stream.CodexReleasePath("Office"), LimitsPath("Office"), heldPath("Office", a),
		heldPath("Office", b), outboxPath("Office", a), filepath.Join(closingDir("Office"), a)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays under the name of the listed home: %v", path, err)
		}
	}
	for _, path := range []string{stream.CodexReleasePath("both"), heldPath("both", a)} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s of no single home was taken: %v", path, err)
		}
	}
}

// The rollback of the codex move takes the home of account office away and
// puts the codex home of Office back in its old place. The limits and the
// release kept under Office/office name a home the host has no more, and go
// at the start of the executor the rollback restarts; what the listed home
// keeps under Office stays, and so does a thread's file under the account's
// name, the words of a person.
func TestTheRollbackOfACodexMoveLeavesNoRecordOfTheAccount(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := t.TempDir()
	account := filepath.Join(root, "contours", "Office", "codex", "accounts", "office")
	old := filepath.Join(root, ".codex-profiles", "office")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	const a = "019a0000-0000-7000-8000-00000000000a"
	kept := map[string]string{
		stream.CodexReleasePath("Office/office"): `{"at":1,"contour":"Office","codexHome":"` + account + `","release":"0.163.0"}`,
		LimitsPath("Office/office"):              `{"at":1,"contour":"Office","codexHome":"` + account + `"}`,
		stream.CodexReleasePath("Office"):        `{"at":2,"contour":"Office","codexHome":"` + old + `","release":"0.162.0"}`,
		outboxPath("Office/office", a):           `{"queue":[{"text":"the next task"}]}`,
	}
	for path, body := range kept {
		if err := write(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	adoptRenamed([]contours.CodexHome{{Dir: old, Contour: "Office"}})

	for _, path := range []string{stream.CodexReleasePath("Office/office"), LimitsPath("Office/office")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s of the account the rollback took away stays: %v", path, err)
		}
	}
	for _, path := range []string{stream.CodexReleasePath("Office"), outboxPath("Office/office", a)} {
		if raw, err := os.ReadFile(path); err != nil || string(raw) != kept[path] {
			t.Errorf("%s reads %q, %v: it was meant to stay as it was", path, raw, err)
		}
	}
}
