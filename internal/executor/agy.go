package executor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/observer"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

// agySession returns the live agy holder named target, or nil when none
// answers to it. Collisions across agy, Claude, and Codex are refused with
// ErrSessionAmbiguous so an action never lands on the wrong agent.
func (e *Executor) agySession(target string) (*agy.Summary, error) {
	found := agy.ByName(target)
	if len(found) == 0 {
		return nil, nil
	}
	tmuxAgy := agyTmuxByName(target)
	claude, _, err := liveSessionsByName(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var codexThreads []codex.Thread
	if e.codex != nil {
		for _, th := range e.codex.Find(target) {
			if th.Name == target {
				codexThreads = append(codexThreads, th)
			}
		}
	}
	if len(found)+len(tmuxAgy)+len(claude)+len(codexThreads) > 1 {
		nonSupAgy := slices.DeleteFunc(slices.Clone(found), func(s agy.Summary) bool { return isSupersededProcess(s.SessionID, agyPID(s)) })
		nonSupTmux := slices.DeleteFunc(slices.Clone(tmuxAgy), func(ts agyTmux) bool { return isSupersededProcess(ts.SessionID, ts.PID) })
		nonSupClaude := slices.DeleteFunc(slices.Clone(claude), func(s liveSession) bool { return isSupersededProcess(s.SessionID, s.PID) })
		nonSupCodex := slices.DeleteFunc(slices.Clone(codexThreads), func(th codex.Thread) bool { return isSupersededCodex(th) })
		if len(nonSupAgy)+len(nonSupTmux)+len(nonSupClaude)+len(nonSupCodex) > 0 {
			found, tmuxAgy, claude, codexThreads = nonSupAgy, nonSupTmux, nonSupClaude, nonSupCodex
			if len(found) == 0 {
				return nil, nil
			}
		}
	}
	if len(found)+len(tmuxAgy)+len(claude)+len(codexThreads) > 1 {
		var names []string
		for _, sum := range found {
			names = append(names, fmt.Sprintf("%s (Gemini, pid %d)", sum.Name, sum.PID))
		}
		for _, ts := range tmuxAgy {
			names = append(names, fmt.Sprintf("%s (Gemini tmux, pid %d)", ts.Name, ts.PID))
		}
		for _, s := range claude {
			names = append(names, fmt.Sprintf("%s (Claude, pid %d)", s.Name, s.PID))
		}
		for _, th := range codexThreads {
			names = append(names, fmt.Sprintf("%s (Codex, %s, %s)", th.Name, th.ID, th.Link.Home()))
		}
		slices.Sort(names)
		return nil, fmt.Errorf("%w: sessions named %s: %s — it is unclear which one to take", action.ErrSessionAmbiguous,
			target, strings.Join(names, "; "))
	}
	return &found[0], nil
}

func agyRefusal(name string) error {
	return fmt.Errorf("%s is a Gemini session: the panel does not do this for Gemini yet", name)
}

func (e *Executor) notAgy(target string) error {
	sum, err := e.agySession(target)
	if err != nil {
		return err
	}
	if sum != nil {
		return agyRefusal(sum.Name)
	}
	return nil
}

func agyPlace(sum agy.Summary) mcp.Place {
	return mcp.Place{ConfigDir: sum.AgyHome, Dir: sum.CWD}
}

func agyGroup(sum agy.Summary) (string, error) {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(sum.Holder), "cgroup"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if group, ok := strings.CutPrefix(line, "0::"); ok && filepath.IsAbs(group) {
			return filepath.Join(cgroupRoot, group), nil
		}
	}
	return "", fmt.Errorf("the holder of session %s has no cgroup v2 unit", sum.Name)
}

func agyFrozen(sum agy.Summary) bool {
	dir, err := agyGroup(sum)
	if err != nil {
		return false
	}
	frozen, err := frozenGroup(dir)
	return err == nil && frozen
}

func agyAsk(ctx context.Context, sum agy.Summary, req agy.Request) (agy.Reply, error) {
	if agyFrozen(sum) {
		return agy.Reply{}, fmt.Errorf("session %s sleeps: wake it before asking it to %s", sum.Name, req.Op)
	}
	reply, err := agy.Do(ctx, sum.SessionID, req)
	if err != nil {
		return reply, fmt.Errorf("session %s is not answering on its holder socket: %w", sum.Name, err)
	}
	if !reply.OK {
		return reply, fmt.Errorf("session %s: %s", sum.Name, reply.Error)
	}
	return reply, nil
}

func agyState(ctx context.Context, sum agy.Summary) (agy.State, error) {
	reply, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpState})
	if err != nil {
		return agy.State{}, err
	}
	if reply.State == nil {
		return agy.State{}, fmt.Errorf("session %s answered without its state", sum.Name)
	}
	return *reply.State, nil
}

func (e *Executor) agyAction(ctx context.Context, sum agy.Summary, req action.Request) (string, error) {
	switch req.Kind {
	case action.SessionSend:
		if req.Asked != "" {
			return "", fmt.Errorf("%s is no codex session: only codex asks a question it does not wait for", sum.Name)
		}
		return agySend(ctx, sum, req.Text, nil, req.MessageID)
	case action.SessionLetter:
		return e.agyLetterTo(ctx, sum, req.From, req.FromCodex, req.FromPeer, req.Text)
	case action.SessionFile:
		return agyFile(ctx, sum, req.Text, req.Files)
	case action.SessionUnqueue:
		return agyUnqueue(ctx, sum, req.MessageID)
	case action.SessionSet:
		return agySet(ctx, sum, req.Setting)
	case action.SessionStop:
		return agyStop(ctx, sum)
	case action.SessionEscape:
		return agyEscape(ctx, sum)
	case action.SessionPermit:
		return agyPermit(ctx, sum, req.Permit)
	case action.SessionAnswer:
		return agyAnswer(ctx, sum, req.Answer)
	case action.SessionDismiss:
		return agyDismiss(ctx, sum, req.Answer)
	case action.SessionCommand:
		return agyCommand(ctx, sum, req.Command)
	case action.SessionRename:
		return e.agyRename(ctx, sum, req.Rename)
	case action.SessionRole:
		return keepRole(agyPlace(sum), sum.Name, *req.Role)
	case action.SessionChecklist:
		return editChecklist(mcp.Binding{Place: agyPlace(sum), Name: sum.Name, SessionID: sum.SessionID}, sum.Name, req.ChecklistEdit)
	case action.SessionIntent:
		return keepIntent(agyPlace(sum), sum.Name, req.Intents)
	case action.SessionPin:
		return keepPin(agyPlace(sum), sum.Name, *req.Pin)
	case action.SessionParent:
		return agyParent(ctx, sum, req.Parent)
	case action.SessionDetach:
		return agyDetach(ctx, sum)
	case action.ObserverStop:
		return e.observerStop(ctx, sum.Name, sum.SessionID, req.Work)
	case action.AlarmCancel:
		return e.alarmCancel(ctx, sum.Name, sum.SessionID, req.Work)
	case action.SecretPut:
		return agySecretPut(ctx, sum, req.Secret)
	case action.SessionFreeze, action.SessionThaw:
		return e.agySleep(ctx, sum, req.Conversation, req.Kind == action.SessionFreeze)
	case action.SessionClose:
		if err := e.checkCloseHome(sum.CWD, sum.Name, "", isHelperID(sum.SessionID), isSupersededProcess(sum.SessionID, agyPID(sum))); err != nil {
			return "", err
		}
		return e.agyClose(ctx, sum, req.Conversation, req.Sleeping, req.Caller)
	case action.SessionKill:
		if err := e.checkCloseHome(sum.CWD, sum.Name, "", isHelperID(sum.SessionID), isSupersededProcess(sum.SessionID, agyPID(sum))); err != nil {
			return "", err
		}
		return e.agyKill(ctx, sum)
	case action.SessionRestart:
		detail, _, err := e.agyRestart(ctx, sum, req)
		return detail, err
	case action.SessionReset:
		detail, _, err := e.agyReset(ctx, sum, req)
		return detail, err
	case action.SessionSwitch:
		return e.agySwitchFromStream(ctx, sum, req.Switch, req.Project)
	case action.SessionMcp:
		return e.agyMcpChange(ctx, sum, req.Mcp)
	}
	return "", agyRefusal(sum.Name)
}

func agySend(ctx context.Context, sum agy.Summary, text string, images []agy.Image, messageID string) (string, error) {
	reply, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpSend, Text: text, Images: images, UUID: messageID})
	if err != nil {
		return "", err
	}
	where := "free — a turn started with it"
	switch {
	case reply.Steered:
		where = "busy — the message joins the running turn"
	case reply.Queued:
		where = "busy — the message waits in its queue"
	}
	return fmt.Sprintf("sent to %s (%s), %d characters", sum.Name, where, utf8.RuneCountInString(text)), nil
}

func agyFile(ctx context.Context, sum agy.Summary, caption string, files []action.File) (string, error) {
	if len(files) == 0 {
		return "", fmt.Errorf("no file arrived: there is nothing to send")
	}
	var paths, named, bare []string
	var images []agy.Image
	for i := range files {
		path, err := storeFile(&files[i])
		if err != nil {
			return "", fmt.Errorf("%w%s", err, landed(paths))
		}
		paths = append(paths, path)
		if err := storePreview(path, files[i].Preview); err != nil {
			bare = append(bare, fmt.Sprintf("%s (%v)", files[i].Name, err))
		}
		if picture(files[i].Data) {
			images = append(images, agy.Image{
				MIMEType: http.DetectContentType(files[i].Data),
				Data:     base64.StdEncoding.EncodeToString(files[i].Data),
			})
		} else {
			named = append(named, path)
		}
	}
	text := strings.Join(append(nonEmpty(caption), named...), "\n")
	detail, err := agySend(ctx, sum, text, images, "")
	if err != nil {
		return "", fmt.Errorf("%w%s", err, landed(paths))
	}
	detail += " · " + describeFiles(files, paths)
	if len(bare) > 0 {
		detail += "; the feed shows a path in place of " + strings.Join(bare, ", ")
	}
	return detail, nil
}

func agyUnqueue(ctx context.Context, sum agy.Summary, messageID string) (string, error) {
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpUnqueue, UUID: messageID}); err != nil {
		return "", fmt.Errorf("the message is already delivered: %s has read it, and it can no longer be taken back (%w)", sum.Name, err)
	}
	return fmt.Sprintf("the message was taken back from the queue of %s before it was read", sum.Name), nil
}

func agySet(ctx context.Context, sum agy.Summary, set *action.Setting) (string, error) {
	switch {
	case set == nil:
		return "", fmt.Errorf("no setting arrived: there is nothing to change")
	case set.Scope == action.ScopeDefault:
		return "", fmt.Errorf("%s is a Gemini session: defaults are set on the map, and the panel changes only the live session", sum.Name)
	case set.Plan != nil:
		return "", fmt.Errorf("%s plans in permission mode plan, not a separate plan switch", sum.Name)
	}
	if set.Model != "" {
		if !agy.IsGeminiModel(set.Model) {
			return "", fmt.Errorf("model %q is not a Gemini model", set.Model)
		}
		if _, err := agyAsk(ctx, sum, agy.Request{
			Op: agy.OpControl, Subtype: "set_model", Fields: map[string]any{"model": set.Model},
		}); err != nil {
			return "", err
		}
		if set.Effort != "" {
			if _, err := agyAsk(ctx, sum, agy.Request{
				Op: agy.OpControl, Subtype: "set_effort", Fields: map[string]any{"effort": set.Effort},
			}); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s runs on %s (effort %s) now", sum.Name, set.Model, set.Effort), nil
		}
		return fmt.Sprintf("%s runs on %s now", sum.Name, set.Model), nil
	}
	if set.Effort != "" {
		if _, err := agyAsk(ctx, sum, agy.Request{
			Op: agy.OpControl, Subtype: "set_effort", Fields: map[string]any{"effort": set.Effort},
		}); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s runs with effort %s now", sum.Name, set.Effort), nil
	}
	acpMode, ok := agy.PermissionToACP(set.Mode)
	if !ok {
		return "", fmt.Errorf("there is no Gemini permission mode %q; it has %s", set.Mode, strings.Join(agy.PanelModes, ", "))
	}
	if _, err := agyAsk(ctx, sum, agy.Request{
		Op: agy.OpControl, Subtype: "set_mode", Fields: map[string]any{"mode": acpMode},
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s runs in the %s mode now", sum.Name, set.Mode), nil
}

func agyStop(ctx context.Context, sum agy.Summary) (string, error) {
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	if !st.Busy {
		return fmt.Sprintf("%s: there was nothing to interrupt", sum.Name), nil
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpControl, Subtype: "cancel"}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s stopped: the answer was interrupted", sum.Name), nil
}

func agyEscape(ctx context.Context, sum agy.Summary) (string, error) {
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	if len(st.Pending) == 0 && st.Ask == nil {
		return fmt.Sprintf("%s: nothing stands in the way, the conversation is free", sum.Name), nil
	}
	cleared := 0
	for _, p := range st.Pending {
		optID := rejectOptionID(p.Options)
		if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpRespond, RequestID: p.RequestID, OptionID: optID}); err != nil {
			return "", err
		}
		cleared++
	}
	if st.Ask != nil {
		if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpDismiss, ToolUseID: st.Ask.ToolUseID}); err != nil {
			return "", err
		}
		cleared++
	}
	return fmt.Sprintf("%s: %s put away", sum.Name, plural(cleared, "request", "requests")), nil
}

func rejectOptionID(opts []agy.PermissionOption) string {
	for _, o := range opts {
		if o.Kind == "reject_once" {
			return o.OptionID
		}
	}
	for _, o := range opts {
		if o.Kind == "reject_always" {
			return o.OptionID
		}
	}
	return "deny"
}

// agyPermission translates the first pending ACP permission request into the
// panel's Permission card. Only options offered by the ACP protocol itself
// (allow_once / reject_once) are shown; the panel never synthesizes lasting
// rules or writes to antigravity-cli/settings.json.
func agyPermission(ctx context.Context, sum agy.Summary) (*action.Permission, error) {
	st, err := agyState(ctx, sum)
	if err != nil {
		return nil, err
	}
	if len(st.Pending) == 0 {
		return nil, nil
	}
	p := st.Pending[0]
	tool := p.Tool
	if tool == "" {
		tool = p.Title
	}
	if tool == "" {
		tool = "Tool"
	}
	opts := make([]action.PermOption, 0, len(p.Options))
	for i, o := range p.Options {
		label := strings.TrimSpace(o.Name)
		if label == "" {
			label = o.Kind
		}
		if label == "" {
			label = o.OptionID
		}
		opts = append(opts, action.PermOption{N: i + 1, Text: label, Lasting: false})
	}
	notes := []string{}
	if p.Title != "" && p.Title != tool {
		notes = append(notes, p.Title)
	}
	return &action.Permission{
		Tool:        tool,
		Action:      agyPermissionLines(p),
		Note:        notes,
		Options:     opts,
		Fingerprint: p.RequestID,
		Raw:         []string{},
	}, nil
}

func agyPermissionLines(p agy.Pending) []string {
	var in map[string]any
	_ = json.Unmarshal(p.Input, &in)
	str := func(keys ...string) string {
		for _, key := range keys {
			if v, ok := in[key].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	var lines []string
	switch {
	case str("CommandLine", "command") != "":
		lines = strings.Split(str("CommandLine", "command"), "\n")
	case str("Path", "TargetFile", "file_path", "AbsolutePath") != "":
		lines = append(lines, str("Path", "TargetFile", "file_path", "AbsolutePath"))
		if diff := agyDiffLines(p.Content); len(diff) > 0 {
			lines = append(lines, diff...)
		} else {
			for _, l := range strings.Split(str("Target", "old_string"), "\n") {
				if l != "" {
					lines = append(lines, "- "+l)
				}
			}
			for _, l := range strings.Split(str("Replacement", "new_string", "Content", "content"), "\n") {
				if l != "" {
					lines = append(lines, "+ "+l)
				}
			}
		}
	case len(p.Locations) > 0:
		for _, loc := range p.Locations {
			if loc.Line > 0 {
				lines = append(lines, fmt.Sprintf("%s:%d", loc.Path, loc.Line))
			} else {
				lines = append(lines, loc.Path)
			}
		}
	case len(in) > 0:
		pretty, _ := json.MarshalIndent(in, "", "  ")
		lines = strings.Split(string(pretty), "\n")
	case p.Title != "":
		lines = []string{p.Title}
	}
	if len(lines) > permLines {
		lines = append(lines[:permLines], fmt.Sprintf("… %d more lines", len(lines)-permLines))
	}
	return lines
}

func agyDiffLines(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var items []struct {
		Type    string `json:"type"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		if it.Type != "diff" {
			continue
		}
		for _, l := range strings.Split(it.OldText, "\n") {
			if l != "" {
				out = append(out, "- "+l)
			}
		}
		for _, l := range strings.Split(it.NewText, "\n") {
			if l != "" {
				out = append(out, "+ "+l)
			}
		}
	}
	return out
}

func agyPermit(ctx context.Context, sum agy.Summary, pick *action.Permit) (string, error) {
	if pick == nil {
		return "", fmt.Errorf("it is not said which item to press")
	}
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	if len(st.Pending) == 0 {
		return "", fmt.Errorf("session %s is asking nothing — the request is already answered", sum.Name)
	}
	p := st.Pending[0]
	if p.RequestID != pick.Fingerprint {
		return "", fmt.Errorf("the dialog of session %s changed while you were looking — look again", sum.Name)
	}
	if pick.Option < 1 || pick.Option > len(p.Options) {
		return "", fmt.Errorf("there is no item %d in the dialog of session %s", pick.Option, sum.Name)
	}
	chosen := p.Options[pick.Option-1]
	if _, err := agyAsk(ctx, sum, agy.Request{
		Op: agy.OpRespond, RequestID: p.RequestID, OptionID: chosen.OptionID,
	}); err != nil {
		return "", err
	}
	label := strings.TrimSpace(chosen.Name)
	if label == "" {
		label = chosen.OptionID
	}
	return fmt.Sprintf("item %d (%s) sent to session %s", pick.Option, label, sum.Name), nil
}

func agyAnswer(ctx context.Context, sum agy.Summary, ans *action.Answer) (string, error) {
	if ans == nil {
		return "", fmt.Errorf("answer with no options picked")
	}
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	if st.Ask == nil {
		return "", fmt.Errorf("session %s is not holding that question anymore (it went with the previous session process after a restart) — reply with an ordinary message", sum.Name)
	}
	if st.Ask.ToolUseID != ans.AskID {
		return "", fmt.Errorf("session %s is asking something else now: the previous question was answered outside the panel", sum.Name)
	}
	if len(ans.Picks) != len(st.Ask.Questions) {
		return "", fmt.Errorf("there are %d questions, but %d answers arrived", len(st.Ask.Questions), len(ans.Picks))
	}
	answers := make(map[string][]string, len(st.Ask.Questions))
	for i, q := range st.Ask.Questions {
		picks := ans.Picks[i]
		text := ""
		if i < len(ans.Texts) {
			text = strings.TrimSpace(ans.Texts[i])
		}
		note := ""
		if i < len(ans.Notes) {
			note = strings.TrimSpace(ans.Notes[i])
		}
		if !q.Multi && len(picks) > 1 {
			return "", fmt.Errorf("question %d takes one option, not %d", i+1, len(picks))
		}
		if !q.Multi && len(picks) > 0 && text != "" {
			return "", fmt.Errorf("question %d takes either an option or words of your own, not both", i+1)
		}
		var vals []string
		for _, pick := range picks {
			if pick < 1 || pick > len(q.Options) {
				return "", fmt.Errorf("question %d has no option %d", i+1, pick)
			}
			label := q.Options[pick-1].Label
			if note != "" && len(picks) == 1 {
				label += " — " + note
				note = ""
			}
			vals = append(vals, label)
		}
		if text != "" {
			vals = append(vals, text)
		}
		if note != "" {
			vals = append(vals, note)
		}
		if len(vals) > 0 {
			answers[q.ID] = vals
		}
	}
	if len(answers) == 0 {
		return "", errNothingSaid
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpAnswer, ToolUseID: ans.AskID, Answers: answers}); err != nil {
		return "", err
	}
	return fmt.Sprintf("answer sent to %s: %s", sum.Name, plural(len(st.Ask.Questions), "question", "questions")), nil
}

func agyDismiss(ctx context.Context, sum agy.Summary, ans *action.Answer) (string, error) {
	if ans == nil {
		return "", fmt.Errorf("it is not said which question to dismiss")
	}
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	if st.Ask == nil {
		return fmt.Sprintf("nothing to dismiss in %s: the session is not holding a question", sum.Name), nil
	}
	if st.Ask.ToolUseID != ans.AskID {
		return "", fmt.Errorf("session %s is asking something else now: the previous question was answered outside the panel", sum.Name)
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpDismiss, ToolUseID: ans.AskID}); err != nil {
		return "", err
	}
	return fmt.Sprintf("question dismissed in %s: the session is waiting for an ordinary message", sum.Name), nil
}

func agyCommand(ctx context.Context, sum agy.Summary, cmd *action.Command) (string, error) {
	if cmd == nil || !action.AgyCommands[cmd.Name] {
		name := ""
		if cmd != nil {
			name = cmd.Name
		}
		return "", fmt.Errorf("/%s is not sent to Gemini from the panel: %s accepts /compact", name, sum.Name)
	}
	if _, err := agySend(ctx, sum, "/"+cmd.Name, nil, ""); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s compacts its context: /compact sent to the conversation", sum.Name), nil
}

func (e *Executor) agyRename(ctx context.Context, sum agy.Summary, name string) (string, error) {
	if err := action.ValidSessionName(name); err != nil {
		return "", err
	}
	if claude, _, err := liveSessionsByName(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	} else if len(claude) > 0 {
		return "", fmt.Errorf("a live session is called %s already: two sessions would answer to one name", name)
	}
	if e.codex != nil {
		for _, th := range e.codex.Find(name) {
			if th.Name == name {
				return "", fmt.Errorf("a live session is called %s already: two sessions would answer to one name", name)
			}
		}
	}
	if len(agy.ByName(name)) > 0 {
		return "", fmt.Errorf("a live session is called %s already: two sessions would answer to one name", name)
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpRename, Name: name}); err != nil {
		return "", err
	}
	if rec := stream.OpenedOf(sum.SessionID); rec.Conversation != "" && rec.Session != name {
		rec.Session = name
		_ = stream.KeepOpened(sum.SessionID, rec)
	}
	place := agyPlace(sum)
	if err := role.Move(role.Dir(), place, sum.Name, name); err != nil {
		return fmt.Sprintf("session %s is called %s now; its role stayed under the old name: %v", sum.Name, name, err), nil
	}
	if err := sessionintent.Move(sessionintent.Dir(), place, sum.Name, name); err != nil {
		return fmt.Sprintf("session %s is called %s now; its messages stayed under the old name: %v", sum.Name, name, err), nil
	}
	if err := checklist.Move(checklist.Dir(), place, sum.Name, name); err != nil {
		return fmt.Sprintf("session %s is called %s now; its checklist stayed under the old name: %v", sum.Name, name, err), nil
	}
	return fmt.Sprintf("session %s is called %s now", sum.Name, name), nil
}

func agyParent(ctx context.Context, sum agy.Summary, parent string) (string, error) {
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpParent, Parent: parent}); err != nil {
		return "", err
	}
	return fmt.Sprintf("session %s stands under %s now", sum.Name, parent), nil
}

func agyDetach(ctx context.Context, sum agy.Summary) (string, error) {
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpParent, Parent: ""}); err != nil {
		return "", err
	}
	return fmt.Sprintf("session %s stands on its own now", sum.Name), nil
}

func agySecretPut(ctx context.Context, sum agy.Summary, secret *action.Secret) (string, error) {
	return saveSecret(secret, func(text string) (string, error) {
		if _, err := agySend(ctx, sum, text, nil, secretMessageID(secret)); err != nil {
			return "", err
		}
		return sum.Name, nil
	})
}

func (e *Executor) agyLetterTo(ctx context.Context, sum agy.Summary, from string, fromCodex *action.CodexSender, fromPeer *action.PeerSender, text string) (string, error) {
	sender, err := letterSenderOf(from, fromCodex, fromPeer)
	if err != nil {
		return "", err
	}
	if sender.Conversation != "" && sender.Conversation == sum.SessionID {
		return "", fmt.Errorf("session %s is the one writing: a session writes no letter to itself", sum.Name)
	}
	framed := codexLetter(sender, text)
	if owner := stream.OwnerOf(sum.SessionID); owner.Conversation != "" && owner.Conversation == sender.Conversation {
		framed = parentTaskLetter(sender, text)
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpLetter, Text: framed}); err != nil {
		return "", fmt.Errorf("session %s did not take the letter: %w", sum.Name, err)
	}
	return fmt.Sprintf("a letter from %s to %s (Gemini), %d characters",
		sender.Name, sum.Name, utf8.RuneCountInString(text)), nil
}

func (e *Executor) agySleep(ctx context.Context, sum agy.Summary, conversation string, sleeping bool) (detail string, err error) {
	if conversation == "" || sum.SessionID != conversation {
		return "", fmt.Errorf("session %s runs conversation %s, not %s: sleep changes only the conversation it names",
			sum.Name, sum.SessionID, conversation)
	}
	dir, err := agyGroup(sum)
	if err != nil {
		return "", err
	}
	unit := filepath.Base(dir)
	if filepath.Base(filepath.Dir(dir)) != AgentsSlice || !strings.HasPrefix(unit, "run-") || !strings.HasSuffix(unit, ".service") {
		return "", fmt.Errorf("session %s has no dedicated stream unit in %s", sum.Name, AgentsSlice)
	}
	start, ok := procStart(sum.PID)
	if !ok {
		return "", fmt.Errorf("the process of session %s is gone", sum.Name)
	}
	owner := observer.Owner{Session: sum.Name, Conversation: conversation, PID: sum.PID, Start: start, Agy: true}
	if !sleeping {
		if err := setFrozen(ctx, dir, false); err != nil {
			return "", err
		}
		if err := waitFrozen(ctx, dir, false); err != nil {
			return "", err
		}
		if err := e.Observers().SetAlarmsSleeping(owner, false); err != nil {
			return "", err
		}
		return fmt.Sprintf("session %s is awake", sum.Name), nil
	}
	defer func() {
		if err != nil {
			rollback := context.WithoutCancel(ctx)
			err = errors.Join(err, setFrozen(rollback, dir, false), waitFrozen(rollback, dir, false), e.Observers().SetAlarmsSleeping(owner, false))
		}
	}()
	if err = e.Observers().SetAlarmsSleeping(owner, true); err != nil {
		return "", err
	}
	if err = setFrozen(ctx, dir, true); err != nil {
		return "", err
	}
	reclaimErr := reclaimGroup(dir)
	if err = waitFrozen(ctx, dir, true); err != nil {
		return "", err
	}
	detail = fmt.Sprintf("session %s sleeps in %s", sum.Name, unit)
	if reclaimErr != nil {
		var pathErr *os.PathError
		if errors.As(reclaimErr, &pathErr) {
			reclaimErr = pathErr.Err
		}
		detail += fmt.Sprintf("; memory left to the kernel: %v", reclaimErr)
	}
	return detail, nil
}

// ------------------------------------------------------------ askers

func agyModelsView(ctx context.Context, sum agy.Summary) (*action.Models, error) {
	st, err := agyState(ctx, sum)
	if err != nil {
		return nil, err
	}
	out := &action.Models{
		Transport: action.SwitchStream,
		Agent:     agy.Agent,
		List:      make([]action.Model, 0, len(st.Models)),
		Mode:      agy.PermissionFromACP(st.Mode),
		Effort:    st.Effort,
		Picked:    st.Model,
	}
	for _, m := range st.Models {
		out.List = append(out.List, action.Model{
			Value:   m.Model,
			Name:    m.Name,
			Efforts: m.Efforts,
			Effort:  m.Effort,
		})
	}
	return out, nil
}

func agyCommandsView(ctx context.Context, sum agy.Summary) (*action.SessionCommands, error) {
	st, err := agyState(ctx, sum)
	if err != nil {
		return nil, err
	}
	out := make([]action.SlashCommand, 0, len(st.Commands))
	for _, c := range st.Commands {
		if c.Name == "" {
			continue
		}
		out = append(out, action.SlashCommand{Name: c.Name, Description: c.Description})
	}
	return &action.SessionCommands{Transport: action.SwitchStream, List: out}, nil
}

func agyStatusView(sum agy.Summary) *action.Status {
	return &action.Status{Transport: action.SwitchStream, Version: sum.AgentVersion}
}

func agyMcpView(sum agy.Summary) (*action.Mcp, error) {
	out := &action.Mcp{Transport: action.SwitchStream, Agent: agy.Agent, Servers: []action.McpServer{}}
	path := filepath.Join(sum.AgyHome, "config", "mcp_config.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("session %s: reading %s: %w", sum.Name, path, err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command   string `json:"command"`
			URL       string `json:"url"`
			ServerURL string `json:"serverUrl"`
			Type      string `json:"type"`
			Disabled  bool   `json:"disabled"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("session %s: %s did not parse: %w", sum.Name, path, err)
	}
	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := cfg.MCPServers[name]
		status := "connected"
		if s.Disabled {
			status = "disabled"
		}
		u := s.URL
		if u == "" {
			u = s.ServerURL
		}
		out.Servers = append(out.Servers, action.McpServer{
			Name:    name,
			Status:  status,
			Source:  "mcp_config.json",
			Type:    s.Type,
			URL:     bareURL(u),
			Command: commandName(s.Command),
		})
	}
	return out, nil
}

func (e *Executor) agyMcpChange(ctx context.Context, sum agy.Summary, change *action.McpChange) (string, error) {
	if change == nil {
		return "", fmt.Errorf("no MCP server was named: there is nothing to change")
	}
	if change.Do != action.McpReconnect {
		return "", fmt.Errorf("%s is a Gemini session: its MCP servers are turned on and off in config/mcp_config.json, "+
			"and the panel only reconnects them by reloading the session", sum.Name)
	}
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	work := agyActiveWork(sum.SessionID, sum.PID)
	busy := st.Busy || len(st.Pending) > 0 || st.Ask != nil
	switch {
	case busy && work != "":
		return "", fmt.Errorf("session %s is busy and has background work that reloading would stop (%s): "+
			"wait for it to finish before reconnecting MCP servers", sum.Name, work)
	case busy:
		return "", fmt.Errorf("session %s is busy or waiting for an answer: wait for the turn to end before reconnecting MCP servers", sum.Name)
	case work != "":
		return "", fmt.Errorf("session %s has background work that reloading would stop (%s): "+
			"wait for it to finish or stop it before reconnecting MCP servers", sum.Name, work)
	}
	detail, _, err := e.agyRestart(ctx, sum, action.Request{
		Kind:         action.SessionRestart,
		Target:       sum.Name,
		Conversation: sum.SessionID,
		Resume:       sum.SessionID,
	})
	if err != nil {
		return "", fmt.Errorf("the MCP servers of %s were not reconnected: %w", sum.Name, err)
	}
	return fmt.Sprintf("every MCP server of %s started anew by reloading the conversation (%s)", sum.Name, detail), nil
}

// agyActiveWork asks the collector whether the agy process holds background
// commands, schedules or native subagents that reloading the holder would end.
func agyActiveWork(sessionID string, pid int) string {
	if sessionID == "" {
		return ""
	}
	reply, err := askSeen(seenSocket(), seenReq{Session: sessionID, Ask: seenAskAgyWork, PID: pid})
	if err != nil || !reply.OK || !reply.Found {
		return ""
	}
	return describeAgyWork(reply.Tasks, reply.TaskCount, reply.Agents, reply.AgentCount)
}

func describeAgyWork(tasks []string, taskCount int, agents []string, agentCount int) string {
	var parts []string
	if n := max(taskCount, len(tasks)); n > 0 {
		parts = append(parts, formatWorkList(n, "background task", "background tasks", tasks))
	}
	if n := max(agentCount, len(agents)); n > 0 {
		parts = append(parts, formatWorkList(n, "subagent", "subagents", agents))
	}
	return strings.Join(parts, "; ")
}

func formatWorkList(total int, one, many string, names []string) string {
	head := plural(total, one, many)
	if len(names) == 0 {
		return head
	}
	listed := strings.Join(names, ", ")
	if total > len(names) {
		return fmt.Sprintf("%s: %s, and %d more", head, listed, total-len(names))
	}
	return fmt.Sprintf("%s: %s", head, listed)
}

// AgyModels asks agy for the available Gemini models through a one-off unit on
// the host's desktop bus, caching the result and falling back to the last
// cached catalog when the live probe cannot run.
func (e *Executor) AgyModels(ctx context.Context) ([]action.CodexModel, error) {
	var probeErr error
	if _, found := launcher.AgyProgram(); found {
		if bin, err := launcherPath(); err == nil {
			var rep launcher.AgyModelsReport
			dir := filepath.Join(hostpaths.New(os.Getenv).Cache(), "agy-models")
			if err := e.runUnit(ctx, bin, agy.ModelsFlag, "listing Gemini models", e.memory.Session,
				launcher.AgyModelsSpec{Dir: dir}, &rep); err != nil {
				probeErr = err
			} else if rep.Error != "" {
				probeErr = errors.New(rep.Error)
			} else if len(rep.Models) > 0 {
				_ = agy.KeepModels(rep.Models, time.Now())
				return convertAgyModels(rep.Models), nil
			}
		} else {
			probeErr = err
		}
	} else {
		probeErr = errors.New("there is no agy to ask: neither AACP_AGY, PATH nor ~/.local/bin/agy has one")
	}
	if cached, ok := agy.ReadModels(); ok && len(cached) > 0 {
		return convertAgyModels(cached), nil
	}
	return nil, probeErr
}

func convertAgyModels(list []agy.Model) []action.CodexModel {
	out := make([]action.CodexModel, 0, len(list))
	for _, m := range list {
		out = append(out, action.CodexModel{
			Model:   m.Model,
			Name:    m.Name,
			Efforts: m.Efforts,
			Effort:  m.Effort,
		})
	}
	return out
}
