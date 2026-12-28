package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aacpanel/internal/auth"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

const (
	peerEventsRoute       = "GET /peer/v1/events"
	peerEventsMaxBatch    = 100
	peerEventsWaitDefault = 25 * time.Second
	peerEventsMinGap      = time.Second
	peerEventsMargin      = 10 * time.Second
	peerEventsBodyMax     = 1 << 20
	peerEventsRetryMin    = 5 * time.Second
	peerEventsRetryMax    = time.Minute
	peerEventsStaleSec    = 300
	peerEventsRateCap     = 30
	peerEventsRateWindow  = time.Minute
	peerOfflineAfter      = 3 * time.Minute
	peerOutboxTimeout     = 3 * time.Second

	peerEventTitleMax   = 200
	peerEventBodyMax    = 500
	peerEventTagMax     = 160
	peerEventSessionMax = 128
	peerEventKeyMax     = 64
	peerEventStackMax   = 128
	peerEventNameMax    = 120
	peerEventContoursN  = 32
)

var (
	contourKeyRE   = regexp.MustCompile(`^contour:([1-9]\d*)$`)
	remotePrefixRE = regexp.MustCompile(`^[1-9]\d*~`)
)

type peerEventSignal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (sig *peerEventSignal) waitCh() <-chan struct{} {
	sig.mu.Lock()
	defer sig.mu.Unlock()
	if sig.ch == nil {
		sig.ch = make(chan struct{})
	}
	return sig.ch
}

func (sig *peerEventSignal) notify() {
	sig.mu.Lock()
	ch := sig.ch
	sig.ch = nil
	sig.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *Server) now() time.Time {
	if s.peerClock != nil {
		return s.peerClock()
	}
	return time.Now()
}

func (m *nodeMonitor) eventWaitDur() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.eventWait > 0 {
		return m.eventWait
	}
	return peerEventsWaitDefault
}

func (m *nodeMonitor) minEventGap() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.eventMinGap > 0 {
		return m.eventMinGap
	}
	return peerEventsMinGap
}

func (m *nodeMonitor) noteBack(id int64, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastBack == nil {
		m.lastBack = map[int64]time.Time{}
	}
	m.lastBack[id] = at
}

func (m *nodeMonitor) hadRecentBack(id int64, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.lastBack[id]
	if !ok {
		return false
	}
	win := m.staleEventSec
	if win <= 0 {
		win = peerEventsStaleSec
	}
	return now.Sub(t) < time.Duration(win)*time.Second
}

func (m *nodeMonitor) retryBounds() (time.Duration, time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lo, hi := m.eventRetryMin, m.eventRetryMax
	if lo <= 0 {
		lo = peerEventsRetryMin
	}
	if hi <= 0 {
		hi = peerEventsRetryMax
	}
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

func (m *nodeMonitor) staleSec() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.staleEventSec > 0 {
		return m.staleEventSec
	}
	return peerEventsStaleSec
}

func (m *nodeMonitor) offlineThreshold() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.offlineAfter > 0 {
		return m.offlineAfter
	}
	return peerOfflineAfter
}

func nodeSupportsEvents(caps store.PeerNodeCapabilities) bool {
	return slices.Contains(caps.Routes, peerEventsRoute)
}

func shortDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func hasPathOrControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return true
		}
	}
	return false
}

func (s *Server) recordPeerOutbox(m notify.Message) {
	if m.Forwarded || m.PluginDefaultOff || m.Tag == "test" || s.db == nil || !s.db.Ready() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), peerOutboxTimeout)
	defer cancel()

	hasKey, err := s.db.HasActivePeerKey(ctx)
	if err != nil {
		log.Printf("peer outbox: %v", err)
		return
	}
	if !hasKey {
		return
	}
	ev, ok := s.sanitizePeerEvent(ctx, m)
	if !ok {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		log.Printf("peer outbox: marshal %q: %v", m.Tag, err)
		return
	}
	_, inserted, err := s.db.RecordPeerEvent(ctx, raw)
	if err != nil {
		log.Printf("peer outbox: %v", err)
		return
	}
	if inserted {
		s.peerEvents.notify()
	}
}

func (s *Server) sanitizePeerEvent(ctx context.Context, m notify.Message) (store.PeerEventMessage, bool) {
	kind := m.Kind
	if kind == "" {
		kind = notify.KindOf(m.Tag)
	}
	if m.PluginDefaultOff || !notify.ValidKind(kind) || kind == notify.KindNode {
		return store.PeerEventMessage{}, false
	}

	tag := m.Tag
	// Hide act IDs and upstream sign-in strings inside tags so no internal ID or
	// email leaves the node via the outbox.
	if m.Act != "" && strings.Contains(tag, m.Act) {
		tag = strings.ReplaceAll(tag, m.Act, shortDigest(m.Act))
	}
	if kind == notify.KindLimit && (strings.HasPrefix(tag, "limit:codex:") || strings.HasPrefix(tag, "limit:agy:")) {
		parts := strings.SplitN(tag, ":", 5)
		if len(parts) == 5 && parts[3] != "" && parts[3] != "host" {
			parts[3] = shortDigest(parts[3])
			tag = strings.Join(parts, ":")
		}
	}

	var src *store.PeerEventSource
	if m.Source.Contour != "" || len(m.Source.Contours) > 0 || m.Source.Stack != "" || m.Source.Service != "" || m.Source.Name != "" {
		var profiles []store.Profile
		if m.Source.Contour != "" || len(m.Source.Contours) > 0 {
			if list, err := s.db.Profiles(ctx); err == nil {
				profiles = list
			}
		}
		out := store.PeerEventSource{}
		cKey, cName := sanitizeContourKey(m.Source.Contour, profiles)
		out.Contour = cKey
		for _, raw := range m.Source.Contours {
			if k, _ := sanitizeContourKey(raw, profiles); k != "" && !slices.Contains(out.Contours, k) {
				out.Contours = append(out.Contours, k)
			}
		}
		if m.Source.Stack != "" && !hasPathOrControl(m.Source.Stack) {
			out.Stack = m.Source.Stack
		}
		if m.Source.Service != "" && !hasPathOrControl(m.Source.Service) {
			out.Service = m.Source.Service
		}
		switch kind {
		case notify.KindDone, notify.KindGone:
			if cName != "" && !hasPathOrControl(cName) {
				out.Name = cName
			}
		default:
			if m.Source.Name != "" && !hasPathOrControl(m.Source.Name) {
				out.Name = m.Source.Name
			} else if cName != "" && !hasPathOrControl(cName) {
				out.Name = cName
			}
		}
		if out.Contour != "" || len(out.Contours) > 0 || out.Stack != "" || out.Service != "" || out.Name != "" {
			src = &out
		}
	}

	return store.PeerEventMessage{
		Title:    m.Title,
		Body:     m.Body,
		Tag:      tag,
		Kind:     kind,
		Severity: string(m.Severity),
		Back:     m.Back,
		Session:  m.Session,
		Source:   src,
	}, true
}

func sanitizeContourKey(key string, profiles []store.Profile) (string, string) {
	if key == "" {
		return "", ""
	}
	if match := contourKeyRE.FindStringSubmatch(key); match != nil {
		id, _ := strconv.Atoi(match[1])
		for _, p := range profiles {
			if p.ID == id {
				return key, p.Name
			}
		}
		return key, ""
	}
	for _, p := range profiles {
		if ofContour(p, key) {
			return "contour:" + strconv.Itoa(p.ID), p.Name
		}
	}
	return "", ""
}

type peerEventItem struct {
	ID       int64                  `json:"id"`
	AgeSec   int64                  `json:"ageSec"`
	Title    string                 `json:"title"`
	Body     string                 `json:"body"`
	Tag      string                 `json:"tag"`
	Kind     string                 `json:"kind"`
	Severity string                 `json:"severity"`
	Back     bool                   `json:"back,omitempty"`
	Session  string                 `json:"session,omitempty"`
	Source   *store.PeerEventSource `json:"source,omitempty"`
}

type peerEventsReply struct {
	Head   int64           `json:"head"`
	Events []peerEventItem `json:"events"`
}

func (s *Server) apiPeerEvents(w http.ResponseWriter, r *http.Request) {
	key, _ := peerKeyFromContext(r.Context())
	q := r.URL.Query()
	hasAfter := q.Has("after")
	var after int64
	if hasAfter {
		n, err := strconv.ParseInt(strings.TrimSpace(q.Get("after")), 10, 64)
		if err != nil || n < 0 {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "after must be a non-negative integer"})
			return
		}
		after = n
	}
	var waitDur time.Duration
	if q.Has("wait") {
		secs, err := strconv.Atoi(strings.TrimSpace(q.Get("wait")))
		if err != nil || secs < 0 {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "wait must be a non-negative integer"})
			return
		}
		waitDur = min(time.Duration(secs)*time.Second, peerEventsWaitDefault)
	}

	if !hasAfter {
		head, err := s.db.PeerEventsHead(r.Context())
		if err != nil {
			historyError(w, err)
			return
		}
		writeNoStoreJSON(w, http.StatusOK, peerEventsReply{Head: head, Events: []peerEventItem{}})
		return
	}

	var deadline time.Time
	if waitDur > 0 {
		deadline = time.Now().Add(waitDur)
	}
	for {
		// Subscribe before querying so an event committed between the read and
		// select still wakes this request immediately without polling.
		ch := s.peerEvents.waitCh()
		head, rows, err := s.db.ListPeerEventsAfter(r.Context(), after, peerEventsMaxBatch)
		if err != nil {
			if r.Context().Err() != nil {
				s.writeCanceledPeerEvents(w, key.ID)
				return
			}
			historyError(w, err)
			return
		}
		if len(rows) > 0 || after > head || waitDur <= 0 {
			now := s.now()
			items := make([]peerEventItem, 0, len(rows))
			for _, row := range rows {
				age := int64(now.Sub(row.At).Seconds())
				if age < 0 {
					age = 0
				}
				items = append(items, peerEventItem{
					ID:       row.ID,
					AgeSec:   age,
					Title:    row.Message.Title,
					Body:     row.Message.Body,
					Tag:      row.Message.Tag,
					Kind:     row.Message.Kind,
					Severity: row.Message.Severity,
					Back:     row.Message.Back,
					Session:  row.Message.Session,
					Source:   row.Message.Source,
				})
			}
			writeNoStoreJSON(w, http.StatusOK, peerEventsReply{Head: head, Events: items})
			return
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			writeNoStoreJSON(w, http.StatusOK, peerEventsReply{Head: head, Events: []peerEventItem{}})
			return
		}
		timer := time.NewTimer(rem)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
			writeNoStoreJSON(w, http.StatusOK, peerEventsReply{Head: head, Events: []peerEventItem{}})
			return
		case <-r.Context().Done():
			timer.Stop()
			s.writeCanceledPeerEvents(w, key.ID)
			return
		}
	}
}

func (s *Server) writeCanceledPeerEvents(w http.ResponseWriter, keyID int64) {
	checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if active, err := s.db.PeerKeyActive(checkCtx, keyID); err == nil && !active {
		writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": auth.ErrNoPeerKey.Error()})
	}
}

func cleanText(raw string, maxRunes int, allowNewline bool) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if r == '\n' && allowNewline {
			b.WriteRune(r)
		} else if r < 0x20 || r == 0x7f {
			continue
		} else {
			b.WriteRune(r)
		}
		count++
		if count >= maxRunes {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func validPeerToken(s string, maxBytes int) bool {
	if s == "" || len(s) > maxBytes {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func sanitizePeerTag(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	tag := strings.TrimSpace(b.String())
	if tag == "" || len(tag) <= peerEventTagMax {
		return tag
	}
	suffix := ":" + shortDigest(tag)
	end := peerEventTagMax - len(suffix)
	for end > 0 && !utf8.RuneStart(tag[end]) {
		end--
	}
	return tag[:end] + suffix
}

func validPeerSessionName(nodeID int64, session string) bool {
	if session == "" || len(strconv.FormatInt(nodeID, 10))+1+len(session) > peerEventSessionMax {
		return false
	}
	if strings.HasPrefix(session, "~") || remotePrefixRE.MatchString(session) || strings.Contains(session, "..") {
		return false
	}
	for _, r := range session {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '?' || r == '&' || r == '#' {
			return false
		}
	}
	return true
}

func validPeerSourceKey(s string, maxBytes int) bool {
	if !validPeerToken(s, maxBytes) {
		return false
	}
	return !strings.ContainsAny(s, `/\~`)
}

func translatePeerEvent(nodeID int64, nodeName string, ev peerEventItem) (notify.Message, error) {
	if !notify.ValidKind(ev.Kind) || ev.Kind == notify.KindNode {
		return notify.Message{}, fmt.Errorf("invalid kind %q", ev.Kind)
	}
	sev := notify.Severity(ev.Severity)
	if sev != notify.Info && sev != notify.Warning && sev != notify.Critical {
		return notify.Message{}, fmt.Errorf("invalid severity %q", ev.Severity)
	}
	title := cleanText(ev.Title, peerEventTitleMax, false)
	body := cleanText(ev.Body, peerEventBodyMax, true)
	if title == "" || body == "" {
		return notify.Message{}, errors.New("empty title or body")
	}
	tag := sanitizePeerTag(ev.Tag)
	if tag == "" {
		return notify.Message{}, errors.New("empty tag")
	}
	pfx := strconv.FormatInt(nodeID, 10) + "~"
	label := strings.TrimSpace(nodeName)
	if label == "" {
		label = fmt.Sprintf("machine %d", nodeID)
	} else if utf8.RuneCountInString(label) > peerEventNameMax {
		label = cleanText(label, peerEventNameMax, false)
	}
	session := ""
	if ev.Session != "" {
		if validPeerSessionName(nodeID, ev.Session) {
			session = pfx + ev.Session
		} else {
			log.Printf("peer node %d (%s): ignoring invalid session %q on event %d", nodeID, label, ev.Session, ev.ID)
		}
	}

	var src notify.Source
	if ev.Source != nil {
		if validPeerSourceKey(ev.Source.Contour, peerEventKeyMax) {
			src.Contour = pfx + ev.Source.Contour
		}
		for _, c := range ev.Source.Contours {
			if len(src.Contours) >= peerEventContoursN {
				break
			}
			if validPeerSourceKey(c, peerEventKeyMax) {
				prefixed := pfx + c
				if !slices.Contains(src.Contours, prefixed) {
					src.Contours = append(src.Contours, prefixed)
				}
			}
		}
		if validPeerSourceKey(ev.Source.Stack, peerEventStackMax) {
			src.Stack = pfx + ev.Source.Stack
		}
		if validPeerSourceKey(ev.Source.Service, peerEventKeyMax) {
			src.Service = pfx + ev.Source.Service
		}
		if src.Contour != "" || src.Stack != "" || src.Service != "" {
			name := cleanText(ev.Source.Name, peerEventNameMax, false)
			if name == "" && ev.Source.Stack != "" && src.Stack != "" {
				name = ev.Source.Stack
			}
			if name == "" && ev.Source.Service != "" && src.Service != "" {
				name = ev.Source.Service
			}
			if name != "" {
				src.Name = label + " · " + name
			} else {
				src.Name = label
			}
		}
	}

	return notify.Message{
		Title:     label + " · " + title,
		Body:      body,
		Tag:       pfx + tag,
		Severity:  sev,
		Session:   session,
		Kind:      ev.Kind,
		Source:    src,
		Back:      ev.Back,
		Forwarded: true,
	}, nil
}

type peerRateWindow struct {
	mu    sync.Mutex
	times []time.Time
}

func (r *peerRateWindow) allow(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := now.Add(-peerEventsRateWindow)
	keep := r.times[:0]
	for _, t := range r.times {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= peerEventsRateCap {
		r.times = keep
		return false
	}
	r.times = append(keep, now)
	return true
}

func (s *Server) callPeerEvents(ctx context.Context, node store.PeerNode, after *int64, waitDur time.Duration) (peerEventsReply, error) {
	s.peerHTTP.init()
	reqTimeout := waitDur + peerEventsMargin
	reqCtx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()

	target := node.Address + "/peer/v1/events"
	if after != nil {
		target += fmt.Sprintf("?after=%d&wait=%d", *after, int(waitDur.Seconds()))
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return peerEventsReply{}, errors.New(cleanPeerError(err, node.Key))
	}
	req.Header.Set("Authorization", "Bearer "+node.Key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aacpanel")

	resp, err := s.peerHTTP.events.Do(req)
	if err != nil {
		return peerEventsReply{}, errors.New(cleanPeerError(err, node.Key))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return peerEventsReply{}, errPeerKeyRevoked
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return peerEventsReply{}, errPeerRedirect
	}
	if resp.StatusCode != http.StatusOK {
		return peerEventsReply{}, fmt.Errorf("%w: status %d", errPeerBadResponse, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, peerEventsBodyMax+1))
	if err != nil {
		return peerEventsReply{}, fmt.Errorf("%w: %s", errPeerBadResponse, cleanPeerError(err, node.Key))
	}
	if len(body) > peerEventsBodyMax {
		return peerEventsReply{}, fmt.Errorf("%w: events response exceeded size limit", errPeerBadResponse)
	}
	var reply peerEventsReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return peerEventsReply{}, fmt.Errorf("%w: malformed events json", errPeerBadResponse)
	}
	if reply.Head < 0 {
		return peerEventsReply{}, fmt.Errorf("%w: negative head", errPeerBadResponse)
	}
	if len(reply.Events) > peerEventsMaxBatch {
		reply.Events = reply.Events[:peerEventsMaxBatch]
	}
	return reply, nil
}

func (s *Server) watchPeerEvents(ctx context.Context, node store.PeerNode, wake <-chan struct{}) {
	if s.push == nil {
		return
	}
	retryMin, retryMax := s.nodes.retryBounds()
	minGap := s.nodes.minEventGap()
	backoff := retryMin
	var limiter peerRateWindow
	var lastStart time.Time
	staleBacklog := false

	pace := func() bool {
		if !lastStart.IsZero() {
			if wait := minGap - time.Since(lastStart); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return false
				case <-timer.C:
				}
			}
		}
		lastStart = time.Now()
		return true
	}

	waitRetry := func() bool {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		if backoff *= 2; backoff > retryMax {
			backoff = retryMax
		}
		select {
		case <-ctx.Done():
			return false
		case <-wake:
			backoff = retryMin
			return true
		case <-timer.C:
			return true
		}
	}

	finishStaleBacklog := func(target store.PeerNode) {
		if !staleBacklog {
			return
		}
		staleBacklog = false
		if !s.nodes.hadRecentBack(target.ID, s.now()) {
			s.notifyNodeAwayWaiting(ctx, target)
		}
	}

	for ctx.Err() == nil {
		cur, err := s.db.PeerNode(ctx, node.ID)
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			if ctx.Err() != nil || !waitRetry() {
				return
			}
			continue
		}

		if cur.EventCursor == nil {
			if !pace() {
				return
			}
			reply, err := s.callPeerEvents(ctx, cur, nil, 0)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(err, errPeerKeyRevoked) {
					s.recordNodeRevoked(ctx, cur)
				} else {
					log.Printf("peer node %d events init: %v", cur.ID, err)
				}
				if !waitRetry() {
					return
				}
				continue
			}
			if err := s.db.SetPeerNodeEventCursor(ctx, cur.ID, reply.Head); err != nil {
				if ctx.Err() == nil {
					log.Printf("peer node %d cursor init: %v", cur.ID, err)
				}
				if !waitRetry() {
					return
				}
				continue
			}
			backoff = retryMin
			continue
		}

		if !pace() {
			return
		}
		cursor := *cur.EventCursor
		reply, err := s.callPeerEvents(ctx, cur, &cursor, s.nodes.eventWaitDur())
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errPeerKeyRevoked) {
				s.recordNodeRevoked(ctx, cur)
			} else {
				log.Printf("peer node %d events: %v", cur.ID, err)
			}
			if !waitRetry() {
				return
			}
			continue
		}

		if cur.Status != store.PeerNodeOnline {
			if _, cerr := s.checkPeerNode(ctx, cur); cerr != nil && ctx.Err() == nil {
				log.Printf("peer node %d recovery check: %v", cur.ID, cerr)
			}
		}

		if len(reply.Events) == 0 {
			if reply.Head != cursor {
				if err := s.db.SetPeerNodeEventCursor(ctx, cur.ID, reply.Head); err != nil {
					if ctx.Err() == nil {
						log.Printf("peer node %d cursor update: %v", cur.ID, err)
					}
					if !waitRetry() {
						return
					}
					continue
				}
			}
			backoff = retryMin
			finishStaleBacklog(cur)
			continue
		}

		fresh, ferr := s.db.PeerNode(ctx, cur.ID)
		if errors.Is(ferr, store.ErrNotFound) {
			return
		}
		target := cur
		if ferr == nil {
			target = fresh
		}
		name := target.Name
		staleLimit := s.nodes.staleSec()
		nextCursor := cursor
		rateDropped := 0
		for _, ev := range reply.Events {
			if ev.ID <= cursor {
				continue
			}
			if ev.ID > nextCursor {
				nextCursor = ev.ID
			}
			if ev.AgeSec > staleLimit {
				staleBacklog = true
				continue
			}
			msg, terr := translatePeerEvent(cur.ID, name, ev)
			if terr != nil {
				log.Printf("peer node %d (%s): invalid event %d: %v", cur.ID, name, ev.ID, terr)
				continue
			}
			if !limiter.allow(s.now()) {
				rateDropped++
				continue
			}
			s.push.Send(msg)
		}
		if rateDropped > 0 {
			log.Printf("peer node %d (%s): push rate limit exceeded, dropped %d pushes", cur.ID, name, rateDropped)
		}
		if nextCursor > cursor {
			if err := s.db.SetPeerNodeEventCursor(ctx, cur.ID, nextCursor); err != nil {
				if ctx.Err() == nil {
					log.Printf("peer node %d cursor update: %v", cur.ID, err)
				}
				if !waitRetry() {
					return
				}
				continue
			}
		}
		backoff = retryMin
		if nextCursor >= reply.Head || len(reply.Events) < peerEventsMaxBatch {
			finishStaleBacklog(target)
		}
	}
}

func (s *Server) recordNodeRevoked(ctx context.Context, node store.PeerNode) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), peerStateTimeout)
	defer cancel()
	updated, err := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeRevoked, errPeerKeyRevoked.Error())
	s.nodeStreams.revoke(node.ID)
	if err == nil {
		s.maybeNotifyNodeDown(saveCtx, updated)
	}
}

func (s *Server) maybeNotifyNodeDown(ctx context.Context, node store.PeerNode) {
	if s.push == nil || node.OfflineTold {
		return
	}
	tag := fmt.Sprintf("node:%d", node.ID)
	if node.Status == store.PeerNodeRevoked {
		claimed, err := s.db.ClaimPeerNodeOfflineTold(ctx, node.ID)
		if err != nil || !claimed {
			return
		}
		s.push.Send(notify.Message{
			Title:    fmt.Sprintf("%s no longer accepts this panel's key", node.Name),
			Body:     "Connect it again in Settings.",
			Tag:      tag,
			Kind:     notify.KindNode,
			Severity: notify.Warning,
		})
		return
	}
	if node.Status != store.PeerNodeOffline || node.OfflineSince == nil {
		return
	}
	elapsed := s.now().Sub(*node.OfflineSince)
	if elapsed < s.nodes.offlineThreshold() {
		return
	}
	claimed, err := s.db.ClaimPeerNodeOfflineTold(ctx, node.ID)
	if err != nil || !claimed {
		return
	}
	s.push.Send(notify.Message{
		Title:    fmt.Sprintf("%s is out of reach", node.Name),
		Body:     fmt.Sprintf("No answer for %s. Its sessions are shown as they were.", notify.Duration(elapsed)),
		Tag:      tag,
		Kind:     notify.KindNode,
		Severity: notify.Warning,
	})
}

func (s *Server) notifyNodeBack(ctx context.Context, node store.PeerNode) {
	if s.push == nil {
		return
	}
	s.nodes.noteBack(node.ID, s.now())
	waiting, ok := s.callPeerHostWaiting(ctx, node)
	body := "Connected again."
	sev := notify.Info
	if ok {
		switch waiting {
		case 0:
			body = "Nothing waits for you"
		case 1:
			body = "1 session waits for you"
			sev = notify.Warning
		default:
			body = fmt.Sprintf("%d sessions wait for you", waiting)
			sev = notify.Warning
		}
	}
	s.push.Send(notify.Message{
		Title:    fmt.Sprintf("%s is back", node.Name),
		Body:     body,
		Tag:      fmt.Sprintf("node:%d", node.ID),
		Kind:     notify.KindNode,
		Severity: sev,
		Back:     true,
	})
}

func (s *Server) notifyNodeAwayWaiting(ctx context.Context, node store.PeerNode) {
	if s.push == nil {
		return
	}
	waiting, ok := s.callPeerHostWaiting(ctx, node)
	if !ok || waiting == 0 {
		return
	}
	waitText := "1 session waits for you"
	if waiting > 1 {
		waitText = fmt.Sprintf("%d sessions wait for you", waiting)
	}
	s.push.Send(notify.Message{
		Title:    fmt.Sprintf("%s · %s", node.Name, waitText),
		Body:     "They asked while this panel was away.",
		Tag:      fmt.Sprintf("node:%d", node.ID),
		Kind:     notify.KindNode,
		Severity: notify.Warning,
	})
}

func (s *Server) callPeerHostWaiting(ctx context.Context, node store.PeerNode) (int, bool) {
	s.peerHTTP.init()
	reqCtx, cancel := context.WithTimeout(ctx, peerProbeTimeout)
	defer cancel()

	// Omit viewing so checking waiting counts on recovery never clears any peer view mark.
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, node.Address+"/peer/v1/host", nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Authorization", "Bearer "+node.Key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aacpanel")

	resp, err := s.peerHTTP.probe.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, s.nodeJSONCap()+1))
	if err != nil || int64(len(body)) > s.nodeJSONCap() {
		return 0, false
	}
	return countWaitingSessions(body)
}

func countWaitingSessions(raw []byte) (int, bool) {
	var snap struct {
		Sessions []struct {
			Status         string          `json:"status"`
			Sleeping       bool            `json:"sleeping"`
			Ask            json.RawMessage `json:"ask"`
			Permission     json.RawMessage `json:"permission"`
			WaitingFor     string          `json:"waitingFor"`
			Called         string          `json:"called"`
			ParentQuestion *struct {
				Parent string `json:"parent"`
			} `json:"parentQuestion"`
			Waiting []struct {
				Kind      string `json:"kind"`
				Agent     bool   `json:"agent"`
				Running   bool   `json:"running"`
				Scheduled bool   `json:"scheduled"`
			} `json:"waiting"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return 0, false
	}
	hasValue := func(v json.RawMessage) bool {
		t := strings.TrimSpace(string(v))
		return t != "" && t != "null" && t != "false" && t != `""`
	}
	count := 0
	for _, sess := range snap.Sessions {
		if sess.Sleeping || (sess.ParentQuestion != nil && sess.ParentQuestion.Parent != "") {
			continue
		}
		if hasValue(sess.Ask) || hasValue(sess.Permission) || sess.WaitingFor != "" || sess.Status == "waiting" || sess.Called != "" {
			count++
			continue
		}
		for _, item := range sess.Waiting {
			if item.Agent || item.Running || item.Scheduled {
				continue
			}
			if item.Kind == "request" || item.Kind == "call" || item.Kind == "brief" || item.Kind == "secret" {
				count++
				break
			}
		}
	}
	return count, true
}
