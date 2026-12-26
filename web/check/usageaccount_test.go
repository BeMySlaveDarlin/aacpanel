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

// Usage on a phone narrows to an account of claude or codex with a row of chips
// under the contours: each account by its name, qualified when another account
// shares that name, and none on a root not laid out for accounts. A pick goes
// with every question the page asks, and codex sessions render by shown names.
func TestUsageOnAPhoneNarrowsToAnAccount(t *testing.T) {
	var got struct {
		Rows0, Rows                            [][]string
		Asked, On, LimitsAll, LimitsPicked     []string
		CodexAsked, CodexLimits, CodexSessions []string
		AgyAsked                               []string
		Gone                                   struct{ Asked, On, Limits []string }
	}
	runFixture(t, "usageaccount.html", &got)
	periods := []string{"today", "7 days", "30 days", "all time"}
	contours := []string{"all", "evirma", "algo"}
	if !reflect.DeepEqual(got.Rows0, [][]string{contours, periods}) {
		t.Errorf("on a root not laid out for accounts the filters read %v", got.Rows0)
	}
	accounts := []string{"any account", "evirma-1", "Evirma · main", "Algo · main", "cx", "gx"}
	if !reflect.DeepEqual(got.Rows, [][]string{contours, accounts, periods}) {
		t.Errorf("the filters read %v, meant the accounts of claude, codex and agy between the contours and the periods", got.Rows)
	}
	checkAskedFor(t, "a pick of evirma-1", got.Asked, "21", "summary", "series", "breakdown:project", "breakdown:session")
	if !slices.Contains(got.On, "evirma-1") {
		t.Errorf("after the pick the chips taken are %v", got.On)
	}
	if len(got.LimitsAll) != 1 || !strings.HasPrefix(got.LimitsAll[0], "Evirma: ") {
		t.Errorf("with no account picked the limits read %v, meant the contour's", got.LimitsAll)
	}
	if len(got.LimitsPicked) != 1 || !strings.HasPrefix(got.LimitsPicked[0], "evirma-1: ") ||
		!strings.Contains(got.LimitsPicked[0], "60") || !strings.Contains(got.LimitsPicked[0], "71") {
		t.Errorf("with evirma-1 picked the limits read %v, meant its own windows, 60%% and 71%%", got.LimitsPicked)
	}
	checkAskedFor(t, "a pick of codex cx", got.CodexAsked, "23", "summary", "series", "breakdown:project", "breakdown:session")
	checkAskedFor(t, "a pick of agy gx", got.AgyAsked, "25", "summary", "series", "breakdown:project", "breakdown:session")
	if len(got.CodexLimits) != 1 || !strings.HasPrefix(got.CodexLimits[0], "cx [Codex]: ") ||
		!strings.Contains(got.CodexLimits[0], "25") || !strings.Contains(got.CodexLimits[0], "48") {
		t.Errorf("with codex cx picked the limits read %v, meant Codex badge with 25%% and 48%%", got.CodexLimits)
	}
	if len(got.CodexSessions) != 2 || !strings.HasPrefix(got.CodexSessions[0], "codex-audit") ||
		!strings.HasPrefix(got.CodexSessions[1], "algo-bot") {
		t.Errorf("codex sessions read %v, meant shown names codex-audit and algo-bot", got.CodexSessions)
	}
	checkAskedFor(t, "the account gone from the map", got.Gone.Asked, "-", "summary", "series", "breakdown:project",
		"breakdown:session")
	if !slices.Contains(got.Gone.On, "any account") || slices.Contains(got.Gone.On, "evirma-1") {
		t.Errorf("after evirma-1 left the map the chips taken are %v, meant any account", got.Gone.On)
	}
	if len(got.Gone.Limits) != 1 || !strings.HasPrefix(got.Gone.Limits[0], "Evirma: ") {
		t.Errorf("after evirma-1 left the map the limits read %v, meant the contour's", got.Gone.Limits)
	}
}

// Usage on a desk narrows the four tiles of the period to an account of claude
// or codex with a switch beside the one of the period, and a layer opened from
// a tile asks for the account picked. A root not laid out for accounts has no switch.
func TestUsageOnADeskNarrowsToAnAccount(t *testing.T) {
	var got struct{ Switch0, Switch, Asked, CodexAsked, AgyAsked, On []string }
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
	got.Switch0, got.Switch, got.Asked, got.CodexAsked, got.AgyAsked, got.On = pick("switch0"), pick("switch"), pick("asked"), pick("codexAsked"), pick("agyAsked"), pick("on")
	if len(got.Switch0) != 0 {
		t.Errorf("on a root not laid out for accounts the switch reads %v", got.Switch0)
	}
	if want := []string{"any account", "evirma-1", "Evirma · main", "Algo · main", "cx", "gx"}; !reflect.DeepEqual(got.Switch, want) {
		t.Errorf("the switch reads %v, meant %v", got.Switch, want)
	}
	checkAskedFor(t, "a pick of codex cx", got.CodexAsked, "23", "series", "breakdown:project", "models", "summary", "tools")
	checkAskedFor(t, "a pick of agy gx", got.AgyAsked, "25", "series", "breakdown:project", "models", "summary", "tools")
	checkAskedFor(t, "a pick of evirma-1", got.Asked, "21", "series", "breakdown:project", "models", "summary", "tools")
	if !reflect.DeepEqual(got.On, []string{"evirma-1"}) {
		t.Errorf("after the pick the switch stands on %v", got.On)
	}
	checkAskedFor(t, "the layer of the projects", pick("layer_projects"), "21", "breakdown:project")
	if want := []string{"codex-audit", "algo-bot"}; !reflect.DeepEqual(pick("deskSessions"), want) {
		t.Errorf("desktop breakdown sessions read %v, meant %v", pick("deskSessions"), want)
	}
	checkAskedFor(t, "the layer of the models", pick("layer_models"), "21", "models", "summary")
	checkAskedFor(t, "the layer of the tools", pick("layer_tools"), "21", "tools")
	gone, _ := raw["gone"].(map[string]any)
	var goneAsked, goneOn []string
	for _, v := range gone["asked"].([]any) {
		goneAsked = append(goneAsked, v.(string))
	}
	for _, v := range gone["on"].([]any) {
		goneOn = append(goneOn, v.(string))
	}
	checkAskedFor(t, "the account gone from the map", goneAsked, "-", "series", "breakdown:project", "models", "summary", "tools")
	if !reflect.DeepEqual(goneOn, []string{"any account"}) {
		t.Errorf("after the account picked left the map the switch stands on %v, meant any account", goneOn)
	}
}
