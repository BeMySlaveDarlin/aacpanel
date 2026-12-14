package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

const peerTestToken1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const peerTestToken2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const peerAtlasID = "11111111-1111-4111-8111-111111111111"
const peerSleeperID = "22222222-2222-4222-8222-222222222222"
const peerBGID = "33333333-3333-4333-8333-333333333333"
const peerOutsideCodexID = "44444444-4444-4444-8444-444444444444"
const peerWorkID = "55555555-5555-4555-8555-555555555555"
const peerSpecialID = "66666666-6666-4666-8666-666666666666"
const peerDupPersonalID = "77777777-7777-4777-8777-777777777777"
const peerDupWorkID = "88888888-8888-4888-8888-888888888888"
const peerWorkDup1ID = "99999999-9999-4999-8999-999999999991"
const peerWorkDup2ID = "99999999-9999-4999-8999-999999999992"

type peerTestFixture struct {
	srv         *Server
	exec        *parentQuestionExecutor
	root        string
	personal    string
	work        string
	appCWD      string
	jobsCWD     string
	personalCfg string
	workCfg     string
	now         time.Time
	clients     map[string]*http.Client
	dirs        map[string]string
}

func makeShortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "aacpp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func writePeerTokenFile(t *testing.T, dir, tok string) {
	t.Helper()
	next := filepath.Join(dir, "token.next")
	if err := os.WriteFile(next, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
}

func createPeerDir(t *testing.T, root, name, tok string, cfg map[string]any) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	writePeerTokenFile(t, dir, tok)
	return dir
}

func seedPeerContours(t *testing.T, s *Server, personal, work, rootPrefix, personalCfg, workCfg, appCWD, jobsCWD string) {
	t.Helper()
	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var pPersonal, pWork, gPersonal, gWork, prApp, prJobs int
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profiles(name, config_dir, prefix) VALUES ($1, $2, $3) RETURNING id`,
		personal, personalCfg, rootPrefix,
	).Scan(&pPersonal); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profiles(name, config_dir, prefix) VALUES ($1, $2, $3) RETURNING id`,
		work, workCfg, rootPrefix,
	).Scan(&pWork); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_groups(profile_id, name) VALUES ($1, 'main') RETURNING id`, pPersonal,
	).Scan(&gPersonal); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_groups(profile_id, name) VALUES ($1, 'main') RETURNING id`, pWork,
	).Scan(&gWork); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_projects(group_id, name, path, session_name) VALUES ($1, 'app', $2, 'atlas') RETURNING id`,
		gPersonal, appCWD,
	).Scan(&prApp); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_projects(group_id, name, path, session_name) VALUES ($1, 'jobs', $2, 'workbot') RETURNING id`,
		gWork, jobsCWD,
	).Scan(&prJobs); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM profile_projects WHERE id IN ($1, $2)`, prApp, prJobs)
		_, _ = pool.Exec(context.Background(), `DELETE FROM profile_groups WHERE id IN ($1, $2)`, gPersonal, gWork)
		_, _ = pool.Exec(context.Background(), `DELETE FROM profiles WHERE id IN ($1, $2)`, pPersonal, pWork)
	})
}

func newPeerTestFixture(t *testing.T, specs map[string]struct {
	tok string
	cfg map[string]any
}) *peerTestFixture {
	t.Helper()
	probe := newPollProbe(t, t.Context(), t.Name())
	tag := strings.ToLower(t.Name())
	personal := tag + "-personal"
	work := tag + "-work"
	rootPrefix := "/srv/" + tag
	personalCfg := "/accounts/" + personal
	workCfg := "/accounts/" + work
	appCWD := rootPrefix + "/app"
	jobsCWD := rootPrefix + "/jobs"
	seedPeerContours(t, probe.srv, personal, work, rootPrefix, personalCfg, workCfg, appCWD, jobsCWD)

	snapJSON := `{
		"bootId": "test-boot",
		"sessionsAt": ` + strconv.FormatInt(time.Now().Unix(), 10) + `,
		"sessions": [
			{"session":"atlas","sessionId":"` + peerAtlasID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","status":"idle","agent":"claude"},
			{"session":"sleeper","sessionId":"` + peerSleeperID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","transport":"stream","status":"idle","agent":"claude"},
			{"session":"bgsess","sessionId":"` + peerBGID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","transport":"bg","status":"idle","agent":"claude"},
			{"session":"extcx","sessionId":"` + peerOutsideCodexID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","agent":"codex","outside":true,"status":"idle"},
			{"session":"workbot","sessionId":"` + peerWorkID + `","cwd":"` + jobsCWD + `","configDir":"` + workCfg + `","status":"busy","agent":"claude"},
			{"session":"special","sessionId":"` + peerSpecialID + `","cwd":"` + jobsCWD + `","configDir":"` + workCfg + `","status":"idle","agent":"codex","title":"special-title"},
			{"session":"dup","sessionId":"` + peerDupPersonalID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","status":"idle","agent":"claude"},
			{"session":"dup","sessionId":"` + peerDupWorkID + `","cwd":"` + jobsCWD + `","configDir":"` + workCfg + `","status":"idle","agent":"claude"},
			{"session":"workdup","sessionId":"` + peerWorkDup1ID + `","cwd":"` + jobsCWD + `","configDir":"` + workCfg + `","status":"idle","agent":"claude"},
			{"session":"workdup","sessionId":"` + peerWorkDup2ID + `","cwd":"` + jobsCWD + `","configDir":"` + workCfg + `","status":"idle","agent":"claude"}
		]
	}`
	probe.srv.host = hostWith(t, snapJSON)
	exec := parentQuestionClient(t, probe.srv, nil)

	hostID, err := probe.db.HostID(t.Context(), probe.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if err := probe.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation: peerSleeperID,
			Session:      "sleeper",
			CWD:          appCWD,
			Contour:      personal,
			ConfigDir:    personalCfg,
			Transport:    "stream",
		},
		Snapshot:  json.RawMessage(`{"session":"sleeper","sessionId":"` + peerSleeperID + `","cwd":"` + appCWD + `","configDir":"` + personalCfg + `","transport":"stream"}`),
		Sleeping:  true,
		CommandAt: time.Now().Add(-5 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	peerNames := make([]string, 0, len(specs))
	for name := range specs {
		peerNames = append(peerNames, name)
	}
	t.Cleanup(func() {
		pool, _ := probe.db.Pool()
		if pool != nil {
			_, _ = pool.Exec(context.Background(), `DELETE FROM peer_inbox WHERE peer = ANY($1)`, peerNames)
			_, _ = pool.Exec(context.Background(), `DELETE FROM peer_contacts WHERE peer = ANY($1)`, peerNames)
			_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE kind='claim' AND (conversation IN ($1, $2) OR peer_conversation IN ($1, $2) OR peer = ANY($3) OR session = ANY($3))`, peerAtlasID, peerWorkID, peerNames)
			_, _ = pool.Exec(context.Background(), `DELETE FROM session_pauses WHERE conversation=$1`, peerSleeperID)
		}
	})

	root := makeShortTempDir(t)
	dirs := make(map[string]string, len(specs))
	for name, spec := range specs {
		cfgCopy := make(map[string]any, len(spec.cfg))
		for k, v := range spec.cfg {
			cfgCopy[k] = v
		}
		if toList, ok := cfgCopy["to"].([]string); ok {
			rewritten := make([]string, len(toList))
			for i, rule := range toList {
				if rule == "contour:personal" {
					rewritten[i] = "contour:" + personal
				} else {
					rewritten[i] = rule
				}
			}
			cfgCopy["to"] = rewritten
		}
		dirs[name] = createPeerDir(t, root, name, spec.tok, cfgCopy)
	}

	f := &peerTestFixture{
		srv:         probe.srv,
		exec:        exec,
		root:        root,
		personal:    personal,
		work:        work,
		appCWD:      appCWD,
		jobsCWD:     jobsCWD,
		personalCfg: personalCfg,
		workCfg:     workCfg,
		now:         time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
		clients:     make(map[string]*http.Client, len(specs)),
		dirs:        dirs,
	}
	probe.srv.peerClock = func() time.Time { return f.now }

	hub, err := probe.srv.startPeers(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)

	for name, dir := range dirs {
		sockPath := filepath.Join(dir, "sock")
		info, err := os.Stat(sockPath)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("peer %s sock mode = (%v, %v), want 0600", name, info, err)
		}
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}}
		t.Cleanup(tr.CloseIdleConnections)
		f.clients[name] = &http.Client{Transport: tr, Timeout: 10 * time.Second}
	}
	return f
}

func (f *peerTestFixture) call(t *testing.T, peerName, token, method, path, body string) (int, string) {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://peer"+path, bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.clients[peerName].Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func postLetterAction(t *testing.T, s *Server, target string, params map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"kind":   action.SessionLetter,
		"target": target,
		"params": params,
	})
	if err != nil {
		t.Fatal(err)
	}
	return post(t, s, string(raw))
}

func TestPeerLoaderGuardsAndNilHub(t *testing.T) {
	var s Server
	if _, ok := s.peers.get("bot"); ok {
		t.Fatal("nil peerHub must not find a peer")
	}
	if list := s.peers.inboxPeers(); list == nil || len(list) != 0 {
		t.Fatalf("nil peerHub.inboxPeers() = %#v, want non-nil empty", list)
	}

	root := makeShortTempDir(t)
	badDir := createPeerDir(t, root, "badperm", peerTestToken1, map[string]any{"to": []string{"atlas"}})
	if err := os.Chmod(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.loadPeers(root); err == nil {
		t.Fatal("expected loadPeers to reject 0755 peer directory")
	}

	root2 := makeShortTempDir(t)
	tokDir := createPeerDir(t, root2, "badtok", peerTestToken1, map[string]any{"to": []string{"atlas"}})
	if err := os.Chmod(filepath.Join(tokDir, "token"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.loadPeers(root2); err == nil {
		t.Fatal("expected loadPeers to reject 0644 token file")
	}

	root3 := makeShortTempDir(t)
	createPeerDir(t, root3, "badcfg", peerTestToken1, map[string]any{"unknownField": true})
	if _, err := s.loadPeers(root3); err == nil {
		t.Fatal("expected loadPeers to reject unknown field in peer.json")
	}
}

func TestPeerAuthACLLimitsAndRoutingPG(t *testing.T) {
	f := newPeerTestFixture(t, map[string]struct {
		tok string
		cfg map[string]any
	}{
		"bot": {
			tok: peerTestToken1,
			cfg: map[string]any{
				"to":       []string{"contour:personal", "special-title"},
				"inbox":    true,
				"maxChars": 40,
				"perHour":  2,
				"about":    "Personal assistant bot",
			},
		},
		"quiet": {
			tok: peerTestToken2,
			cfg: map[string]any{
				"to":    []string{"atlas"},
				"inbox": false,
				"about": "One-way trigger",
			},
		},
	})

	// 1. Missing and invalid tokens -> 401; bad mode token -> 503; rename rotation -> 200.
	code, _ := f.call(t, "bot", "", http.MethodGet, "/sessions", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", code)
	}
	code, _ = f.call(t, "bot", "wrong-token-value-12345678901234567890", http.MethodGet, "/sessions", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", code)
	}
	tokPath := filepath.Join(f.dirs["bot"], "token")
	if err := os.Chmod(tokPath, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _ = f.call(t, "bot", peerTestToken1, http.MethodGet, "/sessions", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("0644 token status = %d, want 503", code)
	}
	if err := os.Chmod(tokPath, 0o600); err != nil {
		t.Fatal(err)
	}
	rotated := strings.Repeat("c", 64)
	writePeerTokenFile(t, f.dirs["bot"], rotated)
	code, _ = f.call(t, "bot", peerTestToken1, http.MethodGet, "/sessions", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("old token after rotation = %d, want 401", code)
	}
	code, body := f.call(t, "bot", rotated, http.MethodGet, "/sessions", "")
	if code != http.StatusOK {
		t.Fatalf("rotated token status = %d, want 200: %s", code, body)
	}

	// 2. GET /sessions lists only allowed non-bg non-outside sessions.
	var sessResp struct {
		Sessions []peerSessionSummary `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(body), &sessResp); err != nil {
		t.Fatalf("unmarshal /sessions: %v (%s)", err, body)
	}
	gotNames := map[string]peerSessionSummary{}
	for _, s := range sessResp.Sessions {
		gotNames[s.Name] = s
	}
	if _, ok := gotNames["atlas"]; !ok || gotNames["atlas"].Contour != f.personal {
		t.Fatalf("expected atlas in /sessions, got %#v", sessResp.Sessions)
	}
	if gotNames["sleeper"].State != "sleeping" {
		t.Fatalf("expected sleeper state=sleeping, got %#v", gotNames["sleeper"])
	}
	if _, ok := gotNames["special-title"]; !ok || gotNames["special-title"].Agent != "codex" {
		t.Fatalf("expected explicitly allowed special-title in /sessions, got %#v", sessResp.Sessions)
	}
	for _, banned := range []string{"bgsess", "extcx", "workbot", "workdup"} {
		if _, ok := gotNames[banned]; ok {
			t.Fatalf("session %q should be excluded from /sessions: %#v", banned, sessResp.Sessions)
		}
	}

	// Quiet peer GET /sessions with empty match list still encodes [] if nothing matches,
	// or only atlas here. Verify quiet's /inbox returns 403 inbox_disabled.
	code, body = f.call(t, "quiet", peerTestToken2, http.MethodGet, "/inbox", "")
	if code != http.StatusForbidden || !strings.Contains(body, "inbox_disabled") {
		t.Fatalf("quiet /inbox = (%d, %s), want 403 inbox_disabled", code, body)
	}
	code, body = f.call(t, "quiet", peerTestToken2, http.MethodPost, "/inbox/ack", `{"ids":[1]}`)
	if code != http.StatusForbidden || !strings.Contains(body, "inbox_disabled") {
		t.Fatalf("quiet /inbox/ack = (%d, %s), want 403 inbox_disabled", code, body)
	}

	// 3. ACL rejections: 403 recipient_not_allowed, 409 session_ambiguous, 404 session_not_found.
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"workbot","text":"hello"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("forbidden workbot = (%d, %s), want 403 recipient_not_allowed", code, body)
	}
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"workdup","text":"hello"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("forbidden workdup = (%d, %s), want 403 recipient_not_allowed", code, body)
	}
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"dup","text":"hello"}`)
	if code != http.StatusConflict || !strings.Contains(body, "session_ambiguous") {
		t.Fatalf("ambiguous dup = (%d, %s), want 409 session_ambiguous", code, body)
	}
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"closedsess","text":"hello"}`)
	if code != http.StatusNotFound || !strings.Contains(body, "session_not_found") {
		t.Fatalf("closedsess = (%d, %s), want 404 session_not_found", code, body)
	}
	code, body = f.call(t, "quiet", peerTestToken2, http.MethodPost, "/letter", `{"to":"closedsess","text":"hello"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("quiet -> closedsess = (%d, %s), want 403 recipient_not_allowed", code, body)
	}

	// Ensure nothing entered peer_inbox during rejected session deliveries.
	msgs, err := f.srv.db.PeerInbox(t.Context(), "bot", 50)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("rejected letters leaked into peer_inbox: (%#v, %v)", msgs, err)
	}

	// 4. Length limit -> 413 text_too_long.
	longText := strings.Repeat("x", 41)
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"atlas","text":"`+longText+`"}`)
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "text_too_long") {
		t.Fatalf("oversized letter = (%d, %s), want 413 text_too_long", code, body)
	}

	// 5. Successful letter to atlas + rate limit 429 + window expiry.
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"atlas","text":"Ping atlas"}`)
	if code != http.StatusOK {
		t.Fatalf("bot -> atlas = (%d, %s), want 200", code, body)
	}
	sent := f.exec.sent()
	if len(sent) != 1 || sent[0].Kind != action.SessionLetter || sent[0].Target != "atlas" ||
		sent[0].Origin != action.OriginPeer || sent[0].FromPeer == nil ||
		sent[0].FromPeer.Name != "bot" || !sent[0].FromPeer.Inbox || sent[0].Text != "Ping atlas" {
		t.Fatalf("unexpected executor request for bot -> atlas: %#v", sent)
	}

	// Verify journal recorded peer:bot and did NOT store the token or text anywhere.
	pool, err := f.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var devName, rawParams, detailText string
	if err := pool.QueryRow(t.Context(),
		`SELECT device_name, params::text, detail FROM actions ORDER BY id DESC LIMIT 1`,
	).Scan(&devName, &rawParams, &detailText); err != nil {
		t.Fatal(err)
	}
	if devName != "peer:bot" {
		t.Fatalf("journal device_name = %q, want peer:bot", devName)
	}
	if strings.Contains(rawParams+detailText, rotated) || strings.Contains(rawParams+detailText, "Ping atlas") {
		t.Fatalf("journal leaked secret token or letter text: params=%s detail=%s", rawParams, detailText)
	}

	// Second letter within hour -> 200; wakes sleeping session.
	f.now = f.now.Add(10 * time.Second)
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"sleeper","text":"Wake up"}`)
	if code != http.StatusOK {
		t.Fatalf("bot -> sleeper = (%d, %s), want 200", code, body)
	}
	sent = f.exec.sent()
	if len(sent) < 3 || sent[len(sent)-2].Kind != action.SessionThaw || sent[len(sent)-1].Kind != action.SessionLetter ||
		sent[len(sent)-1].Target != "sleeper" || sent[len(sent)-1].FromPeer == nil || sent[len(sent)-1].FromPeer.Name != "bot" {
		t.Fatalf("expected SessionThaw then SessionLetter for sleeper, got %#v", sent)
	}

	// Third letter within hour -> 429 rate_limited.
	f.now = f.now.Add(10 * time.Second)
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"atlas","text":"Third"}`)
	if code != http.StatusTooManyRequests || !strings.Contains(body, "rate_limited") {
		t.Fatalf("third letter in hour = (%d, %s), want 429 rate_limited", code, body)
	}

	// After 61 minutes -> succeeds again.
	f.now = f.now.Add(61 * time.Minute)
	code, body = f.call(t, "bot", rotated, http.MethodPost, "/letter", `{"to":"atlas","text":"After hour"}`)
	if code != http.StatusOK {
		t.Fatalf("letter after rate-limit window = (%d, %s), want 200", code, body)
	}
}

func TestPeerHostListingInboxLongPollAckAndCollisionPG(t *testing.T) {
	f := newPeerTestFixture(t, map[string]struct {
		tok string
		cfg map[string]any
	}{
		"bot": {
			tok: peerTestToken1,
			cfg: map[string]any{
				"to":    []string{"contour:personal"},
				"inbox": true,
				"about": "Personal assistant bot",
			},
		},
		"other": {
			tok: strings.Repeat("d", 64),
			cfg: map[string]any{
				"to":    []string{"atlas"},
				"inbox": true,
				"about": "Second peer",
			},
		},
		"quiet": {
			tok: peerTestToken2,
			cfg: map[string]any{
				"to":    []string{"atlas"},
				"inbox": false,
				"about": "No inbox",
			},
		},
	})

	// 1. /api/host exposes only inbox:true peers.
	w := httptest.NewRecorder()
	f.srv.routes(f.srv.localGate()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/host", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/host = %d %s", w.Code, w.Body.String())
	}
	var hostSnap struct {
		Peers []peerPublic `json:"peers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &hostSnap); err != nil {
		t.Fatal(err)
	}
	if len(hostSnap.Peers) != 2 || hostSnap.Peers[0].Name != "bot" || hostSnap.Peers[1].Name != "other" {
		t.Fatalf("/api/host peers = %#v, want [bot, other]", hostSnap.Peers)
	}

	// Empty GET /inbox serializes "messages": [].
	code, body := f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || !strings.Contains(body, `"messages":[]`) {
		t.Fatalf("empty /inbox = (%d, %s), want {\"messages\":[]}", code, body)
	}

	// 2. Sending to inbox:false peer returns 403 inbox_disabled.
	resp := postLetterAction(t, f.srv, "quiet", map[string]any{"from": peerAtlasID, "text": "Hello quiet"})
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), "inbox_disabled") {
		t.Fatalf("session -> quiet = (%d, %s), want 403 inbox_disabled", resp.Code, resp.Body.String())
	}

	// 3. Long-poll GET /inbox?wait=5 wakes promptly when a letter arrives.
	type pollRes struct {
		code int
		body string
	}
	done := make(chan pollRes, 1)
	go func() {
		req, err := http.NewRequest(http.MethodGet, "http://peer/inbox?wait=5", nil)
		if err != nil {
			done <- pollRes{code: -1, body: err.Error()}
			return
		}
		req.Header.Set("Authorization", "Bearer "+peerTestToken1)
		res, err := f.clients["bot"].Do(req)
		if err != nil {
			done <- pollRes{code: -2, body: err.Error()}
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		done <- pollRes{code: res.StatusCode, body: string(b)}
	}()

	time.Sleep(40 * time.Millisecond)
	resp = postLetterAction(t, f.srv, "bot", map[string]any{"from": peerAtlasID, "text": "Summarize daily logs"})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Queued for bot") {
		t.Fatalf("session -> bot = (%d, %s), want 200 Queued for bot", resp.Code, resp.Body.String())
	}

	select {
	case res := <-done:
		if res.code != http.StatusOK {
			t.Fatalf("long poll status = %d, want 200: %s", res.code, res.body)
		}
		body = res.body
	case <-time.After(2 * time.Second):
		t.Fatal("GET /inbox?wait=5 did not wake promptly after message arrival")
	}

	var inbox struct {
		Messages []store.PeerInboxMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &inbox); err != nil || len(inbox.Messages) != 1 {
		t.Fatalf("long poll body = %s (%v)", body, err)
	}
	m := inbox.Messages[0]
	if m.From != "atlas" || m.Contour != f.personal || m.Project != "app" || m.Text != "Summarize daily logs" {
		t.Fatalf("unexpected inbox message: %#v", m)
	}

	// 4. Unacked message stays and comes back on subsequent GET /inbox.
	code, body2 := f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || !strings.Contains(body2, "Summarize daily logs") {
		t.Fatalf("unacked message did not repeat: (%d, %s)", code, body2)
	}

	// Cross-peer ack by "other" removes 0 rows and leaves bot's message intact.
	code, ackBody := f.call(t, "other", strings.Repeat("d", 64), http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(m.ID)+`]}`)
	if code != http.StatusOK || !strings.Contains(ackBody, `"acked":0`) {
		t.Fatalf("cross-peer ack = (%d, %s), want acked:0", code, ackBody)
	}

	// Ack by "bot" removes the message.
	code, ackBody = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(m.ID)+`]}`)
	if code != http.StatusOK || !strings.Contains(ackBody, `"acked":1`) {
		t.Fatalf("bot ack = (%d, %s), want acked:1", code, ackBody)
	}
	code, body3 := f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || !strings.Contains(body3, `"messages":[]`) {
		t.Fatalf("message returned after ack: (%d, %s)", code, body3)
	}

	// 5. Name collision with a live session gives precedence to the session.
	f.srv.host = hostWith(t, `{
		"sessions": [
			{"session":"atlas","sessionId":"`+peerAtlasID+`","cwd":"`+f.appCWD+`","configDir":"`+f.personalCfg+`"},
			{"session":"bot","sessionId":"`+peerWorkID+`","cwd":"`+f.jobsCWD+`","configDir":"`+f.workCfg+`"}
		]
	}`)
	beforeExec := len(f.exec.sent())
	resp = postLetterAction(t, f.srv, "bot", map[string]any{"from": peerAtlasID, "text": "To live session"})
	if resp.Code != http.StatusOK {
		t.Fatalf("collision delivery = (%d, %s), want 200", resp.Code, resp.Body.String())
	}
	sent := f.exec.sent()
	if len(sent) != beforeExec+1 || sent[len(sent)-1].Target != "bot" {
		t.Fatalf("expected colliding live session to receive via executor, got %#v", sent)
	}
	code, body4 := f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || !strings.Contains(body4, `"messages":[]`) {
		t.Fatalf("colliding session letter leaked into peer inbox: %s", body4)
	}
}

func TestPeerClaimsBidirectionalOverdueAndWithdrawPG(t *testing.T) {
	f := newPeerTestFixture(t, map[string]struct {
		tok string
		cfg map[string]any
	}{
		"bot": {
			tok: peerTestToken1,
			cfg: map[string]any{
				"to":    []string{"contour:personal"},
				"inbox": true,
				"about": "Personal assistant bot",
			},
		},
	})

	// 1. Session -> Peer claim.
	resp := postLetterAction(t, f.srv, "bot", map[string]any{
		"from":    peerAtlasID,
		"text":    "Deploy staging build",
		"expects": "done",
		"due":     10,
		"subject": "Staging release",
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Queued for bot") {
		t.Fatalf("session -> bot claim = (%d, %s), want 200", resp.Code, resp.Body.String())
	}
	var sentResp struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &sentResp); err != nil || sentResp.Claim.ID == "" {
		t.Fatalf("parse claim reply: %v (%s)", err, resp.Body.String())
	}
	c1 := sentResp.Claim
	if c1.Peer != "bot" || c1.Title != "Staging release" {
		t.Fatalf("unexpected claim record: %#v", c1)
	}
	initLease, err := f.srv.db.LockClaim(t.Context(), c1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if initLease.Record.PeerConversation != "peer:bot" {
		initLease.Close(t.Context())
		t.Fatalf("PeerConversation = %q, want peer:bot", initLease.Record.PeerConversation)
	}
	initLease.Close(t.Context())

	// Bot fetches claim from /inbox and acks it.
	code, body := f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK {
		t.Fatalf("bot /inbox = %d %s", code, body)
	}
	var inbox struct {
		Messages []store.PeerInboxMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &inbox); err != nil || len(inbox.Messages) != 1 {
		t.Fatalf("bot /inbox = %s (%v)", body, err)
	}
	m := inbox.Messages[0]
	if m.Claim != c1.ID || m.Expects != "done" || m.Due == nil || m.Subject != "Staging release" || m.Text != "Deploy staging build" {
		t.Fatalf("unexpected claim inbox item: %#v", m)
	}
	code, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(m.ID)+`]}`)
	if code != http.StatusOK {
		t.Fatalf("ack claim failed: %d", code)
	}

	// Bot answers the claim omitting "to".
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter",
		`{"text":"Staging is live","re":"`+c1.ID+`","outcome":"done"}`)
	if code != http.StatusOK {
		t.Fatalf("bot reply to claim = (%d, %s), want 200", code, body)
	}
	sent := f.exec.sent()
	if len(sent) != 1 || sent[0].Target != "atlas" || sent[0].Origin != action.OriginPeer ||
		sent[0].FromPeer == nil || sent[0].FromPeer.Name != "bot" ||
		!strings.HasPrefix(sent[0].Text, "Re claim "+c1.ID+" (done):\n\nStaging is live") {
		t.Fatalf("unexpected claim reply delivery: %#v", sent)
	}
	lease, err := f.srv.db.LockClaim(t.Context(), c1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Record.State != "answered" {
		t.Fatalf("claim state = %q, want answered", lease.Record.State)
	}
	lease.Close(t.Context())

	// 2. Peer -> Session claim and Session -> Peer reply.
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter",
		`{"to":"atlas","text":"Check parser output","expects":"reply","due":5,"subject":"Parser check"}`)
	if code != http.StatusOK {
		t.Fatalf("bot -> atlas claim = (%d, %s), want 200", code, body)
	}
	var peerSentResp struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal([]byte(body), &peerSentResp); err != nil || peerSentResp.Claim.ID == "" {
		t.Fatalf("bot claim response: %s (%v)", body, err)
	}
	c2 := peerSentResp.Claim
	if c2.Session != "bot" || c2.Peer != "atlas" {
		t.Fatalf("unexpected peer->session claim record: %#v", c2)
	}
	c2Lease, err := f.srv.db.LockClaim(t.Context(), c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c2Lease.Record.Conversation != "peer:bot" {
		c2Lease.Close(t.Context())
		t.Fatalf("c2 Conversation = %q, want peer:bot", c2Lease.Record.Conversation)
	}
	c2Lease.Close(t.Context())
	sent = f.exec.sent()
	last := sent[len(sent)-1]
	if last.FromPeer == nil || last.FromPeer.Name != "bot" ||
		!strings.HasPrefix(last.Text, "Claim "+c2.ID+" from bot:") {
		t.Fatalf("expected peer Claim letter to atlas, got %#v", last)
	}

	resp = postLetterAction(t, f.srv, "", map[string]any{
		"from": peerAtlasID,
		"re":   c2.ID,
		"text": "Parser output looks green",
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Queued for bot") {
		t.Fatalf("atlas -> bot claim reply = (%d, %s), want 200 Queued for bot", resp.Code, resp.Body.String())
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK {
		t.Fatalf("bot /inbox for reply = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &inbox); err != nil || len(inbox.Messages) != 1 {
		t.Fatalf("expected 1 reply in bot inbox, got %s", body)
	}
	if inbox.Messages[0].Re != c2.ID || inbox.Messages[0].Outcome != "reply" ||
		inbox.Messages[0].Text != "Parser output looks green" || inbox.Messages[0].From != "atlas" {
		t.Fatalf("unexpected reply in bot inbox: %#v", inbox.Messages[0])
	}
	code, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)
	if code != http.StatusOK {
		t.Fatalf("ack reply failed: %d", code)
	}

	// 3. Orphan sweeper preserves peer claims, overdue reminder reaches peer inbox idempotently, and withdraw reaches peer inbox.
	resp = postLetterAction(t, f.srv, "bot", map[string]any{
		"from":    peerAtlasID,
		"text":    "Check alerts",
		"expects": "done",
		"due":     1,
		"subject": "Alerts",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("open 3rd claim = (%d, %s)", resp.Code, resp.Body.String())
	}
	var c3Resp struct {
		Claim act.Record `json:"claim"`
	}
	_ = json.Unmarshal(resp.Body.Bytes(), &c3Resp)
	c3 := c3Resp.Claim

	// Clear initial message so we isolate reminder + withdraw messages cleanly.
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &inbox) != nil || len(inbox.Messages) != 1 {
		t.Fatalf("fetch c3 inbox = (%d, %s)", code, body)
	}
	_, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)

	gone := map[string]time.Time{}
	if err := f.srv.sweepOrphanClaims(t.Context(), gone, time.Now()); err != nil {
		t.Fatalf("sweepOrphanClaims #1: %v", err)
	}
	if err := f.srv.sweepOrphanClaims(t.Context(), gone, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatalf("sweepOrphanClaims #2: %v", err)
	}
	lease3, err := f.srv.db.LockClaim(t.Context(), c3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !lease3.Record.Open() {
		lease3.Close(t.Context())
		t.Fatalf("orphan sweeper declined active peer claim: %#v", lease3.Record)
	}
	lease3.Close(t.Context())

	if err := f.srv.pollClaim(t.Context(), c3.ID, time.Now().Add(2*time.Minute)); err != nil {
		t.Fatalf("pollClaim: %v", err)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &inbox) != nil || len(inbox.Messages) != 1 ||
		inbox.Messages[0].From != "panel" || inbox.Messages[0].Claim != c3.ID {
		t.Fatalf("expected overdue reminder in bot inbox, got (%d, %s)", code, body)
	}
	// Repeat enqueue with same MessageID stays idempotent.
	if dupID, err := f.srv.enqueuePeerMessage(t.Context(), store.PeerInboxEntry{
		Peer:      "bot",
		From:      "panel",
		Subject:   c3.Title,
		Text:      "duplicate",
		Claim:     c3.ID,
		MessageID: c3.ClaimMessageID(1, "peer"),
	}); err != nil || dupID != 0 {
		t.Fatalf("expected idempotent 0 for repeated claim reminder, got (%d, %v)", dupID, err)
	}
	_, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)

	resp = postLetterAction(t, f.srv, "", map[string]any{
		"from":    peerAtlasID,
		"re":      c3.ID,
		"outcome": "withdraw",
		"text":    "Handled manually",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("withdraw peer claim = (%d, %s), want 200", resp.Code, resp.Body.String())
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &inbox) != nil || len(inbox.Messages) != 1 ||
		inbox.Messages[0].Re != c3.ID || inbox.Messages[0].Outcome != "withdraw" ||
		inbox.Messages[0].Text != "Handled manually" {
		t.Fatalf("expected withdraw delivery in bot inbox, got (%d, %s)", code, body)
	}
}

func jsonInt64(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestPeerBidirectionalContactsAndClaimRepliesPG(t *testing.T) {
	f := newPeerTestFixture(t, map[string]struct {
		tok string
		cfg map[string]any
	}{
		"bot": {
			tok: peerTestToken1,
			cfg: map[string]any{
				"to":    []string{"contour:personal"},
				"inbox": true,
				"about": "Personal assistant bot",
			},
		},
		"other": {
			tok: peerTestToken2,
			cfg: map[string]any{
				"to":    []string{"atlas"},
				"inbox": true,
				"about": "Second peer",
			},
		},
	})

	readSessions := func(peerName, tok string) (map[string]peerSessionSummary, string) {
		t.Helper()
		code, body := f.call(t, peerName, tok, http.MethodGet, "/sessions", "")
		if code != http.StatusOK {
			t.Fatalf("%s GET /sessions = (%d, %s)", peerName, code, body)
		}
		var resp struct {
			Sessions []peerSessionSummary `json:"sessions"`
		}
		if err := json.Unmarshal([]byte(body), &resp); err != nil {
			t.Fatalf("%s unmarshal /sessions: %v (%s)", peerName, err, body)
		}
		byName := make(map[string]peerSessionSummary, len(resp.Sessions))
		for _, s := range resp.Sessions {
			byName[s.Name] = s
		}
		return byName, body
	}

	// 1. Before workbot writes, bot cannot see or write to workbot (outside `to`).
	sessions, _ := readSessions("bot", peerTestToken1)
	if _, ok := sessions["workbot"]; ok {
		t.Fatalf("workbot should not appear in bot /sessions before writing: %#v", sessions)
	}
	if atlas, ok := sessions["atlas"]; !ok || atlas.Via != "" {
		t.Fatalf("atlas in /sessions = (%#v, %v), want empty via", atlas, ok)
	}
	code, body := f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter", `{"to":"workbot","text":"unsolicited"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("unsolicited bot -> workbot = (%d, %s), want 403 recipient_not_allowed", code, body)
	}

	// 2. workbot (outside `to`) sends a letter to bot; bot reads and acks it.
	resp := postLetterAction(t, f.srv, "bot", map[string]any{"from": peerWorkID, "text": "Please check Evirma MR"})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Queued for bot") {
		t.Fatalf("workbot -> bot = (%d, %s), want 200 Queued for bot", resp.Code, resp.Body.String())
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK {
		t.Fatalf("bot /inbox = (%d, %s)", code, body)
	}
	var inbox struct {
		Messages []store.PeerInboxMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &inbox); err != nil || len(inbox.Messages) != 1 {
		t.Fatalf("bot /inbox = %s (%v)", body, err)
	}
	code, ackBody := f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)
	if code != http.StatusOK || !strings.Contains(ackBody, `"acked":1`) {
		t.Fatalf("bot ack = (%d, %s), want acked:1", code, ackBody)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || !strings.Contains(body, `"messages":[]`) {
		t.Fatalf("bot /inbox after ack = (%d, %s), want empty", code, body)
	}

	// 3. After ack, workbot appears in GET /sessions with via="wrote to you" and accepts letters.
	sessions, _ = readSessions("bot", peerTestToken1)
	if wb, ok := sessions["workbot"]; !ok || wb.Via != "wrote to you" || wb.Contour != f.work {
		t.Fatalf("workbot in bot /sessions = (%#v, %v), want via='wrote to you'", wb, ok)
	}
	if atlas, ok := sessions["atlas"]; !ok || atlas.Via != "" {
		t.Fatalf("atlas should keep empty via: %#v", atlas)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter", `{"to":"workbot","text":"Reply after ack"}`)
	if code != http.StatusOK {
		t.Fatalf("bot -> workbot after ack = (%d, %s), want 200", code, body)
	}
	sent := f.exec.sent()
	if len(sent) != 1 || sent[0].Target != "workbot" || sent[0].Text != "Reply after ack" ||
		sent[0].FromPeer == nil || sent[0].FromPeer.Name != "bot" {
		t.Fatalf("unexpected executor delivery for bot -> workbot: %#v", sent)
	}

	// 4. Another peer ("other") does not inherit bot's correspondent permission.
	otherSessions, _ := readSessions("other", peerTestToken2)
	if _, ok := otherSessions["workbot"]; ok {
		t.Fatalf("workbot leaked into other /sessions: %#v", otherSessions)
	}
	code, body = f.call(t, "other", peerTestToken2, http.MethodPost, "/letter", `{"to":"workbot","text":"nope"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("other -> workbot = (%d, %s), want 403 recipient_not_allowed", code, body)
	}

	// 5. 30-day window on fake clock: active at 29d, expired at 30d.
	f.now = f.now.Add(29 * 24 * time.Hour)
	sessions, _ = readSessions("bot", peerTestToken1)
	if wb, ok := sessions["workbot"]; !ok || wb.Via != "wrote to you" {
		t.Fatalf("workbot at 29d = (%#v, %v), want via='wrote to you'", wb, ok)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter", `{"to":"workbot","text":"Still within 30d"}`)
	if code != http.StatusOK {
		t.Fatalf("bot -> workbot at 29d = (%d, %s), want 200", code, body)
	}

	f.now = f.now.Add(24 * time.Hour)
	sessions, _ = readSessions("bot", peerTestToken1)
	if _, ok := sessions["workbot"]; ok {
		t.Fatalf("workbot should expire from /sessions at 30d: %#v", sessions)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter", `{"to":"workbot","text":"Expired"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("bot -> workbot at 30d = (%d, %s), want 403 recipient_not_allowed", code, body)
	}

	// 6. Claim from outside `to`: re passes both immediately and after 30d contact expiry.
	resp = postLetterAction(t, f.srv, "bot", map[string]any{
		"from":    peerWorkID,
		"text":    "Review outside to",
		"expects": "done",
		"due":     10,
		"subject": "External review",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("workbot -> bot claim c1 = (%d, %s)", resp.Code, resp.Body.String())
	}
	var c1Resp struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &c1Resp); err != nil || c1Resp.Claim.ID == "" {
		t.Fatalf("parse c1: %v (%s)", err, resp.Body.String())
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &inbox) != nil || len(inbox.Messages) != 1 {
		t.Fatalf("bot /inbox c1 = (%d, %s)", code, body)
	}
	_, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)

	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter",
		`{"text":"Looks good","re":"`+c1Resp.Claim.ID+`","outcome":"done"}`)
	if code != http.StatusOK {
		t.Fatalf("bot re c1 (omitting to) = (%d, %s), want 200", code, body)
	}
	lease1, err := f.srv.db.LockClaim(t.Context(), c1Resp.Claim.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease1.Record.State != "answered" {
		lease1.Close(t.Context())
		t.Fatalf("c1 state = %q, want answered", lease1.Record.State)
	}
	lease1.Close(t.Context())

	// Second claim from workbot: expire contact window past 30d, then reply with explicit `to`.
	resp = postLetterAction(t, f.srv, "bot", map[string]any{
		"from":    peerWorkID,
		"text":    "Slow task",
		"expects": "done",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("workbot -> bot claim c2 = (%d, %s)", resp.Code, resp.Body.String())
	}
	var c2Resp struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &c2Resp); err != nil || c2Resp.Claim.ID == "" {
		t.Fatalf("parse c2: %v (%s)", err, resp.Body.String())
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodGet, "/inbox", "")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &inbox) != nil || len(inbox.Messages) != 1 {
		t.Fatalf("bot /inbox c2 = (%d, %s)", code, body)
	}
	_, _ = f.call(t, "bot", peerTestToken1, http.MethodPost, "/inbox/ack", `{"ids":[`+jsonInt64(inbox.Messages[0].ID)+`]}`)

	f.now = f.now.Add(31 * 24 * time.Hour)
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter", `{"to":"workbot","text":"Plain after 31d"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("bot -> workbot plain after 31d = (%d, %s), want 403", code, body)
	}
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter",
		`{"to":"workbot","text":"Answered after 31d","re":"`+c2Resp.Claim.ID+`","outcome":"done"}`)
	if code != http.StatusOK {
		t.Fatalf("bot re c2 with explicit to after 31d = (%d, %s), want 200", code, body)
	}
	lease2, err := f.srv.db.LockClaim(t.Context(), c2Resp.Claim.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease2.Record.State != "answered" {
		lease2.Close(t.Context())
		t.Fatalf("c2 state = %q, want answered", lease2.Record.State)
	}
	lease2.Close(t.Context())

	// Foreign claim addressed to atlas (not bot) cannot be answered by bot even with valid `to`.
	resp = postLetterAction(t, f.srv, "atlas", map[string]any{
		"from":    peerWorkID,
		"text":    "Atlas only claim",
		"expects": "done",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("workbot -> atlas claim = (%d, %s)", resp.Code, resp.Body.String())
	}
	var cForeignResp struct {
		Claim act.Record `json:"claim"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &cForeignResp); err != nil || cForeignResp.Claim.ID == "" {
		t.Fatalf("parse cForeign: %v (%s)", err, resp.Body.String())
	}
	sentBefore := len(f.exec.sent())
	code, body = f.call(t, "bot", peerTestToken1, http.MethodPost, "/letter",
		`{"to":"workbot","text":"hijack","re":"`+cForeignResp.Claim.ID+`","outcome":"done"}`)
	if code != http.StatusConflict {
		t.Fatalf("bot answering foreign claim = (%d, %s), want 409", code, body)
	}
	if len(f.exec.sent()) != sentBefore {
		t.Fatalf("foreign claim reply reached executor: %#v", f.exec.sent())
	}

	// 7. Closed correspondent yields 404 session_not_found, while unknown outside `to` yields 403.
	resp = postLetterAction(t, f.srv, "other", map[string]any{"from": peerWorkID, "text": "Hello other"})
	if resp.Code != http.StatusOK {
		t.Fatalf("workbot -> other = (%d, %s)", resp.Code, resp.Body.String())
	}
	f.srv.host = hostWith(t, `{
		"sessions": [
			{"session":"atlas","sessionId":"`+peerAtlasID+`","cwd":"`+f.appCWD+`","configDir":"`+f.personalCfg+`","status":"idle","agent":"claude"}
		]
	}`)
	code, body = f.call(t, "other", peerTestToken2, http.MethodPost, "/letter", `{"to":"workbot","text":"Still there?"}`)
	if code != http.StatusNotFound || !strings.Contains(body, "session_not_found") {
		t.Fatalf("other -> closed workbot = (%d, %s), want 404 session_not_found", code, body)
	}
	code, body = f.call(t, "other", peerTestToken2, http.MethodPost, "/letter", `{"to":"neverwrote","text":"Hello"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "recipient_not_allowed") {
		t.Fatalf("other -> neverwrote = (%d, %s), want 403 recipient_not_allowed", code, body)
	}
}
