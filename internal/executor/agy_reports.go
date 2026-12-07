package executor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/session"
	"aacpanel/internal/stream"
)

// agyReportSweep bounds how long a report spooled while the executor was
// restarting waits before being drained even if no wake ping arrived.
var agyReportSweep = 2 * time.Second

// agyReportTimeout bounds delivery of one helper turn report (including a
// panel round-trip to wake a sleeping parent).
const agyReportTimeout = 2 * time.Minute

// agyReportWatcher serializes delivery of helper turn reports spooled by
// independent agy holder units.
//
// Codex delivers turn reports over its long-lived shared daemon connection
// directly into the executor. By contrast, each agy session runs under its own
// transient holder unit (`aacpanel-exec -hold-agy`) that outlives executor
// restarts; the holder writes a private 0600 spool file in agy.ReportsDir and
// pings agy.ReportSocketPath, and this worker drains, deduplicates, and
// delivers each turn report once.
type agyReportWatcher struct {
	mu       sync.Mutex
	reported map[string]bool
	done     chan struct{}
}

// StartAgyReports listens for agy helper turn reports and drains any spooled
// reports left while the executor was down, until ctx ends.
func (e *Executor) StartAgyReports(ctx context.Context) {
	w := &agyReportWatcher{
		reported: map[string]bool{},
		done:     make(chan struct{}),
	}
	e.agyReports = w

	wake := make(chan struct{}, 1)
	ping := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	sockPath := agy.ReportSocketPath()
	var ln net.Listener
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		log.Printf("agy reports: socket directory was not made: %v", err)
	} else {
		_ = os.Remove(sockPath)
		if l, err := net.Listen("unix", sockPath); err != nil {
			log.Printf("agy reports: socket %s unavailable (%v); draining spool periodically", sockPath, err)
		} else {
			_ = os.Chmod(sockPath, 0o600)
			ln = l
			go func() {
				<-ctx.Done()
				_ = ln.Close()
				_ = os.Remove(sockPath)
			}()
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					_ = conn.Close()
					ping()
				}
			}()
		}
	}

	go func() {
		defer close(w.done)
		tick := time.NewTicker(agyReportSweep)
		defer tick.Stop()
		e.drainAgyReports(ctx, w)
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				e.drainAgyReports(ctx, w)
			case <-tick.C:
				e.drainAgyReports(ctx, w)
			}
		}
	}()
}

// WaitAgyReports waits for the agy report worker started by StartAgyReports to
// stop after its context is cancelled.
func (e *Executor) WaitAgyReports() {
	if e.agyReports != nil {
		<-e.agyReports.done
	}
}

func (e *Executor) drainAgyReports(ctx context.Context, w *agyReportWatcher) {
	dir := agy.ReportsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		files = append(files, entry.Name())
	}
	slices.Sort(files)
	for _, name := range files {
		if ctx.Err() != nil {
			return
		}
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		_ = os.Remove(path)
		var r agy.TurnReport
		if err := json.Unmarshal(raw, &r); err != nil || r.Session == "" || r.Turn == "" {
			continue
		}
		key := r.Session + "/" + r.Turn
		w.mu.Lock()
		dup := w.reported[key]
		if !dup {
			w.reported[key] = true
		}
		w.mu.Unlock()
		if dup {
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, agyReportTimeout)
		if err := e.reportAgyTurn(wctx, r); err != nil {
			log.Printf("agy %s: report of turn %s to %s was not delivered: %v",
				r.Session, r.Turn, r.Owner.Name, err)
		}
		cancel()
	}
}

func agyReportBody(r agy.TurnReport) (string, error) {
	name := r.Name
	if name == "" {
		name = r.Session
	}
	body := fmt.Sprintf("Gemini helper %s ended turn %s: %s.", name, r.Turn, r.Status)
	if r.Error != "" {
		body += "\n" + r.Error
	}
	if r.Text != "" {
		body += "\n\n" + r.Text
	} else {
		body += "\nThe turn has no agent message."
	}
	if len(body) <= reportInlineMax {
		return body, nil
	}
	path := filepath.Join(filepath.Dir(stream.OpenedPath(r.Session)), "reports", r.Session,
		fmt.Sprintf("%x.txt", sha256.Sum256([]byte(r.Turn))))
	if err := stream.Keep(path, []byte(body)); err != nil {
		return "", fmt.Errorf("the full report could not be saved: %w", err)
	}
	return fmt.Sprintf("Gemini helper %s ended a turn: %s. Read the full report at %s",
		name, r.Status, path), nil
}

// reportAgyTurn delivers one finished turn of a Gemini helper to its opening
// parent (Claude stream, Codex daemon, or agy holder), waking a sleeping
// parent through the panel's letter path when no live process holds it.
func (e *Executor) reportAgyTurn(ctx context.Context, r agy.TurnReport) error {
	// Re-read the current opening owner so a parent that restarted via
	// PassOwners while the helper's turn ran receives the report on its new
	// conversation rather than losing it to the closed one.
	owner := stream.OwnerOf(r.Session)
	if owner.Conversation == "" {
		owner = r.Owner
	}
	if owner.Conversation == "" {
		return nil
	}
	if r.Name == "" {
		if sum, ok := agy.ByConversation(r.Session); ok && sum.Name != "" {
			r.Name = sum.Name
		} else if rec := stream.OpenedOf(r.Session); rec.Session != "" {
			r.Name = rec.Session
		}
	}
	body, err := agyReportBody(r)
	if err != nil {
		return err
	}
	from := r.Name
	if from == "" {
		from = r.Session
	}
	if !e.hasLiveParent(owner.Conversation) {
		h := session.Host{Panel: session.PanelURL()}
		return h.Report(ctx, action.HelperReport{Thread: r.Session, Parent: owner.Conversation}, body)
	}
	return e.deliverHelperReport(ctx, "Gemini", owner.Conversation, "", from, body)
}

func (e *Executor) hasLiveParent(conversation string) bool {
	if e.codex != nil {
		if _, held := e.codex.Thread(conversation); held {
			return true
		}
	}
	if sum, heldAgy := agy.ByConversation(conversation); heldAgy {
		return !agyFrozen(sum)
	}
	s, err := liveSessionOf(conversation)
	if err != nil {
		return false
	}
	return !streamFrozen(s)
}
