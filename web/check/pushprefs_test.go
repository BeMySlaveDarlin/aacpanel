package check

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/notify"
)

type prefsRow struct {
	Title    string `json:"title"`
	Sub      string `json:"sub"`
	Role     string `json:"role"`
	On       string `json:"on"`
	Disabled bool   `json:"disabled"`
	Lock     string `json:"lock"`
	Dim      string `json:"dim"`
}

type prefsShot struct {
	AlertPaging struct {
		Initial, Loaded, After, Next []int
		SeenIndex                    int
		Seen, AckButton              bool
	}
	CheckDefault, CheckOff, CheckOn bool
	ClaimKind, ClaimBack            bool
	Alerts                          struct {
		Door     string   `json:"door"`
		Heads    []string `json:"heads"`
		OldBlock bool     `json:"oldBlock"`
		Buttons  []string `json:"buttons"`
	} `json:"alerts"`
	Head   string   `json:"head"`
	Where  string   `json:"where"`
	Heads  []string `json:"heads"`
	Device struct {
		Row     *prefsRow `json:"row"`
		Buttons []string  `json:"buttons"`
	} `json:"device"`
	Rows  []prefsRow          `json:"rows"`
	Chips map[string][]string `json:"chips"`
	Idle  []string            `json:"idle"`
	Gets  int                 `json:"gets"`

	Question      []string `json:"question"`
	QuestionShown string   `json:"questionShown"`
	QuestionBack  []string `json:"questionBack"`
	Gone          []string `json:"gone"`

	AcmeOn            []string `json:"acmeOn"`
	InfraOn           []string `json:"infraOn"`
	SessionChipsAfter []string `json:"sessionChipsAfter"`
	ProjectSheet      struct {
		Heads []string `json:"heads"`
		Items []string `json:"items"`
	} `json:"projectSheet"`
	ProjectPicked      []string `json:"projectPicked"`
	SessionChipsPicked []string `json:"sessionChipsPicked"`

	ShopOn           []string `json:"shopOn"`
	StackChipsAfter  []string `json:"stackChipsAfter"`
	StackSheet       []string `json:"stackSheet"`
	StackPicked      []string `json:"stackPicked"`
	StackChipsPicked []string `json:"stackChipsPicked"`

	LimitOff                 []string `json:"limitOff"`
	LimitChips               []string `json:"limitChips"`
	LimitKind                []string `json:"limitKind"`
	CodexKind                []string `json:"codexKind"`
	AgyKind                  []string `json:"agyKind"`
	ReleaseKind              []string `json:"releaseKind"`
	RebootKind               []string `json:"rebootKind"`
	AccountKind              []string `json:"accountKind"`
	NodeKind                 []string `json:"nodeKind"`
	ServiceKind              []string `json:"serviceKind"`
	ServiceKindBack          []string `json:"serviceKindBack"`
	ServiceIdleOn            string   `json:"serviceIdleOn"`
	ServiceChipRemoved       []string `json:"serviceChipRemoved"`
	RemoteServiceChipRemoved []string `json:"remoteServiceChipRemoved"`
	ServiceGroupGone         bool     `json:"serviceGroupGone"`
	Services                 struct {
		Heads          []string `json:"heads"`
		Source         string   `json:"source"`
		Body           string   `json:"body"`
		LinkText       string   `json:"linkText"`
		LinkHref       string   `json:"linkHref"`
		LinkTarget     string   `json:"linkTarget"`
		LinkRel        string   `json:"linkRel"`
		SecondAcked    bool     `json:"secondAcked"`
		SecondHasSeen  bool     `json:"secondHasSeen"`
		SecondHasGotIt bool     `json:"secondHasGotIt"`
		AckedIDs       []int    `json:"ackedIds"`
		FirstAcked     bool     `json:"firstAckedAfter"`
	} `json:"services"`
	RemoteSessionChips []string `json:"remoteSessionChips"`
	RemoteLimitChips   []string `json:"remoteLimitChips"`
	RemoteSessionOff   []string `json:"remoteSessionOff"`
	RemoteLimitOff     []string `json:"remoteLimitOff"`
	RemoteStackChips   []string `json:"remoteStackChips"`
	IdleAfter          []string `json:"idleAfter"`

	Rules         []prefsRow `json:"rules"`
	ScrimCovers   bool       `json:"scrimCovers"`
	RuleOff       []int      `json:"ruleOff"`
	RuleShown     string     `json:"ruleShown"`
	RulesRowAfter string     `json:"rulesRowAfter"`

	Refused struct {
		Sent  []string `json:"sent"`
		Shown string   `json:"shown"`
		Toast string   `json:"toast"`
		Bad   bool     `json:"bad"`
	} `json:"refused"`
	LockedPuts  int      `json:"lockedPuts"`
	LockedShown []string `json:"lockedShown"`
	Test        string   `json:"test"`
	Back        bool     `json:"back"`
	Final       struct {
		Plugins map[string]map[string]bool `json:"plugins"`
	} `json:"final"`
	PluginsSent int `json:"pluginsSent"`
}

// sameSet says whether two lists hold the same words, in any order: the
// screen appends, the service sorts, and either is the same choice.
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// The choice of pushes is reached from the alerts screen, which keeps only a
// door to it: the device's own switch lives on the new screen, over the kinds
// of news. Every switch and chip writes the list it stands for — a kind to
// off, a contour or a project to sessions, a stack to stacks, a contour to
// limits, a rule to rules — and a save the service refuses is taken back. A
// desk has the same screen as a page over a section of the desktop shell.
func TestTheChoiceOfPushes(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{
		{"phone", runFixture},
		{"desk", runWideFixture},
	} {
		t.Run(screen.name, func(t *testing.T) {
			var got prefsShot
			screen.run(t, "pushprefs.html", &got)
			checkPushChoice(t, got)
		})
	}
}

func checkPushChoice(t *testing.T, got prefsShot) {
	t.Helper()
	paging := got.AlertPaging
	if len(paging.Initial) != 50 || len(paging.Loaded) != 55 || len(paging.After) != 50 {
		t.Errorf("alert pages did not restart after acknowledgement: first=%d loaded=%d after=%d", len(paging.Initial), len(paging.Loaded), len(paging.After))
	}
	pagingWant := make([]int, 0, 55)
	for id := 2; id <= 51; id++ {
		pagingWant = append(pagingWant, id)
	}
	pagingWant = append(pagingWant, 1, 52, 53, 54, 55)
	if !slices.Equal(paging.Next, pagingWant) || paging.SeenIndex != 50 || !paging.Seen || paging.AckButton {
		t.Errorf("the acknowledged alert is lost, repeated or outside its group: %+v", paging)
	}

	if got.Alerts.OldBlock || slices.Contains(got.Alerts.Buttons, "Test") || slices.Contains(got.Alerts.Buttons, "Turn off") {
		t.Errorf("the alerts screen still carries the old block of notifications: buttons %v", got.Alerts.Buttons)
	}
	if !strings.Contains(got.Alerts.Door, "on for this device") || !strings.Contains(got.Alerts.Door, "choose what reaches this device") ||
		strings.Contains(got.Alerts.Door, "same on every device") {
		t.Errorf("the door on the alerts screen reads %q, meant the state of this device and per-device scope", got.Alerts.Door)
	}
	if !got.Back {
		t.Error("the way back from the notifications does not lead to the alerts")
	}

	if got.Head != "Notifications" || got.Where != "what reaches phone" || strings.Join(got.Heads, "|") != "needs you|sessions|containers|the host" {
		t.Errorf("the screen is %q (%q) with groups %v", got.Head, got.Where, got.Heads)
	}
	d := got.Device.Row
	if d == nil || d.Title != "This device gets them" || d.Role != "switch" || d.On != "true" || d.Disabled ||
		d.Sub != "phone · the choice below is for this device only" {
		t.Errorf("the card of this device reads %+v", d)
	}
	if strings.Join(got.Device.Buttons, "|") != "Send a test" || got.Test != "Send a test notification?" {
		t.Errorf("the card of this device offers %v, and the test asks %q", got.Device.Buttons, got.Test)
	}
	if got.Gets != 1 {
		t.Errorf("the choice was read %d times, meant once", got.Gets)
	}

	want := []prefsRow{
		{Title: "A session calls you", Sub: "it was asked to — always comes", Role: "switch", On: "true", Disabled: true, Lock: "always"},
		{Title: "Check turn endings", Sub: "Claude (Sonnet/Haiku): questions, manual work, checklists", Role: "switch", On: "true"},
		{Title: "A question", Role: "switch", On: "true"},
		{Title: "Waits for a permission", Role: "switch", On: "true"},
		{Title: "A brief is ready", Role: "switch", On: "true"},
		{Title: "A claim is overdue", Role: "switch", On: "true"},
		{Title: "A long turn finished", Sub: "10 min and longer", Role: "switch", On: "true"},
		{Title: "A session closed by itself", Sub: "from the same places", Role: "switch", On: "false"},
		{Title: "A stack went down", Sub: "one push for the stack, not one per container", Role: "switch", On: "true"},
		{Title: "A container fell or is unhealthy", Sub: "while the rest of its stack runs", Role: "switch", On: "true"},
		{Title: "…and when it is back", Role: "switch", On: "false"},
		{Title: "Rules", Sub: "4 of 4 · Container eats CPU, Host CPU is loaded, Disk is filling up, The claude limit is running out"},
		{Title: "Probes stop answering", Sub: "3 · API Anthropic, API Google, API Telegram", Role: "switch", On: "true"},
		{Title: "A subscription limit past 80%", Role: "switch", On: "true"},
		{Title: "Codex updated itself", Sub: "past the release its protocol was checked against", Role: "switch", On: "true"},
		{Title: "Gemini (agy) updated", Sub: "past the release its protocol was checked against", Role: "switch", On: "true"},
		{Title: "A new release of the panel", Sub: "once a release, from GitHub", Role: "switch", On: "true"},
		{Title: "Sessions after a host reboot", Sub: "one report after automatic recovery", Role: "switch", On: "true"},
		{Title: "The home of an account drifted apart", Sub: "what came back into shared, and a copy kept aside", Role: "switch", On: "true"},
		{Title: "Plugin events", Sub: "each event is also chosen in the plugin's settings", Role: "switch", On: "true"},
		{Title: "Machine out of reach", Sub: "unreachable for 3 min, revoked key, and back", Role: "switch", On: "true"},
		{Title: "A service of the host calls", Role: "switch", On: "true"},
		{Title: "The panel went blind", Sub: "otherwise a failure passes in silence", Role: "switch", On: "true", Disabled: true, Lock: "always"},
	}
	if !got.ClaimKind || !got.ClaimBack {
		t.Errorf("the overdue claim kind did not save its choice: off=%v back=%v", got.ClaimKind, got.ClaimBack)
	}
	if !got.CheckDefault || !got.CheckOff || !got.CheckOn {
		t.Errorf("turn classifier switch: %+v", got)
	}
	if len(got.Rows) != len(want) {
		t.Fatalf("rows drawn: %+v", got.Rows)
	}
	for i, w := range want {
		if got.Rows[i] != w {
			t.Errorf("row %d reads %+v, meant %+v", i, got.Rows[i], w)
		}
	}
	if got.LockedPuts != 0 || strings.Join(got.LockedShown, " ") != "true true" {
		t.Errorf("a call and a blind panel moved when pressed: %d saves, shown %v", got.LockedPuts, got.LockedShown)
	}

	chips := map[string]string{
		"sessions": "personal|work|acme (off)|infra (off)",
		"stacks":   "acme-dev (off)|acme-top (off)|shop (off)",
		"limits":   "personal|work|acme",
		"services": "nightly-backup (off)|2~nightly-backup (off)",
	}
	for what, w := range chips {
		if strings.Join(got.Chips[what], "|") != w {
			t.Errorf("the chips of %s read %v, meant %s", what, got.Chips[what], w)
		}
	}
	if strings.Join(got.Idle, "") != "0000" || strings.Join(got.IdleAfter, "") != "0011" {
		t.Errorf("chips stand quiet %v, then %v — they go quiet only when the kinds they choose for are off", got.Idle, got.IdleAfter)
	}

	if !sameSet(got.Question, []string{"ask", "back", "gone"}) || got.QuestionShown != "false" {
		t.Errorf("turning off a question sent off %v and shows %q", got.Question, got.QuestionShown)
	}
	if !sameSet(got.QuestionBack, []string{"back", "gone"}) || !sameSet(got.Gone, []string{"back"}) {
		t.Errorf("turning kinds back on sent off %v, then %v", got.QuestionBack, got.Gone)
	}

	const infra = "/srv/proj/acme/infra"
	const panel = "/srv/proj/panel"
	if !sameSet(got.AcmeOn, []string{infra}) || len(got.InfraOn) != 0 {
		t.Errorf("hearing acme and infra again sent sessions %v, then %v", got.AcmeOn, got.InfraOn)
	}
	if strings.Join(got.SessionChipsAfter, "|") != "personal|work|acme" {
		t.Errorf("after infra is heard again the chips read %v — a project is a chip while it is quiet", got.SessionChipsAfter)
	}
	if strings.Join(got.ProjectSheet.Heads, "|") != "personal|work|acme" || len(got.ProjectSheet.Items) != 5 ||
		got.ProjectSheet.Items[0] != "panel | "+panel {
		t.Errorf("the projects offered: %+v", got.ProjectSheet)
	}
	if !sameSet(got.ProjectPicked, []string{panel}) || strings.Join(got.SessionChipsPicked, "|") != "personal|work|acme|panel (off)" {
		t.Errorf("quieting panel sent sessions %v, the chips read %v", got.ProjectPicked, got.SessionChipsPicked)
	}

	if !sameSet(got.ShopOn, []string{"acme-dev", "acme-top"}) ||
		strings.Join(got.StackChipsAfter, "|") != "acme-dev (off)|acme-top (off)" {
		t.Errorf("hearing shop again sent stacks %v, the chips read %v", got.ShopOn, got.StackChipsAfter)
	}
	if strings.Join(got.StackSheet, "|") != "home-assistant|panel|shop" {
		t.Errorf("the stacks offered: %v — only those not quiet yet", got.StackSheet)
	}
	if !sameSet(got.StackPicked, []string{"acme-dev", "acme-top", "home-assistant"}) ||
		!slices.Contains(got.StackChipsPicked, "home-assistant (off)") {
		t.Errorf("quieting home-assistant sent stacks %v, the chips read %v", got.StackPicked, got.StackChipsPicked)
	}

	// acme has no config directory: the choice names it by its key.
	if !sameSet(got.LimitOff, []string{"contour:3"}) || strings.Join(got.LimitChips, "|") != "personal|work|acme (off)" {
		t.Errorf("quieting the limits of acme sent limits %v, the chips read %v", got.LimitOff, got.LimitChips)
	}
	if !slices.Contains(got.LimitKind, "limit") {
		t.Errorf("turning the limits off sent off %v", got.LimitKind)
	}
	if !slices.Contains(got.CodexKind, "codex") {
		t.Errorf("turning the updates of codex off sent off %v", got.CodexKind)
	}
	if !slices.Contains(got.AgyKind, "agy") {
		t.Errorf("turning the updates of agy off sent off %v", got.AgyKind)
	}
	if !slices.Contains(got.ReleaseKind, "release") {
		t.Errorf("turning the releases of the panel off sent off %v", got.ReleaseKind)
	}
	if !slices.Contains(got.RebootKind, "reboot") {
		t.Errorf("turning reboot reports off sent off %v", got.RebootKind)
	}
	if !slices.Contains(got.AccountKind, "account") {
		t.Errorf("turning the drift of the homes of accounts off sent off %v", got.AccountKind)
	}
	if !slices.Contains(got.NodeKind, "node") {
		t.Errorf("turning unreachable machines off sent off %v", got.NodeKind)
	}
	if !slices.Contains(got.ServiceKind, "service") || got.ServiceIdleOn != "1" || slices.Contains(got.ServiceKindBack, "service") {
		t.Errorf("service switch wrong: off=%v idle=%q back=%v", got.ServiceKind, got.ServiceIdleOn, got.ServiceKindBack)
	}
	if !slices.Equal(got.ServiceChipRemoved, []string{"2~nightly-backup"}) || len(got.RemoteServiceChipRemoved) != 0 || !got.ServiceGroupGone {
		t.Errorf("service chip removal wrong: first=%v second=%v gone=%v", got.ServiceChipRemoved, got.RemoteServiceChipRemoved, got.ServiceGroupGone)
	}
	if !strings.Contains(strings.Join(got.Alerts.Heads, "|"), "notifications|alerts|degradations") {
		t.Errorf("empty services group was shown: %v", got.Alerts.Heads)
	}
	sv := got.Services
	if strings.Join(sv.Heads, "|") != "notifications|from services|alerts|degradations" {
		t.Errorf("alerts group heads = %v, want from services above alerts", sv.Heads)
	}
	if sv.Source != "nightly-backup" || sv.Body != "Snapshot failed.\nCheck disk space on archive volume." ||
		sv.LinkText != "Open status.example" || sv.LinkHref != "https://status.example/jobs/101" ||
		sv.LinkTarget != "_blank" || sv.LinkRel != "noopener noreferrer" ||
		!sv.SecondAcked || !sv.SecondHasSeen || sv.SecondHasGotIt ||
		!slices.Equal(sv.AckedIDs, []int{101}) || !sv.FirstAcked {
		t.Errorf("service alerts UI mismatch: %+v", sv)
	}
	if !slices.Contains(got.RemoteSessionChips, "mini · personal") || !slices.Contains(got.RemoteLimitChips, "mini · personal") {
		t.Errorf("remote contour chip missing: sessions=%v limits=%v", got.RemoteSessionChips, got.RemoteLimitChips)
	}
	if !slices.Contains(got.RemoteSessionOff, "2~contour:1") || !slices.Contains(got.RemoteLimitOff, "2~contour:1") {
		t.Errorf("muting remote contour sent sessions=%v limits=%v, want 2~contour:1", got.RemoteSessionOff, got.RemoteLimitOff)
	}
	if !slices.Contains(got.RemoteStackChips, "mini · shop (off)") {
		t.Errorf("muted remote stack chip missing machine name: %v", got.RemoteStackChips)
	}

	if !got.ScrimCovers {
		t.Error("a press at the side of the screen under an open sheet misses its scrim — the screen under it stays pressable")
	}
	if len(got.Rules) != 5 {
		t.Fatalf("the rules listed: %+v", got.Rules)
	}
	down := got.Rules[4]
	if down.Title != "The whole stack is down" || down.On != "false" || !down.Disabled || down.Lock != "never" ||
		down.Sub != "never pushes: the stack pushes that itself" {
		t.Errorf("the rule that a whole stack is down reads %+v — it never pushes and cannot be turned on", down)
	}
	if off := got.Rules[3]; off.Dim != "1" || off.Sub != "the rule is off" || off.Disabled || off.On != "true" {
		t.Errorf("a rule that is itself off reads %+v", off)
	}
	if !slices.Equal(got.RuleOff, []int{3}) || got.RuleShown != "false" {
		t.Errorf("turning off a rule sent rules %v and shows %q", got.RuleOff, got.RuleShown)
	}
	if !strings.HasPrefix(got.RulesRowAfter, "3 of 4 · ") || strings.Contains(got.RulesRowAfter, "Host CPU") {
		t.Errorf("the row of the rules still reads %q after one was turned off", got.RulesRowAfter)
	}

	if !slices.Contains(got.Refused.Sent, "brief") || got.Refused.Shown != "true" ||
		!strings.Contains(got.Refused.Toast, "The choice was not saved") || !got.Refused.Bad {
		t.Errorf("a refused save: sent %v, the switch shows %q, the note %q (bad %v) — meant taken back with a note",
			got.Refused.Sent, got.Refused.Shown, got.Refused.Toast, got.Refused.Bad)
	}
	if off, ok := got.Final.Plugins["gh_acme"]["ci_failed"]; !ok || off {
		t.Errorf("saving Notifications dropped or altered plugin prefs: %+v", got.Final.Plugins)
	}
	// Another window muted pr_merged after the screen opened; the screen's
	// saves must not bring back the plugin choice it loaded.
	if off, ok := got.Final.Plugins["gh_acme"]["pr_merged"]; !ok || off {
		t.Errorf("saving Notifications overwrote a newer plugin choice: %+v", got.Final.Plugins)
	}
	if got.PluginsSent != 0 {
		t.Errorf("Notifications sent the plugin choice in %d saves; it does not show it and must leave it to the service", got.PluginsSent)
	}
}

// Every kind a person can mute (including via a push notification's Quiet
// button) must have a switch on the Notifications screen so a muted kind can
// always be turned back on, and the screen must not wire an unknown kind.
func TestEveryQuietKindHasASwitchOnNotifications(t *testing.T) {
	src := srcFiles(t)["src/screens/notifications.js"]
	if src == "" {
		t.Fatal("src/screens/notifications.js not found")
	}
	re := regexp.MustCompile(`on=\$\{heard\("([a-z]+)"\)\}\s+onFlip=\$\{kind\("([a-z]+)"\)\}`)
	onScreen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		if m[1] != m[2] {
			t.Errorf("mismatched switch in notifications.js: heard(%q) vs kind(%q)", m[1], m[2])
		}
		onScreen[m[1]] = true
	}
	want := map[string]bool{}
	for _, k := range notify.KindsOff() {
		want[k] = true
		if !onScreen[k] {
			t.Errorf("notify kind %q can be muted (in kindsOff), but web/src/screens/notifications.js has no switch to turn it back on", k)
		}
	}
	for k := range onScreen {
		if !want[k] {
			t.Errorf("notifications.js has a switch for %q, which is not in notify.KindsOff()", k)
		}
	}
}

func TestTurnCheckCopy(t *testing.T) {
	cases := []struct {
		name    string
		sources map[string]any
		want    map[string]any
	}{
		{
			"legacy server omits turnChecks",
			map[string]any{},
			map[string]any{"title": "Check turn endings", "sub": "Claude (Sonnet/Haiku): questions, manual work, checklists"},
		},
		{
			"claude only",
			map[string]any{"agents": []string{"claude"}, "turnChecks": []any{
				map[string]any{"agent": "claude", "model": "sonnet", "questions": true, "manual": true, "checklist": true, "checklistModel": "haiku"},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Claude (Sonnet/Haiku): questions, manual work, checklists"},
		},
		{
			"all three current defaults",
			map[string]any{"agents": []string{"claude", "codex", "agy"}, "turnChecks": []any{
				map[string]any{"agent": "claude", "model": "sonnet", "questions": true, "manual": true, "checklist": true, "checklistModel": "haiku"},
				map[string]any{"agent": "codex", "model": "gpt-6-luna", "effort": "low", "questions": true},
				map[string]any{"agent": "agy", "model": "gemini-4-hydrogen", "effort": "low", "questions": true, "checklist": true},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Claude (Sonnet/Haiku): questions, manual work, checklists · Codex (gpt-6-luna low): questions · Gemini (gemini-4-hydrogen low): questions, checklists"},
		},
		{
			"all three with codex checklist enabled",
			map[string]any{"agents": []string{"claude", "codex", "agy"}, "turnChecks": []any{
				map[string]any{"agent": "claude", "model": "sonnet", "questions": true, "manual": true, "checklist": true, "checklistModel": "haiku"},
				map[string]any{"agent": "codex", "model": "gpt-6-luna", "effort": "low", "questions": true, "checklist": true},
				map[string]any{"agent": "agy", "model": "gemini-4-hydrogen", "effort": "low", "questions": true, "checklist": true},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Claude (Sonnet/Haiku): questions, manual work, checklists · Codex (gpt-6-luna low): questions, checklists · Gemini (gemini-4-hydrogen low): questions, checklists"},
		},
		{
			"codex only questions",
			map[string]any{"agents": []string{"codex"}, "turnChecks": []any{
				map[string]any{"agent": "codex", "model": "gpt-6-luna", "effort": "low", "questions": true},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Codex (gpt-6-luna low): questions"},
		},
		{
			"codex only with checklist",
			map[string]any{"agents": []string{"codex"}, "turnChecks": []any{
				map[string]any{"agent": "codex", "model": "gpt-6-luna", "effort": "low", "questions": true, "checklist": true},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Codex (gpt-6-luna low): questions, checklists"},
		},
		{
			"gemini only",
			map[string]any{"agents": []string{"agy"}, "turnChecks": []any{
				map[string]any{"agent": "agy", "model": "gemini-4-hydrogen", "effort": "low", "questions": true, "checklist": true},
			}},
			map[string]any{"title": "Check turn endings", "sub": "Gemini (gemini-4-hydrogen low): questions, checklists"},
		},
		{
			"disabled for codex and gemini",
			map[string]any{"agents": []string{"codex", "agy"}, "turnChecks": []any{}},
			map[string]any{"title": "Check turn endings", "sub": "not active for Codex, Gemini"},
		},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.sources}
	}
	got := runModuleJS(t, "src/screens/notifications.js", "turnCheckCopy", calls)
	for i, c := range cases {
		if m, ok := got[i].(map[string]any); !ok || m["title"] != c.want["title"] || m["sub"] != c.want["sub"] {
			t.Errorf("%s: got %#v, want %#v", c.name, got[i], c.want)
		}
	}
}
