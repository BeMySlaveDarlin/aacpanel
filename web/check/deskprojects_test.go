package check

import (
	"os"
	"strings"
	"testing"
)

// The Projects button of the sessions section at a desk opens the settings of
// the map in three columns straight away — the contour the sessions column
// shows on its page, no list in a panel at the right before them — and they
// open again where they were left. What the list used to hold lives in the
// columns: the tree finds
// a group or a project by name and opens the project it found, and adds a new
// contour at its foot; the page of a project starts a new session of it from
// its heading, the start closing the settings, and deletes it at its foot,
// leaving the group on its page.
//
// The heading of the contour the sessions column shows holds the actions the
// phone has over the page of a contour. Tasks opens the registry of the
// contour, the phone's own screen asking for it by the id of its entry, in
// the centre beside the column and over the conversation open there; its way
// back brings the conversation back, the arrow keys having left it as it was,
// and a conversation picked over it takes its place. Profile opens the
// settings on the page of the contour.
//
// A closed conversation opened from the archive takes the column to the tab
// of its contour, kept as a press on the tab is: the contour of the map that
// holds its project, else the contour the collector names it by. One in a
// contour nobody knows opens and leaves the column where it stands.
func TestTheProjectsButtonOpensTheColumns(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built: the columns are laid out by the stylesheet — run make front first")
	}
	var got struct {
		Opened           []string        `json:"opened"`
		Panel            bool            `json:"panel"`
		Active           bool            `json:"active"`
		Tree             []string        `json:"tree"`
		Adds             string          `json:"adds"`
		Found            []string        `json:"found"`
		FoundOpens       []string        `json:"foundOpens"`
		None             string          `json:"none"`
		Start            string          `json:"start"`
		StartAsked       bool            `json:"startAsked"`
		StartSent        *deskCardAction `json:"startSent"`
		ClosedAfterStart bool            `json:"closedAfterStart"`
		Reopened         []string        `json:"reopened"`
		DeleteAsked      bool            `json:"deleteAsked"`
		DeleteSent       map[string]any  `json:"deleteSent"`
		AfterDelete      []string        `json:"afterDelete"`
		TreeAfterDelete  []string        `json:"treeAfterDelete"`
		NewContour       string          `json:"newContour"`
		Closed           bool            `json:"closed"`
		Acts             struct {
			Before, Picked, Opened, Closed, PickedOver string
			Heading, Boards, Profile                   []string
			Column                                     bool
			Other                                      struct {
				Opened string
				Boards []string
			}
			Summary struct {
				Opened   bool
				Contours []string
				Agents   []string
			}
		} `json:"acts"`
		Reveal struct {
			Before                      string
			Project, Collector, Unknown struct{ Talk, Tab, Kept string }
		} `json:"reveal"`
	}
	runFixtureServing(t, "deskprojects.html", deskScreen, deskPointer, schemaAnswer(map[string]any{}), &got)

	if strings.Join(got.Opened, "|") != "Acme|" || got.Panel || !got.Active {
		t.Errorf("the Projects button opened %v, a panel at the right %v, the button lit %v — expected the columns on Acme, the contour the sessions column shows, and no panel",
			got.Opened, got.Panel, got.Active)
	}
	if want := "personal2|Home1|Side3|Acme2|Common1|Infra1|Globex Group1|SHOP1"; strings.Join(got.Tree, "|") != want {
		t.Errorf("the tree reads %v, expected %s", got.Tree, want)
	}
	if got.Adds != "new contour" {
		t.Errorf("the foot of the tree says %q — a new contour is added there", got.Adds)
	}
	if want := "personal2|Side3|blog"; strings.Join(got.Found, "|") != want {
		t.Errorf("a query for blo leaves the tree as %v, expected %s — the group and the project found in it", got.Found, want)
	}
	if strings.Join(got.FoundOpens, "|") != "Side|blog" {
		t.Errorf("a project found in the tree opens %v, expected its group and its page", got.FoundOpens)
	}
	if got.None != "nothing matches the query" {
		t.Errorf("a query that finds nothing says %q", got.None)
	}
	if got.Start != "New session" || !got.StartAsked || got.StartSent == nil || got.StartSent.Kind != "session.open" ||
		got.StartSent.Target != "blog" || got.StartSent.Params["project"] != float64(13) {
		t.Errorf("the heading of a project offers %q, asked %v, sent %+v — expected a new session of blog, addressed by the id of the project",
			got.Start, got.StartAsked, got.StartSent)
	}
	if !got.ClosedAfterStart {
		t.Error("a session started from the settings leaves them open over the column it comes up in")
	}
	if strings.Join(got.Reopened, "|") != "Side|blog" {
		t.Errorf("the settings open again on %v, expected where they were left", got.Reopened)
	}
	if !got.DeleteAsked || got.DeleteSent["url"] != "/api/projects/13" {
		t.Errorf("the deletion of a project asked %v and sent %v", got.DeleteAsked, got.DeleteSent)
	}
	if strings.Join(got.AfterDelete, "|") != "Side|" || strings.Join(got.TreeAfterDelete, "|") != "Home1|Side2|Common1|Infra1|SHOP1" {
		t.Errorf("after the deletion the columns read %v and the tree %v — the page of the project goes, its group stays with one fewer",
			got.AfterDelete, got.TreeAfterDelete)
	}
	if got.NewContour != "New contour" {
		t.Errorf("the foot of the tree opened %q", got.NewContour)
	}
	if !got.Closed {
		t.Error("the cross does not close the settings")
	}

	a := got.Acts
	if strings.Join(a.Heading, ",") != "Plugins,Tasks,Profile,a new session in contour personal" {
		t.Fatalf("the heading of personal holds %v, expected Plugins, Tasks, Profile and the new session", a.Heading)
	}
	if a.Before != "nothing" || a.Picked != "conversation: helios" {
		t.Errorf("the centre read %q, then %q after a press on the card — the fixture did not open the conversation", a.Before, a.Picked)
	}
	if a.Opened != "tasks: Tasks · personal" || strings.Join(a.Boards, ",") != "3" || !a.Column {
		t.Errorf("Tasks of personal opened %q, asking the registry for the contours %v, the column beside it %v — expected the registry of personal, asked for by the id of its entry, beside the column",
			a.Opened, a.Boards, a.Column)
	}
	if a.Closed != "conversation: helios" {
		t.Errorf("the way back from the registry, ArrowDown pressed over it, left %q in the centre, expected the conversation it was opened over", a.Closed)
	}
	if a.PickedOver != "conversation: blog" {
		t.Errorf("blog picked over the registry left %q in the centre, expected its conversation", a.PickedOver)
	}
	if a.Other.Opened != "tasks: Tasks · Acme" || strings.Join(a.Other.Boards, ",") != "4" {
		t.Errorf("Tasks on the tab of Acme opened %q, asking for %v — expected the registry of Acme by the id of its entry", a.Other.Opened, a.Other.Boards)
	}
	if !a.Summary.Opened || strings.Join(a.Summary.Contours, "|") != "personal|Acme|Globex Group" || strings.Join(a.Summary.Agents, "|") != "Claude|Codex|Gemini" {
		t.Errorf("desktop one-tap Summary opened %+v, want opened with all contours and host agents", a.Summary)
	}
	if strings.Join(a.Profile, "|") != "Acme|" {
		t.Errorf("Profile on the tab of Acme opened the settings on %v, expected the page of Acme", a.Profile)
	}

	r := got.Reveal
	if r.Before != "Acme" {
		t.Fatalf("the column stood on %q before the archive was opened, expected Acme", r.Before)
	}
	for _, c := range []struct {
		what      string
		got       struct{ Talk, Tab, Kept string }
		talk, tab string
	}{
		{"by the project of its row", r.Project, "old-helios", "personal"},
		{"by the contour the collector names", r.Collector, "globex-scratch", "Globex Group"},
		{"in a contour nobody knows", r.Unknown, "stray-notes", "Globex Group"},
	} {
		if c.got.Talk != c.talk || c.got.Tab != c.tab || c.got.Kept != c.tab {
			t.Errorf("%s opened from the archive shows %q with the column on %q, keeping %q — expected %q on the tab of %q, kept",
				c.what, c.got.Talk, c.got.Tab, c.got.Kept, c.talk, c.tab)
		}
	}
}
