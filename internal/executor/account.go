package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/accounttoken"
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
// panel into shared/ first — into the home itself for agy, whose accounts
// share nothing — as the installer wires the contours the host lists, and
// gives a claude home the panel's server.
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
		if err == nil && req.Account.Auth == action.AuthToken {
			err = tokenless(req.Account.Contour, req.Target)
		}
	case action.AccountGuard:
		r, err = agent.Guard(req.Target)
	default:
		stop := stopClaudeHome
		switch agent.Name {
		case schema.AgentCodex:
			stop = stopCodexHome
		case schema.AgentAgy:
			stop = stopAgyHome
		}
		if err := stop(ctx, agent.Account(req.Target)); err != nil {
			return "", err
		}
		if agent.Name == accounttoken.Agent {
			if err := dropToken(req.Account.Contour, req.Target); err != nil {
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
	switch {
	case missing:
	case agent.Name == schema.AgentAgy:
		// agy signs in on the host and in no home: every home has the
		// sign-in the last poll of agy's quota found.
		home.SignedIn, _ = AgySignIn()
	default:
		home.SignedIn, home.Who = contourhome.SignIn(agent.Name, home.Dir)
	}
	raw, err := json.Marshal(home)
	return string(raw), err
}

// stopCodexHome stops the daemon of codex on the home of an account the map
// lets go, and the updater codex sets beside it. The executor starts the
// daemon in a unit of its own, which outlives the executor and the session
// that asked for it, and nothing else stops it: left running, it writes into
// a home no account stands for. A daemon that holds threads stays, and the
// account with it, the refusal saying whether to close sessions or to wait;
// so does a home that processes of codex nobody could read may run on.
func stopCodexHome(ctx context.Context, home string) error {
	if codex.Stopped(home) {
		return nil
	}
	bin, err := codexBin()
	if err != nil && codex.Running(home) {
		return action.HomeBusyError("the account stays: codex runs a daemon on its home, and " + err.Error())
	}
	err = codex.StopDaemon(ctx, bin, home)
	var busy *codex.BusyError
	var left *codex.LeftError
	var unread *codex.UnreadError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &unread):
		// Nothing was told to stop: what is not known is whether anything runs.
		return action.HomeBusyError("the account stays: it cannot be told whether the codex processes " +
			unread.Processes() + " run on it, the executor's journal says why")
	case errors.As(err, &busy) && len(busy.Threads) > 0:
		also := ""
		if len(busy.Closed) > 0 {
			also = " (codex also holds " + strings.Join(busy.Closed, ", ") + ", closed a moment ago, for a few minutes more)"
		}
		return action.HomeBusyError("the account stays: its codex sessions " + strings.Join(busy.Threads, ", ") +
			" run on it — close them, then delete the account again" + also)
	case errors.As(err, &busy):
		return action.HomeBusyError("the account stays for now: codex still holds " + strings.Join(busy.Closed, ", ") +
			", closed a moment ago, and lets go within a few minutes — delete the account again then")
	case errors.As(err, &left):
		return action.HomeBusyError("the account stays: " + left.Error() + " — stop them, then delete the account again")
	}
	return action.HomeBusyError("the account stays: the codex daemon on its home did not stop: " + err.Error())
}

// How long the background service of a claude home has to go once told to
// stop, and how often it is looked at.
var (
	claudeStopWait = 30 * time.Second
	claudeStopPoll = 200 * time.Millisecond
)

// stopClaudeHome lets the home of a claude account go: not while a session
// runs on it — on the stream, in a terminal or in the background — and then
// with its background service stopped the way claude stops one,
// `claude daemon stop --any` under the home. The service outlives the
// sessions it ran, keeps its records in the home and would start them again
// on an account the map no longer has.
func stopClaudeHome(ctx context.Context, home string) error {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil
	}
	// A host with no directory of live sessions at all has no session.
	all, err := allLiveSessions()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return action.HomeBusyError("the account stays: " + err.Error())
	}
	// A session nothing placed may run on any account that shares its
	// directory: unknown is not free.
	sessions, _ := filepath.EvalSymlinks(filepath.Join(home, "sessions"))
	var names, unplaced []string
	for _, s := range all {
		if s.Unplaced {
			if at, err := filepath.EvalSymlinks(filepath.Join(s.Config, "sessions")); err == nil && at == sessions {
				unplaced = append(unplaced, s.Name)
			}
			continue
		}
		if at, err := filepath.EvalSymlinks(s.Config); err == nil && at == real {
			names = append(names, s.Name)
		}
	}
	var why []string
	if len(names) > 0 {
		why = append(why, "its sessions "+strings.Join(names, ", ")+" run on it")
	}
	if len(unplaced) > 0 {
		why = append(why, "it cannot be told which account the sessions "+strings.Join(unplaced, ", ")+
			" run on, the executor's journal says why")
	}
	if len(why) > 0 {
		return action.HomeBusyError("the account stays: " + strings.Join(why, ", and ") +
			" — close them, then delete the account again")
	}
	pid := claudeDaemon(home)
	if pid == 0 {
		return nil
	}
	bin, err := backgroundClaude()
	if err != nil {
		return action.HomeBusyError("the account stays: claude's background service runs on its home, and " + err.Error())
	}
	cmd := exec.CommandContext(ctx, bin, "daemon", "stop", "--any")
	cmd.Env = append(cleanEnv(os.Environ()), "CLAUDE_CONFIG_DIR="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		return action.HomeBusyError(fmt.Sprintf("the account stays: claude's background service on its home did not stop: %v: %s",
			err, shortenLines(strings.TrimSpace(string(out)))))
	}
	deadline := time.Now().Add(claudeStopWait)
	for claudeDaemon(home) == pid {
		if time.Now().After(deadline) {
			return action.HomeBusyError(fmt.Sprintf("the account stays: claude's background service on its home, pid %d, "+
				"is still there %s after the stop — stop it, then delete the account again", pid, claudeStopWait))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(claudeStopPoll):
		}
	}
	return nil
}

// claudeDaemon is the process of the background service of a claude home
// while it lives, zero when none does: the service writes its own pid into
// the roster it keeps in the home, a file of the account's own.
func claudeDaemon(home string) int {
	raw, err := os.ReadFile(filepath.Join(home, "daemon", "roster.json"))
	if err != nil {
		return 0
	}
	var roster struct {
		SupervisorPID int `json:"supervisorPid"`
	}
	if json.Unmarshal(raw, &roster) != nil || roster.SupervisorPID <= 0 {
		return 0
	}
	if _, alive := procStart(roster.SupervisorPID); !alive {
		return 0
	}
	return roster.SupervisorPID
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

// tokenKept refuses a start on an account the map says runs on its token
// while the host has no token of it to start on. The host's mark decides what
// an account runs on; the map's word is the check that a mark that went
// missing is not read as the sign-in of the home.
func tokenKept(a action.AccountRef) error {
	_, on, err := accounttoken.Of(a.Contour, a.Name)
	switch {
	case err != nil:
		return err
	case a.Auth == action.AuthToken && !on:
		return fmt.Errorf("%w: the map says account %s of contour %s runs on its token, and the host keeps no "+
			"token of it — put one on the Accounts screen", accounttoken.ErrMissing, a.Name, a.Contour)
	}
	return nil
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
	if err := tokenKept(*a); err != nil {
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
