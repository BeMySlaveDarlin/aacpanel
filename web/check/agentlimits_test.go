package check

import (
	"slices"
	"strings"
	"testing"
)

func TestAgentLimitsAcrossUsageMenuAndGeminiBadge(t *testing.T) {
	var got struct {
		Usage []struct {
			Name   string   `json:"name"`
			Agents []string `json:"agents"`
		} `json:"usage"`
		MenuClaude struct {
			N, S, Title string
		} `json:"menuClaude"`
		MenuCodex struct {
			N, S, Title string
		} `json:"menuCodex"`
		MenuGemini struct {
			N, S, Title string
		} `json:"menuGemini"`
		GemBefore struct {
			Tone, Word, Time string
		} `json:"gemBefore"`
		GemAfter struct {
			Tone, Word string
		} `json:"gemAfter"`
	}
	runFixture(t, "agentlimits.html", &got)

	if len(got.Usage) != 2 ||
		got.Usage[0].Name != "mix" || !slices.Equal(got.Usage[0].Agents, []string{"Claude", "Codex", "Gemini"}) ||
		got.Usage[1].Name != "gem" || !slices.Equal(got.Usage[1].Agents, []string{"Gemini"}) {
		t.Errorf("Usage Limits rows = %+v", got.Usage)
	}
	if got.MenuClaude.N != "7%5 h" || got.MenuClaude.S != "Claude · week 21%" || !strings.Contains(got.MenuClaude.Title, "personal") {
		t.Errorf("HostMenu Claude tile = %+v", got.MenuClaude)
	}
	if got.MenuCodex.N != "42%week" || got.MenuCodex.S != "Codex" || !strings.Contains(got.MenuCodex.Title, "Codex") {
		t.Errorf("HostMenu Codex tile = %+v", got.MenuCodex)
	}
	if got.MenuGemini.N != "60%5 h" || got.MenuGemini.S != "Gemini · week 25%" || !strings.Contains(got.MenuGemini.Title, "Gemini") {
		t.Errorf("HostMenu Gemini tile = %+v", got.MenuGemini)
	}
	if got.GemBefore.Tone != "limit" || got.GemBefore.Word != "limit" || !strings.HasPrefix(got.GemBefore.Time, "→") {
		t.Errorf("Gemini badge before reset = %+v", got.GemBefore)
	}
	if got.GemAfter.Tone != "wait" || got.GemAfter.Word != "stopped by the limit" {
		t.Errorf("Gemini badge after reset = %+v", got.GemAfter)
	}
}
