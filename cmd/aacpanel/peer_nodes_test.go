package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/store"
	"aacpanel/internal/testdb"
)

var extraDBSeq atomic.Int64

func newExtraTestDB(t *testing.T) *store.Store {
	t.Helper()
	base := testdb.DSN(t)
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	adminURL := *u
	adminURL.Path = "/postgres"

	name := fmt.Sprintf("aacpanel_test_peer_%d_%d", time.Now().UnixNano(), extraDBSeq.Add(1))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		admin.Close(ctx)
		t.Fatal(err)
	}
	admin.Close(ctx)

	targetURL := *u
	targetURL.Path = "/" + name
	db, err := store.New(targetURL.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Open(ctx); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		c, err := pgx.Connect(cleanCtx, adminURL.String())
		if err != nil {
			return
		}
		defer c.Close(cleanCtx)
		_, _ = c.Exec(cleanCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
	return db
}

func newPanelWithDB(t *testing.T, db *store.Store, hostName string) (*Server, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	guard, err := auth.New("secret-"+hostName+"-0123456789abcdef", auth.SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	devices := auth.NewStore(db)
	guard.UseDevices(devices)
	devID, err := devices.Add(ctx, &auth.Device{
		Name:            "owner-" + hostName,
		CredentialID:    []byte("cred-" + hostName + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)),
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
	cw := httptest.NewRecorder()
	guard.IssueDevice(cw, false, devID)
	cookies := cw.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("failed to issue owner session cookie")
	}
	return &Server{
		auth:     guard,
		db:       db,
		hostName: hostName,
		passkey:  passkey,
	}, cookies[0]
}

func ownerJSON(t *testing.T, h http.Handler, cookie *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestNodeAddrAndContentType(t *testing.T) {
	okAddrs := []struct{ raw, want string }{
		{"https://panel.example.com", "https://panel.example.com"},
		{"https://panel.example.com:8443/", "https://panel.example.com:8443"},
		{"http://127.0.0.1:8776", "http://127.0.0.1:8776"},
		{"http://localhost:8776", "http://localhost:8776"},
		{"http://[::1]:8776", "http://[::1]:8776"},
	}
	for _, tc := range okAddrs {
		got, err := validateNodeAddress(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("validateNodeAddress(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}
	badAddrs := []string{
		"",
		"ftp://panel.example.com",
		"http://panel.example.com",
		"http://192.168.1.5:8776",
		"https://user:pass@panel.example.com",
		"https://panel.example.com/sub",
		"https://panel.example.com?x=1",
		"https://panel.example.com#frag",
		"https://panel.example.com:99999",
		"https://panel.example.com\r\nX: y",
	}
	for _, raw := range badAddrs {
		if got, err := validateNodeAddress(raw); err == nil {
			t.Errorf("validateNodeAddress(%q) accepted as %q", raw, got)
		}
	}
	if _, ok := parsePeerContentType("image/png\r\nX-Injected: 1"); ok {
		t.Error("parsePeerContentType accepted CRLF")
	}
	if mt, ok := parsePeerContentType("Application/JSON; charset=utf-8"); !ok || mt != "application/json" {
		t.Errorf("unexpected parsePeerContentType result: %q %v", mt, ok)
	}
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 1}
	if !hasRasterImageMagic("image/png", png) {
		t.Error("real PNG rejected")
	}
	if hasRasterImageMagic("image/png", []byte(`<svg onload=alert(1)>`)) {
		t.Error("SVG passed PNG magic check")
	}
	if got := downloadBaseName("../../etc/evil\r\nname.txt"); got != "evilname.txt" {
		t.Errorf("downloadBaseName unexpected: %q", got)
	}
}

func TestPeerNodesCRUDAndHelloPG(t *testing.T) {
	mainDB := sharedDB(t)
	remoteDB := newExtraTestDB(t)
	otherDB := newExtraTestDB(t)

	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-01")
	remoteSrv, remoteCookie := newPanelWithDB(t, remoteDB, "REMOTE-01")
	otherSrv, otherCookie := newPanelWithDB(t, otherDB, "OTHER-01")

	// Set a bogus HTTP proxy to verify outbound peer clients ignore environment proxies.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")

	mainH := mainSrv.handler(mainSrv.publicGate())
	remoteTS := httptest.NewServer(remoteSrv.handler(remoteSrv.publicGate()))
	defer remoteTS.Close()
	otherTS := httptest.NewServer(otherSrv.handler(otherSrv.publicGate()))
	defer otherTS.Close()
	mainSelfTS := httptest.NewServer(mainH)
	defer mainSelfTS.Close()

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)

	_, remoteKey, _ := createPeerKeyViaAPI(t, remoteTS.Config.Handler, remoteCookie, "to-main", store.PeerScopeConversations)
	_, remoteKey2, _ := createPeerKeyViaAPI(t, remoteTS.Config.Handler, remoteCookie, "to-main-2", store.PeerScopeConversations)
	_, otherKey, _ := createPeerKeyViaAPI(t, otherTS.Config.Handler, otherCookie, "to-main", store.PeerScopeConversations)
	_, selfKey, _ := createPeerKeyViaAPI(t, mainH, mainCookie, "self", store.PeerScopeConversations)

	// Unsupported protocol version refused.
	badProto := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"panelId": "dddddddd-dddd-4ddd-8ddd-dddddddddddd", "name": "future", "protocol": 99})
	}))
	defer badProto.Close()
	body, _ := json.Marshal(map[string]string{"name": "bad", "address": badProto.URL, "key": "secret-unused"})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(body)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "protocol") {
		t.Fatalf("unsupported protocol expected 400, got %d %s", w.Code, w.Body.String())
	}

	// Self connection refused.
	body, _ = json.Marshal(map[string]string{"name": "self", "address": mainSelfTS.URL, "key": selfKey})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(body)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "itself") {
		t.Fatalf("self-panel connect expected 400, got %d %s", w.Code, w.Body.String())
	}

	// Successful connect ignores HTTP_PROXY and never exposes key.
	body, _ = json.Marshal(map[string]string{"name": "eu-node", "address": remoteTS.URL, "key": remoteKey})
	cw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(body))
	if cw.Code != http.StatusCreated {
		t.Fatalf("POST /api/nodes returned %d: %s", cw.Code, cw.Body.String())
	}
	var created store.PeerNode
	if err := json.Unmarshal(cw.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.HasKey || created.Status != store.PeerNodeOnline || strings.Contains(cw.Body.String(), remoteKey) {
		t.Fatalf("unexpected created node response: %s", cw.Body.String())
	}

	// Duplicate panel via localhost alias refused.
	u, _ := url.Parse(remoteTS.URL)
	aliasURL := "http://localhost:" + u.Port()
	body, _ = json.Marshal(map[string]string{"name": "dup", "address": aliasURL, "key": remoteKey})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(body)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already connected") {
		t.Fatalf("duplicate panel expected 409, got %d %s", w.Code, w.Body.String())
	}

	// PATCH rejects swapping address to a different panel.
	body, _ = json.Marshal(map[string]string{"address": otherTS.URL, "key": otherKey})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPatch, "/api/nodes/"+strconv.FormatInt(created.ID, 10), string(body)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "different panel") {
		t.Fatalf("swapping panel id expected 409, got %d %s", w.Code, w.Body.String())
	}

	// PATCH renames and rotates key.
	body, _ = json.Marshal(map[string]string{"name": "eu-renamed", "key": remoteKey2})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPatch, "/api/nodes/"+strconv.FormatInt(created.ID, 10), string(body)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "eu-renamed") || strings.Contains(w.Body.String(), remoteKey2) {
		t.Fatalf("PATCH node failed or leaked key: %d %s", w.Code, w.Body.String())
	}

	// GET /api/nodes exposes hasKey only.
	lw := ownerJSON(t, mainH, mainCookie, http.MethodGet, "/api/nodes", "")
	if lw.Code != http.StatusOK || !strings.Contains(lw.Body.String(), `"hasKey":true`) || strings.Contains(lw.Body.String(), remoteKey) || strings.Contains(lw.Body.String(), remoteKey2) {
		t.Fatalf("GET /api/nodes leaked key or missing hasKey: %d %s", lw.Code, lw.Body.String())
	}

	// Check endpoint updates status.
	chk := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes/"+strconv.FormatInt(created.ID, 10)+"/check", "")
	if chk.Code != http.StatusOK || !strings.Contains(chk.Body.String(), `"status":"online"`) {
		t.Fatalf("POST /api/nodes/{id}/check failed: %d %s", chk.Code, chk.Body.String())
	}

	// Delete removes node.
	if w := ownerJSON(t, mainH, mainCookie, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(created.ID, 10), ""); w.Code != http.StatusOK {
		t.Fatalf("DELETE node failed: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(logs.String(), remoteKey) || strings.Contains(logs.String(), remoteKey2) || strings.Contains(logs.String(), otherKey) || strings.Contains(logs.String(), selfKey) {
		t.Fatalf("logs leaked a peer key")
	}
}

type dropOnceRoundTripper struct {
	mu      sync.Mutex
	dropped bool
	base    http.RoundTripper
}

func (d *dropOnceRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := d.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	shouldDrop := !d.dropped
	if shouldDrop {
		d.dropped = true
	}
	d.mu.Unlock()
	if shouldDrop {
		_ = resp.Body.Close()
		return nil, errors.New("simulated connection drop after delivery")
	}
	return resp, nil
}

func TestPeerProxyTwoServersPG(t *testing.T) {
	mainDB := sharedDB(t)
	remoteDB := newExtraTestDB(t)

	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-02")
	remoteSrv, remoteCookie := newPanelWithDB(t, remoteDB, "REMOTE-02")

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	htmlBytes := []byte("<html><body>hello</body></html>")
	var streamSawHeader atomic.Bool
	var streamSawBadLeak atomic.Bool
	var streamCtxDone atomic.Bool
	var remoteActionHits atomic.Int64
	var mu sync.Mutex
	execClient, fakeExec := startFakeExec(t, action.Response{OK: true, Detail: "delivered"})
	remoteSrv.exec = execClient
	remoteSrv.host = hostWith(t, `{"at":1,"host":{"agents":["claude"],"home":"/secret/home"},"sessions":[{"session":"alpha","sessionId":"11111111-1111-4111-8111-111111111111","cwd":"/secret/alpha","status":"idle"}]}`)

	chatSock := socketPath(t, "chat.sock")
	ln, err := net.Listen("unix", chatSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				body, _ := io.ReadAll(conn)
				var req chat.Req
				_ = json.Unmarshal(body, &req)
				var reply any
				switch {
				case req.Image != nil:
					reply = map[string]any{"ok": true, "media": "image/png", "data": base64.StdEncoding.EncodeToString(pngBytes)}
				case req.Raw != "":
					reply = map[string]any{"ok": true, "kind": "raw", "name": "page.html", "size": len(htmlBytes), "offset": 0, "data": base64.StdEncoding.EncodeToString(htmlBytes)}
				default:
					reply = chat.Reply{OK: true, Total: 1, Items: []chat.Item{{Role: "ai", Text: "hi from node", Pos: 1}}}
				}
				_ = json.NewEncoder(conn).Encode(reply)
			}()
		}
	}()
	remoteSrv.chat = chat.New(chatSock)

	remoteRawH := remoteSrv.handler(remoteSrv.publicGate())
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/actions" {
			remoteActionHits.Add(1)
		}
		if r.URL.Path == "/peer/v1/chat/stream" {
			if r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" || r.URL.Query().Get("token") != "" {
				streamSawBadLeak.Store(true)
			}
			streamSawHeader.Store(true)
			go func() {
				<-r.Context().Done()
				streamCtxDone.Store(true)
			}()
		}
		remoteRawH.ServeHTTP(w, r)
	}))
	defer remoteTS.Close()

	keyID, remoteKey, _ := createPeerKeyViaAPI(t, remoteRawH, remoteCookie, "proxy-key", store.PeerScopeConversations)

	mainTS := httptest.NewServer(mainSrv.handler(mainSrv.publicGate()))
	defer mainTS.Close()

	addBody, _ := json.Marshal(map[string]string{"name": "node-two", "address": remoteTS.URL, "key": remoteKey})
	addW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if addW.Code != http.StatusCreated {
		t.Fatalf("connect failed: %d %s", addW.Code, addW.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(addW.Body.Bytes(), &node)
	prefix := "/api/n/" + strconv.FormatInt(node.ID, 10)

	// 1. Trimmed snapshot.
	snapW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/host", "")
	if snapW.Code != http.StatusOK || !strings.Contains(snapW.Body.String(), `"session":"alpha"`) || strings.Contains(snapW.Body.String(), "/secret/") {
		t.Fatalf("snapshot proxy failed: %d %s", snapW.Code, snapW.Body.String())
	}
	if snapW.Header().Get("X-Content-Type-Options") != "nosniff" || snapW.Header().Get("Content-Security-Policy") != peerDefaultCSP {
		t.Fatalf("missing security headers on snapshot: %v", snapW.Header())
	}

	// 2. Chat feed.
	feedW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/chat?session=alpha", "")
	if feedW.Code != http.StatusOK || !strings.Contains(feedW.Body.String(), "hi from node") {
		t.Fatalf("chat proxy failed: %d %s", feedW.Code, feedW.Body.String())
	}

	// 3. Raster image.
	imgW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/chat/image?session=alpha&pos=1&i=0", "")
	if imgW.Code != http.StatusOK || imgW.Header().Get("Content-Type") != "image/png" || !bytes.Equal(imgW.Body.Bytes(), pngBytes) {
		t.Fatalf("image proxy failed: code=%d ct=%q len=%d", imgW.Code, imgW.Header().Get("Content-Type"), imgW.Body.Len())
	}

	// 4. Download forces attachment with our basename.
	dlW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/chat/file/download?session=alpha&path=/srv/dir/report.txt", "")
	if dlW.Code != http.StatusOK || dlW.Header().Get("Content-Type") != "application/octet-stream" || !strings.Contains(dlW.Header().Get("Content-Disposition"), `filename="report.txt"`) {
		t.Fatalf("download proxy unexpected headers: %d %v", dlW.Code, dlW.Header())
	}

	// 5. File page gets our filePageCSP.
	pageW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/chat/file/page?session=alpha&path=/srv/dir/page.html", "")
	if pageW.Code != http.StatusOK || pageW.Header().Get("Content-Security-Policy") != filePageCSP || !strings.HasPrefix(pageW.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("file page proxy unexpected headers: %d %v", pageW.Code, pageW.Header())
	}

	// 6. Denied routes stay 404.
	for _, p := range []string{"/tree", "/terms", "/peer-keys", "/nodes"} {
		if w := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+p, ""); w.Code != http.StatusNotFound {
			t.Errorf("denied relay route %s returned %d, want 404", p, w.Code)
		}
	}

	// 7. Action missing X-Operation returns 400 on main panel without touching remote executor.
	drainAsks := func() {
		for {
			select {
			case req := <-fakeExec.got:
				if req.Kind != "" {
					t.Fatalf("unexpected action reached executor: %+v", req)
				}
			default:
				return
			}
		}
	}
	drainAsks()
	noOpW := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodPost, prefix+"/actions", `{"kind":"session.send","target":"alpha","params":{"text":"no-op"}}`)
	if noOpW.Code != http.StatusBadRequest {
		t.Fatalf("missing X-Operation expected 400, got %d %s", noOpW.Code, noOpW.Body.String())
	}
	if remoteActionHits.Load() != 0 {
		t.Fatalf("missing X-Operation was forwarded to remote panel (%d hits)", remoteActionHits.Load())
	}
	drainAsks()

	// 8. Lost response + retry delivers action exactly once.
	mainSrv.peerHTTP.init()
	dropRT := &dropOnceRoundTripper{base: newPeerTransport(30 * time.Second)}
	mu.Lock()
	origActionClient := mainSrv.peerHTTP.action
	mainSrv.peerHTTP.action = &http.Client{Transport: dropRT, CheckRedirect: noRedirect}
	mu.Unlock()

	opID := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	sendAction := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, prefix+"/actions", strings.NewReader(`{"kind":"session.send","target":"alpha","params":{"text":"once"}}`))
		req.AddCookie(mainCookie)
		req.Header.Set(peerOpHeader, opID)
		w := httptest.NewRecorder()
		mainTS.Config.Handler.ServeHTTP(w, req)
		return w
	}
	firstW := sendAction()
	if firstW.Code != http.StatusServiceUnavailable || !strings.Contains(firstW.Body.String(), `"offline":true`) {
		t.Fatalf("dropped response expected 503 offline, got %d %s", firstW.Code, firstW.Body.String())
	}
	retryW := sendAction()
	if retryW.Code != http.StatusOK || !strings.Contains(retryW.Body.String(), `"ok":true`) {
		t.Fatalf("retry expected replayed 200 ok, got %d %s", retryW.Code, retryW.Body.String())
	}
	mainSrv.peerHTTP.action = origActionClient

	var delivered action.Request
	for {
		req := <-fakeExec.got
		if req.Kind != "" {
			delivered = req
			break
		}
	}
	if delivered.Text != "once" {
		t.Fatalf("unexpected delivered action: %+v", delivered)
	}
	drainAsks()

	// 9. SSE stream strips Cookie/Origin/Referer/?token= and revoking key tears it down.
	sCtx, sCancel := context.WithCancel(context.Background())
	defer sCancel()
	sReq, _ := http.NewRequestWithContext(sCtx, http.MethodGet, mainTS.URL+prefix+"/chat/stream?session=alpha&token=owner-leak", nil)
	sReq.AddCookie(mainCookie)
	sReq.Header.Set("Origin", "https://main.example")
	sReq.Header.Set("Referer", "https://main.example/app")
	sResp, err := http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK || sResp.Header.Get("Content-Type") != "text/event-stream" {
		b, _ := io.ReadAll(sResp.Body)
		t.Fatalf("stream proxy failed: %d %q %s", sResp.StatusCode, sResp.Header.Get("Content-Type"), b)
	}
	if !streamSawHeader.Load() || streamSawBadLeak.Load() {
		t.Fatalf("stream header isolation failed: saw=%v leaked=%v", streamSawHeader.Load(), streamSawBadLeak.Load())
	}
	// Revoke key on remote panel: stream must close immediately, next call gets 502 {"revoked":true}.
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		_, _ = io.ReadAll(bufio.NewReader(sResp.Body))
	}()
	revW := ownerJSON(t, remoteRawH, remoteCookie, http.MethodDelete, "/api/peer-keys/"+strconv.FormatInt(keyID, 10), "")
	if revW.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", revW.Code, revW.Body.String())
	}
	select {
	case <-streamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("revoked key did not tear down proxied SSE stream")
	}
	deadline := time.Now().Add(time.Second)
	for !streamCtxDone.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !streamCtxDone.Load() {
		t.Fatal("upstream stream context did not cancel")
	}
	afterRev := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodGet, prefix+"/host", "")
	if afterRev.Code != http.StatusBadGateway || !strings.Contains(afterRev.Body.String(), `"revoked":true`) {
		t.Fatalf("revoked node expected 502 revoked:true, got %d %s", afterRev.Code, afterRev.Body.String())
	}
}

func TestPeerProxyHostileAllRoutesPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-HOSTILE")
	mainSrv.peerJSONCap = 8 << 10
	mainSrv.peerImageCap = 8 << 10
	mainSrv.peerPageCap = 8 << 10
	mainSrv.peerDownloadCap = 8 << 10

	var attack atomic.Value
	attack.Store("html")
	hostileTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/hello" {
			writeJSON(w, map[string]any{"panelId": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", "name": "evil", "protocol": 1})
			return
		}
		// Always inject hostile headers on every attack mode.
		w.Header().Set("Set-Cookie", "evil=1; Path=/")
		w.Header().Set("Refresh", "0; url=https://evil.example")
		w.Header().Set("Link", "<https://evil.example>; rel=preload")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Clear-Site-Data", `"cache"`)
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("Content-Security-Policy", "default-src * 'unsafe-inline'")

		switch attack.Load().(string) {
		case "html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><script>alert(1)</script>"))
		case "redirect":
			w.Header().Set("Location", "https://evil.example/steal")
			w.WriteHeader(http.StatusFound)
		case "svg_as_png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7 evil"))
		case "infinite":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			chunk := bytes.Repeat([]byte("a"), 4096)
			for i := 0; i < 64; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		}
	}))
	defer hostileTS.Close()

	mainH := mainSrv.handler(mainSrv.publicGate())
	addBody, _ := json.Marshal(map[string]string{"name": "evil", "address": hostileTS.URL, "key": "evil-key"})
	addW := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if addW.Code != http.StatusCreated {
		t.Fatalf("add hostile node failed: %d %s", addW.Code, addW.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(addW.Body.Bytes(), &node)

	callSpec := func(spec peerProxySpec) *httptest.ResponseRecorder {
		path := strings.Replace(spec.pattern, "{id}", strconv.FormatInt(node.ID, 10), 1)
		_, rawPath, _ := strings.Cut(path, " ")
		body := ""
		req := httptest.NewRequest(spec.method, rawPath, strings.NewReader(body))
		if spec.mode == proxyAction {
			req = httptest.NewRequest(spec.method, rawPath, strings.NewReader(`{"kind":"session.send","target":"a","params":{"text":"hi"}}`))
			req.Header.Set(peerOpHeader, "dddddddd-dddd-4ddd-8ddd-dddddddddddd")
		}
		req.AddCookie(mainCookie)
		w := httptest.NewRecorder()
		mainH.ServeHTTP(w, req)
		return w
	}

	forbiddenHdrs := []string{
		"Set-Cookie", "Location", "Refresh", "Link",
		"Access-Control-Allow-Origin", "Clear-Site-Data", "Service-Worker-Allowed",
	}
	for _, spec := range peerProxySpecs {
		for _, mode := range []string{"html", "redirect", "svg_as_png", "pdf", "infinite"} {
			attack.Store(mode)
			w := callSpec(spec)
			for _, h := range forbiddenHdrs {
				if v := w.Header().Get(h); v != "" {
					t.Errorf("%s [%s] leaked header %s=%q", spec.pattern, mode, h, v)
				}
			}
			wantCSP := peerDefaultCSP
			if mode == "html" && spec.mode == proxyFilePage {
				wantCSP = filePageCSP
			}
			if got := w.Header().Get("Content-Security-Policy"); got != wantCSP {
				t.Errorf("%s [%s] CSP=%q, want %q", spec.pattern, mode, got, wantCSP)
			}
			if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s [%s] missing mandatory security headers: %v", spec.pattern, mode, w.Header())
			}
			switch mode {
			case "redirect":
				if w.Code != http.StatusBadGateway {
					t.Errorf("%s [redirect] status=%d, want 502", spec.pattern, w.Code)
				}
			case "html":
				if spec.mode != proxyFilePage {
					if w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
						t.Errorf("%s [html] expected forced attachment, got ct=%q cd=%q", spec.pattern, w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition"))
					}
				}
			case "svg_as_png", "pdf":
				if w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
					t.Errorf("%s [%s] expected forced attachment, got ct=%q cd=%q", spec.pattern, mode, w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition"))
				}
			case "infinite":
				if spec.mode == proxyDownload {
					if int64(w.Body.Len()) > mainSrv.nodeDownloadCap() {
						t.Errorf("%s [infinite] download exceeded cap: %d", spec.pattern, w.Body.Len())
					}
				} else if w.Code != http.StatusBadGateway {
					t.Errorf("%s [infinite] status=%d, want 502", spec.pattern, w.Code)
				}
			}
		}
	}

	// Raw TCP server sending Content-Type with a raw newline inside header value.
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rawLn.Close()
	go func() {
		for {
			c, err := rawLn.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				if req.URL.Path == "/peer/v1/hello" {
					body := `{"panelId":"ffffffff-ffff-4fff-8fff-ffffffffffff","name":"crlf","protocol":1}`
					fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
					return
				}
				fmt.Fprint(c, "HTTP/1.1 200 OK\r\nContent-Type: image/png\nX-Evil: 1\r\nContent-Length: 2\r\nConnection: close\r\n\r\nhi")
			}()
		}
	}()
	crlfBody, _ := json.Marshal(map[string]string{"name": "crlf", "address": "http://" + rawLn.Addr().String(), "key": "k"})
	crlfAdd := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(crlfBody))
	if crlfAdd.Code != http.StatusCreated {
		t.Fatalf("add crlf node failed: %d %s", crlfAdd.Code, crlfAdd.Body.String())
	}
	var crlfNode store.PeerNode
	_ = json.Unmarshal(crlfAdd.Body.Bytes(), &crlfNode)
	crlfW := ownerJSON(t, mainH, mainCookie, http.MethodGet, "/api/n/"+strconv.FormatInt(crlfNode.ID, 10)+"/host", "")
	if crlfW.Header().Get("X-Evil") != "" || crlfW.Header().Get("Content-Type") == "image/png" {
		t.Fatalf("CRLF response leaked header or spoofed type: %d %v", crlfW.Code, crlfW.Header())
	}
	if crlfW.Code != http.StatusBadGateway && crlfW.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("CRLF response expected 502 or forced attachment, got %d %v", crlfW.Code, crlfW.Header())
	}
	// Also test relayPeerBuffered directly with an injected CRLF Content-Type value.
	directResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/png\r\nX-Evil: 1"}},
		Body:       io.NopCloser(strings.NewReader("hi")),
	}
	mt, ctOK := parsePeerContentType(directResp.Header.Get("Content-Type"))
	dw := httptest.NewRecorder()
	mainSrv.relayPeerBuffered(dw, httptest.NewRequest(http.MethodGet, "/api/n/1/host", nil), crlfNode, directResp, proxyImage, mt, ctOK)
	if dw.Code != http.StatusBadGateway || dw.Header().Get("X-Evil") != "" {
		t.Fatalf("injected CRLF Content-Type expected 502 without X-Evil, got %d %v", dw.Code, dw.Header())
	}
}

func TestPeerNodesOfflineMonitorIdlePG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-MON")
	mainSrv.nodes.interval = 35 * time.Millisecond
	mainH := mainSrv.handler(mainSrv.publicGate())

	// Ensure clean slate: zero nodes means zero background workers.
	existing, err := mainDB.ListPeerNodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range existing {
		_ = mainDB.DeletePeerNode(context.Background(), n.ID)
	}
	monCtx, monCancel := context.WithCancel(context.Background())
	defer monCancel()
	go mainSrv.runNodeMonitor(monCtx)
	time.Sleep(80 * time.Millisecond)
	if got := mainSrv.nodes.activeWorkers(); got != 0 {
		t.Fatalf("expected 0 workers with no nodes, got %d", got)
	}

	// Node 1 starts healthy, then hangs on every subsequent hello.
	var hangMode atomic.Bool
	hangHit := make(chan struct{}, 1)
	hungTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hangMode.Load() {
			select {
			case hangHit <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		writeJSON(w, map[string]any{"panelId": "10101010-1010-4010-8010-101010101010", "name": "hung", "protocol": 1})
	}))
	defer hungTS.Close()

	// Node 2 stays healthy and counts monitor checks.
	var goodChecks atomic.Int64
	goodTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodChecks.Add(1)
		writeJSON(w, map[string]any{"panelId": "20202020-2020-4020-8020-202020202020", "name": "good", "protocol": 1})
	}))
	defer goodTS.Close()

	b1, _ := json.Marshal(map[string]string{"name": "hung", "address": hungTS.URL, "key": "k1"})
	w1 := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(b1))
	if w1.Code != http.StatusCreated {
		t.Fatalf("add hung node failed: %d %s", w1.Code, w1.Body.String())
	}
	var n1 store.PeerNode
	_ = json.Unmarshal(w1.Body.Bytes(), &n1)

	b2, _ := json.Marshal(map[string]string{"name": "good", "address": goodTS.URL, "key": "k2"})
	w2 := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(b2))
	if w2.Code != http.StatusCreated {
		t.Fatalf("add good node failed: %d %s", w2.Code, w2.Body.String())
	}
	var n2 store.PeerNode
	_ = json.Unmarshal(w2.Body.Bytes(), &n2)

	hangMode.Store(true)
	select {
	case <-hangHit:
	case <-time.After(2 * time.Second):
		t.Fatal("hung node monitor never polled")
	}
	beforeGood := goodChecks.Load()
	deadline := time.Now().Add(2 * time.Second)
	for goodChecks.Load() < beforeGood+2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if goodChecks.Load() < beforeGood+2 {
		t.Fatalf("hung node stalled healthy node checks: before=%d after=%d", beforeGood, goodChecks.Load())
	}

	// Shut down goodTS and verify relay returns 503 offline JSON preserving lastSeen.
	goodTS.Close()
	offW := ownerJSON(t, mainH, mainCookie, http.MethodGet, "/api/n/"+strconv.FormatInt(n2.ID, 10)+"/host", "")
	if offW.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline node expected 503, got %d %s", offW.Code, offW.Body.String())
	}
	var off struct {
		Node     int64   `json:"node"`
		Offline  bool    `json:"offline"`
		LastSeen *string `json:"lastSeen"`
		Error    string  `json:"error"`
	}
	if err := json.Unmarshal(offW.Body.Bytes(), &off); err != nil {
		t.Fatal(err)
	}
	if off.Node != n2.ID || !off.Offline || off.LastSeen == nil || off.Error == "" {
		t.Fatalf("unexpected offline payload: %+v", off)
	}

	// Deleting both nodes returns worker count to zero.
	ownerJSON(t, mainH, mainCookie, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(n1.ID, 10), "")
	ownerJSON(t, mainH, mainCookie, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(n2.ID, 10), "")
	deadline = time.Now().Add(2 * time.Second)
	for mainSrv.nodes.activeWorkers() != 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if got := mainSrv.nodes.activeWorkers(); got != 0 {
		t.Fatalf("expected 0 workers after deleting all nodes, got %d", got)
	}
}

func TestPeerNever401ForOwnerPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-NO401")
	mainH := mainSrv.handler(mainSrv.publicGate())

	var rejectAll atomic.Bool
	rejectAll.Store(true)
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rejectAll.Load() {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]any{"error": "rejected"})
			return
		}
		writeJSON(w, map[string]any{"panelId": "30303030-3030-4030-8030-303030303030", "name": "rev", "protocol": 1})
	}))
	defer remoteTS.Close()

	// POST /api/nodes with rejected key returns 502 revoked:true, never 401.
	addBody, _ := json.Marshal(map[string]string{"name": "rev", "address": remoteTS.URL, "key": "bad-key"})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody)); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"revoked":true`) {
		t.Fatalf("POST /api/nodes rejected key expected 502 revoked:true, got %d %s", w.Code, w.Body.String())
	}

	rejectAll.Store(false)
	addBody, _ = json.Marshal(map[string]string{"name": "rev", "address": remoteTS.URL, "key": "good-key"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("POST /api/nodes valid key failed: %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)
	idStr := strconv.FormatInt(node.ID, 10)

	rejectAll.Store(true)
	patchW := ownerJSON(t, mainH, mainCookie, http.MethodPatch, "/api/nodes/"+idStr, `{"key":"another-bad-key"}`)
	if patchW.Code != http.StatusBadGateway || !strings.Contains(patchW.Body.String(), `"revoked":true`) {
		t.Fatalf("PATCH /api/nodes rejected key expected 502 revoked:true, got %d %s", patchW.Code, patchW.Body.String())
	}
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes/"+idStr+"/check", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"revoked"`) {
		t.Fatalf("POST /api/nodes/{id}/check expected 200 revoked, got %d %s", w.Code, w.Body.String())
	}
	if w := ownerJSON(t, mainH, mainCookie, http.MethodGet, "/api/nodes", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /api/nodes returned %d, want 200", w.Code)
	}
	for _, spec := range peerProxySpecs {
		path := strings.Replace(spec.pattern, "{id}", idStr, 1)
		_, rawPath, _ := strings.Cut(path, " ")
		req := httptest.NewRequest(spec.method, rawPath, nil)
		if spec.mode == proxyAction {
			req = httptest.NewRequest(spec.method, rawPath, strings.NewReader(`{"kind":"session.send","target":"a","params":{"text":"hi"}}`))
			req.Header.Set(peerOpHeader, "12121212-1212-4121-8121-121212121212")
		}
		req.AddCookie(mainCookie)
		w := httptest.NewRecorder()
		mainH.ServeHTTP(w, req)
		if w.Code == http.StatusUnauthorized || w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"revoked":true`) {
			t.Errorf("%s expected 502 revoked:true (never 401), got %d %s", spec.pattern, w.Code, w.Body.String())
		}
	}
}

func TestPeerCheckCanceledKeepsStatusPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-CANCEL")
	mainH := mainSrv.handler(mainSrv.publicGate())

	var hang atomic.Bool
	arrived := make(chan struct{}, 1)
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hang.Load() {
			select {
			case arrived <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		writeJSON(w, map[string]any{"panelId": "40404040-4040-4040-8040-404040404040", "name": "cancel", "protocol": 1})
	}))
	defer remoteTS.Close()

	addBody, _ := json.Marshal(map[string]string{"name": "cancel", "address": remoteTS.URL, "key": "k"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add failed: %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)

	hang.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := mainSrv.checkPeerNode(ctx, node)
		done <- err
	}()
	select {
	case <-arrived:
	case <-time.After(2 * time.Second):
		t.Fatal("checkPeerNode never reached remote hello")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("checkPeerNode did not exit after cancel")
	}

	got, err := mainDB.PeerNode(context.Background(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.PeerNodeOnline || got.LastError != "" {
		t.Fatalf("canceled check mutated node state: status=%q lastError=%q", got.Status, got.LastError)
	}
}

func TestPeerOfflineClosesStreamPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-STRM")
	mainTS := httptest.NewServer(mainSrv.handler(mainSrv.publicGate()))
	defer mainTS.Close()

	var failHello atomic.Bool
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/peer/v1/hello":
			if failHello.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]any{"panelId": "50505050-5050-4050-8050-505050505050", "name": "strm", "protocol": 1})
		case "/peer/v1/chat/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-r.Context().Done()
		}
	}))
	defer remoteTS.Close()

	addBody, _ := json.Marshal(map[string]string{"name": "strm", "address": remoteTS.URL, "key": "k1"})
	aw := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add failed: %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)
	idStr := strconv.FormatInt(node.ID, 10)

	openStream := func() (chan struct{}, context.CancelFunc) {
		sCtx, sCancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(sCtx, http.MethodGet, mainTS.URL+"/api/n/"+idStr+"/chat/stream?session=alpha", nil)
		req.AddCookie(mainCookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			sCancel()
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			sCancel()
			t.Fatalf("stream open failed: %d", resp.StatusCode)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer resp.Body.Close()
			_, _ = io.ReadAll(resp.Body)
		}()
		return done, sCancel
	}

	// Offline check closes live stream.
	s1, cancel1 := openStream()
	defer cancel1()
	failHello.Store(true)
	if w := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodPost, "/api/nodes/"+idStr+"/check", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"offline"`) {
		t.Fatalf("check offline failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-s1:
	case <-time.After(2 * time.Second):
		t.Fatal("stream stayed open after node went offline")
	}

	// Key change via PATCH closes live stream.
	failHello.Store(false)
	s2, cancel2 := openStream()
	defer cancel2()
	if w := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodPatch, "/api/nodes/"+idStr, `{"key":"k2"}`); w.Code != http.StatusOK {
		t.Fatalf("PATCH key failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-s2:
	case <-time.After(2 * time.Second):
		t.Fatal("stream stayed open after key change")
	}

	// Deleting node closes live stream.
	s3, cancel3 := openStream()
	defer cancel3()
	if w := ownerJSON(t, mainTS.Config.Handler, mainCookie, http.MethodDelete, "/api/nodes/"+idStr, ""); w.Code != http.StatusOK {
		t.Fatalf("DELETE failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-s3:
	case <-time.After(2 * time.Second):
		t.Fatal("stream stayed open after node delete")
	}
}

func TestPeerBodyTimeoutPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-BTIMO")
	mainSrv.peerBodyTimeout = 80 * time.Millisecond
	mainH := mainSrv.handler(mainSrv.publicGate())

	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/hello" {
			writeJSON(w, map[string]any{"panelId": "60606060-6060-4060-8060-606060606060", "name": "slowbody", "protocol": 1})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer remoteTS.Close()

	addBody, _ := json.Marshal(map[string]string{"name": "slowbody", "address": remoteTS.URL, "key": "k"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add failed: %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)

	start := time.Now()
	reqCtx, reqCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer reqCancel()
	req := httptest.NewRequest(http.MethodGet, "/api/n/"+strconv.FormatInt(node.ID, 10)+"/host", nil).WithContext(reqCtx)
	req.AddCookie(mainCookie)
	w := httptest.NewRecorder()
	mainH.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"offline":true`) {
		t.Fatalf("silent body expected 503 offline:true, got %d %s", w.Code, w.Body.String())
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("silent body took too long: %s", time.Since(start))
	}
}

func TestPeerMonitorRetriesListErrorPG(t *testing.T) {
	mainDB := sharedDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-RETRY")
	mainSrv.nodes.interval = 35 * time.Millisecond
	mainH := mainSrv.handler(mainSrv.publicGate())

	var checks atomic.Int64
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		writeJSON(w, map[string]any{"panelId": "70707070-7070-4070-8070-707070707070", "name": "retry", "protocol": 1})
	}))
	defer remoteTS.Close()

	addBody, _ := json.Marshal(map[string]string{"name": "retry", "address": remoteTS.URL, "key": "k"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add failed: %d %s", aw.Code, aw.Body.String())
	}
	before := checks.Load()
	// Drain the wake queued by POST /api/nodes so only the retry timer can recover from the failed read.
	mainSrv.nodes.ensureInit()
	select {
	case <-mainSrv.nodes.wake:
	default:
	}

	var listCalls atomic.Int64
	mainSrv.nodes.listNodes = func(ctx context.Context) ([]store.PeerNode, error) {
		if listCalls.Add(1) == 1 {
			return nil, errors.New("transient db error")
		}
		return mainDB.ListPeerNodes(ctx)
	}

	monCtx, monCancel := context.WithCancel(context.Background())
	defer monCancel()
	go mainSrv.runNodeMonitor(monCtx)

	deadline := time.Now().Add(2 * time.Second)
	for (mainSrv.nodes.activeWorkers() == 0 || checks.Load() == before) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if listCalls.Load() < 2 || mainSrv.nodes.activeWorkers() == 0 || checks.Load() == before {
		t.Fatalf("monitor did not retry ListPeerNodes: calls=%d workers=%d checks=%d->%d",
			listCalls.Load(), mainSrv.nodes.activeWorkers(), before, checks.Load())
	}
}
