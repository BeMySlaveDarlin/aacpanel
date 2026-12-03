package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/schema"
)

// agentOf is the directory of an agent of a working contour under the
// panel's root of this host: the path is the host's to build, from the names
// a request carries. The homes come with that root, and a host whose panel
// has none yet has nowhere to put them.
func agentOf(contour, agent string) (contourhome.Agent, error) {
	paths := hostpaths.New(os.Getenv)
	if paths.Layout() != 1 {
		return contourhome.Agent{}, action.ErrNoLayout
	}
	return contourhome.Of(paths.Root(), contour, agent)
}

// accountHome makes the home of an account of a working contour, lets it go
// or guards it, and says whether it is signed in. A drop or a guard makes no
// home that is not there: it says the home is missing. A make wires the
// panel into shared/ first, as the installer wires the contours the host
// lists, and gives a claude home the panel's server.
func accountHome(ctx context.Context, req action.Request) (string, error) {
	agent, err := agentOf(req.Account.Contour, req.Account.Agent)
	if err != nil {
		return "", err
	}
	var r contourhome.Result
	missing := false
	switch req.Kind {
	case action.AccountMake:
		// A look or a guard goes on for an agent taken off: the map may
		// still hold its accounts. A new one is not made for it.
		if err := served(agent.Name); err != nil {
			return "", err
		}
		w := panelWiring()
		if err = supplyShared(agent, req.Target, w); err != nil {
			return "", err
		}
		if r, err = agent.Make(req.Target); err == nil && agent.Name == "claude" {
			err = supplyServer(ctx, agent.Account(req.Target), w)
		}
	case action.AccountGuard:
		r, err = agent.Guard(req.Target)
	default:
		if agent.Name == schema.AgentCodex {
			if err := stopCodexHome(ctx, agent.Account(req.Target)); err != nil {
				return "", err
			}
		}
		r, err = agent.Look(req.Target)
	}
	if errors.Is(err, fs.ErrNotExist) && req.Kind != action.AccountMake {
		missing, err = true, nil
	}
	if err != nil {
		return "", err
	}
	home := guarded(agent, req.Target, r)
	home.Missing = missing
	if !missing {
		home.SignedIn, home.Who = contourhome.SignIn(agent.Name, home.Dir)
	}
	raw, err := json.Marshal(home)
	return string(raw), err
}

// stopCodexHome stops the daemon of codex on the home of an account the map
// lets go. The executor starts it in a unit of its own, which outlives the
// executor and the session that asked for it, and nothing else stops it:
// left running, it writes into a home no account stands for. A daemon that
// holds threads stays, and the account with it.
func stopCodexHome(ctx context.Context, home string) error {
	if !codex.Running(home) {
		return nil
	}
	bin, err := codexBin()
	if err != nil {
		return fmt.Errorf("%w: the codex daemon of %s runs, and %v", action.ErrHomeBusy, home, err)
	}
	if err := codex.StopDaemon(ctx, bin, home); err != nil {
		return fmt.Errorf("%w: %v", action.ErrHomeBusy, err)
	}
	return nil
}

// guarded is the home of an account and what a guard did, or would do, in it.
func guarded(agent contourhome.Agent, account string, r contourhome.Result) action.AccountHome {
	home := action.AccountHome{Dir: agent.Account(account), Linked: r.Linked, Unlinked: r.Unlinked,
		Returned: r.Returned, Detached: r.Detached, Foreign: r.Foreign}
	if len(r.Detached) > 0 {
		home.Kept = agent.Detached(account)
	}
	return home
}

// StartHome guards the home of the account a session starts on and points
// the project at it, before the start: what the agent wrote over a link of
// the home goes back into shared/ first. A home that is not there is not
// made here — the map makes it with the account. A project on a config
// directory starts as before, unless the directory lies in a working
// contour: the home of an account is built here from its names, never taken
// as a path.
func (e *Executor) StartHome(p *action.Project) (*action.AccountHome, error) {
	if p.Account == nil {
		if contour, ok := registry.WorkingContour(p.ConfigDir); ok {
			return nil, fmt.Errorf("config directory %s lies in working contour %s: a session starts on an "+
				"account by its name, not on the path of a home", p.ConfigDir, contour)
		}
		return nil, nil
	}
	a := p.Account
	agent, err := agentOf(a.Contour, a.Agent)
	if err != nil {
		return nil, err
	}
	r, err := agent.Guard(a.Name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the home of account %q of contour %s is not found: create the account again",
			a.Name, a.Contour)
	}
	if err != nil {
		return nil, fmt.Errorf("the home of account %q of contour %s was not guarded: %w", a.Name, a.Contour, err)
	}
	home := guarded(agent, a.Name, r)
	p.ConfigDir = home.Dir
	return &home, nil
}
