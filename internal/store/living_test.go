package store

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestLivingConversationsOfUsesLatestOwnershipOnThisHostPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	otherHost, err := s.HostID(t.Context(), t.Name()+"-other")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, census := range []struct {
		host int
		boot string
		at   time.Time
		rows []LivingSession
	}{
		{host, "old", at, []LivingSession{
			{Conversation: "removed-worktree", ProjectID: 42},
			{Conversation: "moved", ProjectID: 42},
			{Conversation: "unplaced", ProjectID: 42},
		}},
		{host, "new", at.Add(time.Second), []LivingSession{
			{Conversation: "moved", ProjectID: 43}, {Conversation: "unplaced"},
		}},
		{otherHost, "foreign", at.Add(2 * time.Second), []LivingSession{
			{Conversation: "removed-worktree", ProjectID: 43},
			{Conversation: "foreign", ProjectID: 42},
		}},
	} {
		if err := s.KeepLiving(t.Context(), census.host, census.boot, census.at, census.rows); err != nil {
			t.Fatal(err)
		}
	}
	for project, want := range map[int][]string{42: {"removed-worktree"}, 43: {"moved"}, 44: nil} {
		got, err := s.LivingConversationsOf(t.Context(), host, project)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("conversations of project %d = %v, want %v", project, got, want)
		}
	}
}

func TestLivingCensusAndBootClaimPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	live := []LivingSession{
		{Conversation: "closed", Session: "old", CWD: "/srv/lab", Agent: "claude"},
		{Conversation: "root", Session: "lead", ProjectID: 42, Project: "lab", Contour: "work", ConfigDir: "/srv/account", CWD: "/srv/lab", Agent: "claude", Transport: "stream", Pause: json.RawMessage(`{"name":"pause","next":"2099-01-01T00:00:00Z"}`)},
		{Conversation: "child", Session: "kid", Parent: "lead", ParentConversation: "root", CWD: "/srv/lab", Agent: "claude"},
	}
	keep := func(boot string, stamp time.Time, rows []LivingSession) {
		t.Helper()
		if err := s.KeepLiving(t.Context(), host, boot, stamp, rows); err != nil {
			t.Fatal(err)
		}
	}
	keep("old-boot", at, live)
	live[1].Session = "renamed"
	keep("old-boot", at.Add(time.Second), live[1:])
	// An older or repeated file must not put a deliberately closed session back.
	keep("old-boot", at, live)
	keep("new-boot", at.Add(2*time.Second), nil)
	previous, rows, claimed, err := s.ClaimRevival(t.Context(), host, "new-boot")
	if err != nil || !claimed || previous != "old-boot" || len(rows) != 2 {
		t.Fatalf("claim: %q %+v %v %v", previous, rows, claimed, err)
	}
	var root LivingSession
	for _, row := range rows {
		if row.Conversation == "root" {
			root = row
		}
		if row.Conversation == "closed" {
			t.Fatal("a closed conversation was revived")
		}
	}
	if root.Session != "renamed" || root.ProjectID != 42 || root.Project != "lab" || root.Contour != "work" || root.ConfigDir != "/srv/account" || root.Transport != "stream" || string(root.Pause) == "" || root.BootID != "old-boot" || !root.SeenAt.Equal(at.Add(time.Second)) {
		t.Fatalf("the last census lost its launch or pause: %+v", root)
	}
	_, again, claimed, err := s.ClaimRevival(t.Context(), host, "new-boot")
	if err != nil || claimed || len(again) != 0 {
		t.Fatalf("a deployment repeated recovery: %+v %v %v", again, claimed, err)
	}
	kid, err := s.LivingConversation(t.Context(), host, "child")
	if err != nil || kid == nil || kid.Parent != "lead" || kid.ParentConversation != "root" {
		t.Fatalf("manual resume lost its parent: %+v %v", kid, err)
	}
	keep("new-boot", at.Add(3*time.Second), []LivingSession{{Conversation: "root", Session: "renamed", CWD: "/srv/lab", Agent: "claude"}})
	if err := s.FinishRevival(t.Context(), host, "new-boot"); err != nil {
		t.Fatal(err)
	}
	keep("third-boot", at.Add(4*time.Second), nil)
	previous, rows, _, err = s.ClaimRevival(t.Context(), host, "third-boot")
	if err != nil || previous != "new-boot" || len(rows) != 1 || rows[0].Conversation != "root" {
		t.Fatalf("recovery used an earlier boot's census: %q %+v %v", previous, rows, err)
	}
}

func TestFirstCensusDoesNotPretendThereWasARebootPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), host, "first", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	previous, rows, claimed, err := s.ClaimRevival(t.Context(), host, "first")
	if err != nil || !claimed || previous != "" || len(rows) != 0 {
		t.Fatalf("first boot: %q %+v %v %v", previous, rows, claimed, err)
	}
}

func TestRevivalCarryoverPG(t *testing.T) {
	s := requestStore(t)
	at := time.Now().UTC().Truncate(time.Microsecond)

	seed := func(n int) LivingSession {
		row := LivingSession{
			Conversation: "c" + string(rune('0'+n)),
			Session:      "s" + string(rune('0'+n)),
			ProjectID:    42,
			Project:      "lab",
			Contour:      "work",
			ConfigDir:    "/srv/account",
			CWD:          "/srv/lab",
			Agent:        "claude",
			Transport:    "stream",
		}
		if n == 3 {
			row.Parent = "s1"
			row.ParentConversation = "c1"
			row.Pause = json.RawMessage(`{"name":"pause","next":"2099-01-01T00:00:00Z"}`)
		}
		return row
	}
	five := []LivingSession{seed(1), seed(2), seed(3), seed(4), seed(5)}
	byConv := func(rows []LivingSession) map[string]LivingSession {
		out := make(map[string]LivingSession, len(rows))
		for _, r := range rows {
			out[r.Conversation] = r
		}
		return out
	}
	convNames := func(rows []LivingSession) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.Conversation)
		}
		slices.Sort(out)
		return out
	}

	t.Run("unfinished boot carries unraised conversations", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-b: %+v %v %v", rows, claimed, err)
		}
		b1 := five[0]
		b1.Session = "s1-in-b"
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), []LivingSession{b1, five[1]}); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		prev, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed || prev != "boot-b" {
			t.Fatalf("claim boot-c: prev=%q claimed=%v err=%v", prev, claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2", "c3", "c4", "c5"}) {
			t.Fatalf("boot-c conversations = %v, want [c1 c2 c3 c4 c5]", got)
		}
		got := byConv(rows)
		if got["c1"].BootID != "boot-b" || got["c1"].Session != "s1-in-b" || got["c2"].BootID != "boot-b" {
			t.Fatalf("boot-b raised rows were overwritten or missing: %+v", got)
		}
		if got["c3"].BootID != "boot-a" || got["c3"].Parent != "s1" || got["c3"].ParentConversation != "c1" || string(got["c3"].Pause) == "" || !got["c3"].SeenAt.Equal(at) {
			t.Fatalf("carried-over metadata was lost: %+v", got["c3"])
		}
		if got["c4"].BootID != "boot-a" || got["c5"].BootID != "boot-a" {
			t.Fatalf("carried-over boot ids: c4=%s c5=%s", got["c4"].BootID, got["c5"].BootID)
		}
	})

	t.Run("finished boot drops unraised conversations", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed {
			t.Fatalf("claim boot-b: %v %v", claimed, err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), five[:2]); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-b"); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed {
			t.Fatalf("claim boot-c: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2"}) {
			t.Fatalf("finished boot carried debt: %v", got)
		}
	})

	t.Run("closed conversation in unfinished boot does not carry over", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed {
			t.Fatalf("claim boot-b: %v %v", claimed, err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), five[:3]); err != nil {
			t.Fatal(err)
		}
		// Close c3 in boot-b so it has a live=false row in boot-b's census.
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(3*time.Second), five[:2]); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(4*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed {
			t.Fatalf("claim boot-c: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2", "c4", "c5"}) {
			t.Fatalf("closed conversation c3 returned or debt dropped: %v", got)
		}
	})

	t.Run("chain of interrupted boots", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-b: %+v %v %v", rows, claimed, err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-c: %+v %v %v", rows, claimed, err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), []LivingSession{five[2]}); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-d", at.Add(4*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-d")
		if err != nil || !claimed {
			t.Fatalf("claim boot-d: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2", "c3", "c4", "c5"}) {
			t.Fatalf("boot-d conversations = %v, want [c1 c2 c3 c4 c5]", got)
		}
		got := byConv(rows)
		if got["c3"].BootID != "boot-c" || got["c1"].BootID != "boot-a" {
			t.Fatalf("boot-d sources: c3=%s c1=%s", got["c3"].BootID, got["c1"].BootID)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-d", at.Add(5*time.Second), []LivingSession{five[2]}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-d"); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-e", at.Add(6*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err = s.ClaimRevival(t.Context(), host, "boot-e")
		if err != nil || !claimed {
			t.Fatalf("claim boot-e: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c3"}) {
			t.Fatalf("boot-e after finished boot-d = %v, want [c3]", got)
		}
	})

	t.Run("cleanup cascades with census", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five[:2]); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed || len(rows) != 2 {
			t.Fatalf("claim boot-b: %+v %v %v", rows, claimed, err)
		}
		pool, err := s.Pool()
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_revivals WHERE host_id=$1`, host).Scan(&count); err != nil || count != 2 {
			t.Fatalf("session_revivals count = %d, err = %v", count, err)
		}
		if _, err := pool.Exec(t.Context(), `DELETE FROM session_living WHERE host_id=$1 AND boot_id='boot-a'`, host); err != nil {
			t.Fatalf("deleting session_living did not cascade: %v", err)
		}
		if _, err := pool.Exec(t.Context(), `DELETE FROM session_boots WHERE host_id=$1`, host); err != nil {
			t.Fatalf("deleting session_boots did not cascade: %v", err)
		}
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_revivals WHERE host_id=$1`, host).Scan(&count); err != nil || count != 0 {
			t.Fatalf("session_revivals left rows after cascade: %d %v", count, err)
		}
	})
}

func TestRevivalSkipsUnclaimedBootsPG(t *testing.T) {
	s := requestStore(t)
	at := time.Now().UTC().Truncate(time.Microsecond)

	seed := func(n int) LivingSession {
		return LivingSession{
			Conversation: "c" + string(rune('0'+n)),
			Session:      "s" + string(rune('0'+n)),
			ProjectID:    42,
			Project:      "lab",
			Contour:      "work",
			ConfigDir:    "/srv/account",
			CWD:          "/srv/lab",
			Agent:        "claude",
			Transport:    "stream",
		}
	}
	byConv := func(rows []LivingSession) map[string]LivingSession {
		out := make(map[string]LivingSession, len(rows))
		for _, r := range rows {
			out[r.Conversation] = r
		}
		return out
	}
	convNames := func(rows []LivingSession) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.Conversation)
		}
		slices.Sort(out)
		return out
	}

	t.Run("unclaimed boot with empty census is transparent", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		five := []LivingSession{seed(1), seed(2), seed(3), seed(4), seed(5)}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		prev, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed || prev != "boot-b" {
			t.Fatalf("claim boot-c: prev=%q claimed=%v err=%v", prev, claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2", "c3", "c4", "c5"}) {
			t.Fatalf("boot-c conversations = %v, want [c1 c2 c3 c4 c5]", got)
		}
		for _, r := range rows {
			if r.BootID != "boot-a" {
				t.Fatalf("row %s BootID = %q, want boot-a", r.Conversation, r.BootID)
			}
		}
	})

	t.Run("unclaimed boot census overrides earlier boot", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		five := []LivingSession{seed(1), seed(2), seed(3), seed(4), seed(5)}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		c6 := seed(6)
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), []LivingSession{seed(2), c6}); err != nil {
			t.Fatal(err)
		}
		// Closing c2 leaves a live=false row in boot-b while c6 stays live.
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), []LivingSession{c6}); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed {
			t.Fatalf("claim boot-c: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c3", "c4", "c5", "c6"}) {
			t.Fatalf("boot-c conversations = %v, want [c1 c3 c4 c5 c6]", got)
		}
		got := byConv(rows)
		if got["c6"].BootID != "boot-b" {
			t.Fatalf("c6 BootID = %q, want boot-b", got["c6"].BootID)
		}
		for _, id := range []string{"c1", "c3", "c4", "c5"} {
			if got[id].BootID != "boot-a" {
				t.Fatalf("%s BootID = %q, want boot-a", id, got[id].BootID)
			}
		}
	})

	t.Run("unclaimed boot preserves unfinished anchor debt and applies overrides", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		initial := []LivingSession{seed(1), seed(2), seed(3), seed(7), seed(8), seed(9)}
		if err := s.KeepLiving(t.Context(), host, "boot-0", at, initial); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed || len(rows) != 6 {
			t.Fatalf("claim boot-a: %+v %v %v", rows, claimed, err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(2*time.Second), []LivingSession{seed(1), seed(2), seed(3), seed(9)}); err != nil {
			t.Fatal(err)
		}
		// Close c9 in boot-a (live=false); c7 and c8 stay in boot-a's unfinished debt.
		if err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(3*time.Second), []LivingSession{seed(1), seed(2), seed(3)}); err != nil {
			t.Fatal(err)
		}
		// Unclaimed boot-b records c2 and c8 and then closes both (live=false).
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(4*time.Second), []LivingSession{seed(2), seed(8)}); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(5*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(6*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed {
			t.Fatalf("claim boot-c: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c3", "c7"}) {
			t.Fatalf("boot-c conversations = %v, want [c1 c3 c7]", got)
		}
		got := byConv(rows)
		if got["c1"].BootID != "boot-a" || got["c3"].BootID != "boot-a" || got["c7"].BootID != "boot-0" {
			t.Fatalf("boot-c sources = %+v", got)
		}
	})

	t.Run("multiple consecutive unclaimed boots are transparent", func(t *testing.T) {
		host, err := s.HostID(t.Context(), t.Name())
		if err != nil {
			t.Fatal(err)
		}
		five := []LivingSession{seed(1), seed(2), seed(3), seed(4), seed(5)}
		if err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-b2", at.Add(2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		_, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c")
		if err != nil || !claimed {
			t.Fatalf("claim boot-c: %v %v", claimed, err)
		}
		if got := convNames(rows); !slices.Equal(got, []string{"c1", "c2", "c3", "c4", "c5"}) {
			t.Fatalf("boot-c conversations = %v, want [c1 c2 c3 c4 c5]", got)
		}
		for _, r := range rows {
			if r.BootID != "boot-a" {
				t.Fatalf("row %s BootID = %q, want boot-a", r.Conversation, r.BootID)
			}
		}
	})
}

func TestPendingRevivalAndAttemptMarkPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(n int) LivingSession {
		return LivingSession{
			Conversation: "c" + string(rune('0'+n)),
			Session:      "s" + string(rune('0'+n)),
			ProjectID:    42,
			Project:      "lab",
			Contour:      "work",
			ConfigDir:    "/srv/account",
			CWD:          "/srv/lab",
			Agent:        "claude",
			Transport:    "stream",
		}
	}
	convNames := func(rows []LivingSession) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.Conversation)
		}
		slices.Sort(out)
		return out
	}

	if err := s.KeepLiving(t.Context(), host, "boot1", at, []LivingSession{seed(1), seed(2), seed(3)}); err != nil {
		t.Fatal(err)
	}
	// Unclaimed boot has no pending revival.
	if rows, pending, err := s.PendingRevival(t.Context(), host, "boot1"); err != nil || pending || len(rows) != 0 {
		t.Fatalf("unclaimed boot1 pending = (%+v, %v, %v)", rows, pending, err)
	}
	// First boot claims and marks finished immediately so PendingRevival stays false.
	if prev, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot1"); err != nil || !claimed || prev != "" {
		t.Fatalf("claim boot1: prev=%q claimed=%v err=%v", prev, claimed, err)
	}
	if rows, pending, err := s.PendingRevival(t.Context(), host, "boot1"); err != nil || pending || len(rows) != 0 {
		t.Fatalf("first boot1 pending = (%+v, %v, %v)", rows, pending, err)
	}

	if err := s.KeepLiving(t.Context(), host, "boot2", at.Add(time.Second), nil); err != nil {
		t.Fatal(err)
	}
	if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot2"); err != nil || !claimed || len(rows) != 3 {
		t.Fatalf("claim boot2: %+v %v %v", rows, claimed, err)
	}
	rows, pending, err := s.PendingRevival(t.Context(), host, "boot2")
	if err != nil || !pending || !slices.Equal(convNames(rows), []string{"c1", "c2", "c3"}) {
		t.Fatalf("boot2 pending = (%v, %v, %v)", convNames(rows), pending, err)
	}

	ok, err := s.MarkRevivalAttempted(t.Context(), host, "boot2", "c1")
	if err != nil || !ok {
		t.Fatalf("MarkRevivalAttempted(c1) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = s.MarkRevivalAttempted(t.Context(), host, "boot2", "c1")
	if err != nil || ok {
		t.Fatalf("second MarkRevivalAttempted(c1) = (%v, %v), want (false, nil)", ok, err)
	}
	rows, pending, err = s.PendingRevival(t.Context(), host, "boot2")
	if err != nil || !pending || !slices.Equal(convNames(rows), []string{"c2", "c3"}) {
		t.Fatalf("boot2 pending after c1 attempt = (%v, %v, %v)", convNames(rows), pending, err)
	}

	// Next boot carryover reads session_living + revival_finished_at rather than
	// attempted_at: c1 attempted on unfinished boot2 without appearing in boot2's
	// census still carries over to boot3.
	if err := s.KeepLiving(t.Context(), host, "boot3", at.Add(2*time.Second), nil); err != nil {
		t.Fatal(err)
	}
	_, boot3Rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot3")
	if err != nil || !claimed || !slices.Equal(convNames(boot3Rows), []string{"c1", "c2", "c3"}) {
		t.Fatalf("boot3 carryover = (%v, %v, %v), want [c1 c2 c3]", convNames(boot3Rows), claimed, err)
	}

	if err := s.FinishRevival(t.Context(), host, "boot2"); err != nil {
		t.Fatal(err)
	}
	if rows, pending, err := s.PendingRevival(t.Context(), host, "boot2"); err != nil || pending || len(rows) != 0 {
		t.Fatalf("finished boot2 pending = (%+v, %v, %v)", rows, pending, err)
	}
}

func TestLivingCensusActivityStepWorkAndShutdownSavedPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	savedTrue := true
	savedFalse := false
	at := time.Now().UTC().Truncate(time.Microsecond)
	rows := []LivingSession{
		{
			Conversation:  "busy-conv",
			Session:       "busy",
			CWD:           "/srv/lab",
			Agent:         "claude",
			Busy:          true,
			ActiveStep:    "Run migration",
			Work:          []string{"make check", "Auditor"},
			ShutdownSaved: &savedTrue,
		},
		{
			Conversation:  "wait-conv",
			Session:       "wait",
			CWD:           "/srv/lab",
			Agent:         "agy",
			Waiting:       true,
			Work:          nil,
			ShutdownSaved: &savedFalse,
		},
		{
			Conversation: "plain-conv",
			Session:      "plain",
			CWD:          "/srv/lab",
			Agent:        "codex",
		},
	}
	if err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
		t.Fatal(err)
	}
	prev, revived, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b")
	if err != nil || !claimed || prev != "boot-a" || len(revived) != 3 {
		t.Fatalf("claim = %q %+v %v %v", prev, revived, claimed, err)
	}
	byID := map[string]LivingSession{}
	for _, r := range revived {
		byID[r.Conversation] = r
	}
	b := byID["busy-conv"]
	if !b.Busy || b.Waiting || b.ActiveStep != "Run migration" || !slices.Equal(b.Work, []string{"make check", "Auditor"}) || b.ShutdownSaved == nil || !*b.ShutdownSaved {
		t.Fatalf("busy-conv = %+v", b)
	}
	w := byID["wait-conv"]
	if w.Busy || !w.Waiting || len(w.Work) != 0 || w.ShutdownSaved == nil || *w.ShutdownSaved {
		t.Fatalf("wait-conv = %+v", w)
	}
	p := byID["plain-conv"]
	if p.Busy || p.Waiting || p.ActiveStep != "" || len(p.Work) != 0 || p.ShutdownSaved != nil {
		t.Fatalf("plain-conv = %+v", p)
	}
	got, err := s.LivingConversation(t.Context(), host, "busy-conv")
	if err != nil || got == nil || !got.Busy || got.ActiveStep != "Run migration" || !slices.Equal(got.Work, []string{"make check", "Auditor"}) || got.ShutdownSaved == nil || !*got.ShutdownSaved {
		t.Fatalf("LivingConversation(busy-conv) = %+v, err=%v", got, err)
	}
}

func TestMarkShutdownSavedPersistsAcrossSameTimestampPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	rows := []LivingSession{
		{Conversation: "conv-a", Session: "alpha", CWD: "/srv/lab", Agent: "claude", Busy: true},
		{Conversation: "conv-b", Session: "beta", CWD: "/srv/lab", Agent: "agy", Busy: true},
	}
	if err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	// A duplicate KeepLiving tick with the same snapshot_at is ignored without wiping marks.
	if err := s.MarkShutdownSaved(t.Context(), host, "boot-a", map[string]bool{"conv-a": true, "conv-b": false}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
		t.Fatal(err)
	}
	_, revived, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b")
	if err != nil || !claimed || len(revived) != 2 {
		t.Fatalf("ClaimRevival = %+v, claimed=%v, err=%v", revived, claimed, err)
	}
	byID := map[string]LivingSession{}
	for _, r := range revived {
		byID[r.Conversation] = r
	}
	if a := byID["conv-a"]; a.ShutdownSaved == nil || !*a.ShutdownSaved {
		t.Fatalf("conv-a ShutdownSaved = %v, want true", a.ShutdownSaved)
	}
	if b := byID["conv-b"]; b.ShutdownSaved == nil || *b.ShutdownSaved {
		t.Fatalf("conv-b ShutdownSaved = %v, want false", b.ShutdownSaved)
	}
}

func TestLivingParentsReturnsLatestPerConversationPG(t *testing.T) {
	s := requestStore(t)
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	otherHost, err := s.HostID(t.Context(), t.Name()+"-other")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.KeepLiving(t.Context(), host, "boot-1", at, []LivingSession{
		{Conversation: "kid-1", Session: "k1", Parent: "old-parent", ParentConversation: "old-pid", CWD: "/srv/a", Agent: "claude"},
		{Conversation: "kid-out", Session: "ko", Parent: "lead", ParentConversation: "lead-id", Outside: true, CWD: "/srv/a", Agent: "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), host, "boot-2", at.Add(time.Second), []LivingSession{
		{Conversation: "kid-1", Session: "k1", Parent: "new-parent", ParentConversation: "new-pid", CWD: "/srv/a", Agent: "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepLiving(t.Context(), otherHost, "boot-x", at.Add(2*time.Second), []LivingSession{
		{Conversation: "kid-1", Session: "k1", Parent: "foreign", ParentConversation: "foreign-id", CWD: "/srv/a", Agent: "claude"},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := s.LivingParents(t.Context(), host, []string{"kid-1", "kid-out", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if got["kid-1"] != (LivingParent{Parent: "new-parent", ParentConversation: "new-pid"}) {
		t.Errorf("kid-1 parent = %+v, want new-parent", got["kid-1"])
	}
	if got["kid-out"] != (LivingParent{Parent: "lead", ParentConversation: "lead-id", Outside: true}) {
		t.Errorf("kid-out parent = %+v, want outside true", got["kid-out"])
	}
	if _, ok := got["missing"]; ok {
		t.Errorf("missing conversation unexpectedly present: %+v", got["missing"])
	}
}
