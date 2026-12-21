package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSessionPrefsRoundTripAndSettingsEndpointPG(t *testing.T) {
	db := journalDB(t)
	pool, err := db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM panel_prefs`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM panel_prefs`) })

	srv := &Server{db: db, hostName: "STAND-01"}

	// Defaults when nothing is stored yet.
	w := httptest.NewRecorder()
	srv.apiSessionPrefs(w, httptest.NewRequest(http.MethodGet, "/api/settings/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET defaults: %d %s", w.Code, w.Body.String())
	}
	var got sessionListPrefs
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ShowClosed || got.ListCards != 30 {
		t.Fatalf("defaults = %+v, want showClosed=false listCards=30", got)
	}

	// Preserve unrelated top-level keys inside panel_prefs.
	if err := db.SavePanelPrefs(t.Context(), json.RawMessage(`{"other":{"keep":1}}`)); err != nil {
		t.Fatal(err)
	}

	// PUT updates session list preferences.
	w = httptest.NewRecorder()
	srv.apiSessionPrefsSave(w, httptest.NewRequest(http.MethodPut, "/api/settings/sessions",
		strings.NewReader(`{"showClosed":false,"listCards":10}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ShowClosed || got.ListCards != 10 {
		t.Fatalf("PUT reply = %+v, want showClosed=false listCards=10", got)
	}

	raw, err := db.PanelPrefs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var whole map[string]any
	if err := json.Unmarshal(raw, &whole); err != nil {
		t.Fatal(err)
	}
	if _, ok := whole["other"]; !ok {
		t.Fatalf("saving sessions dropped sibling key: %s", raw)
	}

	// GET /api/settings includes saved sessions prefs.
	w = httptest.NewRecorder()
	srv.apiSettings(w, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/settings: %d %s", w.Code, w.Body.String())
	}
	var settingsBody struct {
		Sessions sessionListPrefs `json:"sessions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &settingsBody); err != nil {
		t.Fatal(err)
	}
	if settingsBody.Sessions.ShowClosed || settingsBody.Sessions.ListCards != 10 {
		t.Fatalf("/api/settings sessions = %+v, want showClosed=false listCards=10", settingsBody.Sessions)
	}
}

func TestSessionPrefsValidationAndUnavailable(t *testing.T) {
	srv := &Server{hostName: "STAND-01"}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req := httptest.NewRequest(method, "/api/settings/sessions", strings.NewReader(`{"showClosed":true,"listCards":30}`))
		w := httptest.NewRecorder()
		srv.routes(srv.localGate()).ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s without db = %d, want 503", method, w.Code)
		}
	}

	// /api/settings still works without a DB and returns default session prefs.
	w := httptest.NewRecorder()
	srv.apiSettings(w, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/api/settings without db = %d", w.Code)
	}
	var settingsBody struct {
		Sessions sessionListPrefs `json:"sessions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &settingsBody); err != nil {
		t.Fatal(err)
	}
	if settingsBody.Sessions.ShowClosed || settingsBody.Sessions.ListCards != 30 {
		t.Fatalf("default /api/settings sessions = %+v, want closed hidden and 30 cards", settingsBody.Sessions)
	}

	for _, bad := range []string{
		`{}`,
		`{"showClosed":true}`,
		`{"listCards":30}`,
		`{"showClosed":true,"listCards":0}`,
		`{"showClosed":true,"listCards":-5}`,
		`{"showClosed":true,"listCards":101}`,
		`{"showClosed":"yes","listCards":30}`,
		`broken`,
	} {
		w := httptest.NewRecorder()
		srv.apiSessionPrefsSave(w, httptest.NewRequest(http.MethodPut, "/api/settings/sessions", strings.NewReader(bad)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("invalid body %s gave %d, want 400", bad, w.Code)
		}
	}
}
