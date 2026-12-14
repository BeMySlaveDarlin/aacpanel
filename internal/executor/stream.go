package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/stream"
)

// A session on the stream is answered with structure: a message is a line
// the holder writes, a question and a permission are requests with an id, and
// nothing is typed or read off a screen. The actions over it are the same
// actions over a terminal; what differs is only how they reach claude.

const (
	// What the model reads when a person refused a tool from the panel. It is
	// the whole of what the model learns about why.
	refusedByPanel = "The person refused this from the panel."
	// What the model reads when a person put a question away to answer it in
	// the conversation instead.
	dismissedByPanel = codex.Dismissed
	// How many lines of a tool's input a permission shows. The stream has the
	// whole input, and a person decides on the whole of it: the ceiling is
	// only against a runaway, and what passes it is shown cut and says so.
	permLines = 400
	// How a holder that passes on only ultracode refuses a level of effort.
	// Such a holder takes a level only as a message, and the command goes to
	// it as one: the session runs on the level once its turn ends.
	onlyUltracode = "apply_flag_settings passes on only {settings: {ultracode}}"
)

// onStream says whether a live session is held on the stream.
func onStream(s liveSession) bool {
	_, held := stream.Held(s.SessionID, s.PID)
	return held
}

func streamAsk(ctx context.Context, s liveSession, req stream.Request) (stream.Reply, error) {
	if streamFrozen(s) {
		return stream.Reply{}, fmt.Errorf("session %s sleeps: wake it before asking it to %s", s.Name, req.Op)
	}
	reply, err := stream.Ask(ctx, s.SessionID, req)
	if err != nil {
		return reply, fmt.Errorf("session %s is not answering on the stream: %w", s.Name, err)
	}
	if !reply.OK {
		if strings.HasPrefix(reply.Error, stream.NoSuchOp) || strings.HasSuffix(reply.Error, stream.NoSuchControl) {
			return reply, fmt.Errorf("session %s was started before the panel could do this on the stream, "+
				"and it keeps the program it started with until it ends: restart the session "+
				"(the conversation is kept) and try again", s.Name)
		}
		return reply, fmt.Errorf("session %s: %s", s.Name, reply.Error)
	}
	return reply, nil
}

func streamState(ctx context.Context, s liveSession) (stream.State, error) {
	reply, err := streamAsk(ctx, s, stream.Request{Op: stream.OpState})
	if err != nil {
		return stream.State{}, err
	}
	if reply.State == nil {
		return stream.State{}, fmt.Errorf("session %s answered without its state", s.Name)
	}
	return *reply.State, nil
}

func streamSend(ctx context.Context, s liveSession, text, messageID string) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpSend, Text: text, UUID: messageID}); err != nil {
		return "", err
	}
	where := "free — it will read it right away"
	if st.Busy {
		if action.IsPanelMessage(text) {
			where = "busy — the panel message joins the running turn"
		} else {
			where = "busy — the message waits in its queue"
		}
	}
	return fmt.Sprintf("sent to %s on the stream (%s), %d characters", s.Name, where, len([]rune(text))), nil
}

// streamCommand sends a slash command the way claude -p takes one: as a
// message. Clearing resets the conversation in place through OpReset so the
// holder follows the new conversation id. A model or an effort named with the
// command are the others: as a message either would wait in the queue for a
// busy session to end its turn, while claude's own client sets them at once
// with the requests of the protocol.
func (e *Executor) streamCommand(ctx context.Context, s liveSession, cmd *action.Command) (string, error) {
	if cmd.Name == "clear" {
		detail, _, err := e.streamReset(ctx, s, "", false)
		return detail, err
	}
	line := commandLine(cmd)
	if set, ok := setAtOnce(cmd); ok {
		reply, err := streamAsk(ctx, s, set)
		switch {
		case err == nil && cmd.Name == "effort" && cmd.Arg == action.Ultracode:
			return fmt.Sprintf("%s runs on ultracode now, set at once past its queue: xhigh, with workflows for every task — "+
				"for this session only", s.Name), nil
		case err == nil:
			return fmt.Sprintf("%s set on %s on the stream at once, past its queue", line, s.Name), nil
		case cmd.Name != "effort" || reply.Error != onlyUltracode:
			return "", err
		}
	}
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpSend, Text: line}); err != nil {
		return "", err
	}
	if st.Busy {
		return fmt.Sprintf("%s sent to %s on the stream: it is busy, the command waits in its queue", line, s.Name), nil
	}
	return fmt.Sprintf("%s sent to %s on the stream", line, s.Name), nil
}

// setAtOnce is the request that sets what a command names, for the commands
// claude's own client does not send as a message. A level of effort goes with
// ultracode off, as that client sends it: a level picked after ultracode is
// the level alone.
func setAtOnce(cmd *action.Command) (stream.Request, bool) {
	if cmd.Arg == "" {
		return stream.Request{}, false
	}
	switch cmd.Name {
	case "model":
		return stream.Request{Op: stream.OpControl, Subtype: "set_model", Fields: map[string]any{"model": cmd.Arg}}, true
	case "effort":
		settings := map[string]any{"effortLevel": cmd.Arg, "ultracode": false}
		if cmd.Arg == action.Ultracode {
			settings = map[string]any{"ultracode": true}
		}
		return stream.Request{Op: stream.OpControl, Subtype: "apply_flag_settings",
			Fields: map[string]any{"settings": settings}}, true
	}
	return stream.Request{}, false
}

// sessionShell has a session on the stream run a command typed after "!". A
// terminal runs such a command itself, typed into its composer with the bang,
// so a session in tmux is refused rather than typed into: the composer sends
// there a message, and a command meant for the stream that finds tmux has lost
// the race with a switch.
func (e *Executor) sessionShell(ctx context.Context, target, command, runID string) (string, error) {
	s, err := findOneLiveSession(target)
	if err != nil {
		return "", err
	}
	if !onStream(s) {
		return "", fmt.Errorf("session %s lives in tmux now: send the command again, "+
			"and claude runs it there itself", s.Name)
	}
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpShell, Text: command, UUID: runID}); err != nil {
		return "", err
	}
	after := "the session reads it at once"
	if st.Busy {
		after = "the session is answering and reads it along the way"
	}
	return fmt.Sprintf("the command runs in %s beside the conversation; its output goes into the conversation "+
		"when it ends, and %s", s.Name, after), nil
}

// sessionUnqueue takes a message back from the queue of a session on the
// stream. A message the session has already read is not in the queue any more,
// and the answer says so instead of pretending it was taken back.
func (e *Executor) sessionUnqueue(ctx context.Context, target, messageID string) (string, error) {
	s, err := findOneLiveSession(target)
	if err != nil {
		return "", err
	}
	if !onStream(s) {
		return "", fmt.Errorf("session %s runs in a terminal: its queue is on its screen, and the panel does not take "+
			"messages back from there", s.Name)
	}
	reply, err := streamAsk(ctx, s, stream.Request{Op: stream.OpControl, Subtype: "cancel_async_message",
		Fields: map[string]any{"message_uuid": messageID}})
	if err != nil {
		return "", err
	}
	var body struct {
		Response struct {
			Cancelled bool `json:"cancelled"`
		} `json:"response"`
		Cancelled bool `json:"cancelled"`
	}
	_ = json.Unmarshal(reply.Response, &body)
	if !body.Cancelled && !body.Response.Cancelled {
		return "", fmt.Errorf("the message is already delivered: %s has read it, and it can no longer be taken back", s.Name)
	}
	return fmt.Sprintf("the message was taken back from the queue of %s before it was read", s.Name), nil
}

func streamInterrupt(ctx context.Context, s liveSession) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	if !st.Busy {
		return fmt.Sprintf("%s: there was nothing to interrupt", s.Name), nil
	}
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpControl, Subtype: "interrupt"}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s stopped: the answer was interrupted", s.Name), nil
}

// streamEscape puts away what the session holds a person to: on the stream
// that is a request waiting for an answer, not a screen. With none, there is
// nothing to give back — the stream has no composer to lose.
func streamEscape(ctx context.Context, s liveSession) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	if len(st.Pending) == 0 {
		return fmt.Sprintf("%s: nothing stands in the way, the conversation is free", s.Name), nil
	}
	for _, p := range st.Pending {
		if err := refuse(ctx, s, p.RequestID, refusedByPanel); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s: %s put away", s.Name, plural(len(st.Pending), "request", "requests")), nil
}

func refuse(ctx context.Context, s liveSession, requestID, why string) error {
	body, _ := json.Marshal(map[string]any{"behavior": "deny", "message": why})
	_, err := streamAsk(ctx, s, stream.Request{Op: stream.OpRespond, RequestID: requestID, Response: body})
	return err
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ------------------------------------------------------------ permissions

// firstPermission is the request a person is asked to allow or refuse. A
// question is not one: it has a card of its own.
func firstPermission(st stream.State) (stream.Pending, bool) {
	for _, p := range st.Pending {
		if p.Tool != "AskUserQuestion" {
			return p, true
		}
	}
	return stream.Pending{}, false
}

// streamPermission reads a waiting request as the permission the screen
// already knows how to draw. Its fingerprint is the id of the request: a
// press meant for one request never lands on the next.
func streamPermission(ctx context.Context, s liveSession) (*action.Permission, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return nil, err
	}
	p, ok := firstPermission(st)
	if !ok {
		return nil, nil
	}
	d := &action.Permission{
		Tool:        p.Tool,
		Action:      permissionLines(p),
		Fingerprint: p.RequestID,
		Note:        []string{},
		Raw:         []string{},
	}
	if p.Description != "" {
		d.Note = append(d.Note, p.Description)
	}
	if p.Reason != "" {
		d.Note = append(d.Note, "asked because: "+p.Reason)
	}
	d.Options = permissionOptions(p)
	return d, nil
}

func permissionOptions(p stream.Pending) []action.PermOption {
	if p.Tool == "ExitPlanMode" {
		return []action.PermOption{
			{N: 1, Text: "Yes, go ahead with the plan"},
			{N: 2, Text: "No, keep planning"},
		}
	}
	out := []action.PermOption{{N: 1, Text: "Yes"}}
	if len(suggestions(p)) > 0 {
		out = append(out, action.PermOption{N: 2, Text: "Yes, and don't ask again for this", Lasting: true})
	}
	return append(out, action.PermOption{N: len(out) + 1, Text: "No"})
}

func suggestions(p stream.Pending) []json.RawMessage {
	var out []json.RawMessage
	if len(p.Suggestions) == 0 || json.Unmarshal(p.Suggestions, &out) != nil {
		return nil
	}
	return out
}

// permissionLines is what the tool is about to do, in the lines a terminal
// dialog would show: the command, the file and its change, the plan.
func permissionLines(p stream.Pending) []string {
	var in map[string]any
	_ = json.Unmarshal(p.Input, &in)
	str := func(key string) string {
		v, _ := in[key].(string)
		return v
	}
	var lines []string
	switch {
	case str("command") != "":
		lines = strings.Split(str("command"), "\n")
	case str("plan") != "":
		lines = strings.Split(str("plan"), "\n")
	case str("file_path") != "":
		lines = []string{str("file_path")}
		for _, l := range strings.Split(str("old_string"), "\n") {
			if l != "" {
				lines = append(lines, "- "+l)
			}
		}
		for _, l := range strings.Split(firstOf(str("new_string"), str("content")), "\n") {
			if l != "" {
				lines = append(lines, "+ "+l)
			}
		}
	default:
		pretty, _ := json.MarshalIndent(in, "", "  ")
		lines = strings.Split(string(pretty), "\n")
	}
	if len(lines) > permLines {
		lines = append(lines[:permLines], fmt.Sprintf("… %d more lines", len(lines)-permLines))
	}
	return lines
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func streamPermit(ctx context.Context, s liveSession, pick *action.Permit) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	p, ok := firstPermission(st)
	if !ok {
		return "", fmt.Errorf("session %s is asking nothing — the request is already answered", s.Name)
	}
	if p.RequestID != pick.Fingerprint {
		return "", fmt.Errorf("the request of session %s changed while you were looking — look again", s.Name)
	}
	options := permissionOptions(p)
	var chosen *action.PermOption
	for i := range options {
		if options[i].N == pick.Option {
			chosen = &options[i]
		}
	}
	if chosen == nil {
		return "", fmt.Errorf("there is no item %d in the request of session %s", pick.Option, s.Name)
	}
	last := chosen.N == options[len(options)-1].N
	if last {
		if err := refuse(ctx, s, p.RequestID, refusedByPanel); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s refused in session %s", p.Tool, s.Name), nil
	}
	answer := map[string]any{"behavior": "allow", "updatedInput": json.RawMessage(orEmpty(p.Input))}
	if chosen.Lasting {
		answer["updatedPermissions"] = suggestions(p)
	}
	body, _ := json.Marshal(answer)
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpRespond, RequestID: p.RequestID, Response: body}); err != nil {
		return "", err
	}
	if chosen.Lasting {
		return fmt.Sprintf("%s allowed in session %s, and not asked again", p.Tool, s.Name), nil
	}
	return fmt.Sprintf("%s allowed in session %s", p.Tool, s.Name), nil
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}

// ------------------------------------------------------------ questions

type askInput struct {
	Questions []struct {
		Question string `json:"question"`
		Multi    bool   `json:"multiSelect"`
		Options  []struct {
			Label string `json:"label"`
		} `json:"options"`
	} `json:"questions"`
}

func askPending(st stream.State, toolUseID string) (stream.Pending, bool) {
	for _, p := range st.Pending {
		if p.Tool == "AskUserQuestion" && p.ToolUseID == toolUseID {
			return p, true
		}
	}
	return stream.Pending{}, false
}

func hasPendingAsk(st stream.State) bool {
	for _, p := range st.Pending {
		if p.Tool == "AskUserQuestion" {
			return true
		}
	}
	return false
}

// streamAnswer answers a question with what was picked, by the words of the
// options rather than by keys: every layout of a question — one or several,
// with previews or without, own words — is the same answer on the stream.
func streamAnswer(ctx context.Context, s liveSession, toolUseID string, picks [][]int, texts, notes []string) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	p, ok := askPending(st, toolUseID)
	if !ok {
		if !hasPendingAsk(st) {
			return "", fmt.Errorf("session %s is not holding that question anymore (it went with the previous session process after a restart) — reply with an ordinary message", s.Name)
		}
		return "", fmt.Errorf("session %s is asking something else now: the previous question was answered outside the panel", s.Name)
	}
	var in askInput
	if err := json.Unmarshal(p.Input, &in); err != nil || len(in.Questions) == 0 {
		return "", fmt.Errorf("the question of session %s was not read: %v", s.Name, err)
	}
	answers, said, err := answersFor(in, picks, texts)
	if err != nil {
		return "", err
	}
	var full map[string]any
	_ = json.Unmarshal(p.Input, &full)
	full["answers"] = answers
	if noted := annotations(in, notes); len(noted) > 0 {
		full["annotations"] = noted
		said += fmt.Sprintf(" · %s", plural(len(noted), "note", "notes"))
	}
	body, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": full})
	if _, err := streamAsk(ctx, s, stream.Request{Op: stream.OpRespond, RequestID: p.RequestID, Response: body}); err != nil {
		return "", err
	}
	return fmt.Sprintf("answer sent to %s: %s", s.Name, said), nil
}

// annotations are the notes beside the picks, keyed by the question the way
// the tool reads them.
func annotations(in askInput, notes []string) map[string]any {
	out := map[string]any{}
	for i, q := range in.Questions {
		if i < len(notes) && strings.TrimSpace(notes[i]) != "" {
			out[q.Question] = map[string]string{"notes": strings.TrimSpace(notes[i])}
		}
	}
	return out
}

// answersFor words the answer to each question. A free-form answer stands in
// place of the pick of a single choice, and beside the picks of a multiple one
// as one more item of its list.
func answersFor(in askInput, picks [][]int, texts []string) (map[string]string, string, error) {
	if len(picks) != len(in.Questions) {
		return nil, "", fmt.Errorf("there are %d questions, but %d answers arrived", len(in.Questions), len(picks))
	}
	answers := map[string]string{}
	var said []string
	for i, q := range in.Questions {
		own := ""
		if i < len(texts) {
			own = strings.TrimSpace(texts[i])
		}
		if !q.Multi && own != "" && len(picks[i]) > 0 {
			return nil, "", fmt.Errorf("question %d takes a single choice, but both a picked option and a free-form answer arrived", i+1)
		}
		if !q.Multi && len(picks[i]) > 1 {
			return nil, "", fmt.Errorf("question %d takes a single choice, but %d options arrived", i+1, len(picks[i]))
		}
		var labels []string
		for _, n := range picks[i] {
			if n < 1 || n > len(q.Options) {
				return nil, "", fmt.Errorf("question %d has only %d options, and %d was picked", i+1, len(q.Options), n)
			}
			labels = append(labels, q.Options[n-1].Label)
		}
		told := strings.Join(labels, ", ")
		if own != "" {
			labels = append(labels, own)
			words := fmt.Sprintf("in your own words, %d characters", len([]rune(own)))
			if told == "" {
				told = words
			} else {
				told += " and " + words
			}
		}
		if len(labels) == 0 {
			said = append(said, "skipped")
			continue
		}
		answers[q.Question] = strings.Join(labels, ", ")
		said = append(said, told)
	}
	if len(answers) == 0 {
		return nil, "", errors.New("there is nothing to send: no option was picked and not a word was written")
	}
	return answers, strings.Join(said, " · "), nil
}

func streamDismiss(ctx context.Context, s liveSession, toolUseID string) (string, error) {
	st, err := streamState(ctx, s)
	if err != nil {
		return "", err
	}
	p, ok := askPending(st, toolUseID)
	if !ok {
		if !hasPendingAsk(st) {
			return fmt.Sprintf("nothing to dismiss in %s: the session is not holding a question", s.Name), nil
		}
		return "", fmt.Errorf("session %s is asking something else now: the previous question was answered outside the panel", s.Name)
	}
	if err := refuse(ctx, s, p.RequestID, dismissedByPanel); err != nil {
		return "", err
	}
	return fmt.Sprintf("question dismissed in %s: the session is waiting for an ordinary message", s.Name), nil
}
