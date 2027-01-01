package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
	"aacpanel/internal/testdb"
)

func newPeerPanelServer(t *testing.T) (*Server, *http.Cookie, string) {
	t.Helper()
	db := sharedDB(t)
	ctx := context.Background()

	guard, err := auth.New("peer-panel-test-secret-0123456789", auth.SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	devices := auth.NewStore(db)
	guard.UseDevices(devices)
	devID, err := devices.Add(ctx, &auth.Device{
		Name:            "owner-phone",
		CredentialID:    []byte("cred-" + strconv.FormatInt(time.Now().UnixNano(), 10)),
		PublicKey:       []byte("pk"),
		AAGUID:          []byte{},
		Transports:      []string{},
		AttestationType: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	passkey, err := auth.NewPasskey(auth.PasskeyConfig{
		RPID:    "localhost",
		RPName:  "aacpanel",
		Origins: []string{"http://localhost:8776"},
		Secure:  false,
	}, guard, devices)
	if err != nil {
		t.Fatal(err)
	}
	const ownerToken = "owner-long-lived-token-0123456789"
	tokens, err := auth.NewTokenLogin(ownerToken, guard, false)
	if err != nil {
		t.Fatal(err)
	}

	cw := httptest.NewRecorder()
	guard.IssueDevice(cw, false, devID)
	cookies := cw.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("failed to issue owner session cookie")
	}

	srv := &Server{
		auth:     guard,
		db:       db,
		hostName: "NODE-01",
		passkey:  passkey,
		tokens:   tokens,
	}
	return srv, cookies[0], ownerToken
}

func createPeerKeyViaAPI(t *testing.T, h http.Handler, ownerCookie *http.Cookie, name, scope string) (int64, string, *http.Response) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"name": name, "scope": scope})
	req := httptest.NewRequest(http.MethodPost, "/api/peer-keys", bytes.NewReader(payload))
	req.AddCookie(ownerCookie)
	req.RemoteAddr = "198.51.100.5:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	resp := w.Result()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/peer-keys returned %d: %s", resp.StatusCode, body)
	}
	var out struct {
		ID  int64  `json:"id"`
		Key string `json:"key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.ID, out.Key, resp
}

func TestPeerProtocolRange(t *testing.T) {
	if !peerProtocolSupported(peerProtocolVersion) {
		t.Fatalf("current protocol version %d must be supported", peerProtocolVersion)
	}
	if peerProtocolSupported(peerProtocolMinVersion - 1) {
		t.Fatalf("version below min must be rejected")
	}
	if peerProtocolSupported(peerProtocolMaxVersion + 1) {
		t.Fatalf("version above max must be rejected")
	}
}

func TestPeerKeyAPIIsolationPG(t *testing.T) {
	srv, ownerCookie, ownerToken := newPeerPanelServer(t)
	// Mount terminal routes on public listeners so the test proves auth rejects peer keys (401), not absence (404).
	srv.termPublic = true
	pub := srv.handler(srv.publicGate())
	local := srv.handler(srv.localGate())
	lan := srv.handler(srv.lanGate())
	ts := srv.handler(srv.tsGate())

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)

	// Unauthenticated and unknown scope rejected.
	w := httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/peer-keys", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/peer-keys without auth: %d", w.Code)
	}
	badScope := httptest.NewRequest(http.MethodPost, "/api/peer-keys", strings.NewReader(`{"name":"bad","scope":"root"}`))
	badScope.AddCookie(ownerCookie)
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, badScope)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown scope returned %d, want 400", w.Code)
	}

	keyID, plainKey, createResp := createPeerKeyViaAPI(t, pub, ownerCookie, "main-panel", store.PeerScopeConversations)
	if cc := createResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on key create, got %q", cc)
	}
	if len(plainKey) < 43 {
		t.Fatalf("expected 32-byte base64 key, got len=%d", len(plainKey))
	}

	// Secret never appears in GET /api/peer-keys or DB.
	listReq := httptest.NewRequest(http.MethodGet, "/api/peer-keys", nil)
	listReq.AddCookie(ownerCookie)
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, listReq)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), plainKey) {
		t.Fatalf("GET /api/peer-keys failed or leaked key: code=%d", w.Code)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var storedHash []byte
	if err := pool.QueryRow(context.Background(), `SELECT key_hash FROM peer_keys WHERE id = $1`, keyID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256([]byte(plainKey))
	if !bytes.Equal(storedHash, wantHash[:]) || bytes.Contains(storedHash, []byte(plainKey)) {
		t.Fatalf("unexpected key_hash stored in database")
	}

	// Peer key opens nothing outside /peer/v1/.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/host"},
		{http.MethodGet, "/api/tree"},
		{http.MethodPost, "/api/actions"},
		{http.MethodGet, "/api/peer-keys"},
		{http.MethodGet, "/api/terms"},
		{http.MethodGet, "/api/profiles"},
		{http.MethodGet, "/api/secrets"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+plainKey)
		req.RemoteAddr = "198.51.100.6:1"
		w = httptest.NewRecorder()
		pub.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("peer key reached %s %s: status %d", tc.method, tc.path, w.Code)
		}
	}

	// Owner cookie, owner bearer, AACP_TOKEN, ?token=, and Origin do not open /peer/v1/.
	ownerBearer, err := srv.auth.IssueBearer(func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/session/token", nil)
		r.AddCookie(ownerCookie)
		return r
	}())
	if err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*http.Request){
		"owner cookie": func(r *http.Request) { r.AddCookie(ownerCookie) },
		"owner bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+ownerBearer) },
		"AACP_TOKEN":   func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+ownerToken) },
		"query token":  func(r *http.Request) { r.URL.RawQuery = "token=" + plainKey },
		"origin only":  func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8776") },
	} {
		req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		req.RemoteAddr = "198.51.100.7:1"
		req.Header.Set("Origin", "http://localhost:8776")
		mod(req)
		w = httptest.NewRecorder()
		pub.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s opened /peer/v1/hello: status %d", name, w.Code)
		}
		if acao := w.Header().Get("Access-Control-Allow-Origin"); acao != "" {
			t.Errorf("%s received CORS header %q on /peer/v1/", name, acao)
		}
	}

	// Local listener never serves /peer/v1/, while public, LAN, and TS do.
	localReq := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	localReq.Header.Set("Authorization", "Bearer "+plainKey)
	w = httptest.NewRecorder()
	local.ServeHTTP(w, localReq)
	if w.Code != http.StatusNotFound {
		t.Fatalf("local listener served /peer/v1/hello: status %d", w.Code)
	}
	for name, h := range map[string]http.Handler{"public": pub, "lan": lan, "ts": ts} {
		req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		req.Header.Set("Authorization", "Bearer "+plainKey)
		req.RemoteAddr = "198.51.100.8:1"
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s listener rejected valid peer key: %d %s", name, w.Code, w.Body.String())
		}
	}

	// Five misses trigger 429 with Retry-After.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		req.RemoteAddr = "198.51.100.99:1"
		req.Header.Set("Authorization", "Bearer wrong-peer-key")
		w = httptest.NewRecorder()
		pub.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("miss %d returned %d, want 401", i+1, w.Code)
		}
	}
	throttledReq := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	throttledReq.RemoteAddr = "198.51.100.99:1"
	throttledReq.Header.Set("Authorization", "Bearer "+plainKey)
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, throttledReq)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d retry=%q", w.Code, w.Header().Get("Retry-After"))
	}

	if strings.Contains(logs.String(), plainKey) {
		t.Fatalf("plaintext peer key appeared in logs")
	}
}

func TestPeerRevokeStopsStreamPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	agent := startAgent(t, chat.Reply{Total: 0})
	srv.chat = chat.New(agent.path)
	srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"alpha","sessionId":"11111111-1111-4111-8111-111111111111"}]}`)

	ts := httptest.NewServer(srv.handler(srv.publicGate()))
	defer ts.Close()

	keyID, plainKey, _ := createPeerKeyViaAPI(t, ts.Config.Handler, ownerCookie, "stream-key", store.PeerScopeConversations)

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/peer/v1/chat/stream?session=alpha", nil)
	req.Header.Set("Authorization", "Bearer "+plainKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream open failed: %d %q %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}

	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(resp.Body)
		done <- err
	}()

	revReq := httptest.NewRequest(http.MethodDelete, "/api/peer-keys/"+strconv.FormatInt(keyID, 10), nil)
	revReq.AddCookie(ownerCookie)
	rw := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rw, revReq)
	if rw.Code != http.StatusOK {
		t.Fatalf("DELETE /api/peer-keys/%d returned %d: %s", keyID, rw.Code, rw.Body.String())
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("revoked key did not close live SSE stream")
	}

	afterReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/peer/v1/hello", nil)
	afterReq.Header.Set("Authorization", "Bearer "+plainKey)
	afterResp, err := http.DefaultClient.Do(afterReq)
	if err != nil {
		t.Fatal(err)
	}
	afterResp.Body.Close()
	if afterResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked key returned %d, want 401", afterResp.StatusCode)
	}
}

func TestPeerHelloPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	h := srv.handler(srv.publicGate())
	_, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "hello-key", store.PeerScopeConversations)

	callHello := func(handler http.Handler) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		req.Header.Set("Authorization", "Bearer "+plainKey)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /peer/v1/hello returned %d: %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := callHello(h)
	id1, _ := first["panelId"].(string)
	if len(id1) != 36 {
		t.Fatalf("expected UUID panelId, got %q", id1)
	}
	if first["name"] != "NODE-01" || first["protocol"] != float64(1) || first["scope"] != store.PeerScopeConversations {
		t.Fatalf("unexpected hello response: %+v", first)
	}
	if actions, ok := first["actions"].([]any); !ok || len(actions) == 0 {
		t.Fatalf("hello missing actions list: %+v", first["actions"])
	}
	if routes, ok := first["routes"].([]any); !ok || len(routes) == 0 {
		t.Fatalf("hello missing routes list: %+v", first["routes"])
	}

	// A restarted server sharing the same DB returns the same panelId.
	srv2 := &Server{auth: srv.auth, db: srv.db, hostName: "NODE-01"}
	second := callHello(srv2.handler(srv2.publicGate()))
	if second["panelId"] != id1 {
		t.Fatalf("panelId changed across server instances: %v vs %v", second["panelId"], id1)
	}
}

func TestPeerSnapshotTrimmedPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	now := time.Now().Unix()
	reset := now + 3600
	snap := map[string]any{
		"bootId":     "boot-123",
		"at":         now,
		"sessionsAt": now,
		"host": map[string]any{
			"cpuPct": 77.5,
			"home":   "/home/secret-user",
			"layout": 1,
			"agents": []string{"claude", "codex"},
		},
		"procs":         map[string]any{"items": []map[string]any{{"pid": 999, "cmd": "secret-proc"}}},
		"probes":        []any{map[string]any{"url": "http://internal"}},
		"profiles":      []any{map[string]any{"name": "work", "configDir": "/secret/claude"}},
		"signIns":       map[string]any{"work": "alice@example.com"},
		"tokenSignIns":  map[string]any{"hash": "ok"},
		"models":        map[string]any{"contours": []any{}},
		"programs":      map[string]any{"claude": "/usr/local/bin/claude"},
		"codexReleases": map[string]any{"work": "1.0"},
		"agyReleases":   map[string]any{"work": "2.0"},
		"sessionNotes":  []string{"app: stalled", "collector warning"},
		"limits": map[string]any{
			"contours": []map[string]any{
				{
					"contour":   1,
					"profile":   "personal",
					"configDir": "/secret/personal",
					"signIn":    "owner@example.com",
					"at":        now,
					"ageSec":    60,
					"fiveHour":  map[string]any{"pct": 22.5, "resetsAt": reset},
					"codex": map[string]any{
						"codexHome": "/secret/codex",
						"signIn":    "codex-sign-in",
						"plan":      "pro",
						"at":        now,
						"ageSec":    1200,
						"sevenDay":  map[string]any{"pct": 40, "resetsAt": reset},
					},
					"gemini": map[string]any{
						"signIn":   "gemini-sign-in",
						"at":       now,
						"ageSec":   120,
						"fiveHour": map[string]any{"pct": 10, "resetsAt": reset},
					},
				},
			},
			"accounts": []map[string]any{
				{
					"contour":   2,
					"profile":   "work",
					"agent":     "claude",
					"account":   "alice-work",
					"accountId": 42,
					"configDir": "/secret/work/alice",
					"signIn":    "alice@work.example",
					"at":        now,
					"ageSec":    30,
					"fiveHour":  map[string]any{"pct": 55, "resetsAt": reset},
				},
			},
		},
		"sessions": []map[string]any{
			{
				"session":         "app",
				"title":           "App session",
				"sessionId":       "11111111-1111-4111-8111-111111111111",
				"agent":           "claude",
				"profile":         "personal",
				"contour":         1,
				"cwd":             "/secret/projects/app",
				"checkout":        "/secret/worktrees/app",
				"configDir":       "/secret/personal",
				"codexHome":       "/secret/codex",
				"agyHome":         "/secret/agy",
				"claudeBin":       "/secret/bin/claude",
				"pid":             12345,
				"res":             map[string]any{"mem": 500000},
				"heavyPlace":      2,
				"account":         map[string]any{"profile": "alice-work", "configDir": "/secret/work/alice"},
				"accountId":       42,
				"launch":          map[string]any{"env": map[string]string{"API_KEY": "secret"}},
				"container":       "secret-container",
				"status":          "idle",
				"statusUpdatedAt": now * 1000,
				"pct":             34,
				"model":           "claude-sonnet",
				"parent":          map[string]any{"session": "lead", "configDir": "/secret/lead"},
			},
		},
	}
	rawSnap, _ := json.Marshal(snap)
	srv.host = hostWith(t, string(rawSnap))

	h := srv.handler(srv.publicGate())
	_, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "snap-key", store.PeerScopeConversations)

	req := httptest.NewRequest(http.MethodGet, "/peer/v1/host", nil)
	req.Header.Set("Authorization", "Bearer "+plainKey)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/host returned %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, forbidden := range []string{
		"secret-user", "secret-proc", "/secret/", "alice@work.example",
		"owner@example.com", "alice-work", "codex-sign-in", "gemini-sign-in",
		"API_KEY", "secret-container", `"procs"`, `"cpuPct"`, `"configDir"`,
		`"codexHome"`, `"agyHome"`, `"claudeBin"`, `"accountId"`, `"cwd"`,
		`"checkout"`, `"heavyPlace"`, `"pid"`, `"res"`, `"signIn"`,
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("trimmed snapshot leaked %s: %s", forbidden, body)
		}
	}

	var got struct {
		HostName string           `json:"hostName"`
		Agents   []string         `json:"agents"`
		Sessions []map[string]any `json:"sessions"`
		Notes    []string         `json:"sessionNotes"`
		Limits   []struct {
			Contour int    `json:"contour"`
			Profile string `json:"profile"`
			Agents  []struct {
				Agent    string `json:"agent"`
				Fresh    bool   `json:"fresh"`
				FiveHour *struct {
					Pct      float64 `json:"pct"`
					ResetsAt int64   `json:"resetsAt"`
				} `json:"fiveHour"`
				SevenDay *struct {
					Pct      float64 `json:"pct"`
					ResetsAt int64   `json:"resetsAt"`
				} `json:"sevenDay"`
			} `json:"agents"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.HostName != "NODE-01" || len(got.Agents) != 2 || len(got.Sessions) != 1 || len(got.Notes) != 2 ||
		got.Notes[0] != "app: stalled" || got.Notes[1] != "collector warning" {
		t.Fatalf("missing required snapshot fields: %+v", got)
	}
	if got.Sessions[0]["session"] != "app" || got.Sessions[0]["status"] != "idle" || got.Sessions[0]["pct"] != float64(34) {
		t.Fatalf("session card fields missing: %+v", got.Sessions[0])
	}
	if len(got.Limits) != 2 {
		t.Fatalf("expected 2 contour limits entries (personal + anonymized work), got %+v", got.Limits)
	}
	if !got.Limits[0].Agents[0].Fresh || got.Limits[0].Agents[0].FiveHour.Pct != 22.5 {
		t.Fatalf("expected fresh claude limit 22.5%%, got %+v", got.Limits[0].Agents[0])
	}
	if got.Limits[0].Agents[1].Agent != "codex" || got.Limits[0].Agents[1].Fresh {
		t.Fatalf("expected stale codex limit, got %+v", got.Limits[0].Agents[1])
	}
	if got.Limits[1].Profile != "work" || len(got.Limits[1].Agents) != 1 || got.Limits[1].Agents[0].FiveHour.Pct != 55 {
		t.Fatalf("expected anonymized work account limit merged at 55%%, got %+v", got.Limits[1])
	}

	// Verify profileMap and session.project keep only non-path identity fields.
	enriched, err := json.Marshal(map[string]any{
		"at": now,
		"profileMap": []map[string]any{
			{
				"id":        1,
				"profile":   "personal",
				"default":   true,
				"codexHome": "/secret/codex-home",
				"accounts":  []map[string]any{{"id": 9, "name": "alice-acct", "agent": "claude"}},
				"groups": []map[string]any{
					{
						"name": "Core",
						"projects": []map[string]any{
							{
								"id":            1,
								"name":          "App",
								"comment":       "Main app",
								"session":       "app",
								"agent":         "claude",
								"path":          "/secret/app",
								"previousPaths": []string{"/secret/old-app"},
								"line":          map[string]any{"command": "claude"},
								"own":           []map[string]any{{"key": "model", "value": "opus"}},
								"bound":         map[string]int{"claude": 9},
							},
						},
					},
				},
			},
		},
		"sessions": []map[string]any{
			{
				"session": "app",
				"project": map[string]any{
					"id":      1,
					"name":    "App",
					"session": "app",
					"group":   "Core",
					"path":    "/secret/app",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	trimmedMap, err := trimPeerSnapshot(enriched)
	if err != nil {
		t.Fatal(err)
	}
	mapBody := string(trimmedMap)
	for _, forbidden := range []string{
		"/secret/", "alice-acct", `"codexHome"`, `"accounts"`, `"path"`,
		`"previousPaths"`, `"line"`, `"own"`, `"bound"`,
	} {
		if strings.Contains(mapBody, forbidden) {
			t.Errorf("trimmed profileMap/project leaked %s: %s", forbidden, mapBody)
		}
	}
	var gotMap struct {
		ProfileMap []struct {
			ID      int    `json:"id"`
			Profile string `json:"profile"`
			Default bool   `json:"default"`
			Groups  []struct {
				Name     string `json:"name"`
				Projects []struct {
					ID      int    `json:"id"`
					Name    string `json:"name"`
					Comment string `json:"comment"`
					Session string `json:"session"`
					Agent   string `json:"agent"`
				} `json:"projects"`
			} `json:"groups"`
		} `json:"profileMap"`
		Sessions []struct {
			Project map[string]any `json:"project"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(trimmedMap, &gotMap); err != nil {
		t.Fatal(err)
	}
	if len(gotMap.ProfileMap) != 1 || gotMap.ProfileMap[0].Profile != "personal" || !gotMap.ProfileMap[0].Default ||
		len(gotMap.ProfileMap[0].Groups) != 1 || gotMap.ProfileMap[0].Groups[0].Name != "Core" ||
		len(gotMap.ProfileMap[0].Groups[0].Projects) != 1 ||
		gotMap.ProfileMap[0].Groups[0].Projects[0].Comment != "Main app" ||
		gotMap.ProfileMap[0].Groups[0].Projects[0].Agent != "claude" {
		t.Fatalf("trimmed profileMap lost required fields: %+v", gotMap.ProfileMap)
	}
	if len(gotMap.Sessions) != 1 || gotMap.Sessions[0].Project["id"] != float64(1) ||
		gotMap.Sessions[0].Project["name"] != "App" || gotMap.Sessions[0].Project["session"] != "app" ||
		gotMap.Sessions[0].Project["group"] != "Core" {
		t.Fatalf("trimmed session.project lost required fields: %+v", gotMap.Sessions)
	}
}

func parseActionKinds(t *testing.T) []action.Kind {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join("..", "..", "internal", "action", "action.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []action.Kind
	seen := map[action.Kind]bool{}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := vs.Type.(*ast.Ident)
			if !ok || ident.Name != "Kind" {
				continue
			}
			for _, val := range vs.Values {
				lit, ok := val.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				k := action.Kind(s)
				if !seen[k] {
					seen[k] = true
					kinds = append(kinds, k)
				}
			}
		}
	}
	if len(kinds) < 40 {
		t.Fatalf("parsed only %d action kinds", len(kinds))
	}
	return kinds
}

func TestPeerActionsClassified(t *testing.T) {
	allowed := map[action.Kind]bool{
		action.SessionOpen: true, action.SessionResume: true, action.SessionClose: true,
		action.SessionRestart: true, action.SessionSend: true, action.SessionAnswer: true,
		action.SessionDismiss: true, action.SessionStop: true, action.SessionEscape: true,
		action.SessionFile: true, action.SessionCommand: true, action.SessionPermit: true,
		action.SessionUnqueue: true, action.SessionSet: true, action.SessionRename: true,
		action.TaskStop: true, action.AgentStop: true,
	}
	denied := map[action.Kind]bool{
		action.ContainerStart: true, action.ContainerStop: true, action.ContainerRestart: true,
		action.StackUp: true, action.StackDown: true,
		action.SessionBGAttach: true, action.SessionBGStop: true, action.SessionBGAdopt: true,
		action.SessionFreeze: true, action.SessionThaw: true,
		action.SessionReset: true, action.SessionConvert: true, action.SessionMove: true,
		action.SessionReady: true, action.SessionFinalize: true, action.SessionPrepareCancel: true,
		action.SessionKill: true, action.SessionLetter: true, action.SessionBackground: true,
		action.SessionShell: true, action.SessionMcp: true, action.SessionRemote: true,
		action.SessionRole: true, action.SessionChecklist: true, action.SessionIntent: true, action.SessionParent: true,
		action.SessionDetach: true, action.SessionSwitch: true, action.SessionPin: true,
		action.WindowOpen: true, action.WindowClose: true,
		action.TaskSummary: true, action.ObserverStop: true, action.AlarmCancel: true,
		action.ObserverStart: true, action.AlarmSet: true,
		action.ProjectCreate: true, action.ProjectMove: true, action.ProjectPause: true,
		action.HostShutdown: true,
		action.AccountMake:  true, action.AccountDrop: true, action.AccountGuard: true,
		action.AccountLogin: true, action.AccountToken: true, action.AccountUntoken: true,
		action.TermStart: true, action.TermPeek: true, action.TermClose: true,
		action.TmuxClose: true, action.TermRename: true, action.TermConsole: true,
		action.SecretPut: true, action.SecretDrop: true, action.PluginAction: true,
		action.CodexUpdate: true, action.ClaudeUpdate: true,
		action.ActRun: true, action.ActStop: true, action.ActWithdraw: true, action.ActCancel: true,
	}

	policy := peerScopePolicies[store.PeerScopeConversations]
	for _, k := range parseActionKinds(t) {
		inAllow, inDeny := allowed[k], denied[k]
		if inAllow == inDeny {
			t.Errorf("action kind %q must be explicitly in either allowed or denied (allow=%v deny=%v)", k, inAllow, inDeny)
		}
		if policy.actionOK[k] != inAllow {
			t.Errorf("policy mismatch for action %q: policy=%v expected=%v", k, policy.actionOK[k], inAllow)
		}
	}
	for _, k := range action.Kinds {
		if !allowed[k] && !denied[k] {
			t.Errorf("action.Kinds entry %q is unclassified", k)
		}
	}

	// Verify runtime refusal for every denied kind, unknown kind, and act-bearing session.send.
	srv, ownerCookie, _ := newPeerPanelServer(t)
	execClient, fake := startFakeExec(t, action.Response{OK: true})
	srv.exec = execClient
	h := srv.handler(srv.publicGate())
	_, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "act-key", store.PeerScopeConversations)

	sendOp := func(opID, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+plainKey)
		req.Header.Set(peerOpHeader, opID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	n := 1
	for k := range denied {
		opID := "33333333-3333-4333-8333-" + strings.Repeat("0", 12-len(strconv.Itoa(n))) + strconv.Itoa(n)
		n++
		if code := sendOp(opID, `{"kind":"`+string(k)+`","target":"app","params":{}}`); code != http.StatusForbidden {
			t.Errorf("denied action %q returned %d, want 403", k, code)
		}
	}
	if code := sendOp("44444444-4444-4444-8444-444444444444", `{"kind":"future.action","target":"app"}`); code != http.StatusForbidden {
		t.Errorf("unknown action returned %d, want 403", code)
	}
	if code := sendOp("55555555-5555-4555-8555-555555555555", `{"kind":"session.send","target":"app","params":{"act":"a1","text":"yes"}}`); code != http.StatusForbidden {
		t.Errorf("session.send with act returned %d, want 403", code)
	}
	select {
	case req := <-fake.got:
		t.Fatalf("denied action reached executor: %+v", req)
	default:
	}

	// Unknown scope allows nothing even if middleware were bypassed.
	req := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(`{"kind":"session.send","target":"app"}`))
	req.Header.Set(peerOpHeader, "66666666-6666-4666-8666-666666666666")
	req = req.WithContext(context.WithValue(req.Context(), peerPanelKey{}, store.PeerKey{ID: 99, Scope: "unknown"}))
	w := httptest.NewRecorder()
	srv.apiPeerActions(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("unknown scope returned %d, want 403", w.Code)
	}
}

func TestPeerRoutesClassified(t *testing.T) {
	mapped := map[string]string{
		"GET /api/host":               "GET /peer/v1/host",
		"GET /api/chat":               "GET /peer/v1/chat",
		"GET /api/chat/stream":        "GET /peer/v1/chat/stream",
		"GET /api/chat/previous":      "GET /peer/v1/chat/previous",
		"GET /api/chat/search":        "GET /peer/v1/chat/search",
		"GET /api/chat/image":         "GET /peer/v1/chat/image",
		"GET /api/chat/call":          "GET /peer/v1/chat/call",
		"GET /api/chat/text":          "GET /peer/v1/chat/text",
		"GET /api/chat/task":          "GET /peer/v1/chat/task",
		"GET /api/chat/observer":      "GET /peer/v1/chat/observer",
		"GET /api/chat/agent":         "GET /peer/v1/chat/agent",
		"GET /api/chat/file":          "GET /peer/v1/chat/file",
		"GET /api/chat/file/download": "GET /peer/v1/chat/file/download",
		"GET /api/chat/file/page":     "GET /peer/v1/chat/file/page",
		"GET /api/sessions/archive":   "GET /peer/v1/sessions/archive",
		"GET /api/sessions/names":     "GET /peer/v1/sessions/names",
		"GET /api/session/permission": "GET /peer/v1/session/permission",
		"GET /api/session/models":     "GET /peer/v1/session/models",
		"GET /api/session/commands":   "GET /peer/v1/session/commands",
		"GET /api/session/intent":     "GET /peer/v1/session/intent",
		"GET /api/codex/models":       "GET /peer/v1/codex/models",
		"GET /api/agy/models":         "GET /peer/v1/agy/models",
		"POST /api/actions":           "POST /peer/v1/actions",
	}
	denied := map[string]bool{
		"GET /api/endpoints": true, "GET /api/session/token": true,
		"GET /api/tree": true, "GET /api/stream": true, "GET /api/logs": true,
		"GET /api/shutdown": true, "GET /api/procs": true,
		"GET /api/history": true, "GET /api/history/top": true, "GET /api/history/sessions": true, "GET /api/history/net": true,
		"GET /api/alerts": true, "POST /api/alerts/{id}/ack": true,
		"POST /api/service-alerts": true, "POST /api/service-alerts/{id}/ack": true,
		"GET /api/repo/refs": true, "GET /api/repo/changes": true, "GET /api/repo/tree": true, "GET /api/repo/find": true, "GET /api/repo/search": true,
		"GET /api/repo/file": true, "GET /api/repo/diff": true, "GET /api/repo/commit": true, "GET /api/repo/blame": true,
		"GET /api/reviews": true, "POST /api/reviews": true, "GET /api/reviews/{id}": true, "PUT /api/reviews/{id}": true,
		"POST /api/reviews/{id}/file": true, "POST /api/reviews/{id}/sent": true, "DELETE /api/reviews/{id}": true,
		"POST /api/acts": true, "POST /api/turn": true, "POST /api/checklist/idle": true,
		"GET /api/acts": true, "GET /api/acts/{id}": true,
		"GET /api/briefs": true, "GET /api/briefs/{id}": true, "PUT /api/briefs/{id}": true,
		"POST /api/briefs/{id}/send": true, "POST /api/briefs/{id}/dismiss": true, "DELETE /api/briefs/{id}": true,
		"GET /api/secrets":   true,
		"GET /api/artifacts": true, "GET /api/artifacts/{id}": true, "GET /api/artifacts/{id}/page": true,
		"GET /api/plugins": true, "POST /api/plugins/install": true, "GET /api/plugins/versions/{id}": true,
		"POST /api/plugins/versions/{id}/approve": true, "POST /api/plugins/versions/{id}/reject": true,
		"GET /api/plugins/instances": true, "POST /api/plugins/instances": true,
		"GET /api/plugins/instances/{id}": true, "PATCH /api/plugins/instances/{id}": true, "DELETE /api/plugins/instances/{id}": true,
		"PUT /api/plugins/instances/{id}/secrets/{secretId}": true, "DELETE /api/plugins/instances/{id}/secrets/{secretId}": true,
		"GET /api/plugins/instances/{id}/chip": true, "POST /api/plugins/instances/{id}/chip": true,
		"GET /api/plugins/instances/{id}/views/{viewId}": true, "POST /api/plugins/instances/{id}/views/{viewId}": true,
		"GET /api/plugins/instances/{id}/views/{viewId}/filter-values": true,
		"GET /api/plugins/instances/{id}/settings/{field}/options":     true,
		"GET /api/plugins/instances/{id}/tools":                        true, "GET /api/plugins/instances/{id}/pages/{pageId}": true,
		"DELETE /api/plugins/{id}": true, "GET /api/plugins/icons/{id}": true, "GET /api/plugins/icons/{id}/{key}": true,
		"POST /api/plugins/agent/tools": true, "POST /api/plugins/agent/call": true,
		"GET /api/usage/summary": true, "GET /api/usage/series": true, "GET /api/usage/breakdown": true,
		"GET /api/usage/models": true, "GET /api/usage/tools": true, "GET /api/usage/contours": true,
		"GET /api/usage/scan": true, "POST /api/usage/scan": true,
		"GET /api/profiles": true, "GET /api/profiles/schema": true, "GET /api/profiles/journal": true,
		"POST /api/profiles/journal/{id}/undo": true, "POST /api/profiles": true, "PATCH /api/profiles/{id}": true,
		"DELETE /api/profiles/{id}": true, "POST /api/profiles/{id}/preview": true, "POST /api/profiles/{id}/unpin": true,
		"POST /api/profiles/{id}/rules": true, "PATCH /api/contour-rules/{id}": true, "DELETE /api/contour-rules/{id}": true,
		"PUT /api/profiles/{id}/rules/order": true, "PUT /api/profiles/order": true,
		"POST /api/profiles/{id}/groups": true, "PUT /api/profiles/{id}/groups/order": true,
		"PATCH /api/groups/{id}": true, "POST /api/groups/{id}/preview": true, "DELETE /api/groups/{id}": true,
		"POST /api/groups/{id}/move": true, "POST /api/groups/{id}/projects": true, "PUT /api/groups/{id}/projects/order": true,
		"PATCH /api/projects/{id}": true, "POST /api/projects/{id}/preview": true, "DELETE /api/projects/{id}": true,
		"POST /api/profiles/{id}/accounts": true, "PATCH /api/accounts/{id}": true, "DELETE /api/accounts/{id}": true,
		"POST /api/accounts/{id}/login": true, "PUT /api/accounts/{id}/token": true, "DELETE /api/accounts/{id}/token": true,
		"PUT /api/profiles/{id}/bindings/{agent}": true, "DELETE /api/profiles/{id}/bindings/{agent}": true,
		"PUT /api/groups/{id}/bindings/{agent}": true, "DELETE /api/groups/{id}/bindings/{agent}": true,
		"PUT /api/projects/{id}/bindings/{agent}": true, "DELETE /api/projects/{id}/bindings/{agent}": true,
		"GET /api/tasks": true, "GET /api/tasks/board": true, "GET /api/tasks/numbers": true, "GET /api/tasks/period": true,
		"GET /api/tasks/summary": true, "POST /api/tasks/summary": true,
		"PATCH /api/tasks/summary/items/{id}": true, "POST /api/tasks/summary/{id}/voiced": true,
		"GET /api/projects/{id}/tasks/{number}": true,
		"POST /api/tasks/import":                true, "POST /api/tasks/registry": true, "POST /api/tasks/writer": true,
		"POST /api/contour-rules/session": true, "POST /api/contour-rules/tool": true,
		"POST /api/disk/hidden": true, "DELETE /api/disk/hidden": true,
		"GET /api/probes": true, "GET /api/settings": true,
		"GET /api/settings/sessions": true, "PUT /api/settings/sessions": true,
		"GET /api/settings/brief-guide": true, "PUT /api/settings/brief-guide": true,
		"GET /api/degradations": true, "GET /api/actions": true, "GET /api/exec": true,
		"GET /api/session/window": true, "GET /api/session/switch": true, "GET /api/session/mcp": true,
		"GET /api/session/processes": true, "GET /api/session/status": true, "GET /api/session/task": true, "GET /api/session/restart-policy": true,
		"GET /api/session/setup": true, "POST /api/session/btw": true, "GET /api/faults": true,
		"GET /api/devices": true, "PATCH /api/devices/{id}": true, "DELETE /api/devices/{id}": true,
		"GET /api/peer-keys": true, "POST /api/peer-keys": true, "DELETE /api/peer-keys/{id}": true,
		"GET /api/nodes": true, "POST /api/nodes": true, "PATCH /api/nodes/{id}": true,
		"DELETE /api/nodes/{id}": true, "POST /api/nodes/{id}/check": true,
		"POST /api/enroll/code": true,
		"GET /api/push/key":     true, "GET /api/push/subscription": true, "POST /api/push/subscription": true,
		"DELETE /api/push/subscription": true, "POST /api/push/test": true, "GET /api/push/prefs": true,
		"PUT /api/push/prefs": true, "POST /api/push/quiet": true,
		"GET /api/term": true, "GET /api/term/stream": true, "POST /api/term/input": true,
		"POST /api/term/size": true, "GET /api/terms": true,
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "routes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	policy := peerScopePolicies[store.PeerScopeConversations]
	found := 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 1 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		pattern, err := strconv.Unquote(lit.Value)
		if err != nil || !strings.Contains(pattern, " /api/") {
			return true
		}
		found++
		peerRoute, inMapped := mapped[pattern]
		inDenied := denied[pattern]
		if inMapped == inDenied {
			t.Errorf("route %q must be explicitly in either mapped or denied (mapped=%v denied=%v)", pattern, inMapped, inDenied)
		}
		if inMapped && !policy.routeOK[peerRoute] {
			t.Errorf("mapped route %q -> %q missing from conversations policy", pattern, peerRoute)
		}
		if inDenied {
			if _, path, ok := strings.Cut(pattern, " /api/"); ok {
				if method, _, ok := strings.Cut(pattern, " "); ok && policy.routeOK[method+" /peer/v1/"+path] {
					t.Errorf("denied route %q is unexpectedly allowed in peer policy", pattern)
				}
			}
		}
		return true
	})
	if found < 80 {
		t.Fatalf("parsed only %d /api/ routes from routes.go", found)
	}

	srv, ownerCookie, _ := newPeerPanelServer(t)
	h := srv.handler(srv.publicGate())
	_, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "route-key", store.PeerScopeConversations)
	for _, path := range []string{"/peer/v1/tree", "/peer/v1/terms", "/peer/v1/profiles", "/peer/v1/secrets", "/peer/v1/peer-keys", "/peer/v1/procs"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+plainKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("denied path %s returned %d, want 404/405", path, w.Code)
		}
	}
}

func TestPeerActionIdempotencyPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	sock := socketPath(t, "exec.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	got := make(chan action.Request, 8)
	release := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var req action.Request
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					return
				}
				got <- req
				if req.Text == "hold-me" {
					<-release
				}
				_ = json.NewEncoder(conn).Encode(action.Response{ID: req.ID, OK: true, Detail: "sent"})
			}()
		}
	}()
	srv.exec = action.NewClient(sock, execTimeout)
	h := srv.handler(srv.publicGate())
	_, key1, _ := createPeerKeyViaAPI(t, h, ownerCookie, "idem-1", store.PeerScopeConversations)
	_, key2, _ := createPeerKeyViaAPI(t, h, ownerCookie, "idem-2", store.PeerScopeConversations)

	doOp := func(ctx context.Context, key, opID, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+key)
		if opID != "" {
			req.Header.Set(peerOpHeader, opID)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	// Missing or invalid X-Operation returns 400.
	if code, _ := doOp(context.Background(), key1, "", `{"kind":"session.send","target":"alpha","params":{"text":"hi"}}`); code != http.StatusBadRequest {
		t.Fatalf("missing X-Operation returned %d, want 400", code)
	}
	if code, _ := doOp(context.Background(), key1, "not-a-uuid", `{"kind":"session.send","target":"alpha","params":{"text":"hi"}}`); code != http.StatusBadRequest {
		t.Fatalf("invalid X-Operation returned %d, want 400", code)
	}

	// Dropped client mid-flight: concurrent retry -> 409 "under way", different body -> 422,
	// and retry after completion replays the saved 200 without hitting executor again.
	opHold := "77777777-7777-4777-8777-777777777777"
	holdBody := `{"kind":"session.send","target":"alpha","params":{"text":"hold-me"}}`
	dropCtx, cancelDrop := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		doOp(dropCtx, key1, opHold, holdBody)
	}()
	firstReq := <-got
	if firstReq.Device != "peer:idem-1" {
		t.Fatalf("expected device peer:idem-1, got %q", firstReq.Device)
	}

	if code, body := doOp(context.Background(), key1, opHold, holdBody); code != http.StatusConflict || !strings.Contains(body, "under way") {
		t.Fatalf("in-flight duplicate expected 409 under way, got %d %s", code, body)
	}
	if code, body := doOp(context.Background(), key1, opHold, `{"kind":"session.send","target":"alpha","params":{"text":"other"}}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("mismatched body expected 422, got %d %s", code, body)
	}
	cancelDrop()
	close(release)
	<-done1

	code, body := doOp(context.Background(), key1, opHold, holdBody)
	if code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("replay after completion failed: %d %s", code, body)
	}
	select {
	case extra := <-got:
		t.Fatalf("duplicate operation executed twice: %+v", extra)
	default:
	}

	// Same operation id under a second key executes independently.
	if code, _ := doOp(context.Background(), key2, opHold, holdBody); code != http.StatusOK {
		t.Fatalf("same op id on key2 returned %d, want 200", code)
	}
	if secondReq := <-got; secondReq.Device != "peer:idem-2" {
		t.Fatalf("expected device peer:idem-2, got %q", secondReq.Device)
	}

	// Uploaded file bytes never land in peer_operations.
	opFile := "88888888-8888-4888-8888-888888888888"
	secretBytes := "file-payload-must-not-be-stored"
	encoded := base64.StdEncoding.EncodeToString([]byte(secretBytes))
	fileBody := `{"kind":"session.file","target":"alpha","params":{"files":[{"name":"note.txt","data":"` + encoded + `"}]}}`
	if code, resp := doOp(context.Background(), key1, opFile, fileBody); code != http.StatusOK {
		t.Fatalf("session.file returned %d: %s", code, resp)
	}
	<-got
	if code, resp := doOp(context.Background(), key1, opFile, fileBody); code != http.StatusOK {
		t.Fatalf("session.file replay returned %d: %s", code, resp)
	}
	select {
	case extra := <-got:
		t.Fatalf("session.file executed twice: %+v", extra)
	default:
	}

	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var respSaved []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT response_body FROM peer_operations WHERE operation_id = $1::uuid`, opFile).Scan(&respSaved); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(respSaved, []byte(secretBytes)) || bytes.Contains(respSaved, []byte(encoded)) {
		t.Fatalf("peer_operations stored uploaded file bytes")
	}
}

func TestPeerActionRestartUnknownPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	h := srv.handler(srv.publicGate())
	keyID, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "restart-key", store.PeerScopeConversations)

	opID := "99999999-9999-4999-8999-999999999999"
	body := `{"kind":"session.send","target":"alpha","params":{"text":"in-flight"}}`
	sum := sha256.Sum256([]byte(body))
	if _, created, err := srv.db.BeginPeerOperation(context.Background(), keyID, opID, sum[:]); err != nil || !created {
		t.Fatalf("seed running op failed: created=%v err=%v", created, err)
	}

	// Open a fresh store against the same test database to simulate service restart recovery.
	restarted, err := store.New(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.Open(context.Background()); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+plainKey)
	req.Header.Set(peerOpHeader, opID)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unknown") {
		t.Fatalf("expected 409 unknown after restart, got %d %s", w.Code, w.Body.String())
	}

	// A running operation older than its action timeout + margin is treated as unknown without restart.
	staleOpID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	staleBody := `{"kind":"session.send","target":"alpha","params":{"text":"stale"}}`
	staleSum := sha256.Sum256([]byte(staleBody))
	if _, created, err := srv.db.BeginPeerOperation(context.Background(), keyID, staleOpID, staleSum[:]); err != nil || !created {
		t.Fatalf("seed stale running op failed: created=%v err=%v", created, err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(),
		`UPDATE peer_operations SET created_at = now() - interval '1 hour' WHERE key_id = $1 AND operation_id = $2::uuid`,
		keyID, staleOpID); err != nil {
		t.Fatal(err)
	}
	staleReq := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(staleBody))
	staleReq.Header.Set("Authorization", "Bearer "+plainKey)
	staleReq.Header.Set(peerOpHeader, staleOpID)
	sw := httptest.NewRecorder()
	h.ServeHTTP(sw, staleReq)
	if sw.Code != http.StatusConflict || !strings.Contains(sw.Body.String(), "unknown") {
		t.Fatalf("expected 409 unknown for stale running op, got %d %s", sw.Code, sw.Body.String())
	}
}

func TestPeerHelloActionsReachablePG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	execClient, fake := startFakeExec(t, action.Response{OK: true, Detail: "ok"})
	srv.exec = execClient
	agent := startAgent(t, map[string]any{
		"ok": true,
		"archive": chat.ArchivePage{
			Rows: []chat.ArchiveRow{{
				SessionID: "11111111-1111-4111-8111-111111111112",
				Name:      "alpha",
				CWD:       "/srv/demo",
			}},
		},
	})
	srv.chat = chat.New(agent.path)
	srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"alpha","sessionId":"11111111-1111-4111-8111-111111111111","cwd":"/srv/demo"}]}`)

	h := srv.handler(srv.publicGate())
	_, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "reach-key", store.PeerScopeConversations)

	helloReq := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	helloReq.Header.Set("Authorization", "Bearer "+plainKey)
	hw := httptest.NewRecorder()
	h.ServeHTTP(hw, helloReq)
	if hw.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/hello returned %d: %s", hw.Code, hw.Body.String())
	}
	var hello struct {
		Actions []string `json:"actions"`
	}
	if err := json.Unmarshal(hw.Body.Bytes(), &hello); err != nil {
		t.Fatal(err)
	}
	if len(hello.Actions) == 0 {
		t.Fatal("hello returned no actions")
	}

	bodies := map[string]string{
		string(action.AgentStop):      `{"kind":"agent.stop","target":"alpha","params":{"id":"agent-1"}}`,
		string(action.SessionAnswer):  `{"kind":"session.answer","target":"alpha","params":{"ask":"ask-1","picks":[[1]]}}`,
		string(action.SessionClose):   `{"kind":"session.close","target":"alpha","params":{}}`,
		string(action.SessionCommand): `{"kind":"session.command","target":"alpha","params":{"command":"compact"}}`,
		string(action.SessionDismiss): `{"kind":"session.dismiss","target":"alpha","params":{"ask":"ask-1"}}`,
		string(action.SessionEscape):  `{"kind":"session.escape","target":"alpha","params":{}}`,
		string(action.SessionFile):    `{"kind":"session.file","target":"alpha","params":{"files":[{"name":"a.txt","data":"aGk="}]}}`,
		string(action.SessionOpen):    `{"kind":"session.open","target":"alpha","params":{}}`,
		string(action.SessionPermit):  `{"kind":"session.permit","target":"alpha","params":{"option":1,"dialog":"fp-1"}}`,
		string(action.SessionRename):  `{"kind":"session.rename","target":"alpha","params":{"name":"alpha-two"}}`,
		string(action.SessionRestart): `{"kind":"session.restart","target":"alpha","params":{}}`,
		string(action.SessionResume):  `{"kind":"session.resume","target":"alpha","params":{"session":"11111111-1111-4111-8111-111111111112"}}`,
		string(action.SessionSend):    `{"kind":"session.send","target":"alpha","params":{"text":"hello"}}`,
		string(action.SessionSet):     `{"kind":"session.set","target":"alpha","params":{"mode":"plan"}}`,
		string(action.SessionStop):    `{"kind":"session.stop","target":"alpha","params":{}}`,
		string(action.SessionUnqueue): `{"kind":"session.unqueue","target":"alpha","params":{"messageId":"11111111-1111-4111-8111-111111111199"}}`,
		string(action.TaskStop):       `{"kind":"task.stop","target":"alpha","params":{"id":"task-1"}}`,
	}

	for i, kind := range hello.Actions {
		body, ok := bodies[kind]
		if !ok {
			t.Fatalf("missing test payload for hello action %q", kind)
		}
		opID := "bbbbbbbb-bbbb-4bbb-8bbb-" + strings.Repeat("0", 12-len(strconv.Itoa(i+1))) + strconv.Itoa(i+1)
		req := httptest.NewRequest(http.MethodPost, "/peer/v1/actions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+plainKey)
		req.Header.Set(peerOpHeader, opID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("hello action %q returned %d: %s", kind, w.Code, w.Body.String())
			continue
		}
		select {
		case got := <-fake.got:
			if string(got.Kind) != kind {
				t.Errorf("hello action %q reached executor as %q", kind, got.Kind)
			}
		case <-time.After(time.Second):
			t.Errorf("hello action %q did not reach executor", kind)
		}
	}
}

func TestTrimPeerSnapshotSessionNotes(t *testing.T) {
	raw, err := json.Marshal(map[string]any{
		"at":           1700000000,
		"sessionNotes": []string{"app: stalled", "", "the session collector crashed: boom"},
		"sessions":     []map[string]any{{"session": "app"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	trimmed, err := trimPeerSnapshot(raw)
	if err != nil {
		t.Fatalf("trimPeerSnapshot rejected string sessionNotes: %v", err)
	}
	var got struct {
		Notes []string `json:"sessionNotes"`
	}
	if err := json.Unmarshal(trimmed, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Notes) != 2 || got.Notes[0] != "app: stalled" || got.Notes[1] != "the session collector crashed: boom" {
		t.Fatalf("unexpected trimmed sessionNotes: %+v", got.Notes)
	}
}

func TestPeerHostViewingClearsCalledAndMarksSeenPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	srv, ownerCookie, _ := newPeerPanelServer(t)
	srv.host = hostWith(t, liveSnapshot)
	h := srv.handler(srv.publicGate())
	keyID, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "viewer-key", store.PeerScopeConversations)

	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	cleanup := func() {
		pool.Exec(context.Background(), `DELETE FROM peer_session_views WHERE key_id = $1`, keyID)
		pool.Exec(context.Background(), `DELETE FROM acts WHERE conversation = $1 AND kind = 'call'`, sentinelID)
		pool.Exec(context.Background(), `DELETE FROM session_seen WHERE conversation = $1`, sentinelID)
	}
	cleanup()
	t.Cleanup(cleanup)

	poll := func(path string) []byte {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+plainKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}

	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	first := at.Format(time.RFC3339)
	w := &watcher{srv: srv}
	sessions := []notify.Session{{ID: sentinelID, Name: "sentinel"}}
	w.markCalls(ctx, []chat.SessionNote{{SessionID: sentinelID, Text: "Need input", At: first}}, sessions)

	if got := calledOf(t, poll("/peer/v1/host")); got != first {
		t.Fatalf("expected called=%q before viewing, got %q", first, got)
	}

	if got := calledOf(t, poll("/peer/v1/host?viewing=sentinel")); got != "" {
		t.Fatalf("viewing via peer host did not clear called: %q", got)
	}
	peerSeen, err := srv.db.SessionViews().WatchingPeer(ctx, "sentinel", time.Minute)
	if err != nil || len(peerSeen) != 1 || peerSeen[0] != keyID {
		t.Fatalf("WatchingPeer returned %v (%v), want [%d]", peerSeen, err, keyID)
	}
	seenAt := seenOf(t, poll("/peer/v1/host?viewing=sentinel"))
	if _, err := time.Parse(time.RFC3339Nano, seenAt); err != nil {
		t.Fatalf("peer viewing did not record seenAt: %q (%v)", seenAt, err)
	}

	// A call arriving while the peer key has the session open is recorded as seen.
	second := at.Add(5 * time.Minute).Format(time.RFC3339)
	w.markCalls(ctx, []chat.SessionNote{{SessionID: sentinelID, Text: "Second call", At: second}}, sessions)
	if got := calledOf(t, poll("/peer/v1/host")); got != "" {
		t.Fatalf("call arriving while peer was viewing stayed marked: %q", got)
	}

	// A background poll without viewing preserves the peer view mark.
	peerSeen, err = srv.db.SessionViews().WatchingPeer(ctx, "sentinel", time.Minute)
	if err != nil || len(peerSeen) != 1 || peerSeen[0] != keyID {
		t.Fatalf("poll without viewing cleared peer view: %v (%v)", peerSeen, err)
	}

	// An explicit empty viewing parameter clears the peer view mark.
	poll("/peer/v1/host?viewing=")
	peerSeen, err = srv.db.SessionViews().WatchingPeer(ctx, "sentinel", time.Minute)
	if err != nil || len(peerSeen) != 0 {
		t.Fatalf("poll with empty viewing did not clear peer view: %v (%v)", peerSeen, err)
	}
}

func TestTrimPeerSnapshotPreservesAtMs(t *testing.T) {
	withMs, err := json.Marshal(map[string]any{
		"at":       1700000000,
		"atMs":     1700000000123,
		"sessions": []map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	trimmed, err := trimPeerSnapshot(withMs)
	if err != nil {
		t.Fatalf("trimPeerSnapshot failed: %v", err)
	}
	var got struct {
		At   int64  `json:"at"`
		AtMs *int64 `json:"atMs"`
	}
	if err := json.Unmarshal(trimmed, &got); err != nil {
		t.Fatal(err)
	}
	if got.AtMs == nil || *got.AtMs != 1700000000123 {
		t.Fatalf("atMs = %v, want 1700000000123", got.AtMs)
	}

	withoutMs, err := json.Marshal(map[string]any{
		"at":       1700000000,
		"sessions": []map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	trimmed, err = trimPeerSnapshot(withoutMs)
	if err != nil {
		t.Fatalf("trimPeerSnapshot without atMs failed: %v", err)
	}
	if strings.Contains(string(trimmed), `"atMs"`) {
		t.Fatalf("zero atMs should be omitted, got %s", trimmed)
	}
}

func TestPeerHostAtMsThroughReader(t *testing.T) {
	srv := &Server{
		host:     hostWith(t, `{"at":1700000000,"atMs":1700000000789,"sessions":[]}`),
		hostName: "NODE-MS",
	}
	payload, err := srv.hostSnapshot(context.Background())
	if err != nil {
		t.Fatalf("hostSnapshot failed: %v", err)
	}
	trimmed, err := trimPeerSnapshot(payload)
	if err != nil {
		t.Fatalf("trimPeerSnapshot failed: %v", err)
	}
	var got struct {
		AtMs int64 `json:"atMs"`
	}
	if err := json.Unmarshal(trimmed, &got); err != nil {
		t.Fatal(err)
	}
	if got.AtMs != 1700000000789 {
		t.Fatalf("atMs through host.Reader + trimPeerSnapshot = %d, want 1700000000789", got.AtMs)
	}
}
