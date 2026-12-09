package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func TestTaskSummaryStructuredFlowPeriodsVoicedAndSanitizerPG(t *testing.T) {
	srv, root := profilesServer(t)
	str := func(v string) *string { return &v }
	profile, err := srv.db.CreateProfile(t.Context(), store.ProfileEdit{Name: str("Acme"), ConfigDir: str(filepath.Join(root, "acme"))})
	if err != nil {
		t.Fatal(err)
	}
	gCore, err := srv.db.CreateGroup(t.Context(), profile.ID, store.GroupEdit{Name: str("Core")})
	if err != nil {
		t.Fatal(err)
	}
	gEdge, err := srv.db.CreateGroup(t.Context(), profile.ID, store.GroupEdit{Name: str("Edge")})
	if err != nil {
		t.Fatal(err)
	}
	dirBeta := filepath.Join(root, "beta")
	dirAlpha := filepath.Join(root, "alpha")
	for _, d := range []string{dirBeta, dirAlpha} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	projBeta, err := srv.db.CreateProject(t.Context(), gCore.ID, store.ProjectEdit{Name: str("beta"), Path: str(dirBeta), Session: str("beta")})
	if err != nil {
		t.Fatal(err)
	}
	projAlpha, err := srv.db.CreateProject(t.Context(), gEdge.ID, store.ProjectEdit{Name: str("alpha"), Path: str(dirAlpha), Session: str("alpha")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.ProfileProject{projBeta, projAlpha} {
		if _, err := srv.db.SwitchTaskWriter(t.Context(), p.ID, p.Path, taskreg.Snapshot{}); err != nil {
			t.Fatal(err)
		}
	}

	author := taskreg.Actor{Conversation: "11111111-2222-4333-8444-555555555555", Name: "work-ser1063"}
	titleB1, noteB1 := "SER-1063: Finish inventory check", "Verified stock against the ledger."
	taskB1, err := srv.db.WriteTask(t.Context(), projBeta.ID, 0, author, taskreg.Edit{Title: &titleB1, Markdown: &noteB1})
	if err != nil {
		t.Fatal(err)
	}
	done := "done"
	closureB1 := "Inventory matches ledger."
	if _, err := srv.db.WriteTask(t.Context(), projBeta.ID, taskB1.Number, author, taskreg.Edit{Status: &done, Markdown: &closureB1}); err != nil {
		t.Fatal(err)
	}
	titleA1, noteA1 := "LMS-42: Migrate billing router", "Blocked on staging key."
	deferred := "deferred"
	taskA1, err := srv.db.WriteTask(t.Context(), projAlpha.ID, 0, author, taskreg.Edit{Title: &titleA1, Status: &deferred, Markdown: &noteA1})
	if err != nil {
		t.Fatal(err)
	}

	live, _ := json.Marshal(map[string]any{
		"at":   time.Now().Unix(),
		"host": map[string]any{"agents": []string{"claude", "codex", "agy"}},
	})
	srv.host = host.NewReader(snapshotWith(t, string(live)))
	// Deliberately return alpha before beta and leak local artifacts to verify sorting + sanitization.
	modelReply := map[string]any{
		"items": []map[string]any{
			{
				"project": "alpha",
				"status":  "waiting",
				"text":    "Migration of LMS-42 (#1) is waiting on the staging key via handoff in /srv/acme/alpha/router.go.",
				"refs":    []string{"t2"},
			},
			{
				"project": "beta",
				"status":  "done",
				"text":    "Completed SER-1063 inventory check (7c7325e7, gem-42, internal/store/task_summary.go) by work-ser1063 (t1).",
				"refs":    []string{"t1"},
			},
		},
	}
	replyJSON, _ := json.Marshal(modelReply)
	execDetail, _ := json.Marshal(map[string]any{
		"text":   string(replyJSON),
		"agent":  schema.AgentAgy,
		"model":  "gemini-4-neon",
		"effort": "medium",
	})
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: string(execDetail)})
	srv.exec = client

	hostFile := filepath.Join(root, "host.env")
	if err := os.WriteFile(hostFile, []byte("AACP_LANG=en_US.UTF-8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(hostcfg.PathEnv, hostFile)
	t.Setenv(hostcfg.LangEnv, "")

	mux := srv.routes(srv.localGate())
	from, until := time.Now().Add(-time.Hour).UTC(), time.Now().Add(time.Hour).UTC()
	before, after := from.Add(-2*time.Hour), from.Add(-time.Hour)

	getSummary := func(params url.Values) summaryResponse {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/tasks/summary?"+params.Encode(), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET summary: %d %s", w.Code, w.Body.String())
		}
		var out summaryResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	postSummary := func(body map[string]any, wantCode int) (summaryResponse, string) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks/summary", strings.NewReader(string(raw))))
		if w.Code != wantCode {
			t.Fatalf("POST summary: %d %s (want %d)", w.Code, w.Body.String(), wantCode)
		}
		var out summaryResponse
		if wantCode == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, w.Body.String()
	}

	// Empty period never calls the executor.
	emptyRes, _ := postSummary(map[string]any{"contour": profile.ID, "mode": "range", "from": before, "until": after}, 200)
	if emptyRes.Summary != nil || len(fake.got) != 0 {
		t.Fatalf("empty period started a model run: %+v", emptyRes)
	}

	// GET before generation returns stats and no summary.
	qRange := url.Values{
		"contour": {strconv.Itoa(profile.ID)},
		"mode":    {"range"},
		"from":    {from.Format(time.RFC3339Nano)},
		"until":   {until.Format(time.RFC3339Nano)},
	}
	pre := getSummary(qRange)
	if pre.Summary != nil || pre.Stats.UnvoicedTasks != 2 || pre.Stats.UnvoicedEvents != 3 {
		t.Fatalf("pre-generation GET: %+v", pre)
	}

	// POST generates structured summary with Gemini + model + effort.
	got, _ := postSummary(map[string]any{
		"contour": profile.ID, "mode": "range", "from": from, "until": until,
		"agent": schema.AgentAgy, "model": "gemini-4-neon", "effort": "medium",
	}, 200)
	if got.Summary == nil || len(got.Summary.Items) != 2 {
		t.Fatalf("expected 2 structured items: %+v", got.Summary)
	}
	// Verify contour map ordering: beta (Core) before alpha (Edge).
	if got.Summary.Items[0].Project != "beta" || got.Summary.Items[0].Status != store.SummaryStatusDone ||
		got.Summary.Items[1].Project != "alpha" || got.Summary.Items[1].Status != store.SummaryStatusWaiting {
		t.Fatalf("items were not grouped/ordered by contour map order: %+v", got.Summary.Items)
	}
	// Verify artifact sanitization kept external issue keys and stripped local noise.
	betaText := got.Summary.Items[0].Text
	alphaText := got.Summary.Items[1].Text
	if !strings.Contains(betaText, "SER-1063") || !strings.Contains(alphaText, "LMS-42") {
		t.Fatalf("sanitizer dropped external issue keys: %q | %q", betaText, alphaText)
	}
	for _, banned := range []string{"#1", "7c7325e7", "gem-42", "task_summary.go", "work-ser1063", "(t1)", "handoff", "/srv/acme", "router.go"} {
		if strings.Contains(betaText, banned) || strings.Contains(alphaText, banned) {
			t.Errorf("artifact %q leaked into spoken text: %q | %q", banned, betaText, alphaText)
		}
	}
	if !strings.Contains(got.Summary.Text, "beta") || !strings.Contains(got.Summary.Text, "Done:") {
		t.Fatalf("copyable plain text lost project/status grouping: %q", got.Summary.Text)
	}

	// Verify executor request carried agent/model/effort and clean prompt without session names or numbers.
	req := <-fake.got
	if req.Summary == nil || req.Summary.Agent != schema.AgentAgy || req.Summary.Model != "gemini-4-neon" || req.Summary.Effort != "medium" {
		t.Fatalf("executor did not receive agent/model/effort: %+v", req.Summary)
	}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"work-ser1063", author.Conversation, `"number":`} {
		if strings.Contains(req.Text, forbidden) {
			t.Errorf("prompt leaked %q", forbidden)
		}
	}
	if !strings.Contains(req.Text, `"ref":"t1"`) || !strings.Contains(req.Text, "SER-1063") {
		t.Errorf("prompt missing opaque ref or external issue: %s", req.Text)
	}

	// Cached GET returns same summary without invoking executor.
	cached := getSummary(qRange)
	if cached.Summary == nil || cached.Summary.ID != got.Summary.ID || cached.Stale || len(fake.got) != 0 {
		t.Fatalf("cached GET mismatch: %+v", cached)
	}

	// Mark item 0 (beta / SER-1063) voiced via PATCH.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PATCH", fmt.Sprintf("/api/tasks/summary/items/%d", got.Summary.Items[0].ID), strings.NewReader(`{"voiced":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH item voiced: %d %s", w.Code, w.Body.String())
	}
	var patchOut struct {
		Item         store.TaskSummaryItem `json:"item"`
		LastVoicedAt *time.Time            `json:"lastVoicedAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &patchOut); err != nil || patchOut.Item.VoicedAt == nil || patchOut.LastVoicedAt == nil {
		t.Fatalf("PATCH response: %+v %v", patchOut, err)
	}

	// Reloading GET keeps the voiced summary visible AND reports alreadyVoicedTasks=1.
	afterMark := getSummary(qRange)
	if afterMark.Summary == nil || afterMark.Summary.Items[0].VoicedAt == nil || afterMark.Summary.Items[1].VoicedAt != nil || afterMark.Stats.AlreadyVoicedTasks != 1 {
		t.Fatalf("GET after voicing lost marks or stats: %+v", afterMark)
	}

	// Mark ALL voiced via POST /api/tasks/summary/{id}/voiced.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", fmt.Sprintf("/api/tasks/summary/%d/voiced", got.Summary.ID), strings.NewReader(`{"voiced":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST mark all voiced: %d %s", w.Code, w.Body.String())
	}
	// Regenerating the same period now finds zero unvoiced events and does NOT call the model.
	allVoicedPost, _ := postSummary(map[string]any{"contour": profile.ID, "mode": "range", "from": from, "until": until}, 200)
	if allVoicedPost.Summary != nil || allVoicedPost.Stats.UnvoicedEvents != 0 || allVoicedPost.Stats.AlreadyVoicedTasks != 2 || len(fake.got) != 0 {
		t.Fatalf("all-voiced period still ran model: %+v", allVoicedPost)
	}

	// Add a new event to alpha AFTER voicing -> "since_last" picks up ONLY that new event!
	openStatus := "open"
	newNote := "Staging key arrived and cutover resumed."
	if _, err := srv.db.WriteTask(t.Context(), projAlpha.ID, taskA1.Number, author, taskreg.Edit{Status: &openStatus, Markdown: &newNote}); err != nil {
		t.Fatal(err)
	}
	sincePre := getSummary(url.Values{"contour": {strconv.Itoa(profile.ID)}, "mode": {"since_last"}})
	if sincePre.LastVoicedAt == nil || sincePre.Stats.UnvoicedEvents != 1 || sincePre.Stats.UnvoicedTasks != 1 {
		t.Fatalf("since_last did not pick up post-standup event: %+v", sincePre)
	}

	// Disjoint days via GET ?mode=days&days=2026-12-01,2026-12-03.
	daysRes := getSummary(url.Values{"contour": {strconv.Itoa(profile.ID)}, "mode": {"days"}, "days": {"2026-12-01,2026-12-03"}})
	if daysRes.Period.Mode != store.SummaryPeriodDays || len(daysRes.Period.Days) != 2 || daysRes.Stats.TotalEvents != 0 {
		t.Fatalf("days query response: %+v", daysRes)
	}

	// Journal recorded task.summary OK.
	entries, err := srv.db.Actions(t.Context(), store.ActionsReq{Limit: 10})
	if err != nil || len(entries) == 0 || entries[0].Kind != string(action.TaskSummary) || entries[0].Result != store.ActionOK {
		t.Fatalf("summary journal: %+v %v", entries, err)
	}
}

func TestTaskSummaryRejectsInvalidOrArtifactOnlyModelReplyPG(t *testing.T) {
	srv, root := profilesServer(t)
	project := fillMap(t, srv, root)
	profiles, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	contour := profiles[0].ID
	if _, err := srv.db.SwitchTaskWriter(t.Context(), project, filepath.Join(root, "aacpanel"), taskreg.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	title := "SER-99: Smoke test"
	if _, err := srv.db.WriteTask(t.Context(), project, 0, taskreg.Actor{Conversation: "conv-smoke", Name: "w"}, taskreg.Edit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	live, _ := json.Marshal(map[string]any{"at": time.Now().Unix(), "host": map[string]any{"agents": []string{"claude"}}})
	srv.host = host.NewReader(snapshotWith(t, string(live)))
	from, until := time.Now().Add(-time.Hour).UTC(), time.Now().Add(time.Hour).UTC()
	body, _ := json.Marshal(map[string]any{"contour": contour, "mode": "range", "from": from, "until": until})

	for name, replyText := range map[string]string{
		"non-json":      "Plain text without JSON.",
		"empty-items":   `{"items":[]}`,
		"artifact-only": `{"items":[{"project":"aacpanel","status":"done","text":"#42 7c7325e7 /srv/acme/a.go","refs":["t1"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			detail, _ := json.Marshal(map[string]any{"text": replyText, "agent": "claude", "model": "sonnet"})
			client, _ := startFakeExec(t, action.Response{OK: true, Detail: string(detail)})
			srv.exec = client
			w := httptest.NewRecorder()
			srv.apiTaskSummary(w, httptest.NewRequest("POST", "/api/tasks/summary", strings.NewReader(string(body))))
			if w.Code != http.StatusBadGateway {
				t.Fatalf("%s: got %d %s, want 502", name, w.Code, w.Body.String())
			}
		})
	}
}

func TestTaskSummaryKeepsPaidSummaryWhenEventsArriveDuringRunPG(t *testing.T) {
	srv, root := profilesServer(t)
	project := fillMap(t, srv, root)
	profiles, err := srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	contour := profiles[0].ID
	if _, err := srv.db.SwitchTaskWriter(t.Context(), project, filepath.Join(root, "aacpanel"), taskreg.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	author := taskreg.Actor{Conversation: "conv-concurrent", Name: "worker"}
	t1Title := "SER-501: initial billing fix"
	task1, err := srv.db.WriteTask(t.Context(), project, 0, author, taskreg.Edit{Title: &t1Title})
	if err != nil {
		t.Fatal(err)
	}
	live, _ := json.Marshal(map[string]any{"at": time.Now().Unix(), "host": map[string]any{"agents": []string{"claude"}}})
	srv.host = host.NewReader(snapshotWith(t, string(live)))

	// Fake executor writes a brand-new task event while the model is "running",
	// simulating live contour activity during a 1-2 minute summary turn.
	sock := socketPath(t, "summary-concurrent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var concurrentErr error
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req action.Request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			return
		}
		t2Title := "SER-502: arrived mid-summary"
		_, concurrentErr = srv.db.WriteTask(t.Context(), project, 0, author, taskreg.Edit{Title: &t2Title})
		replyJSON := `{"items":[{"project":"aacpanel","status":"in_progress","text":"Initial billing fix for SER-501 is in progress.","refs":["t1"]}]}`
		detail, _ := json.Marshal(map[string]any{"text": replyJSON, "agent": "claude", "model": "sonnet"})
		_ = json.NewEncoder(conn).Encode(action.Response{ID: req.ID, OK: true, Detail: string(detail)})
	}()
	srv.exec = action.NewClient(sock, 5*time.Second)

	mux := srv.routes(srv.localGate())

	from := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	postBody, _ := json.Marshal(map[string]any{
		"contour": contour, "mode": "range", "from": from, "until": until,
		"agent": "claude", "model": "sonnet",
	})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks/summary", strings.NewReader(string(postBody))))
	if concurrentErr != nil {
		t.Fatalf("writing concurrent event failed: %v", concurrentErr)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("POST summary during concurrent event = %d %s, want 200 (must not discard paid summary)", w.Code, w.Body.String())
	}
	var postRes summaryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &postRes); err != nil {
		t.Fatalf("decode POST response: %v", err)
	}
	if postRes.Summary == nil || len(postRes.Summary.Items) != 1 || !postRes.Stale {
		t.Fatalf("POST response must return saved summary marked stale: %+v", postRes)
	}
	if postRes.Stats.UnvoicedEvents != 2 || postRes.Stats.UnvoicedTasks != 2 {
		t.Fatalf("POST stats did not include concurrent event: %+v", postRes.Stats)
	}

	// GET returns the saved summary marked stale because the new event changed the fingerprint.
	q := url.Values{"contour": {strconv.Itoa(contour)}, "mode": {"range"}, "from": {from}, "until": {until}}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/tasks/summary?"+q.Encode(), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET after concurrent event = %d %s", w.Code, w.Body.String())
	}
	var getRes summaryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &getRes); err != nil {
		t.Fatal(err)
	}
	if getRes.Summary == nil || getRes.Summary.ID != postRes.Summary.ID || !getRes.Stale {
		t.Fatalf("GET did not preserve saved summary as stale: %+v", getRes)
	}

	// Mark all voiced with an empty POST body (verifies io.EOF handling in apiTaskSummaryAllVoiced).
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", fmt.Sprintf("/api/tasks/summary/%d/voiced", postRes.Summary.ID), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("POST mark all voiced with empty body = %d %s", w.Code, w.Body.String())
	}

	// Next TaskSummarySource skips task1 (voiced) and STILL includes the concurrent task2!
	fromT, _ := time.Parse(time.RFC3339, from)
	untilT, _ := time.Parse(time.RFC3339, until)
	nextSrc, err := srv.db.TaskSummarySource(t.Context(), store.TaskSummaryQuery{
		ContourID: contour, Mode: store.SummaryPeriodRange,
		Windows: []store.TimeWindow{{From: fromT, Until: untilT}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if nextSrc.Stats.AlreadyVoicedTasks != 1 || nextSrc.Stats.UnvoicedTasks != 1 || nextSrc.Stats.UnvoicedEvents != 1 {
		t.Fatalf("next summary source stats after voicing = %+v, want 1 voiced + 1 unvoiced concurrent task", nextSrc.Stats)
	}
	if len(nextSrc.Projects) != 1 || len(nextSrc.Projects[0].Tasks) != 1 || !strings.Contains(nextSrc.Projects[0].Tasks[0].Title, "SER-502") {
		t.Fatalf("next summary source did not carry concurrent task SER-502: %+v", nextSrc.Projects)
	}
	if nextSrc.TaskRefs[nextSrc.Projects[0].Tasks[0].Ref].Number == task1.Number {
		t.Fatalf("voiced task1 leaked into next summary input")
	}
}

func TestTaskSummaryLanguageDefaultsToRussian(t *testing.T) {
	t.Setenv(hostcfg.PathEnv, filepath.Join(t.TempDir(), "missing.env"))
	t.Setenv(hostcfg.LangEnv, "")
	got, err := summaryPrompt(store.SummarySource{Contour: "Acme"})
	if err != nil || !strings.Contains(got, "language ru ") {
		t.Fatalf("the summary has no Russian language fallback: %q %v", got, err)
	}
}

func TestSanitizeSummaryTextStripsArtifactsAndKeepsTrackerKeys(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			"Finished LMS-13423 (#42, 7c7325e7) in internal/store/task_summary.go",
			"Finished LMS-13423 in",
		},
		{
			"Updated SER-1063 via handoff in worktree gem-42 (`report.js`)",
			"Updated SER-1063 via in",
		},
		{
			"Delivered proxy split via codex-6cb73877 (claim 12e1a341d136d951c42476b72e648297) on refactor/model-builder-live-memory.",
			"Delivered proxy split via on.",
		},
		{
			"Fixed auth timeout (550e8400-e29b-41d4-a716-446655440000) by work-ser1063 [t1, t2].",
			"Fixed auth timeout by.",
		},
		{
			"Deployed billing fix from /srv/acme/api/main.go — ready for QA.",
			"Deployed billing fix from — ready for QA.",
		},
		{
			"Reconciled 1234567 rows for SER-42 on C# backend.",
			"Reconciled 1234567 rows for SER-42 on C# backend.",
		},
	}
	for _, tc := range cases {
		got := sanitizeSummaryText(tc.in, []string{"work-ser1063"})
		if got != tc.want {
			t.Errorf("sanitize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
