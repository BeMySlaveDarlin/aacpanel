package check

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestFeedsWireCodeCopy(t *testing.T) {
	files := srcFiles(t)

	for _, feed := range []string{"src/screens/chat/conversation.js", "src/screens/chat/subchat.js"} {
		src, ok := files[feed]
		if !ok {
			t.Fatalf("%s not found — the test is looking in the wrong place", feed)
		}
		if !strings.Contains(src, "codecopy.fromClick(event, toast)") {
			t.Errorf("%s: the feed does not call code copying — the button in the block is drawn but dead", feed)
		}
		if !strings.Contains(src, "codecopy.fromInline(event)") {
			t.Errorf("%s: the feed does not copy code in a line on a tap — the command the agent asks to run is to be selected by hand", feed)
		}
	}
}

func TestFeedListensToWake(t *testing.T) {
	files := srcFiles(t)
	src, ok := files["src/screens/chat/feedwindow.js"]
	if !ok {
		t.Fatal("src/screens/chat/feedwindow.js not found — the test is looking in the wrong place")
	}
	for _, want := range []struct{ code, harm string }{
		{`addEventListener("visibilitychange"`, "the feed will not learn the tab came back and stays with the state it had before sleep"},
		{"wakeNeeded(document.visibilityState", "the reconnect decision is made past the shared function"},
		{`removeEventListener("visibilitychange"`, "the listener outlives the chat and keeps raising the stream of a closed feed"},
	} {
		if !strings.Contains(src, want.code) {
			t.Errorf("the feed has no %s — %s", want.code, want.harm)
		}
	}
}

func TestOwnReplyKeepsLineBreaks(t *testing.T) {
	const mdFile = "src/md.js"
	md := srcFiles(t)[mdFile]
	if md == "" {
		t.Fatalf("no %s — the markup parser moved, the test is useless", mdFile)
	}
	body := jsBlock(t, mdFile, md, "export function render(")
	if !strings.Contains(body, "breaks") {
		t.Errorf("%s: render() cannot do hard line breaks — a person reply glues back into one paragraph", mdFile)
	}
	if !strings.Contains(paragraphLine(t, mdFile, body), "breaks") {
		t.Errorf("%s: the paragraph is built past the break flag — the lines glue back together with a space", mdFile)
	}
	if !strings.Contains(md, "<br") {
		t.Errorf("%s: a line break has nothing to become in the markup (there is no <br> at all)", mdFile)
	}

	const chatFile = "src/screens/chat.js"
	screen := screenSrc(t, chatFile)
	row := jsBlock(t, chatFile, screen, "export function Row(")
	if !regexp.MustCompile(`const mine = item\.role === "me"`).MatchString(row) {
		t.Fatalf("%s: the feed row does not tell a person reply apart — there is nobody to ask hard breaks for", chatFile)
	}
	// The words of a message are its text less the lines of the pictures drawn
	// over it, and they are what the bubble renders.
	if !regexp.MustCompile(`const said = [^;]*item\.text`).MatchString(row) ||
		!regexp.MustCompile(`render\(\s*said\s*,\s*\{\s*breaks:\s*mine\b`).MatchString(row) {
		t.Errorf("%s: the reply is rendered without hard breaks — three paragraphs become one again", chatFile)
	}
	mail := jsBlock(t, chatFile, screen, "function Letter(")
	if strings.Contains(mail, "breaks") {
		t.Errorf("%s: the mail asks for hard breaks — the rule about a person reply spread onto foreign markup", chatFile)
	}
}

func TestLocalReplyMatchesThroughAttachmentChip(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	screen := screenSrc(t, chatFile)

	if n := strings.Count(withoutComments(screen), "[Image #"); n != 1 {
		t.Errorf("%s: %d places know the attachment note instead of one — the parsing has to be shared", chatFile, n)
	}

	same := jsBlock(t, chatFile, screen, "export function sameReply(")
	if n := strings.Count(same, "bare("); n < 2 {
		t.Errorf("%s: sameReply() cleans one side out of two — what arrived and what was sent are compared as they are", chatFile)
	}

	if !strings.Contains(screen, "sameReply(item.text, local)") {
		t.Errorf("%s: the shown copy is cleared by something other than the shared parsing — the harness note will again disagree with what was typed", chatFile)
	}
	for _, was := range []string{"text === l.text", "text.includes(l.file)"} {
		if strings.Contains(screen, was) {
			t.Errorf("%s: clearing the copy compares the texts itself (%s) — a reply with an attachment never matches that way", chatFile, was)
		}
	}

	composer := jsBlock(t, chatFile, screen, "export function Composer(")
	if !strings.Contains(composer, "sent: body") {
		t.Errorf("%s: the composer does not remember what was sent apart from what is shown — there is nothing to compare the copy against", chatFile)
	}
}

func TestChatRunSurvivesHiddenItems(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	body := screenSrc(t, chatFile)

	list := regexp.MustCompile(`const HIDDEN = new Set\(\[([^\]]*)\]\)`).FindStringSubmatch(body)
	if list == nil {
		t.Fatalf("%s has no shared HIDDEN list of invisible roles: without it everyone decides on their own again where the run ends", chatFile)
	}
	roles := regexp.MustCompile(`"[a-z]+"`).FindAllString(list[1], -1)
	if len(roles) == 0 {
		t.Fatalf("the HIDDEN list in %s is empty: background command completions and artifact links will break the row again", chatFile)
	}

	for _, head := range []string{"function rows(", "function tail(", "function weld("} {
		block := jsBlock(t, chatFile, body, head)
		if !strings.Contains(block, "HIDDEN.has(") {
			t.Errorf("%s: %s does not ask HIDDEN — an invisible item between two calls breaks the row of chips again", chatFile, head)
		}
	}

	for _, head := range []string{"function tail(", "function weld("} {
		block := jsBlock(t, chatFile, body, head)
		for _, role := range roles {
			if strings.Contains(block, role) {
				t.Errorf("%s: %s knows the role %s on its own — there has to be one list of invisible roles, HIDDEN", chatFile, head, role)
			}
		}
	}

	for _, want := range []string{"const feed = weld(state.items)", "rows(feed)", "runCalls(feed,"} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: no %q — the row of chips and the call list under it count the run from different feeds", chatFile, want)
		}
	}
}

func TestWorkChipsOpenTheirOwnSection(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	body := screenSrc(t, chatFile)
	work := jsBlock(t, chatFile, body, "function Work(") +
		jsBlock(t, chatFile, body, "function AgentsChip(") +
		jsBlock(t, chatFile, body, "function WorkRefs(")

	// What the row draws is what matters here; counting over a list to put a
	// number on a chip is the row doing its job. So the markup is what is
	// looked at, not the arithmetic above it.
	for _, name := range []string{"function Work(", "function AgentsChip(", "function WorkRefs("} {
		block := jsBlock(t, chatFile, body, name)
		if at := strings.Index(block, "return html"); at >= 0 {
			block = block[at:]
		}
		if strings.Contains(block, ".map(") {
			t.Errorf("%s: the row under the composer draws the list inside itself again — it "+
				"expands in place and pushes the chat off the screen", chatFile)
		}
	}

	for _, kind := range []string{"tasks", "agents", "briefs"} {
		call := `onOpen({ kind: "` + kind + `" })`
		if n := strings.Count(work, call); n != 1 {
			t.Errorf("%s: the row under the composer holds %d occurrences of %q — every counter "+
				"has a section of its own, otherwise a tap on agents opens the shared list", chatFile, n, call)
		}
		if !strings.Contains(body, `"`+kind+`"`) {
			t.Errorf("%s: section %q opens from nowhere", chatFile, kind)
		}
	}

	commands := jsBlock(t, chatFile, body, "function CommandsSheet(")
	for _, kind := range []string{"arts", "workflows"} {
		if strings.Count(commands, `id: "`+kind+`"`) != 1 {
			t.Errorf("%s: commands do not name the %q section once", chatFile, kind)
		}
	}
	if !strings.Contains(commands, `if (row.kind === "work") return onWork({ kind: row.id })`) {
		t.Errorf("%s: a work command does not open its own section", chatFile)
	}

	for _, want := range []string{
		"const WORK_LISTS = new Set([",
		"WORK_LISTS.has(look.kind)",
		"<${WorkList}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s: no %q — the sheet will not tell a work list from the details", chatFile, want)
		}
	}

	lists := regexp.MustCompile(`const WORK_LISTS = new Set\(\[([^\]]*)\]\)`).FindStringSubmatch(body)
	if lists == nil {
		t.Fatalf("%s: the WORK_LISTS section list does not parse", chatFile)
	}
	names := jsBlock(t, chatFile, body, "const LOOK_NAMES = {")
	for _, quoted := range regexp.MustCompile(`"[a-z]+"`).FindAllString(lists[1], -1) {
		kind := strings.Trim(quoted, `"`)
		if !strings.Contains(names, kind+":") {
			t.Errorf("%s: section %q has no label in LOOK_NAMES — the sheet opens unnamed",
				chatFile, kind)
		}
	}
}

func TestChatFeedStaysAtBottomWhenItShrinks(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	src := screenSrc(t, chatFile)

	at := strings.Index(src, "new ResizeObserver(() => {")
	if at < 0 {
		t.Fatalf("%s: nobody watches the feed height — a growing composer and the phone "+
			"keyboard push the last entry under the edge again", chatFile)
	}
	tail := src[at:]
	end := strings.Index(tail, "\n    });")
	if end < 0 {
		t.Fatalf("%s: the end of the effect around the feed height observer is not visible — "+
			"there is nothing to check", chatFile)
	}
	effect := tail[:end]

	watch := regexp.MustCompile(`new ResizeObserver\(\(\) => \{([^}]*)\}\)`).FindStringSubmatch(effect)
	if watch == nil {
		t.Fatalf("%s: the feed height observer has an empty body: %s", chatFile, effect)
	}
	if !strings.Contains(watch[1], "stickRef.current") {
		t.Errorf("%s: the feed returns to the bottom without asking where the person stands — "+
			"someone reading the middle of the chat is yanked down by typing a reply: %s", chatFile, watch[1])
	}
	if !strings.Contains(watch[1], "scrollTop = box.scrollHeight") {
		t.Errorf("%s: shrinking the feed answers with nothing: %s", chatFile, watch[1])
	}
	if !strings.Contains(effect, "ro.observe(box)") {
		t.Errorf("%s: the height observer is created but attached to nothing", chatFile)
	}
	if !strings.Contains(src, "watchRef.current.disconnect()") {
		t.Errorf("%s: the observer of the previous box is never let go — it watches a node "+
			"nobody can see any more, while the box on the screen is watched by nobody", chatFile)
	}
	if !strings.Contains(src, "if (watchRef.current) watchRef.current.disconnect();\n    }, []);") {
		t.Errorf("%s: the feed observer is never disconnected — it outlives its screen", chatFile)
	}
}

func TestChatDropsPreviousSessionState(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	src := screenSrc(t, chatFile)

	const marker = "useDraftFiles("
	if !strings.Contains(src, marker) {
		t.Fatalf("%s: attachments are not keyed per conversation — a file from the previous "+
			"session goes into the new one together with the reply", chatFile)
	}
	draftFiles := jsBlock(t, chatFile, src, "export function useDraftFiles(")
	if !strings.Contains(draftFiles, "useEffect(() => {\n        setState(read(key));\n    }, [key]);") {
		t.Errorf("%s: useDraftFiles does not switch attachments on [key]", chatFile)
	}
	if !strings.Contains(src, "setLocal([]);") {
		t.Errorf("%s: unconfirmed replies of the previous session stay in the feed of the new one", chatFile)
	}

	tail := src[strings.Index(src, "setLocal([]);"):]
	deps := strings.Index(tail, "}, [name, id]);")
	if deps < 0 || deps > 600 {
		t.Errorf("%s: the reset is not tied to a change of [name, id] — on the desktop it never fires at all", chatFile)
	}
}

func TestChatViewOutlivesTheSessionSwitch(t *testing.T) {
	// The view is claude's to pick, and the reset on a session switch is the
	// conversation's: each is read where it lives.
	const claudeFile = "src/screens/chat/claude.js"
	const chatFile = "src/screens/chat/conversation.js"
	src := srcFiles(t)[chatFile]
	if src == "" {
		t.Fatalf("%s not found — the test is useless", chatFile)
	}

	if !strings.Contains(srcFiles(t)[claudeFile], "useViewPick(name,") {
		t.Errorf("%s: the layout is not taken from the session's own choice on the device — the choice is lost "+
			"on the very first move to a neighbouring chat", claudeFile)
	}

	end := strings.Index(src, "}, [name, id]);")
	if end < 0 {
		t.Fatalf("%s: there is no session switch effect — the test is useless", chatFile)
	}
	head := strings.LastIndex(src[:end], "useEffect(() => {")
	if head < 0 {
		t.Fatalf("%s: the reset on a session switch has no beginning", chatFile)
	}
	body := withoutComments(src[head:end])
	for _, bad := range []string{"pickView", "saveView", "setView", "setPick"} {
		if strings.Contains(body, bad) {
			t.Errorf("%s: the reset on a session switch touches the layout (%s) — the feed chosen for "+
				"a session lasts until the first move to a neighbouring chat", chatFile, bad)
		}
	}

	// SessionTools owns the sections once; both desktop entry points reuse
	// SessionTools directly, while phone card pies derive from sessionItems.
	tools := screenSrc(t, "src/screens/chat/sessiontools.js")
	if n := strings.Count(tools, "<${Sections}"); n != 1 {
		t.Errorf("the phone's tools sections are drawn in %d places, want one", n)
	}
	sectors := withoutComments(screenSrc(t, "src/screens/chat/sessionpie.js"))
	if !strings.Contains(sectors, "sessionItems({") {
		t.Error("the pie sectors no longer derive from the phone's session items")
	}
	if !strings.Contains(withoutComments(screenSrc(t, "src/screens/sessions/cardpie.js")), "sessionSectors({") {
		t.Error("src/screens/sessions/cardpie.js no longer uses the shared session sectors")
	}
	for _, path := range []string{"src/screens/chat/sessionbutton.js", "src/desktop/sessionmenu.js"} {
		if !strings.Contains(withoutComments(screenSrc(t, path)), "<${SessionTools}") {
			t.Errorf("%s no longer reuses SessionTools", path)
		}
	}
	if !strings.Contains(src, "<${SessionTools} ...${tools}") || !strings.Contains(src, "<${SessionButton} ...${tools}") {
		t.Errorf("%s: the two headers do not share the facts of the conversation", chatFile)
	}
}

func TestChatStreamIsKeyedByConversationNotSnapshot(t *testing.T) {
	const chatFile = "src/screens/chat.js"
	src := screenSrc(t, chatFile)

	at := strings.Index(src, "new EventSource(`/api/chat/stream")
	if at < 0 {
		t.Fatalf("%s: the feed stream is never opened — the test is useless", chatFile)
	}
	head := strings.LastIndex(src[:at], "useEffect(() => {")
	if head < 0 {
		t.Fatalf("%s: the feed stream is opened outside an effect", chatFile)
	}
	tail := strings.Index(src[at:], "\n    }, [")
	if tail < 0 {
		t.Fatalf("%s: the dependency array of the stream effect is not found", chatFile)
	}
	body := src[head : at+tail]
	rest := src[at+tail+len("\n    }, ["):]
	end := strings.Index(rest, "]")
	if end < 0 {
		t.Fatalf("%s: the dependency array of the stream effect is not closed", chatFile)
	}
	var deps []string
	for _, dep := range strings.Split(rest[:end], ",") {
		if dep = strings.TrimSpace(dep); dep != "" {
			deps = append(deps, dep)
		}
	}

	if contains("live", deps) {
		t.Errorf("%s: the stream effect depends on the live object — it is new on every agent "+
			"snapshot, and the stream will be reopened every fifteen seconds: %v", chatFile, deps)
	}
	for _, want := range []string{"name", "id"} {
		if !contains(want, deps) {
			t.Errorf("%s: the stream effect does not depend on %s — on a chat switch the stream "+
				"stays with the previous one: %v", chatFile, want, deps)
		}
	}
	if hit := regexp.MustCompile(`\blive\.`).FindString(withoutComments(body)); hit != "" {
		t.Errorf("%s: fields of live are read inside the stream effect — with live out of the "+
			"dependencies the closure sees the object as it was when the stream opened", chatFile)
	}
}

// The head says a session's state in the words of its card (sessions/state.js):
// a wait there is a waiting dot here, and the question is read before the work.
func TestChatHeadDotSeparatesBusyFromWaiting(t *testing.T) {
	src := screenSrc(t, "src/screens/chat/head.js")
	if !strings.Contains(src, `wait: "waiting"`) || !strings.Contains(src, `busy: "busy"`) {
		t.Fatal("the chat header does not tell a busy session from one waiting for an answer — " +
			"the dot does not say whether you are being called to the machine")
	}
	vocabulary := screenSrc(t, "src/screens/sessions/state.js")
	waits := strings.Index(vocabulary, `make("wait", "ask"`)
	busy := strings.Index(vocabulary, `make("busy", "work", "working")`)
	if waits < 0 || busy < 0 {
		t.Fatal("the vocabulary of states has no question or no work — the test guards the wrong place")
	}
	if waits > busy {
		t.Error("busy is checked before waiting: a session with an open question is marked " +
			"`busy` and shown as working — that is the answer inverted")
	}
	for _, file := range []string{"src/screens/chat.js", "src/screens/chat/deskhead.js"} {
		if !strings.Contains(screenSrc(t, file), "stateOf(live") {
			t.Errorf("%s draws the dot of the session without stateOf — two opinions of how it stands drift apart", file)
		}
	}
}

func TestChatTaskParamIsNotConversationID(t *testing.T) {
	const front = "src/screens/chat/look.js"
	src := srcFiles(t)[front]
	if src == "" {
		t.Fatalf("%s not found", front)
	}
	if !strings.Contains(stripComments(src), "/api/chat/task?${base}&task=") {
		t.Errorf("%s calls /api/chat/task with no task parameter — the service will not see the task", front)
	}

	raw, err := os.ReadFile(repoPath("cmd/aacpanel/chat.go"))
	if err != nil {
		t.Fatalf("chat handlers: %v", err)
	}
	body := withoutComments(string(raw))
	at := strings.Index(body, "func (s *Server) apiChatTask(")
	if at < 0 {
		t.Fatal("apiChatTask not found")
	}
	fn := body[at:]
	if end := strings.Index(fn, "\nfunc "); end > 0 {
		fn = fn[:end]
	}
	if !strings.Contains(fn, `Query().Get("task")`) {
		t.Errorf("apiChatTask does not read the task parameter")
	}
	if strings.Contains(fn, `Query().Get("id")`) {
		t.Errorf("apiChatTask reads id itself — the same parameter sessionUUID uses for the chat uuid")
	}
}

// The screen of a conversation is drawn again on every snapshot of the host
// and every state of the work, and a long conversation is hundreds of rows: a
// row is drawn again only when what it shows has changed. A snapshot and a
// state that change nothing in the feed draw no row and leave the field of the
// composer as it was fitted; an answer the stream brings again with more in it
// is drawn with what came, and it is the one row drawn; the field a send
// cleared is fitted to its empty words.
func TestARowIsDrawnAgainOnlyWhenItChanges(t *testing.T) {
	var got struct {
		Still struct {
			Feed, Rows, Fitted int
		} `json:"still"`
		Cleared struct {
			Value  string
			Fitted int
		} `json:"cleared"`
		ActRows struct {
			Arrival, Changed int
			Title            string
		}
		Rewritten struct {
			Said string
			Rows int
		} `json:"rewritten"`
	}
	runFixture(t, "feed.html", &got)
	if got.Still.Feed < 2 {
		t.Fatalf("the snapshot and the state drew the feed %d times — the case proves nothing", got.Still.Feed)
	}
	if got.Still.Rows != 0 {
		t.Errorf("a snapshot and a state that change nothing in the feed drew %d rows — "+
			"a long conversation is drawn whole on every snapshot of the host", got.Still.Rows)
	}
	if got.Still.Fitted != 0 {
		t.Errorf("a snapshot fitted the composer to its words %d times — a layout of the page for words that did not change", got.Still.Fitted)
	}
	if !strings.HasSuffix(got.Rewritten.Said, "And the deploy went out.") {
		t.Errorf("an answer the stream brought again with more in it reads %q — the row did not take what came", got.Rewritten.Said)
	}
	if got.Rewritten.Rows != 1 {
		t.Errorf("an answer brought again drew %d rows, want the one that changed", got.Rewritten.Rows)
	}
	if got.ActRows.Arrival != 0 || got.ActRows.Changed != 1 || got.ActRows.Title != "Read the router label" {
		t.Errorf("an act update drew unrelated rows or missed its card: %+v", got.ActRows)
	}
	if got.Cleared.Value != "" || got.Cleared.Fitted == 0 {
		t.Errorf("after a send the field holds %q and was fitted %d times — the cleared field keeps the height of what was sent",
			got.Cleared.Value, got.Cleared.Fitted)
	}
}
