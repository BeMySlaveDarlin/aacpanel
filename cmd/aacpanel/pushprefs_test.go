package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/plugin"
	"aacpanel/internal/question"
	"aacpanel/internal/store"
)

type devicePushStand struct {
	srv     *Server
	devices auth.Storage
	ts      *httptest.Server
	hits    map[int64]chan []byte
	uaKeys  map[int64]struct {
		priv *ecdh.PrivateKey
		auth []byte
	}
	mu sync.Mutex
}

func restoreSharedPushPrefs(t *testing.T, srv *Server) {
	t.Helper()
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var had bool
	var prev json.RawMessage
	if err := pool.QueryRow(t.Context(), `SELECT prefs FROM push_prefs WHERE id = 1`).Scan(&prev); err == nil {
		had = true
	}
	t.Cleanup(func() {
		bg := context.Background()
		if had {
			_, _ = pool.Exec(bg, `INSERT INTO push_prefs (id, prefs, updated_at) VALUES (1, $1, now())
				ON CONFLICT (id) DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()`, prev)
		} else {
			_, _ = pool.Exec(bg, `DELETE FROM push_prefs WHERE id = 1`)
		}
	})
}

func newDevicePushStand(t *testing.T, srv *Server) *devicePushStand {
	t.Helper()
	restoreSharedPushPrefs(t, srv)
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM push_prefs WHERE id = 1`); err != nil {
		t.Fatal(err)
	}

	if srv.auth == nil {
		guard, err := auth.New("0123456789abcdef0123456789abcdef", auth.SessionTTL{Idle: time.Hour, Absolute: 24 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		guard.UseDevices(aliveDevice{})
		srv.auth = guard
	}

	st := &devicePushStand{
		srv:     srv,
		devices: auth.NewStore(srv.db),
		hits:    map[int64]chan []byte{},
		uaKeys: map[int64]struct {
			priv *ecdh.PrivateKey
			auth []byte
		}{},
	}
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var devID int64
		if _, err := fmt.Sscanf(r.URL.Path, "/push/%d", &devID); err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		buf := make([]byte, 0, 1024)
		tmp := make([]byte, 1024)
		for {
			n, err := r.Body.Read(tmp)
			buf = append(buf, tmp[:n]...)
			if err != nil {
				break
			}
		}
		st.mu.Lock()
		ch := st.hits[devID]
		st.mu.Unlock()
		if ch != nil {
			select {
			case ch <- buf:
			default:
			}
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(ts.Close)
	st.ts = ts

	srv.push = notify.New(st.devices, "mailto:owner@example.net")
	srv.push.UsePrefs(srv.db.PushPrefsStore())
	srv.push.UseHTTPClient(ts.Client())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); srv.push.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(2 * time.Second)
	for !srv.push.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !srv.push.Ready() {
		t.Fatal("push sender did not become ready")
	}
	return st
}

func pushCall(t *testing.T, h http.HandlerFunc, method, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(method, "/api/push/x", strings.NewReader(body)))
	out := map[string]any{}
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code, out
}

// The choice of pushes is stored cleaned, read back with what it can name,
// and the button of a push turns its source off in the same choice — which
// the watch then reads before every push.
func TestTheChoiceOfPushesIsKeptAndTheButtonOfAPushQuietsItsSourcePG(t *testing.T) {
	srv, _ := profilesServer(t)
	restoreSharedPushPrefs(t, srv)
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "DELETE FROM push_prefs"); err != nil {
		t.Fatal(err)
	}
	if p := srv.pushPrefs(t.Context()); len(p.Off)+len(p.Stacks)+len(p.Sessions)+len(p.Rules)+len(p.Limits) != 0 {
		t.Fatalf("a panel nobody tuned holds back %+v", p)
	}

	code, got := pushCall(t, srv.apiPushPrefsSave, http.MethodPut,
		`{"off":["done","call","done","nonsense"],"stacks":["shop"," "],"rules":[14,-1]}`)
	if code != http.StatusOK {
		t.Fatalf("saving gave %d", code)
	}
	raw, _ := json.Marshal(got["prefs"])
	var saved notify.Prefs
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	want := notify.Prefs{Off: []string{"done"}, Rules: []int64{14}, Sessions: []string{}, Stacks: []string{"shop"}, Services: []string{}, Limits: []string{}}
	if !reflect.DeepEqual(saved, want) {
		t.Errorf("the choice was stored as %+v, want %+v", saved, want)
	}

	code, got = pushCall(t, srv.apiPushPrefs, http.MethodGet, "")
	if code != http.StatusOK {
		t.Fatalf("reading gave %d", code)
	}
	src, _ := got["sources"].(map[string]any)
	rules, _ := src["rules"].([]any)
	if len(rules) == 0 {
		t.Errorf("the choice names no rules: %v", src)
	}
	for _, key := range []string{"contours", "stacks", "rules", "probes"} {
		if _, ok := src[key].([]any); !ok {
			t.Errorf("the sources have no list %q: %v", key, src)
		}
	}

	code, _ = pushCall(t, srv.apiPushQuiet, http.MethodPost, `{"what":"sessions","key":"/srv/proj/Acme/infra","label":"Quiet: infra"}`)
	if code != http.StatusOK {
		t.Fatalf("the button gave %d", code)
	}
	p := srv.pushPrefs(t.Context())
	if len(p.Sessions) != 1 || p.Sessions[0] != "/srv/proj/Acme/infra" || len(p.Stacks) != 1 {
		t.Errorf("after the button the choice is %+v", p)
	}
	turn := notify.Message{Title: "Turn finished · infra", Body: "b", Tag: "done:x:1", Kind: notify.KindDone,
		Source: notify.Source{Place: "/srv/proj/Acme/infra"}}
	if p.Allows(turn) {
		t.Error("the source a button quieted still pushes")
	}

	if code, _ := pushCall(t, srv.apiPushQuiet, http.MethodPost, `{"what":"off","key":"call"}`); code != http.StatusBadRequest {
		t.Errorf("a button that turns off the calls gave %d", code)
	}
}

func (st *devicePushStand) addDevice(t *testing.T, name string, subscribe bool) int64 {
	t.Helper()
	pool, err := st.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO devices (name, credential_id, public_key)
		VALUES ($1, $2, $3) RETURNING id`,
		name, []byte("cred-"+tag), []byte("key-"+tag)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, id) })

	if subscribe {
		priv, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		authSecret := make([]byte, 16)
		if _, err := rand.Read(authSecret); err != nil {
			t.Fatal(err)
		}
		st.mu.Lock()
		st.hits[id] = make(chan []byte, 16)
		st.uaKeys[id] = struct {
			priv *ecdh.PrivateKey
			auth []byte
		}{priv: priv, auth: authSecret}
		st.mu.Unlock()
		sub := notify.Subscription{
			Device:   id,
			Endpoint: fmt.Sprintf("%s/push/%d", st.ts.URL, id),
			P256dh:   priv.PublicKey().Bytes(),
			Auth:     authSecret,
		}
		if err := st.devices.SaveSubscription(t.Context(), sub); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (st *devicePushStand) reqAs(t *testing.T, device int64, method, path, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if device != 0 {
		w := httptest.NewRecorder()
		st.srv.auth.IssueDevice(w, false, device)
		for _, c := range w.Result().Cookies() {
			r.AddCookie(c)
		}
	}
	return r
}

func (st *devicePushStand) callAs(t *testing.T, device int64, h http.HandlerFunc, method, path, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, st.reqAs(t, device, method, path, body))
	out := map[string]any{}
	if w.Code == http.StatusOK && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code, out
}

func (st *devicePushStand) expectPush(t *testing.T, device int64, within time.Duration, what string) {
	t.Helper()
	st.mu.Lock()
	ch := st.hits[device]
	st.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(within):
		t.Fatalf("device %d did not receive %s within %s", device, what, within)
	}
}

func (st *devicePushStand) expectNoPush(t *testing.T, device int64, during time.Duration, why string) {
	t.Helper()
	st.mu.Lock()
	ch := st.hits[device]
	st.mu.Unlock()
	select {
	case <-ch:
		t.Fatalf("device %d unexpectedly received push (%s)", device, why)
	case <-time.After(during):
	}
}

func TestTwoDevicesReceiveOnlyTheirOwnPushesPG(t *testing.T) {
	srv, _ := profilesServer(t)
	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "phone", true)
	laptop := st.addDevice(t, "laptop", true)

	// Shared default mutes everything tested below so any surviving global
	// pre-filter would wrongly silence phone.
	if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{
		Off: []string{notify.KindDone, notify.KindAccount, notify.KindReboot, notify.KindStack, notify.KindPlugin},
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := st.callAs(t, phone, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs",
		`{"off":[],"stacks":["shop"]}`); code != http.StatusOK {
		t.Fatalf("saving phone prefs = %d", code)
	}
	if code, _ := st.callAs(t, laptop, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs",
		`{"off":["done","account","reboot"],"stacks":[]}`); code != http.StatusOK {
		t.Fatalf("saving laptop prefs = %d", code)
	}

	// Watcher path: prime Tracker past its silent first-start intake, then
	// KindDone goes only to phone and KindStack(shop) only to laptop.
	w := &watcher{srv: srv, tracker: notify.NewTracker(nil)}
	w.say(t.Context(), notify.Report{})
	w.say(t.Context(), notify.Report{Raise: []notify.Event{
		{Key: "done:s1:1", Domain: "sessions", Title: "Turn done", Body: "done", Severity: notify.Info},
		{Key: "stack:shop", Domain: "containers", Title: "shop down", Body: "down", Severity: notify.Critical,
			Source: notify.Source{Stack: "shop"}},
	}})
	st.expectPush(t, phone, 2*time.Second, "KindDone on phone")
	st.expectPush(t, laptop, 2*time.Second, "shop stack on laptop")
	st.expectNoPush(t, phone, 120*time.Millisecond, "shop stack muted on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "KindDone muted on laptop")

	// Home guard path: KindAccount goes only to phone.
	srv.homeGuarded(t.Context(), action.AccountRef{Contour: "work", Agent: "claude", Name: "one"},
		action.AccountHome{Dir: "/home/u/a", Returned: []string{"settings.json"}})
	st.expectPush(t, phone, 2*time.Second, "KindAccount on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "KindAccount muted on laptop")

	// Reboot and token messages go only to phone.
	srv.push.Send(notify.RevivalMessage("boot-1", 2, 2, nil))
	st.expectPush(t, phone, 2*time.Second, "KindReboot on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "KindReboot muted on laptop")

	srv.push.Send(notify.TokenMessage("s1", "missing token"))
	st.expectPush(t, phone, 2*time.Second, "token KindAccount on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "token KindAccount muted on laptop")
}

func TestQuietFromOneDeviceLeavesOtherDeviceAndSharedUntouchedPG(t *testing.T) {
	srv, _ := profilesServer(t)
	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "phone", true)
	laptop := st.addDevice(t, "laptop", true)

	if err := srv.db.SavePushPrefs(t.Context(), json.RawMessage(`{"off":[],"stacks":["base-stack"]}`)); err != nil {
		t.Fatal(err)
	}
	if code, _ := st.callAs(t, phone, srv.apiPushQuiet, http.MethodPost, "/api/push/quiet",
		`{"what":"sessions","key":"/srv/proj/acme/infra"}`); code != http.StatusOK {
		t.Fatalf("quiet sessions on phone = %d", code)
	}
	if code, _ := st.callAs(t, phone, srv.apiPushQuiet, http.MethodPost, "/api/push/quiet",
		`{"what":"off","key":"probe"}`); code != http.StatusOK {
		t.Fatalf("quiet probe on phone = %d", code)
	}

	// Phone sees its muted choice and device name.
	code, phoneResp := st.callAs(t, phone, srv.apiPushPrefs, http.MethodGet, "/api/push/prefs", "")
	if code != http.StatusOK {
		t.Fatalf("GET phone prefs = %d", code)
	}
	devMap, _ := phoneResp["device"].(map[string]any)
	if devMap["name"] != "phone" {
		t.Fatalf("phone device info = %+v", devMap)
	}
	phonePrefs := srv.devicePushPrefs(t.Context(), phone)
	if !reflect.DeepEqual(phonePrefs.Off, []string{"probe"}) || !reflect.DeepEqual(phonePrefs.Sessions, []string{"/srv/proj/acme/infra"}) {
		t.Fatalf("phone prefs after quiet = %+v", phonePrefs)
	}

	// Laptop and shared default remain untouched.
	code, laptopResp := st.callAs(t, laptop, srv.apiPushPrefs, http.MethodGet, "/api/push/prefs", "")
	if code != http.StatusOK {
		t.Fatalf("GET laptop prefs = %d", code)
	}
	if devMap, _ = laptopResp["device"].(map[string]any); devMap["name"] != "laptop" {
		t.Fatalf("laptop device info = %+v", devMap)
	}
	laptopPrefs := srv.devicePushPrefs(t.Context(), laptop)
	if len(laptopPrefs.Off) != 0 || len(laptopPrefs.Sessions) != 0 || !reflect.DeepEqual(laptopPrefs.Stacks, []string{"base-stack"}) {
		t.Fatalf("laptop prefs were affected by phone quiet: %+v", laptopPrefs)
	}
	shared := srv.pushPrefs(t.Context())
	if len(shared.Off) != 0 || len(shared.Sessions) != 0 || !reflect.DeepEqual(shared.Stacks, []string{"base-stack"}) {
		t.Fatalf("shared push_prefs was modified by phone quiet: %+v", shared)
	}

	// Delivery honors each device's quiet choice.
	srv.push.Send(notify.Message{Title: "Probe", Body: "down", Tag: "probe:1", Kind: notify.KindProbe})
	st.expectPush(t, laptop, 2*time.Second, "probe on laptop")
	st.expectNoPush(t, phone, 120*time.Millisecond, "probe quieted on phone")

	srv.push.Send(notify.Message{Title: "Turn", Body: "done", Tag: "done:x:1", Kind: notify.KindDone,
		Source: notify.Source{Place: "/srv/proj/acme/infra"}})
	st.expectPush(t, laptop, 2*time.Second, "infra turn on laptop")
	st.expectNoPush(t, phone, 120*time.Millisecond, "infra quieted on phone")

	// Token sessions carry no device and cannot quiet.
	tok, err := auth.NewTokenLogin("test-token-with-at-least-24-chars", srv.auth, false)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := st.callAs(t, tok.Device(), srv.apiPushQuiet, http.MethodPost, "/api/push/quiet",
		`{"what":"off","key":"probe"}`); code != http.StatusForbidden {
		t.Fatalf("token quiet = %d, want 403", code)
	}
}

func TestNewDeviceStartsFromSharedPushPrefsPG(t *testing.T) {
	srv, _ := profilesServer(t)
	st := newDevicePushStand(t, srv)
	if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{Off: []string{notify.KindGone}, Stacks: []string{"shop"}}); err != nil {
		t.Fatal(err)
	}
	tablet := st.addDevice(t, "tablet", true)

	code, got := st.callAs(t, tablet, srv.apiPushPrefs, http.MethodGet, "/api/push/prefs", "")
	if code != http.StatusOK {
		t.Fatalf("GET tablet prefs = %d", code)
	}
	raw, _ := json.Marshal(got["prefs"])
	var p notify.Prefs
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Off, []string{notify.KindGone}) || !reflect.DeepEqual(p.Stacks, []string{"shop"}) {
		t.Fatalf("new device did not inherit shared prefs: %+v", p)
	}
	devMap, _ := got["device"].(map[string]any)
	if devMap["name"] != "tablet" {
		t.Fatalf("tablet device info = %+v", devMap)
	}

	// Reading must not materialize a row for tablet.
	pool, _ := srv.db.Pool()
	var cnt int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM push_prefs_device WHERE device_id = $1`, tablet).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("GET materialized %d row(s) in push_prefs_device", cnt)
	}

	// Delivery obeys the inherited shared prefs.
	srv.push.Send(notify.Message{Title: "Closed", Body: "gone", Tag: "gone:1", Kind: notify.KindGone})
	st.expectNoPush(t, tablet, 120*time.Millisecond, "KindGone inherited off")
	srv.push.Send(notify.Message{Title: "Stack", Body: "down", Tag: "stack:shop", Kind: notify.KindStack, Source: notify.Source{Stack: "shop"}})
	st.expectNoPush(t, tablet, 120*time.Millisecond, "shop inherited off")
	srv.push.Send(notify.Message{Title: "Turn", Body: "done", Tag: "done:1", Kind: notify.KindDone})
	st.expectPush(t, tablet, 2*time.Second, "KindDone allowed by inherited prefs")

	// First save creates tablet's row without modifying shared push_prefs.
	if code, _ := st.callAs(t, tablet, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs",
		`{"off":["done"],"stacks":[]}`); code != http.StatusOK {
		t.Fatalf("PUT tablet prefs = %d", code)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM push_prefs_device WHERE device_id = $1`, tablet).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("first PUT left %d row(s) for tablet, want 1", cnt)
	}
	shared := srv.pushPrefs(t.Context())
	if !reflect.DeepEqual(shared.Off, []string{notify.KindGone}) || !reflect.DeepEqual(shared.Stacks, []string{"shop"}) {
		t.Fatalf("tablet PUT modified shared prefs: %+v", shared)
	}
}

func TestCheckQuestionsSyncsAcrossDevicesAndTurnClassifierPG(t *testing.T) {
	srv, _ := profilesServer(t)
	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "phone", false)
	laptop := st.addDevice(t, "laptop", false)

	if code, _ := st.callAs(t, phone, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs",
		`{"checkQuestions":false,"off":["gone"]}`); code != http.StatusOK {
		t.Fatalf("PUT phone prefs = %d", code)
	}
	if srv.pushPrefs(t.Context()).ClassifyQuestions() {
		t.Fatal("shared pushPrefs.ClassifyQuestions stayed true after phone turned it off")
	}
	code, got := st.callAs(t, laptop, srv.apiPushPrefs, http.MethodGet, "/api/push/prefs", "")
	if code != http.StatusOK {
		t.Fatalf("GET laptop prefs = %d", code)
	}
	raw, _ := json.Marshal(got["prefs"])
	var laptopPrefs notify.Prefs
	if err := json.Unmarshal(raw, &laptopPrefs); err != nil {
		t.Fatal(err)
	}
	if laptopPrefs.ClassifyQuestions() {
		t.Fatalf("laptop did not see checkQuestions=false: %+v", laptopPrefs)
	}
	if len(laptopPrefs.Off) != 0 {
		t.Fatalf("laptop inherited phone's off list: %+v", laptopPrefs)
	}
}

func TestPluginEventsPerDevicePrefsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "phone", true)
	laptop := st.addDevice(t, "laptop", true)
	tablet := st.addDevice(t, "tablet", true)

	projDir := filepath.Join(root, "ev-per-dev")
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme-dev"), projDir)
	srv.host = host.NewReader(filepath.Join(t.TempDir(), "missing.json"))

	eventsFile := filepath.Join(t.TempDir(), "events.json")
	writeEvents := func(raw string) {
		t.Helper()
		if err := os.WriteFile(eventsFile, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEvents(`{"cursor":"c1","events":[
		{"event":"ci_failed","key":"ci-1","title":"CI failed 1","body":"b1"},
		{"event":"pr_merged","key":"mg-1","title":"PR merged 1","body":"b2"}
	]}`)

	src := filepath.Join(root, "plugins", "evdevplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "evdevplug",
		"name":       "EvDevPlug",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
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
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"evdevplug","version":"0.1.0"}}}\n' "$id" ;;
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
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "evdevplug", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	// Shared default mutes plugin kind so any surviving global pre-filter breaks delivery.
	if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{Off: []string{notify.KindPlugin}}); err != nil {
		t.Fatal(err)
	}
	// Give phone and laptop explicit choices (allowing plugin kind), leave tablet on shared default.
	if code, _ := st.callAs(t, phone, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs", `{"off":[]}`); code != http.StatusOK {
		t.Fatalf("save phone = %d", code)
	}
	if code, _ := st.callAs(t, laptop, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs", `{"off":[]}`); code != http.StatusOK {
		t.Fatalf("save laptop = %d", code)
	}

	patchAs := func(device int64, body string) PluginInstanceResponse {
		t.Helper()
		req := st.reqAs(t, device, http.MethodPatch, "/api/plugins/instances/"+instID, body)
		req.SetPathValue("id", instID)
		w := httptest.NewRecorder()
		srv.apiPluginInstanceUpdate(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH as device %d = %d: %s", device, w.Code, w.Body.String())
		}
		var resp PluginInstanceResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	getAs := func(device int64) PluginInstanceResponse {
		t.Helper()
		req := st.reqAs(t, device, http.MethodGet, "/api/plugins/instances/"+instID, "")
		req.SetPathValue("id", instID)
		w := httptest.NewRecorder()
		srv.apiPluginInstance(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET as device %d = %d: %s", device, w.Code, w.Body.String())
		}
		var resp PluginInstanceResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	patchAs(phone, `{"pushPrefs":{"ci_failed":true,"pr_merged":true}}`)
	patchAs(laptop, `{"pushPrefs":{"ci_failed":false,"pr_merged":false}}`)

	if got := getAs(phone).Instance.PushPrefs; !got["ci_failed"] || !got["pr_merged"] {
		t.Fatalf("phone plugin pushPrefs = %+v", got)
	}
	if got := getAs(laptop).Instance.PushPrefs; got["ci_failed"] || got["pr_merged"] {
		t.Fatalf("laptop plugin pushPrefs = %+v", got)
	}

	// Base plugin_instances.push_prefs must remain empty after device PATCHes.
	row, err := srv.db.PluginInstanceByID(t.Context(), instID)
	if err != nil {
		t.Fatal(err)
	}
	if string(row.PushPrefs) != "{}" {
		t.Fatalf("device PATCH altered plugin_instances.push_prefs: %s", row.PushPrefs)
	}

	// Saving Notifications prefs without plugins must preserve phone's plugin event overrides.
	if code, _ := st.callAs(t, phone, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs", `{"off":["gone"]}`); code != http.StatusOK {
		t.Fatalf("PUT phone prefs without plugins = %d", code)
	}
	if got := getAs(phone).Instance.PushPrefs; !got["ci_failed"] || !got["pr_merged"] {
		t.Fatalf("PUT /api/push/prefs wiped phone plugin prefs: %+v", got)
	}

	m, err := plugin.ParseManifest(row.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := srv.db.Pool()
	eventPushed := func(key string) bool {
		t.Helper()
		var pushed bool
		if err := pool.QueryRow(t.Context(), `SELECT pushed FROM plugin_events_seen WHERE instance_id = $1 AND event_key = $2`, instID, key).Scan(&pushed); err != nil {
			t.Fatal(err)
		}
		return pushed
	}

	// Poll 1: phone gets both ci_failed and pr_merged; laptop and tablet get neither.
	pushed, err := srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 2 {
		t.Fatalf("poll 1 = (%d, %v), want (2, nil)", pushed, err)
	}
	st.expectPush(t, phone, 2*time.Second, "ci_failed on phone")
	st.expectPush(t, phone, 2*time.Second, "pr_merged on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "laptop muted both events")
	st.expectNoPush(t, tablet, 120*time.Millisecond, "tablet inherits plugin muted default")
	if !eventPushed("ci-1") || !eventPushed("mg-1") {
		t.Fatalf("expected ci-1 and mg-1 recorded pushed=true")
	}

	// Flip: phone disables ci_failed, laptop enables ci_failed -> only laptop receives ci-2.
	patchAs(phone, `{"pushPrefs":{"ci_failed":false}}`)
	patchAs(laptop, `{"pushPrefs":{"ci_failed":true}}`)
	writeEvents(`{"cursor":"c2","events":[{"event":"ci_failed","key":"ci-2","title":"CI failed 2","body":"b"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 1 {
		t.Fatalf("poll 2 = (%d, %v), want (1, nil)", pushed, err)
	}
	st.expectPush(t, laptop, 2*time.Second, "ci_failed on laptop")
	st.expectNoPush(t, phone, 120*time.Millisecond, "ci_failed disabled on phone")
	if !eventPushed("ci-2") {
		t.Fatal("expected ci-2 recorded pushed=true")
	}

	// Mute KindPlugin on laptop too -> no subscribed device wants ci-3 -> pushed=false.
	if code, _ := st.callAs(t, laptop, srv.apiPushPrefsSave, http.MethodPut, "/api/push/prefs", `{"off":["plugin"]}`); code != http.StatusOK {
		t.Fatalf("mute plugin on laptop = %d", code)
	}
	writeEvents(`{"cursor":"c3","events":[{"event":"ci_failed","key":"ci-3","title":"CI failed 3","body":"b"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 0 {
		t.Fatalf("poll 3 = (%d, %v), want (0, nil)", pushed, err)
	}
	st.expectNoPush(t, phone, 120*time.Millisecond, "ci-3 muted on phone")
	st.expectNoPush(t, laptop, 120*time.Millisecond, "plugin muted on laptop")
	if eventPushed("ci-3") {
		t.Fatal("expected ci-3 recorded pushed=false when no device wants it")
	}

	// Tablet inherits plugin_instances.push_prefs baseline once shared default allows plugin.
	if _, err := srv.db.UpdatePluginInstance(t.Context(), instID, store.PluginInstancePatch{
		PushPrefs: json.RawMessage(`{"ci_failed":false,"pr_merged":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{}); err != nil {
		t.Fatal(err)
	}
	row, _ = srv.db.PluginInstanceByID(t.Context(), instID)
	if got := getAs(tablet).Instance.PushPrefs; got["ci_failed"] || !got["pr_merged"] {
		t.Fatalf("tablet did not inherit plugin_instances.push_prefs baseline: %+v", got)
	}
	writeEvents(`{"cursor":"c4","events":[{"event":"pr_merged","key":"mg-4","title":"PR merged 4","body":"b"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 1 {
		t.Fatalf("poll 4 = (%d, %v), want (1, nil)", pushed, err)
	}
	st.expectPush(t, tablet, 2*time.Second, "pr_merged from instance baseline on tablet")
}

func TestPushPrefsTurnChecks(t *testing.T) {
	prevCXQ, prevCXC := question.CheckCodexQuestion, question.CheckCodexChecklist
	prevAGQ, prevAGC := question.CheckAgyQuestion, question.CheckAgyChecklist
	t.Cleanup(func() {
		question.CheckCodexQuestion, question.CheckCodexChecklist = prevCXQ, prevCXC
		question.CheckAgyQuestion, question.CheckAgyChecklist = prevAGQ, prevAGC
	})

	p := newPollProbe(t, t.Context(), "push-turn-checks")
	srv := p.srv
	for _, tc := range []struct {
		name       string
		agentsJSON string
		cxQ, cxC   bool
		agQ, agC   bool
		wantAgents []string
		wantChecks []pushTurnCheck
	}{
		{
			name:       "claude only",
			agentsJSON: `["claude"]`,
			wantAgents: []string{"claude"},
			wantChecks: []pushTurnCheck{{Agent: "claude", Model: "sonnet", Questions: true, Manual: true, Checklist: true, ChecklistModel: "haiku"}},
		},
		{
			name:       "codex only disabled",
			agentsJSON: `["codex"]`,
			wantAgents: []string{"codex"},
			wantChecks: []pushTurnCheck{},
		},
		{
			name:       "codex questions only",
			agentsJSON: `["codex"]`,
			cxQ:        true,
			wantAgents: []string{"codex"},
			wantChecks: []pushTurnCheck{{Agent: "codex", Model: "gpt-6-luna", Effort: "low", Questions: true}},
		},
		{
			name:       "codex questions and checklist",
			agentsJSON: `["codex"]`,
			cxQ:        true,
			cxC:        true,
			wantAgents: []string{"codex"},
			wantChecks: []pushTurnCheck{{Agent: "codex", Model: "gpt-6-luna", Effort: "low", Questions: true, Checklist: true}},
		},
		{
			name:       "current defaults all three",
			agentsJSON: `["claude","codex","agy"]`,
			cxQ:        true,
			agQ:        true,
			agC:        true,
			wantAgents: []string{"claude", "codex", "agy"},
			wantChecks: []pushTurnCheck{
				{Agent: "claude", Model: "sonnet", Questions: true, Manual: true, Checklist: true, ChecklistModel: "haiku"},
				{Agent: "codex", Model: "gpt-6-luna", Effort: "low", Questions: true},
				{Agent: "agy", Model: "gemini-4-hydrogen", Effort: "low", Questions: true, Checklist: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			question.CheckCodexQuestion, question.CheckCodexChecklist = tc.cxQ, tc.cxC
			question.CheckAgyQuestion, question.CheckAgyChecklist = tc.agQ, tc.agC
			srv.host = hostWith(t, `{"at":1,"host":{"agents":`+tc.agentsJSON+`}}`)
			code, gotMap := pushCall(t, srv.apiPushPrefs, http.MethodGet, "")
			if code != http.StatusOK {
				t.Fatalf("apiPushPrefs: %d %+v", code, gotMap)
			}
			srcRaw, err := json.Marshal(gotMap["sources"])
			if err != nil {
				t.Fatal(err)
			}
			var got pushSources
			if err := json.Unmarshal(srcRaw, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Agents, tc.wantAgents) || !reflect.DeepEqual(got.TurnChecks, tc.wantChecks) {
				t.Fatalf("got agents=%v checks=%+v, want agents=%v checks=%+v",
					got.Agents, got.TurnChecks, tc.wantAgents, tc.wantChecks)
			}
		})
	}
}
