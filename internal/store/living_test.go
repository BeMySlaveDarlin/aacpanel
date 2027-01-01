package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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
		if _, err := s.KeepLiving(t.Context(), census.host, census.boot, census.at, census.rows); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, boot, stamp, rows); err != nil {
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
	if _, err := s.KeepLiving(t.Context(), host, "first", time.Now(), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-b: %+v %v %v", rows, claimed, err)
		}
		b1 := five[0]
		b1.Session = "s1-in-b"
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), []LivingSession{b1, five[1]}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed {
			t.Fatalf("claim boot-b: %v %v", claimed, err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), five[:2]); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-b"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed {
			t.Fatalf("claim boot-b: %v %v", claimed, err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), five[:3]); err != nil {
			t.Fatal(err)
		}
		// Close c3 in boot-b so it has a live=false row in boot-b's census.
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(3*time.Second), five[:2]); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(4*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-b"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-b: %+v %v %v", rows, claimed, err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-c"); err != nil || !claimed || len(rows) != 5 {
			t.Fatalf("claim boot-c: %+v %v %v", rows, claimed, err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), []LivingSession{five[2]}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-d", at.Add(4*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-d", at.Add(5*time.Second), []LivingSession{five[2]}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-d"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-e", at.Add(6*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five[:2]); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(2*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		c6 := seed(6)
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), []LivingSession{seed(2), c6}); err != nil {
			t.Fatal(err)
		}
		// Closing c2 leaves a live=false row in boot-b while c6 stays live.
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(2*time.Second), []LivingSession{c6}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-0", at, initial); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, rows, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed || len(rows) != 6 {
			t.Fatalf("claim boot-a: %+v %v %v", rows, claimed, err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(2*time.Second), []LivingSession{seed(1), seed(2), seed(3), seed(9)}); err != nil {
			t.Fatal(err)
		}
		// Close c9 in boot-a (live=false); c7 and c8 stay in boot-a's unfinished debt.
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at.Add(3*time.Second), []LivingSession{seed(1), seed(2), seed(3)}); err != nil {
			t.Fatal(err)
		}
		// Unclaimed boot-b records c2 and c8 and then closes both (live=false).
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(4*time.Second), []LivingSession{seed(2), seed(8)}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(5*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(6*time.Second), nil); err != nil {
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
		if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, five); err != nil {
			t.Fatal(err)
		}
		if _, _, claimed, err := s.ClaimRevival(t.Context(), host, "boot-a"); err != nil || !claimed {
			t.Fatalf("claim boot-a: %v %v", claimed, err)
		}
		if err := s.FinishRevival(t.Context(), host, "boot-a"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-b2", at.Add(2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.KeepLiving(t.Context(), host, "boot-c", at.Add(3*time.Second), nil); err != nil {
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

	if _, err := s.KeepLiving(t.Context(), host, "boot1", at, []LivingSession{seed(1), seed(2), seed(3)}); err != nil {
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

	if _, err := s.KeepLiving(t.Context(), host, "boot2", at.Add(time.Second), nil); err != nil {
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
	if _, err := s.KeepLiving(t.Context(), host, "boot3", at.Add(2*time.Second), nil); err != nil {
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
	if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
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
	if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	// A duplicate KeepLiving tick with the same snapshot_at is ignored without wiping marks.
	if err := s.MarkShutdownSaved(t.Context(), host, "boot-a", map[string]bool{"conv-a": true, "conv-b": false}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepLiving(t.Context(), host, "boot-a", at, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepLiving(t.Context(), host, "boot-b", at.Add(time.Second), nil); err != nil {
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
	if _, err := s.KeepLiving(t.Context(), host, "boot-1", at, []LivingSession{
		{Conversation: "kid-1", Session: "k1", Parent: "old-parent", ParentConversation: "old-pid", CWD: "/srv/a", Agent: "claude"},
		{Conversation: "kid-out", Session: "ko", Parent: "lead", ParentConversation: "lead-id", Outside: true, CWD: "/srv/a", Agent: "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepLiving(t.Context(), host, "boot-2", at.Add(time.Second), []LivingSession{
		{Conversation: "kid-1", Session: "k1", Parent: "new-parent", ParentConversation: "new-pid", CWD: "/srv/a", Agent: "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepLiving(t.Context(), otherHost, "boot-x", at.Add(2*time.Second), []LivingSession{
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

type tupleVersion struct {
	xmin   string
	ctid   string
	live   bool
	seenAt time.Time
}

func livingVersions(t *testing.T, pool *pgxpool.Pool, host int, boot string) map[string]tupleVersion {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT conversation, xmin::text, ctid::text, live, seen_at FROM session_living WHERE host_id=$1 AND boot_id=$2`, host, boot)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make(map[string]tupleVersion)
	for rows.Next() {
		var conv string
		var v tupleVersion
		if err := rows.Scan(&conv, &v.xmin, &v.ctid, &v.live, &v.seenAt); err != nil {
			t.Fatal(err)
		}
		out[conv] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func bootVersion(t *testing.T, pool *pgxpool.Pool, host int, boot string) (string, string, time.Time) {
	t.Helper()
	var xmin, ctid string
	var at time.Time
	if err := pool.QueryRow(t.Context(), `SELECT xmin::text, ctid::text, snapshot_at FROM session_boots WHERE host_id=$1 AND boot_id=$2`, host, boot).Scan(&xmin, &ctid, &at); err != nil {
		t.Fatal(err)
	}
	return xmin, ctid, at
}

func sameVersion(a, b tupleVersion) bool {
	return a.xmin == b.xmin && a.ctid == b.ctid
}

func TestKeepLivingUpdateCountAndTransitionsPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	makeRow := func(i int) LivingSession {
		return LivingSession{
			Conversation: fmt.Sprintf("conv-%03d", i),
			Session:      fmt.Sprintf("sess-%03d", i),
			ProjectID:    42,
			Project:      "lab",
			Contour:      "work",
			ConfigDir:    "/srv/account",
			CWD:          "/srv/lab",
			Agent:        "claude",
			Transport:    "stream",
		}
	}
	const liveN = 42
	const closedN = 500
	all := make([]LivingSession, liveN+closedN)
	for i := range all {
		all[i] = makeRow(i)
	}
	live := slices.Clone(all[:liveN])
	base := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)

	// Seed 542 rows then close 500 of them.
	accepted, closed, upserted, err := s.keepLiving(t.Context(), host, "boot-1", base, all)
	if err != nil || !accepted || closed != 0 || upserted != liveN+closedN {
		t.Fatalf("seed keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	t1 := base.Add(5 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t1, live)
	if err != nil || !accepted || closed != closedN || upserted != liveN {
		t.Fatalf("close 500 keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}

	// Steady state: 42 live + 500 closed unchanged -> at most 42 writes and 0 closed rows rewritten.
	before := livingVersions(t, pool, host, "boot-1")
	t2 := base.Add(10 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t2, live)
	if err != nil || !accepted || closed != 0 || upserted != liveN || closed+upserted > liveN {
		t.Fatalf("steady keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	after := livingVersions(t, pool, host, "boot-1")
	for i := liveN; i < liveN+closedN; i++ {
		id := all[i].Conversation
		if !sameVersion(before[id], after[id]) || after[id].live || !after[id].seenAt.Equal(base) {
			t.Fatalf("closed row %s rewritten in steady state: before=%+v after=%+v", id, before[id], after[id])
		}
	}
	for i := range liveN {
		id := all[i].Conversation
		if !after[id].live || !after[id].seenAt.Equal(t2) {
			t.Fatalf("live row %s = %+v, want live=true seen_at=%v", id, after[id], t2)
		}
	}

	// Repeated snapshot writes nothing.
	bxBefore, bcBefore, baBefore := bootVersion(t, pool, host, "boot-1")
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t2, live)
	if err != nil || accepted || closed != 0 || upserted != 0 {
		t.Fatalf("repeated keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	bxAfter, bcAfter, baAfter := bootVersion(t, pool, host, "boot-1")
	if bxBefore != bxAfter || bcBefore != bcAfter || !baBefore.Equal(baAfter) {
		t.Fatalf("repeated snapshot touched session_boots")
	}
	afterRepeat := livingVersions(t, pool, host, "boot-1")
	for id, v := range after {
		if !sameVersion(v, afterRepeat[id]) {
			t.Fatalf("repeated snapshot touched row %s: before=%+v after=%+v", id, v, afterRepeat[id])
		}
	}

	// Late snapshot writes nothing and never revives closed rows.
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t1, all)
	if err != nil || accepted || closed != 0 || upserted != 0 {
		t.Fatalf("late keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	bxAfter, bcAfter, baAfter = bootVersion(t, pool, host, "boot-1")
	if bxBefore != bxAfter || bcBefore != bcAfter || !baBefore.Equal(baAfter) {
		t.Fatalf("late snapshot touched session_boots")
	}
	afterLate := livingVersions(t, pool, host, "boot-1")
	for id, v := range after {
		if !sameVersion(v, afterLate[id]) || afterLate[id].live != v.live {
			t.Fatalf("late snapshot touched row %s: before=%+v after=%+v", id, v, afterLate[id])
		}
	}

	// One session leaves: exactly 1 closed UPDATE and 41 live upserts; 500 closed stay untouched.
	t3 := base.Add(15 * time.Second)
	left := live[liveN-1].Conversation
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t3, live[:liveN-1])
	if err != nil || !accepted || closed != 1 || upserted != liveN-1 {
		t.Fatalf("one-left keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	afterLeft := livingVersions(t, pool, host, "boot-1")
	if afterLeft[left].live || !afterLeft[left].seenAt.Equal(t2) {
		t.Fatalf("leaving row %s = %+v, want live=false seen_at=%v", left, afterLeft[left], t2)
	}
	for i := liveN; i < liveN+closedN; i++ {
		id := all[i].Conversation
		if !sameVersion(after[id], afterLeft[id]) {
			t.Fatalf("closed row %s rewritten when one left", id)
		}
	}

	// Conversation move retires old conversation; next census does not rewrite it or the 500 closed rows.
	oldConv := live[0].Conversation
	movedConv := "moved-conv"
	if err := s.MoveConversation(t.Context(), host, oldConv, movedConv, "moved-sess", SwitchMove, t3.Add(500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	afterMove := livingVersions(t, pool, host, "boot-1")
	if afterMove[oldConv].live || !afterMove[movedConv].live {
		t.Fatalf("after MoveConversation old=%+v moved=%+v", afterMove[oldConv], afterMove[movedConv])
	}
	movedLive := make([]LivingSession, 0, liveN-1)
	movedRow := live[0]
	movedRow.Conversation = movedConv
	movedRow.Session = "moved-sess"
	movedLive = append(movedLive, movedRow)
	movedLive = append(movedLive, live[1:liveN-1]...)
	t4 := base.Add(20 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t4, movedLive)
	if err != nil || !accepted || closed != 0 || upserted != liveN-1 {
		t.Fatalf("post-move keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	afterPostMove := livingVersions(t, pool, host, "boot-1")
	if !sameVersion(afterMove[oldConv], afterPostMove[oldConv]) {
		t.Fatalf("post-move census rewrote retired conversation %s", oldConv)
	}
	for i := liveN; i < liveN+closedN; i++ {
		id := all[i].Conversation
		if !sameVersion(afterMove[id], afterPostMove[id]) {
			t.Fatalf("closed row %s rewritten after move", id)
		}
	}

	// Returning conversation becomes live again with new seen_at.
	t5 := base.Add(25 * time.Second)
	withReturned := append(slices.Clone(movedLive), live[liveN-1])
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t5, withReturned)
	if err != nil || !accepted || closed != 0 || upserted != liveN {
		t.Fatalf("returned keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	afterReturn := livingVersions(t, pool, host, "boot-1")
	if !afterReturn[left].live || !afterReturn[left].seenAt.Equal(t5) {
		t.Fatalf("returned row %s = %+v, want live=true seen_at=%v", left, afterReturn[left], t5)
	}
	for i := liveN; i < liveN+closedN; i++ {
		id := all[i].Conversation
		if !sameVersion(afterMove[id], afterReturn[id]) {
			t.Fatalf("closed row %s rewritten on return", id)
		}
	}

	// Empty snapshot (nil) closes all 42 live rows and leaves 500 closed untouched.
	t6 := base.Add(30 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t6, nil)
	if err != nil || !accepted || closed != liveN || upserted != 0 {
		t.Fatalf("nil empty keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	afterEmpty := livingVersions(t, pool, host, "boot-1")
	for _, r := range withReturned {
		if afterEmpty[r.Conversation].live {
			t.Fatalf("empty nil snapshot left %s live=true", r.Conversation)
		}
	}
	for i := liveN; i < liveN+closedN; i++ {
		id := all[i].Conversation
		if !sameVersion(afterReturn[id], afterEmpty[id]) {
			t.Fatalf("closed row %s rewritten on empty nil snapshot", id)
		}
	}

	// Second empty snapshot ([]LivingSession{}) writes zero rows.
	t7 := base.Add(35 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t7, []LivingSession{})
	if err != nil || !accepted || closed != 0 || upserted != 0 {
		t.Fatalf("second empty keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	afterEmpty2 := livingVersions(t, pool, host, "boot-1")
	for id, v := range afterEmpty {
		if !sameVersion(v, afterEmpty2[id]) {
			t.Fatalf("second empty snapshot touched row %s", id)
		}
	}

	// New boot rejects late census for the previous boot (even with newer timestamp) and revives only the 2 live rows.
	t8 := base.Add(40 * time.Second)
	two := []LivingSession{live[1], live[2]}
	if accepted, _, _, err = s.keepLiving(t.Context(), host, "boot-1", t8, two); err != nil || !accepted {
		t.Fatalf("re-seed boot-1 = (%v, %v)", accepted, err)
	}
	boot1Before := livingVersions(t, pool, host, "boot-1")
	b1x, b1c, b1a := bootVersion(t, pool, host, "boot-1")

	t9 := base.Add(45 * time.Second)
	if accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-2", t9, nil); err != nil || !accepted || closed != 0 || upserted != 0 {
		t.Fatalf("open boot-2 = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	t10 := base.Add(50 * time.Second)
	accepted, closed, upserted, err = s.keepLiving(t.Context(), host, "boot-1", t10, all)
	if err != nil || accepted || closed != 0 || upserted != 0 {
		t.Fatalf("late old-boot keepLiving = (accepted=%v closed=%d upserted=%d err=%v)", accepted, closed, upserted, err)
	}
	b1x2, b1c2, b1a2 := bootVersion(t, pool, host, "boot-1")
	if b1x != b1x2 || b1c != b1c2 || !b1a.Equal(b1a2) {
		t.Fatalf("late old-boot census touched boot-1 session_boots")
	}
	boot1After := livingVersions(t, pool, host, "boot-1")
	for id, v := range boot1Before {
		if !sameVersion(v, boot1After[id]) {
			t.Fatalf("late old-boot census touched boot-1 row %s", id)
		}
	}
	prev, revived, claimed, err := s.ClaimRevival(t.Context(), host, "boot-2")
	if err != nil || !claimed || prev != "boot-1" || len(revived) != 2 {
		t.Fatalf("ClaimRevival = (prev=%q len=%d claimed=%v err=%v), want 2", prev, len(revived), claimed, err)
	}
	gotIDs := []string{revived[0].Conversation, revived[1].Conversation}
	slices.Sort(gotIDs)
	wantIDs := []string{live[1].Conversation, live[2].Conversation}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("ClaimRevival conversations = %v, want %v", gotIDs, wantIDs)
	}
}
