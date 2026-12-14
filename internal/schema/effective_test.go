package schema

import (
	"reflect"
	"testing"
)

func valueOf(t *testing.T, vs []Value, key string) Value {
	t.Helper()
	for _, v := range vs {
		if v.Key == key {
			return v
		}
	}
	t.Fatalf("no value for %s among %v", key, vs)
	return Value{}
}

// Every parameter gets one value with the layer that gave it: the project
// over the group over the contour over the account, and the schema's outcome
// where nobody says anything. A false a project stores is a value, not a
// silence: it is how a project turns off what an upper layer turns on.
func TestEffectiveNamesTheLayerOfEveryValue(t *testing.T) {
	account := map[string]any{"model": "opus[1m]", "effort": "xhigh", "permissionMode": "auto"}
	contour := map[string]any{"remoteControl": true, "effort": "high", "contextCap": float64(70), "env": map[string]any{"A": "1", "B": "2", "C": "3"}}
	group := map[string]any{"effort": "medium", "codexPermissionMode": "auto", "agyPermissionMode": "acceptEdits", "env": map[string]any{"B": "20", "D": "4"}}
	project := map[string]any{"remoteControl": false, "intent": "", "env": map[string]any{"C": "30"}, "codexModel": "gpt-5.5", "agyModel": "gemini-4-neon"}

	got := Effective(account, contour, group, project)
	if len(got) != len(Params()) {
		t.Fatalf("%d values for %d parameters", len(got), len(Params()))
	}
	for i, p := range Params() {
		if got[i].Key != p.Key {
			t.Errorf("value %d is %s, the schema's %s — the page shows them in the schema's order", i, got[i].Key, p.Key)
		}
	}
	cases := []struct {
		key   string
		value any
		layer string
	}{
		{"model", "opus[1m]", LayerAccount},
		{"effort", "medium", LayerGroup},
		{"permissionMode", "auto", LayerAccount},
		{"remoteControl", false, LayerProject},
		{"intent", "", LayerProject},
		{"transport", nil, LayerClaude},
		{"contextCap", float64(70), LayerContour},
		{"autoRestart", false, LayerPanel},
		{"restartIntent", nil, LayerClaude},
		{"panelTools", true, LayerPanel},
		{"reviveAtOnce", false, LayerPanel},
		{"parentQuestions", true, LayerPanel},
		{"parentQuestionWait", 5, LayerPanel},
		{"agent", nil, LayerClaude},
		{"codexModel", "gpt-5.5", LayerProject},
		{"codexPermissionMode", "auto", LayerGroup},
		{"agyModel", "gemini-4-neon", LayerProject},
		{"agyPermissionMode", "acceptEdits", LayerGroup},
	}
	for _, c := range cases {
		v := valueOf(t, got, c.key)
		if v.Value != c.value || v.Layer != c.layer {
			t.Errorf("%s is %v from %s — meant %v from %s", c.key, v.Value, v.Layer, c.value, c.layer)
		}
	}
	env := valueOf(t, got, "env")
	if !reflect.DeepEqual(env.Value, map[string]any{"A": "1", "B": "20", "C": "30", "D": "4"}) ||
		!reflect.DeepEqual(env.From, map[string]string{"A": LayerContour, "B": LayerGroup, "C": LayerProject, "D": LayerGroup}) {
		t.Errorf("env is %v from %v — merged key by key across contour, group and project", env.Value, env.From)
	}
}

// What the launcher is given carries the contour, group and project only:
// claude reads the account's settings itself, and a flag made of them would
// pin the project to what the account said on the day. The panel's defaults
// are not written into it either — the schema says them.
func TestLaunchLeavesTheAccountToClaude(t *testing.T) {
	got := Launch(
		map[string]any{"effort": "high", "room": "x", "env": map[string]any{"A": "1", "B": "2"}},
		map[string]any{"effort": "medium", "codexPermissionMode": "ask", "env": map[string]any{"B": "20"}},
		map[string]any{"remoteControl": false, "autoRestart": true, "env": map[string]any{"C": "3"}},
	)
	want := map[string]any{
		"effort":              "medium",
		"codexPermissionMode": "ask",
		"remoteControl":       false,
		"autoRestart":         true,
		"env":                 map[string]any{"A": "1", "B": "20", "C": "3"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("launch %v, meant %v", got, want)
	}
}
