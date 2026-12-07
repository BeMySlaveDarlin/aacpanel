package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"aacpanel/internal/agy/contract"
	"aacpanel/internal/stream"
)

func TestRecordReleaseWritesContourAndAccountFiles(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ref, err := contract.Reference()
	if err != nil {
		t.Fatal(err)
	}

	// Personal contour home writes agy-release/personal.json.
	recordRelease("personal", "/home/u/.gemini", "1.6.0")
	raw, err := os.ReadFile(stream.AgyReleasePath("personal"))
	if err != nil {
		t.Fatalf("read personal agy-release: %v", err)
	}
	var got Release
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Contour != "personal" || got.AgyHome != "/home/u/.gemini" ||
		got.Release != "1.6.0" || got.Reference != ref.Release() || got.At == 0 {
		t.Fatalf("personal release record = %+v, want release=1.6.0 reference=%s", got, ref.Release())
	}

	// Working contour account home writes agy-release/work/one.json.
	acctHome := filepath.Join("/home/u/.aacpanel", "contours", "work", "agy", "accounts", "one")
	recordRelease("work", acctHome, "1.6.1")
	raw, err = os.ReadFile(stream.AgyReleasePath("work/one"))
	if err != nil {
		t.Fatalf("read account agy-release: %v", err)
	}
	got = Release{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Contour != "work" || got.AgyHome != acctHome || got.Release != "1.6.1" || got.Reference != ref.Release() {
		t.Fatalf("account release record = %+v", got)
	}
}

func TestHolderHandshakeRecordsAgyRelease(t *testing.T) {
	rig := startFakeHolder(t, nil)
	raw, err := os.ReadFile(stream.AgyReleasePath("personal"))
	if err != nil {
		t.Fatalf("holder handshake did not write agy-release: %v", err)
	}
	var got Release
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Contour != "personal" || got.AgyHome != rig.home || got.Release != "1.5.25" || got.Reference == "" {
		t.Fatalf("holder release record = %+v", got)
	}
}
