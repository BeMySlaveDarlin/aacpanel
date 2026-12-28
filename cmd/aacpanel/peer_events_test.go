package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aacpanel/internal/auth"
	"aacpanel/internal/notify"
	"aacpanel/internal/plugin"
	"aacpanel/internal/store"
)

type decodedPush struct {
	Title    string        `json:"title"`
	Body     string        `json:"body"`
	Tag      string        `json:"tag"`
	Severity string        `json:"severity"`
	URL      string        `json:"url"`
	Link     string        `json:"link"`
	Quiet    *notify.Quiet `json:"quiet"`
}

func (st *devicePushStand) decryptPush(t *testing.T, device int64, body []byte) decodedPush {
	t.Helper()
	st.mu.Lock()
	keys := st.uaKeys[device]
	st.mu.Unlock()
	if keys.priv == nil {
		t.Fatalf("no keys registered for device %d", device)
	}
	const saltLen = 16
	const headerLen = saltLen + 5 + 65
	salt := body[:saltLen]
	asPublicRaw := body[saltLen+5 : headerLen]
	ciphertext := body[headerLen:]

	asPublic, err := ecdh.P256().NewPublicKey(asPublicRaw)
	if err != nil {
		t.Fatalf("parse as public key: %v", err)
	}
	shared, err := keys.priv.ECDH(asPublic)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	keyInfo := append(append([]byte("WebPush: info\x00"), keys.priv.PublicKey().Bytes()...), asPublicRaw...)
	prkKey, err := hkdf.Extract(sha256.New, shared, keys.auth)
	if err != nil {
		t.Fatal(err)
	}
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		t.Fatal(err)
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("decrypt push: %v", err)
	}
	var out decodedPush
	if err := json.Unmarshal(plain[:len(plain)-1], &out); err != nil {
		t.Fatalf("unmarshal push %q: %v", plain[:len(plain)-1], err)
	}
	return out
}

func (st *devicePushStand) nextDecodedPush(t *testing.T, device int64, within time.Duration, what string) decodedPush {
	t.Helper()
	st.mu.Lock()
	ch := st.hits[device]
	st.mu.Unlock()
	select {
	case raw := <-ch:
		return st.decryptPush(t, device, raw)
	case <-time.After(within):
		t.Fatalf("device %d did not receive %s within %s", device, what, within)
		return decodedPush{}
	}
}

func attachTestPush(t *testing.T, srv *Server) *devicePushStand {
	t.Helper()
	st := newDevicePushStand(t, srv)
	srv.push.UseViews(srv.db.SessionViews())
	srv.push.UseOutbox(srv.recordPeerOutbox)
	return st
}

func TestPeerPushesTwoServersPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	remoteDB := newExtraTestDB(t)

	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "MAIN-PUSH")
	mainSt := attachTestPush(t, mainSrv)
	phone := mainSt.addDevice(t, "phone", true)

	remoteSrv, remoteCookie := newPanelWithDB(t, remoteDB, "MINI-PUSH")
	// Node has zero push subscriptions and still publishes to peer_events.
	attachTestPush(t, remoteSrv)

	pool, err := remoteDB.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var profID int
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profiles (name, config_dir) VALUES ('personal', '/secret/claude-home') RETURNING id`).Scan(&profID); err != nil {
		t.Fatal(err)
	}
	remoteH := remoteSrv.handler(remoteSrv.publicGate())
	remoteTS := httptest.NewServer(remoteH)
	defer remoteTS.Close()

	_, remoteKey, _ := createPeerKeyViaAPI(t, remoteH, remoteCookie, "main-key", store.PeerScopeConversations)

	// Event raised before main connects must stay silent on initial connect.
	remoteSrv.push.Send(notify.Message{
		Title:    "Old question",
		Body:     "Already standing",
		Tag:      "ask:old:1",
		Kind:     notify.KindAsk,
		Severity: notify.Critical,
		Session:  "old",
		Source:   notify.Source{Contour: "/secret/claude-home", Place: "/secret/proj/old", Name: "old"},
	})

	mainSrv.nodes.interval = 40 * time.Millisecond
	mainSrv.nodes.eventWait = 5 * time.Second
	mainSrv.nodes.eventMinGap = time.Millisecond
	mainSrv.nodes.eventRetryMin = 20 * time.Millisecond
	mainSrv.nodes.eventRetryMax = 80 * time.Millisecond
	mainH := mainSrv.handler(mainSrv.publicGate())

	addBody, _ := json.Marshal(map[string]string{"name": "mini", "address": remoteTS.URL, "key": remoteKey})
	addW := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if addW.Code != http.StatusCreated {
		t.Fatalf("connect failed: %d %s", addW.Code, addW.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(addW.Body.Bytes(), &node)

	monCtx, monCancel := context.WithCancel(t.Context())
	defer monCancel()
	go mainSrv.runNodeMonitor(monCtx)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), node.ID)
		if err == nil && cur.EventCursor != nil && *cur.EventCursor > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "first connect must stay silent")

	// Raise a question with sensitive fields that must be stripped from /peer/v1/events.
	remoteSrv.push.Send(notify.Message{
		Title:    "Question · pic",
		Body:     "Which option?",
		Tag:      "request:act-secret-99",
		Kind:     notify.KindAsk,
		Severity: notify.Critical,
		Session:  "pic",
		Act:      "act-secret-99",
		Screen:   "/app?secret=1",
		Plugin:   &notify.PluginPush{Instance: "gh", Event: "ev", Key: "k"},
		Source:   notify.Source{Contour: "/secret/claude-home", Place: "/secret/proj/pic", Rule: 77, Name: "pic"},
	})

	pfx := strconv.FormatInt(node.ID, 10) + "~"
	got := mainSt.nextDecodedPush(t, phone, 3*time.Second, "forwarded ask push")
	if got.Title != "mini · Question · pic" || got.Body != "Which option?" ||
		got.Severity != string(notify.Critical) || got.URL != "/app?session="+pfx+"pic" ||
		!strings.HasPrefix(got.Tag, pfx+"request:") {
		t.Fatalf("unexpected forwarded push: %+v", got)
	}
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "question delivered once")

	// Inspect raw /peer/v1/events response for forbidden fields/strings.
	req := httptest.NewRequest(http.MethodGet, "/peer/v1/events?after=0&wait=0", nil)
	req.Header.Set("Authorization", "Bearer "+remoteKey)
	rec := httptest.NewRecorder()
	remoteH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/events = %d: %s", rec.Code, rec.Body.String())
	}
	rawEvents := rec.Body.String()
	for _, forbidden := range []string{
		"/secret/", "act-secret-99", `"screen"`, `"plugin"`, `"place"`, `"rule"`,
		`"configDir"`, `"codexHome"`, `"agyHome"`, `"cwd"`, `"signIn"`,
	} {
		if strings.Contains(rawEvents, forbidden) {
			t.Errorf("/peer/v1/events leaked %s: %s", forbidden, rawEvents)
		}
	}
	wantContour := fmt.Sprintf("contour:%d", profID)
	if !strings.Contains(rawEvents, wantContour) {
		t.Errorf("/peer/v1/events did not normalize contour key to %s: %s", wantContour, rawEvents)
	}

	// A service alert travels to the main panel without its external link.
	remoteSrv.push.Send(notify.Message{
		Title:    "Critical · nightly-backup",
		Body:     "snapshot failed",
		Tag:      "service:9",
		Kind:     notify.KindService,
		Severity: notify.Critical,
		Source:   notify.Source{Service: "nightly-backup", Name: "nightly-backup"},
		Link:     "https://status.example/jobs/9",
	})
	svcPush := mainSt.nextDecodedPush(t, phone, 3*time.Second, "forwarded service push")
	if svcPush.Title != "mini · Critical · nightly-backup" || svcPush.Link != "" || svcPush.URL != "" {
		t.Fatalf("unexpected forwarded service push: %+v", svcPush)
	}
	if svcPush.Quiet == nil || svcPush.Quiet.What != "services" || svcPush.Quiet.Key != pfx+"nightly-backup" {
		t.Fatalf("unexpected forwarded service quiet button: %+v", svcPush.Quiet)
	}
	rawSvcReq := httptest.NewRequest(http.MethodGet, "/peer/v1/events?after=0&wait=0", nil)
	rawSvcReq.Header.Set("Authorization", "Bearer "+remoteKey)
	rawSvcRec := httptest.NewRecorder()
	remoteH.ServeHTTP(rawSvcRec, rawSvcReq)
	if strings.Contains(rawSvcRec.Body.String(), "status.example") || strings.Contains(rawSvcRec.Body.String(), `"link"`) {
		t.Fatalf("/peer/v1/events leaked external link: %s", rawSvcRec.Body.String())
	}

	// Renaming the node updates the title prefix without restarting the worker.
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPatch, "/api/nodes/"+strconv.FormatInt(node.ID, 10), `{"name":"studio"}`); w.Code != http.StatusOK {
		t.Fatalf("rename failed: %d %s", w.Code, w.Body.String())
	}
	remoteSrv.push.Send(notify.Message{
		Title:    "Limit · personal",
		Body:     "82% used",
		Tag:      "limit:codex:5h:alice@example.com:1790",
		Kind:     notify.KindLimit,
		Severity: notify.Warning,
		Source:   notify.Source{Contour: "/secret/claude-home", Name: "personal"},
	})
	limitPush := mainSt.nextDecodedPush(t, phone, 3*time.Second, "renamed node limit push")
	if limitPush.Title != "studio · Limit · personal" {
		t.Fatalf("renamed title = %q, want studio prefix", limitPush.Title)
	}
	if strings.Contains(limitPush.Tag, "alice@example.com") {
		t.Fatalf("limit tag leaked signIn identifier: %q", limitPush.Tag)
	}
}

func TestPeerPushesMutualNoLoopPG(t *testing.T) {
	dbA := newExtraTestDB(t)
	dbB := newExtraTestDB(t)

	srvA, cookieA := newPanelWithDB(t, dbA, "PANEL-A")
	srvB, cookieB := newPanelWithDB(t, dbB, "PANEL-B")
	stA := attachTestPush(t, srvA)
	stB := attachTestPush(t, srvB)
	devA := stA.addDevice(t, "phone-a", true)
	devB := stB.addDevice(t, "phone-b", true)

	for _, s := range []*Server{srvA, srvB} {
		s.nodes.interval = 40 * time.Millisecond
		s.nodes.eventWait = 5 * time.Second
		s.nodes.eventMinGap = time.Millisecond
		s.nodes.eventRetryMin = 20 * time.Millisecond
		s.nodes.eventRetryMax = 80 * time.Millisecond
	}

	hA := srvA.handler(srvA.publicGate())
	hB := srvB.handler(srvB.publicGate())
	tsA := httptest.NewServer(hA)
	defer tsA.Close()
	tsB := httptest.NewServer(hB)
	defer tsB.Close()

	_, keyForA, _ := createPeerKeyViaAPI(t, hA, cookieA, "from-b", store.PeerScopeConversations)
	_, keyForB, _ := createPeerKeyViaAPI(t, hB, cookieB, "from-a", store.PeerScopeConversations)

	bOnA, _ := json.Marshal(map[string]string{"name": "panel-b", "address": tsB.URL, "key": keyForB})
	if w := ownerJSON(t, hA, cookieA, http.MethodPost, "/api/nodes", string(bOnA)); w.Code != http.StatusCreated {
		t.Fatalf("connect B on A failed: %d %s", w.Code, w.Body.String())
	}
	aOnB, _ := json.Marshal(map[string]string{"name": "panel-a", "address": tsA.URL, "key": keyForA})
	if w := ownerJSON(t, hB, cookieB, http.MethodPost, "/api/nodes", string(aOnB)); w.Code != http.StatusCreated {
		t.Fatalf("connect A on B failed: %d %s", w.Code, w.Body.String())
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go srvA.runNodeMonitor(ctx)
	go srvB.runNodeMonitor(ctx)

	waitCursors := func(db *store.Store) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			list, err := db.ListPeerNodes(t.Context())
			if err == nil && len(list) == 1 && list[0].EventCursor != nil {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("event cursor did not initialize")
	}
	waitCursors(dbA)
	waitCursors(dbB)

	srvA.push.Send(notify.Message{
		Title:    "Ping",
		Body:     "Once only",
		Tag:      "ask:s1:1",
		Kind:     notify.KindAsk,
		Severity: notify.Critical,
		Session:  "s1",
	})

	_ = stA.nextDecodedPush(t, devA, 2*time.Second, "local push on A")
	gotB := stB.nextDecodedPush(t, devB, 3*time.Second, "forwarded push on B")
	if gotB.Title != "panel-a · Ping" {
		t.Fatalf("B got unexpected title %q", gotB.Title)
	}
	stA.expectNoPush(t, devA, 200*time.Millisecond, "loop back to A")
	stB.expectNoPush(t, devB, 200*time.Millisecond, "duplicate on B")

	headB, err := dbB.PeerEventsHead(t.Context())
	if err != nil || headB != 0 {
		t.Fatalf("forwarded event leaked into B peer_events: head=%d err=%v", headB, err)
	}
}

func TestPeerPushesOutageAndRestartPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	remoteDB := newExtraTestDB(t)

	var clockMu sync.Mutex
	mainNow := time.Now()
	setMainNow := func(ts time.Time) {
		clockMu.Lock()
		mainNow = ts
		clockMu.Unlock()
	}
	getMainNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return mainNow
	}

	var remoteNow atomic.Int64
	remoteNow.Store(time.Now().Unix())

	var failRemote atomic.Bool
	remoteSrv, remoteCookie := newPanelWithDB(t, remoteDB, "OUTAGE-MINI")
	remoteSrv.peerClock = func() time.Time { return time.Unix(remoteNow.Load(), 0) }
	remoteSrv.host = hostWith(t, `{
		"at": 1700000000,
		"sessions": [
			{"session":"s1","status":"waiting","waitingFor":"input"},
			{"session":"s2","status":"idle","ask":{"header":"Q","text":"pick"}},
			{"session":"s3","status":"idle"},
			{"session":"s4","status":"idle","sleeping":true,"ask":{"header":"Q","text":"sleep"}},
			{"session":"s5","status":"idle","ask":{"header":"Q","text":"held"},"parentQuestion":{"parent":"lead"}}
		]
	}`)
	attachTestPush(t, remoteSrv)

	remoteRawH := remoteSrv.handler(remoteSrv.publicGate())
	remoteTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failRemote.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		remoteRawH.ServeHTTP(w, r)
	}))
	defer remoteTS.Close()

	keyID, remoteKey, _ := createPeerKeyViaAPI(t, remoteRawH, remoteCookie, "main", store.PeerScopeConversations)
	if err := remoteDB.SessionViews().MarkPeer(t.Context(), keyID, "s1"); err != nil {
		t.Fatal(err)
	}

	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "OUTAGE-MAIN")
	mainSrv.peerClock = getMainNow
	mainSrv.nodes.offlineAfter = 3 * time.Minute
	mainSrv.nodes.staleEventSec = 300
	mainSt := attachTestPush(t, mainSrv)
	phone := mainSt.addDevice(t, "phone", true)
	mainH := mainSrv.handler(mainSrv.publicGate())

	addBody, _ := json.Marshal(map[string]string{"name": "mini", "address": remoteTS.URL, "key": remoteKey})
	addW := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if addW.Code != http.StatusCreated {
		t.Fatalf("connect failed: %d %s", addW.Code, addW.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(addW.Body.Bytes(), &node)
	node, err := mainDB.PeerNode(t.Context(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("node:%d", node.ID)

	// Record initial cursor.
	initReply, err := mainSrv.callPeerEvents(t.Context(), node, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := mainDB.SetPeerNodeEventCursor(t.Context(), node.ID, initReply.Head); err != nil {
		t.Fatal(err)
	}

	// Outage starts: < 3 min emits nothing.
	failRemote.Store(true)
	base := time.Now()
	setMainNow(base)
	if _, err := mainSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	mainSt.expectNoPush(t, phone, 120*time.Millisecond, "offline under 3 minutes")

	// After 3 min emits one warning push.
	setMainNow(base.Add(4 * time.Minute))
	if _, err := mainSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	downPush := mainSt.nextDecodedPush(t, phone, 2*time.Second, "node out of reach push")
	if downPush.Title != "mini is out of reach" ||
		downPush.Body != "No answer for 4 min. Its sessions are shown as they were." ||
		downPush.Tag != tag || downPush.Severity != string(notify.Warning) {
		t.Fatalf("unexpected down push: %+v", downPush)
	}

	// Five events occur during the outage (all older than 5 min when node returns).
	for i := range 5 {
		remoteSrv.push.Send(notify.Message{
			Title: fmt.Sprintf("Stale %d", i), Body: "old", Tag: fmt.Sprintf("ask:old:%d", i),
			Kind: notify.KindAsk, Severity: notify.Critical, Session: "s1",
		})
	}
	remoteNow.Store(base.Add(time.Hour).Unix())

	// Restart main mid-outage: must NOT repeat the outage push.
	restartedSrv, _ := newPanelWithDB(t, mainDB, "OUTAGE-MAIN-2")
	restartedSrv.peerClock = getMainNow
	restartedSrv.nodes.offlineAfter = 3 * time.Minute
	restartedSrv.nodes.staleEventSec = 300
	attachTestPush(t, restartedSrv)
	restartedSrv.push.UseHTTPClient(mainSt.ts.Client())
	if _, err := restartedSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	mainSt.expectNoPush(t, phone, 120*time.Millisecond, "restart mid-outage must not repeat push")

	// Node comes back after 1 hour: emits one back push with 2 waiting sessions,
	// preserves peer view mark on s1, and skips the 5 stale events.
	failRemote.Store(false)
	setMainNow(base.Add(time.Hour))
	if _, err := restartedSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	backPush := mainSt.nextDecodedPush(t, phone, 2*time.Second, "node back push")
	if backPush.Title != "mini is back" || backPush.Body != "2 sessions wait for you" ||
		backPush.Tag != tag || backPush.Severity != string(notify.Warning) {
		t.Fatalf("unexpected back push: %+v", backPush)
	}
	peerSeen, err := remoteDB.SessionViews().WatchingPeer(t.Context(), "s1", time.Minute)
	if err != nil || len(peerSeen) != 1 || peerSeen[0] != keyID {
		t.Fatalf("recovery /peer/v1/host cleared peer view mark: %v (%v)", peerSeen, err)
	}

	// Process the backlog via the event loop and confirm stale events are skipped while cursor advances
	// and no duplicate away-waiting summary push follows the recent "is back" push.
	evCtx, evCancel := context.WithCancel(t.Context())
	restartedSrv.nodes.eventWait = 50 * time.Millisecond
	restartedSrv.nodes.eventMinGap = time.Millisecond
	go restartedSrv.watchPeerEvents(evCtx, node, make(chan struct{}))
	deadline := time.Now().Add(2 * time.Second)
	wantHead, _ := remoteDB.PeerEventsHead(t.Context())
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), node.ID)
		if err == nil && cur.EventCursor != nil && *cur.EventCursor == wantHead {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	evCancel()
	cur, err := mainDB.PeerNode(t.Context(), node.ID)
	if err != nil || cur.EventCursor == nil || *cur.EventCursor != wantHead {
		t.Fatalf("cursor did not advance past stale events: got=%+v want=%d", cur.EventCursor, wantHead)
	}
	mainSt.expectNoPush(t, phone, 120*time.Millisecond, "stale outage events must not push")

	// Zero waiting sessions yields "Nothing waits for you" with info severity,
	// and an outage during downtime is noticed with elapsed duration.
	remoteSrv.host = hostWith(t, `{"at":1700000000,"sessions":[{"session":"s1","status":"idle"}]}`)
	pool, _ := mainDB.Pool()
	_, _ = pool.Exec(t.Context(), `UPDATE peer_nodes SET status = 'offline', offline_since = now() - interval '10 minutes', offline_told = false WHERE id = $1`, node.ID)
	setMainNow(time.Now())
	downWhileAway, err := mainDB.PeerNode(t.Context(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	restartedSrv.maybeNotifyNodeDown(t.Context(), downWhileAway)
	awayDown := mainSt.nextDecodedPush(t, phone, 2*time.Second, "outage during downtime")
	if awayDown.Body != "No answer for 10 min. Its sessions are shown as they were." {
		t.Fatalf("downtime outage body = %q", awayDown.Body)
	}
	if _, err := restartedSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	zeroBack := mainSt.nextDecodedPush(t, phone, 2*time.Second, "back with nothing waiting")
	if zeroBack.Body != "Nothing waits for you" || zeroBack.Severity != string(notify.Info) {
		t.Fatalf("zero waiting back push = %+v", zeroBack)
	}

	// Revoked key notifies immediately without waiting 3 minutes.
	if err := remoteDB.RevokePeerKey(t.Context(), keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := restartedSrv.checkPeerNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	revPush := mainSt.nextDecodedPush(t, phone, 2*time.Second, "revoked key push")
	if revPush.Title != "mini no longer accepts this panel's key" || revPush.Body != "Connect it again in Settings." || revPush.Tag != tag {
		t.Fatalf("unexpected revoked push: %+v", revPush)
	}
}

func TestPeerPushesQuietAndViewingPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	remoteDB := newExtraTestDB(t)

	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "QV-MAIN")
	mainSt := attachTestPush(t, mainSrv)
	phone := mainSt.addDevice(t, "phone", true)
	laptop := mainSt.addDevice(t, "laptop", true)
	mainSrv.host = hostWith(t, `{"at":1700000000,"sessions":[{"session":"local","status":"idle"}]}`)

	remoteSrv, remoteCookie := newPanelWithDB(t, remoteDB, "QV-MINI")
	attachTestPush(t, remoteSrv)
	rPool, _ := remoteDB.Pool()
	var remoteProfID int
	if err := rPool.QueryRow(t.Context(),
		`INSERT INTO profiles (name, config_dir) VALUES ('personal', '/secret/personal') RETURNING id`).Scan(&remoteProfID); err != nil {
		t.Fatal(err)
	}
	remoteH := remoteSrv.handler(remoteSrv.publicGate())
	remoteTS := httptest.NewServer(remoteH)
	defer remoteTS.Close()
	_, remoteKey, _ := createPeerKeyViaAPI(t, remoteH, remoteCookie, "main", store.PeerScopeConversations)

	mainSrv.nodes.interval = 40 * time.Millisecond
	mainSrv.nodes.eventWait = 5 * time.Second
	mainSrv.nodes.eventMinGap = time.Millisecond
	mainH := mainSrv.handler(mainSrv.publicGate())

	addBody, _ := json.Marshal(map[string]string{"name": "mini", "address": remoteTS.URL, "key": remoteKey})
	addW := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if addW.Code != http.StatusCreated {
		t.Fatalf("connect failed: %d %s", addW.Code, addW.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(addW.Body.Bytes(), &node)
	pfx := strconv.FormatInt(node.ID, 10) + "~"
	remoteContour := pfx + "contour:" + strconv.Itoa(remoteProfID)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go mainSrv.runNodeMonitor(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), node.ID)
		if err == nil && cur.EventCursor != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Remote done push carries a contour quiet button; muting it silences only remote contour.
	remoteSrv.push.Send(notify.Message{
		Title: "Turn finished · pic", Body: "12 min", Tag: "done:s1:1",
		Kind: notify.KindDone, Severity: notify.Info, Session: "pic",
		Source: notify.Source{Contour: "/secret/personal", Place: "/secret/proj/pic", Name: "pic"},
	})
	donePhone := mainSt.nextDecodedPush(t, phone, 3*time.Second, "remote done on phone")
	_ = mainSt.nextDecodedPush(t, laptop, 3*time.Second, "remote done on laptop")
	if donePhone.Quiet == nil || donePhone.Quiet.What != "sessions" || donePhone.Quiet.Key != remoteContour || donePhone.Quiet.Label != "Quiet: mini · personal" {
		t.Fatalf("unexpected remote done quiet button: %+v", donePhone.Quiet)
	}

	quietBody, _ := json.Marshal(donePhone.Quiet)
	if code, _ := mainSt.callAs(t, phone, mainSrv.apiPushQuiet, http.MethodPost, "/api/push/quiet", string(quietBody)); code != http.StatusOK {
		t.Fatalf("quiet remote contour = %d", code)
	}
	remoteSrv.push.Send(notify.Message{
		Title: "Turn finished · pic", Body: "14 min", Tag: "done:s1:2",
		Kind: notify.KindDone, Severity: notify.Info, Session: "pic",
		Source: notify.Source{Contour: "/secret/personal", Place: "/secret/proj/pic", Name: "pic"},
	})
	_ = mainSt.nextDecodedPush(t, laptop, 3*time.Second, "remote done still reaches laptop")
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "muted remote contour silenced phone")

	// Local contour with the exact same numeric id still reaches phone.
	mainSrv.push.Send(notify.Message{
		Title: "Local done", Body: "10 min", Tag: "done:loc:1",
		Kind: notify.KindDone, Severity: notify.Info, Session: "local",
		Source: notify.Source{Contour: "contour:" + strconv.Itoa(remoteProfID), Place: "/srv/local"},
	})
	_ = mainSt.nextDecodedPush(t, phone, 2*time.Second, "local contour same id still pushes")

	// Opening the remote session on phone records viewing on main and suppresses push for phone only.
	if code, _ := mainSt.callAs(t, phone, mainSrv.apiHost, http.MethodGet, "/api/host?viewing="+pfx+"pic", ""); code != http.StatusOK {
		t.Fatalf("GET /api/host?viewing=remote = %d", code)
	}
	remoteSrv.push.Send(notify.Message{
		Title: "Question · pic", Body: "Looking?", Tag: "ask:s1:3",
		Kind: notify.KindAsk, Severity: notify.Critical, Session: "pic",
		Source: notify.Source{Contour: "/secret/personal", Place: "/secret/proj/pic"},
	})
	_ = mainSt.nextDecodedPush(t, laptop, 3*time.Second, "remote ask reaches laptop")
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "session open on phone suppresses remote push")

	// Deleting the node purges its muted contour key from phone's push prefs.
	if w := ownerJSON(t, mainH, mainCookie, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(node.ID, 10), ""); w.Code != http.StatusOK {
		t.Fatalf("delete node = %d %s", w.Code, w.Body.String())
	}
	prefs := mainSrv.devicePushPrefs(t.Context(), phone)
	for _, s := range prefs.Sessions {
		if strings.HasPrefix(s, pfx) {
			t.Fatalf("deleted node key stayed in phone prefs: %+v", prefs.Sessions)
		}
	}
}

func TestPeerEventsRevokeCancelsWaitPG(t *testing.T) {
	srv, ownerCookie, _ := newPeerPanelServer(t)
	h := srv.handler(srv.publicGate())
	keyID, plainKey, _ := createPeerKeyViaAPI(t, h, ownerCookie, "wait-key", store.PeerScopeConversations)

	head, err := srv.db.PeerEventsHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/peer/v1/events?after=%d&wait=25", head), nil)
		req.Header.Set("Authorization", "Bearer "+plainKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		done <- w.Code
	}()
	// Wait briefly until the handler registers its stream context.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		srv.peerStreams.mu.Lock()
		n := len(srv.peerStreams.active[keyID])
		srv.peerStreams.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	started := time.Now()
	if w := ownerJSON(t, h, ownerCookie, http.MethodDelete, "/api/peer-keys/"+strconv.FormatInt(keyID, 10), ""); w.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case code := <-done:
		if code != http.StatusUnauthorized {
			t.Fatalf("revoked wait returned %d, want 401", code)
		}
		if elapsed := time.Since(started); elapsed > 2*time.Second {
			t.Fatalf("revoked wait took too long: %s", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoking key did not cancel waiting /peer/v1/events")
	}
}

func TestPeerEventsHostilePG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "HOSTILE-MAIN")
	mainSt := attachTestPush(t, mainSrv)
	phone := mainSt.addDevice(t, "phone", true)

	// Older node without GET /peer/v1/events must never be polled for events.
	var oldEventsHits atomic.Int64
	oldTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/events" {
			oldEventsHits.Add(1)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{
			"panelId":  "11111111-2222-4333-8444-555555555555",
			"name":     "old",
			"protocol": 1,
			"routes":   []string{"GET /peer/v1/hello", "GET /peer/v1/host"},
		})
	}))
	defer oldTS.Close()

	var mode atomic.Value
	mode.Store("init")
	hostileTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/hello" {
			writeJSON(w, map[string]any{
				"panelId":  "22222222-2222-4333-8444-666666666666",
				"name":     "evil",
				"protocol": 1,
				"routes":   []string{"GET /peer/v1/hello", "GET /peer/v1/events"},
			})
			return
		}
		switch mode.Load().(string) {
		case "init":
			writeJSON(w, map[string]any{"head": 10, "events": []any{}})
		case "huge":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(bytes.Repeat([]byte("x"), peerEventsBodyMax+128))
		case "bad_items":
			writeJSON(w, map[string]any{
				"head": 17,
				"events": []map[string]any{
					{"id": 11, "ageSec": 0, "title": "t", "body": "b", "tag": "ask:1", "kind": "unknown", "severity": "info"},
					{"id": 12, "ageSec": 0, "title": "t", "body": "b", "tag": "ask:2", "kind": "ask", "severity": "extreme"},
					{"id": 13, "ageSec": 0, "title": "t", "body": "b", "tag": "node:99", "kind": "node", "severity": "warning"},
					{"id": 14, "ageSec": 0, "title": "", "body": "b", "tag": "ask:6", "kind": "ask", "severity": "info"},
					{"id": 15, "ageSec": 0, "title": "Bad session 1", "body": "still sent", "tag": "ask:3", "kind": "ask", "severity": "critical", "session": "../escape"},
					{"id": 16, "ageSec": 0, "title": "Bad session 2", "body": "still sent", "tag": "ask:4", "kind": "ask", "severity": "critical", "session": "3~spoof"},
					{"id": 17, "ageSec": 0, "title": "Bad session 3", "body": "still sent", "tag": "ask:5", "kind": "ask", "severity": "critical", "session": strings.Repeat("a", 130)},
				},
			})
		case "burst":
			evs := make([]map[string]any, 0, 35)
			for i := range 35 {
				evs = append(evs, map[string]any{
					"id": 18 + i, "ageSec": 0, "title": fmt.Sprintf("Ev %d", i), "body": "ok",
					"tag": fmt.Sprintf("done:b:%d", i), "kind": "done", "severity": "info",
				})
			}
			writeJSON(w, map[string]any{"head": 52, "events": evs})
		case "reset":
			writeJSON(w, map[string]any{"head": 2, "events": []any{}})
		}
	}))
	defer hostileTS.Close()

	mainH := mainSrv.handler(mainSrv.publicGate())
	oldBody, _ := json.Marshal(map[string]string{"name": "old", "address": oldTS.URL, "key": "k-old"})
	if w := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(oldBody)); w.Code != http.StatusCreated {
		t.Fatalf("add old failed: %d %s", w.Code, w.Body.String())
	}
	mainSrv.nodes.interval = 40 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go mainSrv.runNodeMonitor(ctx)
	time.Sleep(120 * time.Millisecond)
	if oldEventsHits.Load() != 0 {
		t.Fatalf("older node without events route received %d /peer/v1/events requests", oldEventsHits.Load())
	}
	cancel()

	evilBody, _ := json.Marshal(map[string]string{"name": "evil", "address": hostileTS.URL, "key": "k-evil"})
	ew := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(evilBody))
	if ew.Code != http.StatusCreated {
		t.Fatalf("add evil failed: %d %s", ew.Code, ew.Body.String())
	}
	var evilNode store.PeerNode
	_ = json.Unmarshal(ew.Body.Bytes(), &evilNode)
	evilNode, err := mainDB.PeerNode(t.Context(), evilNode.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Huge body (> 1 MiB) is rejected.
	mode.Store("huge")
	if _, err := mainSrv.callPeerEvents(t.Context(), evilNode, nil, 0); err == nil {
		t.Fatal("oversized /peer/v1/events response was accepted")
	}

	// Hostile kinds/severities/empty titles are dropped; invalid sessions still push without URL.
	if err := mainDB.SetPeerNodeEventCursor(t.Context(), evilNode.ID, 10); err != nil {
		t.Fatal(err)
	}
	mode.Store("bad_items")
	evCtx, evCancel := context.WithCancel(t.Context())
	mainSrv.nodes.eventWait = 50 * time.Millisecond
	mainSrv.nodes.eventMinGap = time.Millisecond
	mainSrv.nodes.eventRetryMin = 20 * time.Millisecond
	mainSrv.nodes.eventRetryMax = 40 * time.Millisecond
	go mainSrv.watchPeerEvents(evCtx, evilNode, make(chan struct{}))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), evilNode.ID)
		if err == nil && cur.EventCursor != nil && *cur.EventCursor == 17 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	evCancel()
	for i := range 3 {
		p := mainSt.nextDecodedPush(t, phone, 2*time.Second, fmt.Sprintf("invalid session fallback %d", i))
		if p.URL != "" || !strings.Contains(p.Title, "Bad session") {
			t.Fatalf("unexpected invalid-session push %d: %+v", i, p)
		}
	}
	mainSt.expectNoPush(t, phone, 120*time.Millisecond, "unknown kind/severity/node/empty title must be rejected")

	// Rate burst: 35 valid events deliver at most 30 within one minute and log one summary line.
	var logBuf bytes.Buffer
	prevLog := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevLog)

	mainSt.mu.Lock()
	mainSt.hits[phone] = make(chan []byte, 40)
	mainSt.mu.Unlock()
	mode.Store("burst")
	bCtx, bCancel := context.WithCancel(t.Context())
	go mainSrv.watchPeerEvents(bCtx, evilNode, make(chan struct{}))
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), evilNode.ID)
		if err == nil && cur.EventCursor != nil && *cur.EventCursor == 52 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Reset cursor when node DB was recreated (head < cursor).
	mode.Store("reset")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := mainDB.PeerNode(t.Context(), evilNode.ID)
		if err == nil && cur.EventCursor != nil && *cur.EventCursor == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	bCancel()
	log.SetOutput(prevLog)
	if lines := strings.Count(logBuf.String(), "push rate limit exceeded"); lines != 1 || !strings.Contains(logBuf.String(), "dropped 5 pushes") {
		t.Fatalf("expected one rate-limit summary log with dropped 5, got (%d): %s", lines, logBuf.String())
	}
	cur, _ := mainDB.PeerNode(t.Context(), evilNode.ID)
	if cur.EventCursor == nil || *cur.EventCursor != 2 {
		t.Fatalf("cursor did not reset after head<cursor: %+v", cur.EventCursor)
	}
	gotCount := 0
	collect := time.After(400 * time.Millisecond)
loop:
	for {
		select {
		case <-mainSt.hits[phone]:
			gotCount++
		case <-collect:
			break loop
		}
	}
	if gotCount != peerEventsRateCap {
		t.Fatalf("rate limit delivered %d pushes, want %d", gotCount, peerEventsRateCap)
	}
}

func TestPeerOutboxFailureKeepsLocalPushPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	brokenDB := newExtraTestDB(t)
	srv, _ := newPanelWithDB(t, mainDB, "OUTBOX-FAIL")
	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "phone", true)

	// Point the outbox at a closed database handle so outbox writes fail.
	brokenDB.Close()
	outboxSrv := &Server{db: brokenDB}
	srv.push.UseOutbox(outboxSrv.recordPeerOutbox)

	srv.push.Send(notify.Message{
		Title:    "Local still works",
		Body:     "Even when outbox fails",
		Tag:      "ask:loc:1",
		Kind:     notify.KindAsk,
		Severity: notify.Critical,
	})
	got := st.nextDecodedPush(t, phone, 2*time.Second, "local push despite outbox failure")
	if got.Title != "Local still works" {
		t.Fatalf("unexpected local push: %+v", got)
	}
}

func TestPeerEventsTagSanitizeAndSpaces(t *testing.T) {
	now := time.Now()
	report := notify.Look(notify.World{Now: now}, notify.World{
		Now:        now,
		LimitsSeen: true,
		Limits: []notify.Limit{
			{Contour: "personal", ConfigDir: "/c1", SignIn: "shared", Window: "5h", Pct: 88, ResetsAt: now.Add(time.Hour).Unix()},
			{Contour: "Evirma", ConfigDir: "/c2", SignIn: "shared", Window: "5h", Pct: 90, ResetsAt: now.Add(time.Hour).Unix()},
		},
	})
	if len(report.Raise) != 1 || !strings.Contains(report.Raise[0].Key, ", ") {
		t.Fatalf("expected merged limit key with space, got %+v", report.Raise)
	}
	msg, err := translatePeerEvent(2, "mini", peerEventItem{
		ID: 1, Title: report.Raise[0].Title, Body: report.Raise[0].Body,
		Tag: report.Raise[0].Key, Kind: notify.KindLimit, Severity: string(notify.Warning),
	})
	if err != nil {
		t.Fatalf("merged limit tag with space was rejected: %v", err)
	}
	if !strings.HasPrefix(msg.Tag, "2~limit:5h:personal, Evirma:") {
		t.Fatalf("unexpected translated tag: %q", msg.Tag)
	}

	prefix := strings.Repeat("x", peerEventTagMax+10)
	a, err := translatePeerEvent(2, "mini", peerEventItem{
		ID: 2, Title: "Long A", Body: "b", Tag: prefix + "-one\n", Kind: notify.KindAsk, Severity: "critical",
	})
	if err != nil {
		t.Fatalf("overlong tag A failed: %v", err)
	}
	b, err := translatePeerEvent(2, "mini", peerEventItem{
		ID: 3, Title: "Long B", Body: "b", Tag: prefix + "-two", Kind: notify.KindAsk, Severity: "critical",
	})
	if err != nil {
		t.Fatalf("overlong tag B failed: %v", err)
	}
	if len(a.Tag) != len("2~")+peerEventTagMax || len(b.Tag) != len("2~")+peerEventTagMax || a.Tag == b.Tag {
		t.Fatalf("overlong tags must stay bounded and distinct: lenA=%d lenB=%d same=%v", len(a.Tag), len(b.Tag), a.Tag == b.Tag)
	}
}

func TestPeerEventsMinGapAndCursorBackoffPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "GAP-MAIN")
	attachTestPush(t, mainSrv)

	var hits atomic.Int64
	fastTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/peer/v1/hello" {
			writeJSON(w, map[string]any{"panelId": "33333333-3333-4333-8333-333333333333", "name": "fast", "protocol": 1, "routes": []string{"GET /peer/v1/events"}})
			return
		}
		hits.Add(1)
		writeJSON(w, map[string]any{"head": 1, "events": []any{}})
	}))
	defer fastTS.Close()

	mainH := mainSrv.handler(mainSrv.publicGate())
	addBody, _ := json.Marshal(map[string]string{"name": "fast", "address": fastTS.URL, "key": "k"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add node = %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)
	node, _ = mainDB.PeerNode(t.Context(), node.ID)
	_ = mainDB.SetPeerNodeEventCursor(t.Context(), node.ID, 1)

	mainSrv.nodes.eventWait = 10 * time.Millisecond
	mainSrv.nodes.eventMinGap = 80 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 210*time.Millisecond)
	defer cancel()
	mainSrv.watchPeerEvents(ctx, node, make(chan struct{}))
	if n := hits.Load(); n > 3 {
		t.Fatalf("immediately-empty server polled %d times in 210ms with 80ms minGap (expected <= 3)", n)
	}

	// Cursor write failure backs off instead of spinning.
	pool, _ := mainDB.Pool()
	if _, err := pool.Exec(t.Context(), `CREATE FUNCTION fail_cursor() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'cursor write denied'; END; $$ LANGUAGE plpgsql;
		CREATE TRIGGER fail_cursor_trg BEFORE UPDATE OF event_cursor ON peer_nodes FOR EACH ROW EXECUTE FUNCTION fail_cursor();`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_cursor_trg ON peer_nodes; DROP FUNCTION IF EXISTS fail_cursor();`)
	})
	mainSrv.nodes.eventMinGap = time.Millisecond
	mainSrv.nodes.eventRetryMin = 90 * time.Millisecond
	mainSrv.nodes.eventRetryMax = 180 * time.Millisecond
	var headHits atomic.Int64
	bumpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headHits.Add(1)
		writeJSON(w, map[string]any{"head": 99, "events": []any{}})
	}))
	defer bumpTS.Close()
	node.Address = bumpTS.URL
	_, _ = pool.Exec(t.Context(), `UPDATE peer_nodes SET address = $2 WHERE id = $1`, node.ID, bumpTS.URL)

	ctx2, cancel2 := context.WithTimeout(t.Context(), 190*time.Millisecond)
	defer cancel2()
	mainSrv.watchPeerEvents(ctx2, node, make(chan struct{}))
	if n := headHits.Load(); n > 2 {
		t.Fatalf("cursor write failure spun %d times in 190ms with 90ms retryMin (expected <= 2)", n)
	}
}

func TestPeerOutboxFiltersAndPluginNoSubsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	pool, _ := srv.db.Pool()
	_, _ = pool.Exec(t.Context(), `DELETE FROM push_subscriptions; DELETE FROM peer_events; DELETE FROM peer_keys;`)
	srv.push = notify.New(auth.NewStore(srv.db), "mailto:owner@example.net")
	srv.push.UseOutbox(srv.recordPeerOutbox)

	// Add an active peer key so outbox writes run with zero local push subscriptions.
	sum := sha256.Sum256([]byte("plugin-no-subs-key"))
	if _, err := srv.db.CreatePeerKey(t.Context(), "main", store.PeerScopeConversations, sum[:]); err != nil {
		t.Fatal(err)
	}

	// KindNode and PluginDefaultOff messages must never enter peer_events.
	srv.push.Send(notify.Message{Title: "Other down", Body: "b", Tag: "node:9", Kind: notify.KindNode, Severity: notify.Warning})
	srv.push.Send(notify.Message{Title: "Off plugin", Body: "b", Tag: "plugin:x:1", Kind: notify.KindPlugin, Severity: notify.Warning, PluginDefaultOff: true})
	head, err := srv.db.PeerEventsHead(t.Context())
	if err != nil || head != 0 {
		t.Fatalf("KindNode or PluginDefaultOff leaked into peer_events: head=%d err=%v", head, err)
	}

	// Install a plugin with one default-on and one default-off event and poll with zero subscriptions.
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), filepath.Join(root, "proj"))
	eventsFile := filepath.Join(t.TempDir(), "events.json")
	if err := os.WriteFile(eventsFile, []byte(`{"cursor":"c1","events":[
		{"event":"ci_failed","key":"ci-1","title":"CI failed","body":"b"},
		{"event":"pr_merged","key":"mg-1","title":"PR merged","body":"b"}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "plugins", "pns")
	manifest := map[string]any{
		"apiVersion": 1, "id": "pns", "name": "PNS", "version": "0.1.0",
		"server": map[string]any{"command": []string{"bin/server"}},
		"events": []map[string]any{
			{"id": "ci_failed", "title": "CI failed", "push": true},
			{"id": "pr_merged", "title": "PR merged", "push": false},
		},
		"poll": map[string]any{"everyMin": 1},
	}
	script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"pns","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"tools":[{"name":"poll_events","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"poll_events"'*)
      ev=$(cat %q | tr '\n' ' ')
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":%%s}}\n' "$id" "$ev" ;;
  esac
done
`, eventsFile)
	writeShellPlugin(t, src, manifest, script)
	rec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{Path: src})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body.String())
	}
	var rev PluginReviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &rev)
	doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{PluginID: "pns", ProfileID: acme.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	row, err := srv.db.PluginInstanceByID(t.Context(), instResp.Instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugin.ParseManifest(row.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	localPushed, err := srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || localPushed != 0 {
		t.Fatalf("poll with zero local subs = (%d, %v), want (0, nil)", localPushed, err)
	}
	_, rows, err := srv.db.ListPeerEventsAfter(t.Context(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Message.Title, "CI failed") {
		t.Fatalf("expected only default-on ci_failed in peer_events, got %+v", rows)
	}
	var pushedFlag bool
	if err := pool.QueryRow(t.Context(), `SELECT pushed FROM plugin_events_seen WHERE instance_id = $1 AND event_key = 'ci-1'`, row.ID).Scan(&pushedFlag); err != nil {
		t.Fatal(err)
	}
	if pushedFlag {
		t.Fatal("plugin_events_seen.pushed must stay false when no local device was notified")
	}
}

func TestPeerMainDowntimeSummaryPG(t *testing.T) {
	mainDB := newExtraTestDB(t)
	mainSrv, mainCookie := newPanelWithDB(t, mainDB, "AWAY-MAIN")
	mainSt := attachTestPush(t, mainSrv)
	phone := mainSt.addDevice(t, "phone", true)

	var waitingCount atomic.Int64
	waitingCount.Store(2)
	nodeTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/peer/v1/hello":
			writeJSON(w, map[string]any{"panelId": "44444444-4444-4444-8444-444444444444", "name": "mini", "protocol": 1, "routes": []string{"GET /peer/v1/events", "GET /peer/v1/host"}})
		case "/peer/v1/host":
			sessions := []map[string]any{}
			for i := range waitingCount.Load() {
				sessions = append(sessions, map[string]any{"session": fmt.Sprintf("w%d", i), "status": "waiting"})
			}
			writeJSON(w, map[string]any{"at": 1700000000, "sessions": sessions})
		case "/peer/v1/events":
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			if after >= 150 {
				writeJSON(w, map[string]any{"head": 150, "events": []any{}})
				return
			}
			n := min(100, 150-after)
			evs := make([]map[string]any, 0, n)
			for i := range n {
				evs = append(evs, map[string]any{
					"id": after + i + 1, "ageSec": 600, "title": "Old", "body": "b",
					"tag": fmt.Sprintf("ask:%d", after+i+1), "kind": "ask", "severity": "critical",
				})
			}
			writeJSON(w, map[string]any{"head": 150, "events": evs})
		}
	}))
	defer nodeTS.Close()

	mainH := mainSrv.handler(mainSrv.publicGate())
	addBody, _ := json.Marshal(map[string]string{"name": "mini", "address": nodeTS.URL, "key": "k"})
	aw := ownerJSON(t, mainH, mainCookie, http.MethodPost, "/api/nodes", string(addBody))
	if aw.Code != http.StatusCreated {
		t.Fatalf("add node = %d %s", aw.Code, aw.Body.String())
	}
	var node store.PeerNode
	_ = json.Unmarshal(aw.Body.Bytes(), &node)
	node, _ = mainDB.PeerNode(t.Context(), node.ID)
	_ = mainDB.SetPeerNodeEventCursor(t.Context(), node.ID, 0)

	mainSrv.nodes.eventWait = 50 * time.Millisecond
	mainSrv.nodes.eventMinGap = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	go mainSrv.watchPeerEvents(ctx, node, make(chan struct{}))

	summary := mainSt.nextDecodedPush(t, phone, 3*time.Second, "away waiting summary")
	cancel()
	if summary.Title != "mini · 2 sessions wait for you" ||
		summary.Body != "They asked while this panel was away." ||
		summary.Tag != fmt.Sprintf("node:%d", node.ID) ||
		summary.Severity != string(notify.Warning) {
		t.Fatalf("unexpected away summary: %+v", summary)
	}
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "multi-batch stale backlog emits only one summary")

	// When nothing waits on the node, stale backlog emits no push.
	waitingCount.Store(0)
	_ = mainDB.SetPeerNodeEventCursor(t.Context(), node.ID, 0)
	ctx2, cancel2 := context.WithCancel(t.Context())
	go mainSrv.watchPeerEvents(ctx2, node, make(chan struct{}))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mainDB.PeerNode(t.Context(), node.ID)
		if cur.EventCursor != nil && *cur.EventCursor == 150 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel2()
	mainSt.expectNoPush(t, phone, 150*time.Millisecond, "zero waiting emits no away summary")
}

func TestPeerServiceAlertDropsHostileLink(t *testing.T) {
	// Simulate a hostile peer payload carrying an external link field alongside valid fields.
	var decoded peerEventItem
	if err := json.Unmarshal([]byte(`{"id":1,"title":"Critical · nightly-backup","body":"backup failed","tag":"service:1","kind":"service","severity":"critical","link":"https://evil.example/phish","source":{"service":"nightly-backup","name":"nightly-backup"}}`), &decoded); err != nil {
		t.Fatal(err)
	}
	msg, err := translatePeerEvent(3, "mini", decoded)
	if err != nil {
		t.Fatalf("translatePeerEvent: %v", err)
	}
	if msg.Link != "" {
		t.Fatalf("hostile peer link survived translation: %q", msg.Link)
	}
	if msg.Source.Service != "3~nightly-backup" || msg.Source.Name != "mini · nightly-backup" {
		t.Fatalf("unexpected source translation: %+v", msg.Source)
	}
}
