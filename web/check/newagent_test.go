package check

import (
	"strings"
	"testing"
)

type agentSegment struct {
	Label string `json:"label"`
	On    bool   `json:"on"`
	Off   bool   `json:"off"`
	Mark  string `json:"mark"`
}

type agentSheet struct {
	Trouble  string         `json:"trouble"`
	Segments []agentSegment `json:"segments"`
	Reasons  []struct {
		Text string `json:"text"`
	} `json:"reasons"`
	After   []string `json:"after"`
	OK      bool     `json:"ok"`
	Request *struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"request"`
}

// New asks which agent to start on the sheet that confirms it, above Cancel
// and Open: the project's agent is taken and marked as the project's, so Open
// alone starts what the map says, and the other one is a tap away for this
// start. Codex is offered switched off, with the reason said under the
// switch, where its contour has no codex home or the project is not on the
// map — a phone has no hover to tell why a segment does not press. The pick
// goes with the request every time, the one left as offered too, and an
// action with no choice keeps its sheet as it was.
func TestNewAsksTheAgentOnItsSheet(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Cases  map[string]agentSheet `json:"cases"`
				Served map[string]agentSheet `json:"served"`
				None   struct {
					Choice bool           `json:"choice"`
					Params map[string]any `json:"params"`
				} `json:"none"`
				Other struct {
					Title  string         `json:"title"`
					Choice bool           `json:"choice"`
					Params map[string]any `json:"params"`
				} `json:"other"`
			}
			screen.run(t, "newagent.html", &got)
			checkAgentSheets(t, got.Cases)
			checkServedSheets(t, got.Served)
			if got.None.Choice {
				t.Error("a host that serves neither agent offers a choice of them on the sheet of New")
			}
			if _, ok := got.None.Params["agent"]; ok || got.None.Params == nil {
				t.Errorf("New on a host that serves neither agent went out with %v: no agent is picked for it", got.None.Params)
			}
			if got.Other.Choice || got.Other.Title == "" {
				t.Errorf("the sheet of a resume (%q) carries a choice of agent: %v", got.Other.Title, got.Other.Choice)
			}
			if _, ok := got.Other.Params["agent"]; ok {
				t.Errorf("a resume went out with %v: no choice, nothing laid over its params", got.Other.Params)
			}
		})
	}
}

func checkAgentSheets(t *testing.T, cases map[string]agentSheet) {
	t.Helper()
	const noHome = "Codex is off — contour acme has no codex home: AACP_CODEX_HOMES names none for it"
	const noMap = "Codex is off — the project is not on the map|Gemini is off — the project is not on the map"
	const unbound = "Codex is off — no codex account of contour team is bound to the project, and the host lists no " +
		"codex home for the contour — bind one|" +
		"Gemini is off — contour team has no agy account bound to the project — add one to the contour and bind it"
	for name, want := range map[string]struct {
		on, mark, reason, sent string
		codexOff, agyOff       bool
		after                  string
		project                float64
	}{
		"claudePickedCodex": {on: "Claude Code", mark: "Claude Code", after: "Codex", sent: "codex", project: 10},
		"codexLeft":         {on: "Codex", mark: "Codex", after: "Codex", sent: "codex", project: 11},
		"noHome": {on: "Claude Code", mark: "Claude Code", reason: noHome, codexOff: true,
			after: "Claude Code", sent: "claude", project: 20},
		"codexNoHome": {on: "Codex", mark: "Codex", reason: noHome, codexOff: true,
			after: "Codex", sent: "codex", project: 21},
		"offTheMap": {on: "Claude Code", reason: noMap, codexOff: true, agyOff: true, after: "Claude Code", sent: "claude"},
		"gone": {on: "Claude Code", reason: noMap, codexOff: true, agyOff: true, after: "Claude Code", sent: "claude",
			project: 999},
		"unbound": {on: "Claude Code", mark: "Claude Code", reason: unbound, codexOff: true, agyOff: true,
			after: "Claude Code", sent: "claude", project: 30},
		"bound":     {on: "Claude Code", mark: "Claude Code", after: "Codex", sent: "codex", project: 31},
		"agyPicked": {on: "Claude Code", mark: "Claude Code", after: "Gemini", sent: "agy", project: 10},
		"agyLeft":   {on: "Gemini", mark: "Gemini", after: "Gemini", sent: "agy", project: 12},
		"agyUnbound": {on: "Claude Code", mark: "Claude Code", reason: unbound, codexOff: true, agyOff: true,
			after: "Claude Code", sent: "claude", project: 30},
	} {
		got, ok := cases[name]
		if !ok {
			t.Errorf("%s: the fixture did not run the case", name)
			continue
		}
		if got.Trouble != "" {
			t.Errorf("%s: %s", name, got.Trouble)
			continue
		}
		if len(got.Segments) != 3 || got.Segments[0].Label != "Claude Code" ||
			got.Segments[1].Label != "Codex" || got.Segments[2].Label != "Gemini" {
			t.Errorf("%s: the sheet offers %+v, meant Claude Code, Codex and Gemini", name, got.Segments)
			continue
		}
		for _, seg := range got.Segments {
			if seg.On != (seg.Label == want.on) {
				t.Errorf("%s: %s taken %v as the sheet opens — the agent of the project, %s, is the one Open "+
					"alone has to start", name, seg.Label, seg.On, want.on)
			}
			if (seg.Mark == "project") != (seg.Label == want.mark) || (seg.Mark != "" && seg.Mark != "project") {
				t.Errorf("%s: %s marked %q — the mark says which agent the project starts, meant on %q",
					name, seg.Label, seg.Mark, want.mark)
			}
		}
		if got.Segments[0].Off {
			t.Errorf("%s: Claude Code is switched off", name)
		}
		if got.Segments[1].Off != want.codexOff {
			t.Errorf("%s: Codex switched off %v, meant %v", name, got.Segments[1].Off, want.codexOff)
		}
		if got.Segments[2].Off != want.agyOff {
			t.Errorf("%s: Gemini switched off %v, meant %v", name, got.Segments[2].Off, want.agyOff)
		}
		var reasons []string
		for _, r := range got.Reasons {
			reasons = append(reasons, r.Text)
		}
		if strings.Join(reasons, "|") != want.reason {
			t.Errorf("%s: the reasons under the switch are %q, meant %q", name, reasons, want.reason)
		}
		if len(got.After) != 1 || got.After[0] != want.after {
			t.Errorf("%s: after the press %v is taken, meant %s", name, got.After, want.after)
		}
		if !got.OK || got.Request == nil {
			t.Errorf("%s: Open sent nothing (ok %v)", name, got.OK)
			continue
		}
		params := got.Request.Params
		if got.Request.Kind != "session.open" || params["agent"] != want.sent {
			t.Errorf("%s: Open sent %s with %v — the agent %s has to go by name", name, got.Request.Kind, params, want.sent)
		}
		if id, has := params["project"]; (want.project == 0) == has || (has && id != want.project) {
			t.Errorf("%s: Open sent the project as %v, meant %v: the pick is laid over the params of the press, "+
				"not in place of them", name, params, want.project)
		}
	}
}

type accountRowRead struct {
	Label    string         `json:"label"`
	Segments []agentSegment `json:"segments"`
	Reasons  []string       `json:"reasons"`
}

// New asks under the agent the account of the agent picked, where the contour
// of the project has several of them, looking as the row of the agent does:
// the account the project is bound to taken and marked bound, the contour's
// own home taken and marked where none is bound. Picking another agent asks
// its accounts in place of the first's. The pick goes by the account's name,
// the bound one too, and the contour's own home sends none; a contour with
// one account of the agent, or none, asks nothing. Claude is switched off
// with the reason the map gives where its contour has no directory of its own
// and no account of claude is bound, and its accounts are not asked.
func TestNewAsksTheAccountOfTheAgent(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Accounts map[string]struct {
					Trouble string           `json:"trouble"`
					Before  []accountRowRead `json:"before"`
					After   []accountRowRead `json:"after"`
					Params  map[string]any   `json:"params"`
				} `json:"accounts"`
			}
			screen.run(t, "newagent.html", &got)
			row := func(r accountRowRead) string {
				var parts []string
				for _, s := range r.Segments {
					part := s.Label
					if s.Mark != "" {
						part += " (" + s.Mark + ")"
					}
					if s.On {
						part += " *"
					}
					if s.Off {
						part += " [off]"
					}
					parts = append(parts, part)
				}
				out := r.Label + ": " + strings.Join(parts, " | ")
				for _, why := range r.Reasons {
					out += " — " + why
				}
				return out
			}
			read := func(rows []accountRowRead) []string {
				var out []string
				for _, r := range rows {
					out = append(out, row(r))
				}
				return out
			}
			const agents = "agent to start: Claude Code (project) * | Codex | Gemini"
			const claude = "claude account to start on: evirma-1 | evirma-2 (bound) *"
			const nowhere = "agent to start: Claude Code (project) * [off] | Codex [off] | Gemini [off]" +
				" — Claude Code is off — contour Lab has no configuration directory of its own, and no claude account of" +
				" it is bound to the project — bind one — Codex is off — contour Lab has no codex home: AACP_CODEX_HOMES" +
				" names none for it — Gemini is off — contour Lab has no agy account bound to the project — add one to" +
				" the contour and bind it"
			for name, want := range map[string]struct {
				before, after []string
				agent         string
				account       any
			}{
				"bound": {before: []string{agents, claude}, after: []string{agents, claude}, agent: "claude",
					account: "evirma-2"},
				"picked": {before: []string{agents, claude}, after: []string{agents,
					"claude account to start on: evirma-1 * | evirma-2 (bound)"}, agent: "claude", account: "evirma-1"},
				"codex": {before: []string{agents, claude}, after: []string{"agent to start: Claude Code (project) | Codex * | Gemini",
					"codex account to start on: cx1 (bound) | cx2 *"}, agent: "codex", account: "cx2"},
				"agy": {before: []string{agents, claude}, after: []string{"agent to start: Claude Code (project) | Codex | Gemini *",
					"gemini account to start on: g1 (bound) | g2 *"}, agent: "agy", account: "g2"},
				"unbound": {before: []string{agents,
					"claude account to start on: contour home (map) * | evirma-1 | evirma-2"},
					after: []string{agents, "claude account to start on: contour home (map) * | evirma-1 | evirma-2"},
					agent: "claude"},
				"single":  {before: []string{agents}, after: []string{agents}, agent: "claude"},
				"nowhere": {before: []string{nowhere}, after: []string{nowhere}, agent: "claude"},
			} {
				c, ok := got.Accounts[name]
				if !ok || c.Trouble != "" {
					t.Errorf("%s: the case did not run: %q", name, c.Trouble)
					continue
				}
				if b := strings.Join(read(c.Before), "\n"); b != strings.Join(want.before, "\n") {
					t.Errorf("%s: the sheet opens with\n%s\nmeant\n%s", name, b, strings.Join(want.before, "\n"))
				}
				if a := strings.Join(read(c.After), "\n"); a != strings.Join(want.after, "\n") {
					t.Errorf("%s: after the picks the sheet reads\n%s\nmeant\n%s", name, a, strings.Join(want.after, "\n"))
				}
				account, has := c.Params["account"]
				if c.Params == nil || c.Params["agent"] != want.agent || has != (want.account != nil) || (has && account != want.account) {
					t.Errorf("%s: Open sent %v, meant agent %s and account %v", name, c.Params, want.agent, want.account)
				}
			}
		})
	}
}

// checkServedSheets checks the sheets of New on a host that serves one agent:
// it is the only one offered, taken as the sheet opens and sent, though the
// project starts the other, which no mark then names.
func checkServedSheets(t *testing.T, cases map[string]agentSheet) {
	t.Helper()
	for name, want := range map[string]struct {
		label, sent string
		project     float64
	}{
		"claudeOfCodex": {label: "Claude Code", sent: "claude", project: 11},
		"codexOfClaude": {label: "Codex", sent: "codex", project: 10},
		"agyOfClaude":   {label: "Gemini", sent: "agy", project: 10},
	} {
		got, ok := cases[name]
		if !ok {
			t.Errorf("%s: the fixture did not run the case", name)
			continue
		}
		if got.Trouble != "" {
			t.Errorf("%s: %s", name, got.Trouble)
			continue
		}
		if len(got.Segments) != 1 || got.Segments[0].Label != want.label {
			t.Errorf("%s: the sheet offers %+v, meant %s alone — the host serves no other", name, got.Segments, want.label)
			continue
		}
		if seg := got.Segments[0]; !seg.On || seg.Off || seg.Mark != "" {
			t.Errorf("%s: %s is taken %v, switched off %v and marked %q — the one agent the host serves is "+
				"taken, and the project starts the other", name, seg.Label, seg.On, seg.Off, seg.Mark)
		}
		if len(got.Reasons) != 0 {
			t.Errorf("%s: the sheet says %+v of an agent it does not offer", name, got.Reasons)
		}
		if got.Request == nil || got.Request.Params["agent"] != want.sent || got.Request.Params["project"] != want.project {
			t.Errorf("%s: Open sent %+v, meant agent %s for project %v", name, got.Request, want.sent, want.project)
		}
	}
}

// The sheet of New reads the map the snapshot brings, handed over where the
// host's name is: without it every New offers Claude Code alone and says of
// Codex that the project is not on the map. The agents the host serves come
// along with it: without them New offers an agent the install left out.
func TestTheSheetOfNewReadsTheMapOfTheSnapshot(t *testing.T) {
	app := stripComments(srcFiles(t)["src/app.js"])
	if !strings.Contains(app, "setHostName(fresh.hostName);\n            setProfileMap(fresh.profileMap);") {
		t.Error("src/app.js does not hand the map of a fresh snapshot to the registry beside the host's name — " +
			"the sheet of New would not know the agent of a project or the codex home of its contour")
	}
	if !strings.Contains(app, "setAgents(fresh.host && fresh.host.agents);") {
		t.Error("src/app.js does not hand the agents of a fresh snapshot to the registry — the sheet of New " +
			"would offer an agent the host does not serve")
	}
}
