package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/auth"
	"aacpanel/internal/store"
)

const (
	peerHelloBodyMax       = 256 << 10
	peerJSONBodyMax        = 16 << 20
	peerImageBodyMax       = 32 << 20
	peerFilePageBodyMax    = 9 << 20
	peerDownloadCapDefault = downloadCap

	peerNodeCheckEvery      = 30 * time.Second
	peerDialTimeout         = 5 * time.Second
	peerTLSTimeout          = 5 * time.Second
	peerProbeTimeout        = 10 * time.Second
	peerReadHeaderWait      = 30 * time.Second
	peerStreamHdrWait       = 15 * time.Second
	peerBufferedBodyTimeout = 60 * time.Second
	peerStateTimeout        = 5 * time.Second
)

var (
	errPeerKeyRevoked  = errors.New("the remote panel rejected the peer key")
	errPeerRedirect    = errors.New("the remote panel returned a redirect")
	errPeerBadResponse = errors.New("the remote panel returned an invalid response")
)

type peerHTTPClients struct {
	once   sync.Once
	probe  *http.Client
	read   *http.Client
	action *http.Client
	stream *http.Client
	events *http.Client
}

func newPeerTransport(headerTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   peerDialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   peerTLSTimeout,
		ResponseHeaderTimeout: headerTimeout,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     false,
	}
}

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (c *peerHTTPClients) init() {
	c.once.Do(func() {
		c.probe = &http.Client{
			Transport:     newPeerTransport(peerProbeTimeout),
			Timeout:       peerProbeTimeout,
			CheckRedirect: noRedirect,
		}
		c.read = &http.Client{
			Transport:     newPeerTransport(peerReadHeaderWait),
			CheckRedirect: noRedirect,
		}
		c.action = &http.Client{
			Transport:     newPeerTransport(execTimeout + peerOpRunningMargin),
			CheckRedirect: noRedirect,
		}
		c.stream = &http.Client{
			Transport:     newPeerTransport(peerStreamHdrWait),
			CheckRedirect: noRedirect,
		}
		c.events = &http.Client{
			Transport:     newPeerTransport(peerEventsWaitDefault + peerEventsMargin),
			CheckRedirect: noRedirect,
		}
	})
}

func (s *Server) nodeJSONCap() int64 {
	if s.peerJSONCap > 0 {
		return s.peerJSONCap
	}
	return peerJSONBodyMax
}

func (s *Server) nodeImageCap() int64 {
	if s.peerImageCap > 0 {
		return s.peerImageCap
	}
	return peerImageBodyMax
}

func (s *Server) nodePageCap() int64 {
	if s.peerPageCap > 0 {
		return s.peerPageCap
	}
	return peerFilePageBodyMax
}

func (s *Server) nodeDownloadCap() int64 {
	if s.peerDownloadCap > 0 {
		return s.peerDownloadCap
	}
	return peerDownloadCapDefault
}

func (s *Server) nodeBodyTimeout() time.Duration {
	if s.peerBodyTimeout > 0 {
		return s.peerBodyTimeout
	}
	return peerBufferedBodyTimeout
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func validateNodeAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("a node address is required")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", errors.New("a node address must not contain whitespace or control characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid node address: %w", err)
	}
	if u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("node address must be an origin without userinfo, path, query, or fragment")
	}
	host := u.Hostname()
	if host == "" {
		return "", errors.New("node address must include a host")
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return "", fmt.Errorf("invalid port %q in node address", p)
		}
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(host) {
			return "", errors.New("http:// node addresses are allowed for loopback hosts only; use https://")
		}
	default:
		return "", errors.New("node address must use https:// (or http:// for loopback)")
	}
	return u.Scheme + "://" + u.Host, nil
}

func cleanPeerError(err error, secret string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return msg
}

type peerHelloReply struct {
	PanelID  string   `json:"panelId"`
	Name     string   `json:"name"`
	Build    string   `json:"build"`
	Protocol int      `json:"protocol"`
	Scope    string   `json:"scope"`
	Actions  []string `json:"actions"`
	Routes   []string `json:"routes"`
}

func (s *Server) callPeerHello(ctx context.Context, addr, key string) (peerHelloReply, error) {
	s.peerHTTP.init()
	probeCtx, cancel := context.WithTimeout(ctx, peerProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, addr+"/peer/v1/hello", nil)
	if err != nil {
		return peerHelloReply{}, errors.New(cleanPeerError(err, key))
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aacpanel")

	resp, err := s.peerHTTP.probe.Do(req)
	if err != nil {
		return peerHelloReply{}, errors.New(cleanPeerError(err, key))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return peerHelloReply{}, errPeerKeyRevoked
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return peerHelloReply{}, errPeerRedirect
	}
	if resp.StatusCode != http.StatusOK {
		return peerHelloReply{}, fmt.Errorf("%w: status %d", errPeerBadResponse, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, peerHelloBodyMax+1))
	if err != nil {
		return peerHelloReply{}, fmt.Errorf("%w: %s", errPeerBadResponse, cleanPeerError(err, key))
	}
	if len(body) > peerHelloBodyMax {
		return peerHelloReply{}, fmt.Errorf("%w: hello response exceeded size limit", errPeerBadResponse)
	}
	var hello peerHelloReply
	if err := json.Unmarshal(body, &hello); err != nil {
		return peerHelloReply{}, fmt.Errorf("%w: malformed hello json", errPeerBadResponse)
	}
	if !uuidRE.MatchString(hello.PanelID) {
		return peerHelloReply{}, fmt.Errorf("%w: hello panelId is not a UUID", errPeerBadResponse)
	}
	hello.PanelID = strings.ToLower(hello.PanelID)
	if hello.Actions == nil {
		hello.Actions = []string{}
	}
	if hello.Routes == nil {
		hello.Routes = []string{}
	}
	return hello, nil
}

func (s *Server) validateHelloIdentity(ctx context.Context, hello peerHelloReply, allowExistingID int64) (int, string) {
	if !peerProtocolSupported(hello.Protocol) {
		return http.StatusBadRequest, fmt.Sprintf("unsupported protocol version %d (supported %d..%d)",
			hello.Protocol, peerProtocolMinVersion, peerProtocolMaxVersion)
	}
	selfID, err := s.db.PanelID(ctx)
	if err != nil {
		return http.StatusServiceUnavailable, "panel identity is unavailable"
	}
	if strings.EqualFold(hello.PanelID, selfID) {
		return http.StatusBadRequest, "cannot connect a panel to itself"
	}
	existing, found, err := s.db.PeerNodeByPanelID(ctx, hello.PanelID)
	if err != nil {
		return http.StatusServiceUnavailable, "node registry is unavailable"
	}
	if found && existing.ID != allowExistingID {
		return http.StatusConflict, fmt.Sprintf("this panel is already connected as node %d", existing.ID)
	}
	return 0, ""
}

func writeHelloError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errPeerKeyRevoked):
		writeStatusJSON(w, http.StatusBadGateway, map[string]any{"error": errPeerKeyRevoked.Error(), "revoked": true})
	case errors.Is(err, errPeerRedirect), errors.Is(err, errPeerBadResponse):
		writeStatusJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
	default:
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
	}
}

func (s *Server) apiNodesList(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	list, err := s.db.ListPeerNodes(r.Context())
	if err != nil {
		historyError(w, err)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, map[string]any{"nodes": list})
}

func (s *Server) apiNodesCreate(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	var body struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Key     string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "the request body was not parsed"})
		return
	}
	addr, err := validateNodeAddress(body.Address)
	if err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "a peer key is required"})
		return
	}
	hello, err := s.callPeerHello(r.Context(), addr, key)
	if err != nil {
		writeHelloError(w, err)
		return
	}
	if status, msg := s.validateHelloIdentity(r.Context(), hello, 0); status != 0 {
		writeStatusJSON(w, status, map[string]any{"error": msg})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = strings.TrimSpace(hello.Name)
	}
	created, err := s.db.CreatePeerNode(r.Context(), store.PeerNode{
		Name:     name,
		Address:  addr,
		Key:      key,
		PanelID:  hello.PanelID,
		Protocol: hello.Protocol,
		Scope:    hello.Scope,
		Build:    hello.Build,
		Capabilities: store.PeerNodeCapabilities{
			Actions: hello.Actions,
			Routes:  hello.Routes,
		},
	})
	if errors.Is(err, store.ErrPeerNodeConflict) {
		writeStatusJSON(w, http.StatusConflict, map[string]any{"error": "a node with this address or panel id is already connected"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	s.pokeNodeMonitor()
	log.Printf("%s: peer node %d (%s, %s) connected", auth.ClientIP(r), created.ID, created.Name, created.Address)
	writeNoStoreJSON(w, http.StatusCreated, created)
}

func (s *Server) apiNodesUpdate(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	id, ok := parseNodeID(w, r)
	if !ok {
		return
	}
	cur, err := s.db.PeerNode(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeStatusJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such node"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	var body struct {
		Name    *string `json:"name"`
		Address *string `json:"address"`
		Key     *string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "the request body was not parsed"})
		return
	}
	next := cur
	recheck := false
	if body.Name != nil {
		next.Name = strings.TrimSpace(*body.Name)
	}
	if body.Address != nil {
		addr, err := validateNodeAddress(*body.Address)
		if err != nil {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if addr != cur.Address {
			next.Address = addr
			recheck = true
		}
	}
	if body.Key != nil {
		key := strings.TrimSpace(*body.Key)
		if key == "" {
			writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "a peer key must not be empty"})
			return
		}
		if key != cur.Key {
			next.Key = key
			recheck = true
		}
	}
	if recheck {
		hello, err := s.callPeerHello(r.Context(), next.Address, next.Key)
		if err != nil {
			writeHelloError(w, err)
			return
		}
		if status, msg := s.validateHelloIdentity(r.Context(), hello, cur.ID); status != 0 {
			writeStatusJSON(w, status, map[string]any{"error": msg})
			return
		}
		if !strings.EqualFold(hello.PanelID, cur.PanelID) {
			writeStatusJSON(w, http.StatusConflict, map[string]any{"error": "the address belongs to a different panel"})
			return
		}
		now := time.Now().UTC()
		next.Protocol = hello.Protocol
		next.Scope = hello.Scope
		next.Build = hello.Build
		next.Capabilities = store.PeerNodeCapabilities{Actions: hello.Actions, Routes: hello.Routes}
		next.Status = store.PeerNodeOnline
		next.LastSeen = &now
		next.LastError = ""
	}
	updated, err := s.db.UpdatePeerNode(r.Context(), next)
	if errors.Is(err, store.ErrPeerNodeConflict) {
		writeStatusJSON(w, http.StatusConflict, map[string]any{"error": "a node with this address or panel id is already connected"})
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeStatusJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such node"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	if recheck {
		s.nodeStreams.revoke(id)
	}
	s.pokeNodeMonitor()
	log.Printf("%s: peer node %d (%s, %s) updated", auth.ClientIP(r), updated.ID, updated.Name, updated.Address)
	writeNoStoreJSON(w, http.StatusOK, updated)
}

func (s *Server) apiNodesDelete(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	id, ok := parseNodeID(w, r)
	if !ok {
		return
	}
	err := s.db.DeletePeerNode(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeStatusJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such node"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	s.nodeStreams.revoke(id)
	s.pokeNodeMonitor()
	log.Printf("%s: peer node %d deleted", auth.ClientIP(r), id)
	writeNoStoreJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) apiNodesCheck(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	id, ok := parseNodeID(w, r)
	if !ok {
		return
	}
	node, err := s.db.PeerNode(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeStatusJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such node"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	updated, err := s.checkPeerNode(r.Context(), node)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		historyError(w, err)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, updated)
}

func parseNodeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "a node id is required"})
		return 0, false
	}
	return id, true
}

func (s *Server) checkPeerNode(ctx context.Context, node store.PeerNode) (store.PeerNode, error) {
	hello, err := s.callPeerHello(ctx, node.Address, node.Key)
	// Caller cancellation (e.g. closed HTTP request, PATCH restart, shutdown) must not overwrite DB state.
	if ctx.Err() != nil {
		return node, ctx.Err()
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), peerStateTimeout)
	defer cancel()
	if err != nil {
		status := store.PeerNodeOffline
		if errors.Is(err, errPeerKeyRevoked) {
			status = store.PeerNodeRevoked
		}
		updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, status, cleanPeerError(err, node.Key))
		s.nodeStreams.revoke(node.ID)
		if serr == nil {
			s.maybeNotifyNodeDown(saveCtx, updated)
		}
		return updated, serr
	}
	if !peerProtocolSupported(hello.Protocol) {
		updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeOffline,
			fmt.Sprintf("unsupported protocol version %d (supported %d..%d)", hello.Protocol, peerProtocolMinVersion, peerProtocolMaxVersion))
		s.nodeStreams.revoke(node.ID)
		if serr == nil {
			s.maybeNotifyNodeDown(saveCtx, updated)
		}
		return updated, serr
	}
	if !strings.EqualFold(hello.PanelID, node.PanelID) {
		updated, serr := s.db.SetPeerNodeState(saveCtx, node.ID, store.PeerNodeOffline, "remote panel id changed")
		s.nodeStreams.revoke(node.ID)
		if serr == nil {
			s.maybeNotifyNodeDown(saveCtx, updated)
		}
		return updated, serr
	}
	updated, wasTold, serr := s.db.MarkPeerNodeOnline(saveCtx, node.ID, hello.Protocol, hello.Scope, hello.Build, store.PeerNodeCapabilities{
		Actions: hello.Actions,
		Routes:  hello.Routes,
	})
	if serr == nil && wasTold {
		s.notifyNodeBack(ctx, updated)
	}
	return updated, serr
}

type nodeWorker struct {
	addr    string
	keyHash [sha256.Size]byte
	cancel  context.CancelFunc
}

type nodeMonitor struct {
	mu            sync.Mutex
	wake          chan struct{}
	interval      time.Duration
	eventWait     time.Duration
	eventMinGap   time.Duration
	eventRetryMin time.Duration
	eventRetryMax time.Duration
	staleEventSec int64
	offlineAfter  time.Duration
	lastBack      map[int64]time.Time
	listNodes     func(context.Context) ([]store.PeerNode, error)
	workers       map[int64]nodeWorker
}

func (m *nodeMonitor) ensureInit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.wake == nil {
		m.wake = make(chan struct{}, 1)
	}
	if m.workers == nil {
		m.workers = map[int64]nodeWorker{}
	}
}

func (m *nodeMonitor) activeWorkers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.workers)
}

func (m *nodeMonitor) checkInterval() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.interval > 0 {
		return m.interval
	}
	return peerNodeCheckEvery
}

func (s *Server) pokeNodeMonitor() {
	s.nodes.ensureInit()
	select {
	case s.nodes.wake <- struct{}{}:
	default:
	}
}

func (s *Server) runNodeMonitor(ctx context.Context) {
	if s.db == nil {
		return
	}
	s.nodes.ensureInit()
	for !s.db.Ready() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer s.stopAllNodeWorkers()

	for {
		if s.reconcileNodeWorkers(ctx) {
			select {
			case <-ctx.Done():
				return
			case <-s.nodes.wake:
			}
			continue
		}
		retry := time.NewTimer(s.nodes.checkInterval())
		select {
		case <-ctx.Done():
			retry.Stop()
			return
		case <-s.nodes.wake:
			retry.Stop()
		case <-retry.C:
		}
	}
}

func (s *Server) stopAllNodeWorkers() {
	s.nodes.mu.Lock()
	defer s.nodes.mu.Unlock()
	for id, w := range s.nodes.workers {
		w.cancel()
		delete(s.nodes.workers, id)
	}
}

func (s *Server) reconcileNodeWorkers(ctx context.Context) bool {
	s.nodes.mu.Lock()
	listFn := s.nodes.listNodes
	s.nodes.mu.Unlock()
	if listFn == nil {
		listFn = s.db.ListPeerNodes
	}
	list, err := listFn(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("peer node monitor: %v", err)
		}
		return false
	}
	want := make(map[int64]store.PeerNode, len(list))
	for _, n := range list {
		want[n.ID] = n
	}
	var revoked []int64
	s.nodes.mu.Lock()
	for id, w := range s.nodes.workers {
		n, ok := want[id]
		if !ok || w.addr != n.Address || w.keyHash != sha256.Sum256([]byte(n.Key)) {
			w.cancel()
			delete(s.nodes.workers, id)
			delete(s.nodes.lastBack, id)
			revoked = append(revoked, id)
		}
	}
	for id, n := range want {
		if _, running := s.nodes.workers[id]; running {
			continue
		}
		workerCtx, cancel := context.WithCancel(ctx)
		s.nodes.workers[id] = nodeWorker{
			addr:    n.Address,
			keyHash: sha256.Sum256([]byte(n.Key)),
			cancel:  cancel,
		}
		go s.watchPeerNode(workerCtx, n)
	}
	s.nodes.mu.Unlock()
	for _, id := range revoked {
		s.nodeStreams.revoke(id)
	}
	return true
}

func (s *Server) watchPeerNode(ctx context.Context, node store.PeerNode) {
	eventsWake := make(chan struct{}, 1)
	eventsStarted := false
	maybeStartEvents := func(n store.PeerNode) {
		if !eventsStarted && s.push != nil && nodeSupportsEvents(n.Capabilities) {
			eventsStarted = true
			go s.watchPeerEvents(ctx, n, eventsWake)
		}
	}
	maybeStartEvents(node)

	ticker := time.NewTicker(s.nodes.checkInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		updated, err := s.checkPeerNode(ctx, node)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("peer node %d check: %v", node.ID, err)
			}
			continue
		}
		maybeStartEvents(updated)
		if updated.Status == store.PeerNodeOnline {
			select {
			case eventsWake <- struct{}{}:
			default:
			}
		}
	}
}
