package check

import (
	"strings"
	"testing"
)

func TestSessionDetailsBehavior(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Wide                      bool   `json:"wide"`
				OpenedDialog              bool   `json:"openedDialog"`
				RoleCollapsed             bool   `json:"roleCollapsed"`
				RoleExpanded              bool   `json:"roleExpanded"`
				HasTask                   bool   `json:"hasTask"`
				TaskText                  string `json:"taskText"`
				TileHasDash               bool   `json:"tileHasDash"`
				ClaudeStartedTip          string `json:"claudeStartedTip"`
				KidsLabel                 string `json:"kidsLabel"`
				KidNavigated              bool   `json:"kidNavigated"`
				ParentNavigated           bool   `json:"parentNavigated"`
				TaskSheetOpened           bool   `json:"taskSheetOpened"`
				RoleSheetOpened           bool   `json:"roleSheetOpened"`
				BeforeDebounce            int    `json:"beforeDebounce"`
				BatchedTwo                actionCall
				ThreeCycleBackToOriginal  int `json:"threeCycleBackToOriginal"`
				FlushOnClose              actionCall
				BothMarksVisibleMidStream bool   `json:"bothMarksVisibleMidStream"`
				RevertedStatus            string `json:"revertedStatus"`
				EditAfterMarkFlushed      bool   `json:"editAfterMarkFlushed"`
				CancelAfterMarkKeptStatus bool   `json:"cancelAfterMarkKeptStatus"`
				ImeIgnored                bool   `json:"imeIgnored"`
				EscClosedOnlyAdd          bool   `json:"escClosedOnlyAdd"`
				AddSurvivedStream         bool   `json:"addSurvivedStream"`
				AddedAction               actionCall
				AddedVisibleImmediately   bool   `json:"addedVisibleImmediately"`
				EditAfterAddHasStep       bool   `json:"editAfterAddHasStep"`
				EditAfterAddNoClash       bool   `json:"editAfterAddNoClash"`
				ReadWhileEditNoClash      bool   `json:"readWhileEditNoClash"`
				EscClosedEditAddOnly      bool   `json:"escClosedEditAddOnly"`
				DragStoppedPropagation    bool   `json:"dragStoppedPropagation"`
				EditCounter               string `json:"editCounter"`
				DraftNoAction             bool   `json:"draftNoAction"`
				RemovedDropped            bool   `json:"removedDropped"`
				DraftSurvivedClose        bool   `json:"draftSurvivedClose"`
				SaveNoFlash               bool   `json:"saveNoFlash"`
				SaveFromList              bool   `json:"saveFromList"`
				ClashText                 string `json:"clashText"`
				SaveMine                  actionCall
				SaveMineUsedNewFrom       bool     `json:"saveMineUsedNewFrom"`
				ToldText                  string   `json:"toldText"`
				ClosedParent              bool     `json:"closedParent"`
				NativeNotice              string   `json:"nativeNotice"`
				NativeReadOnly            bool     `json:"nativeReadOnly"`
				AgyStartedTip             string   `json:"agyStartedTip"`
				RemoteNotice              string   `json:"remoteNotice"`
				RemoteNoTold              bool     `json:"remoteNoTold"`
				RemoteReadOnly            bool     `json:"remoteReadOnly"`
				RemoteTaskFetches         int      `json:"remoteTaskFetches"`
				OldHostNoNotice           bool     `json:"oldHostNoNotice"`
				BareText                  string   `json:"bareText"`
				IdleSteps                 []string `json:"idleSteps"`
				SkippedSteps              []string `json:"skippedSteps"`
				BareHasDash               bool     `json:"bareHasDash"`
			}
			screen.run(t, "sessiondetails.html", &got)

			if !got.OpenedDialog || !got.RoleCollapsed || !got.RoleExpanded || !got.HasTask || !strings.Contains(got.TaskText, "#2481") {
				t.Fatalf("open/role/task failed: %+v", got)
			}
			if got.TileHasDash || got.BareHasDash {
				t.Errorf("tiles rendered a dash: tile=%v bare=%v", got.TileHasDash, got.BareHasDash)
			}
			if got.ClaudeStartedTip != "Conversation started" || got.AgyStartedTip != "Session started" {
				t.Errorf("Started tips wrong: claude=%q agy=%q", got.ClaudeStartedTip, got.AgyStartedTip)
			}
			if got.KidsLabel != "Opened 1" || !got.KidNavigated || !got.ParentNavigated || !got.TaskSheetOpened || !got.RoleSheetOpened {
				t.Errorf("navigation/sheets failed: kids=%q kidNav=%v parentNav=%v task=%v role=%v",
					got.KidsLabel, got.KidNavigated, got.ParentNavigated, got.TaskSheetOpened, got.RoleSheetOpened)
			}
			if got.BeforeDebounce != 0 || got.BatchedTwo.Kind != "session.checklist" ||
				got.BatchedTwo.Params["op"] != "mark" || got.BatchedTwo.Params["was"] != "pending" || got.BatchedTwo.Params["status"] != "done" {
				t.Errorf("debounce batching failed: before=%d sent=%+v", got.BeforeDebounce, got.BatchedTwo)
			}
			if got.ThreeCycleBackToOriginal != 0 {
				t.Errorf("cycling back to original still sent %d actions", got.ThreeCycleBackToOriginal)
			}
			if got.FlushOnClose.Kind != "session.checklist" || got.FlushOnClose.Params["was"] != "dropped" || got.FlushOnClose.Params["status"] != "done" {
				t.Errorf("flush on close wrong: %+v", got.FlushOnClose)
			}
			if !got.BothMarksVisibleMidStream {
				t.Errorf("two sequential marks did not both stay visible mid-stream")
			}
			if !strings.HasPrefix(got.RevertedStatus, "pending:") {
				t.Errorf("refused mark did not revert: %q", got.RevertedStatus)
			}
			if !got.EditAfterMarkFlushed || !got.CancelAfterMarkKeptStatus {
				t.Errorf("edit after mark failed: flushed=%v kept=%v", got.EditAfterMarkFlushed, got.CancelAfterMarkKeptStatus)
			}
			if !got.ImeIgnored || !got.EscClosedOnlyAdd || !got.AddSurvivedStream || got.AddedAction.Params["op"] != "add" || got.AddedAction.Params["text"] != "New live step" {
				t.Errorf("add field failed: ime=%v esc=%v stream=%v action=%+v", got.ImeIgnored, got.EscClosedOnlyAdd, got.AddSurvivedStream, got.AddedAction)
			}
			if !got.AddedVisibleImmediately || !got.EditAfterAddHasStep || !got.EditAfterAddNoClash || !got.ReadWhileEditNoClash || !got.EscClosedEditAddOnly {
				t.Errorf("optimistic add/read failed: vis=%v hasStep=%v noClash=%v readNoClash=%v escEditAdd=%v",
					got.AddedVisibleImmediately, got.EditAfterAddHasStep, got.EditAfterAddNoClash, got.ReadWhileEditNoClash, got.EscClosedEditAddOnly)
			}
			if !got.DragStoppedPropagation || !strings.Contains(got.EditCounter, "/ 200") || !got.DraftNoAction || !got.RemovedDropped || !got.DraftSurvivedClose {
				t.Errorf("draft editor failed: drag=%v counter=%q noAct=%v rm=%v survive=%v",
					got.DragStoppedPropagation, got.EditCounter, got.DraftNoAction, got.RemovedDropped, got.DraftSurvivedClose)
			}
			if !got.SaveNoFlash || !got.SaveFromList {
				t.Errorf("save flashed old list or did not send from list: noFlash=%v fromList=%v", got.SaveNoFlash, got.SaveFromList)
			}
			if got.ClashText != "The session sent its own list meanwhile" || !got.SaveMineUsedNewFrom || got.SaveMine.Params["op"] != "keep" {
				t.Errorf("clash handling failed: text=%q newFrom=%v action=%+v", got.ClashText, got.SaveMineUsedNewFrom, got.SaveMine)
			}
			if !strings.Contains(got.ToldText, "You changed it") || !got.ClosedParent {
				t.Errorf("told/closedParent failed: told=%q closed=%v", got.ToldText, got.ClosedParent)
			}
			if !got.NativeReadOnly || got.NativeNotice != "Gemini keeps this list itself" {
				t.Errorf("native list not read-only: %v %q", got.NativeReadOnly, got.NativeNotice)
			}
			if !got.RemoteReadOnly || !got.RemoteNoTold || got.RemoteNotice != "Read only: open Selene to change it" || got.RemoteTaskFetches != 0 {
				t.Errorf("remote list failed: ro=%v noTold=%v notice=%q taskFetches=%d", got.RemoteReadOnly, got.RemoteNoTold, got.RemoteNotice, got.RemoteTaskFetches)
			}
			if !got.OldHostNoNotice {
				t.Errorf("old host without action should stay read-only with no notice")
			}
			if steps := strings.Join(got.IdleSteps, "|"); steps != "6 done · 1 dropped|step 8|step 9" {
				t.Errorf("with no step at work the card shows %q: the steps still to do are meant to stay in sight", steps)
			}
			if steps := strings.Join(got.SkippedSteps, "|"); steps != "4 done|step 5|step 6|step 8" {
				t.Errorf("with a step skipped before the one at work the card shows %q: a pending step is no done one", steps)
			}
			for _, want := range []string{"No role", "Stands on its own", "Nothing named", "No checklist"} {
				if !strings.Contains(got.BareText, want) {
					t.Errorf("bare card missing %q: %s", want, got.BareText)
				}
			}
		})
	}
}

type actionCall struct {
	Kind   string         `json:"kind"`
	Target string         `json:"target"`
	Params map[string]any `json:"params"`
}
