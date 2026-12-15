package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/contours"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

// OpenName is the tool's name on the panel's server: the model calls it
// mcp__aacpanel__session_open.
const OpenName = "session_open"

// OpenInstructions is the tool's line in the server's word to every session
// that has it.
const OpenInstructions = "Use session_open only when asked for a new session or a resumed conversation " +
	"(«открой сессию в …», «подними сессию»); send its task with send_to_session after it opens."

// helperCycle is shared by the three tools so each names the whole channel.
const helperCycle = " Open with agent codex or agy, then send the task with send_to_session: its last message comes back " +
	"as a letter after every turn, including failure or interruption. Reply by letter to continue with the same " +
	"agent; session_close with its name closes it."

// OpenDescription is the tool's own word to the model.
const OpenDescription = openDescription + openRole + helperCycle

// openRole says what the role of the session opened is: its word about which
// work of the repository is its, told to it before its first word.
const openRole = " role, at most 500 characters, is told to the session as its role in its project."

const openDescription = "Opens only on the person's request: another session spends its account's limits. " +
	"Give absolute dir in a mapped project or its worktree; outside the map it is not opened. Optional name " +
	"overrides the map's; a busy name gets a free one. To resume a closed Claude or Gemini (agy) session, give " +
	"resume (id or closed child name); dir is optional (same-project dir forks agy), agent/launch options forbidden. " +
	"Same-project opens sit under the caller. Account and launch come from the map; agent, account, model " +
	"and effort override them. Codex uses on-request + auto_review; sandbox: call, map, config.toml, else " +
	"workspace-write (network, roots, writableRoots, git metadata, Go caches). Gemini (agy) runs on its ACP " +
	"holder, auto mode by default. For an existing session use send_to_session, for a subagent use client agent " +
	"tools. Tell the person the name and account, then send the task: immediately for Codex/agy, after " +
	"Claude appears in send_to_session's list. Check that list before retrying an unknown outcome. Continue " +
	"independent work or end the turn for the report. Reports reach stream, daemon or agy parents and wake sleeping " +
	"ones; tmux or closed parents get none. Long reports arrive as file paths."

// openWait bounds the wait for the panel's answer. The panel answers once the
// claude of the new session is up: the launcher waits a quarter of a minute
// for it, after a check of the permission mode of up to five seconds, and the
// holder of a session on the stream is started, not waited for. The panel
// gives the executor two minutes; a session not up by this wait is coming up
// late or not at all, and which is not known here.
var openWait = time.Minute

// Open is the tool that opens a new session on the host h. It is not allowed:
// a new session starts work in its account and spends its limits, and the
// question claude asks before the call is the person's word to open it.
func Open(h Host) mcp.Tool {
	return mcp.Tool{
		Name:         OpenName,
		Title:        "Open a new session",
		Description:  OpenDescription,
		InputSchema:  openSchema(),
		Instructions: OpenInstructions,
		Call: func(ctx context.Context, bind mcp.Bind, args json.RawMessage) (string, bool) {
			return open(ctx, h, bind, args)
		},
	}
}

// A Codex server is shared by a daemon: a call without a proven thread may
// not open a helper on behalf of an unknown conversation.
func CodexOpen(h Host) mcp.Tool {
	t := Open(h)
	t.Call = func(ctx context.Context, bind mcp.Bind, args json.RawMessage) (string, bool) {
		if _, err := bind(); err != nil {
			return "Nothing was opened: " + err.Error(), true
		}
		return open(ctx, h, bind, args)
	}
	return t
}

// AgyOpen requires each call to prove its conversation through _meta, as
// CodexOpen requires a proven thread.
func AgyOpen(h Host) mcp.Tool {
	return CodexOpen(h)
}

// openSchema takes no first message: words the tool typed into the new
// session would reach its model as its person's. The launch options belong to
// this start alone, leaving the project's launch on the map intact. A resume needs
// no directory, since the conversation goes on where it ran, so the schema
// requires nothing and the call checks that it names dir or resume.
func openSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"dir": map[string]any{"type": "string", "minLength": 1,
				"description": "The absolute directory to open the session in: a project of the map, a directory inside one or a worktree of one. Needed unless resume is given."},
			"name": map[string]any{"type": "string",
				"description": "The name of the new session. Left out, the project's session name from the map, or for resume the name the conversation had; when a live session answers to the name, the panel takes a free one."},
			"resume": map[string]any{"type": "string",
				"description": "The id of a closed Claude or Gemini (agy) conversation, or the name of a closed child opened by this conversation, to go on with instead of a new one. Optional dir in the same project/worktree forks Gemini there. No agent, account, model, effort, sandbox or writableRoots with it."},
			"role": map[string]any{"type": "string", "maxLength": role.MaxText,
				"description": "The role of the new session in its project: which work of the repository is its. " +
					"Left out, a session keeps the role its name has; empty, it clears it."},
			"account": map[string]any{"type": "string",
				"description": "Account to start on, by name: one of the agent's in the project's contour; otherwise the map's binding. Claude keeps it through restarts."},
			"agent": map[string]any{"type": "string", "enum": []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy},
				"description": "The agent to start: claude, codex or agy (Gemini). Left out, the project's agent from the map."},
			"model": map[string]any{"type": "string",
				"description": "Model for this start; otherwise the map's. Claude takes an alias or claude id; agy takes a Gemini id."},
			"effort": map[string]any{"type": "string", "enum": []string{"low", "medium", "high", "xhigh", "max", "ultra"},
				"description": "Effort for this start; otherwise the map's. ultra is Codex only; max is Claude only."},
			"sandbox": map[string]any{"type": "string", "enum": []string{"workspace-write", "read-only"},
				"description": "Codex sandbox for this start; Claude and agy take none."},
			"writableRoots": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Extra absolute host directories writable by this Codex helper; only with workspace-write."},
		},
		"additionalProperties": false,
	}
}

// open asks the panel to open or resume a session.
func open(ctx context.Context, h Host, bind mcp.Bind, raw json.RawMessage) (string, bool) {
	var args struct {
		Dir     string  `json:"dir"`
		Name    string  `json:"name"`
		Agent   string  `json:"agent"`
		Resume  string  `json:"resume"`
		Role    *string `json:"role"`
		Account string  `json:"account"`
		action.CodexLaunch
	}
	if len(raw) > 0 {
		read := json.NewDecoder(bytes.NewReader(raw))
		read.DisallowUnknownFields()
		if err := read.Decode(&args); err != nil {
			return "Nothing was opened: the arguments are not the tool's (" + err.Error() + ").", true
		}
	}
	// The options are checked here only for an agent the call names: left
	// out, the agent is the map's, and the panel checks them for it.
	var invalid error
	switch args.Agent {
	case schema.AgentCodex:
		invalid = args.CodexLaunch.Validate()
	case schema.AgentClaude:
		invalid = schema.CheckClaudeStart(args.CodexLaunch)
	case schema.AgentAgy:
		invalid = schema.CheckAgyStart(args.CodexLaunch)
	}
	if invalid != nil {
		return "Nothing was opened: " + invalid.Error() + ".", true
	}
	if args.Role != nil {
		text, err := role.Clean(*args.Role)
		if err != nil {
			return "Nothing was opened: " + err.Error() + ".", true
		}
		args.Role = &text
	}
	hasLaunch := args.Model != "" || args.Effort != "" || args.Sandbox != "" || args.WritableRoots != nil
	kind := action.SessionOpen
	resolvedResume := args.Resume
	resolvedAgent := ""
	resolvedProfile := ""
	resolvedByName := false
	if args.Resume != "" {
		if args.Agent != "" || args.Account != "" || hasLaunch {
			return "Nothing was opened: resume goes on with a closed conversation as the map launches it; agent, " +
				"account, model, effort, sandbox and writableRoots are for a new session.", true
		}
		kind = action.SessionResume
		probe := action.Request{ID: "open", Kind: kind, Target: "open", Resume: args.Resume}
		if err := probe.Validate(); err != nil {
			rec, rerr := resolveClosedChild(ctx, bind, args.Resume)
			if rerr != nil {
				return "Nothing was opened: " + rerr.Error(), true
			}
			resolvedResume = rec.SessionID
			resolvedAgent = rec.Agent
			resolvedProfile = rec.Profile
			resolvedByName = true
		}
	} else if args.Dir == "" {
		return "Nothing was opened: name dir, the directory of a project of the map to open a session in, or " +
			"resume, the conversation to go on with.", true
	}
	if args.Dir != "" && !filepath.IsAbs(args.Dir) {
		return fmt.Sprintf("Nothing was opened: dir %q is not an absolute directory — name the directory of a "+
			"project of the map.", args.Dir), true
	}
	resumeTarget := args.Name
	if kind == action.SessionResume && resumeTarget == "" && resolvedByName {
		resumeTarget = args.Resume
	}
	if resumeTarget != "" {
		at := args.Dir
		if at == "" {
			at = "/"
		}
		req := action.Request{ID: "open", Kind: action.SessionOpen, Target: resumeTarget,
			Project: &action.Project{Path: at, Session: resumeTarget}}
		if err := req.Validate(); err != nil {
			return "Nothing was opened: " + err.Error() + ".", true
		}
	}
	if args.Agent != "" && args.Agent != schema.AgentClaude && args.Agent != schema.AgentCodex && args.Agent != schema.AgentAgy {
		return fmt.Sprintf("Nothing was opened: agent %q is not %s, %s or %s.", args.Agent, schema.AgentClaude,
			schema.AgentCodex, schema.AgentAgy), true
	}
	params := map[string]any{}
	if args.Dir != "" {
		params["path"] = args.Dir
	}
	// The name goes along even when empty: empty, the session comes back under
	// the name the conversation had.
	if kind == action.SessionResume {
		params["session"], params["name"] = resolvedResume, resumeTarget
		if resolvedByName && resolvedAgent == schema.AgentAgy {
			params["agent"] = action.ResumeAgy
			if resolvedProfile != "" {
				params["contour"] = resolvedProfile
			}
		}
	}
	if args.Agent != "" {
		params["agent"] = args.Agent
	}
	if args.Account != "" {
		params["account"] = args.Account
	}
	if args.Role != nil {
		params["role"] = *args.Role
	}
	if parent := callerName(bind); parent != "" {
		params["parent"] = parent
		if b, err := bind(); err == nil && b.SessionID != "" {
			params["openedBy"] = b.SessionID
		}
	}
	// The options travel under codex for either agent: the panel reads them
	// for the agent that starts.
	if hasLaunch {
		params["codex"] = args.CodexLaunch
	}
	got, err := h.act(ctx, string(kind), resumeTarget, params, openWait)
	switch {
	case err != nil:
		return "Nothing was opened: " + err.Error() + ".", true
	case got.Late:
		return "The panel did not answer within " + openWait.String() + ": whether the session came up is not " +
			"known. Do not open it again blindly — look for it in the list of send_to_session in a minute.", true
	case !got.Taken:
		return "Nothing was opened: " + got.Said, true
	}
	what := "opened a session in " + args.Dir
	if kind == action.SessionResume {
		if resolvedByName {
			what = fmt.Sprintf("resumed child %s (conversation %s)", args.Resume, resolvedResume)
		} else {
			what = "resumed conversation " + resolvedResume
		}
	}
	return "The panel " + what + ", account " + orUnknown(got.Contour) + ": " + got.Said +
		". Tell the person its name and account. A Codex or Gemini (agy) session can take send_to_session immediately; " +
		"for Claude wait until it shows in that tool's list. Reports go only to the opening conversation, while it lives " +
		"on the Claude stream, in a Codex daemon or in an agy holder; tmux and gone parents get none." + helperCycle, false
}

// callerName is the name of the session that calls the tool, the parent the
// new session is shown under in the panel while the two are of one project of
// the map, which the panel decides, since the map is there. A caller whose
// place is not known, one started without a name and one whose name the panel
// would not take as a session's open the session all the same, with no
// parent: where the new one stands in a list is no reason to refuse the open.
func callerName(bind mcp.Bind) string {
	if bind == nil {
		return ""
	}
	b, err := bind()
	if err != nil || b.Name == "" {
		return ""
	}
	probe := action.Request{ID: "open", Kind: action.SessionOpen, Target: "open",
		Project: &action.Project{Path: "/", Session: "open", Parent: b.Name}}
	if probe.Validate() != nil {
		return ""
	}
	return b.Name
}

// resolveClosedChild finds the newest root conversation opened by the calling
// conversation under childName in stream.OpenedSessions. Subagent records are
// skipped so resuming a child by name never lands on an agy subagent.
func resolveClosedChild(ctx context.Context, bind mcp.Bind, childName string) (stream.OpenedSession, error) {
	childName = strings.TrimSpace(childName)
	if childName == "" || bind == nil {
		return stream.OpenedSession{}, fmt.Errorf("the conversation id does not look like a uuid.")
	}
	b, err := bind()
	if err != nil || b.SessionID == "" {
		return stream.OpenedSession{}, fmt.Errorf("the conversation id does not look like a uuid.")
	}
	records, err := stream.OpenedSessions()
	if err != nil {
		return stream.OpenedSession{}, fmt.Errorf("could not read child opening records: %w.", err)
	}
	var matches []stream.OpenedSession
	for _, rec := range records {
		if rec.Conversation != b.SessionID || rec.Session != childName ||
			rec.SessionID == "" || rec.SessionID == b.SessionID || !validResumeID(rec.SessionID) {
			continue
		}
		matches = append(matches, rec)
	}
	if len(matches) == 0 {
		return stream.OpenedSession{}, fmt.Errorf("%q does not look like a conversation uuid and matches no child opened by this conversation.", childName)
	}
	slices.SortStableFunc(matches, func(a, b stream.OpenedSession) int {
		ta, tb := openedRecordTime(a), openedRecordTime(b)
		if ta != tb {
			return cmp.Compare(tb, ta)
		}
		return strings.Compare(b.SessionID, a.SessionID)
	})
	seen := make(map[string]bool, len(matches))
	var firstSubagent *agy.SubagentError
	for _, rec := range matches {
		if seen[rec.SessionID] {
			continue
		}
		seen[rec.SessionID] = true
		if rec.Agent == schema.AgentCodex {
			return stream.OpenedSession{}, fmt.Errorf("child %q ran as a Codex thread (%s): session_open resumes only Claude or Gemini (agy) conversations.", childName, rec.SessionID)
		}
		if rec.Agent == schema.AgentAgy || rec.Agent == "" {
			lin, lerr := agy.LookupLineageInHomes(ctx, agyHomesFor(rec.Profile, b), rec.SessionID)
			if lerr != nil {
				return stream.OpenedSession{}, fmt.Errorf("could not verify child %q conversation %s: %w.", childName, rec.SessionID, lerr)
			}
			if lin.IsSubagent() {
				if firstSubagent == nil {
					firstSubagent = &agy.SubagentError{
						Conversation: rec.SessionID,
						AgentName:    lin.AgentName,
						Root:         lin.Root,
					}
				}
				continue
			}
		}
		return rec, nil
	}
	return stream.OpenedSession{}, fmt.Errorf("child %q has no root conversation recorded (%w).", childName, firstSubagent)
}

func validResumeID(id string) bool {
	if id == "" {
		return false
	}
	probe := action.Request{ID: "open", Kind: action.SessionResume, Target: "open", Resume: id}
	return probe.Validate() == nil
}

func openedRecordTime(rec stream.OpenedSession) int64 {
	if rec.OpenedAt > 0 {
		return rec.OpenedAt
	}
	return stream.OpenedModTime(rec.Key)
}

func agyHomesFor(profile string, b mcp.Binding) []string {
	homes := contours.AgyHomes()
	var out []string
	if profile != "" {
		for _, h := range homes {
			if h.Contour == profile {
				out = append(out, h.Dir)
			}
		}
	}
	if b.Agy && b.Place.ConfigDir != "" {
		out = append(out, b.Place.ConfigDir)
	}
	for _, h := range homes {
		out = append(out, h.Dir)
	}
	return out
}
