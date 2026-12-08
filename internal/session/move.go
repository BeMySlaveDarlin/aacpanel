package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"aacpanel/internal/action"
	"aacpanel/internal/mcp"
)

// MoveName is the tool's name on the panel's MCP server: the model calls it
// mcp__aacpanel__session_move.
const MoveName = "session_move"

// MoveInstructions is the tool's single-line entry in the server's guide.
const MoveInstructions = "Use session_move to move a live Gemini (agy) session — this session or a child from session_open — " +
	"to another directory or git worktree of the same project."

// MoveDescription describes the tool to the model.
const MoveDescription = "Moves a live Gemini (agy) ACP session — this session, or a child this conversation opened through " +
	"session_open — to another directory or git worktree of the same mapped project via ACP session/fork, preserving " +
	"conversation history, name, role, checklist, contour, account, parent link and child ownership. " +
	"Give absolute dir inside the same mapped project or one of its worktrees; directories outside the map, in another " +
	"project, missing, or identical to the current directory are refused without touching the session. " +
	"Without name it moves only this session and requires intent (at most 500 characters to continue with in the new " +
	"directory); after an accepted self-move, end the turn and do nothing more while the old holder closes at the end " +
	"of the turn. With name it moves only a child opened by this conversation (verified against the host's opening " +
	"record); intent is optional because this session stays alive to send work with send_to_session. " +
	"Does not move Claude Code (use EnterWorktree) or Codex sessions. Active agents, workflows, background commands " +
	"or observers block the move; anyway: true overrides that wait only on the person's word. An in-flight child turn " +
	"is never aborted."

// moveWait bounds the wait for the panel's answer. Moving opens the forked
// holder in the target directory before closing the old one, so it waits as
// long as session_open rather than returning early while fork is still running.
var moveWait = openWait

// Move is the MCP tool that moves a live Gemini (agy) session — itself or a
// child opened by this conversation — to another directory of the same project.
func Move(h Host) mcp.Tool {
	return mcp.Tool{
		Name:         MoveName,
		Title:        "Move a Gemini session to another directory",
		Description:  MoveDescription,
		InputSchema:  moveSchema(),
		Instructions: MoveInstructions,
		Allowed:      true,
		Call: func(ctx context.Context, bind mcp.Bind, raw json.RawMessage) (string, bool) {
			return move(ctx, h, bind, raw)
		},
	}
}

// CodexMove is the same move tool exposed to Codex threads (for moving Gemini
// children opened via session_open).
func CodexMove(h Host) mcp.Tool {
	return Move(h)
}

// AgyMove is the same move tool exposed to Gemini (agy) sessions.
func AgyMove(h Host) mcp.Tool {
	return Move(h)
}

func moveSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"dir": map[string]any{
				"type":        "string",
				"minLength":   1,
				"description": "Absolute target directory inside the same mapped project or one of its git worktrees.",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "A Gemini child opened by this conversation through session_open; omitted moves this session.",
			},
			"intent": map[string]any{
				"type":        "string",
				"minLength":   1,
				"maxLength":   action.IntentMax,
				"description": "First message for the moved session in the new directory (what to continue with). Required when moving this session; optional when moving a child.",
			},
			"anyway": map[string]any{
				"type":        "boolean",
				"description": "Move even with agents, workflows, background commands or observers at work; they end. Only on the person's word.",
			},
		},
		"required":             []string{"dir"},
		"additionalProperties": false,
	}
}

func move(ctx context.Context, h Host, bind mcp.Bind, raw json.RawMessage) (string, bool) {
	var args struct {
		Dir    string `json:"dir"`
		Name   string `json:"name"`
		Intent string `json:"intent"`
		Anyway bool   `json:"anyway"`
	}
	if len(raw) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&args); err != nil {
			return "Nothing was moved: the arguments are not the tool's (" + err.Error() + ").", true
		}
		if d.Decode(new(json.RawMessage)) != io.EOF {
			return "Nothing was moved: the arguments contain more than one value.", true
		}
	}
	if strings.TrimSpace(args.Dir) == "" {
		return "Nothing was moved: dir is required — name an absolute directory inside the same mapped project or its worktree.", true
	}
	if !filepath.IsAbs(args.Dir) {
		return fmt.Sprintf("Nothing was moved: dir %q is not an absolute directory.", args.Dir), true
	}
	b, err := bind()
	if err != nil {
		return "Nothing was moved: " + err.Error(), true
	}
	if b.SessionID == "" {
		return "Nothing was moved: the conversation of this session is not known yet. Call again in a moment.", true
	}
	if args.Name != "" {
		if err := action.ValidParent(args.Name); err != nil {
			return "Nothing was moved: " + err.Error(), true
		}
		if b.Name != "" && args.Name == b.Name {
			return "Nothing was moved: session " + args.Name + " is this session; omit name to move it.", true
		}
		if args.Intent != "" {
			if err := action.RestartIntent(args.Intent); err != nil {
				return "Nothing was moved: " + err.Error() + ".", true
			}
		}
		if !args.Anyway {
			if snap, err := h.read(); err == nil {
				for _, row := range snap.Sessions {
					if rowMatchesName(row, args.Name) && row.SessionID != "" {
						if w := h.atWork(row.SessionID, freshWait); w.any() {
							return waitLine(w, "move", "moved"), true
						}
					}
				}
			}
		}
		// Send conversation alongside caller so an older service that ignores
		// caller sees a target/conversation mismatch and refuses instead of
		// moving an arbitrary session by name.
		params := map[string]any{
			"caller":       b.SessionID,
			"conversation": b.SessionID,
			"dir":          args.Dir,
		}
		if args.Intent != "" {
			params["intent"] = args.Intent
		}
		if args.Anyway {
			params["anyway"] = true
		}
		got, err := h.act(ctx, string(action.SessionMove), args.Name, params, moveWait)
		switch {
		case err != nil:
			return "Nothing was moved: " + err.Error() + ".", true
		case got.Late:
			return "The panel did not confirm the move of child " + args.Name + " within " + moveWait.String() +
				": check crew_status before retrying.", true
		case !got.Taken:
			return "The panel did not move child " + args.Name + ": " + got.Said, true
		default:
			return "The panel moved child " + args.Name + " to " + args.Dir + ": " + got.Said +
				". This session can continue; reports from the moved child keep arriving by letter, and send_to_session reaches it under the same name.", false
		}
	}

	if b.Codex {
		return "Nothing was moved: session_move moves only Gemini (agy) sessions; pass name to move a Gemini child opened through session_open.", true
	}
	if !b.Agy {
		return "Nothing was moved: session_move moves only Gemini (agy) sessions; use EnterWorktree to move a Claude Code session to a worktree, or pass name to move a Gemini child opened through session_open.", true
	}
	if strings.TrimSpace(args.Intent) == "" {
		return "Nothing was moved: moving this session requires intent — a short message to yourself about what to continue with in the new directory; without it the moved session would sit idle.", true
	}
	if err := action.RestartIntent(args.Intent); err != nil {
		return "Nothing was moved: " + err.Error() + ".", true
	}
	if !args.Anyway {
		if w := h.atWork(b.SessionID, freshWait); w.any() {
			return waitLine(w, "move", "moved"), true
		}
	}
	params := map[string]any{
		"conversation": b.SessionID,
		"dir":          args.Dir,
		"intent":       args.Intent,
	}
	if args.Anyway {
		params["anyway"] = true
	}
	got, err := h.act(ctx, string(action.SessionMove), "", params, moveWait)
	switch {
	case err != nil:
		return "Nothing was moved: " + err.Error() + ".", true
	case got.Late:
		return "The panel did not confirm the move within " + moveWait.String() +
			": check before retrying.", true
	case !got.Taken:
		return "The panel did not move this session: " + got.Said, true
	default:
		return "The panel moved this session to " + args.Dir + ": " + got.Said +
			". End the turn now and do nothing more in it; the moved session continues in the new directory with your intent.", false
	}
}
