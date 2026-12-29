package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"time"

	"aacpanel/internal/mcp"
	"aacpanel/internal/stream"
)

// ReadyPoll is how often a wait for the link asks whether it is connected.
var ReadyPoll = 50 * time.Millisecond

// Begin is what a new thread starts with. A choice left empty is not sent,
// and the config.toml of the home decides it.
type Begin struct {
	CWD      string
	Model    string
	Approval string
	Reviewer string
	Sandbox  string
	// Plan puts the new thread into plan collaboration mode before its first turn.
	Plan bool
	// Effort is the thread's from its start, and goes with the first turn.
	Effort string
	// Message is the first message; without one no turn starts.
	Message string
	// Hold keeps the panel a client of the thread until it closes it.
	// Nothing else holds a thread the panel alone talks to, and the daemon
	// unloads a thread a while after its last client leaves.
	Hold bool
	// Name is given to the thread at its start. Naming writes the thread to
	// the disk — the daemon writes a thread at its first turn or its naming —
	// and codex in a terminal resumes only a thread written there. It is the
	// panel's name, shown as a rename is, until codex calls the thread
	// otherwise.
	Name string
	// Tools is the program of the panel's MCP server the thread gets, beside
	// the servers of its config.toml; empty gives the thread only those. A
	// home whose config.toml names the server already gets the same one.
	Tools string
	// Allowed are the tools of that server the thread calls without asking
	// the person, by their names on the server; any other asks as codex asks
	// before a call of a tool of any server.
	Allowed []string
	// Parent is the session that had the panel start the thread, by its
	// name; empty for a thread a person started.
	Parent string
	Owner  stream.SessionOwner
	// Workspace overrides only this thread's write roots and network policy.
	Workspace bool
	// HomeNetwork leaves a workspace thread's network to config.toml, whose
	// sandbox_workspace_write table codex reads for it; without it Workspace
	// turns the network on.
	HomeNetwork   bool
	WritableRoots []string
}

// HomeSandbox is what config.toml of a home, with the layers of a directory,
// says of the sandbox. Mode is empty where nothing names one. codex answers a
// sandbox_workspace_write table with every key filled in, a key the table
// leaves out at codex's default, so Table says only that the table is there:
// Network is codex's reading of it, off without network_access.
type HomeSandbox struct {
	Mode    string
	Table   bool
	Network bool
	Roots   []string
}

// HomeSandbox reads the sandbox config.toml gives a directory, without
// starting a thread.
func (l *Link) HomeSandbox(ctx context.Context, cwd string) (HomeSandbox, error) {
	c, err := l.client()
	if err != nil {
		return HomeSandbox{}, err
	}
	var out struct {
		Config struct {
			Mode  string `json:"sandbox_mode"`
			Table *struct {
				Network bool     `json:"network_access"`
				Roots   []string `json:"writable_roots"`
			} `json:"sandbox_workspace_write"`
		} `json:"config"`
	}
	if err := within(ctx, c, "config/read", map[string]any{"cwd": cwd}, &out); err != nil {
		return HomeSandbox{}, err
	}
	home := HomeSandbox{Mode: out.Config.Mode}
	if t := out.Config.Table; t != nil {
		home.Table, home.Network, home.Roots = true, t.Network, t.Roots
	}
	return home, nil
}

// toolsConfig is the panel's MCP server as a thread's configuration names
// it, key by key: a key of its own overrides the same key of config.toml and
// leaves the rest of the server as config.toml has it. A tool allowed has its
// approval mode set to approve, which lets a call of it go without a request
// to the person: codex asks before any other call of a tool of a server, and
// under the policy never refuses it, and a checklist that asked before every
// update would not be kept. The mode is set a tool at a time, since the
// letter asks, as it does a claude session.
func toolsConfig(program string, allowed []string) map[string]any {
	server := "mcp_servers." + mcp.ServerName
	out := map[string]any{server + ".command": program, server + ".args": []string{mcp.Flag}}
	for _, tool := range allowed {
		out[server+".tools."+tool+".approval_mode"] = "approve"
	}
	return out
}

// Up says whether the daemon of the home runs: whether its control socket
// takes a connection at all. See Running.
func (l *Link) Up() bool { return Running(l.home) }

// Home is the codex home the link is to.
func (l *Link) Home() string { return l.home }

// Directory is where a live thread works. Session state kept by repository
// uses the daemon's directory, not a path supplied by an action request.
func (l *Link) Directory(threadID string) string { return l.cwdOf(threadID) }

// Ready waits until the link holds a connection to its daemon, dialling at
// once rather than at the next round.
func (l *Link) Ready(ctx context.Context) error {
	for {
		if _, err := l.client(); err == nil {
			return nil
		}
		select {
		case l.wake <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the codex daemon of %s did not take the panel's connection — the executor's log says why", l.home)
		case <-time.After(ReadyPoll):
		}
	}
}

// uncompacted puts into a thread's configuration what keeps codex from
// summarizing the conversation on its own: the panel's context cap restarts a
// session with a handoff, and a summary would come first. Counted over the
// whole context, the limit is held to nine tenths of the window whatever the
// configuration says; counted over what came after the opening instructions it
// is taken as given, and no window is as large as this one. codex still
// summarizes at the very edge of the window, which nothing turns off, and
// /compact by hand works as before.
func uncompacted(config map[string]any) map[string]any {
	if config == nil {
		config = map[string]any{}
	}
	config["model_auto_compact_token_limit"] = 1_000_000_000
	config["model_auto_compact_token_limit_scope"] = "body_after_prefix"
	return config
}

// params carries the same launch overrides into a start and a recovery.
// approvalPolicy "untrusted" is never sent: codex 0.174 rejects it.
func (b Begin) params() map[string]any {
	params := map[string]any{"cwd": b.CWD}
	approval := b.Approval
	if approval == "untrusted" {
		approval = ""
	}
	for key, value := range map[string]string{"model": b.Model, "approvalPolicy": approval, "approvalsReviewer": b.Reviewer, "sandbox": b.Sandbox} {
		if value != "" {
			params[key] = value
		}
	}
	config := uncompacted(nil)
	if b.Workspace {
		if !b.HomeNetwork {
			config["sandbox_workspace_write.network_access"] = true
		}
		if len(b.WritableRoots) > 0 {
			config["sandbox_workspace_write.writable_roots"] = b.WritableRoots
		}
	}
	if b.Effort != "" {
		config["model_reasoning_effort"] = b.Effort
	}
	if b.Tools != "" {
		maps.Copy(config, toolsConfig(b.Tools, b.Allowed))
	}
	params["config"] = config
	return params
}

// ErrFirstMessage marks a thread start whose initial turn/start did not land,
// so callers can retry delivering the opening message or close the thread.
var ErrFirstMessage = errors.New("the first message did not go")

// Start starts a thread in the daemon and, with a first message, its first
// turn. It returns the id of the thread; a first message that did not go is
// an error beside a thread that did start.
func (l *Link) Start(ctx context.Context, b Begin) (string, error) {
	c, err := l.client()
	if err != nil {
		return "", err
	}
	params := b.params()
	l.sub.Lock()
	defer l.sub.Unlock()
	var out struct {
		Thread threadInfo `json:"thread"`
		settingsWire
	}
	if err := within(ctx, c, "thread/start", params, &out); err != nil {
		return "", err
	}
	id := out.Thread.ID
	if id == "" {
		return "", fmt.Errorf("the codex daemon of %s started a thread and did not name it", l.home)
	}
	if b.Owner.Conversation != "" {
		if err := stream.KeepOpened(id, stream.OpenedSession{SessionOwner: b.Owner,
			Session: SessionName(id), SessionID: id, Agent: "codex", Profile: l.contour}); err != nil {
			return id, fmt.Errorf("the thread started, but its opening session was not recorded: %w", err)
		}
	}
	l.seen(out.Thread, time.Now())
	// thread/start makes the caller a client of the thread, and its answer
	// says the settings the thread starts with; a thread starts out of plan
	// mode, which the answer does not say, so a requested plan mode is applied
	// right after thread/start and before the first turn.
	settled := out.read()
	settled.planKnown = true
	if b.Plan {
		model := out.Thread.Model
		if model == "" {
			model = b.Model
		}
		effort := out.Thread.Effort
		if effort == "" {
			effort = b.Effort
		}
		if model != "" {
			planParams := map[string]any{
				"threadId": id,
				"collaborationMode": map[string]any{
					"mode": "plan",
					"settings": map[string]any{
						"model":                  model,
						"reasoning_effort":       nullable(effort),
						"developer_instructions": nil,
					},
				},
			}
			if err := within(ctx, c, "thread/settings/update", planParams, nil); err != nil {
				return id, fmt.Errorf("plan mode was not set on the new thread: %w", err)
			}
			settled.plan = true
		}
	}
	l.set(id, func(t *thread) { t.subscribed, t.settings = true, settled })
	if b.Hold {
		// A helper inheriting the home's model still keeps that choice when
		// a daemon update changes the home's defaults.
		if b.Owner.Conversation != "" {
			if out.Thread.Model != "" {
				b.Model = out.Thread.Model
			}
			if out.Thread.Effort != "" {
				b.Effort = out.Thread.Effort
			}
		}
		l.hold(id, b.params())
	}
	if b.Parent != "" {
		l.adopt(id, b.Parent)
	}
	l.save(id)
	if b.Name != "" {
		if err := within(ctx, c, "thread/name/set", map[string]any{"threadId": id, "name": b.Name}, nil); err != nil {
			return id, fmt.Errorf("the thread was not named, and codex in a terminal cannot resume it: %w", err)
		}
		l.give(id, b.Name)
	}
	if b.Message == "" {
		return id, nil
	}
	turn := map[string]any{"threadId": id, "input": textInput(b.Message)}
	if b.Effort != "" {
		turn["effort"] = b.Effort
	}
	if err := within(ctx, c, "turn/start", turn, nil); err != nil {
		return id, fmt.Errorf("%w: %w", ErrFirstMessage, err)
	}
	l.set(id, func(t *thread) { t.ours = true })
	return id, nil
}

// Resume joins a thread the daemon has on the disk and holds it, as the panel
// holds a thread it started: the daemon loads a thread a client resumes and
// keeps it while the client stays, and nothing else holds a thread the panel
// alone talks to. A thread the panel closed before is its session again, with
// no parent: see disown. It returns the directory the thread runs in. A
// subagent's thread is part of its parent's turn and is not resumed: the panel
// leaves it at once.
func (l *Link) Resume(ctx context.Context, threadID string) (string, error) {
	return l.ResumeIn(ctx, threadID, "")
}

// ResumeIn supplies a new cwd only for a relocated project; an empty directory
// leaves the daemon's saved cwd in force.
func (l *Link) ResumeIn(ctx context.Context, threadID, cwd string) (string, error) {
	return l.ResumeWith(ctx, threadID, cwd, "", "")
}

// ResumeWith resumes a thread and optionally overrides its model and reasoning
// effort for the resumed session.
func (l *Link) ResumeWith(ctx context.Context, threadID, cwd, model, effort string) (string, error) {
	c, err := l.client()
	if err != nil {
		return "", err
	}
	l.sub.Lock()
	defer l.sub.Unlock()
	var out struct {
		Thread threadInfo `json:"thread"`
		settingsWire
	}
	params := map[string]any{"threadId": threadID, "excludeTurns": true}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if model != "" {
		params["model"] = model
	}
	config := uncompacted(nil)
	if effort != "" {
		config["model_reasoning_effort"] = effort
	}
	params["config"] = config
	if err := within(ctx, c, "thread/resume", params, &out); err != nil {
		return "", err
	}
	if out.Thread.ID != threadID {
		return "", fmt.Errorf("the codex daemon of %s resumed thread %q in place of %s", l.home, out.Thread.ID, threadID)
	}
	if out.Thread.Parent != "" {
		_ = within(ctx, c, "thread/unsubscribe", map[string]any{"threadId": threadID}, nil)
		return "", fmt.Errorf("thread %s is a subagent's, part of the turn of thread %s: it is not resumed on its own",
			threadID, out.Thread.Parent)
	}
	l.mu.Lock()
	delete(l.closed, threadID)
	l.mu.Unlock()
	_ = os.Remove(l.closingPath(threadID))
	stream.ClearSuperseded(threadID)
	l.disown(threadID)
	if err := os.Remove(stream.OpenedPath(threadID)); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("the thread's opening session was not cleared: %w", err)
	}
	l.seen(out.Thread, time.Now())
	settled := out.read()
	l.set(threadID, func(t *thread) { t.subscribed, t.settings = true, settled })
	l.hold(threadID, nil)
	l.save(threadID)
	return out.Thread.CWD, nil
}

// Reconnect starts every MCP server of a thread the panel holds anew, as its
// configuration names it now: the panel's own among them, the program it is
// after an update. A thread starts its servers once, when the daemon loads it,
// and nothing else in the protocol starts them again — a reload of the
// configuration restarts only a server whose configuration changed, and an
// update leaves the path of the panel's program as it was. So the thread is
// taken out of the daemon and back in: archived, which unloads it at once
// whoever else follows it, unarchived, and resumed with the panel's server
// beside the servers of its home, as it started. The conversation, the name
// and the goal are on the disk and stay; the permissions a thread started
// with are not, and the settings a resume read just before go back with
// thread/settings/update. tools and allowed name the panel's current server,
// retained for recovery too; empty tools gives the thread the servers of its
// config.toml alone.
//
// What the unload would cut or cross is refused instead: a turn that runs —
// the archive interrupts it — background terminals, which it ends, the agents
// of the thread at work and a goal codex works towards on its own, whose work
// goes on in the thread, and a thread codex has not written to the disk yet,
// which no resume brings back. A thread the panel does not hold is another
// client's, codex's terminal or an app, and the archive would take it out
// from under that client. The price is a turn another client starts in the
// moment between the look and the archive: the archive interrupts it.
func (l *Link) Reconnect(ctx context.Context, threadID, tools string, allowed []string) error {
	c, err := l.client()
	if err != nil {
		return err
	}
	l.sub.Lock()
	defer l.sub.Unlock()
	l.mu.Lock()
	held := l.held[threadID]
	l.mu.Unlock()
	if !held {
		return errors.New("the panel does not hold the thread — another client of the daemon does, codex's " +
			"terminal or an app — and starting its servers anew takes the thread out of the daemon from under it")
	}
	if err := l.unloadable(ctx, c, threadID); err != nil {
		return err
	}
	var before json.RawMessage
	if err := within(ctx, c, "thread/resume", map[string]any{"threadId": threadID, "excludeTurns": true}, &before); err != nil {
		return err
	}
	config := uncompacted(nil)
	if tools != "" {
		maps.Copy(config, toolsConfig(tools, allowed))
	}
	params := map[string]any{"threadId": threadID, "excludeTurns": true, "config": config}
	lost := l.reload(ctx, c, threadID, before, params)
	var unsettled Unsettled
	if lost != nil && !errors.As(lost, &unsettled) {
		return lost
	}
	if err := l.keepHeldTools(threadID, tools, allowed); err != nil {
		return errors.Join(lost, fmt.Errorf("the servers started anew, but their recovery settings were not kept: %w", err))
	}
	return lost
}

func (l *Link) reload(ctx context.Context, c *conn, threadID string, before json.RawMessage, params map[string]any) error {
	l.mu.Lock()
	l.moving[threadID] = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.moving, threadID)
		l.mu.Unlock()
	}()

	id := map[string]any{"threadId": threadID}
	if err := within(ctx, c, "thread/archive", id, nil); err != nil {
		return fmt.Errorf("codex did not take the thread out of the daemon: %w", err)
	}
	if err := within(ctx, c, "thread/unarchive", id, nil); err != nil {
		return fmt.Errorf("the thread went into codex's archive to reload and did not come out: %w "+
			"— it stays there, out of the daemon, until it is unarchived", err)
	}
	var out struct {
		Thread threadInfo `json:"thread"`
		settingsWire
	}
	if err := within(ctx, c, "thread/resume", params, &out); err != nil {
		return fmt.Errorf("the thread is out of the daemon and did not come back in: %w — Resume from the archive "+
			"of the panel brings it back", err)
	}
	if out.Thread.ID != threadID || out.Thread.Parent != "" {
		return fmt.Errorf("the daemon did not reload thread %s as the same session", threadID)
	}
	l.seen(out.Thread, time.Now())
	settled, lost := restore(ctx, c, threadID, before)
	if lost != nil {
		settled = out.read()
	}
	l.set(threadID, func(t *thread) { t.subscribed, t.settings = true, settled })
	l.save(threadID)
	return lost
}

// Unsettled is a reconnect whose servers started anew and whose settings did
// not come back as they were: the thread runs as its config.toml says until
// they are set again.
type Unsettled struct{ Err error }

func (u Unsettled) Error() string {
	return "the settings of the thread did not come back as they were, and it runs as its config.toml says " +
		"until they are set again: " + u.Err.Error()
}

func (u Unsettled) Unwrap() error { return u.Err }

// unloadable says what taking a thread out of the daemon would cut, nil when
// nothing.
func (l *Link) unloadable(ctx context.Context, c *conn, threadID string) error {
	busy := errors.New("a turn runs, and taking the thread out of the daemon interrupts it: start its servers " +
		"anew once the turn is over")
	info, err := read(ctx, c, threadID)
	if err != nil {
		return err
	}
	if info.Status.Type == "active" {
		return busy
	}
	// The status lags behind a turn just started; the list of turns does not.
	_, status, err := lastTurn(ctx, c, threadID)
	switch {
	case unwritten(err):
		return errors.New("codex has not written the thread to its disk yet — its first message does — and a " +
			"thread taken out of the daemon before that does not come back")
	case err != nil:
		return err
	case status == "inProgress":
		return busy
	}
	var goal struct {
		Goal *Goal `json:"goal"`
	}
	err = within(ctx, c, "thread/goal/get", map[string]any{"threadId": threadID}, &goal)
	switch {
	case err != nil && !unknownMethod(err):
		return err
	case goal.Goal != nil && goal.Goal.Status == GoalActive:
		return errors.New("codex works towards the goal of the thread and starts its next turn by itself: pause " +
			"the goal first")
	}
	running, err := processes(ctx, c, threadID)
	switch {
	case err != nil && !unknownMethod(err):
		return err
	case len(running) > 0:
		return fmt.Errorf("%d background terminals of the thread run, and taking the thread out of the daemon "+
			"ends them: stop them first, or wait for them", len(running))
	}
	ids, err := loaded(ctx, c)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id == threadID {
			continue
		}
		agent, err := read(ctx, c, id)
		if err == nil && agent.Parent == threadID && agent.Status.Type == "active" {
			return errors.New("agents of the thread are at work: start its servers anew once they are done")
		}
	}
	return nil
}

// standing is what a thread runs with, as a resume of it says, kept the way
// the daemon said it to be given back the same way.
type standing struct {
	Model    string          `json:"model"`
	Effort   *string         `json:"reasoningEffort"`
	Approval json.RawMessage `json:"approvalPolicy"`
	Reviewer string          `json:"approvalsReviewer"`
	Sandbox  json.RawMessage `json:"sandbox"`
	Profile  *struct {
		ID string `json:"id"`
	} `json:"activePermissionProfile"`
	Collaboration json.RawMessage `json:"collaborationMode"`
	Tier          *string         `json:"serviceTier"`
}

// restore gives a thread back the settings a resume of it read before, and
// returns them as the panel keeps them. The permission profile goes back in
// place of the sandbox, which the daemon takes only one at a time. Plan mode
// goes back with its own words; the default mode is the one a resumed thread
// is in, and naming it again would add its words to the next turn.
func restore(ctx context.Context, c *conn, threadID string, before json.RawMessage) (settings, error) {
	var was standing
	var wire settingsWire
	if err := json.Unmarshal(before, &was); err != nil {
		return settings{}, Unsettled{err}
	}
	if err := json.Unmarshal(before, &wire); err != nil {
		return settings{}, Unsettled{err}
	}
	params := map[string]any{"threadId": threadID}
	if was.Model != "" {
		params["model"] = was.Model
	}
	if was.Effort != nil {
		params["effort"] = *was.Effort
	}
	if len(was.Approval) > 0 && string(was.Approval) != "null" {
		params["approvalPolicy"] = was.Approval
	}
	if was.Reviewer != "" {
		params["approvalsReviewer"] = was.Reviewer
	}
	if was.Profile != nil && was.Profile.ID != "" {
		params["permissions"] = was.Profile.ID
	} else if len(was.Sandbox) > 0 && string(was.Sandbox) != "null" {
		params["sandboxPolicy"] = was.Sandbox
	}
	if wire.Collaboration != nil && wire.Collaboration.Mode != "" && wire.Collaboration.Mode != "default" {
		params["collaborationMode"] = was.Collaboration
	}
	if was.Tier != nil {
		params["serviceTier"] = *was.Tier
	}
	if err := within(ctx, c, "thread/settings/update", params, nil); err != nil {
		return settings{}, Unsettled{experimental(err)}
	}
	return wire.read(), nil
}

// Close lets a thread go: the turn it runs is interrupted, and the panel
// stops holding it and leaves it. The daemon unloads the thread once no
// client is left; its rollout stays, and codex resume brings it back. It
// reports whether a turn was interrupted.
func (l *Link) Close(ctx context.Context, threadID string) (bool, error) {
	c, err := l.client()
	if err != nil {
		return false, err
	}
	l.sub.Lock()
	defer l.sub.Unlock()
	turn, err := interrupt(ctx, c, threadID)
	if err != nil {
		return false, err
	}
	l.unhold(threadID)
	if err := within(ctx, c, "thread/unsubscribe", map[string]any{"threadId": threadID}, nil); err != nil {
		return turn != "", err
	}
	l.mu.Lock()
	l.closed[threadID] = turn
	l.remove(threadID)
	delete(l.boxes, threadID)
	l.keepOutbox(threadID)
	l.mu.Unlock()
	_ = os.Remove(l.closingPath(threadID))
	stream.ClearSuperseded(threadID)
	return turn != "", nil
}

// interrupt stops the turn a thread runs and returns its id, empty when none
// runs.
func interrupt(ctx context.Context, c *conn, threadID string) (string, error) {
	_, err := read(ctx, c, threadID)
	if err != nil {
		return "", err
	}
	// Status can still say idle after turn/start; only the turn list proves
	// that closing will leave no running turn behind.
	turn, err := runningTurn(ctx, c, threadID)
	if err != nil || turn == "" {
		return "", err
	}
	err = within(ctx, c, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turn}, nil)
	// A review runs an inner turn under the root turn the thread lists, and
	// the daemon interrupts only the inner one, naming it in its refusal.
	if m := innerTurn.FindStringSubmatch(errText(err)); m != nil && refused(err) {
		turn = m[1]
		err = within(ctx, c, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turn}, nil)
	}
	if err != nil {
		return "", err
	}
	return turn, nil
}

// innerTurn reads the turn the daemon interrupts out of its refusal of
// another one.
var innerTurn = regexp.MustCompile(`expected active turn id \S+ but found (\S+)`)

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// letGo says a thread the panel closed is no session of its own any more: it
// stays out of the panel until the daemon unloads it, unless another client
// starts a turn in it — the turn interrupted at the close is not that.
func (l *Link) letGo(ctx context.Context, c *conn, id string, active bool) bool {
	l.mu.Lock()
	stopped, closed := l.closed[id]
	l.mu.Unlock()
	if !closed {
		return false
	}
	if !active {
		return true
	}
	if turn, err := runningTurn(ctx, c, id); err != nil || turn == "" || turn == stopped {
		return true
	}
	l.mu.Lock()
	delete(l.closed, id)
	l.mu.Unlock()
	return false
}

func textInput(text string) []any {
	return []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}}
}

// ReadyVersion waits for the new daemon's handshake, rather than mistaking an
// old connection that has not noticed the restart yet for the updated daemon.
func (l *Link) ReadyVersion(ctx context.Context, version string) error {
	for {
		if err := l.Ready(ctx); err != nil {
			return err
		}
		l.mu.Lock()
		got := l.release
		l.mu.Unlock()
		if got == version {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("codex daemon of %s reports %s, expected %s", l.home, got, version)
		case <-time.After(ReadyPoll):
		}
	}
}
