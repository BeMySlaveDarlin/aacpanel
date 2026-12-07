package agy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/rundir"
	"aacpanel/internal/stream"
)

// TurnReport carries one completed, interrupted, or failed turn of a Gemini
// (agy) helper from its holder to the executor's report worker.
//
// Unlike Codex (whose single shared daemon per contour home pushes
// turn/completed over a long-lived JSON-RPC connection into the executor),
// each agy session runs under its own independent holder unit that outlives
// executor restarts. The holder therefore writes each helper turn report into
// a private 0600 spool file under ReportsDir and pings ReportSocketPath for
// immediate delivery without leaking conversation text into the holder's
// public Summary state file.
type TurnReport struct {
	Session string              `json:"session"`
	Name    string              `json:"name"`
	Owner   stream.SessionOwner `json:"owner"`
	Turn    string              `json:"turn"`
	Status  string              `json:"status"`
	Error   string              `json:"error,omitempty"`
	Text    string              `json:"text,omitempty"`
}

// ReportsDir holds transient 0600 helper turn reports waiting for the
// executor's serial report worker to deliver and unlink them.
func ReportsDir() string {
	return filepath.Join(filepath.Dir(stream.OpenedPath("")), "agy-reports")
}

// ReportSocketPath is the local Unix socket on which the executor listens for
// wake pings whenever an agy holder spools a helper turn report.
func ReportSocketPath() string {
	return rundir.Path("aacpanel-agy-reports", "sock")
}

// SpoolReport persists a helper turn report privately in ReportsDir without
// waking the executor yet. Callers that must publish the spool file before
// clearing busy state call SpoolReport first and WakeReportWorker after.
func SpoolReport(r TurnReport) (bool, error) {
	if r.Session == "" || r.Turn == "" || r.Owner.Conversation == "" {
		return false, nil
	}
	body, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	name := fmt.Sprintf("%020d-%s-%s.json", time.Now().UnixNano(), r.Session, r.Turn)
	path := filepath.Join(ReportsDir(), name)
	if err := stream.Keep(path, body); err != nil {
		return false, err
	}
	return true, nil
}

// SubmitReport persists a helper turn report privately in ReportsDir and wakes
// the executor's report worker if it is currently listening. If the executor
// is restarting, the spool file stays on disk until it starts and drains it.
func SubmitReport(r TurnReport) error {
	wrote, err := SpoolReport(r)
	if err != nil || !wrote {
		return err
	}
	WakeReportWorker()
	return nil
}

// WakeReportWorker sends a best-effort non-blocking ping to the executor's
// agy report socket so spooled reports are delivered immediately.
func WakeReportWorker() {
	conn, err := net.DialTimeout("unix", ReportSocketPath(), 200*time.Millisecond)
	if err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = conn.Write([]byte("1\n"))
	_ = conn.Close()
}

// transcriptTailMax bounds how much of transcript_full.jsonl is scanned when
// falling back to disk for a turn's final assistant reply.
const transcriptTailMax = 4 << 20

// lastTranscriptReply extracts the final PLANNER_RESPONSE text written after
// the last USER_INPUT in agy's transcript_full.jsonl. It returns empty when
// the file is absent or the latest turn wrote no assistant text.
func lastTranscriptReply(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var reader io.Reader = f
	if info, err := f.Stat(); err == nil && info.Size() > transcriptTailMax {
		if _, err := f.Seek(info.Size()-transcriptTailMax, io.SeekStart); err == nil {
			b := bufio.NewReader(f)
			// Discard the partial line landed in the middle of by seeking.
			_, _ = b.ReadBytes('\n')
			reader = b
		}
	}

	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 64<<10), transcriptTailMax)
	last := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var step struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal([]byte(line), &step) != nil {
			continue
		}
		switch step.Type {
		case "USER_INPUT":
			last = ""
		case "PLANNER_RESPONSE":
			if text := strings.TrimSpace(step.Content); text != "" {
				last = text
			}
		}
	}
	return last
}
