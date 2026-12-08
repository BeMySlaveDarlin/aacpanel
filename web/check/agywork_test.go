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
		Text string `json:"text"`
		Held string `json:"held"`
		Stop bool   `json:"stop"`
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
}
