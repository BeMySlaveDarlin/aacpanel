package check

import (
	"strings"
	"testing"
)

type agyWorkShot struct {
	EmptyChips []struct {
		Label string `json:"label"`
		Idle  bool   `json:"idle"`
		Num   string `json:"num"`
	} `json:"emptyChips"`
	EmptyTasksHint string `json:"emptyTasksHint"`
	FullChips      []struct {
		Label string `json:"label"`
		Idle  bool   `json:"idle"`
		Num   string `json:"num"`
	} `json:"fullChips"`
	StopsSummary string `json:"stopsSummary"`
	TaskLines    []struct {
		Text  string `json:"text"`
		Held  string `json:"held"`
		Stop  bool   `json:"stop"`
		State string `json:"state"`
	} `json:"taskLines"`
	TaskURL      string `json:"taskUrl"`
	TaskLogText  string `json:"taskLogText"`
	AgyAgentsSub string `json:"agyAgentsSub"`
	AgyAgentRows []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Stop  bool   `json:"stop"`
	} `json:"agyAgentRows"`
	AgyChildOpened struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		Live bool   `json:"live"`
	} `json:"agyChildOpened"`
	SubFeedReq      string `json:"subFeedReq"`
	SubFeedHead     string `json:"subFeedHead"`
	ClaudeAgentsSub string `json:"claudeAgentsSub"`
	ClaudeAgentRows []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Stop  bool   `json:"stop"`
	} `json:"claudeAgentRows"`
	ClaudeChildOpened struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		Live bool   `json:"live"`
	} `json:"claudeChildOpened"`
	TurnOverStopTitle string `json:"turnOverStopTitle"`
	TurnOverGate      struct {
		Title             string `json:"title"`
		Effect            string `json:"effect"`
		OK                string `json:"ok"`
		SentBeforeConfirm int    `json:"sentBeforeConfirm"`
	} `json:"turnOverGate"`
	SentAfterCancel  int `json:"sentAfterCancel"`
	SentAfterConfirm []struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"sentAfterConfirm"`
	OverflowEffect   string `json:"overflowEffect"`
	MidTurnStopTitle string `json:"midTurnStopTitle"`
	MidTurnGate      bool   `json:"midTurnGate"`
	MidTurnSent      []struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"midTurnSent"`
}

// Gemini always shows the background-work clock chip and subagents chip under
// its composer, opens task logs without showing unsupported stop buttons on
// agy commands, lists both native Gemini subagents and live session_open
// children (opening SubChat by UUID for native subagents and the child's own
// chat via onOpenChat for session_open children), and Claude lists live
// session_open children beside its own subagents the same way.
func TestGeminiWorkChipsAndSessionChildren(t *testing.T) {
	var got agyWorkShot
	runFixture(t, "agywork.html", &got)

	if len(got.EmptyChips) != 2 ||
		got.EmptyChips[0].Label != "background work: none" || !got.EmptyChips[0].Idle ||
		got.EmptyChips[1].Label != "subagents: none" || !got.EmptyChips[1].Idle {
		t.Errorf("empty Gemini deck chips read %+v: both clock and robot must stand dim", got.EmptyChips)
	}
	if !strings.Contains(got.EmptyTasksHint, "no background commands") {
		t.Errorf("empty Gemini tasks sheet read %q", got.EmptyTasksHint)
	}

	if len(got.FullChips) != 2 ||
		got.FullChips[0].Num != "2" || got.FullChips[0].Label != "background work: 3, 2 running" ||
		got.FullChips[1].Num != "2" || got.FullChips[1].Label != "subagents: 2 working" {
		t.Errorf("populated Gemini deck chips read %+v", got.FullChips)
	}
	// session_open children run in their own process and must stay out of stops().
	if got.StopsSummary != "2 background tasks, 1 agent" {
		t.Errorf("stops() read %q, want %q", got.StopsSummary, "2 background tasks, 1 agent")
	}

	if len(got.TaskLines) != 3 {
		t.Fatalf("Gemini tasks list drew %+v", got.TaskLines)
	}
	for _, line := range got.TaskLines {
		if line.Held == "observer" && !line.Stop {
			t.Errorf("panel observer lost its stop button on Gemini: %+v", line)
		}
		if line.Held == "" && line.Stop {
			t.Errorf("Gemini background command unexpectedly drew a stop button: %+v", line)
		}
	}
	// Without a stop button nothing else tells a live Gemini command from a
	// finished one: the live row says running, the finished one over.
	states := map[string]string{}
	for _, line := range got.TaskLines {
		for _, cmd := range []string{"make check", "go vet"} {
			if line.Held == "" && strings.HasPrefix(line.Text, cmd) {
				states[cmd] = line.State
			}
		}
	}
	if states["make check"] != "running" || states["go vet"] != "over" {
		t.Errorf("Gemini command rows read states %v: the live one must say running, the finished one over", states)
	}
	if !strings.Contains(got.TaskURL, "task=task-487") || !strings.Contains(got.TaskLogText, "aacpanel/internal/chat") {
		t.Errorf("tapping Gemini task did not load its log: url=%q text=%q", got.TaskURL, got.TaskLogText)
	}

	if got.AgyAgentsSub != "2 working, 1 open, 1 over" {
		t.Errorf("Gemini subagents header read %q", got.AgyAgentsSub)
	}
	if len(got.AgyAgentRows) != 4 {
		t.Fatalf("Gemini subagents list drew %+v", got.AgyAgentRows)
	}
	for _, row := range got.AgyAgentRows {
		if row.Stop {
			t.Errorf("Gemini subagents list unexpectedly drew a stop button for %+v", row)
		}
	}
	if !strings.Contains(got.AgyAgentRows[0].Name, "Backend Auditor") || !strings.Contains(got.AgyAgentRows[0].Name, "Gemini") {
		t.Errorf("native Gemini subagent row read %+v", got.AgyAgentRows[0])
	}
	if !strings.Contains(got.AgyAgentRows[1].Name, "gem-worker") || !strings.Contains(got.AgyAgentRows[1].Name, "Claude") || !strings.Contains(got.AgyAgentRows[1].Name, "session") {
		t.Errorf("session_open child row read %+v", got.AgyAgentRows[1])
	}
	if !strings.Contains(got.AgyAgentRows[2].State, "idle") {
		t.Errorf("idle session_open child state read %+v", got.AgyAgentRows[2])
	}
	if got.AgyChildOpened.Name != "gem-worker" || !got.AgyChildOpened.Live {
		t.Errorf("tapping session_open child on Gemini sent %+v", got.AgyChildOpened)
	}
	if !strings.Contains(got.SubFeedReq, "id=690a6e3a-8226-48c2-92a3-2ea5df6f460d") || strings.Contains(got.SubFeedReq, ":") {
		t.Errorf("tapping native Gemini subagent requested %q, want direct UUID without colon", got.SubFeedReq)
	}
	if !strings.Contains(got.SubFeedHead, "Backend Auditor") || !strings.Contains(got.SubFeedHead, "Gemini") {
		t.Errorf("native Gemini subagent SubChat header read %q", got.SubFeedHead)
	}

	if got.ClaudeAgentsSub != "1 working, 1 open" {
		t.Errorf("Claude subagents header read %q", got.ClaudeAgentsSub)
	}
	if len(got.ClaudeAgentRows) != 2 || !got.ClaudeAgentRows[0].Stop || got.ClaudeAgentRows[1].Stop {
		t.Errorf("Claude subagent rows read %+v: native stops, session_open child does not", got.ClaudeAgentRows)
	}
	if !strings.Contains(got.ClaudeAgentRows[1].Name, "gem-helper") || !strings.Contains(got.ClaudeAgentRows[1].Name, "session") || !strings.Contains(got.ClaudeAgentRows[1].State, "waiting") {
		t.Errorf("Claude session_open child row read %+v", got.ClaudeAgentRows[1])
	}
	if got.ClaudeChildOpened.Name != "gem-helper" || !got.ClaudeChildOpened.Live {
		t.Errorf("tapping session_open child on Claude sent %+v", got.ClaudeChildOpened)
	}

	// Gemini composer Stop tooltip warns about background commands and subagents in any state.
	for label, tip := range map[string]string{"turnOver": got.TurnOverStopTitle, "midTurn": got.MidTurnStopTitle} {
		if !strings.Contains(tip, "background commands") || !strings.Contains(tip, "subagents") {
			t.Errorf("Gemini %s Stop tooltip %q does not warn about background commands and subagents", label, tip)
		}
	}

	// Gemini in turnOver with background work: Stop opens confirmation naming the command
	// and native subagent, omitting finished tasks, panel observers and session_open children,
	// and does not post session.stop until confirmed.
	g := got.TurnOverGate
	if g.SentBeforeConfirm != 0 || got.SentAfterCancel != 0 {
		t.Errorf("gated Gemini Stop sent before confirm (%d) or after cancel (%d)", g.SentBeforeConfirm, got.SentAfterCancel)
	}
	if !strings.Contains(g.Effect, "background work") || !strings.Contains(g.Effect, "make check") || !strings.Contains(g.Effect, "Backend Auditor") {
		t.Errorf("Gemini turnOver Stop gate effect read %q, want command and native subagent names", g.Effect)
	}
	for _, excluded := range []string{"go vet", "ci-watch", "gem-worker"} {
		if strings.Contains(g.Effect, excluded) {
			t.Errorf("Gemini turnOver Stop gate effect leaked %q: %q", excluded, g.Effect)
		}
	}
	if g.OK != "Stop" {
		t.Errorf("Gemini turnOver Stop gate button read %q, want Stop", g.OK)
	}
	if len(got.SentAfterConfirm) != 1 || got.SentAfterConfirm[0].Kind != "session.stop" ||
		got.SentAfterConfirm[0].Target != "harness-v3" || len(got.SentAfterConfirm[0].Params) != 0 {
		t.Errorf("confirmed Gemini turnOver Stop sent %+v, want session.stop with empty params", got.SentAfterConfirm)
	}

	// More than 3 background items: list the first 3 and count the rest, omitting wakes.
	for _, want := range []string{"make test-go", "make test-web", "make agent-test", "and 1 more"} {
		if !strings.Contains(got.OverflowEffect, want) {
			t.Errorf("Gemini Stop gate with 4 items missed %q: %q", want, got.OverflowEffect)
		}
	}
	if strings.Contains(got.OverflowEffect, "check later") {
		t.Errorf("Gemini Stop gate leaked wake alarm into background work list: %q", got.OverflowEffect)
	}

	// Mid-turn Gemini (turnOver: false): Stop fires immediately without a gate.
	if got.MidTurnGate {
		t.Error("mid-turn Gemini Stop unexpectedly opened a confirmation gate")
	}
	if len(got.MidTurnSent) != 1 || got.MidTurnSent[0].Kind != "session.stop" || got.MidTurnSent[0].Target != "harness-v3" {
		t.Errorf("mid-turn Gemini Stop sent %+v, want immediate session.stop", got.MidTurnSent)
	}
}
