package check

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func roles(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Prose []struct {
			Role    string           `json:"role"`
			Head    *bool            `json:"head"`
			WhoName string           `json:"whoName"`
			List    []map[string]any `json:"list"`
		} `json:"prose"`
		Marks []struct {
			At   int              `json:"at"`
			End  bool             `json:"end"`
			Rows []map[string]any `json:"rows"`
		} `json:"marks"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, p := range got.Prose {
		b.WriteString(p.Role)
		if p.Head != nil && !*p.Head {
			b.WriteString("~")
		}
		if p.WhoName != "" {
			b.WriteString("(" + p.WhoName + ")")
		}
		if len(p.List) > 0 {
			b.WriteString("[" + strings.Repeat("t", len(p.List)) + "]")
		}
		b.WriteString(" ")
	}
	b.WriteString("|")
	for _, m := range got.Marks {
		b.WriteString(" ")
		for _, r := range m.Rows {
			b.WriteString(r["role"].(string)[:1])
		}
		b.WriteString("@")
		b.WriteString(itoa(m.At))
		if m.End {
			b.WriteString("!")
		}
	}
	return b.String()
}

func itoa(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

// The feed splits into the column and the timeline: a run of calls and the
// end of a turn leave the column and stand as a mark at the row that follows
// them; tasks that ended side by side share a card, but not across work; a
// thought after a thought carries no word of its own; a letter of a subagent
// is signed with the task it ran.
func TestTheFeedSplitsIntoTheColumnAndTheTimeline(t *testing.T) {
	at := "2026-09-26T10:00:00Z"
	run := func(pos int, lines ...map[string]any) map[string]any {
		r := map[string]any{"role": "toolrow", "run": pos, "pos": pos, "groups": []any{
			map[string]any{"role": "tools", "kind": "bash", "run": pos, "pos": pos,
				"calls": []any{map[string]any{"name": "Bash", "arg": "ls", "pos": pos, "index": 0}}}}}
		if len(lines) > 0 {
			l := []any{}
			for _, x := range lines {
				l = append(l, x)
			}
			r["lines"] = l
		}
		return r
	}
	done := func(pos int, task string) map[string]any {
		return map[string]any{"role": "taskdone", "pos": pos, "task": task, "status": "completed",
			"summary": `Agent "Port the feed" finished`, "tokens": 10, "at": at}
	}
	rows := []any{
		map[string]any{"role": "me", "text": "go", "pos": 1},
		run(2),
		map[string]any{"role": "mind", "text": "a", "pos": 3},
		run(4),
		map[string]any{"role": "mind", "text": "b", "pos": 5},
		map[string]any{"role": "ai", "text": "c", "pos": 6},
		run(7, done(8, "agent1")),
		done(9, "agent2"),
		run(95, done(96, "agent4")),
		map[string]any{"role": "mail", "from": "agent1", "source": "agent", "text": "report", "pos": 10},
		run(11),
		done(12, "agent3"),
		map[string]any{"role": "turn", "pos": 13, "ms": 1000},
	}
	got := runModuleJS(t, "src/screens/chat/timeline.js", "book", [][]any{{rows}})
	want := "me mind mind~ ai tasks[tt] tasks[t] mail(Port the feed) tasks[t] | t@1 t@2 t@4 t@5 t@7 t@8!"
	if s := roles(t, got[0]); strings.TrimSpace(s) != want {
		t.Errorf("the feed splits into\n  %s\nwant\n  %s", s, want)
	}
}

// mindParagraphs splits markdown thoughts on blank lines without breaking inside
// fenced code blocks.
func TestMindParagraphsSplitsBlankLinesOutsideFences(t *testing.T) {
	got := runModuleJS(t, "src/screens/chat/timeline.js", "mindParagraphs", [][]any{
		{"single paragraph"},
		{"first paragraph\n\nsecond paragraph\n\nthird paragraph"},
		{"first\n\n```js\nconst a = 1;\n\nconst b = 2;\n```\n\nlast"},
		{"~~~sh\necho a\n\necho b\n~~~\n\nafter tilde"},
	})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var parts [][]string
	if err := json.Unmarshal(raw, &parts); err != nil {
		t.Fatal(err)
	}
	if len(parts[0]) != 1 || parts[0][0] != "single paragraph" {
		t.Errorf("single paragraph split = %q", parts[0])
	}
	if len(parts[1]) != 3 || parts[1][0] != "first paragraph" || parts[1][2] != "third paragraph" {
		t.Errorf("three paragraphs split = %q", parts[1])
	}
	if len(parts[2]) != 3 || !strings.Contains(parts[2][1], "const a = 1;\n\nconst b = 2;") || parts[2][2] != "last" {
		t.Errorf("fenced backticks split inside fence = %q", parts[2])
	}
	if len(parts[3]) != 2 || !strings.Contains(parts[3][0], "echo a\n\necho b") || parts[3][1] != "after tilde" {
		t.Errorf("fenced tildes split inside fence = %q", parts[3])
	}
}

// A chain of consecutive thoughts carries the key of its first block, counts
// all hidden paragraphs (in the head block and all following blocks), marks
// the last block of an expandable chain for Show less, and keeps tool calls intact.
func TestBookMarksMindChainsWithFirstBlockKeyAndRestCount(t *testing.T) {
	run := func(pos int) map[string]any {
		return map[string]any{"role": "toolrow", "run": pos, "pos": pos, "groups": []any{
			map[string]any{"role": "tools", "kind": "bash", "run": pos, "pos": pos,
				"calls": []any{map[string]any{"name": "Bash", "arg": "ls", "pos": pos, "index": 0}}}}}
	}
	rows := []any{
		map[string]any{"role": "me", "text": "go", "pos": 1},
		map[string]any{"role": "mind", "text": "one", "pos": 3},
		run(4),
		map[string]any{"role": "mind", "text": "two", "pos": 5},
		run(6),
		map[string]any{"role": "mind", "text": "three", "pos": 7},
		map[string]any{"role": "ai", "text": "answer", "pos": 8},
		map[string]any{"role": "mind", "text": "lone", "pos": 9},
		map[string]any{"role": "me", "text": "next", "pos": 10},
		map[string]any{"role": "mind", "text": "alpha one\n\nalpha two\n\nalpha three", "pos": 11, "nth": 1},
		map[string]any{"role": "mind", "text": "beta", "pos": 12},
	}
	got := runModuleJS(t, "src/screens/chat/timeline.js", "book", [][]any{{rows}})
	raw, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Prose []struct {
			Role      string `json:"role"`
			Pos       int    `json:"pos"`
			Head      *bool  `json:"head"`
			MindChain string `json:"mindChain"`
			MindMore  int    `json:"mindMore"`
			MindOpen  bool   `json:"mindOpen"`
			MindTail  bool   `json:"mindTail"`
			MindLead  string `json:"mindLead"`
		} `json:"prose"`
		Marks []struct {
			At int `json:"at"`
		} `json:"marks"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Prose) != 9 {
		t.Fatalf("prose len = %d, want 9: %+v", len(out.Prose), out.Prose)
	}
	if len(out.Marks) != 2 || out.Marks[0].At != 2 || out.Marks[1].At != 3 {
		t.Fatalf("marks = %+v, want indices [2, 3]", out.Marks)
	}
	checkMind := func(idx int, wantHead bool, wantChain string, wantMore int, wantOpen, wantTail bool, wantLead string) {
		t.Helper()
		p := out.Prose[idx]
		if p.Role != "mind" || p.Head == nil || *p.Head != wantHead ||
			p.MindChain != wantChain || p.MindMore != wantMore ||
			p.MindOpen != wantOpen || p.MindTail != wantTail || p.MindLead != wantLead {
			t.Errorf("prose[%d] = %+v, want head=%v chain=%q more=%d open=%v tail=%v lead=%q",
				idx, p, wantHead, wantChain, wantMore, wantOpen, wantTail, wantLead)
		}
	}
	checkMind(1, true, "3:0", 2, false, false, "")
	checkMind(2, false, "3:0", 0, false, false, "")
	checkMind(3, false, "3:0", 0, false, true, "")
	checkMind(5, true, "9:0", 0, false, false, "")
	checkMind(7, true, "11:1", 3, true, false, "alpha one")
	checkMind(8, false, "11:1", 0, false, true, "")
}

// Every work stands on the strip as a stack of badges, a badge for each kind
// of what it did — its thinking, its calls kind by kind in the order of the
// labels, the end of its turns — at the row it led to, and a stack is as tall
// as its badges and the gaps between. A work whose stack would run into the
// stack above joins it: the stack above ends where the lowest of its works
// would end alone, or where their sum ends, whichever is further down, and
// the gap after it. The joined stack counts every kind of what its works
// did, the ends of their turns as one, and says so. A work whose row starts
// where the stack above and its gap end keeps a stack of its own, and no
// stack is pushed off its row.
func TestWorksCloseTogetherAreSummedIntoOneStackOnTheStrip(t *testing.T) {
	run := func(at int, kinds ...string) map[string]any {
		groups := []any{}
		for i, k := range kinds {
			groups = append(groups, map[string]any{"kind": k, "calls": []any{
				map[string]any{"name": k, "pos": at, "index": i}, map[string]any{"name": k, "pos": at, "index": i + 10}}})
		}
		return map[string]any{"role": "toolrow", "run": at, "groups": groups}
	}
	thought := func(r map[string]any) map[string]any {
		r["think"] = map[string]any{"count": 2}
		return r
	}
	turn := func(pos, calls, ms, agents int) map[string]any {
		return map[string]any{"role": "turn", "pos": pos, "calls": calls, "ms": ms, "agents": agents}
	}
	mark := func(at int, rows ...any) map[string]any { return map[string]any{"at": at, "rows": rows} }
	tops := []int{0, 37, 71, 110, 150, 300, 320, 350, 400, 410, 420, 430, 470, 600, 620, 630, 760}
	bottoms := make([]int, len(tops))
	for i, y := range tops {
		bottoms[i] = y + 20
	}
	got := runModuleJS(t, "src/screens/chat/timeline.js", "railStacks", [][]any{{[]any{
		// The one at 37 runs into the stack at 0, 56px and the gap tall.
		mark(0, thought(run(0, "bash"))),
		mark(1, run(1, "bash")),
		// 71 is where the one at 37 would end alone, and the gap: room.
		mark(2, run(2, "files", "bash")),
		// A chain: each runs into the stack before it; their turns end as one.
		mark(3, run(3, "bash"), turn(90, 3, 1000, 0)),
		mark(4, run(4, "bash"), turn(91, 2, 2000, 1)),
		// Room again, then works of one kind: their sum is one badge, and
		// the one at 350 clears the end of the sum and its gap, but not
		// where the one at 320 would end alone and the gap.
		mark(5, run(5, "bash")),
		mark(6, run(6, "bash")),
		mark(7, run(7, "bash")),
		// Short works of five kinds: the fifth clears where each of the four
		// above would end alone, but not where their sum ends.
		mark(8, run(8, "web")),
		mark(9, run(9, "files")),
		mark(10, run(10, "agents")),
		mark(11, run(11, "mcp")),
		mark(12, run(12, "skill")),
		// Room again. A tall work comes second and a short one after it: the
		// one at 760 clears where the last of them would end alone and where
		// their sum ends, but not where the tall one would end alone.
		mark(13, run(13, "bash")),
		mark(14, run(14, "bash", "files", "web", "agents", "mcp")),
		mark(15, run(15, "bash")),
		mark(16, run(16, "skill")),
	}, map[string]any{"tops": tops, "bottoms": bottoms}}})
	raw, _ := json.Marshal(got[0])
	var stacks []struct {
		Y      float64 `json:"y"`
		H      float64 `json:"h"`
		Sum    any     `json:"sum"`
		Badges []struct {
			Kind  string `json:"kind"`
			Count int    `json:"count"`
		} `json:"badges"`
	}
	if err := json.Unmarshal(raw, &stacks); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, s := range stacks {
		b.WriteString(itoa(int(s.Y)) + "+" + itoa(int(s.H)) + ":")
		for i, x := range s.Badges {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(x.Kind + itoa(x.Count))
		}
		b.WriteString(" ")
	}
	want := "0+56:think2,bash4 71+86:bash6,files2,turn5 300+26:bash6 400+146:files2,web2,agents2,skill2,mcp2 600+176:bash6,files2,web2,agents2,skill2,mcp2"
	if s := strings.TrimSpace(b.String()); s != want {
		t.Errorf("the works at the rows %v lie on the strip as\n  %s\nwant\n  %s", tops, s, want)
	}
	if len(stacks) > 1 {
		words := runModuleJS(t, "src/screens/chat/timeline.js", "said", [][]any{{stacks[1].Sum}})
		if want := "6 commands · 2 files · 2 turns · worked 3s · 5 calls · 1 background agent was still at work"; words[0] != want {
			t.Errorf("the joined stack says %q, want %q", words[0], want)
		}
	}
}

// Works too close together on the desk column join into one entry rather than
// drifting below their rows: a collapsed thinking chain merges all seven of its
// works onto the first row's entry with summed counts, a chain of works whose
// standalone bottoms push past the sum still keeps merging, well-spaced works
// keep separate entries, and repeated runs produce identical groups.
func TestWorksCloseTogetherAreSummedIntoOneEntryOnTheDeskColumn(t *testing.T) {
	at := func(sec int) string {
		return fmt.Sprintf("2026-09-26T10:00:%02dZ", sec)
	}
	call := func(name, arg string, pos, index, sec int) map[string]any {
		return map[string]any{"name": name, "arg": arg, "pos": pos, "index": index, "at": at(sec)}
	}
	runWith := func(id, sec int, groups ...map[string]any) map[string]any {
		g := make([]any, 0, len(groups))
		for _, item := range groups {
			g = append(g, item)
		}
		return map[string]any{"role": "toolrow", "run": id, "pos": id, "at": at(sec), "groups": g}
	}
	kindGroup := func(kind string, calls ...map[string]any) map[string]any {
		c := make([]any, 0, len(calls))
		for _, item := range calls {
			c = append(c, item)
		}
		return map[string]any{"kind": kind, "calls": c}
	}
	thinkRun := func(id, sec int) map[string]any {
		return map[string]any{
			"role": "toolrow", "run": id, "pos": id, "at": at(sec),
			"think": map[string]any{"count": 1}, "groups": []any{},
		}
	}
	mark := func(atRow int, rows ...any) map[string]any {
		return map[string]any{"at": atRow, "rows": rows}
	}
	geoOf := func(tops []int) map[string]any {
		bottoms := make([]int, len(tops))
		for i, y := range tops {
			bottoms[i] = y + 20
		}
		return map[string]any{"tops": tops, "bottoms": bottoms, "rem": 15}
	}
	proseOf := func(secs ...int) []any {
		out := make([]any, 0, len(secs))
		for i, s := range secs {
			out = append(out, map[string]any{"pos": i + 1, "at": at(s)})
		}
		return out
	}

	// 1. Seven works anchored to collapsed thinking rows at the same height:
	// merged into one entry at the first work's row, summing all kinds and
	// spanning from the first work until the prose after the last.
	chainMarks := []any{
		mark(2, runWith(2, 2, kindGroup("bash", call("Bash", "make front", 2, 0, 2)))),
		mark(3, runWith(3, 5, kindGroup("web", call("WebSearch", "layout", 3, 0, 5)))),
		mark(4, runWith(4, 9,
			kindGroup("bash", call("Bash", "git status", 4, 0, 9)),
			kindGroup("files", call("Read", "/srv/proj/a.js", 4, 1, 10)))),
		mark(5, runWith(5, 13, kindGroup("web", call("WebFetch", "https://example.com", 5, 0, 13)))),
		mark(6, runWith(6, 17, kindGroup("bash",
			call("Bash", "go vet ./...", 6, 0, 17),
			call("Bash", "gofmt -l .", 6, 1, 18)))),
		mark(7, runWith(7, 21,
			kindGroup("web", call("WebSearch", "flex", 7, 0, 21)),
			kindGroup("files", call("Edit", "/srv/proj/b.js", 7, 1, 22)))),
		mark(8, runWith(8, 25, kindGroup("bash", call("Bash", "make check", 8, 0, 25)))),
	}
	chainGeo := geoOf([]int{0, 50, 50, 50, 50, 50, 50, 50, 50})
	chainProse := proseOf(0, 1, 4, 8, 12, 16, 20, 24, 30)

	// 2. Three works with enough room beside their rows stay separate.
	apartMarks := []any{
		mark(0, runWith(1, 1,
			kindGroup("bash", call("Bash", "make step0", 1, 0, 1)),
			kindGroup("files", call("Read", "/srv/proj/x.js", 1, 1, 2)))),
		mark(1, runWith(2, 10, kindGroup("web", call("WebSearch", "css", 2, 0, 10)))),
		mark(2, runWith(3, 20, kindGroup("bash", call("Bash", "make test", 3, 0, 20)))),
	}
	apartGeo := geoOf([]int{0, 220, 440})
	apartProse := proseOf(5, 15, 25)

	// 3. Overlapping chain where an already merged work reaches lower alone
	// than the combined entry's own sum height: both the file-only triple
	// and the short-tall-short triple must keep merging into one entry.
	overlapMarks := []any{
		mark(0, runWith(10, 1, kindGroup("files", call("Read", "/srv/proj/f1.js", 10, 0, 1)))),
		mark(1, runWith(11, 2, kindGroup("files", call("Read", "/srv/proj/f2.js", 11, 0, 2)))),
		mark(2, runWith(12, 3, kindGroup("files", call("Read", "/srv/proj/f3.js", 12, 0, 3)))),
		mark(3, runWith(13, 10, kindGroup("bash", call("Bash", "short 1", 13, 0, 10)))),
		mark(4, runWith(14, 12,
			kindGroup("bash",
				call("Bash", "tall a", 14, 0, 12),
				call("Bash", "tall b", 14, 1, 13),
				call("Bash", "tall c", 14, 2, 14),
				call("Bash", "tall d", 14, 3, 15)),
			kindGroup("files", call("Edit", "/srv/proj/tall.js", 14, 4, 16)))),
		mark(5, runWith(15, 18, kindGroup("bash", call("Bash", "short 2", 15, 0, 18)))),
	}
	overlapGeo := geoOf([]int{0, 30, 65, 300, 340, 435})
	overlapProse := proseOf(4, 5, 6, 17, 18, 22)

	// 4. Combined sum taller than every member's individual bottom catches the
	// next work before room opens for a fresh entry after the chain.
	sumTallMarks := []any{
		mark(0, runWith(20, 1, kindGroup("bash", call("Bash", "c1", 20, 0, 1)))),
		mark(1, runWith(21, 2, kindGroup("bash", call("Bash", "c2", 21, 0, 2)))),
		mark(2, runWith(22, 3, kindGroup("bash", call("Bash", "c3", 22, 0, 3)))),
		mark(3, runWith(23, 4,
			kindGroup("bash", call("Bash", "c4", 23, 0, 4)),
			kindGroup("files", call("Read", "/srv/proj/s.js", 23, 1, 5)))),
		mark(4, runWith(24, 6, kindGroup("bash", call("Bash", "c5", 24, 0, 6)))),
		mark(5, runWith(25, 10, kindGroup("bash", call("Bash", "c6", 25, 0, 10)))),
	}
	sumTallGeo := geoOf([]int{500, 510, 520, 530, 610, 700})
	sumTallProse := proseOf(2, 3, 4, 6, 8, 12)

	// 5. A call-less first work (silent thinking) merged with a later command
	// keeps the first work's timestamp as the group's start time.
	thinkFirstMarks := []any{
		mark(0, thinkRun(30, 1)),
		mark(1, runWith(31, 15, kindGroup("bash", call("Bash", "make", 31, 0, 15)))),
	}
	thinkFirstGeo := geoOf([]int{0, 10})
	thinkFirstProse := proseOf(5, 25)

	got := runModuleJS(t, "src/screens/chat/timeline.js", "deskGroups", [][]any{
		{chainMarks, chainGeo, chainProse},
		{chainMarks, chainGeo, chainProse},
		{apartMarks, apartGeo, apartProse},
		{overlapMarks, overlapGeo, overlapProse},
		{sumTallMarks, sumTallGeo, sumTallProse},
		{thinkFirstMarks, thinkFirstGeo, thinkFirstProse},
	})

	type deskGroup struct {
		At    int     `json:"at"`
		First string  `json:"first"`
		From  float64 `json:"from"`
		Until float64 `json:"until"`
		Sum   struct {
			Runs  []int `json:"runs"`
			Calls []struct {
				Name string `json:"name"`
				Arg  string `json:"arg"`
			} `json:"calls"`
		} `json:"sum"`
	}
	decode := func(v any) []deskGroup {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out []deskGroup
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	saidOf := func(v any) []string {
		t.Helper()
		raw, _ := json.Marshal(v)
		var arr []struct {
			Sum any `json:"sum"`
		}
		if err := json.Unmarshal(raw, &arr); err != nil {
			t.Fatal(err)
		}
		calls := make([][]any, len(arr))
		for i, g := range arr {
			calls[i] = []any{g.Sum}
		}
		res := runModuleJS(t, "src/screens/chat/timeline.js", "said", calls)
		words := make([]string, len(res))
		for i, w := range res {
			words[i], _ = w.(string)
		}
		return words
	}

	// Purity: identical inputs produce identical serialized output.
	r1, _ := json.Marshal(got[0])
	r2, _ := json.Marshal(got[1])
	if string(r1) != string(r2) {
		t.Fatalf("deskGroups is not deterministic across identical runs:\n  %s\nvs\n  %s", r1, r2)
	}

	chain := decode(got[0])
	chainSaid := saidOf(got[0])
	if len(chain) != 1 || chain[0].At != 2 || chainSaid[0] != "5 commands · 3 web · 2 files" {
		t.Fatalf("7 crowded works merged as %+v (%v), want 1 entry at 2 saying 5 commands · 3 web · 2 files", chain, chainSaid)
	}
	if chain[0].First != at(2) || int(chain[0].Until-chain[0].From) != 28000 {
		t.Errorf("merged chain span = first %q dur %.0fms, want %q and 28000ms",
			chain[0].First, chain[0].Until-chain[0].From, at(2))
	}
	if wantRuns := "[2 3 4 5 6 7 8]"; fmt.Sprint(chain[0].Sum.Runs) != wantRuns || len(chain[0].Sum.Calls) != 10 {
		t.Errorf("merged chain runs=%v calls=%d, want %s and 10 calls", chain[0].Sum.Runs, len(chain[0].Sum.Calls), wantRuns)
	}

	apart := decode(got[2])
	apartSaid := saidOf(got[2])
	if len(apart) != 3 || apart[0].At != 0 || apart[1].At != 1 || apart[2].At != 2 {
		t.Fatalf("well-spaced works produced %+v, want 3 entries at [0 1 2]", apart)
	}
	if strings.Join(apartSaid, " | ") != "1 command · 1 file | 1 web | 1 command" {
		t.Errorf("well-spaced entries say %v, want 3 separate summaries", apartSaid)
	}

	overlap := decode(got[3])
	overlapSaid := saidOf(got[3])
	if len(overlap) != 2 || overlap[0].At != 0 || overlap[1].At != 3 ||
		strings.Join(overlapSaid, " | ") != "3 files | 6 commands · 1 file" {
		t.Fatalf("overlapping chains produced %+v (%v), want 2 merged entries [3 files | 6 commands · 1 file]",
			overlap, overlapSaid)
	}

	sumTall := decode(got[4])
	sumTallSaid := saidOf(got[4])
	if len(sumTall) != 2 || sumTall[0].At != 0 || sumTall[1].At != 5 ||
		strings.Join(sumTallSaid, " | ") != "5 commands · 1 file | 1 command" {
		t.Fatalf("sum-taller chain produced %+v (%v), want [5 commands · 1 file | 1 command]", sumTall, sumTallSaid)
	}

	thinkFirst := decode(got[5])
	if len(thinkFirst) != 1 || thinkFirst[0].First != at(1) || int(thinkFirst[0].Until-thinkFirst[0].From) != 24000 {
		t.Fatalf("call-less first work span = %+v, want first=%q dur=24000ms", thinkFirst, at(1))
	}
}

// An entry says a call in a few words: the command a shell ran, the file a file
// tool touched, the tool of a server with what it was given.
func TestAnEntrySaysACallInAFewWords(t *testing.T) {
	calls := [][]any{
		{map[string]any{"name": "Bash", "arg": "make check ⏎ echo done"}},
		{map[string]any{"name": "Edit", "arg": "/srv/proj/web/src/md.js"}},
		{map[string]any{"name": "docker: compose_up", "arg": ""}},
		{map[string]any{"name": "Agent", "arg": "Port the feed"}},
	}
	got := runModuleJS(t, "src/screens/chat/timeline.js", "callLabel", calls)
	want := []string{"make check", "md.js", "compose_up", "Agent Port the feed"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d reads %q, want %q", i, got[i], want[i])
		}
	}
}
