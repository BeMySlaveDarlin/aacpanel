package plugin

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFileMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestHashDirDeterministicAndIgnoresGit(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	writeFileMode(t, filepath.Join(dirA, ManifestFile), `{"id":"demo"}`, 0o644)
	writeFileMode(t, filepath.Join(dirA, "bin", "server"), "binary", 0o755)
	writeFileMode(t, filepath.Join(dirA, ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)

	writeFileMode(t, filepath.Join(dirB, ManifestFile), `{"id":"demo"}`, 0o644)
	writeFileMode(t, filepath.Join(dirB, "bin", "server"), "binary", 0o755)
	writeFileMode(t, filepath.Join(dirB, ".git"), "gitdir: /srv/proj/.git/worktrees/demo\n", 0o644)

	old := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(dirA, ManifestFile), old, old); err != nil {
		t.Fatal(err)
	}

	hashA, err := HashDir(dirA)
	if err != nil {
		t.Fatalf("HashDir(dirA): %v", err)
	}
	hashB, err := HashDir(dirB)
	if err != nil {
		t.Fatalf("HashDir(dirB): %v", err)
	}
	if len(hashA) != 64 {
		t.Fatalf("unexpected hash length %d (%q)", len(hashA), hashA)
	}
	if hashA != hashB {
		t.Fatalf("hashes differ despite identical non-.git contents: %s vs %s", hashA, hashB)
	}

	// Changing .git contents must not change the directory hash.
	writeFileMode(t, filepath.Join(dirA, ".git", "index"), "mutated git index", 0o644)
	hashAAfterGit, err := HashDir(dirA)
	if err != nil {
		t.Fatalf("HashDir(dirA after .git edit): %v", err)
	}
	if hashAAfterGit != hashA {
		t.Fatalf("hash changed after editing .git: %s -> %s", hashA, hashAAfterGit)
	}
}

func TestHashDirChangesOnContentNameAdditionAndExecBit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	writeFileMode(t, file, "hello", 0o644)

	base, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	writeFileMode(t, file, "world", 0o644)
	afterEdit, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if afterEdit == base {
		t.Fatal("hash did not change after content edit")
	}

	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	afterMode, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if afterMode == afterEdit {
		t.Fatal("hash did not change after executable bit change")
	}

	renamed := filepath.Join(dir, "b.txt")
	if err := os.Rename(file, renamed); err != nil {
		t.Fatal(err)
	}
	afterRename, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if afterRename == afterMode {
		t.Fatal("hash did not change after rename")
	}

	writeFileMode(t, filepath.Join(dir, "c.txt"), "extra", 0o644)
	afterAdd, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if afterAdd == afterRename {
		t.Fatal("hash did not change after adding file")
	}
}

func TestHashDirRejectsEscapingSymlink(t *testing.T) {
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	writeFileMode(t, target, "secret", 0o644)

	dir := t.TempDir()
	writeFileMode(t, filepath.Join(dir, ManifestFile), `{"id":"demo"}`, 0o644)
	if err := os.Symlink(target, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := HashDir(dir); err == nil {
		t.Fatal("expected HashDir to reject symlink escaping plugin directory")
	}
}
