package stream

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPassingOwnershipPreservesTheChildsIdentity(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	child := OpenedSession{SessionOwner: SessionOwner{Name: "lead", Conversation: "old"},
		Session: "worker", SessionID: "child", Agent: "codex", Profile: "work"}
	if err := KeepOpened("child", child); err != nil {
		t.Fatal(err)
	}
	before := OpenedOf("child")
	if before.OpenedAt == 0 {
		t.Fatal("KeepOpened did not record OpenedAt")
	}
	owner := SessionOwner{Name: "lead", Conversation: "new"}
	passed, err := PassOwners("old", owner)
	if err != nil || passed == nil || passed.From != "old" || passed.Name != owner.Name || passed.Conversation != owner.Conversation {
		t.Fatalf("the ownership result was not returned: %+v %v", passed, err)
	}
	if again, err := PassOwners(owner.Conversation, owner); err != nil || again != nil {
		t.Fatalf("a continued conversation emitted a transfer: %+v %v", again, err)
	}
	records, err := OpenedSessions()
	child.SessionOwner, child.Key, child.OpenedAt = owner, "child", before.OpenedAt
	if err != nil || len(records) != 1 || records[0] != child || OwnerOf("child") != owner {
		t.Fatalf("passing ownership lost the child: %+v, %v", records, err)
	}
}

func TestPassOwnersReturnsTransferAndMovesGoodFilesOnPartialError(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := KeepOwner("child-a", SessionOwner{Name: "lead", Conversation: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := KeepOwner("child-b", SessionOwner{Name: "lead", Conversation: "old"}); err != nil {
		t.Fatal(err)
	}
	// Make renaming into child-a's target fail by turning child-a.json.tmp into a non-empty directory.
	tmpBlocker := OpenedPath("child-a") + ".tmp"
	if err := os.MkdirAll(filepath.Join(tmpBlocker, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}

	next := SessionOwner{Name: "lead", Conversation: "new"}
	transfer, err := PassOwners("old", next)
	if err == nil {
		t.Fatal("expected partial write error when one record cannot be updated")
	}
	if transfer == nil || transfer.From != "old" || transfer.Conversation != "new" || transfer.Name != "lead" {
		t.Fatalf("transfer = %+v, want non-nil transfer even on partial error", transfer)
	}
	if got := OwnerOf("child-b"); got != next {
		t.Errorf("writable sibling child-b did not move: got %+v, want %+v", got, next)
	}
}
