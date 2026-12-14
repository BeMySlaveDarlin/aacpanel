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
