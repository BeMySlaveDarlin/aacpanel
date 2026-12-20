package check

import (
	"math"
	"strings"
	"testing"
)

type pluginIconShot struct {
	HasSvg      bool    `json:"hasSvg"`
	HasMask     bool    `json:"hasMask"`
	HasImg      bool    `json:"hasImg"`
	DataIconUrl string  `json:"dataIconUrl"`
	MaskImage   string  `json:"maskImage"`
	MaskBg      string  `json:"maskBg"`
	ParentColor string  `json:"parentColor"`
	MaskW       float64 `json:"maskW"`
	MaskH       float64 `json:"maskH"`
	SvgW        float64 `json:"svgW"`
	SvgH        float64 `json:"svgH"`
}

type pluginTimeShot struct {
	Text  string `json:"text"`
	Title string `json:"title"`
}

type pluginIconsTimeShot struct {
	Error    string `json:"error"`
	Expected struct {
		ISO3d string `json:"iso3d"`
		ISO4d string `json:"iso4d"`
		ISO5d string `json:"iso5d"`
		ISO6d string `json:"iso6d"`
		ISO7d string `json:"iso7d"`
		ISO2h string `json:"iso2h"`
	} `json:"expected"`
	Strip struct {
		GitlabBrand  *pluginIconShot `json:"gitlabBrand"`
		GitlabMr     *pluginIconShot `json:"gitlabMr"`
		GitlabCi     *pluginIconShot `json:"gitlabCi"`
		AcmeBrand    *pluginIconShot `json:"acmeBrand"`
		AcmeTicket   *pluginIconShot `json:"acmeTicket"`
		PlainBrand   *pluginIconShot `json:"plainBrand"`
		PlainMystery *pluginIconShot `json:"plainMystery"`
	} `json:"strip"`
	ContourList struct {
		GitlabBrand *pluginIconShot `json:"gitlabBrand"`
		AcmeBrand   *pluginIconShot `json:"acmeBrand"`
		PlainBrand  *pluginIconShot `json:"plainBrand"`
	} `json:"contourList"`
	AcmeHead   *pluginIconShot `json:"acmeHead"`
	GitlabHead *pluginIconShot `json:"gitlabHead"`
	ListTimes  struct {
		ISO          *pluginTimeShot `json:"iso"`
		Preformatted *pluginTimeShot `json:"preformatted"`
	} `json:"listTimes"`
	CardTimes struct {
		Root  *pluginTimeShot `json:"root"`
		Reply *pluginTimeShot `json:"reply"`
	} `json:"cardTimes"`
	BoardTime  *pluginTimeShot `json:"boardTime"`
	TilesTime  *pluginTimeShot `json:"tilesTime"`
	ToggleTime *pluginTimeShot `json:"toggleTime"`
}

func assertBuiltInIcon(t *testing.T, label string, got *pluginIconShot) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: icon element missing", label)
	}
	if !got.HasSvg || got.HasMask || got.HasImg {
		t.Errorf("%s: want built-in <svg> without mask or <img>, got %+v", label, got)
	}
}

func assertMaskedIcon(t *testing.T, label, wantURL string, got *pluginIconShot, refSvg *pluginIconShot) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: icon element missing", label)
	}
	if !got.HasMask || got.HasSvg || got.HasImg {
		t.Errorf("%s: want masked <span> without <svg> or <img>, got %+v", label, got)
	}
	if got.DataIconUrl != wantURL {
		t.Errorf("%s: data-icon-url = %q, want %q", label, got.DataIconUrl, wantURL)
	}
	if !strings.Contains(got.MaskImage, wantURL) {
		t.Errorf("%s: computed mask-image %q does not reference %q", label, got.MaskImage, wantURL)
	}
	if got.MaskBg == "" || got.MaskBg != got.ParentColor {
		t.Errorf("%s: mask background-color %q does not match parent currentColor %q", label, got.MaskBg, got.ParentColor)
	}
	if got.MaskW <= 0 || got.MaskH <= 0 {
		t.Errorf("%s: mask rendered with zero size %.2fx%.2f", label, got.MaskW, got.MaskH)
	}
	if refSvg != nil && (math.Abs(got.MaskW-refSvg.SvgW) > 1 || math.Abs(got.MaskH-refSvg.SvgH) > 1) {
		t.Errorf("%s: mask size %.2fx%.2f does not match sibling svg size %.2fx%.2f", label, got.MaskW, got.MaskH, refSvg.SvgW, refSvg.SvgH)
	}
}

func assertPluginTime(t *testing.T, label, wantText, wantTitle string, got *pluginTimeShot) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: time element missing", label)
	}
	if got.Text != wantText || got.Title != wantTitle {
		t.Errorf("%s: got {text:%q title:%q}, want {text:%q title:%q}", label, got.Text, got.Title, wantText, wantTitle)
	}
}

func checkPluginIconsAndTimestamps(t *testing.T, got *pluginIconsTimeShot) {
	t.Helper()
	if got.Error != "" {
		t.Fatal(got.Error)
	}

	assertBuiltInIcon(t, "strip gitlab brand", got.Strip.GitlabBrand)
	assertBuiltInIcon(t, "strip gitlab ci segment", got.Strip.GitlabCi)
	assertMaskedIcon(t, "strip gitlab mr segment", "/api/plugins/icons/gitlab/mr?version=7", got.Strip.GitlabMr, got.Strip.GitlabCi)

	assertMaskedIcon(t, "strip acme brand", "/api/plugins/icons/acme_custom?version=3", got.Strip.AcmeBrand, got.Strip.GitlabBrand)
	assertMaskedIcon(t, "strip acme ticket segment", "/api/plugins/icons/acme_custom/ticket?version=3", got.Strip.AcmeTicket, got.Strip.GitlabCi)

	assertBuiltInIcon(t, "strip plain brand fallback", got.Strip.PlainBrand)
	assertBuiltInIcon(t, "strip plain mystery segment fallback", got.Strip.PlainMystery)

	assertBuiltInIcon(t, "contour list gitlab brand", got.ContourList.GitlabBrand)
	assertMaskedIcon(t, "contour list acme brand", "/api/plugins/icons/acme_custom?version=3", got.ContourList.AcmeBrand, got.ContourList.GitlabBrand)
	assertBuiltInIcon(t, "contour list plain brand fallback", got.ContourList.PlainBrand)

	assertMaskedIcon(t, "plugin page acme header", "/api/plugins/icons/acme_custom?version=3", got.AcmeHead, nil)
	assertBuiltInIcon(t, "plugin page gitlab header", got.GitlabHead)

	assertPluginTime(t, "list ISO updatedAt", "3 d ago", got.Expected.ISO3d, got.ListTimes.ISO)
	assertPluginTime(t, "list preformatted updatedAt", "12m", "", got.ListTimes.Preformatted)

	assertPluginTime(t, "card root thread at", "5 d ago", got.Expected.ISO5d, got.CardTimes.Root)
	assertPluginTime(t, "card reply at", "2 h ago", got.Expected.ISO2h, got.CardTimes.Reply)

	assertPluginTime(t, "board updatedAt", "4 d ago", got.Expected.ISO4d, got.BoardTime)
	assertPluginTime(t, "tiles updatedAt", "6 d ago", got.Expected.ISO6d, got.TilesTime)
	assertPluginTime(t, "toggle updatedAt", "7 d ago", got.Expected.ISO7d, got.ToggleTime)
}

func TestPluginIconsAndTimestampsPhone(t *testing.T) {
	var got pluginIconsTimeShot
	runFixture(t, "plugins_icons_time.html", &got)
	checkPluginIconsAndTimestamps(t, &got)
}

func TestPluginIconsAndTimestampsDesktop(t *testing.T) {
	var got pluginIconsTimeShot
	runWideFixture(t, "plugins_icons_time.html", &got)
	checkPluginIconsAndTimestamps(t, &got)
}
