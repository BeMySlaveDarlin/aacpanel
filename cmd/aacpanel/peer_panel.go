package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/store"
)

const (
	peerProtocolVersion    = 1
	peerProtocolMinVersion = 1
	peerProtocolMaxVersion = 1
	peerOpHeader           = "X-Operation"
	peerOpSaveTimeout      = 10 * time.Second
	peerOpRunningMargin    = 30 * time.Second
)

func peerOpMaxAge(kind action.Kind) time.Duration {
	return action.Timeout(kind, execTimeout) + peerOpRunningMargin
}

func peerProtocolSupported(v int) bool {
	return v >= peerProtocolMinVersion && v <= peerProtocolMaxVersion
}

type peerPanelKey struct{}

func peerKeyFromContext(ctx context.Context) (store.PeerKey, bool) {
	key, ok := ctx.Value(peerPanelKey{}).(store.PeerKey)
	return key, ok
}

type peerStreamTracker struct {
	mu     sync.Mutex
	next   uint64
	active map[int64]map[uint64]context.CancelFunc
}

func (t *peerStreamTracker) track(keyID int64, parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	t.mu.Lock()
	if t.active == nil {
		t.active = map[int64]map[uint64]context.CancelFunc{}
	}
	if t.active[keyID] == nil {
		t.active[keyID] = map[uint64]context.CancelFunc{}
	}
	t.next++
	id := t.next
	t.active[keyID][id] = cancel
	t.mu.Unlock()

	return ctx, func() {
		cancel()
		t.mu.Lock()
		if group := t.active[keyID]; group != nil {
			delete(group, id)
			if len(group) == 0 {
				delete(t.active, keyID)
			}
		}
		t.mu.Unlock()
	}
}

func (t *peerStreamTracker) revoke(keyID int64) {
	t.mu.Lock()
	group := t.active[keyID]
	delete(t.active, keyID)
	t.mu.Unlock()
	for _, cancel := range group {
		cancel()
	}
}

type peerScopePolicy struct {
	routes   []string
	routeOK  map[string]bool
	actions  []action.Kind
	actionOK map[action.Kind]bool
}

func newPeerScopePolicy(routes []string, actions []action.Kind) peerScopePolicy {
	sortedRoutes := slices.Clone(routes)
	slices.Sort(sortedRoutes)
	routeOK := make(map[string]bool, len(sortedRoutes))
	for _, r := range sortedRoutes {
		routeOK[r] = true
	}
	sortedActions := slices.Clone(actions)
	slices.Sort(sortedActions)
	actionOK := make(map[action.Kind]bool, len(sortedActions))
	for _, a := range sortedActions {
		actionOK[a] = true
	}
	return peerScopePolicy{
		routes:   sortedRoutes,
		routeOK:  routeOK,
		actions:  sortedActions,
		actionOK: actionOK,
	}
}

var peerScopePolicies = map[string]peerScopePolicy{
	store.PeerScopeConversations: newPeerScopePolicy(
		[]string{
			"GET /peer/v1/hello",
			"GET /peer/v1/host",
			"GET /peer/v1/events",
			"GET /peer/v1/chat",
			"GET /peer/v1/chat/stream",
			"GET /peer/v1/chat/previous",
			"GET /peer/v1/chat/search",
			"GET /peer/v1/chat/image",
			"GET /peer/v1/chat/call",
			"GET /peer/v1/chat/text",
			"GET /peer/v1/chat/task",
			"GET /peer/v1/chat/observer",
			"GET /peer/v1/chat/agent",
			"GET /peer/v1/chat/file",
			"GET /peer/v1/chat/file/download",
			"GET /peer/v1/chat/file/page",
			"GET /peer/v1/sessions/archive",
			"GET /peer/v1/sessions/names",
			"GET /peer/v1/session/permission",
			"GET /peer/v1/session/models",
			"GET /peer/v1/session/commands",
			"GET /peer/v1/session/intent",
			"GET /peer/v1/codex/models",
			"GET /peer/v1/agy/models",
			"POST /peer/v1/actions",
		},
		[]action.Kind{
			action.SessionOpen,
			action.SessionResume,
			action.SessionClose,
			action.SessionRestart,
			action.SessionSend,
			action.SessionAnswer,
			action.SessionDismiss,
			action.SessionStop,
			action.SessionEscape,
			action.SessionFile,
			action.SessionCommand,
			action.SessionPermit,
			action.SessionUnqueue,
			action.SessionSet,
			action.SessionRename,
			action.TaskStop,
			action.AgentStop,
		},
	),
}

func (s *Server) apiPeerKeys(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	list, err := s.db.ListPeerKeys(r.Context())
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"keys": list})
}

func (s *Server) apiPeerKeyCreate(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	var body struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "the request body was not parsed"})
		return
	}
	scope := strings.TrimSpace(body.Scope)
	if scope == "" {
		scope = store.PeerScopeConversations
	}
	if !store.ValidPeerScope(scope) {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("unsupported key scope %q", scope)})
		return
	}
	plain, hash, err := auth.GeneratePeerKey()
	if err != nil {
		writeStatusJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not generate key"})
		return
	}
	created, err := s.db.CreatePeerKey(r.Context(), body.Name, scope, hash[:])
	if err != nil {
		historyError(w, err)
		return
	}
	log.Printf("%s: peer key %d (%s, scope %s) created", auth.ClientIP(r), created.ID, created.Name, created.Scope)
	writeNoStoreJSON(w, http.StatusCreated, map[string]any{
		"id":        created.ID,
		"name":      created.Name,
		"scope":     created.Scope,
		"createdAt": created.CreatedAt,
		"key":       plain,
	})
}

func writeNoStoreJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) apiPeerKeyRevoke(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "a peer key id is required"})
		return
	}
	err = s.db.RevokePeerKey(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeStatusJSON(w, http.StatusNotFound, map[string]any{"error": "there is no such active peer key"})
		return
	}
	if err != nil {
		historyError(w, err)
		return
	}
	s.peerStreams.revoke(id)
	log.Printf("%s: peer key %d revoked", auth.ClientIP(r), id)
	writeJSON(w, map[string]any{"revoked": id})
}

func (s *Server) peerPanelHandler() http.Handler {
	mux := s.peerRoutes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.db == nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the database is not configured"})
			return
		}
		peerAuth := auth.NewPeerAuth(s.auth, s.db)
		key, wait, err := peerAuth.Authenticate(r)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrPeerThrottled):
				w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
				writeStatusJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			case errors.Is(err, auth.ErrNoPeerKey):
				writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			default:
				writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "peer authentication unavailable"})
			}
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerPanelKey{}, key)))
	})
}

func (s *Server) peerRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	add := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, s.requirePeerRoute(pattern, h))
	}
	add("GET /peer/v1/hello", s.apiPeerHello)
	add("GET /peer/v1/host", s.apiPeerHost)
	add("GET /peer/v1/events", s.trackPeerStream(s.apiPeerEvents))
	add("GET /peer/v1/chat", s.apiChat)
	add("GET /peer/v1/chat/stream", s.trackPeerStream(s.apiChatStream))
	add("GET /peer/v1/chat/previous", s.apiChatPrevious)
	add("GET /peer/v1/chat/search", s.apiChatSearch)
	add("GET /peer/v1/chat/image", s.apiChatImage)
	add("GET /peer/v1/chat/call", s.apiChatCall)
	add("GET /peer/v1/chat/text", s.apiChatText)
	add("GET /peer/v1/chat/task", s.apiChatTask)
	add("GET /peer/v1/chat/observer", s.apiChatObserver)
	add("GET /peer/v1/chat/agent", s.apiChatAgent)
	add("GET /peer/v1/chat/file", s.apiChatFile)
	add("GET /peer/v1/chat/file/download", s.apiChatDownload)
	add("GET /peer/v1/chat/file/page", s.apiChatFilePage)
	add("GET /peer/v1/sessions/archive", s.apiSessionsArchive)
	add("GET /peer/v1/sessions/names", s.apiSessionsNames)
	add("GET /peer/v1/session/permission", s.apiSessionPermission)
	add("GET /peer/v1/session/models", s.apiSessionModels)
	add("GET /peer/v1/session/commands", s.apiSessionCommands)
	add("GET /peer/v1/session/intent", s.apiSessionIntent)
	add("GET /peer/v1/codex/models", s.apiCodexModels)
	add("GET /peer/v1/agy/models", s.apiAgyModels)
	add("POST /peer/v1/actions", s.apiPeerActions)
	return mux
}

func (s *Server) requirePeerRoute(pattern string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := peerKeyFromContext(r.Context())
		if !ok {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": auth.ErrNoPeerKey.Error()})
			return
		}
		policy, ok := peerScopePolicies[key.Scope]
		if !ok || !policy.routeOK[pattern] {
			writeStatusJSON(w, http.StatusForbidden, map[string]any{"error": "route is not allowed for this key scope"})
			return
		}
		next(w, r)
	}
}

func (s *Server) trackPeerStream(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := peerKeyFromContext(r.Context())
		if !ok {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": auth.ErrNoPeerKey.Error()})
			return
		}
		streamCtx, untrack := s.peerStreams.track(key.ID, r.Context())
		defer untrack()
		// Re-check revocation after registration so a delete racing with Authenticate still stops the stream.
		active, err := s.db.PeerKeyActive(streamCtx, key.ID)
		if err != nil {
			writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "peer authentication unavailable"})
			return
		}
		if !active {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": auth.ErrNoPeerKey.Error()})
			return
		}
		next(w, r.WithContext(streamCtx))
	}
}

func (s *Server) apiPeerHello(w http.ResponseWriter, r *http.Request) {
	key, _ := peerKeyFromContext(r.Context())
	policy := peerScopePolicies[key.Scope]
	panelID, err := s.db.PanelID(r.Context())
	if err != nil {
		historyError(w, err)
		return
	}
	writeNoStoreJSON(w, http.StatusOK, map[string]any{
		"panelId":  panelID,
		"name":     s.shellName(),
		"build":    version,
		"protocol": peerProtocolVersion,
		"scope":    key.Scope,
		"actions":  policy.actions,
		"routes":   policy.routes,
	})
}

type peerOpRecorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func newPeerOpRecorder() *peerOpRecorder {
	return &peerOpRecorder{header: make(http.Header)}
}

func (r *peerOpRecorder) Header() http.Header         { return r.header }
func (r *peerOpRecorder) WriteHeader(code int)        { r.code = code }
func (r *peerOpRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

func (s *Server) apiPeerActions(w http.ResponseWriter, r *http.Request) {
	key, ok := peerKeyFromContext(r.Context())
	if !ok {
		writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": auth.ErrNoPeerKey.Error()})
		return
	}
	opID := strings.ToLower(strings.TrimSpace(r.Header.Get(peerOpHeader)))
	if !uuidRE.MatchString(opID) {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "X-Operation header with a UUID is required"})
		return
	}

	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadBodyMax))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "the request body is longer than allowed"})
			return
		}
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "the request body could not be read"})
		return
	}

	var peek struct {
		Kind   string         `json:"kind"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(rawBody, &peek); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]any{"error": "the request was not parsed"})
		return
	}
	if peek.Kind != string(action.SessionFile) && int64(len(rawBody)) > actionBodyMax {
		writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "the request without a file is longer than allowed"})
		return
	}
	policy, ok := peerScopePolicies[key.Scope]
	if !ok || !policy.actionOK[action.Kind(peek.Kind)] {
		writeStatusJSON(w, http.StatusForbidden, map[string]any{"error": "action is not allowed for this key scope"})
		return
	}
	// Block act replies so a peer key cannot drive local chain orchestration via session.send.
	if peek.Kind == string(action.SessionSend) {
		if _, hasAct := peek.Params["act"]; hasAct {
			writeStatusJSON(w, http.StatusForbidden, map[string]any{"error": "act answers are not allowed for peer keys"})
			return
		}
	}

	bodySum := sha256.Sum256(rawBody)
	op, created, err := s.db.BeginPeerOperation(r.Context(), key.ID, opID, bodySum[:])
	if err != nil {
		historyError(w, err)
		return
	}
	if !created {
		if !bytes.Equal(op.BodySHA256, bodySum[:]) {
			writeStatusJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error": "operation id was already used with a different request body",
			})
			return
		}
		state := op.State
		if state == store.PeerOpRunning && time.Since(op.CreatedAt) > peerOpMaxAge(action.Kind(peek.Kind)) {
			state = store.PeerOpUnknown
		}
		switch state {
		case store.PeerOpDone:
			if op.ContentType != "" {
				w.Header().Set("Content-Type", op.ContentType)
			}
			status := op.StatusCode
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			_, _ = w.Write(op.ResponseBody)
		case store.PeerOpRunning:
			writeStatusJSON(w, http.StatusConflict, map[string]any{
				"error": "operation is under way",
				"state": store.PeerOpRunning,
			})
		default:
			writeStatusJSON(w, http.StatusConflict, map[string]any{
				"error": "operation outcome is unknown after a service restart; not re-executed",
				"state": store.PeerOpUnknown,
			})
		}
		return
	}

	rec := newPeerOpRecorder()
	execCtx, cancel := context.WithTimeout(
		context.WithoutCancel(r.Context()),
		peerOpMaxAge(action.Kind(peek.Kind)),
	)
	defer cancel()
	execReq := r.Clone(execCtx)
	execReq.Body = io.NopCloser(bytes.NewReader(rawBody))
	execReq.ContentLength = int64(len(rawBody))
	s.runAction(rec, execReq, false)

	status := rec.code
	if status == 0 {
		status = http.StatusOK
	}
	ct := rec.header.Get("Content-Type")
	respBody := rec.body.Bytes()
	saveCtx, saveCancel := context.WithTimeout(context.Background(), peerOpSaveTimeout)
	defer saveCancel()
	if err := s.db.FinishPeerOperation(saveCtx, key.ID, opID, status, ct, respBody); err != nil {
		log.Printf("peer operation %s (key %d): response was not saved: %v", opID, key.ID, err)
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(respBody)
}
