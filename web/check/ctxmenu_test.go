package check

import (
	"reflect"
	"strings"
	"testing"
)

// The shells own the host so a shared screen never nests another menu host.
// Phone objects opt into a held press; ordinary context menus stay native.
func TestOnlyTheShellsMountTheMenuHost(t *testing.T) {
	files := srcFiles(t)
	var hosts []string
	for _, path := range sortedKeys(files) {
		if strings.Contains(stripComments(files[path]), "<${MenuHost}") {
			hosts = append(hosts, path)
		}
	}
	if !reflect.DeepEqual(hosts, []string{"src/desktop/shell.js", "src/mobile/shell.js"}) {
		t.Errorf("the menu host is mounted in %v — expected the two shells", hosts)
	}
}

type ctxItem struct {
	Note string `json:"note"`
	Tip  string `json:"tip"`
	Off  bool   `json:"off"`
}

type ctxSent struct {
	Kind   string         `json:"kind"`
	Target string         `json:"target"`
	Params map[string]any `json:"params"`
}

type ctxNative struct {
	Prevented bool `json:"prevented"`
	Menu      bool `json:"menu"`
}

type ctxMenu struct {
	Layers  layersSeen `json:"layers"`
	AtPoint struct {
		Prevented bool   `json:"prevented"`
		Label     string `json:"label"`
		Focus     string `json:"focus"`
	} `json:"atPoint"`
	Lists       map[string][]string `json:"lists"`
	About       map[string]*ctxItem `json:"about"`
	TipShown    string              `json:"tipShown"`
	DimmedPress struct {
		Open bool `json:"open"`
		Sent int  `json:"sent"`
	} `json:"dimmedPress"`
	Escape struct {
		Open     bool `json:"open"`
		FocusRow bool `json:"focusRow"`
	} `json:"escape"`
	Outside struct {
		Open     bool `json:"open"`
		FocusRow bool `json:"focusRow"`
	} `json:"outside"`
	Elsewhere struct {
		Prevented bool   `json:"prevented"`
		Label     string `json:"label"`
		Count     int    `json:"count"`
	} `json:"elsewhere"`
	Chosen struct {
		Open     bool   `json:"open"`
		Picked   string `json:"picked"`
		FocusRow bool   `json:"focusRow"`
	} `json:"chosen"`
	Gone  map[string]bool `json:"gone"`
	Stays struct {
		Open     bool `json:"open"`
		Scrolled int  `json:"scrolled"`
	} `json:"stays"`
	Native   map[string]ctxNative `json:"native"`
	Keyboard struct {
		Prevented bool     `json:"prevented"`
		First     string   `json:"first"`
		Walk      []string `json:"walk"`
		Leaked    []string `json:"leaked"`
		Enter     struct {
			Open     bool   `json:"open"`
			Picked   string `json:"picked"`
			FocusRow bool   `json:"focusRow"`
		} `json:"enter"`
		Digit struct {
			Digit int    `json:"digit"`
			Log   string `json:"log"`
			Open  bool   `json:"open"`
		} `json:"digit"`
	} `json:"keyboard"`
	ScratchAsking struct {
		List []string `json:"list"`
		Move *ctxItem `json:"move"`
	} `json:"scratchAsking"`
	Moved              *ctxSent       `json:"moved"`
	Resumed            *ctxSent       `json:"resumed"`
	ResumedByButton    *ctxSent       `json:"resumedByButton"`
	ArchiveNew         *ctxSent       `json:"archiveNew"`
	ArchiveNewByButton *ctxSent       `json:"archiveNewByButton"`
	ProjectNew         *ctxSent       `json:"projectNew"`
	ProjectNewByButton *ctxSent       `json:"projectNewByButton"`
	Settings           map[string]int `json:"settings"`
	LoneSettings       map[string]int `json:"loneSettings"`
	SettingsStart      map[string]int `json:"settingsStart"`
	Terminal           *struct {
		ID    string `json:"id"`
		Place string `json:"place"`
	} `json:"terminal"`
	Copied       []string `json:"copied"`
	CodexCopied  []string `json:"codexCopied"`
	CodexRestart *ctxSent `json:"codexRestart"`
	Rename       struct {
		Value    string `json:"value"`
		Menu     bool   `json:"menu"`
		FocusRow bool   `json:"focusRow"`
	} `json:"rename"`
	Restarted   *ctxSent `json:"restarted"`
	Detached    *ctxSent `json:"detached"`
	DetachTitle string   `json:"detachTitle"`
	Stood       []struct {
		Choices []string `json:"choices"`
		Sent    ctxSent  `json:"sent"`
	} `json:"stood"`
	ClosedByMenu    *ctxSent              `json:"closedByMenu"`
	Ends            map[string][]*ctxItem `json:"ends"`
	Stopped         *ctxSent              `json:"stopped"`
	StoppedByButton *ctxSent              `json:"stoppedByButton"`
	Started         *ctxSent              `json:"started"`
	StartedByButton *ctxSent              `json:"startedByButton"`
	StackFacts      []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"stackFacts"`
	PlayIcon struct {
		Danger bool `json:"danger"`
		Play   bool `json:"play"`
	} `json:"playIcon"`
	Logs           []string `json:"logs"`
	Downed         *ctxSent `json:"downed"`
	DownedByButton *ctxSent `json:"downedByButton"`
	Narrow         struct {
		Width     int  `json:"width"`
		Prevented bool `json:"prevented"`
		Menu      bool `json:"menu"`
	} `json:"narrow"`
	WideFrame struct {
		Width     int  `json:"width"`
		Prevented bool `json:"prevented"`
	} `json:"wideFrame"`
	ArchiveNewOn []struct {
		Name string `json:"name"`
		Menu bool   `json:"menu"`
		Plus bool   `json:"plus"`
	} `json:"archiveNewOn"`
	Modal struct {
		NonModalScrim     bool `json:"nonModalScrim"`
		Scrim             bool `json:"scrim"`
		HoleMatchesOpen   bool `json:"holeMatchesOpen"`
		AfterWheel        bool `json:"afterWheel"`
		AfterScroll       bool `json:"afterScroll"`
		ScrollMoved       bool `json:"scrollMoved"`
		HoleMovedOnScroll bool `json:"holeMovedOnScroll"`
		HoleTracksScroll  bool `json:"holeTracksScroll"`
		AfterOffscreen    bool `json:"afterOffscreen"`
		OffscreenScrim    bool `json:"offscreenScrim"`
		OffscreenNoHole   bool `json:"offscreenNoHole"`
		AfterRebuild      bool `json:"afterRebuild"`
		RebuildMoved      bool `json:"rebuildMoved"`
		RebuildHoleTracks bool `json:"rebuildHoleTracks"`
		AfterBlur         bool `json:"afterBlur"`
		AfterResize       bool `json:"afterResize"`
		AfterEscape       struct {
			Open     bool `json:"open"`
			Scrim    bool `json:"scrim"`
			FocusRow bool `json:"focusRow"`
		} `json:"afterEscape"`
		DimClick struct {
			Open     bool `json:"open"`
			Scrim    bool `json:"scrim"`
			Leaked   int  `json:"leaked"`
			FocusRow bool `json:"focusRow"`
		} `json:"dimClick"`
		DirectClick struct {
			Open   bool `json:"open"`
			Leaked int  `json:"leaked"`
		} `json:"directClick"`
		AfterCloseClickWorks bool `json:"afterCloseClickWorks"`
		AfterCardRemoved     struct {
			Open  bool `json:"open"`
			Scrim bool `json:"scrim"`
		} `json:"afterCardRemoved"`
		ResizePlace struct {
			Open    bool `json:"open"`
			Inside  bool `json:"inside"`
			Shifted bool `json:"shifted"`
		} `json:"resizePlace"`
	} `json:"modal"`
}

func ctxMenuPage(t *testing.T) ctxMenu {
	t.Helper()
	var got ctxMenu
	runWideFixture(t, "ctxmenu.html", &got)
	return got
}

// A right click opens the menu of what it was made on. Escape, a press
// outside and the item chosen take it down, each giving the focus back to the
// row, and so do a wheel, a scroll that moves the row and the window left or
// resized, while a scroll elsewhere leaves it; a right click elsewhere opens
// the menu of what it was made on.
func TestTheRightClickMenuOpensAndGoesAway(t *testing.T) {
	got := ctxMenuPage(t)

	at := got.AtPoint
	if !at.Prevented || at.Label != "session aacpanel" {
		t.Fatalf("a right click on a session row opened %q (browser menu kept: %v) — the panel's menu is not there", at.Label, !at.Prevented)
	}
	if at.Focus != "Open" {
		t.Errorf("the menu opens with %q in focus, expected the first item that can be pressed, Open", at.Focus)
	}

	if got.Escape.Open || !got.Escape.FocusRow {
		t.Errorf("Escape: menu still open %v, focus back on the row %v", got.Escape.Open, got.Escape.FocusRow)
	}
	if got.Outside.Open || !got.Outside.FocusRow {
		t.Errorf("a press outside: menu still open %v, focus back on the row %v", got.Outside.Open, got.Outside.FocusRow)
	}
	for _, by := range []string{"wheel", "scroll", "blur", "resize"} {
		if !got.Gone[by] {
			t.Errorf("the menu stayed through a %s: the page moved or left from under it", by)
		}
	}
	if got.Stays.Scrolled == 0 {
		t.Fatal("the panel at the right did not scroll: the case of a scroll elsewhere proves nothing")
	}
	if !got.Stays.Open {
		t.Error("a scroll of the panel at the right took down the menu of a row it did not move: " +
			"a feed that follows what the model writes would take every menu down")
	}
	if got.Chosen.Open || got.Chosen.Picked != "helios" || !got.Chosen.FocusRow {
		t.Errorf("choosing Open: menu still open %v, opened %q (expected helios), focus back on the row %v",
			got.Chosen.Open, got.Chosen.Picked, got.Chosen.FocusRow)
	}

	e := got.Elsewhere
	if !e.Prevented || e.Label != "session helios" || e.Count != 1 {
		t.Errorf("a right click on another row while the menu stood: %q, %d menus — expected one, of helios", e.Label, e.Count)
	}
}

// The browser keeps its own menu with Shift held, in a field, in an editable
// block, in a terminal, over a selection made inside the object, on an
// object that has no menu, and on a screen narrower than the shell; the same
// object without any of these, and the same frame made wide, are the panel's.
func TestTheBrowserKeepsItsMenuWhereThePanelHasNothingBetter(t *testing.T) {
	got := ctxMenuPage(t)
	for _, name := range []string{"shift", "input", "editable", "terminal", "selection", "noMenu"} {
		n, ok := got.Native[name]
		if !ok {
			t.Fatalf("the page did not try %s", name)
		}
		if n.Prevented || n.Menu {
			t.Errorf("%s: the right click was taken (prevented %v, menu %v) — the browser's own menu belongs there", name, n.Prevented, n.Menu)
		}
	}
	if ctl := got.Native["control"]; !ctl.Prevented || !ctl.Menu {
		t.Errorf("the same object with nothing selected opened no menu (%+v): the cases above prove nothing", ctl)
	}
	if got.Narrow.Width >= 1100 {
		t.Fatalf("the narrow frame is %d px wide — it is not narrower than the shell", got.Narrow.Width)
	}
	if got.Narrow.Prevented || got.Narrow.Menu {
		t.Errorf("a %d px screen took the right click (prevented %v, menu %v)", got.Narrow.Width, got.Narrow.Prevented, got.Narrow.Menu)
	}
	if !got.WideFrame.Prevented {
		t.Errorf("the frame made %d px wide still leaves the right click to the browser: the narrow case proves nothing", got.WideFrame.Width)
	}
}

// The menu key and Shift+F10 come as a contextmenu at the middle of the
// focused row with button -1 and open the menu of the row; the arrows go
// round it, Home and End to its ends, Enter presses the
// item in focus and a digit the item of its number.
func TestTheKeyboardOpensTheMenuOfTheRow(t *testing.T) {
	got := ctxMenuPage(t)
	k := got.Keyboard
	if !k.Prevented {
		t.Fatal("the menu key left the browser's menu: the keyboard has no menu of the panel")
	}
	if k.First != "Open" {
		t.Errorf("the keyboard's menu opens with %q in focus, expected Open", k.First)
	}
	want := []string{"Terminal of the project", "Restart the session", "Terminal of the project", "Copy the resume command", "Open", "Open", "Copy the resume command"}
	if !reflect.DeepEqual(k.Walk, want) {
		t.Errorf("Down, Down, Up, End, Down, Home, Up went %q\nexpected %q", k.Walk, want)
	}
	if len(k.Leaked) > 0 {
		t.Errorf("the keys %q went past the open menu to the page: an arrow there is the next session, Escape the panel at the right", k.Leaked)
	}
	if k.Enter.Open || k.Enter.Picked != "aacpanel" || !k.Enter.FocusRow {
		t.Errorf("Enter on Open: menu still open %v, opened %q, focus back on the row %v", k.Enter.Open, k.Enter.Picked, k.Enter.FocusRow)
	}
	if k.Digit.Digit < 1 || k.Digit.Digit > 9 {
		t.Fatalf("Logs is item %d — beyond the digits", k.Digit.Digit)
	}
	if k.Digit.Open || k.Digit.Log != "shop-db" {
		t.Errorf("the digit %d of Logs opened %q, menu still open %v", k.Digit.Digit, k.Digit.Log, k.Digit.Open)
	}
}

// Every object has its menu: a live session of claude, the home one, one in
// tmux, one the panel did not start, a thread of codex, a closed conversation
// on the shelf and in the archive, the heading of a project, a container
// running and stopped, a stack. The settings of a project are in the menu of
// its heading, not of its cards. A dimmed item is marked ~. The page mounts
// the column without the host of the pies: a live card's right click opens
// there the menu of its session, the one a node of the home graph opens,
// which at the desk a card leaves to its pie.
func TestEveryObjectHasItsMenu(t *testing.T) {
	got := ctxMenuPage(t)
	if got.CodexRestart == nil || got.CodexRestart.Kind != "session.restart" || got.CodexRestart.Target != "codex-1" || len(got.CodexRestart.Params) != 1 || got.CodexRestart.Params["prepare"] != true {
		t.Errorf("the codex menu restarted with %+v, expected the thread's name and a restart with handoff", got.CodexRestart)
	}
	wantCopies := []string{"cd /srv/blog && CODEX_HOME=/home/u/.codex-profiles/work codex resume th-cx",
		"cd /srv/aacpanel && codex resume th-cx2", "cd /srv/blog && CODEX_HOME=/srv/codex-archive codex resume c-cx"}
	if !reflect.DeepEqual(got.CodexCopied, wantCopies) {
		t.Errorf("the codex menus copied %q, expected %q", got.CodexCopied, wantCopies)
	}
	want := map[string]string{
		"aacpanel": "Open · Terminal of the project · | · Restart the session · ~Pause… · Stop the turn · Reset context · Close the session · | · " +
			"~Convert to · MCP servers · Session info · ~Move to tmux · ~Remote Control · | · " +
			"~Pin the group · Stand under… · Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"helios": "Open · Terminal of the project · | · Restart the session · ~Pause… · Reset context · | · " +
			"~Convert to · MCP servers · Session info · ~Remote Control · | · " +
			"~Pin the group · Stand under… · Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"scratch": "Open · Terminal of the project · | · Restart the session · ~Pause… · Reset context · Close the session · | · " +
			"~Convert to · MCP servers · Session info · Move to the stream · Window on this machine · ~Remote Control · | · " +
			"~Pin the group · ~Stand under… · ~Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"child": "Open · Terminal of the project · | · Restart the session · ~Pause… · Reset context · Close the session · | · " +
			"~Convert to · MCP servers · Session info · ~Remote Control · | · " +
			"~Pin the group of aacpanel · Stand under… · Detach from parent · Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"ext": "Open · | · ~Rename… · ~Role… · ~Session messages… · Session info · Copy the session ID · Copy the resume command",
		"codex": "Open · | · Restart the session · ~Pause… · Stop the turn · Reset context · Close the session · | · " +
			"~Convert to · MCP servers · Skills · | · " +
			"~Pin the group · Stand under… · Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"codexChild": "Open · | · Restart the session · ~Pause… · Reset context · Close the session · | · " +
			"~Convert to · MCP servers · Skills · | · " +
			"~Pin the group of aacpanel · Stand under… · Detach from parent · Rename… · ~Role… · ~Session messages… · | · Copy the session ID · Copy the resume command",
		"closed":       "Open · Resume · New session in the project · | · Copy the session ID · Copy the resume command",
		"archive":      "Open · Resume · New session in the project · | · Copy the session ID · Copy the resume command",
		"archiveCodex": "Open · Resume · New session in the project · | · Copy the thread ID · Copy the resume command",
		"project":      "~Pause… · New session · Terminal of the project · | · Settings of the project",
		"running":      "~Restart · Stop · | · Logs · Copy the name",
		"exited":       "~Restart · Start · | · Logs · Copy the name",
		"stack":        "Bring up · Bring down",
	}
	for name, list := range want {
		have := strings.Join(got.Lists[name], " · ")
		if have != list {
			t.Errorf("the menu of %s:\n  %s\nexpected\n  %s", name, have, list)
		}
	}
	// The move waits on the panel's answer, dimmed, and is pressed once it
	// has come.
	asking := got.ScratchAsking.Move
	if asking == nil || !asking.Off || !strings.Contains(asking.Tip, "asking") {
		t.Errorf("before the panel answers where scratch can move, the move stands as %+v — expected dimmed, asking", asking)
	}
	if m := got.About["move"]; m == nil || !m.Off || !strings.Contains(m.Tip, "the session is answering — switch once it finishes") || !strings.Contains(m.Note, "Stops 2 agents") {
		t.Errorf("the move of a working session stands as %+v — expected dimmed with why it waits, and what it stops", m)
	}
	for _, name := range []string{"restart", "close"} {
		if m := got.About[name]; m == nil || !strings.Contains(m.Note, "stops 2 agents") {
			t.Errorf("%s of a session with two agents at work says %+v — it should name what it stops", name, m)
		}
	}
	if m := got.About["codexClose"]; m == nil || !strings.Contains(m.Tip, "the daemon unloads it") {
		t.Errorf("the close of a codex thread says %+v — it should carry what a close does to a thread", m)
	}
	// Only a session standing under another is taken from under it: the item
	// names the parent and says the session stands on its own in the list.
	if m := got.About["detach"]; m == nil || m.Off || !strings.Contains(m.Note, "under aacpanel") ||
		!strings.Contains(m.Tip, "stands on its own in the list") {
		t.Errorf("the detach of a session aacpanel opened stands as %+v — expected naming aacpanel and what it does", m)
	}
	if m := got.About["parentAcrossProjects"]; m == nil || m.Off {
		t.Errorf("a session with candidates only in other projects cannot choose a parent: %+v", m)
	}
	if m := got.About["parent"]; m == nil || m.Off || !strings.Contains(m.Tip, "in this contour") {
		t.Errorf("the parent choice must be on and explain its scope: %+v", m)
	}
}

// An item that cannot be pressed now stays in its place, dimmed, says why on
// its tip in the words of the buttons, and takes a press without doing
// anything.
func TestAnItemThatCannotBePressedSaysWhy(t *testing.T) {
	got := ctxMenuPage(t)
	for name, why := range map[string]string{
		"remote":           "the host does not know the action “session.remote”",
		"containerRestart": "the host does not know the action “container.restart”",
		"rename":           "a session in tmux is renamed on its own screen",
	} {
		m := got.About[name]
		if m == nil {
			t.Errorf("%s: there is no such item in its menu", name)
			continue
		}
		if !m.Off {
			t.Errorf("%s stands as %+v — expected off", name, m)
		}
		if !strings.Contains(m.Tip, why) {
			t.Errorf("%s says %q — expected %q", name, m.Tip, why)
		}
	}
	if !strings.Contains(got.TipShown, "container.restart") {
		t.Errorf("the pointer on a dimmed MenuList item showed the tip %q — its reason is not read", got.TipShown)
	}
	if !got.DimmedPress.Open || got.DimmedPress.Sent != 0 {
		t.Errorf("a press on a dimmed item closed the menu (%v) or sent %d actions", !got.DimmedPress.Open, got.DimmedPress.Sent)
	}
}

// An item sends what the button of the same name sends, through the gate:
// Resume of the shelf, the new session of the archive and
// of a project's plus, the stop and the start of a container, the stack
// brought down. A restart reaches any session the panel started, not only
// the home one. The rest does what its button does: the terminal of the
// project, the settings of the map on the project, the copies, the rename,
// the logs, the move.
func TestMenuItemsSendWhatTheButtonsSend(t *testing.T) {
	got := ctxMenuPage(t)
	pairs := []struct {
		what         string
		menu, button *ctxSent
		kind, target string
	}{
		{"Resume of a closed conversation", got.Resumed, got.ResumedByButton, "session.resume", "blog"},
		{"new session from the archive", got.ArchiveNew, got.ArchiveNewByButton, "session.open", "blog"},
		{"new session of a project", got.ProjectNew, got.ProjectNewByButton, "session.open", "aacpanel"},
		{"stop of a running container", got.Stopped, got.StoppedByButton, "container.stop", "shop-web"},
		{"start of a stopped container", got.Started, got.StartedByButton, "container.start", "shop-db"},
		{"stack brought down", got.Downed, got.DownedByButton, "stack.down", "shop"},
	}
	for _, p := range pairs {
		if p.menu == nil || p.menu.Kind != p.kind || p.menu.Target != p.target {
			t.Errorf("%s: the menu sent %+v, expected %s of %s", p.what, p.menu, p.kind, p.target)
			continue
		}
		if !reflect.DeepEqual(p.menu, p.button) {
			t.Errorf("%s: the menu sent %+v and the button %+v", p.what, p.menu, p.button)
		}
	}
	if c := got.ClosedByMenu; c == nil || c.Kind != "session.close" || c.Target != "aacpanel" || len(c.Params) != 0 {
		t.Errorf("Close of a session sent %+v — expected session.close of aacpanel", c)
	}
	// A restart or a close the host does not know, or one already under way,
	// is dimmed and says why.
	for state, why := range map[string][2]string{
		"unknown": {"the host does not know the action “session.restart”", "the host does not know the action “session.close”"},
		"close":   {"The session is already closing", "The session is already closing"},
		"restart": {"The session is already restarting", "The session is already restarting"},
	} {
		items := got.Ends[state]
		if len(items) != 2 {
			t.Errorf("with the %s state the menu of aacpanel holds %+v, expected Restart and Close", state, items)
			continue
		}
		for i, item := range items {
			if item == nil || !item.Off || !strings.HasPrefix(item.Tip, why[i]) {
				t.Errorf("with the %s state item %d of the menu is %+v, expected dimmed with %q", state, i, item, why[i])
			}
		}
	}
	if r := got.Restarted; r == nil || r.Kind != "session.restart" || r.Target != "aacpanel" || len(r.Params) != 1 || r.Params["prepare"] != true {
		t.Errorf("Restart of a session that is not the home one sent %+v — expected session.restart of aacpanel", r)
	}
	if d := got.Detached; d == nil || d.Kind != "session.detach" || d.Target != "review" || len(d.Params) != 0 {
		t.Errorf("the detach of review sent %+v — expected session.detach of review", d)
	}
	if got.DetachTitle != "Detach review from aacpanel?" {
		t.Errorf("the sheet before the detach asks %q — it should name the session and its parent", got.DetachTitle)
	}
	wantParents := []struct{ target, parent, label string }{
		{"codex-2", "review", "review"}, {"review", "codex-2", "cx-review"},
	}
	if len(got.Stood) != len(wantParents) {
		t.Errorf("the parent choices sent %+v, want %d requests", got.Stood, len(wantParents))
	} else {
		for i, want := range wantParents {
			pick := got.Stood[i]
			if labels := []string{"helios · helios", "blog · cx-thread", want.label}; !reflect.DeepEqual(pick.Choices, labels) {
				t.Errorf("the parent picker for %s offers %v, want %v", want.target, pick.Choices, labels)
			}
			if a := pick.Sent; a.Kind != "session.parent" || a.Target != want.target || len(a.Params) != 1 || a.Params["parent"] != want.parent {
				t.Errorf("the parent choice for %s sent %+v, want parent %s", want.target, a, want.parent)
			}
		}
	}
	if m := got.Moved; m == nil || m.Kind != "session.switch" || m.Target != "scratch" || m.Params["to"] != "stream" {
		t.Errorf("the move of scratch sent %+v — expected session.switch to the stream", m)
	}
	if got.Terminal == nil || got.Terminal.ID != "t-aac" || got.Terminal.Place != "/srv/aacpanel" {
		t.Errorf("the terminal of the project opened %+v — expected the one typed into last there, t-aac", got.Terminal)
	}
	if !reflect.DeepEqual(got.LoneSettings, map[string]int{"contour": 3, "project": 14}) {
		t.Errorf("the menu of the heading of helios, a project of one session, opened the settings at %v, want project 14 of contour 3", got.LoneSettings)
	}
	if !reflect.DeepEqual(got.Settings, map[string]int{"contour": 3, "project": 11}) {
		t.Errorf("the settings of the project were asked at %v — expected contour 3, project 11", got.Settings)
	}
	if !reflect.DeepEqual(got.SettingsStart, map[string]int{"contour": 3, "group": 7, "project": 11}) {
		t.Errorf("the settings of the map open at %v — expected the group that holds the project, 7, and the project", got.SettingsStart)
	}
	if want := []string{"id-aacpanel", "cd /srv/aacpanel && claude --resume id-aacpanel"}; !reflect.DeepEqual(got.Copied, want) {
		t.Errorf("the copies put %q into the clipboard, expected %q", got.Copied, want)
	}
	if got.Rename.Value != "aacpanel" || got.Rename.Menu || !got.Rename.FocusRow {
		t.Errorf("Rename… opened a sheet with %q (menu still open %v), focus back on the row after it %v",
			got.Rename.Value, got.Rename.Menu, got.Rename.FocusRow)
	}
	if !reflect.DeepEqual(got.Logs, []string{"shop-db"}) {
		t.Errorf("Logs opened %q, expected the logs of shop-db", got.Logs)
	}
}

// A row of the archive offers a new session by its plus where its menu offers
// one and nowhere else: a conversation off the map whose directory names no
// project has neither, and a plus there would ask the host for a session of no
// name.
func TestTheArchiveOffersANewSessionWhereItsMenuDoes(t *testing.T) {
	got := ctxMenuPage(t)
	var names []string
	for _, r := range got.ArchiveNewOn {
		names = append(names, r.Name)
		if r.Plus != r.Menu {
			t.Errorf("the row of %s in the archive has a plus %v, while its menu offers a new session %v", r.Name, r.Plus, r.Menu)
		}
		if r.Name == "loose" && (r.Plus || r.Menu) {
			t.Errorf("the row of loose, off the map in a directory that names no project, offers a new session: plus %v, menu %v",
				r.Plus, r.Menu)
		}
	}
	if want := []string{"blog", "drafts", "loose"}; !reflect.DeepEqual(names, want) {
		t.Errorf("the archive was read as %q, expected %q", names, want)
	}
}

// A stopped container starts from the play icon, not marked as a danger:
// the danger is for what stops.
func TestAStoppedContainerStartsFromAPlayIcon(t *testing.T) {
	got := ctxMenuPage(t)
	if !got.PlayIcon.Play {
		t.Error("the start of a stopped container is not the play icon")
	}
	if got.PlayIcon.Danger {
		t.Error("the start of a stopped container is painted as a danger")
	}
}

// The head of a stack at a desk says its three facts, each a value and what
// it is: cpu, memory and disk.
func TestTheStackHeadSaysItsFacts(t *testing.T) {
	got := ctxMenuPage(t)
	var facts []string
	for _, f := range got.StackFacts {
		facts = append(facts, f.Value+" "+f.Name)
	}
	if want := "1% cpu|64 MB memory|21 MB disk"; strings.Join(facts, "|") != want {
		t.Errorf("the head of the stack says %q, expected %q", strings.Join(facts, "|"), want)
	}
}

// A live session card opens a modal menu: everything outside the card and the
// menu is dimmed, the cutout follows the card through scroll and list
// rebuilds, scrolling the card out of view dims the whole screen while keeping
// the menu open, wheel/scroll/blur/resize keep the menu up (resize keeps it
// inside the viewport), and clicking the dimming closes it without activating
// anything underneath; Escape and the card leaving the DOM close it as well.
func TestTheSessionCardMenuIsModalWithACutout(t *testing.T) {
	m := ctxMenuPage(t).Modal

	if m.NonModalScrim {
		t.Error("a non-modal project menu raised a dimming scrim")
	}
	if !m.Scrim {
		t.Fatal("the live session card menu raised no dimming scrim")
	}
	if !m.HoleMatchesOpen {
		t.Error("the scrim cutout does not match the session card when the menu opens")
	}
	if !m.AfterWheel {
		t.Error("the modal menu closed on a wheel event")
	}
	if !m.ScrollMoved {
		t.Fatal("the session card did not move on column scroll: the scroll check proves nothing")
	}
	if !m.AfterScroll {
		t.Error("the modal menu closed when the session list scrolled")
	}
	if !m.HoleMovedOnScroll || !m.HoleTracksScroll {
		t.Errorf("after scrolling the list, the cutout did not follow the card (moved %v, matches %v)", m.HoleMovedOnScroll, m.HoleTracksScroll)
	}
	if !m.AfterOffscreen || !m.OffscreenScrim || !m.OffscreenNoHole {
		t.Errorf("when the card scrolled out of view: menu open %v, scrim %v, full dimming without hole %v",
			m.AfterOffscreen, m.OffscreenScrim, m.OffscreenNoHole)
	}
	if !m.RebuildMoved {
		t.Fatal("pinning another session did not move the card: the list rebuild check proves nothing")
	}
	if !m.AfterRebuild || !m.RebuildHoleTracks {
		t.Errorf("after the list rebuilt and moved the card: menu open %v, cutout tracks card %v", m.AfterRebuild, m.RebuildHoleTracks)
	}
	if !m.AfterBlur {
		t.Error("the modal menu closed on window blur")
	}
	if !m.AfterResize {
		t.Error("the modal menu closed on window resize")
	}
	if !m.ResizePlace.Open || !m.ResizePlace.Inside || !m.ResizePlace.Shifted {
		t.Errorf("shrinking the window: menu open %v, stays inside viewport %v, repositioned %v",
			m.ResizePlace.Open, m.ResizePlace.Inside, m.ResizePlace.Shifted)
	}
	if m.AfterEscape.Open || m.AfterEscape.Scrim || !m.AfterEscape.FocusRow {
		t.Errorf("Escape on modal menu: open %v, scrim %v, focus back on card %v",
			m.AfterEscape.Open, m.AfterEscape.Scrim, m.AfterEscape.FocusRow)
	}
	if m.DimClick.Open || m.DimClick.Scrim || m.DimClick.Leaked != 0 || !m.DimClick.FocusRow {
		t.Errorf("clicking over a dimmed card: open %v, scrim %v, clicks leaked %d, focus back on card %v",
			m.DimClick.Open, m.DimClick.Scrim, m.DimClick.Leaked, m.DimClick.FocusRow)
	}
	if m.DirectClick.Open || m.DirectClick.Leaked != 0 {
		t.Errorf("a direct click on a dimmed button: open %v, clicks leaked %d", m.DirectClick.Open, m.DirectClick.Leaked)
	}
	if !m.AfterCloseClickWorks {
		t.Error("a click on another card stopped working after the modal menu closed")
	}
	if m.AfterCardRemoved.Open || m.AfterCardRemoved.Scrim {
		t.Errorf("removing the card from the DOM left the modal menu open %v (scrim %v)",
			m.AfterCardRemoved.Open, m.AfterCardRemoved.Scrim)
	}
}
