package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type peerKey struct{}

const (
	peerConvPrefix     = "peer:"
	peerContourPrefix  = "contour:"
	peerDefaultChars   = 8000
	peerDefaultPerHour = 60
	peerInboxWaitMax   = 60
	peerContactTTL     = 30 * 24 * time.Hour
	peerViaContact     = "wrote to you"
)

func peerConversation(name string) string {
	return peerConvPrefix + name
}

func peerNameOfConversation(conv string) (string, bool) {
	name, ok := strings.CutPrefix(conv, peerConvPrefix)
	return name, ok && name != ""
}

type peerConfig struct {
	To       []string `json:"to"`
	Inbox    bool     `json:"inbox"`
	MaxChars int      `json:"maxChars"`
	PerHour  int      `json:"perHour"`
	About    string   `json:"about"`
}

type peerPublic struct {
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
}

type peerSessionSummary struct {
	Name    string `json:"name"`
	Agent   string `json:"agent"`
	Contour string `json:"contour"`
	State   string `json:"state"`
	Title   string `json:"title,omitempty"`
	Via     string `json:"via,omitempty"`
}

type peerSessionRow struct {
	host.LiveSession
	Status   string `json:"status"`
	Sleeping bool   `json:"sleeping"`
	Contour  string `json:"-"`
}

type peerRateLimiter struct {
	mu      sync.Mutex
	perHour int
	hits    []time.Time
}

func newPeerRateLimiter(perHour int) *peerRateLimiter {
	return &peerRateLimiter{perHour: perHour}
}

func (l *peerRateLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	keep := l.hits[:0]
	for _, ts := range l.hits {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	l.hits = keep
	if len(l.hits) >= l.perHour {
		return false
	}
	l.hits = append(l.hits, now)
	return true
}

type peerEntry struct {
	Name      string
	Dir       string
	TokenPath string
	Config    peerConfig
	limiter   *peerRateLimiter
	srv       *http.Server
	ln        net.Listener
}

func (e *peerEntry) allows(row peerSessionRow) bool {
	for _, rule := range e.Config.To {
		if contour, ok := strings.CutPrefix(rule, peerContourPrefix); ok {
			if row.Contour != "" && row.Contour == contour {
				return true
			}
			continue
		}
		if row.MatchesName(rule) {
			return true
		}
	}
	return false
}

func (e *peerEntry) couldAllowName(target string) bool {
	for _, rule := range e.Config.To {
		if strings.HasPrefix(rule, peerContourPrefix) || rule == target {
			return true
		}
	}
	return false
}

type peerHub struct {
	byName  map[string]*peerEntry
	order   []*peerEntry
	mu      sync.Mutex
	waiters map[string]chan struct{}
}

func newPeerHub(entries []*peerEntry) *peerHub {
	h := &peerHub{
		byName:  make(map[string]*peerEntry, len(entries)),
		order:   make([]*peerEntry, 0, len(entries)),
		waiters: make(map[string]chan struct{}, len(entries)),
	}
	for _, e := range entries {
		h.byName[e.Name] = e
		h.order = append(h.order, e)
	}
	return h
}

func (h *peerHub) get(name string) (*peerEntry, bool) {
	if h == nil || name == "" {
		return nil, false
	}
	e, ok := h.byName[name]
	return e, ok
}

func (h *peerHub) hasInbox(name string) bool {
	e, ok := h.get(name)
	return ok && e.Config.Inbox
}

func (h *peerHub) inboxPeers() []peerPublic {
	out := make([]peerPublic, 0)
	if h == nil {
		return out
	}
	for _, e := range h.order {
		if e.Config.Inbox {
			out = append(out, peerPublic{Name: e.Name, About: e.Config.About})
		}
	}
	return out
}

func (h *peerHub) waitCh(name string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := h.waiters[name]
	if ch == nil {
		ch = make(chan struct{})
		h.waiters[name] = ch
	}
	return ch
}

func (h *peerHub) notify(name string) {
	if h == nil || name == "" {
		return
	}
	h.mu.Lock()
	ch := h.waiters[name]
	if ch != nil {
		close(ch)
		delete(h.waiters, name)
	}
	h.mu.Unlock()
}

func (h *peerHub) Close() {
	if h == nil {
		return
	}
	for _, e := range h.order {
		if e.srv != nil {
			_ = e.srv.Close()
		}
		if e.ln != nil {
			_ = e.ln.Close()
		}
	}
}

func (h *peerHub) Shutdown(ctx context.Context) {
	if h == nil {
		return
	}
	for _, e := range h.order {
		if e.srv != nil {
			_ = e.srv.Shutdown(ctx)
		}
	}
}

func (s *Server) peerNow() time.Time {
	if s.peerClock != nil {
		return s.peerClock()
	}
	return time.Now()
}

func (s *Server) peerHasInbox(conv string) bool {
	name, ok := peerNameOfConversation(conv)
	return ok && s.peers.hasInbox(name)
}

func (s *Server) startPeers(ctx context.Context, root string) (*peerHub, error) {
	hub, err := s.loadPeers(root)
	if err != nil {
		return nil, err
	}
	// Publish s.peers before accepting connections so HTTP handlers and
	// /api/host observe every configured peer immediately.
	s.peers = hub
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hub.Shutdown(shutCtx)
	}()
	for _, e := range hub.order {
		entry := e
		go func() {
			log.Printf("peer %s listening on %s (inbox=%v)", entry.Name, entry.ln.Addr(), entry.Config.Inbox)
			if err := entry.srv.Serve(entry.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("peer %s listener died: %v", entry.Name, err)
			}
		}()
	}
	return hub, nil
}

func (s *Server) loadPeers(root string) (*peerHub, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("peers directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("peers path %s is not a directory", root)
	}
	dirEntries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("peers directory: %w", err)
	}
	sortNames := make([]string, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") || !de.IsDir() {
			continue
		}
		sortNames = append(sortNames, name)
	}
	slices.Sort(sortNames)

	loaded := make([]*peerEntry, 0, len(sortNames))
	cleanup := func() {
		for _, e := range loaded {
			if e.ln != nil {
				_ = e.ln.Close()
			}
		}
	}
	for _, name := range sortNames {
		entry, err := s.openPeer(filepath.Join(root, name), name)
		if err != nil {
			cleanup()
			return nil, err
		}
		loaded = append(loaded, entry)
	}
	return newPeerHub(loaded), nil
}

func (s *Server) openPeer(dir, name string) (*peerEntry, error) {
	if err := action.ValidPeerName(name); err != nil {
		return nil, fmt.Errorf("peer %q: %w", name, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("peer %s directory: %w", name, err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, fmt.Errorf("peer %s directory must have mode 0700 and belong to the service uid", name)
	}

	cfg, err := readPeerConfig(filepath.Join(dir, "peer.json"))
	if err != nil {
		return nil, fmt.Errorf("peer %s config: %w", name, err)
	}
	tokenPath := filepath.Join(dir, "token")
	if _, err := readBearerToken(tokenPath, "peer "+name); err != nil {
		return nil, fmt.Errorf("peer %s token: %w", name, err)
	}

	sockPath := filepath.Join(dir, "sock")
	if sinfo, err := os.Lstat(sockPath); err == nil {
		if sinfo.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("peer %s socket path is occupied by a non-socket", name)
		}
		if err := os.Remove(sockPath); err != nil {
			return nil, fmt.Errorf("peer %s stale socket: %w", name, err)
		}
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("peer %s socket: %w", name, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("peer %s socket permissions: %w", name, err)
	}

	entry := &peerEntry{
		Name:      name,
		Dir:       dir,
		TokenPath: tokenPath,
		Config:    cfg,
		limiter:   newPeerRateLimiter(cfg.PerHour),
		ln:        ln,
	}
	// WriteTimeout stays 0 so GET /inbox?wait=60 long-poll requests do not time
	// out mid-wait at the net/http server layer.
	entry.srv = &http.Server{
		Handler:           s.peerHandler(entry),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	return entry, nil
}

func readPeerConfig(path string) (peerConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return peerConfig{}, err
	}
	defer f.Close()
	var cfg peerConfig
	dec := json.NewDecoder(io.LimitReader(f, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return peerConfig{}, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return peerConfig{}, errors.New("peer.json must hold a single JSON object")
	}
	if cfg.MaxChars == 0 {
		cfg.MaxChars = peerDefaultChars
	}
	if cfg.MaxChars < 1 || cfg.MaxChars > action.TextMax {
		return peerConfig{}, fmt.Errorf("maxChars must be between 1 and %d", action.TextMax)
	}
	if cfg.PerHour == 0 {
		cfg.PerHour = peerDefaultPerHour
	}
	if cfg.PerHour < 1 {
		return peerConfig{}, errors.New("perHour must be positive")
	}
	cfg.About = strings.TrimSpace(cfg.About)
	if cfg.About != "" {
		if strings.ContainsAny(cfg.About, "\r\n") {
			return peerConfig{}, errors.New("about must fit on one line")
		}
		if err := action.SafeText(cfg.About); err != nil {
			return peerConfig{}, fmt.Errorf("about: %w", err)
		}
		if utf8.RuneCountInString(cfg.About) > 200 {
			return peerConfig{}, errors.New("about must be at most 200 characters")
		}
	}
	cleanTo := make([]string, 0, len(cfg.To))
	for _, rawRule := range cfg.To {
		rule := strings.TrimSpace(rawRule)
		if rule == "" {
			return peerConfig{}, errors.New("to entries cannot be empty")
		}
		if contour, ok := strings.CutPrefix(rule, peerContourPrefix); ok {
			if contour == "" || strings.ContainsAny(contour, " \t\r\n") {
				return peerConfig{}, fmt.Errorf("invalid contour selector %q", rule)
			}
		} else if err := action.SafeTarget(rule); err != nil {
			return peerConfig{}, fmt.Errorf("invalid recipient rule %q: %w", rule, err)
		}
		cleanTo = append(cleanTo, rule)
	}
	cfg.To = cleanTo
	return cfg, nil
}

func (s *Server) peerHandler(entry *peerEntry) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := readBearerToken(entry.TokenPath, "peer "+entry.Name)
		if err != nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
				"code":  "token_unavailable",
				"error": fmt.Sprintf("peer %s token is unavailable", entry.Name),
			})
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]any{
				"code":  "unauthorized",
				"error": "a valid peer bearer token is required",
			})
			return
		}
		switch r.URL.Path {
		case "/sessions":
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				writeStatusJSON(w, http.StatusMethodNotAllowed, map[string]any{"code": "method_not_allowed", "error": "GET is required"})
				return
			}
			s.handlePeerSessions(w, r, entry)
		case "/letter":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				writeStatusJSON(w, http.StatusMethodNotAllowed, map[string]any{"code": "method_not_allowed", "error": "POST is required"})
				return
			}
			s.handlePeerLetter(w, r, entry)
		case "/inbox":
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				writeStatusJSON(w, http.StatusMethodNotAllowed, map[string]any{"code": "method_not_allowed", "error": "GET is required"})
				return
			}
			s.handlePeerInbox(w, r, entry)
		case "/inbox/ack":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				writeStatusJSON(w, http.StatusMethodNotAllowed, map[string]any{"code": "method_not_allowed", "error": "POST is required"})
				return
			}
			s.handlePeerInboxAck(w, r, entry)
		default:
			writeStatusJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "error": "unknown peer endpoint"})
		}
	})
}

func (s *Server) handlePeerSessions(w http.ResponseWriter, r *http.Request, entry *peerEntry) {
	rows, err := s.peerSessions(r.Context())
	if err != nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "host_unavailable", "error": err.Error()})
		return
	}
	contacts, err := s.peerContacts(r.Context(), entry)
	if err != nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "db_unavailable", "error": err.Error()})
		return
	}
	out := make([]peerSessionSummary, 0)
	for _, row := range rows {
		via := ""
		if !entry.allows(row) {
			if !rowInContacts(row, contacts) {
				continue
			}
			via = peerViaContact
		}
		agent := row.Agent
		if agent == "" {
			agent = schema.AgentClaude
		}
		name := row.Name
		title := ""
		if agent == schema.AgentCodex && row.Title != "" {
			name = row.Title
			title = row.Name
		} else if agent == schema.AgentAgy && row.Title != "" && row.Title != row.Name {
			title = row.Title
		}
		state := "live"
		if row.Sleeping {
			state = "sleeping"
		} else if row.Status != "" {
			state = row.Status
		}
		out = append(out, peerSessionSummary{
			Name:    name,
			Agent:   agent,
			Contour: row.Contour,
			State:   state,
			Title:   title,
			Via:     via,
		})
	}
	writeJSON(w, map[string]any{"sessions": out})
}

func (s *Server) handlePeerLetter(w http.ResponseWriter, r *http.Request, entry *peerEntry) {
	var body struct {
		To      string `json:"to"`
		Text    string `json:"text"`
		Expects string `json:"expects"`
		Due     *int   `json:"due"`
		Subject string `json:"subject"`
		Re      string `json:"re"`
		Outcome string `json:"outcome"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, actionBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"code":  "text_too_long",
				"error": "the letter exceeds the maximum request size",
			})
			return
		}
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "bad_request",
			"error": "the request body is not valid JSON for a peer letter",
		})
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "bad_request",
			"error": "one request is required",
		})
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "bad_request",
			"error": "letter text is required",
		})
		return
	}
	if utf8.RuneCountInString(body.Text) > entry.Config.MaxChars {
		writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"code":  "text_too_long",
			"error": fmt.Sprintf("letter text exceeds peer limit of %d characters", entry.Config.MaxChars),
		})
		return
	}
	if body.Re == "" {
		if strings.TrimSpace(body.To) == "" {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{
				"code":  "bad_request",
				"error": "recipient to is required",
			})
			return
		}
		if status, code, msg := s.checkPeerTarget(r.Context(), entry, body.To); status != 0 {
			writeStatusJSON(w, status, map[string]any{"code": code, "error": msg})
			return
		}
	}
	if !entry.limiter.allow(s.peerNow()) {
		writeStatusJSON(w, http.StatusTooManyRequests, map[string]any{
			"code":  "rate_limited",
			"error": fmt.Sprintf("peer %s exceeded %d letters per hour", entry.Name, entry.Config.PerHour),
		})
		return
	}

	params := map[string]any{"text": body.Text}
	if body.Expects != "" {
		params["expects"] = body.Expects
	}
	if body.Due != nil {
		params["due"] = *body.Due
	}
	if body.Subject != "" {
		params["subject"] = body.Subject
	}
	if body.Re != "" {
		params["re"] = body.Re
	}
	if body.Outcome != "" {
		params["outcome"] = body.Outcome
	}

	raw, _ := json.Marshal(map[string]any{
		"kind":   action.SessionLetter,
		"target": body.To,
		"params": params,
	})
	inner := r.Clone(context.WithValue(r.Context(), peerKey{}, entry))
	inner.Body = io.NopCloser(bytes.NewReader(raw))
	s.runAction(w, inner, false)
}

func (s *Server) handlePeerInbox(w http.ResponseWriter, r *http.Request, entry *peerEntry) {
	if !entry.Config.Inbox {
		writeStatusJSON(w, http.StatusForbidden, map[string]any{
			"code":  "inbox_disabled",
			"error": fmt.Sprintf("peer %s does not accept an inbox", entry.Name),
		})
		return
	}
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":  "db_unavailable",
			"error": "peer inbox requires the database",
		})
		return
	}
	waitSec := 0
	if rawWait := strings.TrimSpace(r.URL.Query().Get("wait")); rawWait != "" {
		parsed, err := strconv.Atoi(rawWait)
		if err != nil || parsed < 0 || parsed > peerInboxWaitMax {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{
				"code":  "bad_request",
				"error": fmt.Sprintf("wait must be an integer between 0 and %d", peerInboxWaitMax),
			})
			return
		}
		waitSec = parsed
	}

	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	for {
		// Subscribe before querying the DB so any message inserted while this
		// query runs closes ch immediately and triggers an instant re-read.
		ch := s.peers.waitCh(entry.Name)
		msgs, err := s.db.PeerInbox(r.Context(), entry.Name, 100)
		if err != nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
				"code":  "db_unavailable",
				"error": err.Error(),
			})
			return
		}
		if len(msgs) > 0 || waitSec == 0 {
			writeJSON(w, map[string]any{"messages": msgs})
			return
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			writeJSON(w, map[string]any{"messages": msgs})
			return
		}
		timer := time.NewTimer(rem)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-ch:
			timer.Stop()
		case <-timer.C:
			msgs, err := s.db.PeerInbox(r.Context(), entry.Name, 100)
			if err != nil {
				writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
					"code":  "db_unavailable",
					"error": err.Error(),
				})
				return
			}
			writeJSON(w, map[string]any{"messages": msgs})
			return
		}
	}
}

func (s *Server) handlePeerInboxAck(w http.ResponseWriter, r *http.Request, entry *peerEntry) {
	if !entry.Config.Inbox {
		writeStatusJSON(w, http.StatusForbidden, map[string]any{
			"code":  "inbox_disabled",
			"error": fmt.Sprintf("peer %s does not accept an inbox", entry.Name),
		})
		return
	}
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":  "db_unavailable",
			"error": "peer inbox requires the database",
		})
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, actionBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "bad_request",
			"error": "ids list is required",
		})
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "bad_request",
			"error": "one request is required",
		})
		return
	}
	for _, id := range body.IDs {
		if id <= 0 {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{
				"code":  "bad_request",
				"error": "message ids must be positive integers",
			})
			return
		}
	}
	acked, err := s.db.AckPeerInbox(r.Context(), entry.Name, body.IDs)
	if err != nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":  "db_unavailable",
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "acked": acked})
}

func rowInContacts(row peerSessionRow, contacts map[string]bool) bool {
	if len(contacts) == 0 {
		return false
	}
	if contacts[row.Name] {
		return true
	}
	if (row.Agent == schema.AgentCodex || row.Agent == schema.AgentAgy) && row.Title != "" && contacts[row.Title] {
		return true
	}
	return false
}

func (s *Server) peerContacts(ctx context.Context, entry *peerEntry) (map[string]bool, error) {
	if !entry.Config.Inbox || s.db == nil {
		return nil, nil
	}
	return s.db.PeerContacts(ctx, entry.Name, s.peerNow().Add(-peerContactTTL))
}

func (s *Server) checkPeerTarget(ctx context.Context, entry *peerEntry, target string) (int, string, string) {
	rows, err := s.peerSessions(ctx)
	if err != nil {
		return http.StatusServiceUnavailable, "host_unavailable", err.Error()
	}
	contacts, err := s.peerContacts(ctx, entry)
	if err != nil {
		return http.StatusServiceUnavailable, "db_unavailable", err.Error()
	}
	allowedRow := func(row peerSessionRow) bool {
		return entry.allows(row) || rowInContacts(row, contacts)
	}
	var matches []peerSessionRow
	var allowed int
	for _, row := range rows {
		if !row.MatchesName(target) {
			continue
		}
		matches = append(matches, row)
		if allowedRow(row) {
			allowed++
		}
	}
	if len(matches) == 0 {
		if entry.couldAllowName(target) || contacts[target] {
			return http.StatusNotFound, action.SessionNotFound, fmt.Sprintf("session %s is closed or not found — not delivered", target)
		}
		return http.StatusForbidden, "recipient_not_allowed", fmt.Sprintf("peer %s is not allowed to write to %s", entry.Name, target)
	}
	if len(matches) > 1 {
		if allowed == 0 {
			return http.StatusForbidden, "recipient_not_allowed", fmt.Sprintf("peer %s is not allowed to write to %s", entry.Name, target)
		}
		return http.StatusConflict, action.SessionAmbiguous, fmt.Sprintf("session name %s matches more than one session", target)
	}
	if !allowedRow(matches[0]) {
		return http.StatusForbidden, "recipient_not_allowed", fmt.Sprintf("peer %s is not allowed to write to %s", entry.Name, target)
	}
	return 0, "", ""
}

// checkPeerSession checks only session liveness and uniqueness for claim replies,
// because a claim addressed to the peer authorizes replying regardless of `to`
// rules or contact expiry.
func (s *Server) checkPeerSession(ctx context.Context, target string) (int, string, string) {
	rows, err := s.peerSessions(ctx)
	if err != nil {
		return http.StatusServiceUnavailable, "host_unavailable", err.Error()
	}
	var matches int
	for _, row := range rows {
		if row.MatchesName(target) {
			matches++
		}
	}
	if matches == 0 {
		return http.StatusNotFound, action.SessionNotFound, fmt.Sprintf("session %s is closed or not found — not delivered", target)
	}
	if matches > 1 {
		return http.StatusConflict, action.SessionAmbiguous, fmt.Sprintf("session name %s matches more than one session", target)
	}
	return 0, "", ""
}

func (s *Server) peerSessions(ctx context.Context) ([]peerSessionRow, error) {
	if s.host == nil {
		return nil, errors.New("host snapshot is unavailable")
	}
	raw, err := s.host.JSON()
	if err != nil {
		return nil, err
	}
	raw, err = s.sessionsPaused(ctx, raw)
	if err != nil {
		return nil, err
	}
	var snap struct {
		Sessions []peerSessionRow `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	profiles, ids, byID, worktrees, roots := s.contourLookup(ctx)
	out := make([]peerSessionRow, 0, len(snap.Sessions))
	for _, row := range snap.Sessions {
		if row.Name == "" || row.Transport == "bg" {
			continue
		}
		if row.Outside && (row.Agent == schema.AgentCodex || row.Agent == schema.AgentAgy) {
			continue
		}
		row.Contour = resolveSessionContour(row.LiveSession, profiles, ids, byID, worktrees, roots)
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) contourLookup(ctx context.Context) ([]store.Profile, contourIDs, map[int]string, map[string]string, []string) {
	if s.db == nil {
		return nil, contourIDs{}, nil, nil, nil
	}
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		return nil, contourIDs{}, nil, nil, nil
	}
	ids := contourIDsOf(profiles)
	byID := make(map[int]string, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p.Name
	}
	return profiles, ids, byID, s.worktrees(), s.db.ProjectRoots()
}

func resolveSessionContour(row host.LiveSession, profiles []store.Profile, ids contourIDs, byID map[int]string, worktrees map[string]string, roots []string) string {
	dirs := []string{row.ConfigDir, row.AgyHome, row.CodexHome}
	if row.Account != nil {
		dirs = append(dirs, row.Account.ConfigDir, row.Account.CodexHome)
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if len(byID) > 0 {
			if id := ids.of(dir); id != 0 && byID[id] != "" {
				return byID[id]
			}
		}
		if contour, _, _, ok := contourhome.Parse(dir); ok && contour != "" {
			return contour
		}
	}
	if row.Profile != "" {
		return row.Profile
	}
	if len(profiles) > 0 && row.CWD != "" {
		if proj, ok := projectAt(profiles, row.CWD, worktrees, roots); ok && proj.profile.Name != "" {
			return proj.profile.Name
		}
	}
	if row.Account != nil && row.Account.Profile != "" {
		return row.Account.Profile
	}
	return ""
}

func (s *Server) sessionsPeers(payload []byte) []byte {
	spliced, err := spliceField(payload, "peers", s.peers.inboxPeers())
	if err != nil {
		log.Printf("peer list: %v", err)
		return payload
	}
	return spliced
}

func (s *Server) enqueuePeerMessage(ctx context.Context, entry store.PeerInboxEntry) (int64, error) {
	id, err := s.db.EnqueuePeerInbox(ctx, entry)
	if err == nil && id > 0 {
		s.peers.notify(entry.Peer)
	}
	return id, err
}

func (s *Server) deliverToPeerInbox(w http.ResponseWriter, r *http.Request, peer *peerEntry, params map[string]any) {
	if !peer.Config.Inbox {
		writeStatusJSON(w, http.StatusForbidden, map[string]any{
			"code":  "inbox_disabled",
			"error": fmt.Sprintf("external agent %s has no inbox", peer.Name),
		})
		return
	}
	if s.db == nil {
		http.Error(w, "peer inbox requires the database", http.StatusServiceUnavailable)
		return
	}
	text, _ := params["text"].(string)
	from, _ := params["from"].(string)
	req := action.Request{
		ID:     "form",
		Kind:   action.SessionLetter,
		Target: peer.Name,
		From:   from,
		Text:   text,
	}
	var codexHome, codexDir string
	if sender, ok := params["fromCodex"].(map[string]any); ok {
		codexHome, _ = sender["home"].(string)
		codexDir, _ = sender["dir"].(string)
		req.FromCodex = &action.CodexSender{Home: codexHome, Dir: codexDir}
	}
	if mail, ok := r.Context().Value(claimMail{}).(claimMail); ok && mail.ID != "" {
		req.Claim = mail.ID
	}
	if err := req.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var sender host.LiveSession
	var hasLive bool
	if s.host != nil {
		sender, hasLive = s.host.LiveSessionOf(from)
	}
	if !hasLive && req.FromCodex == nil {
		http.Error(w, "the letter has no live sender", http.StatusConflict)
		return
	}

	fromName := sender.Name
	profiles, ids, byID, worktrees, roots := s.contourLookup(r.Context())
	var contourName, projectName string
	if hasLive {
		contourName = resolveSessionContour(sender, profiles, ids, byID, worktrees, roots)
		if len(profiles) > 0 && sender.CWD != "" {
			if proj, ok := projectAt(profiles, sender.CWD, worktrees, roots); ok {
				projectName = proj.project.Name
				if contourName == "" {
					contourName = proj.profile.Name
				}
			}
		}
	} else {
		fromName = codex.SessionName(from)
		contourName = contours.CodexContour(codexHome)
		if id := ids.of(codexHome); id != 0 && byID[id] != "" {
			contourName = byID[id]
		}
		if len(profiles) > 0 && codexDir != "" {
			if proj, ok := projectAt(profiles, codexDir, worktrees, roots); ok {
				projectName = proj.project.Name
				if contourName == "" {
					contourName = proj.profile.Name
				}
			}
		}
	}

	entry := store.PeerInboxEntry{
		Peer:          peer.Name,
		From:          fromName,
		Contour:       contourName,
		Project:       projectName,
		Text:          text,
		RecordContact: true,
		ContactAt:     s.peerNow(),
	}
	logParams := map[string]any{
		"chars": len([]rune(text)),
		"from":  from,
		"peer":  peer.Name,
	}
	if mail, ok := r.Context().Value(claimMail{}).(claimMail); ok && mail.ID != "" {
		if mail.RawText != "" {
			entry.Text = mail.RawText
			logParams["chars"] = len([]rune(mail.RawText))
		}
		entry.Subject = mail.Subject
		if mail.Re != "" {
			entry.Re = mail.Re
			entry.Outcome = mail.Outcome
		} else {
			entry.Claim = mail.ID
			entry.Expects = mail.Expects
			entry.Due = mail.Due
		}
		logParams["claim"] = mail.ID
	}

	journalID, err := s.logActionAttempt(r, string(action.SessionLetter), peer.Name, logParams)
	var logged bool
	if err != nil {
		log.Printf("action log: %v", err)
	} else {
		logged = true
	}

	_, enqErr := s.enqueuePeerMessage(context.WithoutCancel(r.Context()), entry)
	detail := "Queued for " + peer.Name
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: detail}
	if enqErr != nil {
		outcome.Result, outcome.Error, outcome.Detail = store.ActionFailed, enqErr.Error(), ""
	}
	if logged {
		if logErr := s.db.LogResult(context.WithoutCancel(r.Context()), journalID, outcome); logErr != nil {
			log.Printf("action log, outcome: %v", logErr)
		}
	}
	if enqErr != nil {
		actError(w, enqErr)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "detail": detail, "logged": logged})
}
