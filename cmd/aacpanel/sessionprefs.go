package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"aacpanel/internal/auth"
)

const (
	defaultListCards = 30
	minListCards     = 1
	maxListCards     = 100
)

type sessionListPrefs struct {
	ShowClosed bool `json:"showClosed"`
	ListCards  int  `json:"listCards"`
}

// defaultSessionListPrefs keeps closed conversations out of the list until the
// person asks for them: a list full of what already ended reads as clutter.
func defaultSessionListPrefs() sessionListPrefs {
	return sessionListPrefs{
		ShowClosed: false,
		ListCards:  defaultListCards,
	}
}

func parseSessionListPrefs(raw json.RawMessage) sessionListPrefs {
	out := defaultSessionListPrefs()
	if len(raw) == 0 {
		return out
	}
	var root struct {
		Sessions *struct {
			ShowClosed *bool `json:"showClosed"`
			ListCards  *int  `json:"listCards"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &root); err != nil || root.Sessions == nil {
		return out
	}
	if root.Sessions.ShowClosed != nil {
		out.ShowClosed = *root.Sessions.ShowClosed
	}
	if root.Sessions.ListCards != nil && *root.Sessions.ListCards >= minListCards && *root.Sessions.ListCards <= maxListCards {
		out.ListCards = *root.Sessions.ListCards
	}
	return out
}

func (s *Server) sessionPrefs(ctx context.Context) (sessionListPrefs, error) {
	if s.db == nil {
		return defaultSessionListPrefs(), nil
	}
	raw, err := s.db.PanelPrefs(ctx)
	if err != nil {
		return defaultSessionListPrefs(), err
	}
	return parseSessionListPrefs(raw), nil
}

func (s *Server) sessionPrefsOrDefault(ctx context.Context) sessionListPrefs {
	if s.db == nil {
		return defaultSessionListPrefs()
	}
	prefs, err := s.sessionPrefs(ctx)
	if err != nil {
		log.Printf("panel settings: %v", err)
		return defaultSessionListPrefs()
	}
	return prefs
}

func (s *Server) saveSessionPrefs(ctx context.Context, prefs sessionListPrefs) (sessionListPrefs, error) {
	s.panelPrefsMu.Lock()
	defer s.panelPrefsMu.Unlock()

	raw, err := s.db.PanelPrefs(ctx)
	if err != nil {
		return prefs, err
	}
	root := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &root); err != nil {
			root = map[string]json.RawMessage{}
		}
	}
	encoded, err := json.Marshal(prefs)
	if err != nil {
		return prefs, err
	}
	root["sessions"] = encoded
	next, err := json.Marshal(root)
	if err != nil {
		return prefs, err
	}
	if err := s.db.SavePanelPrefs(ctx, next); err != nil {
		return prefs, err
	}
	return prefs, nil
}

func (s *Server) apiSessionPrefs(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "panel settings are unavailable: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	prefs, err := s.sessionPrefs(r.Context())
	if err != nil {
		http.Error(w, "panel settings could not be read: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, prefs)
}

func (s *Server) apiSessionPrefsSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ShowClosed *bool `json:"showClosed"`
		ListCards  *int  `json:"listCards"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil ||
		body.ShowClosed == nil || body.ListCards == nil ||
		*body.ListCards < minListCards || *body.ListCards > maxListCards {
		http.Error(w, "panel settings require showClosed and listCards between 1 and 100", http.StatusBadRequest)
		return
	}
	if s.db == nil {
		http.Error(w, "panel settings cannot be saved: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	saved, err := s.saveSessionPrefs(r.Context(), sessionListPrefs{
		ShowClosed: *body.ShowClosed,
		ListCards:  *body.ListCards,
	})
	if err != nil {
		http.Error(w, "panel settings were not saved: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	log.Printf("%s: session list settings changed (showClosed=%v listCards=%d)", auth.ClientIP(r), saved.ShowClosed, saved.ListCards)
	writeJSON(w, saved)
}
