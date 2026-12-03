package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// checkAskedFor says whether every question asked names the account and the
// questions are the ones meant, whatever the order the page asked them in.
func checkAskedFor(t *testing.T, what string, asked []string, account string, kinds ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, a := range asked {
		kind, named, _ := strings.Cut(a, " ")
		if named != account {
			t.Errorf("%s: %s asked for account %q, meant %s", what, kind, named, account)
		}
		seen[kind] = true
	}
	for _, kind := range kinds {
		if !seen[kind] {
			t.Errorf("%s: %s was not asked again (asked %v)", what, kind, asked)
		}
	}
}

// Usage on a phone narrows to an account of claude with a row of chips under
// the contours: each account by its name, its contour before it where another
// contour has one of that name, codex's none, and none at all on a root not
// laid out for accounts. A pick goes with every question the page asks.
func TestUsageOnAPhoneNarrowsToAnAccount(t *testing.T) {
	var got struct {
		Rows0, Rows [][]string
		Asked, On   []string
	}
	runFixture(t, "usageaccount.html", &got)
	periods := []string{"today", "7 days", "30 days", "all time"}
	contours := []string{"all", "evirma", "algo"}
	if !reflect.DeepEqual(got.Rows0, [][]string{contours, periods}) {
		t.Errorf("on a root not laid out for accounts the filters read %v", got.Rows0)
	}
	accounts := []string{"any account", "evirma-1", "Evirma · main", "Algo · main"}
	if !reflect.DeepEqual(got.Rows, [][]string{contours, accounts, periods}) {
		t.Errorf("the filters read %v, meant the accounts of claude between the contours and the periods", got.Rows)
	}
	checkAskedFor(t, "a pick of evirma-1", got.Asked, "21", "summary", "series", "breakdown:project", "breakdown:session")
	if !slices.Contains(got.On, "evirma-1") {
		t.Errorf("after the pick the chips taken are %v", got.On)
	}
}

// Usage on a desk narrows the four tiles of the period to an account of claude
// with a switch beside the one of the period, and a layer opened from a tile
// asks for the account picked. A root not laid out for accounts has no switch.
func TestUsageOnADeskNarrowsToAnAccount(t *testing.T) {
	var got struct{ Switch0, Switch, Asked, On []string }
	var raw map[string]any
	runWideFixture(t, "usageaccount.html", &raw)
	pick := func(key string) []string {
		var out []string
		list, _ := raw[key].([]any)
		for _, v := range list {
			out = append(out, v.(string))
		}
		return out
	}
	got.Switch0, got.Switch, got.Asked, got.On = pick("switch0"), pick("switch"), pick("asked"), pick("on")
	if len(got.Switch0) != 0 {
		t.Errorf("on a root not laid out for accounts the switch reads %v", got.Switch0)
	}
	if want := []string{"any account", "evirma-1", "Evirma · main", "Algo · main"}; !reflect.DeepEqual(got.Switch, want) {
		t.Errorf("the switch reads %v, meant %v", got.Switch, want)
	}
	checkAskedFor(t, "a pick of evirma-1", got.Asked, "21", "series", "breakdown:project", "models", "summary", "tools")
	if !reflect.DeepEqual(got.On, []string{"evirma-1"}) {
		t.Errorf("after the pick the switch stands on %v", got.On)
	}
	checkAskedFor(t, "the layer of the projects", pick("layer_projects"), "21", "breakdown:project")
	checkAskedFor(t, "the layer of the models", pick("layer_models"), "21", "models", "summary")
	checkAskedFor(t, "the layer of the tools", pick("layer_tools"), "21", "tools")
}
