package check

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func twoDigits(n int) string { return fmt.Sprintf("%02d", n) }

// decodeInto reads what a module returned into the shape a test expects.
func decodeInto(t *testing.T, raw any, into any) {
	t.Helper()
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("the module returned %s: %v", b, err)
	}
}

type nowSeen struct {
	Call    *struct{ Name string } `json:"call"`
	Kind    string                 `json:"kind"`
	Running bool                   `json:"running"`
	Since   float64                `json:"since"`
	Kinds   []struct {
		Kind   string `json:"kind"`
		Count  int    `json:"count"`
		Failed int    `json:"failed"`
	} `json:"kinds"`
	Think *struct{ Count int } `json:"think"`
	Run   *float64             `json:"run"`
}

// The bar above the composer reads the turn going on, and only it: its last
// run, the latest call of that run and whether the host says it is still out.
// A call that came back leaves the session thinking since the last thing it
// did; a message still in the queue has not begun a turn; a run of a turn
// before is not what the session does now.
func TestTheBarSaysTheCallGoingOutNow(t *testing.T) {
	at := func(sec int) string { return "2026-09-27T12:00:" + twoDigits(sec) + ".000Z" }
	me := map[string]any{"role": "me", "text": "go", "at": at(0), "pos": 1}
	run := func(calls ...map[string]any) map[string]any {
		out := make([]any, len(calls))
		for i, c := range calls {
			out[i] = c
		}
		return map[string]any{"role": "tools", "kind": "bash", "run": 5, "pos": 5, "at": at(1), "calls": out}
	}
	call := func(name string, pos, sec int, marks map[string]any) map[string]any {
		c := map[string]any{"name": name, "arg": name + " arg", "pos": pos, "index": 0, "at": at(sec)}
		for k, v := range marks {
			c[k] = v
		}
		return c
	}
	think := map[string]any{"role": "think", "run": 5, "pos": 4, "at": at(1), "count": 2, "tokens": 900}
	said := map[string]any{"role": "ai", "text": "done", "at": at(20), "pos": 9}
	queued := map[string]any{"role": "me", "text": "later", "state": "queued", "at": at(30), "pos": 10}
	turn := map[string]any{"role": "turn", "at": at(25), "pos": 11}
	files := map[string]any{"role": "tools", "kind": "files", "run": 5, "pos": 6, "at": at(3),
		"calls": []any{call("Read", 6, 3, map[string]any{"failed": true})}}

	cases := [][]any{
		{[]any{me, think, run(call("Bash", 5, 2, nil), call("Bash", 7, 10, map[string]any{"open": true})), files}},
		{[]any{me, think, run(call("Bash", 5, 2, nil), call("Bash", 7, 10, nil)), said}},
		{[]any{me, run(call("Bash", 5, 2, map[string]any{"open": true})), queued}},
		{[]any{me}},
		{[]any{me, run(call("Bash", 5, 2, nil)), said, turn, map[string]any{"role": "me", "text": "next", "at": at(40), "pos": 12}}},
		{[]any{me, run(call("Bash", 5, 2, nil)), said, turn}},
		{[]any{me, map[string]any{"role": "tools", "kind": "files", "run": 8, "pos": 8, "at": at(15), "calls": []any{
			call("Edit", 8, 15, map[string]any{"index": 0, "end": at(45)}),
			call("Edit", 8, 15, map[string]any{"index": 1, "end": at(46)}),
			call("Edit", 8, 15, map[string]any{"index": 2, "end": at(47), "failed": true}),
		}}}},
		{[]any{me, map[string]any{"role": "tools", "kind": "bash", "run": 9, "pos": 9, "at": at(16), "calls": []any{
			call("Bash", 9, 16, map[string]any{"index": 0, "open": true}),
			call("Read", 9, 16, map[string]any{"index": 1, "end": at(25)}),
		}}}},
	}
	raw := runModuleJS(t, "src/screens/chat/now.js", "nowOf", cases)
	got := make([]nowSeen, len(raw))
	for i, r := range raw {
		decodeInto(t, r, &got[i])
	}
	sec := func(s int) float64 { return float64(time.Date(2026, 9, 27, 12, 0, s, 0, time.UTC).UnixMilli()) }

	if g := got[0]; !g.Running || g.Call == nil || g.Call.Name != "Bash" || g.Since != sec(10) {
		t.Errorf("the call the host says is out is not the one running since it went out: %+v", g)
	}
	if g := got[0]; len(g.Kinds) != 2 || g.Kinds[0].Count != 2 || g.Kinds[1].Kind != "files" || g.Kinds[1].Failed != 1 || g.Think == nil || g.Think.Count != 2 {
		t.Errorf("the badges of the run are %+v / think %+v — expected two commands, a failed read and two thoughts", g.Kinds, g.Think)
	}
	if g := got[1]; g.Running || g.Call != nil || g.Since != sec(20) || g.Run == nil || len(g.Kinds) != 1 {
		t.Errorf("with every call settled, thinking must drop the finished call while keeping the run badges and timestamp: %+v", g)
	}
	if g := got[2]; !g.Running {
		t.Errorf("a message waiting in the queue ended the turn going on: %+v", g)
	}
	if g := got[3]; g.Call != nil || g.Running || g.Since != sec(0) {
		t.Errorf("a turn with no call yet says %+v, expected thinking since the message", g)
	}
	if g := got[4]; g.Call != nil || g.Run != nil {
		t.Errorf("the run of the turn before is shown as what the session does now: %+v", g)
	}
	// A session woken after its turn ended, before anything of the new turn
	// is in the feed, has not made a call in it yet.
	if g := got[5]; g.Call != nil || g.Run != nil || g.Since != sec(25) {
		t.Errorf("a turn begun after the end of the last one shows %+v, expected thinking since that end", g)
	}
	if g := got[6]; g.Running || g.Call != nil || g.Since != sec(47) || len(g.Kinds) != 1 || g.Kinds[0].Count != 3 || g.Kinds[0].Failed != 1 {
		t.Errorf("a finished edit batch must think from the last call's end (sec 47) without naming a settled Edit: %+v", g)
	}
	if g := got[7]; !g.Running || g.Call == nil || g.Call.Name != "Bash" || g.Since != sec(16) {
		t.Errorf("an open call beside a settled sibling must stay running from its own start (sec 16): %+v", g)
	}
}

// nowShape is what one bar says: its line, its state word and clock, and the
// parts of the line in order and what each says.
type nowShape struct {
	Top   string   `json:"top"`
	State string   `json:"state"`
	Clock string   `json:"clock"`
	Order []string `json:"order"`
	Parts []string `json:"parts"`
}

type nowBarSeen struct {
	Top    string `json:"top"`
	Arg    string `json:"arg"`
	Badges int    `json:"badges"`
	Failed int    `json:"failed"`
	Opened string `json:"opened"`
	Old    bool   `json:"old"`
	Call   struct {
		Tag    string `json:"tag"`
		Nested bool   `json:"nested"`
		Label  string `json:"label"`
		Text   string `json:"text"`
	} `json:"call"`
	Called      string   `json:"called"`
	Running     nowShape `json:"running"`
	Back        nowShape `json:"back"`
	Batch       nowShape `json:"batch"`
	BatchOpened string   `json:"batchOpened"`
	Thinking    nowShape `json:"thinking"`
	Error       string   `json:"error"`
}

func seeNowBar(t *testing.T) nowBarSeen {
	t.Helper()
	var got nowBarSeen
	runFixture(t, "nowbar.html", &got)
	if got.Error != "" {
		t.Fatalf("the fixture broke: %s", got.Error)
	}
	return got
}

// stopwatch is a clock that says the time alone: the state beside it says
// what it counts, so no word stands in front of the digits.
var stopwatch = regexp.MustCompile(`^\d+:\d\d(:\d\d)?$`)

// While a session is at work the bar says whether it is running a call or
// thinking between calls, how long it has stood so, the open call by its name
// and argument (omitted while thinking so a settled call from an earlier batch
// is not shown as live), and the badges of its run, which open its calls. The
// open call is a button of its own that hands over the very call it names.
func TestTheBarAboveTheComposerSaysWhatIsGoingOn(t *testing.T) {
	got := seeNowBar(t)
	for _, want := range []string{"running", "0:1", "Bash", "go test ./web/check/"} {
		if !strings.Contains(got.Top, want) {
			t.Errorf("the bar says %q, without %q", got.Top, want)
		}
	}
	for name, s := range map[string]nowShape{
		"a call out":            got.Running,
		"the last call back":    got.Back,
		"a finished edit batch": got.Batch,
		"no call yet":           got.Thinking,
	} {
		for _, part := range s.Parts {
			if part == "now" || strings.Contains(part, "last call") {
				t.Errorf("%s: the bar still says %q: %q", name, part, s.Parts)
			}
		}
		if !stopwatch.MatchString(s.Clock) {
			t.Errorf("%s: the clock reads %q, expected the time alone", name, s.Clock)
		}
	}
	if got.Running.State != "running" || got.Back.State != "thinking" || got.Batch.State != "thinking" || got.Thinking.State != "thinking" {
		t.Errorf("the state reads %q with a call out, %q with it back, %q after an edit batch, %q before any call",
			got.Running.State, got.Back.State, got.Batch.State, got.Thinking.State)
	}
	for _, stale := range []string{"Bash", "journalctl"} {
		if strings.Contains(got.Back.Top, stale) {
			t.Errorf("thinking after a call came back still names finished call %q: %q", stale, got.Back.Top)
		}
	}
	for _, stale := range []string{"Edit", "FirstTest.php", "SecondTest.php", "ThirdTest.php"} {
		if strings.Contains(got.Batch.Top, stale) {
			t.Errorf("thinking after a finished edit batch still names settled call %q: %q", stale, got.Batch.Top)
		}
	}
	if !strings.Contains(got.Batch.Top, "3") || got.BatchOpened != "7" {
		t.Errorf("finished edit batch lost its run badge or click target: top=%q opened=%q", got.Batch.Top, got.BatchOpened)
	}
	if !strings.HasPrefix(got.Batch.Clock, "0:1") {
		t.Errorf("finished edit batch clock reads %q, want 0:1x from the last call's end rather than 1:3x from batch start", got.Batch.Clock)
	}
	if got.Arg != "go test ./web/check/" {
		t.Errorf("the bar shows the command %q", got.Arg)
	}
	if got.Badges != 2 || got.Failed != 1 {
		t.Errorf("the bar carries %d badges, %d marked failed — expected the commands and the files, the read failed", got.Badges, got.Failed)
	}
	if got.Opened != "5" {
		t.Errorf("a badge of the bar opened the calls of run %q, expected the run going on", got.Opened)
	}
	c := got.Call
	if c.Tag != "BUTTON" || c.Nested || c.Label != "open the call Bash" || c.Text != "Bash go test ./web/check/" {
		t.Errorf("the call in the bar is %+v, expected a button of its own named after the call, its name and argument", c)
	}
	if got.Called != "5:6:0" {
		t.Errorf("a press on the call handed over %q, expected run 5 and the command at 6", got.Called)
	}
	if got.Old {
		t.Error("the bar still says only that the request is being handled")
	}
}

// The bar holds its parts in one order: the pulsing dot, the state, the
// clock, the call after a separator and the badges at the end — with a call
// out, with the last one back and before any call alike.
func TestTheBarAboveTheComposerHoldsItsPartsInOrder(t *testing.T) {
	got := seeNowBar(t)
	full := []string{"nowdot", "nowstate", "nowel", "nowsep", "nowcall", "nowchips"}
	thinking := []string{"nowdot", "nowstate", "nowel", "nowchips"}
	for name, s := range map[string]struct {
		nowShape
		order []string
	}{
		"a call out":            {got.Running, full},
		"the last call back":    {got.Back, thinking},
		"a finished edit batch": {got.Batch, thinking},
		"no call yet":           {got.Thinking, thinking},
	} {
		if strings.Join(s.Order, " ") != strings.Join(s.order, " ") {
			t.Errorf("%s: the line holds %v, expected %v", name, s.Order, s.order)
		}
	}
}

// The call the bar names opens itself on the screen of the conversation: the
// calls sheet of the run comes up on that very call, its arrow and the back
// gesture both lead to the list of the run with the sheet still open, and a
// sheet shut over another call and opened again from the bar starts on the
// bar's call. A badge of the bar opens the list, as it always has.
func TestTheCallInTheBarOpensItselfInTheCallsOfTheRun(t *testing.T) {
	type sheetSeen struct {
		Open  bool     `json:"open"`
		View  bool     `json:"view"`
		Title string   `json:"title"`
		Place string   `json:"place"`
		Rows  []string `json:"rows"`
	}
	var got struct {
		Call    sheetSeen `json:"call"`
		Asked   []string  `json:"asked"`
		Arrow   sheetSeen `json:"arrow"`
		Again   sheetSeen `json:"again"`
		Gesture sheetSeen `json:"gesture"`
		Badge   sheetSeen `json:"badge"`
		Shut    int       `json:"shut"`
		Error   string    `json:"error"`
	}
	runFixture(t, "nowcall.html", &got)
	if got.Error != "" {
		t.Fatalf("the fixture broke: %s", got.Error)
	}
	if c := got.Call; !c.Open || !c.View || c.Title != "Bash" || c.Place != "2 of 2" {
		t.Errorf("a press on the call in the bar opened %+v, expected the command, the second of two calls", c)
	}
	if strings.Join(got.Asked, ",") != "6:0" {
		t.Errorf("the call opened asked the host for %v, expected the command at 6", got.Asked)
	}
	list := []string{"thinking", "Read", "Bash"}
	for name, s := range map[string]sheetSeen{"its arrow": got.Arrow, "the back gesture": got.Gesture} {
		if !s.Open || s.View || s.Title != "Calls" || strings.Join(s.Rows, ",") != strings.Join(list, ",") {
			t.Errorf("%s over the call leads to %+v, expected the list of the run in the open sheet", name, s)
		}
	}
	if got.Shut != 0 {
		t.Errorf("the sheet shut over a call left %d entries of the history behind it: "+
			"the next swipe closes nothing", got.Shut)
	}
	if a := got.Again; !a.Open || !a.View || a.Title != "Bash" {
		t.Errorf("opened again from the bar after another call, the sheet shows %+v, expected the command", a)
	}
	if b := got.Badge; !b.Open || b.View || b.Title != "Calls" || strings.Join(b.Rows, ",") != strings.Join(list, ",") {
		t.Errorf("a badge of the bar opened %+v, expected the list of the run", b)
	}
}

// claude keeps a session on the stream busy while the agents it sent off work,
// long after its own turn ended. The bar then says that work — how many are at
// it and since when the first began — and opens its list, rather than counting
// a thought that ended with the answer or naming the last call of that answer.
// It holds the parts of the bar of a turn — the words, then the clock. With
// nothing the panel sees at work it says nothing; the header says the session
// waits on its agents rather than that it is answering.
func TestTheBarOfATurnThatEndedSaysTheAgentsAtWork(t *testing.T) {
	type waitShape struct {
		Order []string `json:"order"`
		Words string   `json:"words"`
		Clock string   `json:"clock"`
	}
	var got struct {
		WaitTop      string    `json:"waitTop"`
		WaitAll      string    `json:"waitAll"`
		WaitButton   bool      `json:"waitIsButton"`
		Wait         waitShape `json:"wait"`
		FlowsTop     string    `json:"flowsTop"`
		CommandsTop  string    `json:"commandsTop"`
		CommandsAll  string    `json:"commandsAll"`
		Commands     waitShape `json:"commands"`
		Opened       []string  `json:"opened"`
		None         string    `json:"none"`
		GoingTop     string    `json:"goingTop"`
		HeadOver     string    `json:"headOver"`
		HeadCommands string    `json:"headCommands"`
		HeadBusy     string    `json:"headBusy"`
		HeadWaiting  string    `json:"headWaiting"`
		ClaimWait    string    `json:"claimWait"`
		ClaimSeveral string    `json:"claimSeveral"`
		ClaimOwes    string    `json:"claimOwes"`
		ClaimQuiet   bool      `json:"claimQuiet"`
		ClaimWorking bool      `json:"claimWorking"`
		ClaimFuture  bool      `json:"claimFuture"`
		Error        string    `json:"error"`
	}
	runFixture(t, "waitbar.html", &got)
	if got.ClaimWait != "waits for review" || got.ClaimSeveral != "waits for review +1 · overdue 7m" || got.ClaimOwes != "owes lead · overdue 3m" {
		t.Errorf("claims say %q, %q, %q", got.ClaimWait, got.ClaimSeveral, got.ClaimOwes)
	}
	if !got.ClaimQuiet || !got.ClaimWorking || !got.ClaimFuture {
		t.Errorf("claim priority: quiet=%v working=%v future=%v", got.ClaimQuiet, got.ClaimWorking, got.ClaimFuture)
	}

	if got.Error != "" {
		t.Fatalf("the fixture broke: %s", got.Error)
	}
	for _, want := range []string{"2 agents working", "6:4"} {
		if !strings.Contains(got.WaitTop, want) {
			t.Errorf("the bar of a session waiting on its agents says %q, without %q", got.WaitTop, want)
		}
	}
	if got.Wait.Words != "2 agents working" || !stopwatch.MatchString(got.Wait.Clock) {
		t.Errorf("the bar of a session waiting on its agents says %q and %q, expected its words and the time alone",
			got.Wait.Words, got.Wait.Clock)
	}
	for _, stale := range []string{"thinking", "last call", "TaskStop"} {
		if strings.Contains(got.WaitAll, stale) {
			t.Errorf("the bar of a turn that ended still says %q: %q", stale, got.WaitAll)
		}
	}
	if !got.WaitButton {
		t.Error("the bar of the agents at work does not open their list")
	}
	if strings.Join(got.Wait.Order, " ") != "nowdot nowkind nowstate nowel" {
		t.Errorf("the bar holds %v, expected the dot, the icon, the words and the clock", got.Wait.Order)
	}
	if !strings.Contains(got.FlowsTop, "1 workflow running") {
		t.Errorf("with no agent at work and a workflow running the bar says %q", got.FlowsTop)
	}
	if !strings.Contains(got.CommandsTop, "1 command running") || !strings.Contains(got.CommandsTop, "2:3") {
		t.Errorf("with a background command running the bar says %q, want 1 command running and ~2:30", got.CommandsTop)
	}
	if got.Commands.Words != "1 command running" || !stopwatch.MatchString(got.Commands.Clock) ||
		strings.Join(got.Commands.Order, " ") != "nowdot nowkind nowstate nowel" {
		t.Errorf("commands bar shape reads %+v", got.Commands)
	}
	for _, stale := range []string{"thinking", "TaskStop"} {
		if strings.Contains(got.CommandsAll, stale) {
			t.Errorf("commands wait bar still shows %q: %q", stale, got.CommandsAll)
		}
	}
	if strings.Join(got.Opened, ",") != "agents,workflows,tasks" {
		t.Errorf("a tap on the bar opened %v, expected agents, workflows, then tasks", got.Opened)
	}
	if got.None != "" {
		t.Errorf("with nothing at work that the panel sees, the bar still stands: %s", got.None)
	}
	if !strings.Contains(got.GoingTop, "thinking") {
		t.Errorf("a turn going on no longer says it is thinking: %q", got.GoingTop)
	}
	// The header says the state in the words of the session's card.
	if got.HeadOver != "agents running" || got.HeadCommands != "commands running" || got.HeadBusy != "working" || got.HeadWaiting != "allow" {
		t.Errorf("the header says %q past the end of the turn, %q with a command running, %q in it, %q with a dialog open",
			got.HeadOver, got.HeadCommands, got.HeadBusy, got.HeadWaiting)
	}
}

// The same on the screen of the conversation: the collector marks a session
// on the stream whose turn is over, the screen hands the mark to the bar and
// the header, the counter under the composer counts the agents at work and not
// the one stopped, and a tap on the bar opens the list of the agents.
func TestTheConversationWaitingOnItsAgentsSaysSo(t *testing.T) {
	var got struct {
		Bar      string `json:"bar"`
		Word     string `json:"word"`
		Robots   string `json:"robots"`
		Sheet    string `json:"sheet"`
		SheetSub string `json:"sheetSub"`
		Error    string `json:"error"`
	}
	runFixture(t, "waitchat.html", &got)
	if got.Error != "" {
		t.Fatalf("the fixture broke: %s", got.Error)
	}
	if !strings.Contains(got.Bar, "2 agents working") || strings.Contains(got.Bar, "thinking") {
		t.Errorf("the bar above the composer says %q", got.Bar)
	}
	if got.Word != "agents running" {
		t.Errorf("the header says %q", got.Word)
	}
	if got.Robots != "2" {
		t.Errorf("the counter of agents says %q, expected the two at work", got.Robots)
	}
	if got.Sheet != "subagents" || !strings.Contains(got.SheetSub, "2 working") || !strings.Contains(got.SheetSub, "1 over") {
		t.Errorf("a tap on the bar opened %q (%q), expected the list of the agents", got.Sheet, got.SheetSub)
	}
}
