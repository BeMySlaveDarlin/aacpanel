package checklist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/internal/mcp"
)

// ToolName is the tool's name on the panel's server: the model calls it
// mcp__aacpanel__checklist.
const ToolName = "checklist"

// Instructions is the tool's line in the server's word to every session that
// has it.
const Instructions = "For work with several steps, use checklist before starting; update the whole list " +
	"as steps start, finish or change, and before the report."

// Description is the tool's own word to the model.
const Description = "Keeps this session's work visible in the panel on the person's phone and desk. " +
	"Call without items to read it; with items, send the whole list in order, at most 40 steps of 200 characters " +
	"each. Every step has text and status: pending, active (one at a time), done, or dropped (kept for the record). " +
	"An empty items list clears it. note is optional, at most 300 characters, for what the work waits on. " +
	"Read an existing checklist before replacing it; send one before work with several steps, update it as " +
	"steps start, finish or change, and reconcile it before reporting. The person can also edit the checklist " +
	"from the panel: if a call returns that they changed it, keep their changes, apply yours and send the list " +
	"again. Continue work after the call; it asks " +
	"nothing of the person. A question or a one-step task needs none. A checklist records work, not a request " +
	"for an answer: use the client's question tool for that. It outlives this session's restart; other sessions " +
	"keep their own. Only the main conversation calls it, never its subagents."

// Tool is the checklist tool of the panel's server, keeping the checklists in
// dir with the times now gives. It is allowed: a list of steps that asked the
// person before every update would not be kept.
func Tool(dir string, now func() time.Time) mcp.Tool {
	return mcp.Tool{
		Name:         ToolName,
		Title:        "Checklist",
		Description:  Description,
		InputSchema:  InputSchema(),
		Instructions: Instructions,
		Standing:     func(b mcp.Binding) string { return standing(Adopt(dir, b)) },
		Allowed:      true,
		Call: func(_ context.Context, bind mcp.Bind, args json.RawMessage) (string, bool) {
			return call(dir, now, bind, args)
		},
	}
}

// standingStep bounds the step the instructions quote: they stand in the
// system prompt of the whole session.
const standingStep = 60

// standing is what the instructions add when the session already has a
// checklist: a session started again under its name — afresh or going on
// with its conversation — learns of it before its first word, since the
// person sees it all along. It says how far the checklist got and the step it
// stands at, and how to read the rest; the length is bounded whatever the
// checklist holds.
func standing(p *Checklist) string {
	if p == nil || len(p.Items) == 0 {
		return ""
	}
	finished, at := progress(p)
	var b strings.Builder
	fmt.Fprintf(&b, "This session already has a checklist (last sent %s): %d of %d steps finished",
		p.At, finished, len(p.Items))
	switch {
	case at == nil:
		b.WriteString(", nothing left to do")
	case at.Status == Active:
		fmt.Fprintf(&b, ", the current step: “%s”", clip(at.Text, standingStep))
	default:
		fmt.Fprintf(&b, ", the next step: “%s”", clip(at.Text, standingStep))
	}
	b.WriteString(". The person sees it as it is. To go on with it, call the tool without items to read it " +
		"whole; if it no longer applies, clear it with an empty list.")
	return b.String()
}

// progress counts the steps finished — done or dropped — and finds the step
// the checklist stands at: the one at work, or else the first still to do.
func progress(p *Checklist) (int, *Item) {
	finished := 0
	var active, next *Item
	for i := range p.Items {
		switch p.Items[i].Status {
		case Done, Dropped:
			finished++
		case Active:
			if active == nil {
				active = &p.Items[i]
			}
		case Pending:
			if next == nil {
				next = &p.Items[i]
			}
		}
	}
	if active != nil {
		return finished, active
	}
	return finished, next
}

func clip(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes-1]) + "…"
}

// InputSchema is what the tool takes, as JSON Schema.
func InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"items": map[string]any{
				"type":        "array",
				"description": "Every step of the checklist, in order. Left out, the call reads the checklist and changes nothing.",
				"maxItems":    MaxItems,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"text":   map[string]any{"type": "string", "minLength": 1, "maxLength": MaxText, "description": "The step, in a few words."},
						"status": map[string]any{"type": "string", "enum": Statuses},
					},
					"required":             []string{"text", "status"},
					"additionalProperties": false,
				},
			},
			"note": map[string]any{"type": "string", "maxLength": MaxNote, "description": "One short line about the checklist as a whole."},
		},
		"additionalProperties": false,
	}
}

// call runs the tool on the checklist of the session of the claude, found anew
// on every call: a call without items reads the checklist, one with them
// keeps it.
func call(dir string, now func() time.Time, bind mcp.Bind, raw json.RawMessage) (string, bool) {
	var args struct {
		Items []Item `json:"items"`
		Note  string `json:"note"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return "The checklist was not kept: the arguments are not the checklist's (" + err.Error() + ").", true
		}
	}
	b, err := bind()
	if err != nil {
		if args.Items == nil {
			return "The checklist was not read: " + err.Error(), true
		}
		return "The checklist was not kept: " + err.Error(), true
	}
	// A checklist left for the session in a file keyed otherwise is taken over
	// before anything else: a step sent again keeps the time it had there.
	if args.Items == nil {
		current, edited, err := ReadAndClearEdited(dir, b)
		if err != nil {
			return "The checklist was not read: " + err.Error(), true
		}
		if edited {
			if current == nil || len(current.Items) == 0 {
				return "The person cleared the checklist since you last read it.", false
			}
			return "The person changed the checklist since you last read it.\n" + listing(current), false
		}
		return listing(current), false
	}
	kept, err := Keep(dir, b, args.Items, args.Note, now())
	if err != nil {
		var editedErr EditedError
		if errors.As(err, &editedErr) {
			if editedErr.Current == nil || len(editedErr.Current.Items) == 0 {
				return "The checklist was not kept: the person cleared it since your last update. Send again only what is still to do.", true
			}
			return "The checklist was not kept: the person changed it since your last update. Keep their changes, apply yours and send the list again.\n" + listing(editedErr.Current), true
		}
		var refused Refusal
		if errors.As(err, &refused) {
			return "The checklist was not kept: " + refused.Why + ".", true
		}
		return "The checklist was not kept: " + err.Error(), true
	}
	return summary(kept), false
}

// summary is what the model hears back: short, since it is read on every
// update of the checklist.
func summary(p *Checklist) string {
	if p == nil {
		return "The checklist is cleared."
	}
	finished, _ := progress(p)
	return fmt.Sprintf("The checklist is kept: %d of %d steps finished.", finished, len(p.Items))
}

// listing is the checklist read whole, for a call without items: a session that
// goes on with a checklist it did not send sends the list back with its own
// changes, and needs the steps as they stand to do it.
func listing(p *Checklist) string {
	if p == nil || len(p.Items) == 0 {
		return "This session has no checklist."
	}
	finished, _ := progress(p)
	var b strings.Builder
	fmt.Fprintf(&b, "The checklist, last sent %s: %d of %d steps finished.", p.At, finished, len(p.Items))
	for i, it := range p.Items {
		fmt.Fprintf(&b, "\n%d. [%s] %s", i+1, it.Status, it.Text)
	}
	if p.Note != "" {
		b.WriteString("\nNote: " + p.Note)
	}
	return b.String()
}
