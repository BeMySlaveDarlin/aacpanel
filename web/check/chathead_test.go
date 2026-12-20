package check

import (
	"slices"
	"strings"
	"testing"
)

func TestLimitStoppedSessionsShowTheirResetAndWaitAfterIt(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Limits struct {
					Seen []struct {
						Name, Expected, Ends, Phone, PhoneTone, PhoneEnds, Desk, DeskTone, DeskGlyph string
						Head, HeadTone, Orbit                                                        string
					}
					Folds []struct {
						Reset                 bool
						First, FirstShown     string
						PhoneWaits, DeskWaits string
						Rank                  int
					}
				}
			}
			screen.run(t, "chathead.html", &got)
			if len(got.Limits.Seen) != 10 || len(got.Limits.Folds) != 2 {
				t.Fatalf("limit states were not exercised: %+v", got.Limits)
			}
			// One vocabulary: the card on either screen and the graph say the
			// state in the same words; the card says when a limit ends in its
			// corner, the head of the conversation in its word.
			for _, state := range got.Limits.Seen {
				tone, headTone := "limit", "limit"
				if state.Expected == "stopped by the limit" {
					tone, headTone = "wait", "waiting"
				}
				if state.Name == "unmarked" {
					tone, headTone = "idle", "idle"
				}
				head := state.Expected
				if state.Ends != "" {
					head = state.Expected + " · until " + state.Ends
				}
				if state.Phone != state.Expected || state.Desk != state.Expected || state.Head != head || state.Orbit != state.Expected {
					t.Errorf("%s: inconsistent status words: %+v", state.Name, state)
				}
				if state.Ends != "" && state.PhoneEnds != "→"+state.Ends {
					t.Errorf("%s: the card says the limit ends %q, want →%s", state.Name, state.PhoneEnds, state.Ends)
				}
				if state.PhoneTone != tone || state.DeskTone != tone || state.HeadTone != headTone || state.DeskGlyph != tone {
					t.Errorf("%s: inconsistent status tones: %+v", state.Name, state)
				}
			}
			// A child stopped by the limit under a closed fold: the fold says
			// it once the limit has reset and it waits for the person, and the
			// block rises to what needs the person.
			for _, fold := range got.Limits.Folds {
				first, rank, waits := "quiet", 2, ""
				if fold.Reset {
					first, rank, waits = "limited", 0, "child"
				}
				if fold.First != first || fold.FirstShown != first || fold.Rank != rank || fold.PhoneWaits != waits || fold.DeskWaits != waits {
					t.Errorf("a folded limit stopped session lost its state or priority: %+v", fold)
				}
			}
		})
	}
}

type chatHeadSeen struct {
	Cwork        bool
	Deck         bool   `json:"deck"`
	HeadUse      bool   `json:"headUse"`
	HeadPath     string `json:"headPath"`
	DeckUse      bool   `json:"deckUse"`
	DeckUseFirst bool   `json:"deckUseFirst"`
	PathText     string `json:"pathText"`
	StripChips   int    `json:"stripChips"`
}

type headRenameSeen struct {
	Rename struct {
		Value        string   `json:"value"`
		Selected     bool     `json:"selected"`
		SameOff      bool     `json:"sameOff"`
		SameSent     int      `json:"sameSent"`
		BadOff       bool     `json:"badOff"`
		BadWhy       string   `json:"badWhy"`
		BadSent      int      `json:"badSent"`
		TakenOff     bool     `json:"takenOff"`
		TakenWhy     string   `json:"takenWhy"`
		EmptyOff     bool     `json:"emptyOff"`
		EmptyWhy     string   `json:"emptyWhy"`
		Escaped      bool     `json:"escaped"`
		Cancelled    bool     `json:"cancelled"`
		Busy         bool     `json:"busy"`
		Once         bool     `json:"once"`
		Refused      string   `json:"refused"`
		RefusedWhy   string   `json:"refusedWhy"`
		ErrorCleared bool     `json:"errorCleared"`
		Saved        string   `json:"saved"`
		Another      string   `json:"another"`
		Followed     bool     `json:"followed"`
		Sent         []string `json:"sent"`
		Blocked      []struct {
			Kind string `json:"kind"`
			Text bool   `json:"text"`
		} `json:"blocked"`
		Codex struct {
			Value     string   `json:"value"`
			TakenOff  bool     `json:"takenOff"`
			SpacedOff bool     `json:"spacedOff"`
			Saved     string   `json:"saved"`
			Sent      []string `json:"sent"`
		} `json:"codex"`
	} `json:"rename"`
}

func TestTheConversationHeaderRenamesInPlace(t *testing.T) {
	parallel(t)
	for _, screen := range []string{"phone", "desk"} {
		t.Run(screen, func(t *testing.T) {
			var seen headRenameSeen
			if screen == "phone" {
				runFixture(t, "chathead.html", &seen)
			} else {
				runWideFixture(t, "chathead.html", &seen)
			}
			got := seen.Rename
			if got.Value != "helios" || !got.Selected || !got.SameOff || got.SameSent != 0 {
				t.Errorf("the name did not open selected and unchanged: value %q, selected %v, save off %v, sent %d",
					got.Value, got.Selected, got.SameOff, got.SameSent)
			}
			if !got.BadOff || !strings.Contains(got.BadWhy, "latin") || got.BadSent != 0 {
				t.Errorf("an invalid name can be saved: save off %v, reason %q, sent %d", got.BadOff, got.BadWhy, got.BadSent)
			}
			if !got.TakenOff || !strings.Contains(got.TakenWhy, "already") || !got.EmptyOff || got.EmptyWhy != "Enter a name." {
				t.Errorf("taken or empty names are allowed: taken off %v (%q), empty off %v (%q)", got.TakenOff, got.TakenWhy, got.EmptyOff, got.EmptyWhy)
			}
			if !got.Escaped || !got.Cancelled {
				t.Errorf("cancel changed or submitted the name: Escape %v, cross %v", got.Escaped, got.Cancelled)
			}
			if !got.Busy || !got.Once || got.Refused != "helios-pilot" || !strings.Contains(got.RefusedWhy, "reserved") || !got.ErrorCleared {
				t.Errorf("a pending or refused rename lost its state: busy %v, sent once %v, value %q, reason %q, cleared %v",
					got.Busy, got.Once, got.Refused, got.RefusedWhy, got.ErrorCleared)
			}
			want := `session.rename:helios:{"name":"helios-pilot"}|session.rename:helios:{"name":"helios-pilot-2"}`
			if strings.Join(got.Sent, "|") != want || got.Saved != "helios-pilot-2" || !got.Followed {
				t.Errorf("Enter and the check did not rename and follow the session: sent %v, saved %q, followed %v", got.Sent, got.Saved, got.Followed)
			}
			if got.Another != "shop" {
				t.Errorf("the header kept the renamed session's name for another session: %q", got.Another)
			}
			if len(got.Blocked) != 3 {
				t.Fatalf("only %d kinds of read-only names were checked", len(got.Blocked))
			}
			for _, blocked := range got.Blocked {
				if !blocked.Text {
					t.Errorf("%s name offers renaming", blocked.Kind)
				}
			}
			// A codex thread's title is any line: a name another session
			// answers to and spaces do not hold it, and the session keeps its address.
			c := got.Codex
			wantCodex := `session.rename:helios:{"name":"CVE fix, round two"}`
			if c.Value != "cve fix" || c.TakenOff || c.SpacedOff || c.Saved != "CVE fix, round two" ||
				strings.Join(c.Sent, "|") != wantCodex {
				t.Errorf("the codex title was not renamed in place: %+v", c)
			}
		})
	}
}

// On a phone the header of a conversation says where the session works, the
// home as a tilde, and so do the tools; the tokens in and out lead the row
// under the composer.
func TestThePhoneToolsSayWhereTheSessionWorks(t *testing.T) {
	var got chatHeadSeen
	runFixture(t, "chathead.html", &got)
	if got.HeadPath != "~/Projects/Side/service/a-rather-long-group/and-a-subgroup/aacpanel" {
		t.Errorf("the header says the session works in %q — it is meant to say where, with the home as a tilde", got.HeadPath)
	}
	if got.HeadUse {
		t.Error("the tokens in and out are in the header again")
	}
	if !got.DeckUse || !got.DeckUseFirst {
		t.Errorf("the tokens in and out do not end the model strip: shown %v, first %v", got.DeckUse, got.DeckUseFirst)
	}
	if got.PathText != "~/Projects/Side/service/a-rather-long-group/and-a-subgroup/aacpanel" {
		t.Errorf("the tools say the session works in %q — the home is meant to be a tilde", got.PathText)
	}
}

// A wide screen keeps what the session has in flight in the composer's band
// rather than in a row of its own under the frame; the tokens in and out end
// the same band.
func TestTheWideScreenKeepsTheWorkUnderTheComposer(t *testing.T) {
	var got chatHeadSeen
	runWideFixture(t, "chathead.html", &got)
	if got.Deck || got.Cwork || got.StripChips != 3 || !got.DeckUse || !got.DeckUseFirst {
		t.Errorf("the wide conversation lost its tools or usage in the model strip: %+v", got)
	}
}

type worktreeHeadShot struct {
	WhereCount         int      `json:"whereCount"`
	WhereInFoot        bool     `json:"whereInFoot"`
	WhereParts         []string `json:"whereParts"`
	WhereText          string   `json:"whereText"`
	WhereTitle         string   `json:"whereTitle"`
	WhereWhiteSpace    string   `json:"whereWhiteSpace"`
	WTNameScrollW      int      `json:"wtNameScrollW"`
	WTNameClientW      int      `json:"wtNameClientW"`
	BranchVisibleChars int      `json:"branchVisibleChars"`
	Mark               string   `json:"mark"`
	MarkTitle          string   `json:"markTitle"`
	Name               string   `json:"name"`
	NameTitle          string   `json:"nameTitle"`
	Branch             string   `json:"branch"`
	BranchIcon         bool     `json:"branchIcon"`
	BranchTitle        string   `json:"branchTitle"`
	Path               string   `json:"path"`
	PathTitle          string   `json:"pathTitle"`
	Desk               bool     `json:"desk"`
}

func TestConversationHeaderShowsWorktreeAndBranchAndFeedMarks(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var seen struct {
				Worktree struct {
					WT         worktreeHeadShot `json:"wt"`
					WTLong     worktreeHeadShot `json:"wtLong"`
					Main       worktreeHeadShot `json:"main"`
					Plain      worktreeHeadShot `json:"plain"`
					Notes      []string         `json:"notes"`
					DeskCalls  []string         `json:"deskCalls"`
					RailBadges []string         `json:"railBadges"`
				} `json:"worktree"`
			}
			screen.run(t, "chathead.html", &seen)
			got := seen.Worktree
			if screen.name == "phone" {
				// On a phone the location row spans the full header width
				// above the context bar as a single non-wrapping element:
				// worktree shows mark, worktree name and branch with the full
				// path only in its title; a main checkout shows branch and
				// short path; outside git only the short path is shown.
				for _, row := range []struct {
					label string
					shot  worktreeHeadShot
					parts []string
				}{
					{"worktree", got.WT, []string{"wtmark", "wtname", "gitbranch"}},
					{"long worktree", got.WTLong, []string{"wtmark", "wtname", "gitbranch"}},
					{"main", got.Main, []string{"gitbranch", "chatpath"}},
					{"plain", got.Plain, []string{"chatpath"}},
				} {
					if row.shot.WhereCount != 1 || !row.shot.WhereInFoot || !slices.Equal(row.shot.WhereParts, row.parts) {
						t.Errorf("%s phone header location row = count %d inFoot %v parts %v, want 1 row in header foot with %v",
							row.label, row.shot.WhereCount, row.shot.WhereInFoot, row.shot.WhereParts, row.parts)
					}
					if row.shot.WhereWhiteSpace != "nowrap" {
						t.Errorf("%s phone header location row white-space = %q, want nowrap",
							row.label, row.shot.WhereWhiteSpace)
					}
				}
				if got.WT.Mark != "worktree" || got.WT.Name != "shop-ops" || !got.WT.BranchIcon || got.WT.Branch != "fix/ops-timeout" {
					t.Errorf("phone worktree header lost its mark, name or branch: %+v", got.WT)
				}
				if got.WT.Path != "" || got.WT.WhereText != "worktreeshop-opsfix/ops-timeout" {
					t.Errorf("phone worktree header should omit the path from visible text: %+v", got.WT)
				}
				if !strings.Contains(got.WT.WhereTitle, "/home/owner/Projects/Acme/worktrees/shop-ops") ||
					!strings.Contains(got.WT.WhereTitle, "~/Projects/Acme/shop") ||
					!strings.Contains(got.WT.WhereTitle, "fix/ops-timeout") {
					t.Errorf("phone worktree header title lost the full path, checkout or branch: %q", got.WT.WhereTitle)
				}
				// Across the full header width a realistic worktree name stays
				// untruncated and the branch keeps at least eight visible
				// characters before any ellipsis.
				if got.WTLong.WTNameClientW <= 0 || got.WTLong.WTNameScrollW > got.WTLong.WTNameClientW {
					t.Errorf("phone worktree name was truncated: scrollWidth %d > clientWidth %d (%+v)",
						got.WTLong.WTNameScrollW, got.WTLong.WTNameClientW, got.WTLong)
				}
				if got.WTLong.BranchVisibleChars < 8 {
					t.Errorf("phone worktree branch shows only %d chars before ellipsis, want at least 8 (%+v)",
						got.WTLong.BranchVisibleChars, got.WTLong)
				}
				if got.Main.Mark != "" || got.Main.Name != "" || !got.Main.BranchIcon || got.Main.Branch != "main" || got.Main.Path != "~/Projects/Acme/shop" {
					t.Errorf("phone main checkout header should show branch and short path without worktree mark: %+v", got.Main)
				}
				if !strings.Contains(got.Main.WhereTitle, "/home/owner/Projects/Acme/shop") || !strings.Contains(got.Main.WhereTitle, "main") {
					t.Errorf("phone main checkout header title lost full path or branch: %q", got.Main.WhereTitle)
				}
				if got.Plain.Mark != "" || got.Plain.Branch != "" || got.Plain.BranchIcon || got.Plain.Path != "~/notes" {
					t.Errorf("phone non-git header should show short path alone: %+v", got.Plain)
				}
				if got.Plain.WhereTitle != "/home/owner/notes" {
					t.Errorf("phone non-git header title = %q, want /home/owner/notes", got.Plain.WhereTitle)
				}
			} else {
				if got.WT.Mark != "worktree" || !strings.Contains(got.WT.MarkTitle, "~/Projects/Acme/shop") {
					t.Errorf("worktree header lost its mark or checkout tip: %+v", got.WT)
				}
				if got.WT.Name != "shop-ops" || !got.WT.BranchIcon || got.WT.Branch != "fix/ops-timeout" || got.WT.BranchTitle != "fix/ops-timeout" {
					t.Errorf("worktree header lost its name or branch: %+v", got.WT)
				}
				if got.WT.Path != "~/Projects/Acme/worktrees/shop-ops" || got.WT.PathTitle != "/home/owner/Projects/Acme/worktrees/shop-ops" {
					t.Errorf("worktree header lost the full path: %+v", got.WT)
				}
				if got.Main.Mark != "" || got.Main.Name != "" || !got.Main.BranchIcon || got.Main.Branch != "main" || got.Main.Path != "~/Projects/Acme/shop" {
					t.Errorf("main checkout header should show branch and path without worktree mark: %+v", got.Main)
				}
				if got.Plain.Mark != "" || got.Plain.Branch != "" || got.Plain.BranchIcon || got.Plain.Path != "~/notes" {
					t.Errorf("non-git header should show path alone: %+v", got.Plain)
				}
			}
			wantNotes := "entered worktree shop-ops on branch fix/ops-timeout|exited worktree to ~/Projects/Acme/shop"
			if strings.Join(got.Notes, "|") != wantNotes {
				t.Errorf("worktree feed notes = %v, want %q", got.Notes, wantNotes)
			}
			if screen.name == "desk" {
				joined := strings.Join(got.DeskCalls, "|")
				if !strings.Contains(joined, "EnterWorktree") || !strings.Contains(joined, "ExitWorktree") {
					t.Errorf("desktop timeline lost the worktree calls: %v", got.DeskCalls)
				}
			} else if len(got.RailBadges) < 2 {
				t.Errorf("phone timeline lost the worktree call badges: %v", got.RailBadges)
			}
		})
	}
}
