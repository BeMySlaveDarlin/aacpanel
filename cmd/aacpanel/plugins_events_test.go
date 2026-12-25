package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/plugin"
)

func TestPluginEventPollingDedupPrefsAndRelationsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	projDir := filepath.Join(root, "ev-proj")
	acme, proj := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), projDir)

	snapPath := filepath.Join(t.TempDir(), "state.json")
	snap := fmt.Sprintf(`{"at":%d,"sessions":[{"session":"feat-sess","sessionId":"22222222-2222-4222-8222-222222222222","cwd":%q,"branch":"feat/ci","profile":"acme","agent":"claude"}]}`, time.Now().Unix(), projDir)
	if err := os.WriteFile(snapPath, []byte(snap), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.host = host.NewReader(snapPath)

	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	// Seed a registry task matching externalKey LMS-42 in this contour.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO project_tasks (project_id, number, title, status, priority, external, external_refs, body, markdown, source, source_json, imported_at)
		VALUES ($1, 42, 'Fix CI', 'open', 'HIGH', '"LMS-42"'::jsonb, ARRAY['LMS-42'], 'null'::jsonb, '', 'test', '{}'::jsonb, now())`,
		proj.ID); err != nil {
		t.Fatal(err)
	}

	// Build a plugin that emits events from a file so each poll step can vary its reply.
	eventsFile := filepath.Join(t.TempDir(), "events.json")
	callsFile := filepath.Join(t.TempDir(), "calls.log")
	writeEvents := func(raw string) {
		t.Helper()
		if err := os.WriteFile(eventsFile, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEvents(`{"cursor":"c1","events":[
		{"event":"ci_failed","key":"ci-1","title":"CI failed on PR 1","body":"Check logs","view":"pr","viewArgs":{"number":1},"relations":{"branch":"feat/ci","externalKey":"LMS-42"}},
		{"event":"pr_merged","key":"mg-1","title":"PR 1 merged","body":"Merged"}
	]}`)

	src := filepath.Join(root, "plugins", "evplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "evplug",
		"name":       "EvPlug",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"views": []map[string]any{
			{"id": "pr", "title": "PR", "kind": "card", "tool": "view_pr"},
		},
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
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"evplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"tools":[{"name":"view_pr","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"poll_events","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"poll_events"'*)
      echo call >> %q
      ev=$(cat %q | tr '\n' ' ')
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":%%s}}\n' "$id" "$ev" ;;
  esac
done
`, callsFile, eventsFile)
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
		PluginID: "evplug", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "plugin-events-phone", true)

	row, err := srv.db.PluginInstanceByID(t.Context(), instID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugin.ParseManifest(row.Manifest)
	if err != nil {
		t.Fatal(err)
	}

	// 1. First poll pushes ci_failed once and skips pr_merged (push: false).
	pushed, err := srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil {
		t.Fatalf("first poll failed: %v", err)
	}
	if pushed != 1 {
		t.Fatalf("first poll pushed = %d, want 1", pushed)
	}
	st.expectPush(t, phone, time.Second, "plugin ci_failed push")

	// Verify deep-link URL, relations and watch keys in built message.
	msg := srv.buildPluginEventMessage(t.Context(), row, m, quietKey(acme), pluginEventItem{
		Event:     "ci_failed",
		Key:       "ci-1",
		Title:     "CI failed on PR 1",
		Body:      "Check logs",
		View:      "pr",
		ViewArgs:  map[string]any{"number": 1},
		Relations: &notify.PluginRelations{Branch: "feat/ci", ExternalKey: "LMS-42"},
	})
	parsedURL, err := url.Parse(msg.Screen)
	if err != nil {
		t.Fatalf("parse push screen %q: %v", msg.Screen, err)
	}
	if parsedURL.Path != "/app" {
		t.Fatalf("push screen path = %q, want /app", parsedURL.Path)
	}
	q := parsedURL.Query()
	if q.Get("instance") != instID || q.Has("plugin") {
		t.Fatalf("unexpected instance/plugin query params in %q", msg.Screen)
	}
	if row.ContourName == "" || q.Get("contour") != row.ContourName {
		t.Fatalf("push screen contour = %q, want %q", q.Get("contour"), row.ContourName)
	}
	if q.Get("view") != "pr" {
		t.Fatalf("push screen view = %q, want pr", q.Get("view"))
	}
	var gotViewArgs map[string]any
	if err := json.Unmarshal([]byte(q.Get("viewArgs")), &gotViewArgs); err != nil {
		t.Fatalf("unmarshal viewArgs %q: %v", q.Get("viewArgs"), err)
	}
	if len(gotViewArgs) != 1 || gotViewArgs["number"] != float64(1) {
		t.Fatalf("push screen viewArgs = %#v, want number=1", gotViewArgs)
	}
	if msg.Plugin == nil || msg.Plugin.Session != "feat-sess" || msg.Plugin.TaskProject != proj.ID || msg.Plugin.TaskNumber != 42 {
		t.Fatalf("unexpected resolved plugin push metadata: %+v", msg.Plugin)
	}
	if len(msg.Watch) != 2 || msg.Watch[0] != "plugin:"+instID || msg.Watch[1] != "feat-sess" {
		t.Fatalf("unexpected watch keys: %v", msg.Watch)
	}

	// 2. Second poll with the same event keys pushes nothing (deduplicated in DB).
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 0 {
		t.Fatalf("duplicate poll = (%d, %v), want (0, nil)", pushed, err)
	}

	// 3. Disabling ci_failed in instance pushPrefs suppresses a new key.
	rec = doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"pushPrefs": map[string]bool{"ci_failed": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch pushPrefs = %d: %s", rec.Code, rec.Body.String())
	}
	row, err = srv.db.PluginInstanceByID(t.Context(), instID)
	if err != nil {
		t.Fatal(err)
	}
	writeEvents(`{"cursor":"c2","events":[{"event":"ci_failed","key":"ci-2","title":"CI failed again"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 0 {
		t.Fatalf("muted event poll = (%d, %v), want (0, nil)", pushed, err)
	}

	// 4. Re-enable ci_failed but mute plugin kind globally via notify.Prefs.
	rec = doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"pushPrefs": map[string]bool{"ci_failed": true},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-enable pushPrefs = %d: %s", rec.Code, rec.Body.String())
	}
	row, err = srv.db.PluginInstanceByID(t.Context(), instID)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.db.SavePushPrefs(t.Context(), []byte(`{"off":["plugin"]}`)); err != nil {
		t.Fatal(err)
	}
	savedPrefs := srv.pushPrefs(t.Context())
	if savedPrefs.Allows(msg) {
		t.Fatal("saved pushPrefs containing plugin must suppress plugin push")
	}
	writeEvents(`{"cursor":"c3","events":[{"event":"ci_failed","key":"ci-3","title":"CI failed while muted globally"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 0 {
		t.Fatalf("globally muted event poll = (%d, %v), want (0, nil)", pushed, err)
	}
	st.expectNoPush(t, phone, 80*time.Millisecond, "plugin kind muted in default prefs")

	// 5. pollDuePluginEvents enforces the 1-minute frequency ceiling.
	callsBefore, _ := os.ReadFile(callsFile)
	srv.pollDuePluginEvents(t.Context())
	callsAfter, _ := os.ReadFile(callsFile)
	if string(callsBefore) != string(callsAfter) {
		t.Fatalf("pollDuePluginEvents polled before 1-minute floor: before=%q after=%q", callsBefore, callsAfter)
	}

	// Confirm seen event rows live in Postgres.
	if cnt, err := srv.db.PluginEventsSeenCount(t.Context(), instID); err != nil || cnt != 4 {
		t.Fatalf("seen count = (%d, %v), want (4, nil)", cnt, err)
	}
	cur, _, ok, err := srv.db.PluginPollCursor(t.Context(), instID)
	if err != nil || !ok || cur != "c3" {
		t.Fatalf("poll cursor = (%q, %v, %v), want (c3, true, nil)", cur, ok, err)
	}
}

func TestPluginPushScreen(t *testing.T) {
	full := pluginPushScreen("github_evirma", "Evirma", "pr_detail", map[string]any{
		"repo":   "acme/shop",
		"number": 418,
	})
	u, err := url.Parse(full)
	if err != nil {
		t.Fatalf("parse full screen %q: %v", full, err)
	}
	if u.Path != "/app" {
		t.Fatalf("full path = %q, want /app", u.Path)
	}
	q := u.Query()
	if q.Get("instance") != "github_evirma" {
		t.Fatalf("instance = %q, want github_evirma (screen=%q)", q.Get("instance"), full)
	}
	if q.Has("plugin") {
		t.Fatalf("full screen must not carry legacy plugin param: %q", full)
	}
	if q.Get("contour") != "Evirma" {
		t.Fatalf("contour = %q, want Evirma", q.Get("contour"))
	}
	if q.Get("view") != "pr_detail" {
		t.Fatalf("view = %q, want pr_detail", q.Get("view"))
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(q.Get("viewArgs")), &args); err != nil {
		t.Fatalf("unmarshal viewArgs %q: %v", q.Get("viewArgs"), err)
	}
	if len(args) != 2 || args["repo"] != "acme/shop" || args["number"] != float64(418) {
		t.Fatalf("viewArgs = %#v, want repo=acme/shop number=418", args)
	}

	minimal := pluginPushScreen("github_evirma", "", "", nil)
	mu, err := url.Parse(minimal)
	if err != nil {
		t.Fatalf("parse minimal screen %q: %v", minimal, err)
	}
	if mu.Path != "/app" {
		t.Fatalf("minimal path = %q, want /app", mu.Path)
	}
	mq := mu.Query()
	if mq.Get("instance") != "github_evirma" {
		t.Fatalf("minimal instance = %q, want github_evirma (screen=%q)", mq.Get("instance"), minimal)
	}
	for _, forbidden := range []string{"plugin", "contour", "view", "viewArgs"} {
		if mq.Has(forbidden) {
			t.Fatalf("minimal screen unexpectedly has %s: %q", forbidden, minimal)
		}
	}
}

func TestPluginPollWriteFailKeepsCursorPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	projDir := filepath.Join(root, "evtx-proj")
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), projDir)

	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_e3_event ON plugin_events_seen; DROP FUNCTION IF EXISTS fail_e3_event();`)
	})

	eventsFile := filepath.Join(t.TempDir(), "events.json")
	writeEvents := func(raw string) {
		t.Helper()
		if err := os.WriteFile(eventsFile, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEvents(`{"cursor":"c1","events":[{"event":"ci_failed","key":"e1","title":"Event 1","body":"b1"}]}`)

	src := filepath.Join(root, "plugins", "evtx")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "evtx",
		"name":       "EvTx",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"events":     []map[string]any{{"id": "ci_failed", "title": "CI failed", "push": true}},
		"poll":       map[string]any{"everyMin": 1},
	}
	script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"evtx","version":"0.1.0"}}}\n' "$id" ;;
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
		PluginID: "evtx", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	st := newDevicePushStand(t, srv)
	phone := st.addDevice(t, "plugin-events-tx-phone", true)

	row, err := srv.db.PluginInstanceByID(t.Context(), instID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugin.ParseManifest(row.Manifest)
	if err != nil {
		t.Fatal(err)
	}

	pushed, err := srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 1 {
		t.Fatalf("initial poll = (%d, %v), want (1, nil)", pushed, err)
	}
	st.expectPush(t, phone, time.Second, "initial e1 push")
	pollAtBefore := srv.pluginRT().getPollAt(instID)

	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION fail_e3_event() RETURNS trigger AS $$
		BEGIN
			IF NEW.event_key = 'e3' THEN
				RAISE EXCEPTION 'simulated event write failure';
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER fail_e3_event BEFORE INSERT ON plugin_events_seen
		FOR EACH ROW EXECUTE FUNCTION fail_e3_event();
	`); err != nil {
		t.Fatal(err)
	}

	writeEvents(`{"cursor":"c2","events":[{"event":"ci_failed","key":"e2","title":"Event 2","body":"b2"},{"event":"ci_failed","key":"e3","title":"Event 3","body":"b3"}]}`)
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err == nil || pushed != 0 {
		t.Fatalf("failing poll = (%d, %v), want (0, error)", pushed, err)
	}
	if cur, _, ok, err := srv.db.PluginPollCursor(t.Context(), instID); err != nil || !ok || cur != "c1" {
		t.Fatalf("cursor after failed poll = (%q, %v, %v), want c1", cur, ok, err)
	}
	if cnt, err := srv.db.PluginEventsSeenCount(t.Context(), instID); err != nil || cnt != 1 {
		t.Fatalf("seen count after rollback = (%d, %v), want (1, nil)", cnt, err)
	}
	if gotAt := srv.pluginRT().getPollAt(instID); !gotAt.Equal(pollAtBefore) {
		t.Fatalf("in-memory pollAt advanced on failed commit: got %v, want %v", gotAt, pollAtBefore)
	}
	st.expectNoPush(t, phone, 80*time.Millisecond, "rolled-back batch must not send push")

	if _, err := pool.Exec(t.Context(), `DROP TRIGGER fail_e3_event ON plugin_events_seen; DROP FUNCTION fail_e3_event();`); err != nil {
		t.Fatal(err)
	}
	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 2 {
		t.Fatalf("retry poll = (%d, %v), want (2, nil)", pushed, err)
	}
	st.expectPush(t, phone, time.Second, "retried e2 push")
	st.expectPush(t, phone, time.Second, "retried e3 push")
	if cur, _, ok, err := srv.db.PluginPollCursor(t.Context(), instID); err != nil || !ok || cur != "c2" {
		t.Fatalf("cursor after retry = (%q, %v, %v), want c2", cur, ok, err)
	}
	if cnt, err := srv.db.PluginEventsSeenCount(t.Context(), instID); err != nil || cnt != 3 {
		t.Fatalf("seen count after retry = (%d, %v), want (3, nil)", cnt, err)
	}

	pushed, err = srv.pollPluginEventsInstance(t.Context(), row, m)
	if err != nil || pushed != 0 {
		t.Fatalf("replayed poll = (%d, %v), want (0, nil)", pushed, err)
	}
}
