package stream

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/action"
)

type pendingKind string

const (
	pendingMessage pendingKind = "message"
	pendingLetter  pendingKind = "letter"
)

type pendingItem struct {
	Kind       pendingKind `json:"kind"`
	UUID       string      `json:"uuid"`
	Text       string      `json:"text"`
	PeerFrom   string      `json:"peerFrom,omitempty"`
	Unasserted bool        `json:"unasserted,omitempty"`
	Since      time.Time   `json:"since,omitempty"`
}

type pendingInput struct {
	Items []pendingItem `json:"items,omitempty"`
}

// PendingPath keeps undelivered queued human messages and peer letters for a
// conversation across holder replacement and host reboot. It lives under
// keptDir() rather than the tmpfs runtime directory, and never enters Summary.
func PendingPath(sessionID string) string {
	if !uuidLike(sessionID) {
		return ""
	}
	return filepath.Join(keptDir(), "stream-pending", sessionID+".json")
}

// ClearPending removes any persisted pending input for sessionID.
func ClearPending(sessionID string) {
	if path := PendingPath(sessionID); path != "" {
		_ = os.Remove(path)
	}
}

func writePrivateAtomic(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func letterOrigin(peerFrom string, unasserted bool, mode string, argv []string) (from, class string) {
	if unasserted {
		if peerFrom == "" {
			peerFrom = "unknown"
		}
		return peerFrom, ""
	}
	return "", peerClass(mode, argv)
}

func (h *Holder) removeQueuedLocked(id string) {
	if id == "" {
		return
	}
	for i, q := range h.state.Queue {
		if q.UUID == id {
			h.state.Queue = append(h.state.Queue[:i], h.state.Queue[i+1:]...)
			return
		}
	}
}

func (h *Holder) removePendingLocked(id string) bool {
	if id == "" {
		return false
	}
	for i, item := range h.pending {
		if item.UUID == id {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			return true
		}
	}
	return false
}

func (h *Holder) hasPendingLocked(id string) bool {
	for _, item := range h.pending {
		if item.UUID == id {
			return true
		}
	}
	return false
}

func (h *Holder) dropPendingItem(id string) bool {
	if id == "" {
		return false
	}
	h.mu.Lock()
	dropped := h.removePendingLocked(id)
	h.mu.Unlock()
	if dropped {
		h.syncPending()
	}
	return dropped
}

func (h *Holder) loadPending(fromSID string) {
	path := PendingPath(fromSID)
	if path == "" {
		return
	}
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			h.logf("pending input %s was not read: %v", path, err)
		}
		return
	}
	var p pendingInput
	if err := json.Unmarshal(raw, &p); err != nil {
		h.logf("pending input %s did not parse, dropping: %v", path, err)
		_ = os.Remove(path)
		return
	}

	items := make([]pendingItem, 0, len(p.Items))
	queue := make([]Queued, 0, len(p.Items))
	for _, item := range p.Items {
		if strings.TrimSpace(item.Text) == "" {
			continue
		}
		if item.Kind != pendingMessage && item.Kind != pendingLetter {
			continue
		}
		if !uuidLike(item.UUID) {
			item.UUID = newUUID()
		}
		if item.Since.IsZero() {
			item.Since = time.Now()
		}
		items = append(items, item)
		if item.Kind == pendingMessage && !action.IsPanelMessage(item.Text) {
			queue = append(queue, Queued{UUID: item.UUID, Text: item.Text, Since: item.Since})
		}
	}
	h.pendingFile = path
	h.pendingBody = string(raw)
	if len(items) == 0 {
		if err := os.Remove(path); err == nil || os.IsNotExist(err) {
			h.pendingFile = ""
			h.pendingBody = ""
		}
		return
	}

	h.mu.Lock()
	h.pending = append(h.pending, items...)
	h.state.Queue = append(h.state.Queue, queue...)
	curSID := h.state.SessionID
	h.mu.Unlock()
	if curSID != "" && curSID != fromSID {
		h.logf("restored %d pending item(s) from session %s into %s", len(items), fromSID, curSID)
	} else {
		h.logf("restored %d pending item(s) for session %s", len(items), fromSID)
	}
}

func (h *Holder) syncPending() {
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()

	h.mu.Lock()
	sid := h.state.SessionID
	drop := h.dropPendingOnExit
	items := slices.Clone(h.pending)
	h.mu.Unlock()

	path := PendingPath(sid)
	if drop || len(items) == 0 {
		prevFile := h.pendingFile
		if prevFile != "" {
			if err := os.Remove(prevFile); err == nil || os.IsNotExist(err) {
				h.pendingFile = ""
				h.pendingBody = ""
			} else {
				h.logf("pending file %s was not removed: %v", prevFile, err)
			}
		}
		if drop && path != "" && path != prevFile {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				h.logf("pending file %s was not removed: %v", path, err)
			}
		}
		return
	}
	if path == "" {
		return
	}
	body, err := json.Marshal(pendingInput{Items: items})
	if err != nil {
		h.logf("pending input was not serialized: %v", err)
		return
	}
	if h.pendingFile == path && h.pendingBody == string(body) {
		return
	}
	oldFile := h.pendingFile
	if err := writePrivateAtomic(path, body); err != nil {
		h.logf("pending input was not written to %s: %v", path, err)
		return
	}
	h.pendingFile = path
	h.pendingBody = string(body)
	if oldFile != "" && oldFile != path {
		if err := os.Remove(oldFile); err != nil && !os.IsNotExist(err) {
			h.logf("previous pending file %s was not removed: %v", oldFile, err)
		}
	}
}

// replayPendingLocked re-sends undelivered messages and letters restored at
// startup in order after any restart opening message. Caller holds h.sendMu.
func (h *Holder) replayPendingLocked() {
	h.mu.Lock()
	items := slices.Clone(h.pending)
	h.mu.Unlock()

	for _, item := range items {
		h.mu.Lock()
		stillThere := !h.dropPendingOnExit && h.hasPendingLocked(item.UUID)
		sid := h.state.SessionID
		if sid == "" {
			sid = h.spec.SessionID
		}
		mode := h.state.Mode
		if stillThere && item.Kind == pendingMessage {
			h.state.Busy = true
		}
		h.mu.Unlock()
		if !stillThere {
			continue
		}

		var msg map[string]any
		switch item.Kind {
		case pendingMessage:
			msg = map[string]any{
				"type": "user", "session_id": sid, "parent_tool_use_id": nil, "uuid": item.UUID,
				"message": map[string]any{"role": "user", "content": item.Text},
			}
		case pendingLetter:
			from, class := letterOrigin(item.PeerFrom, item.Unasserted, mode, h.spec.Argv)
			msg = letterMessage(sid, item.UUID, item.Text, from, class)
		default:
			continue
		}
		if err := h.write(msg); err != nil {
			h.logf("pending %s %s was not replayed: %v", item.Kind, item.UUID, err)
			break
		}
		if item.Kind == pendingMessage {
			h.picked(item.Text)
		}
		h.mu.Lock()
		h.state.Said = true
		h.mu.Unlock()
	}
}
