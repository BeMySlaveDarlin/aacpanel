package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEffectiveLaunchOverridesFieldByField(t *testing.T) {
	cases := []struct {
		what    string
		profile string
		project string
		want    string
	}{
		{
			what:    "the project refines some of the fields",
			profile: `{"model":"opus","effort":"high","permissionMode":"plan"}`,
			project: `{"model":"sonnet"}`,
			want:    `{"model":"sonnet","effort":"high","permissionMode":"plan"}`,
		},
		{
			what:    "a field is overridden by the project",
			profile: `{"permissionMode":"plan"}`,
			project: `{"permissionMode":"bypassPermissions"}`,
			want:    `{"permissionMode":"bypassPermissions"}`,
		},
		{
			what:    "env is merged key by key",
			profile: `{"env":{"CLAUDE_CONFIG_DIR":"/home/u/.claude","LANG":"ru_RU.UTF-8"}}`,
			project: `{"env":{"LANG":"C","AACP_DEBUG":"1"}}`,
			want: `{"env":{"CLAUDE_CONFIG_DIR":"/home/u/.claude",` +
				`"LANG":"C","AACP_DEBUG":"1"}}`,
		},
		{
			what:    "args are replaced wholesale",
			profile: `{"args":["--verbose","--no-color"]}`,
			project: `{"args":["--resume"]}`,
			want:    `{"args":["--resume"]}`,
		},
		{
			what:    "the project does not name args — the profile's remain",
			profile: `{"args":["--verbose"]}`,
			project: `{"model":"opus"}`,
			want:    `{"args":["--verbose"],"model":"opus"}`,
		},
		{
			what:    "empty on both sides",
			profile: ``,
			project: ``,
			want:    `{}`,
		},
		{
			what:    "empty objects on both sides",
			profile: `{}`,
			project: `{}`,
			want:    `{}`,
		},
		{
			what:    "the profile is silent — we take the project whole",
			profile: ``,
			project: `{"model":"opus","env":{"A":"1"}}`,
			want:    `{"model":"opus","env":{"A":"1"}}`,
		},
		{
			what:    "the project is silent — we take the profile whole",
			profile: `{"model":"opus","args":["--verbose"]}`,
			project: `{}`,
			want:    `{"model":"opus","args":["--verbose"]}`,
		},
		{
			what:    "env on the project only",
			profile: `{"model":"opus"}`,
			project: `{"env":{"A":"1"}}`,
			want:    `{"model":"opus","env":{"A":"1"}}`,
		},
		{
			what:    "env on the profile only",
			profile: `{"env":{"A":"1"}}`,
			project: `{"model":"opus"}`,
			want:    `{"env":{"A":"1"},"model":"opus"}`,
		},
	}

	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			got, err := EffectiveLaunch(json.RawMessage(c.profile), nil, json.RawMessage(c.project))
			if err != nil {
				t.Fatalf("the merge refused: %v", err)
			}
			if !sameJSON(t, got, c.want) {
				t.Errorf("got %s, expected %s", got, c.want)
			}
		})
	}
}

func TestEffectiveLaunchMergesContourGroupAndProject(t *testing.T) {
	contour := json.RawMessage(`{"model":"opus","effort":"high","permissionMode":"plan","env":{"A":"1","B":"2","C":"3"}}`)
	group := json.RawMessage(`{"effort":"medium","codexPermissionMode":"ask","env":{"B":"20","D":"4"}}`)
	project := json.RawMessage(`{"permissionMode":"auto","env":{"C":"30"}}`)
	got, err := EffectiveLaunch(contour, group, project)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"opus","effort":"medium","permissionMode":"auto","codexPermissionMode":"ask","env":{"A":"1","B":"20","C":"30","D":"4"}}`
	if !sameJSON(t, got, want) {
		t.Errorf("got %s, expected %s", got, want)
	}
}

func TestEffectiveLaunchIsStable(t *testing.T) {
	profile := json.RawMessage(`{"model":"opus","effort":"high","env":{"B":"2","A":"1"}}`)
	group := json.RawMessage(`{"codexEffort":"high","env":{"D":"4"}}`)
	project := json.RawMessage(`{"effort":"high","env":{"C":"3"}}`)

	first, err := EffectiveLaunch(profile, group, project)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, err := EffectiveLaunch(profile, group, project)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatalf("two merges of one input gave %s and %s", first, again)
		}
	}
}

func TestEffectiveLaunchRefusesBrokenSide(t *testing.T) {
	cases := map[string][3]string{
		"a broken profile":        {`{"model":`, `{}`, `{}`},
		"a broken group":          {`{}`, `{"model":`, `{}`},
		"a broken project":        {`{}`, `{}`, `{"model":`},
		"the profile is a number": {`5`, `{}`, `{}`},
		"the group is a list":     {`{}`, `[1]`, `{}`},
		"the project is a list":   {`{}`, `{}`, `[1,2]`},
	}
	for what, triple := range cases {
		t.Run(what, func(t *testing.T) {
			_, err := EffectiveLaunch(json.RawMessage(triple[0]), json.RawMessage(triple[1]), json.RawMessage(triple[2]))
			if err == nil {
				t.Fatal("broken parameters merged without an error")
			}
			if !strings.Contains(err.Error(), "the profile") && !strings.Contains(err.Error(), "the group") && !strings.Contains(err.Error(), "the project") {
				t.Errorf("the error does not name the side: %v", err)
			}
		})
	}
}

func TestEffectiveLaunchTellsEmptyIntentFromNoIntent(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		project string
		want    string
	}{
		{
			name:    "the project is silent — the intent is inherited from the profile",
			profile: `{"intent":"/rs"}`,
			project: `{"model":"opus"}`,
			want:    "/rs",
		},
		{
			name:    "the project names its own — and that is what wins",
			profile: `{"intent":"/rs"}`,
			project: `{"intent":"run the checks"}`,
			want:    "run the checks",
		},
		{
			name:    "the project says \"empty\" — there is no intent at all",
			profile: `{"intent":"/rs"}`,
			project: `{"intent":""}`,
			want:    "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := EffectiveLaunch(json.RawMessage(c.profile), nil, json.RawMessage(c.project))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			value, ok := got["intent"]
			if !ok {
				t.Fatalf("the intent key disappeared during the merge: %s", raw)
			}
			if value != c.want {
				t.Errorf("the intent after the merge is %q, %q was expected", value, c.want)
			}
		})
	}
}

// The context cap travels with the launch to the executor, which keeps it for
// the host: a number from the contour unless the project names its own, and
// no key where nobody names one — the panel's default is said by the schema,
// not written into every launch.
func TestEffectiveLaunchCarriesTheContextCap(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		project string
		want    any
	}{
		{
			name:    "the project is silent — the cap comes from the profile",
			profile: `{"contextCap":80}`,
			project: `{"model":"opus"}`,
			want:    float64(80),
		},
		{
			name:    "the project names its own — and that is what wins",
			profile: `{"contextCap":80}`,
			project: `{"contextCap":60}`,
			want:    float64(60),
		},
		{
			name:    "neither side names it — there is no key",
			profile: `{"model":"opus"}`,
			project: `{"effort":"high"}`,
			want:    nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := EffectiveLaunch(json.RawMessage(c.profile), nil, json.RawMessage(c.project))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			value, ok := got["contextCap"]
			if c.want == nil {
				if ok {
					t.Fatalf("a cap appeared out of nowhere: %s", raw)
				}
				return
			}
			if !ok || value != c.want {
				t.Errorf("the cap after the merge is %v (%T), %v was expected", value, value, c.want)
			}
		})
	}
}
