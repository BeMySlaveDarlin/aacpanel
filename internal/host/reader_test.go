package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReaderPreservesAtMs(t *testing.T) {
	dir := t.TempDir()

	withPath := filepath.Join(dir, "with_ms.json")
	if err := os.WriteFile(withPath, []byte(`{"at":1700000000,"atMs":1700000000456,"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := NewReader(withPath).JSON()
	if err != nil {
		t.Fatalf("Reader.JSON failed: %v", err)
	}
	var got struct {
		At   int64  `json:"at"`
		AtMs *int64 `json:"atMs"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.AtMs == nil || *got.AtMs != 1700000000456 {
		t.Fatalf("atMs = %v, want 1700000000456", got.AtMs)
	}

	withoutPath := filepath.Join(dir, "without_ms.json")
	if err := os.WriteFile(withoutPath, []byte(`{"at":1700000000,"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err = NewReader(withoutPath).JSON()
	if err != nil {
		t.Fatalf("Reader.JSON without atMs failed: %v", err)
	}
	if strings.Contains(string(raw), `"atMs"`) {
		t.Fatalf("zero atMs should be omitted, got %s", raw)
	}
}
