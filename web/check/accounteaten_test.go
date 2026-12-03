package check

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type eatenSession struct {
	Name  string `json:"name"`
	Sub   string `json:"sub"`
	Value string `json:"value"`
}

type eatenRead struct {
	Tabs     []string       `json:"tabs"`
	Legend   []string       `json:"legend"`
	Sessions []eatenSession `json:"sessions"`
	Foot     string         `json:"foot"`
}

type eatenAsk struct {
	By      string `json:"by"`
	Account string `json:"account"`
	From    string `json:"from"`
	To      string `json:"to"`
}

// The card of an account says who ate each of its windows: it asks Usage for
// the spend of the account since the window began — its reset less its
// length — by project and by session, and shows the share of every project
// and every session of what was spent, a session that left the account with
// the account it went to, one running on it now saying so, the conversations
// of one session summed. Another tab asks another window. A codex account
// asks nothing and says its usage is not collected.
func TestTheCardOfAnAccountSaysWhoAteItsWindows(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Five, Seven    eatenRead
				Asked5, Asked7 []eatenAsk
				Codex          struct {
					Text  string
					Asked int
				}
				Resets struct{ Five, Seven int64 }
			}
			screen.run(t, "accounteaten.html", &got)

			for name, c := range map[string]struct {
				asked []eatenAsk
				from  int64
			}{"five hours": {got.Asked5, got.Resets.Five}, "seven days": {got.Asked7, got.Resets.Seven}} {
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

			five := eatenRead{
				Tabs:   []string{"5h window *", "7d window"},
				Legend: []string{"wb-parser 40%", "infra 25%", "outside the map 20%", "harness-rework 15%"},
				Sessions: []eatenSession{
					{"wb-parser", "wb-parser · on this account", "31%"},
					{"infra", "infra · moved to evirma-2 · 40 min ago", "25%"},
					{"harness-rework", "harness-rework · moved to evirma-2 · 1 h ago", "15%"},
					{"lab", "outside the map", "14%"},
					{"wb-parser-ozon", "wb-parser · moved to evirma-2 · 25 min ago", "9%"},
					{"/tmp/y", "outside the map", "6%"},
				},
				Foot: "Shares of the tokens spent on the account since the window began, as collected 3 min ago.",
			}
			if !reflect.DeepEqual(got.Five, five) {
				t.Errorf("the five hours read\n%+v\nmeant\n%+v", got.Five, five)
			}
			seven := eatenRead{
				Tabs:   []string{"5h window", "7d window *"},
				Legend: []string{"wb-parser 75%", "infra 25%"},
				Sessions: []eatenSession{
					{"wb-parser", "wb-parser · on this account", "75%"},
					{"infra", "infra", "25%"},
				},
				Foot: five.Foot,
			}
			if !reflect.DeepEqual(got.Seven, seven) {
				t.Errorf("the seven days read\n%+v\nmeant\n%+v", got.Seven, seven)
			}
			if got.Codex.Asked != 0 || !strings.Contains(got.Codex.Text, "collects the usage of claude's sessions alone") {
				t.Errorf("the card of a codex account asked %d times and says %q", got.Codex.Asked, got.Codex.Text)
			}
		})
	}
}
