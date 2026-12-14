package check

import (
	"strings"
	"testing"
)

type planCardShot struct {
	Label     string `json:"label"`
	Lead      string `json:"lead"`
	Body      string `json:"body"`
	HasBody   bool   `json:"hasBody"`
	Button    string `json:"button"`
	Meta      string `json:"meta"`
	Expanded  string `json:"expanded"`
	HasCutBtn bool   `json:"hasCutBtn"`
	Text      string `json:"text"`
}

type planCardOut struct {
	Wide         bool           `json:"wide"`
	Initial      []planCardShot `json:"initial"`
	ExpandedOne  []planCardShot `json:"expandedOne"`
	AfterLive    []planCardShot `json:"afterLive"`
	CutLoaded    planCardShot   `json:"cutLoaded"`
	CollapsedOne []planCardShot `json:"collapsedOne"`
}

// PlanCard starts collapsed to its lead line and Show plan toggle on phone and
// desktop, renders full markdown (and full-text loading when cut) on demand,
// retains expand state across live updates, and folds back on Hide plan.
func TestPlanCardCollapsesByDefault(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{
		{"phone", runFixture},
		{"desktop", runWideFixture},
	} {
		t.Run(screen.name, func(t *testing.T) {
			parallel(t)
			var got planCardOut
			screen.run(t, "plancard.html", &got)

			if len(got.Initial) != 3 {
				t.Fatalf("plan cards = %d, want 3", len(got.Initial))
			}

			// 1. All 3 cards start collapsed with only lead line and Show plan button.
			c0, c1, c2 := got.Initial[0], got.Initial[1], got.Initial[2]
			if c0.Label != "plan" || c0.Lead != "Migration rollout" || c0.HasBody ||
				c0.Button != "Show plan" || c0.Meta != "3 steps" || c0.Expanded != "false" ||
				strings.Contains(c0.Text, "Drop the legacy endpoint") {
				t.Errorf("initial card 0 not collapsed as expected: %+v", c0)
			}
			if c1.Lead != "Audit the CSS tokens in feed.css." || c1.HasBody ||
				c1.Button != "Show plan" || c1.Meta != "2 lines" || c1.Expanded != "false" ||
				strings.Contains(c1.Text, "Verify dark theme") {
				t.Errorf("initial card 1 not collapsed as expected: %+v", c1)
			}
			if c2.Lead != "Storage clean-up" || c2.HasBody || c2.HasCutBtn ||
				c2.Button != "Show plan" || c2.Meta != "2+ steps" || c2.Expanded != "false" ||
				strings.Contains(c2.Text, "Vacuum WAL files") {
				t.Errorf("initial cut card 2 not collapsed as expected: %+v", c2)
			}

			// 2. Expanding card 0 shows full markdown and switches button to Hide plan.
			e0, e1 := got.ExpandedOne[0], got.ExpandedOne[1]
			if !e0.HasBody || e0.Lead != "" || e0.Button != "Hide plan" || e0.Expanded != "true" ||
				!strings.Contains(e0.Body, "Drop the legacy endpoint") {
				t.Errorf("expanded card 0 did not show full plan: %+v", e0)
			}
			if e1.HasBody || e1.Button != "Show plan" {
				t.Errorf("expanding card 0 affected card 1: %+v", e1)
			}

			// 3. Incoming live message preserves card 0 open and card 1 collapsed.
			if !got.AfterLive[0].HasBody || got.AfterLive[0].Button != "Hide plan" ||
				got.AfterLive[1].HasBody || got.AfterLive[1].Button != "Show plan" {
				t.Errorf("live turn reset plan card state: %+v", got.AfterLive)
			}

			// 4. Cut plan expands and loads full text in place.
			if !got.CutLoaded.HasBody || got.CutLoaded.HasCutBtn || got.CutLoaded.Button != "Hide plan" ||
				got.CutLoaded.Meta != "3 steps" || !strings.Contains(got.CutLoaded.Body, "Verify backup checksums") {
				t.Errorf("cut plan card after full-text load = %+v", got.CutLoaded)
			}

			// 5. Clicking Hide plan collapses card 0 back without affecting card 2.
			f0 := got.CollapsedOne[0]
			if f0.HasBody || f0.Lead != "Migration rollout" || f0.Button != "Show plan" || f0.Expanded != "false" ||
				strings.Contains(f0.Text, "Drop the legacy endpoint") {
				t.Errorf("card 0 did not collapse back: %+v", f0)
			}
		})
	}
}
