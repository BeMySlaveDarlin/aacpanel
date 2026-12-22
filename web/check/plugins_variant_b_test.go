package check

import (
	"slices"
	"strings"
	"testing"
)

type variantBRowShot struct {
	TopDiffPill     float64  `json:"topDiffPill"`
	TopDiffAge      float64  `json:"topDiffAge"`
	RefWidth        float64  `json:"refWidth"`
	RefText         string   `json:"refText"`
	AgeRightGap     float64  `json:"ageRightGap"`
	RightRowActions int      `json:"rightRowActions"`
	RowActions      []string `json:"rowActions"`
	TitleClamp      string   `json:"titleClamp"`
	MetaNoWrap      string   `json:"metaNoWrap"`
}

type variantBHeadShot struct {
	Title              string   `json:"title"`
	Subtitle           string   `json:"subtitle"`
	HasBack            bool     `json:"hasBack"`
	CloseCount         int      `json:"closeCount"`
	HasBackToText      bool     `json:"hasBackToText"`
	SettingsCount      int      `json:"settingsCount"`
	ExternalLinks      []string `json:"externalLinks"`
	DirectRefreshCount int      `json:"directRefreshCount"`
}

type variantBShot struct {
	Error    string   `json:"error"`
	MrGroups []string `json:"mrGroups"`
	MrFilter struct {
		Bar        bool     `json:"bar"`
		Chips      int      `json:"chips"`
		OldField   bool     `json:"oldField"`
		GroupPills []string `json:"groupPills"`
	} `json:"mrFilter"`
	PlFilter struct {
		Bar      bool `json:"bar"`
		OldField bool `json:"oldField"`
	} `json:"plFilter"`
	MrRowApproved      variantBRowShot  `json:"mrRowApproved"`
	MrRowReview        variantBRowShot  `json:"mrRowReview"`
	MrHead             variantBHeadShot `json:"mrHead"`
	MrMoreHasRefresh   bool             `json:"mrMoreHasRefresh"`
	MrLayout           string           `json:"mrLayout"`
	MrBannerTexts      []string         `json:"mrBannerTexts"`
	MrCiActions        []string         `json:"mrCiActions"`
	MrCiLinks          []string         `json:"mrCiLinks"`
	MrLifecycleActions []struct {
		Tool string `json:"tool"`
		Cls  string `json:"cls"`
	} `json:"mrLifecycleActions"`
	MrCloseConfirmInside bool             `json:"mrCloseConfirmInside"`
	MrVerdictActions     []string         `json:"mrVerdictActions"`
	MrVerdictPos         string           `json:"mrVerdictPos"`
	MrHasCommentForm     bool             `json:"mrHasCommentForm"`
	MrCommentButtons     int              `json:"mrCommentButtons"`
	MrAllVerdictComment  int              `json:"mrAllVerdictComment"`
	PlRow                variantBRowShot  `json:"plRow"`
	PlHead               variantBHeadShot `json:"plHead"`
	PlExternalInBody     int              `json:"plExternalInBody"`
	PlStatusActions      []string         `json:"plStatusActions"`
	PlLinkViews          []string         `json:"plLinkViews"`
	PlHasModeTabs        int              `json:"plHasModeTabs"`
	PlHasSelectedJob     bool             `json:"plHasSelectedJob"`
	PrListRow            variantBRowShot  `json:"prListRow"`
	PrHead               variantBHeadShot `json:"prHead"`
	PrLayout             string           `json:"prLayout"`
	PrSubtabs            []string         `json:"prSubtabs"`
	PrVerdictCount       int              `json:"prVerdictCount"`
	PrLifecycleActions   []string         `json:"prLifecycleActions"`
	PrCiActions          []string         `json:"prCiActions"`
}

func checkVariantBRow(t *testing.T, label string, r variantBRowShot, wantRef string, wantActions []string) {
	t.Helper()
	if r.TopDiffPill > 4 || r.TopDiffAge > 4 {
		t.Errorf("%s top row wrapped: topDiffPill=%.2f topDiffAge=%.2f", label, r.TopDiffPill, r.TopDiffAge)
	}
	if r.RefText != wantRef || r.RefWidth <= 0 {
		t.Errorf("%s ref = %q (w=%.1f), want %q visible", label, r.RefText, r.RefWidth, wantRef)
	}
	if r.AgeRightGap > 4 {
		t.Errorf("%s age is not aligned to right edge of content column: gap=%.2f", label, r.AgeRightGap)
	}
	if r.RightRowActions != 0 {
		t.Errorf("%s right chevron column has %d row actions, want 0", label, r.RightRowActions)
	}
	if !slices.Equal(r.RowActions, wantActions) {
		t.Errorf("%s rowActions = %v, want %v", label, r.RowActions, wantActions)
	}
	if r.TitleClamp != "2" {
		t.Errorf("%s title webkit-line-clamp = %q, want 2", label, r.TitleClamp)
	}
	if r.MetaNoWrap != "nowrap" {
		t.Errorf("%s meta flexWrap = %q, want nowrap", label, r.MetaNoWrap)
	}
}

func checkVariantBHeader(t *testing.T, label string, h variantBHeadShot, wantTitle, wantSub, wantExt string) {
	t.Helper()
	if h.Title != wantTitle {
		t.Errorf("%s header title = %q, want %q", label, h.Title, wantTitle)
	}
	if h.Subtitle != wantSub {
		t.Errorf("%s header subtitle = %q, want %q", label, h.Subtitle, wantSub)
	}
	if !h.HasBack || h.CloseCount != 0 || h.HasBackToText || h.SettingsCount != 0 || h.DirectRefreshCount != 0 {
		t.Errorf("%s detail header controls mismatch: %+v", label, h)
	}
	if len(h.ExternalLinks) != 1 || h.ExternalLinks[0] != wantExt {
		t.Errorf("%s external links = %v, want [%q]", label, h.ExternalLinks, wantExt)
	}
}

func checkVariantBFlow(t *testing.T, got *variantBShot, wide bool) {
	t.Helper()
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if !slices.ContainsFunc(got.MrGroups, func(g string) bool { return strings.Contains(g, "Approved by you") }) {
		t.Errorf("MR groups missing Approved by you: %v", got.MrGroups)
	}
	if f := got.MrFilter; !f.Bar || f.Chips != 3 || f.OldField ||
		!slices.Equal(f.GroupPills, []string{"All 2", "Approved by you 1", "Review requested 1"}) {
		t.Errorf("list with a filter block: bar=%v chips=%d oldField=%v groupPills=%q, want the bar in place of the field and the group pills kept",
			f.Bar, f.Chips, f.OldField, f.GroupPills)
	}
	if f := got.PlFilter; f.Bar || !f.OldField {
		t.Errorf("list without a filter block: bar=%v oldField=%v, want the field filtering rows on screen", f.Bar, f.OldField)
	}
	checkVariantBRow(t, "mr approved", got.MrRowApproved, "!12232", nil)
	checkVariantBRow(t, "mr review", got.MrRowReview, "!12050", nil)
	checkVariantBRow(t, "pipeline", got.PlRow, "#48219", []string{"retry_pipeline"})
	checkVariantBRow(t, "pr list", got.PrListRow, "#2209", nil)

	checkVariantBHeader(t, "mr detail", got.MrHead, "MR !12232", "GitLab · algoritmika_org/development/lms", "GitLab ↗")
	if !got.MrMoreHasRefresh {
		t.Error("MR detail overflow menu did not expose Refresh")
	}
	wantLayout := "phone-b"
	if wide {
		wantLayout = "desktop-split"
	}
	if got.MrLayout != wantLayout {
		t.Errorf("MR layout = %q, want %q", got.MrLayout, wantLayout)
	}
	for _, banner := range got.MrBannerTexts {
		if strings.Contains(banner, "Open on GitLab") || strings.Contains(banner, "CI/CD pipelines for branch") || strings.Contains(banner, "Latest pipeline") {
			t.Errorf("MR card kept legacy standalone banner %q", banner)
		}
	}
	if !slices.Equal(got.MrCiActions, []string{"retry_pipeline"}) {
		t.Errorf("MR CI block actions = %v, want [retry_pipeline]", got.MrCiActions)
	}
	if !slices.Equal(got.MrCiLinks, []string{"pipeline", "pipelines"}) {
		t.Errorf("MR CI block links = %v, want [pipeline pipelines]", got.MrCiLinks)
	}
	if len(got.MrLifecycleActions) != 2 ||
		got.MrLifecycleActions[0].Tool != "merge_mr" || !strings.Contains(got.MrLifecycleActions[0].Cls, "primary") ||
		got.MrLifecycleActions[1].Tool != "close_mr" || !strings.Contains(got.MrLifecycleActions[1].Cls, "danger") {
		t.Errorf("MR lifecycle actions = %+v, want merge_mr primary + close_mr danger", got.MrLifecycleActions)
	}
	if !got.MrCloseConfirmInside {
		t.Error("close_mr did not open inline confirmation inside lifecycle block")
	}
	if !slices.Equal(got.MrVerdictActions, []string{"unapprove_mr"}) {
		t.Errorf("MR verdict bar actions = %v, want [unapprove_mr]", got.MrVerdictActions)
	}
	if !wide && got.MrVerdictPos != "sticky" {
		t.Errorf("phone MR verdict bar position = %q, want sticky", got.MrVerdictPos)
	}
	if got.MrAllVerdictComment != 0 {
		t.Errorf("verdict bar leaked %d non-review actions", got.MrAllVerdictComment)
	}
	if !got.MrHasCommentForm || got.MrCommentButtons != 0 {
		t.Errorf("MR conversation mismatch: form=%v buttons=%d", got.MrHasCommentForm, got.MrCommentButtons)
	}

	checkVariantBHeader(t, "pipeline detail", got.PlHead, "Pipeline #48219", "GitLab · north/lms-core", "GitLab ↗")
	if got.PlExternalInBody != 0 || !slices.Equal(got.PlStatusActions, []string{"retry_pipeline"}) || !slices.Equal(got.PlLinkViews, []string{"mr"}) {
		t.Errorf("pipeline status row mismatch: extInBody=%d actions=%v links=%v", got.PlExternalInBody, got.PlStatusActions, got.PlLinkViews)
	}
	if got.PlHasModeTabs != 2 || !got.PlHasSelectedJob {
		t.Errorf("pipeline layout mismatch: modeTabs=%d selectedJob=%v", got.PlHasModeTabs, got.PlHasSelectedJob)
	}

	checkVariantBHeader(t, "pr 2209 detail", got.PrHead, "PR #2209", "GitHub · evirma/evirma", "GitHub ↗")
	if got.PrLayout != wantLayout {
		t.Errorf("PR 2209 layout = %q, want %q", got.PrLayout, wantLayout)
	}
	wantSubtabs := []string{"overview", "threads", "diff"}
	if wide {
		wantSubtabs = []string{"threads", "diff"}
	}
	if !slices.Equal(got.PrSubtabs, wantSubtabs) {
		t.Errorf("PR 2209 subtabs = %v, want %v", got.PrSubtabs, wantSubtabs)
	}
	if got.PrVerdictCount != 0 {
		t.Errorf("own PR without review actions rendered %d verdict bars, want 0", got.PrVerdictCount)
	}
	if !slices.Equal(got.PrCiActions, []string{"rerun_ci"}) {
		t.Errorf("PR 2209 CI actions = %v, want [rerun_ci]", got.PrCiActions)
	}
	if !slices.Equal(got.PrLifecycleActions, []string{"merge_pr", "close_pr", "ready_pr"}) {
		t.Errorf("PR 2209 lifecycle actions = %v, want [merge_pr close_pr ready_pr]", got.PrLifecycleActions)
	}
}

func TestPluginVariantBPhone(t *testing.T) {
	var got variantBShot
	runFixture(t, "plugins_variant_b.html", &got)
	checkVariantBFlow(t, &got, false)
}

func TestPluginVariantBDesktop(t *testing.T) {
	var got variantBShot
	runWideFixture(t, "plugins_variant_b.html", &got)
	checkVariantBFlow(t, &got, true)
}
