package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

// homesEvery is how often the service has the homes of the accounts guarded.
// claude rewrites a file of shared/ by rename now and then, and codex makes
// plugins/ a directory of its own; the account it ran on keeps the copy apart
// until a guard brings it back: a start on the account guards its home, an
// account nobody starts on waits for this.
const homesEvery = 15 * time.Minute

// homesRetry is how soon the guard comes again while the database is not
// up: the service starts before it — after a migrate apply, after a reboot —
// and a first round that waited homesEvery for it would leave every home as
// it is for that long.
const homesRetry = 10 * time.Second

// homesDevice is who the journal says guarded the homes.
const homesDevice = "panel guard"

// runHomes has the executor guard the home of every account of the map, of
// claude and of codex, as the service starts and every homesEvery after. The executor never
// writes to the service, so the service asks.
func (s *Server) runHomes(ctx context.Context) {
	failed := ""
	for {
		var next time.Duration
		failed, next = s.guardHomes(ctx, failed)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// guardHomes guards the home of every account of the map once, and says when
// to come again. A failure is said once, and again only when it changes.
func (s *Server) guardHomes(ctx context.Context, failed string) (string, time.Duration) {
	if s.db == nil || s.exec == nil {
		return failed, homesEvery
	}
	var errs []string
	list, err := s.db.Profiles(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return failed, homesRetry
	}
	if err != nil {
		errs = append(errs, err.Error())
	}
	for _, p := range list {
		for _, a := range p.Accounts {
			if err := s.guardHome(ctx, p.Name, a); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}
	said := strings.Join(errs, "; ")
	if said != "" && said != failed {
		log.Printf("homes of accounts: %s", said)
	}
	return said, homesEvery
}

func (s *Server) guardHome(ctx context.Context, contour string, a store.Account) error {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	home, err := s.homeOf(ctx, action.AccountGuard, contour, a)
	if err != nil {
		return err
	}
	s.homeGuarded(ctx, action.AccountRef{Contour: contour, Agent: a.Agent, Name: a.Name}, *home)
	return nil
}

// missingHomes are the accounts whose home the guard found missing, said
// once until the home is back: the guard comes every homesEvery, and a home
// gone for long would say the same at every one. The service keeps them in
// memory, so a service started again says each once more.
type missingHomes struct {
	mu   sync.Mutex
	said map[action.AccountRef]bool
}

// first keeps what a guard found of the home of an account, and tells whether
// it is the first to find it missing since the home was last there.
func (m *missingHomes) first(a action.AccountRef, missing bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !missing {
		delete(m.said, a)
		return false
	}
	if m.said[a] {
		return false
	}
	if m.said == nil {
		m.said = map[action.AccountRef]bool{}
	}
	m.said[a] = true
	return true
}

// homeGuarded records a guard that found the home of an account apart from
// what its contour shares — entries that came back into shared/, copies kept
// aside — as a line of the journal of actions and a push of its own kind. A
// home that is not there is a line alone, once until it is back: the account
// was made with one, and a person took it away. A home in line says nothing.
func (s *Server) homeGuarded(ctx context.Context, a action.AccountRef, home action.AccountHome) {
	first := s.missingHomes.first(a, home.Missing)
	drifted := len(home.Returned) > 0 || len(home.Detached) > 0
	if !drifted && (!home.Missing || !first) {
		return
	}
	params := map[string]any{"contour": a.Contour, "agent": a.Agent, "dir": home.Dir}
	detail := fmt.Sprintf("the home of account %s of %s is not there: sessions do not start on it until the "+
		"account is made again", a.Name, a.Contour)
	if drifted {
		params["returned"], params["detached"] = home.Returned, home.Detached
		detail = fmt.Sprintf("the home of account %s of %s drifted apart: back in shared: %s", a.Name, a.Contour,
			orNone(home.Returned))
		if home.Kept != "" {
			params["kept"] = home.Kept
			detail += fmt.Sprintf("; a copy kept in %s: %s", home.Kept, orNone(home.Detached))
		}
	} else {
		params["missing"] = true
	}
	id, err := s.db.LogAttempt(ctx, store.Action{Kind: string(action.AccountGuard), Target: a.Name,
		DeviceName: homesDevice, Params: params})
	if err == nil {
		err = s.db.LogResult(ctx, id, store.ActionOutcome{Result: store.ActionOK, Detail: detail})
	}
	if err != nil {
		log.Printf("homes of accounts journal: %v", err)
	}
	if !drifted || s.push == nil {
		return
	}
	m := notify.GuardMessage(a.Contour, a.Name, home.Kept, home.Returned, home.Detached)
	if s.pushPrefs(ctx).Allows(m) {
		s.push.Send(m)
	}
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "nothing"
	}
	return strings.Join(names, ", ")
}
