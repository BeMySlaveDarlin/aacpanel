package check

import (
	"strings"
	"testing"
	"time"
)

// The sessions of a contour are laid out by project, and the list is read in
// the order of what needs the person: a project whose session asks stands
// above the rest, which keep the map's order. Live sessions are never capped,
// and closed conversations fill the contour list up to listCards newest-first
// (plus any closed within 5 minutes), standing inside their own project even
// alongside a live session.
func TestSessionsAreLaidOutByProjectInTheOrderOfWhatWaits(t *testing.T) {
	now := "2026-09-27T10:00:00Z"
	ago := func(mins int) string {
		return time.Date(2026, 9, 27, 10, 0, 0, 0, time.UTC).Add(-time.Duration(mins) * time.Minute).Format(time.RFC3339)
	}
	profile := map[string]any{"groups": []any{
		map[string]any{"name": "Infra", "projects": []any{
			map[string]any{"id": 1, "name": "aacpanel", "session": "aacpanel", "path": "/p/aacpanel"},
			map[string]any{"id": 2, "name": "proxy", "session": "proxy", "path": "/p/proxy"},
			map[string]any{"id": 3, "name": "person", "session": "person", "path": "/p/person"},
		}},
	}}
	sessions := []any{
		map[string]any{"session": "aacpanel", "sessionId": "a1", "status": "busy", "lastRequestAt": now},
		map[string]any{"session": "person", "sessionId": "p1", "status": "idle", "ask": map[string]any{"header": "Screens", "count": 2}},
		map[string]any{"session": "stray", "sessionId": "s1", "status": "idle"},
	}
	recent := []any{
		map[string]any{"sessionId": "a1", "name": "aacpanel", "project": map[string]any{"id": 1, "name": "aacpanel"}, "lastAt": ago(10)},
		map[string]any{"sessionId": "a0", "name": "aacpanel-old", "project": map[string]any{"id": 1, "name": "aacpanel"}, "lastAt": ago(15)},
		map[string]any{"sessionId": "x0", "name": "proxy", "project": map[string]any{"id": 2, "name": "proxy", "group": "Infra"}, "lastAt": ago(12)},
	}
	for i := 0; i < 12; i++ {
		recent = append(recent, map[string]any{
			"sessionId": "q" + string(rune('a'+i)),
			"name":      "old-" + string(rune('a'+i)),
			"cwd":       "/p/old" + string(rune('a'+i)),
			"lastAt":    ago(40 - i),
		})
	}
	got := runModuleJS(t, "src/screens/sessions/blocks.js", "blocksOf", [][]any{
		{map[string]any{
			"profile":   profile,
			"sessions":  sessions,
			"recent":    recent,
			"listCards": 10,
			"now":       time.Date(2026, 9, 27, 10, 0, 0, 0, time.UTC).UnixMilli(),
		}},
	})[0].([]any)

	var order []string
	closedByBlock := map[string][]string{}
	closedTotal := 0
	for _, raw := range got {
		b := raw.(map[string]any)
		name := b["name"].(string)
		order = append(order, name)
		for _, c := range b["closed"].([]any) {
			row := c.(map[string]any)
			closedByBlock[name] = append(closedByBlock[name], row["sessionId"].(string))
			closedTotal++
		}
	}
	if strings.Join(order[:4], ",") != "person,aacpanel,proxy,stray" {
		t.Errorf("the list reads %v — expected waiting project first, then map order (aacpanel, proxy), then sessions outside it", order)
	}
	if ids := closedByBlock["aacpanel"]; len(ids) != 1 || ids[0] != "a0" {
		t.Errorf("aacpanel closed rows = %v, want [a0] (live a1 filtered, a0 placed in its project)", ids)
	}
	if ids := closedByBlock["proxy"]; len(ids) != 1 || ids[0] != "x0" {
		t.Errorf("proxy closed rows = %v, want [x0]", ids)
	}
	if closedTotal != 7 {
		t.Errorf("got %d closed cards with 3 live and listCards=10, want 7 freshest closed", closedTotal)
	}
}

// An archived conversation is named by the last thing the person said in it
// that says something: not a word or two, not a slash command, and not the
// message the project opens with.
func TestAConversationIsNamedByTheLastWordsThatSaySomething(t *testing.T) {
	project := map[string]any{"line": map[string]any{"words": []any{
		map[string]any{"text": "claude"}, map[string]any{"text": "Summary of the day", "key": "intent"},
	}}}
	row := func(prompts ...string) map[string]any {
		out := make([]any, len(prompts))
		for i, p := range prompts {
			out[i] = p
		}
		return map[string]any{"prompts": out}
	}
	got := runModuleJS(t, "src/screens/sessions/blocks.js", "aboutOf", [][]any{
		{row("reshoot the landing scenes", "Continue", "/compact"), project},
		{row("reshoot the landing scenes", "Summary of the day"), project},
		{row("Yes", "ok"), project},
		{map[string]any{}, nil},
	})
	want := []string{"reshoot the landing scenes", "reshoot the landing scenes", "", ""}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("case %d: the conversation is named %q, expected %q", i, got[i], w)
		}
	}
}

// An idle session with something of its own still running — an agent, a
// background command, a workflow, an observer of the panel — is at work in
// its background, not quiet, and says what runs; a timer runs nothing, and a
// session with only a wake of its own or an alarm of the panel ahead is idle. A question and a
// permission still come first, and an answer at work stays busy. The project
// of a session at work in its background keeps its place in the map beside
// a quiet one that asked later.
func TestAnIdleSessionWithWorkRunningIsAtWorkInItsBackground(t *testing.T) {
	row := func(status string, work map[string]any, more ...any) map[string]any {
		out := map[string]any{"session": "s", "status": status, "work": work, "lastRequestAt": "2026-09-27T09:00:00Z"}
		for i := 0; i+1 < len(more); i += 2 {
			out[more[i].(string)] = more[i+1]
		}
		return out
	}
	work := func(kv ...any) map[string]any {
		out := map[string]any{"tasks": 0, "agents": 0}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	cases := []struct {
		name, tone, text string
		row              map[string]any
	}{
		{"an agent", "bg", "agents running", row("idle", work("agents", 1))},
		{"an observer of the panel", "bg", "watching", row("idle", work("observers", 1))},
		{"a workflow", "bg", "agents running", row("idle", work("workflows", 1))},
		{"a background command beside a wake", "bg", "commands running", row("idle", work("tasks", 2, "wakes", 1))},
		{"only a wake of its own", "idle", "idle", row("idle", work("tasks", 1, "wakes", 1))},
		{"only an alarm of the panel", "idle", "idle", row("idle", work("alarms", 1))},
		{"no model reply", "idle", "no replies yet", row("idle", work(), "noRequests", true)},
		{"a question beside an agent", "wait", "", row("idle", work("agents", 1), "ask", map[string]any{"header": "Screens", "count": 1})},
		{"a permission beside an agent", "wait", "", row("waiting", work("agents", 1))},
		{"an answer beside an agent", "busy", "working", row("busy", work("agents", 1))},
		{"a background session answering beside an agent", "busy", "working", row("busy", work("agents", 1), "transport", "bg", "noRequests", true)},
		{"an idle background session with an agent", "bg", "agents running", row("idle", work("agents", 1), "transport", "bg")},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.row}
	}
	got := runModuleJS(t, "src/screens/sessions/blocks.js", "stateOf", calls)
	for i, c := range cases {
		st := got[i].(map[string]any)
		if st["tone"] != c.tone || (c.text != "" && st["text"] != c.text) {
			t.Errorf("%s: the row reads %v %q, expected %s %q", c.name, st["tone"], st["text"], c.tone, c.text)
		}
	}
	if st := got[0].(map[string]any); st["work"] != "1 agent" {
		t.Errorf("a row at work in its background lost what runs: work %q", st["work"])
	}

	profile := map[string]any{"groups": []any{
		map[string]any{"name": "Infra", "projects": []any{
			map[string]any{"id": 1, "name": "quiet", "session": "quiet", "path": "/p/quiet"},
			map[string]any{"id": 2, "name": "runs", "session": "runs", "path": "/p/runs"},
		}},
	}}
	sessions := []any{
		map[string]any{"session": "quiet", "sessionId": "q1", "status": "idle", "work": work(), "lastRequestAt": "2026-09-27T10:00:00Z"},
		map[string]any{"session": "runs", "sessionId": "r1", "status": "idle", "work": work("agents", 1), "lastRequestAt": "2026-09-27T09:00:00Z"},
	}
	blocks := runModuleJS(t, "src/screens/sessions/blocks.js", "blocksOf", [][]any{
		{map[string]any{"profile": profile, "sessions": sessions}},
	})[0].([]any)
	var order []string
	rank := map[string]float64{}
	for _, raw := range blocks {
		b := raw.(map[string]any)
		order = append(order, b["name"].(string))
		rank[b["name"].(string)] = b["rank"].(float64)
	}
	if strings.Join(order, ",") != "quiet,runs" || rank["runs"] != 1 || rank["quiet"] != 2 {
		t.Errorf("the list reads %v with ranks %v — background work is said by the row while the projects keep the map's order", order, rank)
	}
}

// The head of the conversation says background work by the same count as the
// row: an idle session with an agent at work is at work in its background and
// says what runs; one with only an alarm ahead is idle.
func TestTheHeadSaysBackgroundWorkAsTheRowDoes(t *testing.T) {
	got := runModuleJS(t, "src/screens/chat/head.js", "stateOf", [][]any{
		{map[string]any{"session": "s", "status": "idle", "work": map[string]any{"tasks": 0, "agents": 1}}},
		{map[string]any{"session": "s", "status": "idle", "work": map[string]any{"tasks": 0, "agents": 0, "alarms": 1}}},
	})
	bg := got[0].(map[string]any)
	if bg["tone"] != "bg" || bg["word"] != "agents running" || !strings.Contains(bg["say"].(string), "1 agent") {
		t.Errorf("an idle session with an agent at work reads %v %q (%q) in its head, expected bg \"agents running\" naming the agent",
			bg["tone"], bg["word"], bg["say"])
	}
	if idle := got[1].(map[string]any); idle["tone"] != "idle" || idle["word"] != "idle" {
		t.Errorf("a session with only an alarm ahead reads %v %q in its head, expected idle", idle["tone"], idle["word"])
	}
}

func TestBackgroundWorkNamesWorkflowsAndAlarms(t *testing.T) {
	cases := []struct {
		name, line, stops, keepHeld string
		work                        map[string]any
	}{
		{"nothing", "", "", "", nil},
		{"only a workflow", "1 workflow", "1 workflow", "1 workflow", map[string]any{"workflows": 1}},
		{"several workflows", "2 workflows", "2 workflows", "2 workflows", map[string]any{"workflows": 2}},
		{"an agent and an alarm", "1 agent · 1 alarm", "1 agent, 1 alarm", "1 agent", map[string]any{"agents": 1, "alarms": 1}},
		{"only an observer", "1 background task", "1 observer", "", map[string]any{"observers": 1}},
		{"only a wake", "1 alarm", "1 alarm", "1 alarm", map[string]any{"tasks": 1, "wakes": 1}},
		{"several alarms", "2 alarms", "2 alarms", "", map[string]any{"alarms": 2}},
		{"every kind", "2 agents · 1 workflow · 2 background tasks · 2 alarms",
			"1 background task, 2 agents, 1 workflow, 1 observer, 2 alarms",
			"1 background task, 2 agents, 1 workflow, 1 alarm",
			map[string]any{"agents": 2, "workflows": 1, "tasks": 2, "wakes": 1, "observers": 1, "alarms": 1}},
	}
	workCalls, stopCalls, keepCalls := make([][]any, len(cases)), make([][]any, len(cases)), make([][]any, len(cases))
	for i, c := range cases {
		workCalls[i] = []any{c.work}
		stopCalls[i] = []any{map[string]any{"work": c.work}}
		keepCalls[i] = []any{map[string]any{"work": c.work}, map[string]any{"keepHeld": true}}
	}
	lines := runModuleJS(t, "src/screens/sessions/state.js", "workOf", workCalls)
	stops := runModuleJS(t, "src/screens/chat/head.js", "stopsOf", stopCalls)
	kept := runModuleJS(t, "src/screens/chat/head.js", "stopsOf", keepCalls)
	for i, c := range cases {
		if lines[i] != c.line || stops[i] != c.stops || kept[i] != c.keepHeld {
			t.Errorf("%s: background reads %q, close ends %q, continue ends %q; want %q, %q and %q",
				c.name, lines[i], stops[i], kept[i], c.line, c.stops, c.keepHeld)
		}
	}
}

// Every kind of wait makes a card wait and lifts its block into what needs
// the person — a question, a permission, a question asked in the conversation,
// a request, a brief, a secret, a call — each said by its word and its
// subject. A child whose question is held at its parent says so and does not
// lift; a restart says where its cycle stands; a quiet session whose last turn
// ended after the person looked says it was not seen, and one with no seen
// mark at all says nothing either way.
func TestEveryWaitMakesTheCardWait(t *testing.T) {
	soon := time.Now().Add(3 * time.Minute).UTC().Format(time.RFC3339)
	ended := time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339)
	seen := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	row := func(kv ...any) map[string]any {
		out := map[string]any{"session": "s", "sessionId": "id-s", "status": "idle"}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	item := func(kind, title string) []any {
		return []any{map[string]any{"kind": kind, "title": title, "at": ended}}
	}
	cases := []struct {
		name, tone, kind, text string
		row                    map[string]any
	}{
		{"a question", "wait", "ask", "asks Layout", row("ask", map[string]any{"header": "Layout", "count": 1})},
		{"a background session waiting for input", "wait", "input", "waiting input in Claude Code", row("transport", "bg", "status", "waiting", "noRequests", true)},
		{"a background session with an unknown state", "idle", "unknown", "unknown", row("transport", "bg", "status", "unknown", "work", map[string]any{"agents": 1}, "ask", map[string]any{"header": "Layout"})},
		{"a background session asking during work", "wait", "ask", "asks Layout", row("transport", "bg", "status", "busy", "ask", map[string]any{"header": "Layout", "count": 1})},
		{"a background session waiting for permission during work", "wait", "permission", "allow", row("transport", "bg", "status", "busy", "permission", map[string]any{"tool": "Bash", "head": "tar -xf"})},
		{"a permission", "wait", "permission", "allow",
			row("status", "waiting", "waitingFor", "dialog open", "permission", map[string]any{"tool": "Bash", "head": "tar -xf"})},
		{"a permission the row does not detail", "wait", "permission", "allow", row("status", "waiting", "waitingFor", "dialog open")},
		{"a request", "wait", "request", "request", row("status", "busy", "waiting", item("request", "Rotate the token"))},
		{"a brief", "wait", "brief", "brief", row("waiting", item("brief", "Token rotation"))},
		{"a secret", "wait", "secret", "secret", row("waiting", item("secret", "Release token"))},
		{"a call", "wait", "call", "called you", row("waiting", item("call", "Called you"))},
		{"a question held at the parent", "held", "held", "asked lead · to you in 3m",
			row("status", "waiting", "ask", map[string]any{"header": "Drop?", "count": 1}, "parentQuestion", map[string]any{"parent": "lead", "due": soon})},
		{"saving for a restart", "busy", "saving", "saving for restart", row("restartPhase", map[string]any{"phase": "saving", "forceAt": soon})},
		{"a forced restart", "busy", "restarting", "restarting", row("restartPhase", map[string]any{"phase": "forcing", "forceAt": soon})},
		{"saving for a reset", "busy", "saving", "saving for reset", row("restartPhase", map[string]any{"phase": "saving", "finish": "reset", "forceAt": soon})},
		{"a forced reset", "busy", "restarting", "resetting", row("restartPhase", map[string]any{"phase": "forcing", "finish": "reset", "forceAt": soon})},
		{"a restart waiting for the turn", "busy", "queued", "restart queued · after the turn",
			row("status", "busy", "restarting", true, "restartPhase", map[string]any{"phase": "queued", "since": seen})},
		{"a close waiting for a paused session", "busy", "queued", "close queued · after the pause",
			row("pauseAlarm", map[string]any{"id": "p", "next": soon}, "restartPhase", map[string]any{"phase": "queued", "finish": "close", "since": seen})},
		{"a wrap-up about to be asked for", "busy", "queued", "wrap-up queued", row("restartPhase", map[string]any{"phase": "queued", "finish": "finalize", "since": seen})},
		{"a queued reset", "busy", "queued", "reset queued", row("restartPhase", map[string]any{"phase": "queued", "finish": "reset", "since": seen})},
		{"a queued conversion", "busy", "queued", "conversion queued", row("restartPhase", map[string]any{"phase": "queued", "finish": "convert", "since": seen})},
		{"a question that holds up a restart", "wait", "ask", "asks Layout",
			row("restarting", true, "restartPhase", map[string]any{"phase": "queued", "since": seen}, "ask", map[string]any{"header": "Layout", "count": 1})},
		{"a permission a saving session stands on", "wait", "permission", "allow",
			row("status", "waiting", "restartPhase", map[string]any{"phase": "saving", "since": seen}, "permission", map[string]any{"tool": "Bash", "head": "git commit"})},
		{"a dialog before a forced close", "wait", "permission", "allow",
			row("waitingFor", "dialog open", "restartPhase", map[string]any{"phase": "forcing", "finish": "close", "since": seen, "forceAt": soon})},
		{"compacting", "busy", "compact", "compacting", row("status", "busy", "compacting", ended)},
		{"done and not seen", "idle", "done", "done · not seen", row("statusUpdatedAt", ended, "seenAt", seen,
			"checklist", map[string]any{"items": []any{map[string]any{"text": "a", "status": "done"}}})},
		{"seen since", "idle", "idle", "idle", row("statusUpdatedAt", seen, "seenAt", ended)},
		{"no seen mark", "idle", "idle", "idle", row("statusUpdatedAt", ended)},
		{"paused", "paused", "paused", "paused until ", row("pauseAlarm", map[string]any{"id": "p", "next": soon})},
		{"paused with no end", "paused", "paused", "paused with no end", row("pauseAlarm", map[string]any{"id": "p", "name": "pause-no-end", "next": soon})},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.row}
	}
	got := runModuleJS(t, "src/screens/sessions/blocks.js", "stateOf", calls)
	for i, c := range cases {
		st := got[i].(map[string]any)
		// A pause says when it ends beside its word, at the local time of day,
		// and a pause with no end says it has none.
		text, _ := st["text"].(string)
		said := text == c.text || (c.kind == "paused" && strings.HasPrefix(text, c.text))
		if st["tone"] != c.tone || st["kind"] != c.kind || !said {
			t.Errorf("%s: the card reads %v %v %q, expected %s %s %q", c.name, st["tone"], st["kind"], st["text"], c.tone, c.kind, c.text)
		}
	}

	profile := map[string]any{"groups": []any{map[string]any{"name": "Infra", "projects": []any{
		map[string]any{"id": 1, "name": "quiet", "session": "quiet", "path": "/p/quiet"},
		map[string]any{"id": 2, "name": "asks", "session": "asks", "path": "/p/asks"},
		map[string]any{"id": 3, "name": "held", "session": "held", "path": "/p/held"},
	}}}}
	sessions := []any{
		row("session", "quiet", "sessionId", "q", "project", map[string]any{"id": 1}),
		row("session", "asks", "sessionId", "a", "project", map[string]any{"id": 2}, "waiting", item("request", "Rotate")),
		row("session", "held", "sessionId", "h", "project", map[string]any{"id": 3}, "status", "waiting",
			"ask", map[string]any{"header": "Drop?", "count": 1}, "parentQuestion", map[string]any{"parent": "lead", "due": soon}),
	}
	blocks := runModuleJS(t, "src/screens/sessions/blocks.js", "blocksOf", [][]any{
		{map[string]any{"profile": profile, "sessions": sessions}},
	})[0].([]any)
	var order []string
	for _, raw := range blocks {
		order = append(order, raw.(map[string]any)["name"].(string))
	}
	if strings.Join(order, ",") != "asks,quiet,held" {
		t.Errorf("the list reads %v — a request lifts its block, a question held at the parent does not", order)
	}
}
