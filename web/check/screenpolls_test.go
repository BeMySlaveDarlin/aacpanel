package check

import (
	"strings"
	"testing"
)

func TestTreeStreamAndLazyDesktopShell(t *testing.T) {
	parallel(t)
	t.Run("phone", func(t *testing.T) {
		var got struct {
			StartTrees    int    `json:"startTrees"`
			StartHosts    int    `json:"startHosts"`
			LiveTrees     int    `json:"liveTrees"`
			LiveHosts     int    `json:"liveHosts"`
			SilentTrees   int    `json:"silentTrees"`
			SilentTrouble string `json:"silentTrouble"`
			SilentChip    struct {
				Text string `json:"text"`
				Tone string `json:"tone"`
				Dot  string `json:"dot"`
			} `json:"silentChip"`
			ReplayTrees   int    `json:"replayTrees"`
			ReplayTrouble string `json:"replayTrouble"`
			StaleTrees    int    `json:"staleTrees"`
			StaleChip     struct {
				Text string `json:"text"`
				Tone string `json:"tone"`
			} `json:"staleChip"`
			OfflineTrees int `json:"offlineTrees"`
			OfflineChip  struct {
				Text string `json:"text"`
				Tone string `json:"tone"`
			} `json:"offlineChip"`
			VisTrees  int    `json:"visTrees"`
			VisHosts  int    `json:"visHosts"`
			AuthTrees int    `json:"authTrees"`
			LoginUrl  string `json:"loginUrl"`
		}
		runFixture(t, "treestream.html", &got)
		if got.StartTrees != 1 || got.StartHosts != 1 {
			t.Errorf("initial mount asked tree=%d host=%d, want 1 and 1", got.StartTrees, got.StartHosts)
		}
		if got.LiveTrees != 0 || got.LiveHosts != 3 {
			t.Errorf("live SSE poll asked tree=%d host=%d, want 0 and 3", got.LiveTrees, got.LiveHosts)
		}
		if got.SilentTrees != 1 || got.SilentTrouble != "docker is unavailable" || strings.Contains(got.SilentChip.Text, "No connection") || got.SilentChip.Dot != "on" {
			t.Errorf("silent OPEN stream = trees:%d trouble:%q chip:%+v", got.SilentTrees, got.SilentTrouble, got.SilentChip)
		}
		if got.ReplayTrees != 1 || got.ReplayTrouble != "docker is unavailable" {
			t.Errorf("a replayed frame passed for a fresh one: polls:%d trouble:%q", got.ReplayTrees, got.ReplayTrouble)
		}
		if got.StaleTrees != 0 || !strings.HasPrefix(got.StaleChip.Text, "Snapshot") || got.StaleChip.Tone != "warn" {
			t.Errorf("stale host with live stream = trees:%d chip:%+v", got.StaleTrees, got.StaleChip)
		}
		if got.OfflineTrees != 0 || !strings.HasPrefix(got.OfflineChip.Text, "No connection") || got.OfflineChip.Tone != "warn" {
			t.Errorf("offline host with live stream = trees:%d chip:%+v", got.OfflineTrees, got.OfflineChip)
		}
		if got.VisTrees != 1 || got.VisHosts != 1 {
			t.Errorf("visibility return asked tree=%d host=%d, want 1 and 1", got.VisTrees, got.VisHosts)
		}
		if got.AuthTrees != 0 || !strings.HasPrefix(got.LoginUrl, "/login?next=") {
			t.Errorf("host 401 with live stream = trees:%d loginUrl:%q", got.AuthTrees, got.LoginUrl)
		}
	})
	t.Run("desktop", func(t *testing.T) {
		var got struct {
			InitProbes      int    `json:"initProbes"`
			InitTop         int    `json:"initTop"`
			InitProfiles    int    `json:"initProfiles"`
			LiveTrees       int    `json:"liveTrees"`
			SilentTrees     int    `json:"silentTrees"`
			SilentTip       string `json:"silentTip"`
			MachineProbes   int    `json:"machineProbes"`
			MachineTop      int    `json:"machineTop"`
			ArchiveProfiles int    `json:"archiveProfiles"`
		}
		runWideFixture(t, "treestream.html", &got)
		if got.InitProbes != 0 || got.InitTop != 0 || got.InitProfiles != 0 {
			t.Errorf("desktop sessions mount eagerly asked probes=%d top=%d profiles=%d", got.InitProbes, got.InitTop, got.InitProfiles)
		}
		if got.LiveTrees != 0 || got.SilentTrees != 1 || !strings.Contains(got.SilentTip, "docker is silent: docker is unavailable") {
			t.Errorf("desktop tree stream fallback = live:%d silent:%d tip:%q", got.LiveTrees, got.SilentTrees, got.SilentTip)
		}
		if got.MachineProbes != 1 || got.MachineTop != 2 || got.ArchiveProfiles != 1 {
			t.Errorf("desktop lazy loads = probes:%d top:%d profiles:%d, want 1, 2, 1", got.MachineProbes, got.MachineTop, got.ArchiveProfiles)
		}
	})
}

func TestScreenPollsDeduplication(t *testing.T) {
	var got struct {
		ChatRepo struct {
			InitActs                 int    `json:"initActs"`
			AfterOpenSnapshotActs    int    `json:"afterOpenSnapshotActs"`
			AfterClosedSnapshotsActs int    `json:"afterClosedSnapshotsActs"`
			BeforeChainTickActs      int    `json:"beforeChainTickActs"`
			AfterChainTickActs       int    `json:"afterChainTickActs"`
			InitChanges              int    `json:"initChanges"`
			InitTree                 int    `json:"initTree"`
			BadgeText                string `json:"badgeText"`
			OpenTree                 int    `json:"openTree"`
			OpenChanges              int    `json:"openChanges"`
			CloseTree                int    `json:"closeTree"`
			CloseChanges             int    `json:"closeChanges"`
		} `json:"chatRepo"`
		Plugins struct {
			ConcurrentMountInstances int    `json:"concurrentMountInstances"`
			TimersAfterMount         int    `json:"timersAfterMount"`
			SameVisInstances         int    `json:"sameVisInstances"`
			ForcedDelta              int    `json:"forcedDelta"`
			PassiveDeltaOnSameReload int    `json:"passiveDeltaOnSameReload"`
			TimersAddedOnSameReload  int    `json:"timersAddedOnSameReload"`
			AfterInitialPrefetch     int    `json:"afterInitialPrefetch"`
			DuringStalePrefetchRuns  int    `json:"duringStalePrefetchRuns"`
			SawRefreshing            bool   `json:"sawRefreshing"`
			ImmediateTitle           string `json:"immediateTitle"`
			AfterStalePrefetchTitle  string `json:"afterStalePrefetchTitle"`
			ManualAddedRuns          int    `json:"manualAddedRuns"`
			AfterManualTitle         string `json:"afterManualTitle"`
			AfterApplyTitle          string `json:"afterApplyTitle"`
		} `json:"plugins"`
	}
	runFixture(t, "screenpolls.html", &got)

	cr := got.ChatRepo
	if cr.InitActs != 1 || cr.AfterOpenSnapshotActs != 2 || cr.AfterClosedSnapshotsActs != 3 {
		t.Errorf("acts reads = mount:%d open snapshot:%d closed snapshots:%d, want 1, 2, 3", cr.InitActs, cr.AfterOpenSnapshotActs, cr.AfterClosedSnapshotsActs)
	}
	if cr.AfterChainTickActs <= cr.BeforeChainTickActs {
		t.Errorf("a running chain is not polled: %+v", cr)
	}
	if cr.InitChanges != 1 || cr.InitTree != 0 || !strings.Contains(cr.BadgeText, "2") {
		t.Errorf("closed Files initial load = changes:%d tree:%d badge:%q", cr.InitChanges, cr.InitTree, cr.BadgeText)
	}
	if cr.OpenTree != 1 || cr.CloseTree != 1 || cr.CloseChanges != 0 {
		t.Errorf("Files open/close requests = openTree:%d closeTree:%d closeChanges:%d", cr.OpenTree, cr.CloseTree, cr.CloseChanges)
	}

	pl := got.Plugins
	if pl.ConcurrentMountInstances != 1 || pl.SameVisInstances != 2 || pl.ForcedDelta != 2 {
		t.Errorf("contour instance dedup/force mismatch: mount=%d vis=%d forcedDelta=%d", pl.ConcurrentMountInstances, pl.SameVisInstances, pl.ForcedDelta)
	}
	if pl.PassiveDeltaOnSameReload != 0 || pl.TimersAfterMount == 0 || pl.TimersAddedOnSameReload == 0 {
		t.Errorf("unchanged reload bump/timer mismatch: %+v", pl)
	}
	if pl.AfterInitialPrefetch != 1 || pl.DuringStalePrefetchRuns != 2 || !pl.SawRefreshing ||
		pl.ImmediateTitle != "Run 1" || pl.AfterStalePrefetchTitle != "Run 2" {
		t.Errorf("stale view prefetch dedup mismatch: %+v", pl)
	}
	if pl.ManualAddedRuns != 1 || pl.AfterManualTitle != "Run 3" || pl.AfterApplyTitle != "Filtered Run" {
		t.Errorf("view refresh/apply superseding mismatch: %+v", pl)
	}
}
