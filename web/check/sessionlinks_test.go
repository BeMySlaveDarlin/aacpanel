package check

import (
	"slices"
	"strings"
	"testing"
)

func TestSessionAndTaskLinksInConversation(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{
		{"phone", runFixture},
		{"desktop", runWideFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got struct {
				Error              string `json:"error"`
				Wide               bool   `json:"wide"`
				LiveIsLink         bool   `json:"liveIsLink"`
				LiveAccent         bool   `json:"liveAccent"`
				SameBox            bool   `json:"sameBox"`
				CollisionIsLive    bool   `json:"collisionIsLive"`
				ProjectMatchesLive bool   `json:"projectMatchesLive"`
				ClosedIsLink       bool   `json:"closedIsLink"`
				ClosedDimmed       bool   `json:"closedDimmed"`
				ClosedTitle        string `json:"closedTitle"`
				SelfCopyable       bool   `json:"selfCopyable"`
				AncientCopyable    bool   `json:"ancientCopyable"`
				LongerCopyable     bool   `json:"longerCopyable"`
				PathKept           bool   `json:"pathKept"`
				RemotePrefixedLink bool   `json:"remotePrefixedLink"`
				RemoteBareCopyable bool   `json:"remoteBareCopyable"`
				BareWordPlain      bool   `json:"bareWordPlain"`
				TaskLinks          []struct {
					Text   string `json:"text"`
					Closed bool   `json:"closed"`
				} `json:"taskLinks"`
				TaskBracketOutside        bool     `json:"taskBracketOutside"`
				HeadingNotLinked          bool     `json:"headingNotLinked"`
				CodeBlockNotLinked        bool     `json:"codeBlockNotLinked"`
				A11yOK                    bool     `json:"a11yOK"`
				LetterLinks               []string `json:"letterLinks"`
				CallNodeLink              string   `json:"callNodeLink"`
				CallViewOpenText          string   `json:"callViewOpenText"`
				ClosedCallBtnOK           bool     `json:"closedCallBtnOK"`
				DeskPlainEntryButtonOK    bool     `json:"deskPlainEntryButtonOK"`
				DeskSplitEntryDivOK       bool     `json:"deskSplitEntryDivOK"`
				DeskSplitHeightOK         bool     `json:"deskSplitHeightOK"`
				DeskHeadBtnA11yOK         bool     `json:"deskHeadBtnA11yOK"`
				DeskCallLinksOK           bool     `json:"deskCallLinksOK"`
				DeskClickBesideOpensCalls bool     `json:"deskClickBesideOpensCalls"`
				DeskClickLinkOpensSession bool     `json:"deskClickLinkOpensSession"`
				ClosedParentLink          string   `json:"closedParentLink"`
				RemoteConvOpened          *struct {
					Name string `json:"name"`
					Live bool   `json:"live"`
				} `json:"remoteConvOpened"`
				ContextStable            bool     `json:"contextStable"`
				RowRendersDelta          int      `json:"rowRendersDelta"`
				AttachedBefore           bool     `json:"attachedBefore"`
				PhoneCloseBackOK         bool     `json:"phoneCloseBackOK"`
				NoLeakToOther            bool     `json:"noLeakToOther"`
				TaskSheetOpened          bool     `json:"taskSheetOpened"`
				TaskPersonLinks          int      `json:"taskPersonLinks"`
				MenuItems                []string `json:"menuItems"`
				MenuCopied               []string `json:"menuCopied"`
				ClosedFetchedById        bool     `json:"closedFetchedById"`
				ClosedHasResume          bool     `json:"closedHasResume"`
				BackReturnedLead         bool     `json:"backReturnedLead"`
				BackScrollKept           bool     `json:"backScrollKept"`
				BackAttachmentKept       bool     `json:"backAttachmentKept"`
				BackDraftKept            bool     `json:"backDraftKept"`
				PingPongFirstBackLead    bool     `json:"pingPongFirstBackLead"`
				PingPongSecondBackExits  bool     `json:"pingPongSecondBackExits"`
				ChainTrimMidOK           bool     `json:"chainTrimMidOK"`
				AsyncFileNoLeakToB       bool     `json:"asyncFileNoLeakToB"`
				AsyncFileLandedInA       bool     `json:"asyncFileLandedInA"`
				CapEvictedOldest         bool     `json:"capEvictedOldest"`
				CapKeptRecent            bool     `json:"capKeptRecent"`
				CapKeptCurrent           bool     `json:"capKeptCurrent"`
				CapCurrentNeverEvicted   bool     `json:"capCurrentNeverEvicted"`
				CapEvictedForBigCurrent  bool     `json:"capEvictedForBigCurrent"`
				RestartKeepsAttachments  bool     `json:"restartKeepsAttachments"`
				ColdStartNoArchiveFetch  bool     `json:"coldStartNoArchiveFetch"`
				ColdStartNoResume        bool     `json:"coldStartNoResume"`
				LiveInSnapNoResume       bool     `json:"liveInSnapNoResume"`
				CommaTasksOK             bool     `json:"commaTasksOK"`
				UsageHidesSessionLinks   bool     `json:"usageHidesSessionLinks"`
				JournalLink              bool     `json:"journalLink"`
				BriefLink                bool     `json:"briefLink"`
				BriefClosedKnownOK       bool     `json:"briefClosedKnownOK"`
				BriefClosedUnknownTailOK bool     `json:"briefClosedUnknownTailOK"`
				HeavyLink                bool     `json:"heavyLink"`
			}
			tc.run(t, "sessionlinks.html", &got)
			if got.Error != "" {
				t.Fatalf("fixture error: %s", got.Error)
			}
			if !got.LiveIsLink || !got.LiveAccent || !got.SameBox {
				t.Errorf("live link failed: link=%v accent=%v sameBox=%v", got.LiveIsLink, got.LiveAccent, got.SameBox)
			}
			if !got.CollisionIsLive || !got.ProjectMatchesLive {
				t.Errorf("collision/project failed: collision=%v project=%v", got.CollisionIsLive, got.ProjectMatchesLive)
			}
			if !got.ClosedIsLink || !got.ClosedDimmed || !strings.Contains(got.ClosedTitle, "closed") {
				t.Errorf("closed link failed: link=%v dimmed=%v title=%q", got.ClosedIsLink, got.ClosedDimmed, got.ClosedTitle)
			}
			if !got.SelfCopyable || !got.AncientCopyable || !got.LongerCopyable || !got.PathKept {
				t.Errorf("negative inline checks failed: self=%v ancient=%v longer=%v path=%v",
					got.SelfCopyable, got.AncientCopyable, got.LongerCopyable, got.PathKept)
			}
			if !got.RemotePrefixedLink || !got.RemoteBareCopyable || !got.BareWordPlain {
				t.Errorf("remote/bare checks failed: prefixed=%v bareRemote=%v bareWord=%v",
					got.RemotePrefixedLink, got.RemoteBareCopyable, got.BareWordPlain)
			}
			if len(got.TaskLinks) != 2 || got.TaskLinks[0].Text != "#1224" || got.TaskLinks[0].Closed ||
				got.TaskLinks[1].Text != "#1220" || !got.TaskLinks[1].Closed {
				t.Errorf("unexpected task links: %+v", got.TaskLinks)
			}
			if !got.TaskBracketOutside || !got.HeadingNotLinked || !got.CodeBlockNotLinked || !got.A11yOK {
				t.Errorf("task bracket/heading/codeblock/a11y failed: bracket=%v heading=%v code=%v a11y=%v",
					got.TaskBracketOutside, got.HeadingNotLinked, got.CodeBlockNotLinked, got.A11yOK)
			}
			if len(got.LetterLinks) < 2 {
				t.Errorf("expected letter and child question session links, got %v", got.LetterLinks)
			}
			if got.CallNodeLink != "gem-1222" || !strings.Contains(got.CallViewOpenText, "Open gem-1222") || !got.ClosedCallBtnOK {
				t.Errorf("session call links failed: node=%q view=%q closedBtn=%v", got.CallNodeLink, got.CallViewOpenText, got.ClosedCallBtnOK)
			}
			if !got.DeskPlainEntryButtonOK || !got.DeskSplitEntryDivOK || !got.DeskSplitHeightOK || !got.DeskHeadBtnA11yOK || !got.DeskCallLinksOK || !got.DeskClickBesideOpensCalls || !got.DeskClickLinkOpensSession {
				t.Errorf("desktop timeline session links failed: plainBtn=%v splitDiv=%v height=%v headA11y=%v callLinks=%v besideCalls=%v linkOpens=%v",
					got.DeskPlainEntryButtonOK, got.DeskSplitEntryDivOK, got.DeskSplitHeightOK, got.DeskHeadBtnA11yOK, got.DeskCallLinksOK, got.DeskClickBesideOpensCalls, got.DeskClickLinkOpensSession)
			}
			if !strings.Contains(got.ClosedParentLink, "old-parent") {
				t.Errorf("closed parent in SessionCard was not clickable: %q", got.ClosedParentLink)
			}
			if got.RemoteConvOpened == nil || got.RemoteConvOpened.Name != "3~node-worker" || !got.RemoteConvOpened.Live {
				t.Errorf("remote conversation did not resolve bare name to prefixed target: %+v", got.RemoteConvOpened)
			}
			if !got.ContextStable || got.RowRendersDelta != 0 {
				t.Errorf("volatile snapshot re-rendered rows: stable=%v delta=%d", got.ContextStable, got.RowRendersDelta)
			}
			if !slices.Equal(got.MenuItems, []string{"Open", "Copy name"}) || !slices.Equal(got.MenuCopied, []string{"gem-1222"}) {
				t.Errorf("session ref menu mismatch: items=%v copied=%v", got.MenuItems, got.MenuCopied)
			}
			if !got.TaskSheetOpened || got.TaskPersonLinks < 2 {
				t.Errorf("TaskSheet failed: opened=%v links=%d", got.TaskSheetOpened, got.TaskPersonLinks)
			}
			if !got.ClosedFetchedById || !got.ClosedHasResume {
				t.Errorf("closed session did not load archive row with Resume: fetched=%v resume=%v", got.ClosedFetchedById, got.ClosedHasResume)
			}
			if !got.AttachedBefore || !got.NoLeakToOther || !got.PhoneCloseBackOK || !got.BackReturnedLead || !got.BackScrollKept || !got.BackAttachmentKept || !got.BackDraftKept {
				t.Errorf("back navigation failed: attachedBefore=%v noLeak=%v closeBack=%v lead=%v scroll=%v attachment=%v draft=%v",
					got.AttachedBefore, got.NoLeakToOther, got.PhoneCloseBackOK, got.BackReturnedLead, got.BackScrollKept, got.BackAttachmentKept, got.BackDraftKept)
			}
			if !got.PingPongFirstBackLead || !got.PingPongSecondBackExits || !got.ChainTrimMidOK {
				t.Errorf("ping-pong back chain failed: firstLead=%v secondExit=%v midTrim=%v",
					got.PingPongFirstBackLead, got.PingPongSecondBackExits, got.ChainTrimMidOK)
			}
			if !got.AsyncFileNoLeakToB || !got.AsyncFileLandedInA {
				t.Errorf("async draft file key binding failed: noLeak=%v landedInA=%v",
					got.AsyncFileNoLeakToB, got.AsyncFileLandedInA)
			}
			if !got.CapEvictedOldest || !got.CapKeptRecent || !got.CapKeptCurrent || !got.CapCurrentNeverEvicted || !got.CapEvictedForBigCurrent {
				t.Errorf("draft files 64MB cap failed: evictOld=%v keepRecent=%v keepCur=%v curSurvives=%v evictForBig=%v",
					got.CapEvictedOldest, got.CapKeptRecent, got.CapKeptCurrent, got.CapCurrentNeverEvicted, got.CapEvictedForBigCurrent)
			}
			if !got.RestartKeepsAttachments {
				t.Error("attachments were dropped when live.sessionId changed without switching conversation")
			}
			if !got.ColdStartNoArchiveFetch || !got.ColdStartNoResume || !got.LiveInSnapNoResume {
				t.Errorf("cold-start Resume guard failed: noFetch=%v noResume=%v liveInSnap=%v",
					got.ColdStartNoArchiveFetch, got.ColdStartNoResume, got.LiveInSnapNoResume)
			}
			if !got.CommaTasksOK {
				t.Error("comma-separated task numbers were not both linked")
			}
			if !got.UsageHidesSessionLinks {
				t.Error("Chat without onOpenChat still rendered session links")
			}
			if !got.JournalLink || !got.BriefLink || !got.BriefClosedKnownOK || !got.BriefClosedUnknownTailOK || !got.HeavyLink {
				t.Errorf("explicit views missing session links: journal=%v brief=%v briefKnown=%v briefTail=%v heavy=%v",
					got.JournalLink, got.BriefLink, got.BriefClosedKnownOK, got.BriefClosedUnknownTailOK, got.HeavyLink)
			}
		})
	}
}
