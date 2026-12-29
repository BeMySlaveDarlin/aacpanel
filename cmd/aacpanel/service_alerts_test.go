package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

func buildExecBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aacpanel-exec")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "../aacpanel-exec")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build aacpanel-exec: %v\n%s", err, out)
	}
	return bin
}

func runExecAlert(bin, panelURL, stdin string, args ...string) (int, string, string) {
	cmd := exec.Command(bin, append([]string{"alert"}, args...)...)
	cmd.Env = append(cmd.Environ(), "AACP_PANEL_URL="+panelURL)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errs bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errs
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return code, strings.TrimSpace(out.String()), strings.TrimSpace(errs.String())
}

func cleanServiceAlerts(t *testing.T, db *store.Store) {
	t.Helper()
	pool, err := db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(context.Background(), `DELETE FROM service_alerts`)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM service_alerts`) })
}

func TestServiceAlertCLIEndToEndPG(t *testing.T) {
	db := newExtraTestDB(t)
	cleanServiceAlerts(t, db)
	srv, cookie := newPanelWithDB(t, db, "SVC-ALERT")
	st := attachTestPush(t, srv)
	phone := st.addDevice(t, "phone", true)

	localTS := httptest.NewServer(srv.handler(srv.localGate()))
	t.Cleanup(localTS.Close)
	pubTS := httptest.NewServer(srv.handler(srv.publicGate()))
	t.Cleanup(pubTS.Close)

	bin := buildExecBinary(t)

	// Help lists alert.
	helpCmd := exec.Command(bin, "--help")
	helpOut, _ := helpCmd.CombinedOutput()
	if !strings.Contains(string(helpOut), "alert") {
		t.Fatalf("--help does not mention alert: %s", helpOut)
	}

	// Exit 0 with stdin, control chars stripped, newline kept.
	code, stdout, stderr := runExecAlert(bin, localTS.URL, "line one\x00\x1b\nline two\r",
		"--source", "nightly-backup", "--level", "critical", "--link", "https://status.example/jobs/1", "-")
	if code != 0 || stderr != "" {
		t.Fatalf("valid alert gave exit=%d out=%q err=%q", code, stdout, stderr)
	}
	id, err := strconv.ParseInt(stdout, 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("stdout id = %q, err = %v", stdout, err)
	}

	got := st.nextDecodedPush(t, phone, 3*time.Second, "service alert push")
	if got.Title != "Critical · nightly-backup" || got.Body != "line one\nline two" ||
		got.Tag != fmt.Sprintf("service:%d", id) || got.Severity != string(notify.Critical) ||
		got.Link != "https://status.example/jobs/1" || got.URL != "" {
		t.Fatalf("unexpected service push: %+v", got)
	}
	if got.Quiet == nil || got.Quiet.What != "services" || got.Quiet.Key != "nightly-backup" || got.Quiet.Label != "Quiet: nightly-backup" {
		t.Fatalf("unexpected quiet button: %+v", got.Quiet)
	}

	// Exit 2 on invalid inputs, including >1000-rune body naming the limit.
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"bad source", "", []string{"--source", "bad source", "--level", "warning", "hi"}, "source"},
		{"bad level", "", []string{"--source", "nightly-backup", "--level", "info", "hi"}, "level"},
		{"empty body", " \x00 ", []string{"--source", "nightly-backup", "--level", "warning", "-"}, "empty"},
		{"too long body", strings.Repeat("a", 1001), []string{"--source", "nightly-backup", "--level", "warning", "-"}, "1000"},
		{"http link", "", []string{"--source", "nightly-backup", "--level", "warning", "--link", "http://status.example/1", "hi"}, "https://"},
		{"link userinfo", "", []string{"--source", "nightly-backup", "--level", "warning", "--link", "https://user:pass@status.example/1", "hi"}, "credentials"},
		{"link too long", "", []string{"--source", "nightly-backup", "--level", "warning", "--link", "https://status.example/" + strings.Repeat("x", 500), "hi"}, "500"},
		{"body 413", strings.Repeat("b", 20<<10), []string{"--source", "nightly-backup", "--level", "warning", "-"}, "too large"},
	} {
		c, _, e := runExecAlert(bin, localTS.URL, tc.stdin, tc.args...)
		if c != 2 || !strings.Contains(e, tc.want) || strings.Contains(e, "\n") {
			t.Errorf("%s: exit=%d err=%q, want exit=2 containing %q", tc.name, c, e, tc.want)
		}
	}

	// Public listener refuses POST /api/service-alerts even with an owner cookie.
	req, _ := http.NewRequest(http.MethodPost, pubTS.URL+"/api/service-alerts",
		strings.NewReader(`{"source":"nightly-backup","level":"critical","body":"public attempt"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public listener accepted /api/service-alerts with %d", resp.StatusCode)
	}
	st.expectNoPush(t, phone, 150*time.Millisecond, "public listener must not push")

	// Exit 1 when panel is unreachable.
	if c, _, e := runExecAlert(bin, "http://127.0.0.1:1", "", "--source", "nightly-backup", "--level", "warning", "hi"); c != 1 || e == "" {
		t.Fatalf("unreachable gave exit=%d err=%q, want 1", c, e)
	}

	// Exit 1 on 429 after 60 alerts from one source.
	for i := range 59 {
		if c, _, e := runExecAlert(bin, localTS.URL, "", "--source", "nightly-backup", "--level", "warning", fmt.Sprintf("msg %d", i)); c != 0 {
			t.Fatalf("alert %d gave exit=%d err=%q", i+2, c, e)
		}
	}
	if c, _, e := runExecAlert(bin, localTS.URL, "", "--source", "nightly-backup", "--level", "warning", "overflow"); c != 1 || !strings.Contains(e, "rate limit") {
		t.Fatalf("61st alert gave exit=%d err=%q, want exit=1 rate limit", c, e)
	}
}

func TestServiceAlertDBFailureSendsNoPush(t *testing.T) {
	st := &Server{hostName: "SVC-NO-DB"}
	st.push = notify.New(nil, "mailto:owner@example.net")
	called := false
	st.push.UseOutbox(func(notify.Message) { called = true })

	// No database configured -> 503 and no push.
	local := st.handler(st.localGate())
	w := httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/service-alerts",
		strings.NewReader(`{"source":"nightly-backup","level":"critical","body":"down"}`)))
	if w.Code != http.StatusServiceUnavailable || called {
		t.Fatalf("nil DB gave %d called=%v, want 503 and false", w.Code, called)
	}

	// Closed database -> 503 and no push.
	db := newExtraTestDB(t)
	srv, _ := newPanelWithDB(t, db, "SVC-CLOSED-DB")
	ps := attachTestPush(t, srv)
	phone := ps.addDevice(t, "phone", true)
	db.Close()

	w = httptest.NewRecorder()
	srv.handler(srv.localGate()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/service-alerts",
		strings.NewReader(`{"source":"nightly-backup","level":"critical","body":"down"}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed DB gave %d, want 503", w.Code)
	}
	ps.expectNoPush(t, phone, 150*time.Millisecond, "closed DB must not push")
}

func TestServiceAlertLongEmojiAndMuteAndAckPG(t *testing.T) {
	db := newExtraTestDB(t)
	cleanServiceAlerts(t, db)
	srv, _ := newPanelWithDB(t, db, "SVC-MUTE")
	ps := attachTestPush(t, srv)
	phone := ps.addDevice(t, "phone", true)
	local := srv.handler(srv.localGate())

	// 1000 four-byte emojis with a 500-byte https:// link.
	emojiBody := strings.Repeat("🔥", 1000)
	prefix := "https://status.example/reports/?"
	query := strings.Repeat("a=1&", (500-len(prefix))/4)
	longLink := prefix + query + strings.Repeat("x", 500-len(prefix)-len(query))
	reqBody, _ := json.Marshal(map[string]string{
		"source": "nightly-backup",
		"level":  "critical",
		"body":   emojiBody,
		"link":   longLink,
	})
	w := httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/service-alerts", bytes.NewReader(reqBody)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create gave %d: %s", w.Code, w.Body.String())
	}
	pushed := ps.nextDecodedPush(t, phone, 3*time.Second, "long emoji push")
	if pushed.Link != longLink || !strings.HasSuffix(pushed.Body, "…") || len([]rune(pushed.Body)) >= 1000 {
		t.Fatalf("unexpected pushed payload: linkLen=%d bodyRunes=%d", len(pushed.Link), len([]rune(pushed.Body)))
	}

	// Mute nightly-backup on this device: alert is still recorded and counted, no push sent.
	if _, err := srv.saveDevicePushPrefs(t.Context(), phone, notify.Prefs{Services: []string{"nightly-backup"}}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/service-alerts",
		strings.NewReader(`{"source":"nightly-backup","level":"warning","body":"muted still saved"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("muted create gave %d: %s", w.Code, w.Body.String())
	}
	var created struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	ps.expectNoPush(t, phone, 150*time.Millisecond, "muted source must not push")

	w = httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/alerts?limit=10", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/alerts gave %d: %s", w.Code, w.Body.String())
	}
	var listed struct {
		Services []store.ServiceAlert `json:"services"`
		Open     int                  `json:"open"`
		Unread   int                  `json:"unread"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Services) != 2 || listed.Open != 2 || listed.Unread != 2 {
		t.Fatalf("unexpected alerts listing: services=%d open=%d unread=%d", len(listed.Services), listed.Open, listed.Unread)
	}
	if listed.Services[1].Body != emojiBody || listed.Services[1].Link != longLink {
		t.Fatalf("stored emoji alert was truncated or lost its link")
	}

	// Ack decrements counts.
	w = httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/service-alerts/%d/ack", created.ID), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ack gave %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	local.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/alerts?limit=10", nil))
	_ = json.Unmarshal(w.Body.Bytes(), &listed)
	if listed.Open != 1 || listed.Unread != 1 {
		t.Fatalf("after ack open=%d unread=%d, want 1/1", listed.Open, listed.Unread)
	}
}
