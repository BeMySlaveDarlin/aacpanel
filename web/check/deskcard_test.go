package check

import (
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type deskCardSection struct {
	Name  string   `json:"name"`
	Waits string   `json:"waits"`
	Rows  []string `json:"rows"`
}

type deskCardFacts struct {
	Agent    string   `json:"agent"`
	Line4    string   `json:"line4"`
	More     []string `json:"more"`
	Badges   []string `json:"badges"`
	Ctx      string   `json:"ctx"`
	Account  string   `json:"account"`
	Readings []string `json:"readings"`
	Time     string   `json:"time"`
}

type deskCardRow struct {
	Name  string `json:"name"`
	Icons int    `json:"icons"`
}

type deskCardHead struct {
	Sub   string `json:"sub"`
	Agent string `json:"agent"`
	Place string `json:"place"`
}

type deskCardAction struct {
	Kind   string         `json:"kind"`
	Target string         `json:"target"`
	Params map[string]any `json:"params"`
}

type deskCard struct {
	Before      []deskCardSection `json:"before"`
	After       []deskCardSection `json:"after"`
	OrderBefore []string          `json:"orderBefore"`
	OrderAfter  []string          `json:"orderAfter"`
	GhostIn     []string          `json:"ghostIn"`
	Ghost       *struct {
		Section string `json:"section"`
		Head    string `json:"head"`
		Say     string `json:"say"`
	} `json:"ghost"`
	Says         map[string]string        `json:"says"`
	Runs         map[string][]string      `json:"runs"`
	SaysAfter    map[string]string        `json:"saysAfter"`
	Tones        map[string]string        `json:"tones"`
	Facts        map[string]deskCardFacts `json:"facts"`
	Bells        map[string]string        `json:"bells"`
	BellsVisited map[string]string        `json:"bellsVisited"`
	ColumnText   string                   `json:"columnText"`
	Rows         []deskCardRow            `json:"rows"`
	Pie          struct {
		Shift                                       struct{ Prevented, Opened bool }
		Prevented, Desk, Gate, ClosedAfter, Escaped bool
		Items                                       []string
		Plate                                       string
		Sent                                        []struct{ Kind, Target string }
	} `json:"pie"`
	Asked []string `json:"asked"`
	Shelf []struct {
		Name    string `json:"name"`
		Contour string `json:"contour"`
		When    string `json:"when"`
		About   string `json:"about"`
		Dot     bool   `json:"dot"`
		Resume  bool   `json:"resume"`
	} `json:"shelf"`
	ArchiveOpened int `json:"archiveOpened"`
	ShelfHead     struct {
		Title, Archive, Background, ProjectBackground string
	} `json:"shelfHead"`
	PickedClosed struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
	} `json:"pickedClosed"`
	Menu          []string         `json:"menu"`
	Opened        []deskCardAction `json:"opened"`
	ProjectOpened []deskCardAction `json:"projectOpened"`
	OpenClosed    *struct {
		Name string `json:"name"`
	} `json:"openClosed"`
	Resumed           []deskCardAction `json:"resumed"`
	PickedAfterResume int              `json:"pickedAfterResume"`
	WithPanel         deskCardHead     `json:"withPanel"`
	WithoutPanel      deskCardHead     `json:"withoutPanel"`
	PhoneWhen         string           `json:"phoneWhen"`
	Clock             int64            `json:"clock"`
	ProjectHead       struct {
		Name string `json:"name"`
		Tip  string `json:"tip"`
	} `json:"projectHead"`
	ProjectFold struct {
		Button, Expanded, Count, Waits                    string
		Before, Collapsed, Reopened, Order, Kept          []string
		GhostBefore, GhostHidden, GhostReopened, Neighbor bool
		ControlKeptFolded, ChildrenUnchanged              bool
		Remounted                                         struct {
			Closed, Neighbor bool
			Expanded         string
		}
	} `json:"projectFold"`
}

// The page is run once for all the tests below: each of them reads its own
// part of the same answer.
var deskCardRun struct {
	sync.Once
	got deskCard
	ok  bool
}

func runDeskCard(t *testing.T) deskCard {
	t.Helper()
	if chromeBinary() == "" {
		t.Skip("no Chrome on this machine: the fixture runs the components in a real engine")
	}
	// Parallel before the page runs: a test paused inside the run would hold
	// every other one waiting on it.
	parallel(t)
	deskCardRun.Do(func() {
		runWideFixture(t, "deskcard.html", &deskCardRun.got)
		deskCardRun.ok = true
	})
	if !deskCardRun.ok {
		t.Fatal("deskcard.html failed under Chrome — its error is reported by the test that ran it")
	}
	return deskCardRun.got
}

func TestTheProjectHeadingKeepsItsFullNameInATip(t *testing.T) {
	got := runDeskCard(t).ProjectHead
	const name = "browser-extension-release-automation"
	if got.Name != name || got.Tip != name {
		t.Errorf("the project heading reads %q with tip %q, want its full name %q in both", got.Name, got.Tip, name)
	}
}

func TestDeskProjectHeadingFoldsItsWholeBlock(t *testing.T) {
	got := runDeskCard(t).ProjectFold
	want := "aacpanel,aacpanel-review,aacpanel-run"
	if strings.Join(got.Before, ",") != want || !got.GhostBefore {
		t.Fatalf("the fixture did not open the project's sessions, child and run: %+v", got)
	}
	if got.Button != "BUTTON" || got.Expanded != "false" {
		t.Errorf("the project name is %q with aria-expanded=%q, expected a collapsed button", got.Button, got.Expanded)
	}
	if len(got.Collapsed) != 0 || !got.GhostHidden || !got.Neighbor || !got.ControlKeptFolded {
		t.Errorf("folding the project hid the wrong content or a control unfolded it: %+v", got)
	}
	if got.Count != "3 sessions" || got.Waits != "1 waiting for you" {
		t.Errorf("the collapsed heading says %q and %q, expected the live count and waiting mark", got.Count, got.Waits)
	}
	for _, name := range got.Order {
		if strings.HasPrefix(name, "aacpanel") {
			t.Errorf("the keyboard order includes the hidden session %q", name)
		}
	}
	if strings.Join(got.Reopened, ",") != want || !got.GhostReopened {
		t.Errorf("reopening lost an inner fold's state or the session being raised: %+v", got)
	}
	if len(got.Kept) != 32 || got.Kept[len(got.Kept)-1] != "p11" || !got.ChildrenUnchanged {
		t.Errorf("project folds were not kept in their own bounded list: %+v", got)
	}
	if !got.Remounted.Closed || !got.Remounted.Neighbor || got.Remounted.Expanded != "false" {
		t.Errorf("remounting forgot the collapsed project or hid its neighbor: %+v", got.Remounted)
	}
}

// The live sessions of a contour keep their places whatever they do: they
// stand in blocks of their projects in the order of the project map, each
// under the heading of its project, a project of one session as well; the
// sessions no project holds after them with no heading, and the arrow keys
// go down the contour shown in that order. A session being raised stands in the
// block of its project, under its heading, at the place the project has in
// the map. The collector lists the
// sessions by how full they are, which changes by the minute; a place that
// followed it would move every time the person looked, and the eye and the
// arrow keys would lose the session they were on.
func TestDeskColumnKeepsItsPlacesWhateverTheSessionsDo(t *testing.T) {
	got := runDeskCard(t)

	want := []deskCardSection{
		{Name: "personal", Rows: []string{"# aacpanel · Side", "aacpanel", "# person · Side", "person", "# helios · Host", "helios", "scratch"}},
		{Name: "Globex Group", Rows: []string{"# shop · SHOP", "shop", "# shop-admin · SHOP", "# api · Platform", "api", "acme-fingerprint-rotation-review"}},
	}
	check := func(when string, sections []deskCardSection) {
		if len(sections) != len(want) {
			t.Fatalf("%s: the column shows %d contours: %+v", when, len(sections), sections)
		}
		for i, sec := range sections {
			if sec.Name != want[i].Name || strings.Join(sec.Rows, ",") != strings.Join(want[i].Rows, ",") {
				t.Errorf("%s: contour %q stands as %v, expected %q as %v — the places follow the map, not the state",
					when, sec.Name, sec.Rows, want[i].Name, want[i].Rows)
			}
		}
	}
	check("at first", got.Before)
	check("a minute later, every state changed", got.After)
	if want := "aacpanel,person,helios,scratch|shop,api,acme-fingerprint-rotation-review"; strings.Join(got.OrderBefore, "|") != want ||
		strings.Join(got.OrderAfter, "|") != want {
		t.Errorf("the arrow keys of the shell go %q, then %q on the tabs of the two contours — expected the places the column shows, before and after: %q",
			got.OrderBefore, got.OrderAfter, want)
	}
	if got.Ghost == nil || got.Ghost.Section != "Globex Group" || got.Ghost.Head != "shop-admin" || got.Ghost.Say != "starting" ||
		strings.Join(got.GhostIn, ",") != "Globex Group" {
		t.Errorf("the console being raised stands as %+v on the tabs %v: under the tab of its project's contour alone, saying it starts",
			got.Ghost, got.GhostIn)
	}
}

// A card says how its session stands in the words of the phone, with what
// runs right after the state's word; a call the person has not come for
// makes the card wait as a question does. A card that waits for the person
// is counted in the heading of its contour.
func TestDeskRowSaysTheStateInThePhonesWords(t *testing.T) {
	got := runDeskCard(t)

	for name, want := range map[string]string{
		"person":   "asks Palette · 2 questions",
		"aacpanel": "working",
		"api":      "allow",
		"shop":     "called you",
		"helios":   "idle",
	} {
		if got.Says[name] != want {
			t.Errorf("%s says %q, expected %q", name, got.Says[name], want)
		}
	}
	for name, want := range map[string]string{
		"aacpanel": "2 subagents running",
		"shop":     "1 subagents running,1 observers watching",
		"helios":   "",
	} {
		if strings.Join(got.Runs[name], ",") != want {
			t.Errorf("%s counts %v running, expected %q", name, got.Runs[name], want)
		}
	}
	if got.SaysAfter["aacpanel"] != "asks Scope" || got.SaysAfter["person"] != "idle" {
		t.Errorf("after the change the cards say %v", got.SaysAfter)
	}
	for _, dead := range []string{"handling the request", "waiting for a message", "waiting for an answer to a question", "answering"} {
		if strings.Contains(got.ColumnText, dead) {
			t.Errorf("the column still says %q — the state is said in the words of the phone", dead)
		}
	}
	if got.Tones["person"] != "wait" || got.Tones["aacpanel"] != "busy" || got.Tones["helios"] != "idle" || got.Tones["shop"] != "wait" {
		t.Errorf("the cards carry tones %v", got.Tones)
	}
	if got.Before[0].Waits != "1" || got.Before[1].Waits != "2" {
		t.Errorf("the headings count %q and %q waiting, expected one and two", got.Before[0].Waits, got.Before[1].Waits)
	}
}

// Under the state a card says who runs the session, in the hue of its agent,
// on which model at which effort, and how often it was compacted, in words;
// its settings stand in their places on every card — the mode, where it
// lives, its cap, Remote Control, a worktree, an off one dimmed in its place —
// and the share of its context closes them.
func TestDeskRowTellsWhatTheSessionRunsOn(t *testing.T) {
	got := runDeskCard(t)

	for name, want := range map[string]struct{ line4, more, badges, ctx string }{
		"aacpanel": {"Claude Opus 5.5 Extra", "2 compactions", "Auto|stream|no cap|RC|worktree off", "42%"},
		"api":      {"Claude Opus 5.5 Extra", "", "Plan|stream|no cap|RC off|worktree off", "37%"},
		"shop":     {"Claude Opus 5.5 Extra", "", "Bypass|stream|no cap|RC off|worktree off", "26%"},
		"helios":   {"Claude Opus 5.5 Extra", "", "Auto|stream|no cap|RC|worktree off", "10%"},
		"scratch":  {"Claude Opus 5.5 Extra", "", "Auto|tmux|no cap|RC off|worktree off", "5%"},
	} {
		f := got.Facts[name]
		if f.Line4 != want.line4 || strings.Join(f.More, ",") != want.more || strings.Join(f.Badges, "|") != want.badges || f.Ctx != want.ctx {
			t.Errorf("%s reads %q %v %v %q, expected %q %q %q %q", name, f.Line4, f.More, f.Badges, f.Ctx,
				want.line4, want.more, want.badges, want.ctx)
		}
		if f.Agent != "claude" {
			t.Errorf("%s: the line opens with a word painted as %q's, expected the word of its agent, claude", name, f.Agent)
		}
	}
}

// A live card carries no controls: at a desk a right click opens the unified
// SessionTools list, and an item does what it says through the gate. Shift
// keeps the browser's menu, Escape takes the list down, and a new session in a
// project is the plus of its heading.
func TestDeskCardsOpenTheirPieOnARightClick(t *testing.T) {
	got := runDeskCard(t)

	if len(got.Rows) < 7 {
		t.Fatalf("the column shows %d live cards: %+v", len(got.Rows), got.Rows)
	}
	for _, row := range got.Rows {
		if row.Icons != 0 {
			t.Errorf("%s has %d controls on the card, expected none: they are in its right-click list", row.Name, row.Icons)
		}
	}
	p := got.Pie
	if p.Shift.Prevented || p.Shift.Opened {
		t.Errorf("a right click with Shift took the browser's menu away (%v) or opened the list (%v)", p.Shift.Prevented, p.Shift.Opened)
	}
	if !p.Prevented || !p.Desk {
		t.Fatalf("a right click on the card opened no SessionTools list: prevented %v, desk %v", p.Prevented, p.Desk)
	}
	joined := strings.Join(p.Items, ",")
	for _, want := range []string{"Open", "Pin the group", "Pause…", "Rename…", "Reset context", "Stop the turn", "Restart the session", "Close the session"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the SessionTools list of aacpanel misses %q in %v", want, p.Items)
		}
	}
	if !p.Gate || len(p.Sent) != 1 || p.Sent[0].Kind != "session.restart" || p.Sent[0].Target != "aacpanel" || !p.ClosedAfter {
		t.Errorf("Restart in the list went through the gate %v, sent %+v, closed the list %v: expected one confirmed session.restart of aacpanel",
			p.Gate, p.Sent, p.ClosedAfter)
	}
	if !p.Escaped {
		t.Error("Escape left the SessionTools list of the desk open")
	}
}

// The plus in the heading of a contour starts a new session in a project of
// its map: the projects drop from it grouped as the map groups them, the home
// project left out while the home session lives, and a press sends the same
// action the projects panel does, addressed by the id of the map entry. The
// plus in the heading of a project of one session sends the same action for
// that project.
func TestDeskContourHeadingStartsASession(t *testing.T) {
	got := runDeskCard(t)

	if want := "[Side],aacpanel live,person live,blog"; strings.Join(got.Menu, ",") != want {
		t.Errorf("the plus of personal offers %v, expected %s", got.Menu, want)
	}
	if len(got.Opened) != 1 || got.Opened[0].Kind != "session.open" || got.Opened[0].Target != "blog" {
		t.Fatalf("a press on blog sent %+v, expected one session.open", got.Opened)
	}
	if id, ok := got.Opened[0].Params["project"].(float64); !ok || int(id) != 13 {
		t.Errorf("the new session is addressed as %+v, expected the project of the map by its id", got.Opened[0].Params)
	}
	if len(got.ProjectOpened) != 1 || got.ProjectOpened[0].Kind != "session.open" || got.ProjectOpened[0].Target != "person" {
		t.Fatalf("a press on the plus of person sent %+v, expected one session.open", got.ProjectOpened)
	}
	if id, ok := got.ProjectOpened[0].Params["project"].(float64); !ok || int(id) != 12 {
		t.Errorf("the session of the project's heading is addressed as %+v, expected project 12 by its id", got.ProjectOpened[0].Params)
	}
}

func TestDeskShelfHeadingMatchesProjectGroups(t *testing.T) {
	got := runDeskCard(t)
	head := got.ShelfHead
	if head.Title != "archive" || head.Archive != "the archive" {
		t.Errorf("the closed heading reads %q with archive link %q", head.Title, head.Archive)
	}
	if head.Background == "" || head.Background == "rgba(0, 0, 0, 0)" || head.Background != head.ProjectBackground {
		t.Errorf("the closed heading has background %q, expected the project band %q", head.Background, head.ProjectBackground)
	}
	if got.ArchiveOpened != 1 {
		t.Errorf("the heading's archive link opened it %d times", got.ArchiveOpened)
	}
}

// The closed conversations of the contour shown stand inside their project
// blocks: one request for the contour, by the id of its entry, newest first,
// dropping conversations where nothing was said; each a card of the live
// skeleton, dimmed, with its name, what it was about and how long ago — no
// contour, the tab says it — and the bar of its edge drawn as the peak it
// reached rather than a fill. The time and Resume are on every card. The
// archive is a press away.
func TestDeskShelfHoldsTheClosedConversations(t *testing.T) {
	got := runDeskCard(t)

	if len(got.Asked) != 2 || !strings.Contains(got.Asked[0], "contour=3") || strings.Contains(got.Asked[0], "contour=1") ||
		!strings.Contains(got.Asked[1], "contour=1") || strings.Contains(got.Asked[1], "contour=3") {
		t.Fatalf("the shelf asked %v on the tabs of personal and Globex — once a tab, for its contour alone", got.Asked)
	}
	var names []string
	for _, row := range got.Shelf {
		names = append(names, row.Name)
	}
	if strings.Join(names, ",") != "person-e8,career,shop-admin" {
		t.Errorf("the contour closed cards hold %v, expected spoken conversations in their project blocks, empty ones dropped, "+
			"and none of a name a live session holds: the closed person is the live person's earlier conversation", names)
	}
	if len(got.Shelf) == 3 {
		first, last := got.Shelf[0], got.Shelf[2]
		for _, row := range got.Shelf {
			if row.Contour != "" {
				t.Errorf("%s on the shelf names the contour %q — the shelf holds the contour of its tab alone", row.Name, row.Contour)
			}
		}
		if !spokeAgo(first.When, time.UnixMilli(got.Clock), 70*time.Minute) || !spokeAgo(last.When, time.UnixMilli(got.Clock), 26*time.Hour) || !strings.Contains(last.About, "move the report exports") {
			t.Errorf("the shelf says %q and %q, %q", first.When, last.When, last.About)
		}
		for _, row := range got.Shelf {
			if row.Dot {
				t.Errorf("%s on the shelf has a bar of a fill — a closed conversation shows the peak it reached", row.Name)
			}
			if !row.Resume || row.When == "" {
				t.Errorf("%s on the shelf has Resume %v and the time %q", row.Name, row.Resume, row.When)
			}
		}
	}
	if got.ArchiveOpened != 1 {
		t.Errorf("the way to the archive opened it %d times", got.ArchiveOpened)
	}
	if got.PickedClosed.Name != "shop-admin" || got.PickedClosed.ID != "c-shop-admin" || !got.PickedClosed.Archived {
		t.Errorf("a press on a closed conversation opened %+v", got.PickedClosed)
	}
	if got.OpenClosed == nil || got.OpenClosed.Name != "shop-admin" {
		t.Errorf("the open closed conversation stands as %+v", got.OpenClosed)
	}
	if len(got.Resumed) != 1 || got.Resumed[0].Kind != "session.resume" || got.Resumed[0].Params["session"] != "c-shop-admin" {
		t.Errorf("Resume sent %+v", got.Resumed)
	}
	if got.PickedAfterResume != 1 {
		t.Errorf("Resume also opened the conversation: %d picks", got.PickedAfterResume)
	}
}

// The header of a conversation on the wide screen says, under the name, who
// runs the session on which model, the state, the share and the path, with
// the right panel open or without it.
func TestDeskChatHeaderSaysWhatTheSessionRunsOn(t *testing.T) {
	got := runDeskCard(t)

	for label, head := range map[string]deskCardHead{"with the right panel": got.WithPanel, "without it": got.WithoutPanel} {
		if !strings.HasPrefix(head.Sub, "Claude · Opus 5.5 · working · 26% ·") || head.Agent != "claude" {
			t.Errorf("%s the line under the name reads %q, opened by a word painted as %q's: the agent, the model, the state, the share, the path",
				label, head.Sub, head.Agent)
		}
		if !strings.Contains(head.Place, "RC") {
			t.Errorf("%s the session button reads %q", label, head.Place)
		}
	}
	if !strings.Contains(got.WithoutPanel.Sub, "~/Projects/Globex/shop") {
		t.Errorf("the path reads %q", got.WithoutPanel.Sub)
	}
}

// The time of a closed conversation is the local date and time it last spoke,
// in digits, not a date in the words of the browser's locale.
func TestClosedConversationTimeIsADate(t *testing.T) {
	got := runDeskCard(t)
	if !spokeAgo(got.PhoneWhen, time.UnixMilli(got.Clock), 125*time.Minute) || regexp.MustCompile(`\p{Cyrillic}`).MatchString(got.PhoneWhen) {
		t.Errorf("a closed conversation on the phone reads %q, expected the local date and time 125 minutes ago", got.PhoneWhen)
	}
}

// spokeAgo reports whether a closed card's time is the local "19.11 12:05" of
// that long before the fixture's clock, with the year outside the current one.
// The fixture's clock, not the test's: a result is read well after the page
// that drew it.
func spokeAgo(when string, clock time.Time, ago time.Duration) bool {
	at := clock.Add(-ago)
	layout := "02.01 15:04"
	if at.Year() != time.Now().Year() {
		layout = "02.01.2006 15:04"
	}
	return when == at.Format(layout)
}

// A session that called the person waits on its card until its conversation
// has been on screen: the state's word says the call, on no other card, and
// the card is quiet again once the person has been there and come back,
// before the host says so.
func TestDeskRowRingsUntilTheSessionIsOpened(t *testing.T) {
	got := runDeskCard(t)
	said, ok := got.Bells["shop"]
	if len(got.Bells) != 1 || !ok {
		t.Fatalf("the cards saying a call are %v, wanted the one session that called", got.Bells)
	}
	if said != "called you" {
		t.Errorf("the card says %q, wanted the call", said)
	}
	if len(got.BellsVisited) != 0 {
		t.Errorf("the conversation of the session was on screen, and the column still says the call: %v", got.BellsVisited)
	}
}

// At a desk the account follows the name on its line, and the session's
// memory and CPU close the state's line where the time of the state stands
// on a phone: no live card of the column says a time.
func TestDeskCardStandsTheAccountByTheNameAndTheReadingsAtTheLineEnd(t *testing.T) {
	got := runDeskCard(t)
	card := got.Facts["aacpanel"]
	if card.Account != "personal" {
		t.Errorf("the account on the line of the name reads %q, wanted personal", card.Account)
	}
	if strings.Join(card.Readings, " ") != "216M 0%" {
		t.Errorf("the end of the state's line reads %q, wanted the memory and CPU of the session", card.Readings)
	}
	for name, f := range got.Facts {
		if f.Time != "" {
			t.Errorf("the live card of %s says a time %q", name, f.Time)
		}
	}
}
