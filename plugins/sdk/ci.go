package sdk

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CIFailureMaxAge limits how old a workflow×branch pair's latest failure may be
// before it drops off the contour chip. Older runs remain in list views.
const CIFailureMaxAge = 7 * 24 * time.Hour

// CIRun summarizes one workflow or pipeline run for current-status chip counting.
type CIRun struct {
	WorkflowKey string
	Branch      string
	Status      string
	CreatedAt   string
	UpdatedAt   string
	ID          int64
	Attempt     int
	Mine        bool
}

type wfBranchKey struct {
	workflow string
	branch   string
}

// IsNewerCIRun reports whether candidate is newer than current by creation time,
// update time, numeric ID, and finally attempt number.
func IsNewerCIRun(candidate, current CIRun) bool {
	if candidate.CreatedAt != "" && current.CreatedAt != "" && candidate.CreatedAt != current.CreatedAt {
		return candidate.CreatedAt > current.CreatedAt
	}
	if candidate.UpdatedAt != "" && current.UpdatedAt != "" && candidate.UpdatedAt != current.UpdatedAt {
		return candidate.UpdatedAt > current.UpdatedAt
	}
	if candidate.ID != current.ID {
		return candidate.ID > current.ID
	}
	return candidate.Attempt > current.Attempt
}

func isRecentCIFailure(run CIRun, now time.Time) bool {
	raw := strings.TrimSpace(run.UpdatedAt)
	if raw == "" {
		raw = strings.TrimSpace(run.CreatedAt)
	}
	at, ok := ParseRFC3339(raw)
	if !ok {
		return true
	}
	return now.Sub(at) < CIFailureMaxAge
}

// CountCurrentCI counts (workflow × branch) pairs whose latest run failed,
// belongs to the viewer, and is younger than CIFailureMaxAge at now, plus
// viewer runs currently queued or running (without an age cutoff).
func CountCurrentCI(runs []CIRun, now time.Time) (failedPairs, activeRuns int) {
	latestByPair := make(map[wfBranchKey]CIRun)
	for _, run := range runs {
		if run.Mine && (run.Status == "running" || run.Status == "queued") {
			activeRuns++
		}
		key := wfBranchKey{workflow: run.WorkflowKey, branch: run.Branch}
		cur, exists := latestByPair[key]
		if !exists || IsNewerCIRun(run, cur) {
			latestByPair[key] = run
		}
	}
	for _, latest := range latestByPair {
		if latest.Mine && latest.Status == "bad" && isRecentCIFailure(latest, now) {
			failedPairs++
		}
	}
	return failedPairs, activeRuns
}

// BuildChip builds the two-segment contour chip payload shared by GitHub and GitLab.
// The CI segment shows current failures plus active runs and turns bad only when
// at least one pair's latest run is currently failing.
func BuildChip(prIcon string, prCount int, reviewWaiting bool, ciFailed, ciActive int, prView, ciView string) (string, map[string]any) {
	prTone := "idle"
	if prCount > 0 {
		prTone = "ok"
	}
	if reviewWaiting {
		prTone = "warn"
	}
	ciCount := ciFailed + ciActive
	ciTone := "idle"
	if ciFailed > 0 {
		ciTone = "bad"
	}
	segments := []map[string]any{
		{"icon": prIcon, "value": CapChipValue(prCount), "tone": prTone, "view": prView},
		{"icon": "ci", "value": CapChipValue(ciCount), "tone": ciTone, "view": ciView},
	}
	overallTone := WorseTone(prTone, ciTone)
	summary := fmt.Sprintf("%d %s, %d CI active/failing", prCount, strings.ToUpper(prIcon), ciCount)
	return summary, map[string]any{
		"tone":     overallTone,
		"segments": segments,
	}
}

// RunTone maps a normalized CI run status to a panel badge tone.
func RunTone(runStatus string) string {
	switch runStatus {
	case "ok":
		return "ok"
	case "bad":
		return "bad"
	case "running", "queued", "warn":
		return "warn"
	default:
		return "idle"
	}
}

// RunLabel maps a normalized CI run status to a short UI badge label.
func RunLabel(runStatus string) string {
	switch runStatus {
	case "ok":
		return "passed"
	case "bad":
		return "failed"
	case "running":
		return "running"
	case "queued":
		return "queued"
	case "skipped":
		return "skipped"
	case "cancelled":
		return "cancelled"
	case "warn":
		return "warning"
	default:
		return "unknown"
	}
}

// WorseTone returns whichever of a or b represents higher severity.
func WorseTone(a, b string) string {
	rank := map[string]int{"idle": 0, "ok": 1, "warn": 2, "bad": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// CapChipValue formats a non-negative counter to fit inside a chip segment.
func CapChipValue(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

// TruncateRunes truncates s to at most max runes with an ellipsis when trimmed.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// ShortSHA returns the first 7 characters of a commit SHA.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// ShortErr trims an error message to fit cleanly into a hint or subtitle.
func ShortErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 120 {
		return msg[:117] + "..."
	}
	return msg
}

// ParseRFC3339 parses an RFC3339 timestamp string, with or without fractional seconds.
func ParseRFC3339(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// SpanDuration formats the elapsed duration between two RFC3339 timestamps.
func SpanDuration(startRaw, endRaw string) string {
	start, ok1 := ParseRFC3339(startRaw)
	end, ok2 := ParseRFC3339(endRaw)
	if !ok1 || !ok2 || !end.After(start) {
		return ""
	}
	return FormatDuration(end.Sub(start))
}
