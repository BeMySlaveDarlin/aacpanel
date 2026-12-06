package check

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"aacpanel/internal/schema"
)

// TestSettingsScreensIgnoreAgyKeysUntilEnabled: adding agy keys and agent=agy
// to the launch schema must not change what the contour, group or project
// settings screens draw until the Gemini UI descriptor is added.
func TestSettingsScreensIgnoreAgyKeysUntilEnabled(t *testing.T) {
	params := schema.Params()
	hasAgyOption := false
	agyParams := 0
	for _, p := range params {
		if p.Key == "agent" {
			for _, o := range p.Options {
				if o.Value == schema.AgentAgy {
					hasAgyOption = true
				}
			}
		}
		if p.Agent == schema.AgentAgy {
			agyParams++
		}
	}
	if !hasAgyOption || agyParams == 0 {
		t.Fatalf("schema is missing agy entries: hasAgyOption=%v agyParams=%d", hasAgyOption, agyParams)
	}

	stripped := make([]schema.Param, 0, len(params))
	for _, p := range params {
		if p.Agent == schema.AgentAgy {
			continue
		}
		if p.Key == "agent" {
			opts := make([]schema.Option, 0, len(p.Options))
			for _, o := range p.Options {
				if o.Value != schema.AgentAgy {
					opts = append(opts, o)
				}
			}
			p.Options = opts
		}
		stripped = append(stripped, p)
	}

	serveParams := func(list []schema.Param) map[string]http.Handler {
		return map[string]http.Handler{
			"/api/profiles/schema": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"params":  list,
					"retired": schema.RetiredKeys(),
					"layers":  []string{schema.LayerClaude, schema.LayerPanel, schema.LayerAccount, schema.LayerContour, schema.LayerGroup, schema.LayerProject},
					"traits":  map[string]any{},
				})
			}),
		}
	}

	type view struct {
		Tabs         []string `json:"tabs"`
		RosterAgents []string `json:"rosterAgents"`
		RosterText   []string `json:"rosterText"`
		Rows         []string `json:"rows"`
		BodyText     string   `json:"bodyText"`
	}
	type result struct {
		Contour view `json:"contour"`
		Group   view `json:"group"`
		Project view `json:"project"`
	}

	var withAgy, withoutAgy result
	runFixtureServing(t, "agysettings_hidden.html", phoneScreen, phonePointer, serveParams(params), &withAgy)
	runFixtureServing(t, "agysettings_hidden.html", phoneScreen, phonePointer, serveParams(stripped), &withoutAgy)

	if !reflect.DeepEqual(withAgy, withoutAgy) {
		t.Fatalf("settings screens differ with agy schema keys:\nwith:    %+v\nwithout: %+v", withAgy, withoutAgy)
	}
	for name, v := range map[string]view{"contour": withAgy.Contour, "group": withAgy.Group, "project": withAgy.Project} {
		if strings.Join(v.Tabs, "|") != "Claude|Codex" {
			t.Errorf("%s tabs = %v, want Claude|Codex", name, v.Tabs)
		}
		if strings.Join(v.RosterAgents, "|") != "claude|codex" {
			t.Errorf("%s roster agents = %v, want claude|codex", name, v.RosterAgents)
		}
		lower := strings.ToLower(v.BodyText)
		if strings.Contains(lower, "gemini") || strings.Contains(lower, "agy") {
			t.Errorf("%s leaked Gemini/agy text: %q", name, v.BodyText)
		}
	}
}
