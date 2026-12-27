package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/docker"
	"aacpanel/internal/store"
)

func (s *Server) apiHost(w http.ResponseWriter, r *http.Request) {
	s.noteViewing(r)

	payload, err := s.hostSnapshot(r.Context())
	if err != nil {
		log.Printf("host state: %v", err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(payload)
}

func (s *Server) noteViewing(r *http.Request) {
	if s.db == nil {
		return
	}
	device := s.auth.CurrentDevice(r)
	if device <= 0 {
		return
	}
	views := s.db.SessionViews()
	s.recordViewing(r.Context(), "device", device, r.URL.Query().Get("viewing"), func(ctx context.Context, name string) error {
		if name == "" {
			return views.Forget(ctx, device)
		}
		return views.Mark(ctx, device, name)
	})
}

func (s *Server) notePeerViewing(r *http.Request) {
	if s.db == nil || !r.URL.Query().Has("viewing") {
		return
	}
	key, ok := peerKeyFromContext(r.Context())
	if !ok || key.ID <= 0 {
		return
	}
	views := s.db.SessionViews()
	s.recordViewing(r.Context(), "peer key", key.ID, r.URL.Query().Get("viewing"), func(ctx context.Context, name string) error {
		if name == "" {
			return views.ForgetPeer(ctx, key.ID)
		}
		return views.MarkPeer(ctx, key.ID, name)
	})
}

func (s *Server) recordViewing(parent context.Context, kind string, id int64, rawName string, save func(context.Context, string) error) {
	ctx, cancel := context.WithTimeout(parent, viewingTimeout)
	defer cancel()

	name := strings.TrimSpace(rawName)
	if err := save(ctx, name); err != nil {
		log.Printf("viewing mark of %s %d: %v", kind, id, err)
	}
	if name == "" {
		return
	}
	// The person has the session on screen: its calls are seen on every
	// device, since it is the person who was called, not the device.
	conversation := ""
	if s.host != nil {
		if live, ok := s.host.LiveSession(name); ok {
			conversation = live.SessionID
		}
	}
	if err := s.db.SeeCalls(ctx, name, conversation); err != nil {
		log.Printf("the calls of %s are not marked seen: %v", name, err)
	}
	// Every poll with the conversation on screen moves the mark on, so a
	// turn that ends while the person looks is seen by the next poll.
	if conversation == "" {
		return
	}
	if err := s.db.SessionSeen().Mark(ctx, conversation); err != nil {
		log.Printf("%s is not marked seen: %v", name, err)
	}
}

const viewingTimeout = 3 * time.Second

const (
	procsOK      = "ok"
	procsUnknown = "unknown"
)

type procRow struct {
	PID    int     `json:"pid"`
	Cmd    string  `json:"cmd"`
	User   string  `json:"user,omitempty"`
	CPUPct float64 `json:"cpuPct"`
	RSS    int64   `json:"rss"`
	MemPct float64 `json:"memPct"`
	// Container is the container the process runs in: its id from the agent,
	// its name once the service has looked it up.
	Container string `json:"container,omitempty"`
}

type procsReply struct {
	State string    `json:"state"`
	At    int64     `json:"at,omitempty"`
	Total int       `json:"total,omitempty"`
	Items []procRow `json:"items,omitempty"`
}

func procsReport(raw []byte) procsReply {
	var snapshot struct {
		Procs *struct {
			At    int64     `json:"at"`
			Total int       `json:"total"`
			Items []procRow `json:"items"`
		} `json:"procs"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.Procs == nil {
		return procsReply{State: procsUnknown}
	}
	p := snapshot.Procs
	out := procsReply{State: procsOK, At: p.At, Total: p.Total, Items: []procRow{}}
	for _, row := range p.Items {
		if row.PID <= 0 || row.Cmd == "" {
			continue
		}
		out.Items = append(out.Items, row)
	}
	return out
}

func (s *Server) apiProcs(w http.ResponseWriter, r *http.Request) {
	if s.host == nil {
		writeJSON(w, procsReply{State: procsUnknown})
		return
	}
	raw, err := s.host.Raw()
	if err != nil {
		log.Printf("host processes: %v", err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	out := procsReport(raw)
	if s.docker != nil && anyContainer(out.Items) {
		if tree, err := s.docker.Tree(r.Context(), nil); err == nil {
			nameContainers(out.Items, containerNames(tree))
		}
	}
	writeJSON(w, out)
}

func anyContainer(rows []procRow) bool {
	for _, row := range rows {
		if row.Container != "" {
			return true
		}
	}
	return false
}

func containerNames(tree *docker.Tree) map[string]string {
	names := map[string]string{}
	for _, stack := range tree.Stacks {
		for _, c := range stack.Containers {
			names[c.ID] = c.Name
		}
	}
	return names
}

// nameContainers puts the name of its container on each process that runs in
// one: the container stands in the same list under that name, and a reader
// seeing two names counts two consumers. A container the listing does not
// know keeps the short form of its id.
func nameContainers(rows []procRow, names map[string]string) {
	for i, row := range rows {
		if row.Container == "" {
			continue
		}
		if name := names[row.Container]; name != "" {
			rows[i].Container = name
		} else if len(row.Container) > 12 {
			rows[i].Container = row.Container[:12]
		}
	}
}

func (s *Server) apiFaults(w http.ResponseWriter, r *http.Request) {
	if s.writer == nil {
		writeJSON(w, map[string]any{"recording": false, "reason": "history is off: AACP_DB_DSN is not set"})
		return
	}
	faults := s.writer.SnapshotFaults()
	if faults == nil {
		faults = []store.SnapshotFault{}
	}
	writeJSON(w, map[string]any{
		"recording": true,
		"queued":    s.writer.Queued(),
		"faults":    faults,
	})
}
