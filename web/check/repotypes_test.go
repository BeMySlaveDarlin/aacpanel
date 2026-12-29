package check

import (
	"slices"
	"strings"
	"testing"
)

type repoTypesShot struct {
	Wide              bool                `json:"wide"`
	MdModes           []string            `json:"mdModes"`
	MdRendered        bool                `json:"mdRendered"`
	SvgModes          []string            `json:"svgModes"`
	SvgRendered       bool                `json:"svgRendered"`
	HtmlModes         []string            `json:"htmlModes"`
	HtmlSrc           string              `json:"htmlSrc"`
	CsvModes          []string            `json:"csvModes"`
	CsvRows           int                 `json:"csvRows"`
	CsvCap            string              `json:"csvCap"`
	PngModes          []string            `json:"pngModes"`
	Mp4Modes          []string            `json:"mp4Modes"`
	Mp3Modes          []string            `json:"mp3Modes"`
	PdfModes          []string            `json:"pdfModes"`
	PdfKind           bool                `json:"pdfKind"`
	BinText           string              `json:"binText"`
	BinDownload       bool                `json:"binDownload"`
	BinAsk            bool                `json:"binAsk"`
	LogModes          []string            `json:"logModes"`
	LogDefaultEnd     string              `json:"logDefaultEnd"`
	LogTailReq        bool                `json:"logTailReq"`
	LogLastInView     bool                `json:"logLastInView"`
	LogStartText      string              `json:"logStartText"`
	BigLogCopyRefused bool                `json:"bigLogCopyRefused"`
	Asked             []map[string]string `json:"asked"`
}

func TestRepoTypesModesAndBigLogs(t *testing.T) {
	parallel(t)
	for _, shape := range []struct {
		name string
		run  func(*testing.T, string, any)
		wide bool
	}{
		{"desk", runWideFixture, true},
		{"phone", runFixture, false},
	} {
		t.Run(shape.name, func(t *testing.T) {
			var got repoTypesShot
			shape.run(t, "repotypes.html", &got)
			wantDoc := []string{"Preview", "Source", "Changes"}
			wantCsv := []string{"Table", "Source", "Changes"}
			if !slices.Equal(got.MdModes, wantDoc) || !got.MdRendered {
				t.Errorf("md: modes=%v rendered=%v", got.MdModes, got.MdRendered)
			}
			if !slices.Equal(got.SvgModes, wantDoc) || !got.SvgRendered {
				t.Errorf("svg: modes=%v rendered=%v", got.SvgModes, got.SvgRendered)
			}
			if !slices.Equal(got.HtmlModes, wantDoc) || !strings.Contains(got.HtmlSrc, "/api/chat/file/page") {
				t.Errorf("html: modes=%v src=%q", got.HtmlModes, got.HtmlSrc)
			}
			if !slices.Equal(got.CsvModes, wantCsv) || got.CsvRows != 2 || !strings.Contains(got.CsvCap, "405") {
				t.Errorf("csv: modes=%v rows=%d cap=%q", got.CsvModes, got.CsvRows, got.CsvCap)
			}
			if len(got.PngModes) != 0 || len(got.Mp4Modes) != 0 || len(got.Mp3Modes) != 0 || len(got.PdfModes) != 0 || !got.PdfKind {
				t.Errorf("media/pdf: png=%v mp4=%v mp3=%v pdf=%v pdfKind=%v", got.PngModes, got.Mp4Modes, got.Mp3Modes, got.PdfModes, got.PdfKind)
			}
			if !strings.Contains(got.BinText, "app.sqlite") || !strings.Contains(got.BinText, "-rw-r-----") || !got.BinDownload || !got.BinAsk {
				t.Errorf("binary plate: text=%q download=%v ask=%v", got.BinText, got.BinDownload, got.BinAsk)
			}
			if !got.LogLastInView {
				t.Error("a big log opened at its end does not show its last line")
			}
			if !slices.Equal(got.LogModes, []string{"End", "Start"}) || got.LogDefaultEnd != "End" || !got.LogTailReq || !strings.Contains(got.LogStartText, "start line 1") || !got.BigLogCopyRefused {
				t.Errorf("big log: modes=%v default=%q tailReq=%v start=%q copyRefused=%v", got.LogModes, got.LogDefaultEnd, got.LogTailReq, got.LogStartText, got.BigLogCopyRefused)
			}
			if len(got.Asked) < 1 || got.Asked[0]["path"] != "/srv/proj/app.sqlite" {
				t.Errorf("Ask about file sent %v", got.Asked)
			}
		})
	}
}
