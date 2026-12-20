package check

import (
	"slices"
	"strings"
	"testing"
)

func TestSessionMessageSheetOnPhoneAndDesktop(t *testing.T) {
	parallel(t)
	for _, wide := range []bool{false, true} {
		name := "phone"
		if wide {
			name = "desktop"
		}
		t.Run(name, func(t *testing.T) {
			var got struct {
				Labels, Inherited, Sent                                    []string
				First, Restart, Cleared, Restored, FirstKept, ReadError    string
				SameOff, LongOff, AstralOff, ErrorOff, Confirmation        bool
				Quick, QuickSaved                                          string
				TooManyQuickOff, LongQuickOff, FullQuickOff, BlankQuickOff bool
			}
			if wide {
				runWideFixture(t, "sessionintent.html", &got)
			} else {
				runFixture(t, "sessionintent.html", &got)
			}
			at := slices.Index(got.Labels, "Session messages…")
			if at < 1 || got.Labels[at-1] != "Role…" {
				t.Errorf("the messages do not stand beside Role: %v", got.Labels)
			}
			if got.First != "" || got.Restart != "Continue" || !got.SameOff {
				t.Errorf("the sheet did not open with its overrides: %+v", got)
			}
			if strings.Join(got.Inherited, "|") != "From contour: Read the queue|From project: Summary|From contour: AskUserQuestion Go on Status" {
				t.Errorf("the sheet lost the inherited values or sources: %v", got.Inherited)
			}
			if !got.LongOff || got.AstralOff || !got.ErrorOff || got.ReadError != "The messages could not be read" {
				t.Errorf("the sheet did not guard the length or failed read: %+v", got)
			}
			if got.Cleared != "" || got.Restored != "From project: Summary" || got.FirstKept != "Start with the plan" {
				t.Errorf("clearing the restart message lost inheritance or the first message: %+v", got)
			}
			if got.Quick != "" || got.QuickSaved != "Go on\nStatus" || !got.TooManyQuickOff || !got.LongQuickOff || got.FullQuickOff || !got.BlankQuickOff {
				t.Errorf("the quick phrases lost their limits, normalization or inheritance: %+v", got)
			}
			want := []string{
				`session.intent:shop:{"intent":"Start with the plan"}`,
				`session.intent:shop:{"restartIntent":""}`,
				`session.intent:shop:{"quick":"Go on\nStatus"}`,
				`session.intent:shop:{"quick":""}`,
			}
			if !slices.Equal(got.Sent, want) || got.Confirmation {
				t.Errorf("sent %v, confirmation %v; want %v", got.Sent, got.Confirmation, want)
			}
		})
	}
}

func TestCodexRoleAndMessageSheetsOnPhoneAndDesktop(t *testing.T) {
	parallel(t)
	for _, wide := range []bool{false, true} {
		name := "phone"
		if wide {
			name = "desktop"
		}
		t.Run(name, func(t *testing.T) {
			var got struct {
				Codex struct {
					Labels, Sent []string
					Role         string
					Unavailable  bool
				}
			}
			if wide {
				runWideFixture(t, "sessionintent.html", &got)
			} else {
				runFixture(t, "sessionintent.html", &got)
			}
			at := slices.Index(got.Codex.Labels, "Session messages…")
			if at < 1 || got.Codex.Labels[at-1] != "Role…" {
				t.Fatalf("the thread's identity entries: %v", got.Codex.Labels)
			}
			want := []string{
				`session.intent:codex-0000abcd:{"restartIntent":"After the split"}`,
				`session.role:codex-0000abcd:{"role":"the schema review"}`,
			}
			if got.Codex.Role != "the db split" || !got.Codex.Unavailable || !slices.Equal(got.Codex.Sent, want) {
				t.Fatalf("the thread's sheets: %+v", got.Codex)
			}
		})
	}
}
