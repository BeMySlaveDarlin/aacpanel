package checklist

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"aacpanel/internal/mcp"
)

func fixed(id string, pid int) mcp.Bind {
	return func() (mcp.Binding, error) { return named("lab", id, pid), nil }
}

func clock() time.Time { return t0 }

// callChecklist calls the tool the way the server does, with the arguments as
// the model sends them.
func callChecklist(t *testing.T, tool mcp.Tool, bind mcp.Bind, args any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Call(context.Background(), bind, raw)
}

// hello is the handshake of a server with the checklist tool alone, and returns
// its word to the session.
func hello(t *testing.T, dir string, bind mcp.Bind) string {
	t.Helper()
	srv := &mcp.Server{Tools: []mcp.Tool{Tool(dir, clock)}, Bind: bind}
	var out strings.Builder
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n"
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out.String()), &reply); err != nil {
		t.Fatalf("the server answered %q: %v", out.String(), err)
	}
	return reply.Result.Instructions
}

// The tool as the server lists it: the checklist with its schema, allowed,
// since a list of steps that asked the person before every update would not
// be kept.
func TestTheChecklistToolIsListedWithItsSchema(t *testing.T) {
	tool := Tool(t.TempDir(), clock)
	if tool.Name != "checklist" || tool.Title != "Checklist" || tool.Description != Description ||
		tool.Instructions != Instructions || !tool.Allowed {
		t.Errorf("the tool is %+v", tool)
	}
	// Items are not required: a call without them reads the checklist.
	var schema map[string]any
	raw, _ := json.Marshal(tool.InputSchema)
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	if schema["type"] != "object" || schema["required"] != nil {
		t.Errorf("the input schema is %v", schema)
	}
	item := schema["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any)
	status := item["properties"].(map[string]any)["status"].(map[string]any)
	if !reflect.DeepEqual(status["enum"], []any{"pending", "active", "done", "dropped"}) ||
		!reflect.DeepEqual(item["required"], []any{"text", "status"}) {
		t.Errorf("a step is described as %v", item)
	}
}

// A call keeps the checklist of the session of the claude, with the
// conversation found on every call: the same process moves to another
// conversation on /clear, and the checklist it sends next says so.
func TestACallKeepsTheChecklistOfTheSessionWithTheConversationAskedOnEveryCall(t *testing.T) {
	dir := t.TempDir()
	conversations := []string{sid, "6b1d8e2f-3c4a-4b5c-9d7e-8f9a0b1c2d3e"}
	calls := 0
	bind := func() (mcp.Binding, error) {
		calls++
		return named("lab", conversations[min(calls, 2)-1], 4242), nil
	}
	tool := Tool(dir, clock)

	said, failed := callChecklist(t, tool, bind, map[string]any{
		"items": []any{
			map[string]any{"text": "read the code", "status": "done"},
			map[string]any{"text": "write the tests", "status": "active"},
			map[string]any{"text": "mutate", "status": "pending"},
		},
		"note": "waits on nothing",
	})
	if failed || said != "The checklist is kept: 1 of 3 steps finished." {
		t.Errorf("the call answered %q", said)
	}
	got := Read(dir, lab, "lab")
	if got == nil || got.PID != 4242 || got.SessionID != sid || got.Note != "waits on nothing" || len(got.Items) != 3 ||
		got.Items[1] != (Item{Text: "write the tests", Status: Active, Since: t0.Format(Stamp)}) {
		t.Fatalf("the file holds %+v", got)
	}

	callChecklist(t, tool, bind, map[string]any{"items": []any{map[string]any{"text": "start over", "status": "active"}}})
	if next := Read(dir, lab, "lab"); next == nil || next.Items[0].Text != "start over" || next.SessionID != conversations[1] {
		t.Errorf("the checklist after /clear is %+v", next)
	}
}

// standingChecklist is a checklist the session lab left before it restarted.
func standingChecklist(t *testing.T, dir string, items ...Item) {
	t.Helper()
	if _, err := Keep(dir, named("lab", "6b1d8e2f-3c4a-4b5c-9d7e-8f9a0b1c2d3e", 999), items, "waits on CI", t0); err != nil {
		t.Fatal(err)
	}
}

// A session started again under a name that has a checklist learns of it
// with the handshake: how far it got, the step it stands at, and how to read
// the rest or clear it. The step is quoted short and the whole word stays
// bounded, since it stands in the system prompt of the whole session.
func TestTheHandshakeTellsARestartedSessionOfItsChecklist(t *testing.T) {
	dir := t.TempDir()
	standingChecklist(t, dir, Item{Text: "read the code", Status: Done}, Item{Text: "the old idea", Status: Dropped},
		Item{Text: "write the tests", Status: Active}, Item{Text: "mutate", Status: Pending})
	said := hello(t, dir, fixed(sid, 1))
	if !strings.HasPrefix(said, Instructions+" This session already has a checklist") {
		t.Errorf("the checklist does not follow the line of the tool: %q", said)
	}
	for _, want := range []string{"2 of 4 steps finished", "the current step: “write the tests”",
		"without items", "clear it with an empty list", t0.Format(Stamp)} {
		if !strings.Contains(said, want) {
			t.Errorf("the instructions do not say %q: %q", want, said)
		}
	}

	next := t.TempDir()
	standingChecklist(t, next, Item{Text: "read the code", Status: Done}, Item{Text: "mutate", Status: Pending})
	if said := hello(t, next, fixed(sid, 1)); !strings.Contains(said, "the next step: “mutate”") {
		t.Errorf("a checklist with no step at work: %q", said)
	}

	over := t.TempDir()
	standingChecklist(t, over, Item{Text: "read the code", Status: Done})
	if said := hello(t, over, fixed(sid, 1)); !strings.Contains(said, "1 of 1 steps finished, nothing left to do") {
		t.Errorf("a finished checklist: %q", said)
	}

	long := t.TempDir()
	step := strings.Repeat("é", MaxText)
	standingChecklist(t, long, Item{Text: step, Status: Active})
	said = hello(t, long, fixed(sid, 1))
	if strings.Contains(said, step) || !strings.Contains(said, strings.Repeat("é", standingStep-1)+"…") {
		t.Errorf("the step at its longest is quoted whole: %q", said)
	}
	if extra := utf8.RuneCountInString(said) - utf8.RuneCountInString(Instructions); extra > 500 {
		t.Errorf("the checklist adds %d characters to the instructions", extra)
	}
}

// A session with no checklist — another session of the directory keeping one
// beside it — or one whose place is not known at the handshake, is told what
// the tool is for and nothing more, and a call reads no checklist.
func TestTheHandshakeOfASessionWithoutAChecklistSaysNothingOfOne(t *testing.T) {
	if said := hello(t, t.TempDir(), fixed(sid, 1)); said != Instructions {
		t.Errorf("an empty place: %q", said)
	}
	dir := t.TempDir()
	standingChecklist(t, dir, Item{Text: "one", Status: Active})
	other := func() (mcp.Binding, error) { return named("lab-review", sid, 1), nil }
	if said := hello(t, dir, other); said != Instructions {
		t.Errorf("another session of the directory: %q", said)
	}
	if said, _ := callChecklist(t, Tool(dir, clock), other, map[string]any{}); said != "This session has no checklist." {
		t.Errorf("another session of the directory read %q", said)
	}
	unknown := func() (mcp.Binding, error) { return mcp.Binding{}, errors.New("no file of the session yet") }
	if said := hello(t, dir, unknown); said != Instructions {
		t.Errorf("a place not known: %q", said)
	}
}

// A call without items writes nothing and reads the checklist whole, so a
// session that goes on with a checklist it did not send can send it back with
// its changes. A session without a checklist says so.
func TestACallWithoutItemsReadsTheChecklist(t *testing.T) {
	dir := t.TempDir()
	tool := Tool(dir, clock)
	if said, failed := callChecklist(t, tool, fixed(sid, 1), map[string]any{}); failed || said != "This session has no checklist." {
		t.Errorf("a session without a checklist read %q", said)
	}
	if said, failed := tool.Call(context.Background(), fixed(sid, 1), nil); failed || said != "This session has no checklist." {
		t.Errorf("a call without arguments read %q", said)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("reading wrote %v", entries)
	}

	standingChecklist(t, dir, Item{Text: "read the code", Status: Done}, Item{Text: "write the tests", Status: Active})
	before := Read(dir, lab, "lab")
	said, failed := callChecklist(t, tool, fixed(sid, 1), map[string]any{"note": "ignored"})
	want := "The checklist, last sent 2026-09-28T10:00:00Z: 1 of 2 steps finished.\n" +
		"1. [done] read the code\n2. [active] write the tests\nNote: waits on CI"
	if failed || said != want {
		t.Errorf("the checklist read as %q", said)
	}
	if after := Read(dir, lab, "lab"); !reflect.DeepEqual(after, before) {
		t.Errorf("reading the checklist changed it: %+v", after)
	}
}

// The first call of a session without a name takes over a checklist filed
// under a conversation of its place, and a step sent again keeps the time it
// had there.
func TestACallTakesOverAChecklistFiledUnderAConversationOfThePlace(t *testing.T) {
	dir, config := t.TempDir(), t.TempDir()
	here := mcp.Place{ConfigDir: config, Dir: "/srv/proj/lab"}
	const before = "11111111-1111-4111-8111-111111111111"
	transcriptOf(t, here, before)
	filed(t, dir, before, "2026-09-28T09:00:00Z", Item{Text: "read the code", Status: Active, Since: "2026-09-28T08:00:00Z"})

	said := hello(t, dir, func() (mcp.Binding, error) { return mcp.Binding{Place: here, PID: 1}, nil })
	if !strings.Contains(said, "the current step: “read the code”") {
		t.Errorf("the handshake did not take the filed checklist over: %q", said)
	}
	bind := func() (mcp.Binding, error) { return mcp.Binding{Place: here, SessionID: sid, PID: 1}, nil }
	callChecklist(t, Tool(dir, clock), bind, map[string]any{"items": []any{map[string]any{"text": "read the code", "status": "active"}}})
	if got := Read(dir, here, ""); got == nil || got.Items[0].Since != "2026-09-28T08:00:00Z" || got.SessionID != sid {
		t.Errorf("the checklist went on as %+v", got)
	}
}

// What the model got wrong, or what the host could not do, is the tool's own
// error: the model reads it and sends the checklist again. Nothing is written.
func TestWhatTheCallGotWrongComesBackAsTheToolsError(t *testing.T) {
	lost := func() (mcp.Binding, error) {
		return mcp.Binding{}, errors.New("where claude process 9 works is not known")
	}
	for name, c := range map[string]struct {
		args any
		bind mcp.Bind
		says string
	}{
		"an unknown status": {map[string]any{"items": []any{map[string]any{"text": "x", "status": "in_progress"}}},
			fixed(sid, 1), `"in_progress"`},
		"items of another shape":    {map[string]any{"items": "read, test"}, fixed(sid, 1), "not the checklist's"},
		"a place not found":         {map[string]any{"items": []any{}}, lost, "not kept: where claude process 9"},
		"a place not found to read": {map[string]any{}, lost, "not read: where claude process 9"},
		"a place that is not one": {map[string]any{"items": []any{map[string]any{"text": "x", "status": "active"}}},
			func() (mcp.Binding, error) {
				return mcp.Binding{Place: mcp.Place{ConfigDir: "/srv/claude", Dir: "lab"}}, nil
			}, "place of the session is not known"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			said, failed := callChecklist(t, Tool(dir, clock), c.bind, c.args)
			if !failed || !strings.Contains(said, c.says) {
				t.Errorf("answered %q (error %v), meant a tool error saying %q", said, failed, c.says)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("a refused checklist was written: %v", entries)
			}
		})
	}
}

func TestAnEmptyListClearsTheChecklistThroughTheTool(t *testing.T) {
	dir := t.TempDir()
	tool := Tool(dir, clock)
	callChecklist(t, tool, fixed(sid, 1), map[string]any{"items": []any{map[string]any{"text": "one", "status": "active"}}})
	said, failed := callChecklist(t, tool, fixed(sid, 1), map[string]any{"items": []any{}})
	if failed || said != "The checklist is cleared." || Read(dir, lab, "lab") != nil {
		t.Errorf("clearing answered %q and left %+v", said, Read(dir, lab, "lab"))
	}
}

func TestUnreadPersonEditRefusesWritesAndClearsOnRead(t *testing.T) {
	dir := t.TempDir()
	b := named("lab", sid, 42)
	tool := Tool(dir, func() time.Time { return t0.Add(time.Minute) })

	if _, err := Keep(dir, b, []Item{
		{Text: "first", Status: Active},
		{Text: "second", Status: Pending},
	}, "agent note", t0); err != nil {
		t.Fatal(err)
	}
	editedAt := t0.Add(2 * time.Minute)
	if _, err := Edit(dir, b, Change{Op: OpAdd, Text: "person step"}, editedAt); err != nil {
		t.Fatal(err)
	}

	// Empty list write is also refused and clears the unread flag.
	said, failed := callChecklist(t, tool, fixed(sid, 42), map[string]any{"items": []any{}})
	if !failed || !strings.Contains(said, "the person changed it") || !strings.Contains(said, "person step") {
		t.Fatalf("empty write after person edit: failed=%v said=%q", failed, said)
	}
	got := Read(dir, lab, "lab")
	if got == nil || got.Edited != "" || got.At != t0.Format(Stamp) || len(got.Items) != 3 {
		t.Fatalf("after refusal file holds %+v", got)
	}

	// Second write is accepted now that edited was cleared.
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{
		"items": []any{map[string]any{"text": "person step", "status": "done"}},
	})
	if failed || said != "The checklist is kept: 1 of 1 steps finished." {
		t.Fatalf("second write failed=%v said=%q", failed, said)
	}

	// Read without items also reports and clears Edited.
	if _, err := Edit(dir, b, Change{Op: OpAdd, Text: "read me"}, editedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{})
	if failed || !strings.HasPrefix(said, "The person changed the checklist") || !strings.Contains(said, "read me") {
		t.Fatalf("read after person edit: failed=%v said=%q", failed, said)
	}
	if after := Read(dir, lab, "lab"); after == nil || after.Edited != "" {
		t.Fatalf("edited flag not cleared on read: %+v", after)
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{})
	if failed || strings.HasPrefix(said, "The person changed the checklist") {
		t.Fatalf("second read still reported change: %q", said)
	}
}

func TestClearedChecklistRefusesWriteAndClearsOnRead(t *testing.T) {
	dir := t.TempDir()
	b := named("lab", sid, 42)
	tool := Tool(dir, func() time.Time { return t0.Add(time.Minute) })
	seed := []Item{{Text: "first", Status: Active}}

	// 1. Clear -> agent write refused and tombstone removed -> retry accepted.
	if _, err := Keep(dir, b, seed, "note", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := Edit(dir, b, Change{Op: OpKeep, From: seed, Items: []Item{}}, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	said, failed := callChecklist(t, tool, fixed(sid, 42), map[string]any{
		"items": []any{map[string]any{"text": "first", "status": "active"}},
	})
	const wantWrite = "The checklist was not kept: the person cleared it since your last update. Send again only what is still to do."
	if !failed || said != wantWrite {
		t.Fatalf("write after clear: failed=%v said=%q", failed, said)
	}
	if Read(dir, lab, "lab") != nil {
		t.Fatalf("tombstone was not removed after write refusal")
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{
		"items": []any{map[string]any{"text": "still needed", "status": "pending"}},
	})
	if failed || said != "The checklist is kept: 0 of 1 steps finished." {
		t.Fatalf("retry write failed=%v said=%q", failed, said)
	}

	// 2. Clear -> agent read without items reports clear and removes tombstone -> next write accepted.
	if _, err := Edit(dir, b, Change{Op: OpKeep, From: []Item{{Text: "still needed", Status: Pending}}, Items: []Item{}}, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{})
	const wantRead = "The person cleared the checklist since you last read it."
	if failed || said != wantRead {
		t.Fatalf("read after clear: failed=%v said=%q", failed, said)
	}
	if Read(dir, lab, "lab") != nil {
		t.Fatalf("tombstone was not removed after read")
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{
		"items": []any{map[string]any{"text": "new", "status": "active"}},
	})
	if failed || said != "The checklist is kept: 0 of 1 steps finished." {
		t.Fatalf("write after read of clear failed=%v said=%q", failed, said)
	}

	// 3. Clear -> person adds a step -> agent write refused showing the added step.
	if _, err := Edit(dir, b, Change{Op: OpKeep, From: []Item{{Text: "new", Status: Active}}, Items: []Item{}}, t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := Edit(dir, b, Change{Op: OpAdd, Text: "added after clear"}, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	said, failed = callChecklist(t, tool, fixed(sid, 42), map[string]any{
		"items": []any{map[string]any{"text": "old", "status": "active"}},
	})
	if !failed || !strings.Contains(said, "the person changed it") || !strings.Contains(said, "added after clear") {
		t.Fatalf("write after clear+add: failed=%v said=%q", failed, said)
	}
}
