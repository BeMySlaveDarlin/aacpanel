package check

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type eatenPart struct {
	Name     string   `json:"name"`
	Value    string   `json:"value"`
	Keyed    bool     `json:"keyed"`
	Bar      *int     `json:"bar"`
	Sessions []string `json:"sessions"`
}

type eatenRead struct {
	Tabs    []string    `json:"tabs"`
	Parts   []eatenPart `json:"parts"`
	Foot    string      `json:"foot"`
	Collect string      `json:"collect"`
}

type eatenAsk struct {
	By      string `json:"by"`
	Account string `json:"account"`
	From    string `json:"from"`
	To      string `json:"to"`
}

func part(name, value string, bar int, sessions ...string) eatenPart {
	return eatenPart{Name: name, Value: value, Keyed: true, Bar: &bar, Sessions: sessions}
}

// checkEaten compares what the card shows of a window with what is meant,
// the foot apart.
func checkEaten(t *testing.T, what string, got eatenRead, tabs []string, parts []eatenPart) {
	t.Helper()
	if !reflect.DeepEqual(got.Tabs, tabs) {
		t.Errorf("%s: the tabs read %v, meant %v", what, got.Tabs, tabs)
	}
	if len(got.Parts) != len(parts) {
		t.Errorf("%s: the card shows %d parts, meant %d:\n%+v", what, len(got.Parts), len(parts), got.Parts)
		return
	}
	for i, want := range parts {
		g := got.Parts[i]
		if g.Name != want.Name || g.Value != want.Value || !g.Keyed || g.Bar == nil || *g.Bar != *want.Bar ||
			!reflect.DeepEqual(g.Sessions, want.Sessions) {
			bar := -1
			if g.Bar != nil {
				bar = *g.Bar
			}
			t.Errorf("%s: part %d reads %s %s (keyed %v, bar %d%%) %q\nmeant %s %s (bar %d%%) %q", what, i, g.Name, g.Value,
				g.Keyed, bar, g.Sessions, want.Name, want.Value, *want.Bar, want.Sessions)
		}
	}
}

// The card of an account says who ate each of its windows, as the showcase
// lays it out: a project a line with its key, its share and a short bar, the
// sessions under it that run on the account now or went to another account,
// with where and when, and last the other part — the sessions closed since,
// the subagents' share of every session and the conversations no session
// names. It asks Usage for the account's spend since the window began, its
// reset less its length. As it opens it starts a round of what is new, and
// reads the shares again once the round brought something; Collect starts
// one more. Another tab asks another window, and the card of an account
// opens on the first window it has. Codex accounts show who ate their windows
// too, listing codex sessions by their shown names rather than internal
// codex-<tail> ids. Unsupported agents (agy) ask nothing and say why.
func TestTheCardOfAnAccountSaysWhoAteItsWindows(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Five, Fresh, Seven, Weekly, Codex, Agy eatenRead
				Asked5, AskedFresh, Asked7             []eatenAsk
				AskedCodex, AskedAgy                   []eatenAsk
				StartedAtOpen, Collected               int
				Other                                  struct {
					Text  string
					Asked int
				}
				Resets struct{ Five, Seven int64 }
			}
			screen.run(t, "accounteaten.html", &got)

			for name, c := range map[string]struct {
				asked []eatenAsk
				from  int64
			}{"five hours": {got.Asked5, got.Resets.Five}, "five hours after the round": {got.AskedFresh, got.Resets.Five},
				"seven days": {got.Asked7, got.Resets.Seven}} {
				var by []string
				for _, a := range c.asked {
					by = append(by, a.By)
					if a.Account != "21" || a.From != strconv.FormatInt(c.from, 10) || a.To != "" {
						t.Errorf("%s: the card asked %+v, meant account 21 from %d, the window's reset less its "+
							"length, to now", name, a, c.from)
					}
				}
				if strings.Join(by, ",") != "project,session" {
					t.Errorf("%s: the card asked by %v, meant by project and by session once each", name, by)
				}
			}
			if got.StartedAtOpen != 1 || got.Collected != 1 {
				t.Errorf("the card started %d rounds as it opened and %d on Collect, meant one each",
					got.StartedAtOpen, got.Collected)
			}

			five := []string{"5h window *", "7d window"}
			checkEaten(t, "the five hours", got.Five, five, []eatenPart{
				part("wb-parser", "37%", 37, "wb-parser · on this account · 28%",
					"wb-parser-ozon · moved to evirma-2 · 25 min ago · 9%"),
				part("infra", "25%", 25, "infra · moved to evirma-2 · 40 min ago · 25%"),
				part("harness-rework", "15%", 15, "harness-rework · moved to evirma-2 · 1 h ago · 15%"),
				part("other", "23%", 23, "1 closed session · 14%", "subagents and runs · 9%"),
			})
			if !strings.HasSuffix(got.Five.Foot, "as collected 3 min ago.") || got.Five.Collect == "" {
				t.Errorf("the foot reads %q with Collect %q", got.Five.Foot, got.Five.Collect)
			}
			checkEaten(t, "the five hours after the round", got.Fresh, five, []eatenPart{
				part("wb-parser", "52%", 52, "wb-parser · on this account · 45%",
					"wb-parser-ozon · moved to evirma-2 · 25 min ago · 6.9%"),
				part("infra", "19%", 19, "infra · moved to evirma-2 · 40 min ago · 19%"),
				part("harness-rework", "12%", 12, "harness-rework · moved to evirma-2 · 1 h ago · 12%"),
				part("other", "18%", 18, "1 closed session · 11%", "subagents and runs · 6.9%"),
			})
			if !strings.Contains(got.Fresh.Foot, " s ago.") {
				t.Errorf("after the round the foot reads %q, meant a collection seconds old", got.Fresh.Foot)
			}
			checkEaten(t, "the seven days", got.Seven, []string{"5h window", "7d window *"}, []eatenPart{
				part("wb-parser", "75%", 75, "wb-parser · on this account · 75%"),
				part("other", "25%", 25, "1 closed session · 25%"),
			})
			checkEaten(t, "an account with no window of five hours", got.Weekly, []string{"5h window", "7d window *"}, []eatenPart{
				part("other", "100%", 100, "2 closed sessions · 100%"),
			})
			var codexBy []string
			for _, a := range got.AskedCodex {
				codexBy = append(codexBy, a.By)
				if a.Account != "23" || a.From != strconv.FormatInt(got.Resets.Five, 10) || a.To != "" {
					t.Errorf("codex five hours: the card asked %+v, meant account 23 from %d", a, got.Resets.Five)
				}
			}
			if strings.Join(codexBy, ",") != "project,session" {
				t.Errorf("codex five hours: the card asked by %v, meant by project and by session", codexBy)
			}
			checkEaten(t, "a codex account", got.Codex, five, []eatenPart{
				part("wb-parser", "55%", 55, "refactor-auth · on this account · 40%",
					"codex-worker · moved to evirma-cx-2 · 30 min ago · 15%"),
				part("infra", "25%", 25, "infra · on this account · 25%"),
				part("other", "20%", 20, "1 closed session · 10%", "subagents and runs · 10%"),
			})
			var agyBy []string
			for _, a := range got.AskedAgy {
				agyBy = append(agyBy, a.By)
				if a.Account != "25" || a.From != strconv.FormatInt(got.Resets.Five, 10) || a.To != "" {
					t.Errorf("agy five hours: the card asked %+v, meant account 25 from %d", a, got.Resets.Five)
				}
			}
			if strings.Join(agyBy, ",") != "project,session" {
				t.Errorf("agy five hours: the card asked by %v, meant by project and by session", agyBy)
			}
			checkEaten(t, "an agy account", got.Agy, five, []eatenPart{
				part("wb-parser", "60%", 60, "gemini-plan · on this account · 60%"),
				part("infra", "30%", 30, "infra · on this account · 30%"),
				part("other", "10%", 10, "subagents · 10%"),
			})
			if got.Other.Asked != 0 || !strings.Contains(got.Other.Text, "does not collect usage for other sessions") {
				t.Errorf("the card of an unsupported account asked %d times and says %q", got.Other.Asked, got.Other.Text)
			}
		})
	}
}
