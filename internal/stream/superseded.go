package stream

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// SupersededMark identifies the outgoing session instance that a conversion
// replaced. Process-backed sessions (Claude and Gemini) record PID and
// /proc/<pid>/stat start time so a later process running the same conversation
// never inherits a stale marker. Codex threads have no process of their own
// and record the codex home whose link clears the marker once the thread is
// closed or observed unloaded.
type SupersededMark struct {
	PID       int    `json:"pid,omitempty"`
	Start     string `json:"procStart,omitempty"`
	CodexHome string `json:"codexHome,omitempty"`
}

func SupersededDir() string {
	return filepath.Join(Dir(), "superseded")
}

func SupersededPath(conv string) string {
	if conv == "" || filepath.Base(conv) != conv || conv == "." || conv == ".." {
		return ""
	}
	return filepath.Join(SupersededDir(), conv)
}

func WriteSuperseded(conv string, mark SupersededMark) error {
	p := SupersededPath(conv)
	if p == "" {
		return nil
	}
	body, err := json.Marshal(mark)
	if err != nil {
		return err
	}
	return Keep(p, body)
}

func ReadSuperseded(conv string) (SupersededMark, bool, error) {
	p := SupersededPath(conv)
	if p == "" {
		return SupersededMark{}, false, nil
	}
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return SupersededMark{}, false, nil
	}
	if err != nil {
		return SupersededMark{}, false, err
	}
	var mark SupersededMark
	if err := json.Unmarshal(raw, &mark); err != nil {
		return SupersededMark{}, true, err
	}
	return mark, true, nil
}

func ClearSuperseded(conv string) {
	if p := SupersededPath(conv); p != "" {
		_ = os.Remove(p)
	}
}
