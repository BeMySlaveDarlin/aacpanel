package check

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"aacpanel/internal/schema"
)

type restartSettings struct {
	Enabled bool           `json:"enabled"`
	Patch   map[string]any `json:"patch"`
	SavedOn string         `json:"savedOn"`
}

func checkRestartSettings(t *testing.T, got restartSettings) {
	t.Helper()
	want := map[string]any{"launchSet": map[string]any{
		"autoRestart": true, "contextCap": float64(90), "restartIntent": "Read the saved handoff",
	}}
	if !got.Enabled || got.SavedOn != "true" || !reflect.DeepEqual(got.Patch, want) {
		t.Errorf("restart settings without the hook: enabled %v, saved On %q, patch %v; want %v", got.Enabled, got.SavedOn, got.Patch, want)
	}
}

func checkCodexTmuxSettings(t *testing.T, rows []string) {
	t.Helper()
	text := "|" + strings.Join(rows, "|") + "|"
	if !strings.Contains(text, "|Context cap|") || strings.Contains(text, "|Auto restart|") || strings.Contains(text, "|After restart|") {
		t.Errorf("Codex in terminal shows %v: the cap warns, but the panel cannot restart it", rows)
	}
}

// schemaAnswer serves GET /api/profiles/schema from the built-in schema.
func schemaAnswer(traits map[string]any) map[string]http.Handler {
	return map[string]http.Handler{
		"/api/profiles/schema": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"params":  schema.Params(),
				"retired": schema.RetiredKeys(),
				"layers":  []string{schema.LayerClaude, schema.LayerPanel, schema.LayerAccount, schema.LayerContour, schema.LayerGroup, schema.LayerProject},
				"traits":  traits,
			})
		}),
	}
}

// A model that takes no effort and no Auto strikes them out: the project's
// own effort holds Save with the way out, the account's Auto is noted and
// holds nothing. The alias is read through the model claude's menu says it
// stands for, and the list of models is that menu: its aliases with the model
// behind each, an alias it does not name, then the versions no alias stands
// for — its default and a version under an alias are not lines of their own.
func TestTheProjectSettingsPageStrikesWhatTheModelDoesNotTake(t *testing.T) {
	var got struct {
		Struck     []string `json:"struck"`
		Blocked    string   `json:"blocked"`
		Exit       string   `json:"exit"`
		AutoStruck string   `json:"autoStruck"`
		AutoSays   string   `json:"autoSays"`
		Models     []struct {
			Name    string `json:"name"`
			Meaning string `json:"meaning"`
			Picked  bool   `json:"picked"`
		} `json:"models"`
		ModelsSaid string `json:"modelsSaid"`
	}
	serve := schemaAnswer(map[string]any{
		"claude-haiku-4-5-20251001": map[string]any{"effort": false, "autoMode": false},
	})
	serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("haiku")) })
	runFixtureServing(t, "projectsettings.html", phoneScreen, phonePointer, serve, &got)

	if len(got.Struck) != 5 {
		t.Errorf("a model with no effort strikes %v, meant every effort", got.Struck)
	}
	if got.Blocked != "Haiku has no effort — High would not start" || got.Exit != "Remove Effort" {
		t.Errorf("the project's own effort on such a model reads %q with the way out %q", got.Blocked, got.Exit)
	}
	if got.AutoStruck != "1" || got.AutoSays != "Haiku has no Auto: Auto from the account would start as Ask" {
		t.Errorf("the account's Auto on such a model: struck %q, said %q", got.AutoStruck, got.AutoSays)
	}

	var lines []string
	picked := ""
	for _, m := range got.Models {
		lines = append(lines, m.Name+" — "+m.Meaning)
		if m.Picked {
			picked = m.Name
		}
	}
	want := []string{
		"opus — now Opus 5.5 · 1M",
		"sonnet — now Sonnet 5 · 1M",
		"haiku — now Haiku 4.5 · 200K",
		"opus[1m] — now Opus (1M context) · 1M",
		"fable — an alias: claude picks the model behind it",
		"Fable 5.1 — this version and no other · 1M",
		"Opus 4.8 — this version and no other · 1M",
	}
	if len(lines) != len(want)+1 || strings.Join(lines[:len(lines)-1], "\n") != strings.Join(want, "\n") {
		t.Errorf("the list of models reads\n%s\nwant the menu of claude, an alias once and a version once:\n%s",
			strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if picked != "haiku" {
		t.Errorf("the list picks %q, the project runs haiku", picked)
	}
	if got.ModelsSaid != "the menu claude gave the last session on the stream: an alias follows the model behind it, a version stays" {
		t.Errorf("the list of models says %q", got.ModelsSaid)
	}
}

// The settings page of a project: unified 8-row agent card, group inheritance,
// off-preset Context cap shown selected, In panel / In terminal labels, single
// timing line in Save bar (no per-row timing badges), collapsed Process & env
// with LaunchLine, inline Questions to parent, Revive after reboot, plain and
// weighty Saves, live Apply, leave guard, transfer, Quick phrases and a
// folded Project section that marks its unsaved edits.
func TestTheProjectSettingsPageKeepsADraft(t *testing.T) {
	var got struct {
		Restart restartSettings `json:"restart"`

		Rows                   []string       `json:"rows"`
		PerRowTimingBadges     int            `json:"perRowTimingBadges"`
		CapOptions             []string       `json:"capOptions"`
		CapSelected            string         `json:"capSelected"`
		CapFrom                string         `json:"capFrom"`
		WhereOptions           []string       `json:"whereOptions"`
		WhereOwn               string         `json:"whereOwn"`
		RcOwn                  string         `json:"rcOwn"`
		EffortOwn              string         `json:"effortOwn"`
		ParentQuestionsOn      string         `json:"parentQuestionsOn"`
		ParentWaitDefault      string         `json:"parentWaitDefault"`
		ParentWaitDraft        int            `json:"parentWaitDraft"`
		ReviveInherited        string         `json:"reviveInherited"`
		RevivePatch            map[string]any `json:"revivePatch"`
		ReviveAtOnceInherited  string         `json:"reviveAtOnceInherited"`
		ReviveAtOncePatch      map[string]any `json:"reviveAtOncePatch"`
		Account                []string       `json:"account"`
		Hints                  []string       `json:"hints"`
		BarAtStart             bool           `json:"barAtStart"`
		BackIsNoChange         bool           `json:"backIsNoChange"`
		BarAfterOne            string         `json:"barAfterOne"`
		WhenLive               string         `json:"whenLive"`
		EffortRowUnsaved       string         `json:"effortRowUnsaved"`
		DraftedWords           []string       `json:"draftedWords"`
		BarAfterTwo            string         `json:"barAfterTwo"`
		WhenMixed              string         `json:"whenMixed"`
		Blocked                string         `json:"blocked"`
		SaveDisabled           bool           `json:"saveDisabled"`
		Exit                   string         `json:"exit"`
		AfterExit              string         `json:"afterExit"`
		Patch                  map[string]any `json:"patch"`
		SheetOnPlainSave       bool           `json:"sheetOnPlainSave"`
		Done                   []bool         `json:"done"`
		BarAfterSave           bool           `json:"barAfterSave"`
		ApplyHead              string         `json:"applyHead"`
		ApplyNow               []string       `json:"applyNow"`
		ApplyLater             []string       `json:"applyLater"`
		Applied                map[string]any `json:"applied"`
		Moved                  map[string]any `json:"moved"`
		PathSays               string         `json:"pathSays"`
		ProjectFolded          foldSaid       `json:"projectFolded"`
		PathSheet              string         `json:"pathSheet"`
		GestureAsks            bool           `json:"gestureAsks"`
		ClosedByGesture        int            `json:"closedByGesture"`
		Leave                  string         `json:"leave"`
		ClosedBeforeDiscard    int            `json:"closedBeforeDiscard"`
		ClosedAfterDiscard     int            `json:"closedAfterDiscard"`
		Previews               int            `json:"previews"`
		TransferHeldByDraft    bool           `json:"transferHeldByDraft"`
		TransferSheet          string         `json:"transferSheet"`
		TransfersBeforeConfirm int            `json:"transfersBeforeConfirm"`
		TransferRefusal        string         `json:"transferRefusal"`
		ClosedAfterRefusal     int            `json:"closedAfterRefusal"`
		Transfer               map[string]any `json:"transfer"`
		TransferDone           bool           `json:"transferDone"`
		QuickSummary           string         `json:"quickSummary"`
		QuickSet, QuickUnset   map[string]any
	}
	runFixture(t, "projectsettings.html", &got)
	checkRestartSettings(t, got.Restart)

	wantRows := "Model|Effort|Permissions|Where it lives|Panel tools|Remote Control|Process & env|" +
		"Context cap|Auto restart|Revive after reboot|Revive at once|Questions to parent|Claim due|First message|After restart|Quick phrases|" +
		"Group|Move to another contour"
	if strings.Join(got.Rows, "|") != wantRows {
		t.Errorf("project rows = %v, want %s", got.Rows, wantRows)
	}
	if got.PerRowTimingBadges != 0 {
		t.Errorf("per-row timing badges = %d, want 0", got.PerRowTimingBadges)
	}
	if strings.Join(got.CapOptions, "|") != "50%|60%|70%|75%|80%|90%" || got.CapSelected != "75%" || got.CapFrom != "home" {
		t.Errorf("off-preset Context cap from group: options=%v selected=%q from=%q", got.CapOptions, got.CapSelected, got.CapFrom)
	}
	if strings.Join(got.WhereOptions, "|") != "In panel|In terminal" {
		t.Errorf("Where it lives options = %v, want In panel|In terminal", got.WhereOptions)
	}
	if got.WhereOwn != "0" || got.RcOwn != "1" || got.EffortOwn != "0" {
		t.Errorf("own state: where=%q rc=%q effort=%q", got.WhereOwn, got.RcOwn, got.EffortOwn)
	}
	if got.ParentQuestionsOn != "true" || got.ParentWaitDefault != "5" || got.ParentWaitDraft != 8 {
		t.Errorf("parent routing defaults/wait: %q %q %d", got.ParentQuestionsOn, got.ParentWaitDefault, got.ParentWaitDraft)
	}
	if got.ReviveInherited != "true" || got.RevivePatch["launchSet"].(map[string]any)["reviveAfterReboot"] != false {
		t.Errorf("reboot recovery toggle: inherited=%q patch=%v", got.ReviveInherited, got.RevivePatch)
	}
	if got.ReviveAtOnceInherited != "false" || got.ReviveAtOncePatch["launchSet"].(map[string]any)["reviveAtOnce"] != true {
		t.Errorf("revive at once toggle: inherited=%q patch=%v", got.ReviveAtOnceInherited, got.ReviveAtOncePatch)
	}
	if len(got.Account) != 2 || got.Account[1] != "from the account, not in the command: opus[1m]" {
		t.Errorf("account lines read %v", got.Account)
	}
	if len(got.Hints) != 1 || !strings.Contains(got.Hints[0], "Permissions Auto here is the same as the account") {
		t.Errorf("pin hint = %v", got.Hints)
	}
	if got.BarAtStart || !got.BackIsNoChange {
		t.Errorf("barAtStart=%v backIsNoChange=%v", got.BarAtStart, got.BackIsNoChange)
	}
	if got.BarAfterOne != "1 change" || got.WhenLive != "Applies live" || got.EffortRowUnsaved != "1" {
		t.Errorf("one change: bar=%q when=%q unsaved=%q", got.BarAfterOne, got.WhenLive, got.EffortRowUnsaved)
	}
	if strings.Join(got.DraftedWords, " ") != "--effort max" {
		t.Errorf("drafted words = %v, want --effort max", got.DraftedWords)
	}
	if got.BarAfterTwo != "2 changes" || got.WhenMixed != "Live & next start" {
		t.Errorf("two changes: bar=%q when=%q", got.BarAfterTwo, got.WhenMixed)
	}
	if !strings.Contains(got.Blocked, "-p: the panel decides where the session lives") || !got.SaveDisabled || got.Exit != "Undo the change" {
		t.Errorf("blocked=%q disabled=%v exit=%q", got.Blocked, got.SaveDisabled, got.Exit)
	}
	if got.AfterExit != "2 changes" {
		t.Errorf("after exit bar=%q", got.AfterExit)
	}
	set, _ := got.Patch["launchSet"].(map[string]any)
	unset, _ := got.Patch["launchUnset"].([]any)
	if len(got.Patch) != 2 || set["effort"] != "max" || set["transport"] != "stream" || len(set) != 2 ||
		len(unset) != 1 || unset[0] != "permissionMode" {
		t.Errorf("Save sent %v", got.Patch)
	}
	if got.SheetOnPlainSave || len(got.Done) == 0 || !got.Done[0] || got.BarAfterSave {
		t.Errorf("plain Save: sheet=%v done=%v bar=%v", got.SheetOnPlainSave, got.Done, got.BarAfterSave)
	}
	if got.ApplyHead != "2 sessions run now" || strings.Join(got.ApplyNow, "|") != "Effort Max|Move to panel|Effort Max|Permissions Auto" {
		t.Errorf("Apply offered %q %v", got.ApplyHead, got.ApplyNow)
	}
	if strings.Join(got.ApplyLater, "|") != "Effort Max: in terminal claude also keeps it as the account's default for new sessions|Permissions Auto — at the next start" {
		t.Errorf("Apply later = %v", got.ApplyLater)
	}
	if p, _ := got.Applied["params"].(map[string]any); got.Applied["kind"] != "session.set" || got.Applied["target"] != "helios" || p["effort"] != "max" {
		t.Errorf("applying effort sent %v", got.Applied)
	}
	if p, _ := got.Moved["params"].(map[string]any); got.Moved["kind"] != "session.switch" || p["to"] != "stream" {
		t.Errorf("moving session sent %v", got.Moved)
	}
	if !strings.Contains(got.PathSays, "stay in the archive") || !strings.Contains(got.PathSheet, "stay in the archive") ||
		!strings.Contains(got.PathSheet, `moves to group "side"`) {
		t.Errorf("weighty save: pathSays=%q sheet=%q", got.PathSays, got.PathSheet)
	}
	if f := got.ProjectFolded; f.Open != "false" || !f.Dot {
		t.Errorf("the Project section folded over an unsaved directory stands open=%s, marked %v", f.Open, f.Dot)
	}
	if got.Leave != "2 changes not saved" || got.ClosedBeforeDiscard != 0 || got.ClosedAfterDiscard != 1 {
		t.Errorf("leave sheet=%q closed=%d->%d", got.Leave, got.ClosedBeforeDiscard, got.ClosedAfterDiscard)
	}
	if !got.GestureAsks || got.ClosedByGesture != 0 {
		t.Errorf("back gesture: asked=%v closed=%d", got.GestureAsks, got.ClosedByGesture)
	}
	if !got.TransferHeldByDraft || got.TransfersBeforeConfirm != 0 {
		t.Errorf("transfer guard: held=%v sends=%d", got.TransferHeldByDraft, got.TransfersBeforeConfirm)
	}
	for _, phrase := range []string{"work", "services", "Claude conversation history", "file history", "Close all live sessions", "differing file", "map changes with the files", "Codex and Gemini sessions stay in their homes"} {
		if !strings.Contains(got.TransferSheet, phrase) {
			t.Errorf("transfer sheet misses %q: %s", phrase, got.TransferSheet)
		}
	}
	if !strings.Contains(got.TransferRefusal, "shop-helper") || got.ClosedAfterRefusal != 1 {
		t.Errorf("refusal=%q closed=%d", got.TransferRefusal, got.ClosedAfterRefusal)
	}
	if p, _ := got.Transfer["params"].(map[string]any); got.Transfer["kind"] != "project.move" || got.Transfer["target"] != "4" || p["group"] != float64(9) || !got.TransferDone {
		t.Errorf("transfer=%v done=%v", got.Transfer, got.TransferDone)
	}
	if got.QuickSummary != "2 phrases" ||
		!reflect.DeepEqual(got.QuickSet, map[string]any{"launchSet": map[string]any{"quick": "AskUserQuestion\nGo on\nStatus"}}) ||
		!reflect.DeepEqual(got.QuickUnset, map[string]any{"launchUnset": []any{"quick"}}) {
		t.Errorf("quick phrases: summary=%q set=%v unset=%v", got.QuickSummary, got.QuickSet, got.QuickUnset)
	}
	if got.Previews == 0 {
		t.Error("preview was never requested")
	}
}

// A project whose contour starts Codex opens on the Codex tab: unified 4-stop
// permissions scale with held off-scale warning + Use scale, shared panelTools
// toggle, In panel / In terminal labels, live timing for Codex model/effort,
// roster summary (clicking it does not switch tabs), and live Apply to a
// running Codex thread.
func TestTheProjectSettingsPageLaysTheAgentsOutInTabs(t *testing.T) {
	var got struct {
		Restart             restartSettings  `json:"restart"`
		TmuxRows            []string         `json:"tmuxRows"`
		Tabs                []string         `json:"tabs"`
		RosterAgents        []string         `json:"rosterAgents"`
		OpenAtStart         string           `json:"openAtStart"`
		Rows                []string         `json:"rows"`
		Roster              []string         `json:"roster"`
		RemoteReason        string           `json:"remoteReason"`
		ProcessReason       string           `json:"processReason"`
		Perms               []string         `json:"perms"`
		PermHeld            string           `json:"permHeld"`
		PlacesOfCodex       []string         `json:"placesOfCodex"`
		EffortsBefore       []string         `json:"effortsBefore"`
		PerRowTimingBadges  int              `json:"perRowTimingBadges"`
		TabAfterRoster      string           `json:"tabAfterRosterClick"`
		Models              []string         `json:"models"`
		ModelsSaid          string           `json:"modelsSaid"`
		ModelNow            string           `json:"modelNow"`
		EffortsOfModel      []string         `json:"effortsOfModel"`
		CodexLiveWhen       string           `json:"codexLiveWhen"`
		HeldAfterUseScale   bool             `json:"heldAfterUseScale"`
		ClaudeRows          []string         `json:"claudeRows"`
		ClaudeDrafted       []string         `json:"claudeDrafted"`
		CodexAsks           int              `json:"codexAsks"`
		TabAfterDefault     string           `json:"tabAfterDefault"`
		Patch               map[string]any   `json:"patch"`
		ApplyNow            []string         `json:"applyNow"`
		ApplyLater          []string         `json:"applyLater"`
		AgyAsksBefore       int              `json:"agyAsksBefore"`
		AgyAsksAfter        int              `json:"agyAsksAfter"`
		AgyRows             []string         `json:"agyRows"`
		AgyRcPanelReason    string           `json:"agyRcPanelReason"`
		AgyProcessReason    string           `json:"agyProcessReason"`
		AgyModels           []string         `json:"agyModels"`
		AgyModelsSaid       string           `json:"agyModelsSaid"`
		AgyNeonEfforts      []string         `json:"agyNeonEfforts"`
		AgyNeonStrike       string           `json:"agyNeonStrike"`
		AgyOrchStruck       []string         `json:"agyOrchStruck"`
		AgyLiveWhen         string           `json:"agyLiveWhen"`
		AgyTmuxRows         []string         `json:"agyTmuxRows"`
		AgyPatch            map[string]any   `json:"agyPatch"`
		AgyStreamOffers     []map[string]any `json:"agyStreamOffers"`
		AgyTmuxToPanel      []map[string]any `json:"agyTmuxToPanel"`
		AgyTmuxUnsetToPanel []map[string]any `json:"agyTmuxUnsetToPanel"`
		ClaudeIgnoresAgy    []map[string]any `json:"claudeIgnoresAgy"`
		CodexIgnoresAgy     []map[string]any `json:"codexIgnoresAgy"`
	}
	serve := schemaAnswer(map[string]any{})
	serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("codex")) })
	runFixtureServing(t, "projectsettings.html", phoneScreen, phonePointer, serve, &got)
	checkRestartSettings(t, got.Restart)
	checkCodexTmuxSettings(t, got.TmuxRows)

	if strings.Join(got.Tabs, "|") != "Claude|Codex|Gemini" || strings.Join(got.RosterAgents, "|") != "claude|codex|agy" || got.OpenAtStart != "Codex" {
		t.Errorf("tabs=%v roster=%v open=%q, want Claude|Codex|Gemini with Codex open", got.Tabs, got.RosterAgents, got.OpenAtStart)
	}
	if got.TabAfterRoster != "Codex" {
		t.Errorf("clicking roster card switched tab to %q, want Codex", got.TabAfterRoster)
	}
	if got.PerRowTimingBadges != 0 {
		t.Errorf("per-row timing badges = %d, want 0", got.PerRowTimingBadges)
	}
	if got.RemoteReason != "Contour-wide in Codex" || got.ProcessReason != "Shared across contour" {
		t.Errorf("Codex muted reasons: remote=%q process=%q", got.RemoteReason, got.ProcessReason)
	}
	if strings.Join(got.Perms, "|") != "Plan|Ask|Accept edits|Auto" {
		t.Errorf("Codex permission stops = %v, want Plan|Ask|Accept edits|Auto", got.Perms)
	}
	if !strings.Contains(got.PermHeld, "Map holds never (off-scale)") {
		t.Errorf("held off-scale warning = %q", got.PermHeld)
	}
	if strings.Join(got.PlacesOfCodex, "|") != "In panel|In terminal" || len(got.EffortsBefore) != 6 {
		t.Errorf("Codex places=%v efforts=%v", got.PlacesOfCodex, got.EffortsBefore)
	}
	if strings.Join(got.Models, "|") != "GPT-5.5 Codex|GPT-5.5|Leave it to codex" || got.ModelsSaid != "the models the codex daemon lists" {
		t.Errorf("Codex models=%v said=%q", got.Models, got.ModelsSaid)
	}
	if got.ModelNow != "GPT-5.5" || strings.Join(got.EffortsOfModel, "|") != "Low|High" {
		t.Errorf("model=%q efforts=%v", got.ModelNow, got.EffortsOfModel)
	}
	if got.CodexLiveWhen != "Applies live" {
		t.Errorf("Codex model+effort timing = %q, want Applies live", got.CodexLiveWhen)
	}
	if got.HeldAfterUseScale {
		t.Error("Use scale did not clear held off-scale warning")
	}
	if strings.Join(got.Rows, "|") != strings.Join(got.ClaudeRows, "|") {
		t.Errorf("Codex and Claude skeletons differ:\ncodex:  %v\nclaude: %v", got.Rows, got.ClaudeRows)
	}
	if len(got.ClaudeDrafted) != 0 || got.CodexAsks != 1 {
		t.Errorf("claudeDrafted=%v codexAsks=%d", got.ClaudeDrafted, got.CodexAsks)
	}
	if got.TabAfterDefault != "Codex" {
		t.Errorf("clicking Set default on Claude switched tab to %q, want Codex", got.TabAfterDefault)
	}
	set, _ := got.Patch["launchSet"].(map[string]any)
	unset, _ := got.Patch["launchUnset"].([]any)
	if len(got.Patch) != 2 || set["codexModel"] != "gpt-5.5" || set["codexEffort"] != "high" ||
		set["panelTools"] != false || set["agent"] != "claude" || len(unset) != 1 || unset[0] != "codexPermissionMode" {
		t.Errorf("Save sent %v", got.Patch)
	}
	if strings.Join(got.ApplyNow, "|") != "Model gpt-5.5|Effort High" {
		t.Errorf("running Codex thread live Apply = %v, want Model + Effort live actions", got.ApplyNow)
	}

	// Gemini tab + lazy /api/agy/models + effort narrowing/strike + RC gating + Save + offers().
	if got.AgyAsksBefore != 0 || got.AgyAsksAfter != 1 {
		t.Errorf("project /api/agy/models asks: before=%d after=%d, want 0 -> 1", got.AgyAsksBefore, got.AgyAsksAfter)
	}
	if strings.Join(got.AgyRows, "|") != strings.Join(got.ClaudeRows, "|") {
		t.Errorf("Gemini and Claude skeletons differ:\ngemini: %v\nclaude: %v", got.AgyRows, got.ClaudeRows)
	}
	if got.AgyRcPanelReason != "Terminal mode only" || got.AgyProcessReason != "Not configurable in Gemini" {
		t.Errorf("project Gemini muted reasons: rc=%q process=%q", got.AgyRcPanelReason, got.AgyProcessReason)
	}
	if strings.Join(got.AgyModels, "|") != "Gemini 4 Pro|Gemini 4 Neon|Orchestrator|Leave it to Gemini" ||
		got.AgyModelsSaid != "the Gemini models agy lists" {
		t.Errorf("project Gemini models=%v said=%q", got.AgyModels, got.AgyModelsSaid)
	}
	if strings.Join(got.AgyNeonEfforts, "|") != "Low|High" || got.AgyNeonStrike != "Gemini 4 Neon does not take xhigh" {
		t.Errorf("project Gemini Neon effort narrowing: efforts=%v strike=%q", got.AgyNeonEfforts, got.AgyNeonStrike)
	}
	if strings.Join(got.AgyOrchStruck, "|") != "Low|Medium|High|Extra" {
		t.Errorf("project Gemini Orchestrator struck efforts = %v, want all four", got.AgyOrchStruck)
	}
	if got.AgyLiveWhen != "Applies live" {
		t.Errorf("project Gemini live keys timing = %q, want Applies live", got.AgyLiveWhen)
	}
	checkCodexTmuxSettings(t, got.AgyTmuxRows)
	wantAgyPatch := map[string]any{"launchSet": map[string]any{
		"agyModel": "gemini-4-neon", "agyEffort": "high", "agyPermissionMode": "acceptEdits",
		"agyTransport": "tmux", "agyRemoteControl": true,
	}}
	if !reflect.DeepEqual(got.AgyPatch, wantAgyPatch) {
		t.Errorf("project Gemini save sent %v, want %v", got.AgyPatch, wantAgyPatch)
	}
	wantStreamOffers := []map[string]any{
		{"key": "agyModel", "text": "Model gemini-4-neon", "action": "session.set", "params": map[string]any{"model": "gemini-4-neon"}},
		{"key": "agyEffort", "text": "Effort High", "action": "session.set", "params": map[string]any{"effort": "high"}},
		{"key": "agyPermissionMode", "text": "Permissions Accept edits", "action": "session.set", "params": map[string]any{"mode": "acceptEdits"}},
		{"key": "agyTransport", "text": "Move to terminal", "action": "session.switch", "params": map[string]any{"to": "console"}},
		{"key": "agyRemoteControl", "text": "Remote Control On", "later": "at the next start"},
		{"key": "contextCap", "text": "Context cap 90%", "later": "the host reads it already"},
	}
	if !reflect.DeepEqual(got.AgyStreamOffers, wantStreamOffers) {
		t.Errorf("offers() for stream agy session:\ngot:  %#v\nwant: %#v", got.AgyStreamOffers, wantStreamOffers)
	}
	wantToPanel := []map[string]any{
		{"key": "agyTransport", "text": "Move to panel", "action": "session.switch", "params": map[string]any{"to": "stream"}},
	}
	if !reflect.DeepEqual(got.AgyTmuxToPanel, wantToPanel) || !reflect.DeepEqual(got.AgyTmuxUnsetToPanel, wantToPanel) {
		t.Errorf("offers() for tmux agy move to panel: explicit=%#v unset=%#v", got.AgyTmuxToPanel, got.AgyTmuxUnsetToPanel)
	}
	if len(got.ClaudeIgnoresAgy) != 0 || len(got.CodexIgnoresAgy) != 0 {
		t.Errorf("non-agy sessions received agy offers: claude=%#v codex=%#v", got.ClaudeIgnoresAgy, got.CodexIgnoresAgy)
	}
}
