package agy

import (
	"slices"
	"testing"
	"time"
)

func TestGeminiModelFilteringDropsClaude(t *testing.T) {
	avail := []AvailableModel{
		{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
		{ModelID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
		{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
		{ModelID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ModelID: "gemini-4-carbon-medium", Name: "Gemini 4 Carbon (Medium)"},
		{ModelID: "gemini-4-carbon-low", Name: "Gemini 4 Carbon (Low)"},
		{ModelID: "gemini-4-hydrogen-high", Name: "Gemini 4 Hydrogen (High)"},
		{ModelID: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)"},
		{ModelID: "gemini-pro-orchestrator", Name: "Orchestrator (Carbon)"},
		{ModelID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
		{ModelID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)"},
	}
	rawOpts := []ConfigOption{
		{
			ID:           "model",
			Name:         "Model",
			CurrentValue: "gemini-4-neon",
			Options: []ConfigChoice{
				{Value: "gemini-4-neon", Name: "Gemini 4 Neon"},
				{Value: "gemini-4-carbon", Name: "Gemini 4 Carbon"},
				{Value: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen"},
				{Value: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)"},
				{Value: "gemini-pro-orchestrator", Name: "Orchestrator (Carbon)"},
				{Value: "claude-opus-5-5", Name: "Claude Opus 5.5"},
				{Value: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5"},
			},
		},
		{
			ID:           "thought_level",
			CurrentValue: "high",
			Options:      []ConfigChoice{{Value: "low", Name: "Low"}, {Value: "high", Name: "High"}},
		},
	}

	filtered := FilterConfigOptions(rawOpts)
	if len(filtered) != 2 {
		t.Fatalf("filtered config options count = %d, want 2", len(filtered))
	}
	for _, c := range filtered[0].Options {
		if !IsGeminiModel(c.Value) {
			t.Errorf("non-Gemini model %q leaked into filtered configOptions", c.Value)
		}
	}
	if len(filtered[0].Options) != 5 {
		t.Errorf("filtered model choices = %d, want 5 Gemini models", len(filtered[0].Options))
	}

	models := ModelsFromSession(avail, filtered)
	if len(models) != 5 {
		t.Fatalf("grouped models = %d (%+v), want 5", len(models), models)
	}
	if models[0].Model != "gemini-4-neon" || models[0].Effort != "high" ||
		!slices.Equal(models[0].Efforts, []string{"low", "medium", "high", "xhigh"}) {
		t.Errorf("neon model = %+v", models[0])
	}
	if models[1].Model != "gemini-4-carbon" || models[1].Effort != "medium" ||
		!slices.Equal(models[1].Efforts, []string{"low", "medium"}) {
		t.Errorf("carbon model = %+v", models[1])
	}
	if models[3].Model != "gemini-pro-orchestrator-neon" || models[3].Effort != "" ||
		models[3].Efforts == nil || len(models[3].Efforts) != 0 {
		t.Errorf("orchestrator model = %+v, want empty non-nil efforts", models[3])
	}
	for _, m := range models {
		if !IsGeminiModel(m.Model) {
			t.Errorf("non-Gemini model %q leaked into catalog", m.Model)
		}
	}
}

func TestParseModelsOutputStripsSpinnerAndFiltersClaude(t *testing.T) {
	stdout := "\r⠋ Fetching available models...\rgemini-4-neon-high             Gemini 4 Neon (High)\n" +
		"gemini-4-neon-xhigh            Gemini 4 Neon (XHigh)\n" +
		"gemini-4-neon-low              Gemini 4 Neon (Low)\n" +
		"gemini-pro-orchestrator-argon  Orchestrator (Argon)\n" +
		"claude-opus-5-5-high           Claude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)\n"

	got := ParseModelsOutput(stdout)
	if len(got) != 2 {
		t.Fatalf("ParseModelsOutput = %+v, want 2 Gemini models", got)
	}
	if got[0].Model != "gemini-4-neon" || got[0].Name != "Gemini 4 Neon" || got[0].Effort != "high" ||
		!slices.Equal(got[0].Efforts, []string{"low", "high", "xhigh"}) {
		t.Errorf("first parsed model = %+v", got[0])
	}
	if got[1].Model != "gemini-pro-orchestrator-argon" || got[1].Name != "Orchestrator (Argon)" ||
		len(got[1].Efforts) != 0 {
		t.Errorf("orchestrator parsed model = %+v", got[1])
	}
}

func TestKeepAndReadModelsRoundTrip(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	want := []Model{
		{Model: "gemini-4-neon", Name: "Gemini 4 Neon", Effort: "high", Efforts: []string{"low", "high"}},
		{Model: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)", Efforts: []string{}},
	}
	if err := KeepModels(want, time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadModels()
	if !ok || len(got) != len(want) {
		t.Fatalf("ReadModels = %+v (ok=%v), want %+v", got, ok, want)
	}
	if got[0].Model != want[0].Model || !slices.Equal(got[0].Efforts, want[0].Efforts) {
		t.Errorf("reloaded model 0 = %+v, want %+v", got[0], want[0])
	}
	if got[1].Efforts == nil || len(got[1].Efforts) != 0 {
		t.Errorf("reloaded orchestrator efforts = %#v, want empty non-nil slice", got[1].Efforts)
	}
}
