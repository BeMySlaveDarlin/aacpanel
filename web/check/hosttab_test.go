package check

import (
	"strings"
	"testing"
)

func TestThePhoneHostBarGivesWayToConversations(t *testing.T) {
	var got struct {
		Error   string
		Headers struct {
			List, Archive, Machine, Usage, MachineTab bool
			Conversations                             []struct {
				Kind                 string
				Host, Open, Returned bool
			}
		}
	}
	runFixture(t, "hosttab.html", &got)
	if got.Error != "" {
		t.Fatalf("the walk broke off: %s", got.Error)
	}
	h := got.Headers
	if !h.List || !h.Archive || !h.Machine || !h.Usage || !h.MachineTab {
		t.Errorf("the host bar is missing outside a conversation: %+v", h)
	}
	if len(h.Conversations) != 5 {
		t.Fatalf("only %d conversation states were exercised", len(h.Conversations))
	}
	for _, chat := range h.Conversations {
		if chat.Host || !chat.Open || !chat.Returned {
			t.Errorf("%s: host bar present %v, conversation open %v, back restored list and host bar %v",
				chat.Kind, chat.Host, chat.Open, chat.Returned)
		}
	}
}

// hostPage is what stands on the screen with the host tab on one of its pages.
type hostPage struct {
	Page    string   `json:"page"`
	Kept    string   `json:"kept"`
	Back    bool     `json:"back"`
	Head    []string `json:"head"`
	Filters []string `json:"filters"`
	Outside []string `json:"outside"`
	Stacks  int      `json:"stacks"`
	Grid    bool     `json:"grid"`
	Entries int      `json:"entries"`
	Records []string `json:"records"`
}

// hostLayer is a page the host menu opened over the screen.
type hostLayer struct {
	Title string `json:"title"`
	Back  bool   `json:"back"`
	Pager bool   `json:"pager"`
	Nav   bool   `json:"nav"`
}

type hostTurn struct {
	Box  string `json:"box"`
	Page string `json:"page"`
}

type hostReturn struct {
	Pager bool   `json:"pager"`
	Page  string `json:"page"`
	Title string `json:"title"`
}

// The host tab of the phone: the containers, the machine and the journal as
// pages of one tab, turned by a swipe the way the sessions turn their
// contours, while the host menu keeps opening the machine and the journal
// over the screen.
func TestTheHostTabPagesTheContainersTheMachineAndTheJournal(t *testing.T) {
	var got struct {
		Heavy      heavySeen `json:"heavy"`
		HeavyEmpty heavySeen `json:"heavyEmpty"`
		Programs   struct {
			Before       string `json:"before"`
			After        string `json:"after"`
			AgyHasButton bool   `json:"agyHasButton"`
			Unavailable  bool   `json:"unavailable"`
			Sent         []struct {
				Kind   string `json:"kind"`
				Target string `json:"target"`
			} `json:"sent"`
		} `json:"programs"`
		Certificate        string    `json:"certificate"`
		Order              []float64 `json:"order"`
		Error              string    `json:"error"`
		Nav                []string  `json:"nav"`
		NavOn              string    `json:"navOn"`
		LogoOpenedMenu     bool      `json:"logoOpenedMenu"`
		SettingsOpenedMenu bool      `json:"settingsOpenedMenu"`
		MenuHasProfiles    bool      `json:"menuHasProfiles"`
		ProfilesOpened     bool      `json:"profilesOpened"`
		ProfilesClosedMenu bool      `json:"profilesClosedMenu"`
		ProfilesNav        []string  `json:"profilesNav"`
		Pages              []string  `json:"pages"`
		First              hostPage  `json:"first"`
		Forward            hostTurn  `json:"forward"`
		Machine            hostPage  `json:"machine"`
		Pulled             struct {
			Box   string  `json:"box"`
			Moved float64 `json:"moved"`
			Page  string  `json:"page"`
		} `json:"pulled"`
		Further  hostTurn `json:"further"`
		Journal  hostPage `json:"journal"`
		Backward hostTurn `json:"backward"`
		Again    string   `json:"again"`
		Reopened struct {
			Page  string `json:"page"`
			NavOn string `json:"navOn"`
			Tab   string `json:"tab"`
		} `json:"reopened"`
		Tapped hostPage `json:"tapped"`
		Named  struct {
			hostLayer
			Page string `json:"page"`
			Kept string `json:"kept"`
		} `json:"named"`
		MenuMachine     hostLayer  `json:"menuMachine"`
		MenuMachineBack hostReturn `json:"menuMachineBack"`
		MenuJournal     hostLayer  `json:"menuJournal"`
		MenuJournalBack hostReturn `json:"menuJournalBack"`
		Unframed        struct {
			Between string `json:"between"`
			Over    string `json:"over"`
			Kept    string `json:"kept"`
		} `json:"unframed"`
		UnframedBack hostReturn `json:"unframedBack"`
		Release      panelShot  `json:"release"`
	}
	runFixture(t, "hosttab.html", &got)
	checkHeavyRuns(t, got.Heavy, got.HeavyEmpty)
	if !strings.Contains(got.Certificate, "panel.example.org") || !strings.Contains(got.Certificate, "13 days left") {
		t.Errorf("phone loses certificate expiry: %q", got.Certificate)
	}
	checkPanelRelease(t, got.Release.Text, got.Release.Link, "v1.2.0")
	if len(got.Order) != 5 {
		t.Fatalf("machine blocks are missing: %v", got.Order)
	}
	for i := 1; i < len(got.Order); i++ {
		if got.Order[i] <= got.Order[i-1] {
			t.Fatalf("machine must show metrics, traffic, agents, certificate, probes in order: %v", got.Order)
		}
	}

	// The menu is read before anything is pressed: a walk that lost its way
	// for want of the Host button still says what the menu read.
	t.Run("agent versions and their updates belong to the host", func(t *testing.T) {
		for _, want := range []string{"Codex", "0.163.0", "Claude", "2.1.283", "Gemini", "1.6.2", "Updated outside the panel", "passed", "Updated by the panel", "2.1.284 is out", "latest channel", "work: restart pending: 2 turns running"} {
			if !strings.Contains(got.Programs.Before, want) {
				t.Errorf("host programs omit %q: %s", want, got.Programs.Before)
			}
		}
		if got.Programs.AgyHasButton {
			t.Error("Gemini row must not render an update button")
		}
		if len(got.Programs.Sent) != 2 || got.Programs.Sent[0].Kind != "codex.update" || got.Programs.Sent[1].Kind != "claude.update" || got.Programs.Sent[0].Target != "host" || got.Programs.Sent[1].Target != "host" {
			t.Errorf("update requests: %+v", got.Programs.Sent)
		}
		for _, want := range []string{"0.164.0", "2.1.284", "Up to date", "The protocol contract passed.", "The feed contract passed."} {
			if !strings.Contains(got.Programs.After, want) {
				t.Errorf("update result omits %q: %s", want, got.Programs.After)
			}
		}
		if strings.Contains(got.Programs.After, "is out") {
			t.Errorf("update result still claims an update is out: %s", got.Programs.After)
		}
		if !got.Programs.Unavailable {
			t.Error("update buttons stay enabled with an old executor")
		}
	})

	t.Run("the tab is called Host and a kept containers tab opens it", func(t *testing.T) {
		if want := []string{"Sessions", "Host", "Settings"}; !equalStrings(got.Nav, want) {
			t.Errorf("the bottom menu reads %v, expected %v", got.Nav, want)
		}
		if got.NavOn != "Host" {
			t.Errorf("a phone that kept the containers tab opened on %q, expected the host tab", got.NavOn)
		}
	})
	t.Run("Settings opens the menu and Profiles stays reachable", func(t *testing.T) {
		if got.LogoOpenedMenu {
			t.Error("the host name still opens the menu")
		}
		if !got.SettingsOpenedMenu || !got.MenuHasProfiles || !got.ProfilesOpened || !got.ProfilesClosedMenu {
			t.Errorf("Settings opened the menu %v, Profiles was present %v, opened %v, and closed the menu %v",
				got.SettingsOpenedMenu, got.MenuHasProfiles, got.ProfilesOpened, got.ProfilesClosedMenu)
		}
		if want := []string{"Sessions", "Host", "Settings"}; !equalStrings(got.ProfilesNav, want) {
			t.Errorf("the profiles page has no way back through the menu: %v", got.ProfilesNav)
		}
	})
	if got.Error != "" {
		t.Fatalf("the walk broke off: %s", got.Error)
	}

	t.Run("three pages in order, the containers first", func(t *testing.T) {
		if want := []string{"Containers", "Machine", "Journal"}; !equalStrings(got.Pages, want) {
			t.Fatalf("the pager reads %v, expected %v", got.Pages, want)
		}
		f := got.First
		if f.Page != "Containers" || f.Stacks != 3 {
			t.Errorf("the tab opened on %q with %d stacks, expected the containers with all three", f.Page, f.Stacks)
		}
		if strings.Join(f.Filters, "|") != "All|Running|Down|Unhealthy" {
			t.Errorf("the containers page has the filters %v, expected all four", f.Filters)
		}
	})

	// What belongs to the containers turns with their page: the filters are
	// the containers page's own.
	t.Run("the filters turn with the containers", func(t *testing.T) {
		f, m, j := got.First, got.Machine, got.Journal
		for _, p := range []hostPage{f, m, j} {
			if len(p.Outside) != 0 {
				t.Errorf("on the %s page %v stand outside the pages — the filters belong to the containers page",
					p.Page, p.Outside)
			}
		}
	})

	t.Run("a swipe turns the pages both ways", func(t *testing.T) {
		if got.Forward.Box != "pfpages" || got.Forward.Page != "Machine" {
			t.Errorf("a swipe on the containers moved %q and left the tab on %q, expected the pages turned to the machine",
				got.Forward.Box, got.Forward.Page)
		}
		if got.Further.Page != "Journal" {
			t.Errorf("a second swipe left the tab on %q, expected the journal", got.Further.Page)
		}
		if got.Backward.Page != "Machine" {
			t.Errorf("a swipe back left the tab on %q, expected the machine", got.Backward.Page)
		}
	})

	t.Run("a pull up scrolls the page and leaves the pages where they stand", func(t *testing.T) {
		p := got.Pulled
		if p.Box != "pfpage" || p.Moved != 0 || p.Page != "Machine" {
			t.Errorf("a pull up on the machine moved %q, the pages sideways by %v, and left the tab on %q — "+
				"expected the machine's own page scrolled and the pages still on it", p.Box, p.Moved, p.Page)
		}
	})

	t.Run("the machine and the journal are pages of the tab, not layers", func(t *testing.T) {
		m := got.Machine
		if m.Back || len(m.Head) != 0 {
			t.Errorf("the machine page of the tab has a way back %v and a head %v — it is a page, its pager names it",
				m.Back, m.Head)
		}
		if !m.Grid {
			t.Error("the machine page of the tab draws no tiles of the machine")
		}
		j := got.Journal
		if j.Back || len(j.Head) != 0 {
			t.Errorf("the journal page of the tab has a way back %v and a head %v", j.Back, j.Head)
		}
		if j.Entries != 3 {
			t.Errorf("the journal page shows %d entries, expected 3", j.Entries)
		}
		records := strings.Join(j.Records, "\n")
		for _, want := range []string{"Start an observer lab", "observer ci started: gh run watch 123 in /srv/proj", "Set an alarm codex-0000abcd", "alarm poll set: first ring at 2026-10-12T09:00:00Z, every 10m0s"} {
			if !strings.Contains(records, want) {
				t.Errorf("the journal does not show %q: %s", want, records)
			}
		}
	})

	t.Run("the page chosen is kept", func(t *testing.T) {
		if got.Machine.Kept != "machine" {
			t.Errorf("the page chosen is kept as %q, expected machine", got.Machine.Kept)
		}
		if got.Again != "Machine" {
			t.Errorf("back from the sessions the tab stands on %q, expected the machine it was left on", got.Again)
		}
		r := got.Reopened
		if r.Page != "Machine" || r.NavOn != "Host" {
			t.Errorf("a new start opened tab %q on page %q, expected the machine of the host", r.NavOn, r.Page)
		}
	})

	t.Run("a tap on a name turns the pager there", func(t *testing.T) {
		if got.Tapped.Page != "Containers" {
			t.Fatalf("a tap on the containers left the tab on %q", got.Tapped.Page)
		}
		d := got.Named
		if d.Title != "" || !d.Pager || !d.Nav {
			t.Errorf("a tap on the machine opened a layer %q (pager %v, menu %v), expected the pages of the tab to stay",
				d.Title, d.Pager, d.Nav)
		}
		if d.Page != "Machine" || d.Kept != "machine" {
			t.Errorf("a tap on the machine left the tab on %q, kept %q, expected the machine page", d.Page, d.Kept)
		}
	})

	t.Run("the host menu opens the machine and the journal as layers", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			layer hostLayer
			back  hostReturn
		}{
			{"Machine", got.MenuMachine, got.MenuMachineBack},
			{"Journal", got.MenuJournal, got.MenuJournalBack},
		} {
			if c.layer.Title != c.name || !c.layer.Back || c.layer.Pager || c.layer.Nav {
				t.Errorf("the menu opened %s as %+v, expected a layer with its head and the way back, "+
					"over the pages and the bottom menu", c.name, c.layer)
			}
			if !c.back.Pager || c.back.Title != "" || c.back.Page != "Machine" {
				t.Errorf("back from %s the screen reads %+v, expected the host tab on the page it stood on", c.name, c.back)
			}
		}
	})

	// The pager drawn on the way back from a layer scrolls to its page, and
	// the browser hands it that scroll with the next frame. A layer opened
	// before that frame takes the pager off the screen first, and the scroll
	// reaches a pager whose pages all stand at zero.
	t.Run("a pager that left the screen before its frame keeps its page", func(t *testing.T) {
		u := got.Unframed
		if u.Between != "Machine" || u.Over != "Machine" {
			t.Fatalf("between two frames the walk drew the pager on %q and the layer %q, expected the machine for both — "+
				"the order this case is about did not happen", u.Between, u.Over)
		}
		if u.Kept != "machine" {
			t.Errorf("the pager that left the screen kept the page %q, expected the machine it stood on", u.Kept)
		}
		if b := got.UnframedBack; !b.Pager || b.Title != "" || b.Page != "Machine" {
			t.Errorf("back from that layer the screen reads %+v, expected the host tab on the machine", b)
		}
	})
}
