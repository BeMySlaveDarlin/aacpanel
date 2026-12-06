package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

// apiCreateAccount adds an account to a contour and has the executor make
// its home; a claude account made on a token holds none until one is put. A
// home the host does not make — a host whose panel has no root of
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
	ref := &action.AccountRef{Contour: contour, Agent: a.Agent}
	if kind == action.AccountMake && a.Auth == store.AuthToken {
		ref.Auth = action.AuthToken
	}
	resp, err := s.exec.Do(ctx, action.Request{ID: requestID(0), Kind: kind, Target: a.Name, Account: ref})
	switch {
	case err != nil:
		return nil, fmt.Errorf("the home of account %q: %w", a.Name, err)
	case resp.Code == action.NoLayout:
		return nil, fmt.Errorf("%w: %s", store.ErrConflict, resp.Error)
	case resp.Code == action.HomeBusy:
		return nil, action.HomeBusyError(resp.Error)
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

// apiUpdateAccount changes the pool and the place of an account and the term
// of its token, and takes a claude account back to the sign-in of its home:
// the host takes the token off first, and the map follows what the host did.
func (s *Server) apiUpdateAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	var body store.AccountEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	var a store.Account
	home := body.Auth != nil
	if home {
		if *body.Auth != store.AuthHome {
			http.Error(w, "an account goes on a token when its token is put, and back to the sign-in of its home here: "+
				"auth takes "+store.AuthHome+" alone", http.StatusBadRequest)
			return
		}
		was, contour, err := s.accountOf(r.Context(), id)
		if err != nil {
			profilesError(w, err)
			return
		}
		if err := s.tokenOf(r.Context(), action.AccountUntoken, contour, was, store.AuthHome, ""); err != nil {
			accountHomeError(w, err)
			return
		}
		if a, err = s.db.DropAccountToken(r.Context(), id, store.AuthHome); err != nil {
			profilesError(w, err)
			return
		}
		body.Auth = nil
	}
	if !home || body.Pool != nil || body.Sort != nil || body.TokenUntil != nil || body.Name != nil || body.Agent != nil {
		var err error
		if a, err = s.db.UpdateAccount(r.Context(), id, body); err != nil {
			profilesError(w, err)
			return
		}
	}
	s.writeProfiles(w, r, map[string]any{"account": a})
}

// apiPutAccountToken puts the token a claude account runs on, the one claude
// setup-token printed: the executor keeps it on the host in a file only the
// owner reads, and the map its print and its term — a year from now unless
// the body says until when. The token crosses the service on its way and
// stays nowhere here: not in the map, its journal or a line of the log, and
// no refusal quotes it.
func (s *Server) apiPutAccountToken(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	var body struct {
		Token string `json:"token"`
		Until *int64 `json:"until"`
	}
	if !decodeProfileBody(w, r, &body) {
		return
	}
	token := strings.TrimSpace(body.Token)
	if err := accounttoken.Check(token); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var until *time.Time
	if body.Until != nil {
		t := time.Unix(*body.Until, 0)
		if !t.After(time.Now()) {
			http.Error(w, "the token is good until a time to come, not a past one", http.StatusBadRequest)
			return
		}
		until = &t
	}
	a, contour, err := s.accountOf(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	if a.Agent != accounttoken.Agent {
		http.Error(w, fmt.Sprintf("account %q signs %s in: only an account of %s runs on a token", a.Name, a.Agent,
			accounttoken.Agent), http.StatusBadRequest)
		return
	}
	if err := s.tokenOf(r.Context(), action.AccountToken, contour, a, "", token); err != nil {
		accountHomeError(w, err)
		return
	}
	if a, err = s.db.PutAccountToken(r.Context(), id, accounttoken.Print(token), until); err != nil {
		log.Printf("profile map: the host keeps the token of account %d, and the map did not take it: %v", id, err)
		http.Error(w, fmt.Sprintf("the host keeps the token, and the map did not take it (%v): put it again", err),
			http.StatusInternalServerError)
		return
	}
	s.writeProfiles(w, r, map[string]any{"account": a})
}

// apiDropAccountToken takes the token of a claude account off the host. The
// account stays on its token: its sessions do not start until another is put,
// rather than start on the sign-in of its home, which may be another account.
func (s *Server) apiDropAccountToken(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	a, contour, err := s.accountOf(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	if a.Auth != store.AuthToken {
		http.Error(w, fmt.Sprintf("account %q runs on the sign-in of its home and holds no token", a.Name),
			http.StatusConflict)
		return
	}
	if err := s.tokenOf(r.Context(), action.AccountUntoken, contour, a, store.AuthToken, ""); err != nil {
		accountHomeError(w, err)
		return
	}
	if a, err = s.db.DropAccountToken(r.Context(), id, store.AuthToken); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"account": a})
}

// tokenOf has the executor put the token of an account on the host or take it
// off. The token rides in the secret of the request and in nothing else.
func (s *Server) tokenOf(ctx context.Context, kind action.Kind, contour string, a store.Account, auth, token string) error {
	if s.exec == nil {
		return fmt.Errorf("%w: the token of account %q has nobody to keep it", action.ErrUnavailable, a.Name)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execTimeout)
	defer cancel()
	req := action.Request{ID: requestID(0), Kind: kind, Target: a.Name,
		Account: &action.AccountRef{Contour: contour, Agent: a.Agent, Auth: auth}}
	if kind == action.AccountToken {
		req.Secret = &action.Secret{Text: token}
	}
	resp, err := s.exec.Do(ctx, req)
	switch {
	case err != nil:
		return fmt.Errorf("the token of account %q: %w", a.Name, err)
	case resp.Code == action.NoLayout:
		return fmt.Errorf("%w: %s", store.ErrConflict, resp.Error)
	case !resp.OK:
		return fmt.Errorf("the token of account %q: %s", a.Name, resp.Error)
	}
	return nil
}

// apiDeleteAccount takes an account and its bindings out of the map, its
// home let go first: the executor stops the daemon of codex on it, which
// outlives everything else, and one that holds threads keeps the account on
// the map, a 409 naming them. The home stays on the host — the sign-in,
// .claude.json and what its sessions left — and the answer names it; where
// the executor cannot say where it lies, the answer says why instead, and
// the account goes all the same.
func (s *Server) apiDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	a, contour, err := s.accountOf(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	home, homeErr := s.homeOf(r.Context(), action.AccountDrop, contour, a)
	if errors.Is(homeErr, action.ErrHomeBusy) {
		http.Error(w, homeErr.Error(), http.StatusConflict)
		return
	}
	if a, _, err = s.db.DeleteAccount(r.Context(), id); err != nil {
		profilesError(w, err)
		return
	}
	extra := map[string]any{"account": a}
	if homeErr != nil {
		extra["homeError"] = homeErr.Error()
	} else {
		extra["home"] = home
	}
	s.writeProfiles(w, r, extra)
}

// apiLoginAccount opens a terminal of the panel where the agent of an
// account signs it in, on its home: the executor builds the home and the
// command from the names, and the answer names the terminal for the screen
// to open. A home the host does not have is refused, never made here.
func (s *Server) apiLoginAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "account")
	if !ok {
		return
	}
	a, contour, err := s.accountOf(r.Context(), id)
	if err != nil {
		profilesError(w, err)
		return
	}
	if s.exec == nil {
		http.Error(w, "the executor is not configured: account "+a.Name+" has nobody to sign it in", http.StatusServiceUnavailable)
		return
	}
	term := newTermID()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout)
	defer cancel()
	resp, err := s.exec.Do(ctx, action.Request{
		ID: requestID(0), Kind: action.AccountLogin, Target: a.Name, Terminal: term,
		Account: &action.AccountRef{Contour: contour, Agent: a.Agent},
	})
	switch {
	case err != nil:
		http.Error(w, fmt.Sprintf("the sign-in of account %q: %v", a.Name, err), http.StatusServiceUnavailable)
	case resp.Code == action.NoLayout:
		http.Error(w, resp.Error, http.StatusConflict)
	case !resp.OK:
		http.Error(w, fmt.Sprintf("the sign-in of account %q: %s", a.Name, resp.Error), http.StatusConflict)
	default:
		writeJSON(w, map[string]any{"ok": true, "id": term, "detail": resp.Detail})
	}
}

// accountOf is an account of the map and the name of its contour.
func (s *Server) accountOf(ctx context.Context, id int) (store.Account, string, error) {
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return store.Account{}, "", err
	}
	for _, p := range list {
		for _, a := range p.Accounts {
			if a.ID == id {
				return a, p.Name, nil
			}
		}
	}
	return store.Account{}, "", fmt.Errorf("%w: there is no account %d", store.ErrNotFound, id)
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
		if err := s.homeKept(r.Context(), level, id, r.PathValue("agent")); err != nil {
			profilesError(w, err)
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

// homeKept refuses an account of the agent at a contour whose home of the
// agent the host keeps as its own: listed in host.env, not moved into the
// panel's root. Its sessions would part between that home and shared/ of the
// contour's accounts — a resume would not find the transcript the other side
// wrote, the archive would show one side — so the home moves in first, and
// its sign-in becomes the contour's first account.
func (s *Server) homeKept(ctx context.Context, level string, id int, agent string) error {
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return err
	}
	contour, ok := contourAt(list, level, id)
	if !ok {
		return nil
	}
	states := s.contourStates()
	state := states.of(contour)
	home := ""
	switch agent {
	case schema.AgentClaude:
		// A contour with no directory of its own has no claude home to keep:
		// the host's contour of the same name is somebody else's.
		if contour.ConfigDir != "" && state.ConfigDir != "" && !state.Moved {
			home = state.ConfigDir
		}
	case schema.AgentCodex:
		codex := states.codexOf(contour)
		if _, _, _, working := contourhome.Parse(codex); codex != "" && !working {
			home = codex
		}
	}
	if home == "" {
		return nil
	}
	return fmt.Errorf("%w: the %s home of contour %s, %s, is the host's own still, and its sessions there and on an "+
		"account would part: ./install.sh contour apply %s moves it into the panel's root, its sign-in the contour's first account",
		store.ErrConflict, agent, contour.Name, home, home)
}

// contourAt is the contour a binding of the level stands under: the contour
// itself, the contour of a group or of a project.
func contourAt(list []store.Profile, level string, id int) (store.Profile, bool) {
	for _, p := range list {
		if level == store.BindContour && p.ID == id {
			return p, true
		}
		for _, g := range p.Groups {
			if level == store.BindGroup && g.ID == id {
				return p, true
			}
			for _, project := range g.Projects {
				if level == store.BindProject && project.ID == id {
					return p, true
				}
			}
		}
	}
	return store.Profile{}, false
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
