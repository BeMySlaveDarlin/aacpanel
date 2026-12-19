// Package toolset is the list of tools the panel gives a session over MCP:
// the executor serves them, and the launcher allows the ones marked allowed.
// Both take the list from here, so a tool is added in one place and a
// session is never allowed a tool the server does not have.
//
// A tool lives in the package of what it works on and is added to tools; its
// package does not import the launcher, which reads this list.
package toolset

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"aacpanel/internal/artifact"
	"aacpanel/internal/checklist"
	"aacpanel/internal/collector"
	"aacpanel/internal/contourrules"
	"aacpanel/internal/mcp"
	"aacpanel/internal/observer"
	"aacpanel/internal/plugintools"
	"aacpanel/internal/request"
	"aacpanel/internal/role"
	"aacpanel/internal/session"
	"aacpanel/internal/taskreg"
)

// lead is the server's first sentence to a session: the tools reach the
// person through the panel, and a line of every tool says when to reach for it.
const (
	leadStart = "The person follows this session in the panel, on phone and desk. A blocking question: "
	leadWays  = "a phone call: notify; a file to show: file_send; a long read with questions: brief_publish; a credential: secret_ask; " +
		"a task for their hands: request; another session: send_to_session; a command to watch: observer_start; a time to return: alarm_set."
	lead      = leadStart + "AskUserQuestion; " + leadWays
	codexLead = leadStart + "the client's question tool, or ask in the conversation and end the turn if unavailable; " + leadWays
	agyLead   = leadStart + "ask_question; " + leadWays
)

// WordEnv and WordMax lift claude's default 2048 UTF-16 unit ceiling so long
// roles, checklists and answered briefs keep their standing. The launcher sets
// the variable for every session it hands the panel's tools; a session started
// otherwise keeps the default.
// Claude holds the description of every tool of every server to the same
// ceiling, so the variable lifts those too. The lead and longest standing fit
// within it; the rest remains available to tool descriptions from other servers.
const (
	WordEnv = "CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH"
	WordMax = 7168
)

func tools() []mcp.Tool {
	return append([]mcp.Tool{
		checklist.Tool(checklist.Dir(), time.Now),
		role.Tool(role.Dir(), time.Now),
		contourrules.Tool(session.Here().Panel),
		collector.BriefPublish(collector.BriefSocket(), session.Here().Panel),
		collector.BriefDelete(collector.BriefSocket()),
		collector.Notify(collector.NotifySocket()),
		artifact.Tool(),
		collector.SecretAsk(collector.NotifySocket(), session.Here().Panel),
		request.Tool(session.Here().Panel),
		session.Restart(session.Here()),
		session.Convert(session.Here()),
		session.Move(session.Here()),
		session.Ready(session.Here()),
		session.Close(session.Here()),
		session.Crew(session.Here()),
		session.Answer(session.Here()),
		session.Letter(session.Here()),
		session.Open(session.Here()),
	}, observer.Tools(observer.SocketPath())...)
}

// Guide is built without looking up a binding or calling the panel: a start
// hook must still deliver it when its registry request fails.
func Guide(registry bool) string {
	list := tools()
	if registry {
		list = append(list, taskreg.Tools(session.Here().Panel)...)
	}
	return mcp.Guide(lead, list)
}

// AgyGuide is the guide a Gemini session starts with: its lead and the lines
// of the tools the panel gives agy. Agy keeps a server's instructions in a
// file the model reads only when it opens it, so the guide goes in at start.
func AgyGuide(registry bool) string {
	list := agyTools()
	if registry {
		list = append(list, taskreg.Tools(session.Here().Panel)...)
	}
	return mcp.Guide(agyLead, list)
}

// GuideFor picks the guide by the agent a session runs.
func GuideFor(agy, registry bool) string {
	if agy {
		return AgyGuide(registry)
	}
	return Guide(registry)
}

// Server is the panel's MCP server for the claude bind finds.
func Server(bind mcp.Bind) *mcp.Server {
	srv := &mcp.Server{Lead: lead, Tools: tools(), Bind: bind, StandingOnly: true}
	if bind != nil {
		srv.More = combineMore(
			registryTools(func() string {
				b, e := bind()
				if e != nil {
					return ""
				}
				return b.Place.Dir
			}),
			pluginTools("claude", func() plugintools.LookupRequest {
				b, e := bind()
				if e != nil {
					return plugintools.LookupRequest{}
				}
				return plugintools.LookupRequest{
					Conversation: b.SessionID,
					ConfigDir:    b.Place.ConfigDir,
					CWD:          b.Place.Dir,
				}
			}),
		)
	}
	return srv
}

// codexTools are the tools the panel gives a thread of codex, each bound to
// the thread the call names: its checklist is kept by the thread, its briefs,
// calls and secrets go under it. A restart replaces the thread in its place
// in the tree. Opening a helper is offered
// with the same confirmation as Claude's open; closing one checks its opener.
func codexTools() []mcp.Tool {
	return append([]mcp.Tool{
		checklist.Tool(checklist.Dir(), time.Now),
		role.Tool(role.Dir(), time.Now),
		contourrules.Tool(session.Here().Panel),
		collector.CodexBriefPublish(collector.BriefSocket(), session.Here().Panel),
		collector.BriefDelete(collector.BriefSocket()),
		collector.Notify(collector.NotifySocket()),
		artifact.Tool(),
		collector.SecretAsk(collector.NotifySocket(), session.Here().Panel),
		request.Tool(session.Here().Panel),
		session.CodexRestart(session.Here()),
		session.CodexConvert(session.Here()),
		session.CodexMove(session.Here()),
		session.Ready(session.Here()),
		session.CodexClose(session.Here()),
		session.Crew(session.Here()),
		session.CodexAnswer(session.Here()),
		session.CodexOpen(session.Here()),
		session.CodexLetter(session.Here()),
	}, observer.CodexTools(observer.SocketPath())...)
}

// CodexServer is the panel's MCP server for a codex: caller finds the thread
// each call comes from, since one codex holds many threads. Nothing is known
// of the thread before a call, and the server's word says nothing of it.
func CodexServer(caller func(meta json.RawMessage) (mcp.Binding, error), directory ...string) *mcp.Server {
	dir := ""
	if len(directory) > 0 {
		dir = directory[0]
	}
	return CodexServerFor(caller, "", dir)
}

// CodexServerFor is CodexServer scoped to a codex home for plugin tool lookup.
func CodexServerFor(caller func(meta json.RawMessage) (mcp.Binding, error), codexHome, directory string) *mcp.Server {
	srv := &mcp.Server{Lead: codexLead, Tools: codexTools(),
		Bind: func() (mcp.Binding, error) {
			return mcp.Binding{}, errors.New("a codex thread is known by its call alone")
		},
		Caller: func(meta json.RawMessage) mcp.Bind {
			return func() (mcp.Binding, error) { return caller(meta) }
		},
	}
	if directory != "" || codexHome != "" {
		srv.More = combineMore(
			registryTools(func() string { return directory }),
			pluginTools("codex", func() plugintools.LookupRequest {
				return plugintools.LookupRequest{CodexHome: codexHome, CWD: directory}
			}),
		)
	}
	return srv
}

// agyTools are the tools the panel gives an agy (Gemini) session, each bound
// to the conversation proven by its call's _meta.
func agyTools() []mcp.Tool {
	return append([]mcp.Tool{
		checklist.Tool(checklist.Dir(), time.Now),
		role.Tool(role.Dir(), time.Now),
		contourrules.Tool(session.Here().Panel),
		collector.AgyBriefPublish(collector.BriefSocket(), session.Here().Panel),
		collector.BriefDelete(collector.BriefSocket()),
		collector.Notify(collector.NotifySocket()),
		artifact.Tool(),
		collector.SecretAsk(collector.NotifySocket(), session.Here().Panel),
		request.Tool(session.Here().Panel),
		session.AgyRestart(session.Here()),
		session.AgyConvert(session.Here()),
		session.AgyMove(session.Here()),
		session.Ready(session.Here()),
		session.AgyClose(session.Here()),
		session.Crew(session.Here()),
		session.AgyAnswer(session.Here()),
		session.AgyOpen(session.Here()),
		session.AgyLetter(session.Here()),
	}, observer.AgyTools(observer.SocketPath())...)
}

// AgyServer is the panel's MCP server for an agy process: caller binds each
// call to its conversation using agy's _meta fields.
func AgyServer(caller func(meta json.RawMessage) (mcp.Binding, error), directory ...string) *mcp.Server {
	dir := ""
	if len(directory) > 0 {
		dir = directory[0]
	}
	return AgyServerFor(caller, "", dir)
}

// AgyServerFor is AgyServer scoped to an agy data directory for plugin tool lookup.
func AgyServerFor(caller func(meta json.RawMessage) (mcp.Binding, error), agyHome, directory string) *mcp.Server {
	srv := &mcp.Server{Lead: agyLead, Tools: agyTools(),
		Bind: func() (mcp.Binding, error) {
			return mcp.Binding{}, errors.New("an agy conversation is known by its call alone")
		},
		Caller: func(meta json.RawMessage) mcp.Bind {
			return func() (mcp.Binding, error) { return caller(meta) }
		},
	}
	if directory != "" || agyHome != "" {
		srv.More = combineMore(
			registryTools(func() string { return directory }),
			pluginTools("agy", func() plugintools.LookupRequest {
				return plugintools.LookupRequest{AgyHome: agyHome, CWD: directory}
			}),
		)
	}
	return srv
}

// AgyAllowed are the tools an agy session calls without asking, by their names
// on the server: the same set a claude session is allowed.
func AgyAllowed() []string {
	var out []string
	for _, t := range agyTools() {
		if t.Allowed {
			out = append(out, t.Name)
		}
	}
	return out
}

// Restart is the tool a session restarts itself with. The kit allows it apart
// from the other tools, as Self-restart: a restart with nobody at the screen
// is the person's to permit.
const Restart = session.RestartName

// CodexAllowed are the tools a thread of codex the panel starts calls without
// asking, by their names on the server: the ones a claude session is allowed.
func CodexAllowed() []string {
	var out []string
	for _, t := range codexTools() {
		if t.Allowed {
			out = append(out, t.Name)
		}
	}
	return out
}

// Allowed are the tools the launcher allows a session, by the names claude
// gives them, and the installer allows in claude's settings: the close of a
// session by itself among them, which closes only the session calling it and
// waits out its work, the list, the log and the stop of its observers, which
// touch only what it started, its alarms, which run nothing, and the state of
// the sessions it opened, which it only reads.
func Allowed() []string {
	return Server(nil).Allowed()
}

// Codex starts a server in each thread's directory before it names the thread
// in a tool call. Listing is scoped by that directory; writes still require
// the bound conversation and the service's authoritative project check.
func registryTools(directory func() string) func() []mcp.Tool {
	var once sync.Once
	var tools []mcp.Tool
	return func() []mcp.Tool {
		once.Do(func() {
			dir := directory()
			if dir == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			var out taskreg.Context
			if taskreg.Call(ctx, session.Here().Panel, taskreg.Request{Operation: "project", CWD: dir}, &out) == nil && out.Project.Writer == taskreg.PanelWriter {
				tools = taskreg.Tools(session.Here().Panel)
			}
		})
		return tools
	}
}

// AllowedFor adds registry tools only for a project the panel writes. The
// ordinary list remains the installer's account-wide baseline.
func AllowedFor(directory string) []string {
	out := Allowed()
	for _, tool := range registryTools(func() string { return directory })() {
		if tool.Allowed {
			out = append(out, mcp.Qualified(tool.Name))
		}
	}
	return out
}

func CodexAllowedFor(directory string) []string {
	out := CodexAllowed()
	for _, tool := range registryTools(func() string { return directory })() {
		if tool.Allowed {
			out = append(out, tool.Name)
		}
	}
	return out
}

func AgyAllowedFor(directory string) []string {
	out := AgyAllowed()
	for _, tool := range registryTools(func() string { return directory })() {
		if tool.Allowed {
			out = append(out, tool.Name)
		}
	}
	return out
}

// CodexContourRules returns a handshake helper that fetches active contour rules
// for a Codex thread's home and working directory on MCP initialize. Rules are
// delivered at session start only; live edits reach new sessions or fresh MCP
// initialize handshakes rather than running turns.
func CodexContourRules(panelURL, codexHome, cwd string) func() string {
	return func() string {
		if codexHome == "" && cwd == "" {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		set, err := contourrules.Lookup(ctx, panelURL, contourrules.SessionLookup{
			Agent:     "codex",
			CodexHome: codexHome,
			CWD:       cwd,
		})
		if err != nil {
			return ""
		}
		return contourrules.Format(set.Contour, set.Rules)
	}
}
