package store

import (
	"encoding/json"
	"testing"
)

func TestPanelPrefsRoundTripPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM panel_prefs`); err != nil {
		t.Fatal(err)
	}

	got, err := s.PanelPrefs(t.Context())
	if err != nil {
		t.Fatalf("PanelPrefs empty: %v", err)
	}
	if string(got) != `{}` {
		t.Fatalf("empty PanelPrefs = %s, want {}", got)
	}

	want := json.RawMessage(`{"sessions":{"showClosed":false,"listCards":10}}`)
	if err := s.SavePanelPrefs(t.Context(), want); err != nil {
		t.Fatalf("SavePanelPrefs: %v", err)
	}

	got, err = s.PanelPrefs(t.Context())
	if err != nil {
		t.Fatalf("PanelPrefs after save: %v", err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("unmarshal %s: %v", got, err)
	}
	sess := parsed["sessions"]
	if sess["showClosed"] != false || sess["listCards"] != float64(10) {
		t.Fatalf("PanelPrefs roundtrip = %+v, want showClosed=false listCards=10", parsed)
	}
}
