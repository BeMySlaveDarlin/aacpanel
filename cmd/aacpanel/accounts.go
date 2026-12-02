package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

// apiCreateAccount adds an account to a contour and has the executor make
// its home. A home the host does not make — a host whose panel has no root of
// its own yet among the reasons — takes the account back out of the map.
func (s *Server) apiCreateAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body store.AccountEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	a, contour, err := s.db.CreateAccount(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	home, err := s.makeAccountHome(r.Context(), contour, a)
	if err != nil {
		accountHomeError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"account": a, "home": home})
}

func (s *Server) makeAccountHome(ctx context.Context, contour string, a store.Account) (*action.AccountHome, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execTimeout)
	defer cancel()

	home, err := s.homeOf(ctx, action.AccountMake, contour, a)
	if err == nil {
		return home, nil
	}
	if _, _, drop := s.db.DeleteAccount(ctx, a.ID); drop != nil {
		log.Printf("profile map: the home of account %d was not made (%v), and the entry was not rolled back either: %v",
			a.ID, err, drop)
		return nil, fmt.Errorf("%w; and the map entry was not rolled back either (%v) — delete account %d by hand",
			err, drop, a.ID)
	}
	return nil, fmt.Errorf("%w; the account was taken back out of the map", err)
}

// homeOf asks the executor about the home of an account: the path is the
// host's to build, under its own root.
func (s *Server) homeOf(ctx context.Context, kind action.Kind, contour string, a store.Account) (*action.AccountHome, error) {
	if s.exec == nil {
		return nil, fmt.Errorf("%w: the home of account %q has nobody to see to it", action.ErrUnavailable, a.Name)
	}
	resp, err := s.exec.Do(ctx, action.Request{
		ID: requestID(0), Kind: kind, Target: a.Name,
		Account: &action.AccountRef{Contour: contour, Agent: a.Agent},
	})
	switch {
	case err != nil:
		return nil, fmt.Errorf("the home of account %q: %w", a.Name, err)
	case resp.Code == action.NoLayout:
		return nil, fmt.Errorf("%w: %s", store.ErrConflict, resp.Error)
	case !resp.OK:
		return nil, fmt.Errorf("the home of account %q: %s", a.Name, resp.Error)
	case resp.Account == nil:
		return nil, fmt.Errorf("the executor said nothing of the home of account %q", a.Name)
	}
	return resp.Account, nil
}

func accountHomeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, action.ErrUnavailable):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, store.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// apiUpdateAccount changes the pool and the place of an account.
func (s *Server) apiUpdateAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	var body store.AccountEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	a, err := s.db.UpdateAccount(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"account": a})
}

// apiDeleteAccount takes an account and its bindings out of the map. Its home
// stays on the host — the sign-in, .claude.json and what its sessions left —
// and the answer names it; where the executor cannot say where it lies, the
// answer says why instead.
func (s *Server) apiDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	a, contour, err := s.db.DeleteAccount(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	extra := map[string]any{"account": a}
	if home, err := s.homeOf(r.Context(), action.AccountLook, contour, a); err != nil {
		extra["homeError"] = err.Error()
	} else {
		extra["home"] = home
	}
	s.writeProfiles(w, r, extra)
}

type bindBody struct {
	Account int `json:"account"`
}

// apiBind has the sessions of an agent start on an account for a contour, a
// group or a project.
func (s *Server) apiBind(level string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.profileID(w, r, level)
		if !ok {
			return
		}
		var body bindBody
		if !decodeProfileBody(w, r, &body) {
			return
		}
		b, err := s.db.Bind(r.Context(), level, id, r.PathValue("agent"), body.Account)
		if err != nil {
			profilesError(w, err)
			return
		}
		s.writeProfiles(w, r, map[string]any{"binding": b})
	}
}

// apiUnbind takes the account of an agent off a contour, a group or a project.
func (s *Server) apiUnbind(level string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.profileID(w, r, level)
		if !ok {
			return
		}
		if err := s.db.Unbind(r.Context(), level, id, r.PathValue("agent")); err != nil {
			profilesError(w, err)
			return
		}
		s.writeProfiles(w, r, nil)
	}
}
