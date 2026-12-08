package check

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeReplacesBubbleWithWakeCard(t *testing.T) {
	bubble := map[string]any{"role": "me", "text": "Continue the loop", "pos": 140}
	shots := map[string]any{"role": "shots", "pos": 140}
	card := map[string]any{"role": "wake", "text": "Continue the loop", "pos": 140, "fixes": "me"}
	plain := map[string]any{"role": "wake", "text": "Continue the loop", "pos": 140}
	line := map[string]any{"role": "note", "text": "Continue the loop", "pos": 140, "fixes": "me"}

	cases := []struct {
		name  string
		items []map[string]any
		incom []map[string]any
		want  []string
	}{
		{"the card replaces the bubble", []map[string]any{bubble}, []map[string]any{card}, []string{"wake"}},
		{"without the marker both stay", []map[string]any{bubble}, []map[string]any{plain}, []string{"me", "wake"}},
		{"another role at the same position is left alone",
			[]map[string]any{shots, bubble}, []map[string]any{card}, []string{"shots", "wake"}},
		{"replacing does not breed a third row on a repeat",
			[]map[string]any{bubble}, []map[string]any{card, card}, []string{"wake"}},
		{"a line of claude replaces the bubble the queue drew",
			[]map[string]any{bubble}, []map[string]any{line}, []string{"note"}},
	}
	for _, c := range cases {
		got := runFeedJS(t, c.items, c.incom)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d rows, expected %d: %v", c.name, len(got), len(c.want), got)
			continue
		}
		for i, want := range c.want {
			if got[i] != want {
				t.Errorf("%s: row %d is %q, expected %q", c.name, i, got[i], want)
			}
		}
	}
}

// The answer of a local command comes as the card of the command again, under
// the place the card stands at: it takes the place of the card rather than
// standing after it. A skill drawn by the queue as a command comes back as the
// prompt it is, and takes the place of the card the same way.
func TestMergeLaysTheAnswerOnTheCardOfItsCommand(t *testing.T) {
	running := map[string]any{"role": "command", "text": "/reload-skills", "pos": 30}
	answered := map[string]any{"role": "command", "text": "/reload-skills", "pos": 30, "done": true, "out": "Reloaded"}
	skill := map[string]any{"role": "me", "text": "/ts list", "pos": 30, "fixes": "command"}
	ai := map[string]any{"role": "ai", "text": "ok", "pos": 50}

	cases := []struct {
		name  string
		items []map[string]any
		incom []map[string]any
		want  []string
	}{
		{"the answered card takes the place of the running one",
			[]map[string]any{running, ai}, []map[string]any{answered}, []string{"command", "ai"}},
		{"a skill takes the place of the card the queue drew",
			[]map[string]any{running, ai}, []map[string]any{skill}, []string{"me", "ai"}},
	}
	for _, c := range cases {
		got := runFeedJS(t, c.items, c.incom)
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: %v, expected %v", c.name, got, c.want)
		}
	}
}

// One record can give several rows of one role — the letters of several
// agents at once — and every one after the first carries its number in nth.
// Each is a row of its own: found by its place alone, the second takes the
// place of the first, and two letters read as one. A row drawn again over one
// the queue drew carries no number and still finds the first row of its role.
func TestMergeKeepsTheRowsOfOneRecordApart(t *testing.T) {
	first := map[string]any{"role": "mail", "from": "builder", "text": "the fan is fixed", "pos": 70}
	second := map[string]any{"role": "mail", "from": "tester", "text": "the checks passed", "pos": 70, "nth": 1}
	again := map[string]any{"role": "mail", "from": "tester", "text": "the checks passed, all of them", "pos": 70, "nth": 1}
	bubble := map[string]any{"role": "me", "text": "Continue the loop", "pos": 90}
	card := map[string]any{"role": "wake", "text": "Continue the loop", "pos": 90, "fixes": "me"}

	cases := []struct {
		name  string
		items []map[string]any
		incom []map[string]any
		want  []string
	}{
		{"two letters of one record arriving together both stay",
			nil, []map[string]any{first, second}, []string{"the fan is fixed", "the checks passed"}},
		{"the second letter arriving later stays beside the first",
			[]map[string]any{first}, []map[string]any{second}, []string{"the fan is fixed", "the checks passed"}},
		{"a numbered letter drawn again takes its own place, not the first one's",
			[]map[string]any{first, second}, []map[string]any{again},
			[]string{"the fan is fixed", "the checks passed, all of them"}},
		{"a row drawn again over the queue's bubble still takes its place",
			[]map[string]any{bubble}, []map[string]any{card}, []string{"Continue the loop"}},
	}
	for _, c := range cases {
		got := runMergeJS(t, c.items, c.incom, "text")
		if strings.Join(got, " | ") != strings.Join(c.want, " | ") {
			t.Errorf("%s: %q, expected %q", c.name, got, c.want)
		}
	}
	if got := runFeedJS(t, []map[string]any{bubble}, []map[string]any{card}); strings.Join(got, " ") != "wake" {
		t.Errorf("the card drawn again over the bubble left %v, not the card alone", got)
	}
}

func runFeedJS(t *testing.T, items, incoming []map[string]any) []string {
	t.Helper()
	return runMergeJS(t, items, incoming, "role")
}

// runMergeJS merges incoming into items with the feed's own merge and returns
// one field of every row, in order.
func runMergeJS(t *testing.T, items, incoming []map[string]any, field string) []string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the feed merge is run by the engine, not by reading the source")
	}
	path, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "chat", "feed.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
import { readFileSync } from "node:fs";
import { merge } from ` + jsString("file://"+path) + `;
const [items, incoming, field] = JSON.parse(readFileSync(0, "utf8"));
process.stdout.write(JSON.stringify(merge(items || [], incoming || []).map((i) => String(i[field]))));
`
	raw, err := json.Marshal([]any{items, incoming, field})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the node output did not parse: %v: %s", err, out)
	}
	return got
}

// A line that arrives inside a run of calls — a background task done, a
// warning of claude — hangs under the run's badges and does not split it; the
// same line between two messages is a row of its own. A finished task still
// marks its call done.
func TestALineInsideARunHangsUnderIt(t *testing.T) {
	bash := func(pos int, run int, use string) map[string]any {
		return map[string]any{"role": "tools", "kind": "bash", "run": run, "pos": pos,
			"calls": []map[string]any{{"name": "Bash", "pos": pos, "index": 0, "use": use}}}
	}
	notice := map[string]any{"role": "notice", "text": "Unknown command: /storage", "level": "warn", "pos": 2}
	done := map[string]any{"role": "taskdone", "use": "u1", "status": "completed", "summary": "Background command \"make\" completed", "pos": 4}
	ai := func(pos int) map[string]any { return map[string]any{"role": "ai", "text": "ok", "pos": pos} }

	cases := []struct {
		name     string
		items    []map[string]any
		incoming []map[string]any
		want     []string
	}{
		{"a line inside a run hangs under it, and the run stays one row",
			[]map[string]any{bash(1, 1, "u1"), notice, bash(3, 1, "u3"), done}, nil,
			[]string{"toolrow[bash:2 done:1]{notice,taskdone}"}},
		{"a line between two messages is a row of its own",
			[]map[string]any{ai(1), notice, ai(3)}, nil,
			[]string{"ai", "notice", "ai"}},
		{"a call arriving live after a line joins the run the line hangs under",
			[]map[string]any{bash(1, 1, "u1"), notice}, []map[string]any{bash(3, 3, "u3")},
			[]string{"toolrow[bash:2 done:0]{notice}"}},
	}
	for _, c := range cases {
		got := runRowsJS(t, c.items, c.incoming)
		if strings.Join(got, " | ") != strings.Join(c.want, " | ") {
			t.Errorf("%s: %v, expected %v", c.name, got, c.want)
		}
	}
}

// A finished task stands where the session read the news, as the terminal
// shows it: the line drawn when the news was queued gives way to the one
// drawn where it was read, however the two arrived.
func TestAFinishedTaskStandsWhereTheSessionReadIt(t *testing.T) {
	done := func(pos int) map[string]any {
		return map[string]any{"role": "taskdone", "use": "u1", "status": "completed", "summary": "Agent finished", "pos": pos}
	}
	ai := func(pos int) map[string]any { return map[string]any{"role": "ai", "text": "ok", "pos": pos} }
	cases := []struct {
		name     string
		items    []map[string]any
		incoming []map[string]any
	}{
		{"read live, after the reply", []map[string]any{ai(1), done(2), ai(3)}, []map[string]any{done(4), ai(5)}},
		{"both in one page", []map[string]any{ai(1), done(2), ai(3), done(4), ai(5)}, nil},
	}
	for _, c := range cases {
		got := runRowsJS(t, c.items, c.incoming)
		if want := "ai | ai | taskdone | ai"; strings.Join(got, " | ") != want {
			t.Errorf("%s: %v, expected %s", c.name, got, want)
		}
	}
}

func runRowsJS(t *testing.T, items, incoming []map[string]any) []string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the feed is folded by the engine, not by reading the source")
	}
	path, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "chat", "feed.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
import { readFileSync } from "node:fs";
import { merge, rows, weld } from ` + jsString("file://"+path) + `;
const [items, incoming] = JSON.parse(readFileSync(0, "utf8"));
const shape = (row) => {
    if (row.role !== "toolrow") return row.role;
    const groups = row.groups.map((g) => g.kind + ":" + g.calls.length
        + " done:" + g.calls.filter((c) => c.done).length).join("+");
    return "toolrow[" + groups + "]{" + (row.lines || []).map((l) => l.role).join(",") + "}";
};
process.stdout.write(JSON.stringify(rows(weld(merge(items, incoming || []))).map(shape)));
`
	raw, err := json.Marshal([]any{items, incoming})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the node output did not parse: %v: %s", err, out)
	}
	return got
}

// Recorded thoughts (role "mind") fold into the run's thinking group alongside
// silent blocks and tool calls, never count as tool calls on turn ends, stay
// ahead of calls from the same record, and keep distinct run ids when a record
// yields a thought, an answer and a tool call at the same offset.
func TestMindFoldsIntoThinkingRunsAndNowBar(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	feedPath, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "chat", "feed.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
import { merge, rows, runCalls, turnCalls, weld } from ` + jsString("file://"+feedPath) + `;
const at = (s) => "2026-10-10T10:00:" + String(s).padStart(2, "0") + "Z";

// Mixed run: mind + tools at same pos + silent think + mind, followed by ai and turn.
const mixed = weld([
    { role: "me", pos: 1, at: at(0), text: "go" },
    { role: "mind", pos: 10, at: at(1), text: "before bash" },
    { role: "tools", kind: "bash", run: 10, pos: 10, at: at(2), calls: [{ name: "Bash", arg: "ls", pos: 10, index: 0, at: at(2) }] },
    { role: "think", run: 12, pos: 12, at: at(3), count: 1, tokens: 80, spots: [{ seq: 0, pos: 12, at: at(3), tokens: 80, index: 0 }] },
    { role: "mind", pos: 14, at: at(4), text: "after think", cut: true },
    { role: "ai", pos: 16, at: at(5), text: "done" },
    { role: "turn", pos: 18, at: at(6), ms: 5000 },
]);
const mixedRows = rows(mixed);
const tr = mixedRows.find((r) => r.role === "toolrow");
const turn = mixedRows.find((r) => r.role === "turn");
const mixedOrder = runCalls(mixed, tr.run).map((c) => c.kind + ":" + (c.text || c.name || "silent"));
const turnOrder = turnCalls(mixed, 18).map((c) => c.kind + ":" + (c.text || c.name || "silent"));

// Same-offset split: mind, ai and tools all from one record (pos 20).
const split = weld([
    { role: "mind", pos: 20, at: at(1), text: "first thought" },
    { role: "ai", pos: 20, at: at(2), text: "interim" },
    { role: "tools", kind: "bash", run: 20, pos: 20, at: at(3), calls: [{ name: "Bash", arg: "pwd", pos: 20, index: 0, at: at(3) }] },
    { role: "ai", pos: 25, at: at(4), text: "final" },
]);
const splitToolRows = rows(split).filter((r) => r.role === "toolrow");
const splitRuns = splitToolRows.map((r) => runCalls(split, r.run).map((c) => c.kind + ":" + (c.text || c.name)));

// Live turn with mind only, then duplicate mind + open call via merge: pass to nowOf below.
const liveRaw = [
    { role: "me", pos: 1, at: at(0), text: "go" },
    { role: "mind", pos: 2, at: at(2), text: "planning" },
];
const liveMind = weld(liveRaw);
const liveMerged = weld(merge(liveRaw, [
    { role: "mind", pos: 2, at: at(2), text: "planning" },
    { role: "tools", kind: "bash", run: 3, pos: 3, at: at(4), calls: [{ name: "Bash", arg: "make", pos: 3, index: 0, open: true, at: at(4) }] },
]));

process.stdout.write(JSON.stringify({
    mixedRoles: mixedRows.map((r) => r.role),
    thinkCount: tr.think.count,
    turnCallsCount: turn.calls,
    mixedOrder,
    turnOrder,
    distinctRuns: splitToolRows.length === 2 && splitToolRows[0].run !== splitToolRows[1].run,
    splitRuns,
    liveMind,
    liveMerged,
}));
`
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got struct {
		MixedRoles     []string   `json:"mixedRoles"`
		ThinkCount     int        `json:"thinkCount"`
		TurnCallsCount int        `json:"turnCallsCount"`
		MixedOrder     []string   `json:"mixedOrder"`
		TurnOrder      []string   `json:"turnOrder"`
		DistinctRuns   bool       `json:"distinctRuns"`
		SplitRuns      [][]string `json:"splitRuns"`
		LiveMind       []any      `json:"liveMind"`
		LiveMerged     []any      `json:"liveMerged"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("parse: %v: %s", err, out)
	}
	if strings.Join(got.MixedRoles, ",") != "me,toolrow,ai,turn" {
		t.Errorf("mixed rows = %v, want me,toolrow,ai,turn", got.MixedRoles)
	}
	if got.ThinkCount != 3 || got.TurnCallsCount != 1 {
		t.Errorf("thinkCount=%d turnCallsCount=%d, want 3 and 1", got.ThinkCount, got.TurnCallsCount)
	}
	wantOrder := "think:before bash|bash:Bash|think:silent|think:after think"
	if strings.Join(got.MixedOrder, "|") != wantOrder || strings.Join(got.TurnOrder, "|") != wantOrder {
		t.Errorf("mixedOrder=%v turnOrder=%v, want %s", got.MixedOrder, got.TurnOrder, wantOrder)
	}
	if !got.DistinctRuns || len(got.SplitRuns) != 2 ||
		strings.Join(got.SplitRuns[0], ",") != "think:first thought" ||
		strings.Join(got.SplitRuns[1], ",") != "bash:Bash" {
		t.Errorf("same-offset mind/ai/tools collided: distinct=%v splitRuns=%v", got.DistinctRuns, got.SplitRuns)
	}
	nowRaw := runModuleJS(t, "src/screens/chat/now.js", "nowOf", [][]any{{got.LiveMind}, {got.LiveMerged}})
	var nowMind, nowRunning nowSeen
	decodeInto(t, nowRaw[0], &nowMind)
	decodeInto(t, nowRaw[1], &nowRunning)
	if nowMind.Think == nil || nowMind.Think.Count != 1 || nowMind.Running ||
		nowRunning.Think == nil || nowRunning.Think.Count != 1 || !nowRunning.Running {
		t.Errorf("nowOf with mind: mind=%+v running=%+v", nowMind, nowRunning)
	}
}
