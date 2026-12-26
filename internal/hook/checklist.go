package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/mcp"
	"aacpanel/internal/rundir"
)

// The checklist reminder checks the work since the list was sent only when
// the service confirms that the session is about to wait for the person.
//
// The checklist is the model's own list of steps, kept through the panel's
// checklist tool and shown to the person. It belongs to the session: the
// config directory of the account, the repository claude runs in and the
// session's name, so a session started again under its name, afresh or going
// on with its conversation, in the main checkout or in a worktree of it,
// finds it, and another session of the repository has its own; a session
// without a name is told by its account and its repository alone. Work can
// span many turns while background work keeps the session going, so the
// window starts at the list's timestamp, not the last prompt. The answering
// round is never held again. A failed review holds the turn: a lost review
// must not silently declare an unfinished checklist current.
//
// A checklist with nothing left to do asks nothing, and neither does a
// session that has no checklist tool: a claude started by hand in the same
// place cannot update the checklist. A session has the tool when it sent the
// checklist itself, or when it was started with the tool allowed, as the
// panel starts every session — which is how a session started again after a
// restart is asked about the checklist the one before it left.
//
// The claude whose turn ends is named by its holder or found up the chain of
// the hook's parents, by the file in its config directory, sessions/<pid>.json,
// and only while that file is of the live process. The cases live in
// deploy/claude/testdata/checklist-reminder.json.

const (
	checklistWait = 15 * time.Second
	// checklistTool is the checklist tool of the panel's server.
	checklistTool = "mcp__aacpanel__checklist"
	// claudeAncestors is how far up the chain of its parents the hook looks
	// for the claude running it: claude may start a hook through a shell.
	claudeAncestors = 6
)

var checklistTimeout = checklistWait

// Ordinary readers need only the current turn's tail. A checklist review
// reads back to its own timestamp, which can precede several turns.
var transcriptTail int64 = 4 << 20

// procDir is where the processes are read; parentPID is the process the
// hook was started by. A test puts a /proc and a parent of its own.
var (
	procDir   = "/proc"
	parentPID = os.Getppid
)

// checklistReason is what the model is told instead of stopping.
const checklistReason = "This session is about to wait for the person, and its checklist may not match the work since it was last sent. " +
	"Send it whole with the checklist tool — finished steps done, the step at hand active, wording as things stand now. " +
	"If it already matches, end the turn without a word."

type idleChecklistRequest struct {
	Conversation string           `json:"conversation"`
	Session      string           `json:"session"`
	Message      string           `json:"message"`
	Span         string           `json:"span,omitempty"`
	Checklist    []checklist.Item `json:"checklist,omitempty"`
	Codex        bool             `json:"codex,omitempty"`
}

func checklistItems(list map[string]any) []checklist.Item {
	items, _ := list["items"].([]any)
	steps := make([]checklist.Item, 0, len(items))
	for _, value := range items {
		item := object(value)
		text, _ := item["text"].(string)
		status, _ := item["status"].(string)
		steps = append(steps, checklist.Item{Text: text, Status: status})
	}
	return steps
}

func remindChecklist(_ string, payload []byte, _ time.Time) Reply {
	p, ok := loadNumbers(payload).(map[string]any)
	if !ok {
		return Reply{}
	}
	if event, ok := p["hook_event_name"]; ok && event != "Stop" {
		return Reply{}
	}
	// The turn that follows a hold is the answer to it: it is never held again.
	if truthy(p["stop_hook_active"]) {
		return Reply{}
	}
	if truthy(p["background_tasks"]) {
		return Reply{}
	}
	if _, codex := codexHome(nil, p); codex {
		return remindCodexChecklist(p)
	}
	if fromAgy() {
		return remindAgyChecklist(p)
	}
	id := p["session_id"]
	if !truthy(id) {
		id = ""
	}
	pid, session := claudeOf(id)
	if session == nil {
		return Reply{}
	}
	list, written, ok := readChecklist(claudeConfigDir(), session["cwd"], sessionName(pid, session), session["sessionId"])
	if !ok || !unfinished(list) {
		return Reply{}
	}
	if !pyEqual(list["pid"], json.Number(strconv.Itoa(pid))) && !hasTool(pid) {
		return Reply{}
	}
	message, span, called := checklistSpan(p, written)
	if !called {
		return Reply{}
	}
	conversation, _ := id.(string)
	return reviewIdleChecklist(idleChecklistRequest{Conversation: conversation, Session: sessionName(pid, session), Message: message, Span: span, Checklist: checklistItems(list)})
}

func remindCodexChecklist(p map[string]any) Reply {
	id, _ := p["session_id"].(string)
	file := checklist.ThreadFile(id)
	if file == "" {
		return Reply{}
	}
	path := filepath.Join(checklist.Dir(), file)
	info, err := os.Stat(path)
	if err != nil {
		return Reply{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Reply{}
	}
	list, _ := loadNumbers(raw).(map[string]any)
	if list["sessionId"] != id || !unfinished(list) {
		return Reply{}
	}
	transcript, _ := p["transcript_path"].(string)
	written := checklistWritten(list, info.ModTime())
	turn, _ := p["turn_id"].(string)
	final, _ := p["last_assistant_message"].(string)
	final = strings.TrimSpace(final)
	message, span, called := codexChecklistSpan(id, turn, transcript, final, written)
	if !called {
		return Reply{}
	}
	name := ""
	if len(id) >= 8 {
		name = "codex-" + id[len(id)-8:]
	}
	return reviewIdleChecklist(idleChecklistRequest{Conversation: id, Session: name, Message: message, Span: span, Checklist: checklistItems(list), Codex: true})
}

func codexChecklistSpan(id, turn, transcript, final string, written float64) (message, span string, called bool) {
	var fragments []string
	size := 0
	tipKey := ""
	seenAssistant := ""
	for record := range checklistRecords(transcript) {
		at, known := stampOf(record)
		if !known {
			continue
		}
		if tipKey == "" {
			tipKey = pyStr(record["timestamp"]) + ":" + pyStr(record["type"])
		}
		if at <= written {
			break
		}
		isCall := codexIsToolCall(record)
		called = called || isCall
		if size < action.ChecklistLogMax {
			lines := codexChecklistLines(record, id, seenAssistant == "")
			if len(lines) > 0 {
				if seenAssistant == "" {
					for _, l := range lines {
						if after, ok := strings.CutPrefix(l, "ASSISTANT: "); ok {
							seenAssistant = after
							break
						}
					}
				}
				fragment := strings.Join(lines, "\n")
				if len(fragments) == 0 || fragments[len(fragments)-1] != fragment {
					fragments = append(fragments, fragment)
					size += utf8.RuneCountInString(fragment) + 1
				}
			}
		}
	}
	slices.Reverse(fragments)
	if final != "" && (seenAssistant == "" || seenAssistant != checklistExcerpt(final, 3000)) {
		fragments = append(fragments, "ASSISTANT: "+checklistExcerpt(final, 3000))
	}
	span = capChecklistSpan(fragments)
	if turnUUIDRE.MatchString(turn) {
		message = turn
	} else if tipKey != "" {
		message = syntheticUUID(id, tipKey)
	} else {
		message = syntheticUUID(id, "codex-checklist:"+turn)
	}
	return message, span, called
}

func codexIsToolCall(record map[string]any) bool {
	if record["type"] != "response_item" {
		return false
	}
	payload := object(record["payload"])
	switch payload["type"] {
	case "function_call", "custom_tool_call", "local_shell_call", "web_search_call", "image_generation_call":
		name, _ := payload["name"].(string)
		return name != checklistTool
	}
	return false
}

func codexChecklistLines(record map[string]any, thread string, newestAssistant bool) []string {
	limit := 1400
	if newestAssistant {
		limit = 3000
	}
	if item, ok := codexItem(record, thread); ok {
		switch item["type"] {
		case "UserMessage":
			if text := codexContentText(item["content"], "text"); text != "" {
				return []string{"USER: " + checklistExcerpt(text, 500)}
			}
		case "AgentMessage":
			if item["delivery"] != "async" {
				if text := codexContentText(item["content"], "Text"); text != "" {
					return []string{"ASSISTANT: " + checklistExcerpt(text, limit)}
				}
			}
		}
		return nil
	}
	if record["type"] != "response_item" {
		return nil
	}
	payload := object(record["payload"])
	switch payload["type"] {
	case "message":
		if payload["role"] == "assistant" {
			if text := codexContentText(payload["content"], "output_text"); text != "" {
				return []string{"ASSISTANT: " + checklistExcerpt(text, limit)}
			}
		}
	case "function_call", "custom_tool_call", "local_shell_call", "web_search_call", "image_generation_call":
		name, _ := payload["name"].(string)
		if name == "" {
			name, _ = payload["type"].(string)
		}
		arg := pyStr(payload["arguments"])
		if arg == "" {
			arg = pyStr(payload["input"])
		}
		if arg == "" {
			raw, _ := json.Marshal(payload)
			arg = string(raw)
		}
		return []string{"CALL " + name + ": " + checklistExcerpt(arg, 400)}
	case "function_call_output", "custom_tool_call_output":
		prefix := "  -> "
		text := pyStr(payload["output"])
		if strings.HasPrefix(strings.ToLower(text), "error") {
			prefix = "  ERR "
		}
		if text != "" {
			return []string{prefix + checklistExcerpt(strings.SplitN(text, "\n", 2)[0], 120)}
		}
	}
	return nil
}

func capChecklistSpan(fragments []string) string {
	runes := []rune(strings.Join(fragments, "\n"))
	if len(runes) > action.ChecklistLogMax {
		const cut = "[earlier part cut]\n"
		return cut + string(runes[len(runes)-(action.ChecklistLogMax-len(cut)):])
	}
	return string(runes)
}

func agyHookSession(p map[string]any, id string) (home, cwd, name, transcript string, held bool) {
	sum, isHeld := heldAgySession(id)
	if isHeld {
		home, cwd, name, transcript = sum.AgyHome, sum.CWD, sum.Name, sum.Transcript
	} else {
		cwd, _ = p["cwd"].(string)
		name = strings.TrimSpace(os.Getenv("AACP_SESSION"))
		artifact, _ := p["agy_artifact_dir"].(string)
		home = agyHomeFromArtifact(artifact)
		if home == "" {
			home = agyPersonalHome()
		}
	}
	transcript = agyChecklistTranscript(p, transcript, home, id)
	return home, cwd, name, transcript, isHeld
}

func remindAgyChecklist(p map[string]any) Reply {
	// Subagents and sessions with active background work are not waiting for the person.
	if agent, _ := p["agent_id"].(string); agent != "" {
		return Reply{}
	}
	if idle, ok := p["fully_idle"].(bool); ok && !idle {
		return Reply{}
	}
	id, _ := p["session_id"].(string)
	if id == "" || notSession.MatchString(id) {
		return Reply{}
	}
	home, cwd, name, transcript, held := agyHookSession(p, id)
	if home == "" || cwd == "" {
		return Reply{}
	}
	var list map[string]any
	var written float64
	var ok bool
	if held || name != "" {
		list, written, ok = readChecklist(home, cwd, name, id)
		if ok && name == "" && !pyEqual(list["sessionId"], id) {
			return Reply{}
		}
	} else {
		list, written, ok = readPlaced(home, cwd, "")
		if ok && !pyEqual(list["sessionId"], id) {
			return Reply{}
		}
	}
	if !ok || !unfinished(list) {
		return Reply{}
	}
	message, span, called := agyChecklistSpan(id, transcript, written)
	if !called || strings.TrimSpace(span) == "" || message == "" {
		return Reply{}
	}
	sessName := name
	if sessName == "" && len(id) >= 8 {
		sessName = "agy-" + id[len(id)-8:]
	}
	return reviewIdleChecklist(idleChecklistRequest{Conversation: id, Session: sessName, Message: message, Span: span, Checklist: checklistItems(list)})
}

func agyChecklistTranscript(p map[string]any, holderTranscript, home, id string) string {
	if raw, _ := p["agy_transcript"].(string); raw != "" {
		path := expandHome(raw)
		if filepath.Base(path) == "transcript.jsonl" {
			full := filepath.Join(filepath.Dir(path), "transcript_full.jsonl")
			if _, err := os.Stat(full); err == nil {
				return full
			}
		}
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	if holderTranscript != "" {
		if _, err := os.Stat(holderTranscript); err == nil {
			return holderTranscript
		}
	}
	return filepath.Join(home, "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
}

// heldAgySummary is the subset of an agy holder's state file needed by the
// checklist reminder. Reading it directly avoids an import cycle with stream.
type heldAgySummary struct {
	Agent      string `json:"agent"`
	Name       string `json:"name"`
	SessionID  string `json:"sessionId"`
	Holder     int    `json:"holder"`
	CWD        string `json:"cwd"`
	AgyHome    string `json:"agyHome"`
	Transcript string `json:"transcript"`
}

func heldAgySession(id string) (heldAgySummary, bool) {
	raw, err := os.ReadFile(filepath.Join(rundir.Path("aacpanel-stream"), id+".json"))
	if err != nil {
		return heldAgySummary{}, false
	}
	var sum heldAgySummary
	if json.Unmarshal(raw, &sum) != nil || sum.Agent != "agy" || sum.SessionID != id || sum.Holder <= 0 {
		return heldAgySummary{}, false
	}
	if _, err := os.Stat(filepath.Join(procDir, strconv.Itoa(sum.Holder))); err != nil {
		return heldAgySummary{}, false
	}
	return sum, true
}

func agyChecklistSpan(conversation, path string, written float64) (message, span string, called bool) {
	var fragments []string
	size := 0
	var tipKey string
	for record := range checklistRecords(path) {
		at, known := agyStampOf(record)
		if !known {
			continue
		}
		if tipKey == "" {
			tipKey = pyStr(record["step_index"]) + ":" + pyStr(record["created_at"])
		}
		if at <= written {
			break
		}
		called = called || agyCalledTools(record)
		if size < action.ChecklistLogMax {
			fragment := strings.Join(agyChecklistRecordLines(record), "\n")
			if fragment != "" {
				fragments = append(fragments, fragment)
				size += utf8.RuneCountInString(fragment) + 1
			}
		}
	}
	if tipKey != "" {
		message = agyMessageUUID(conversation, tipKey)
	}
	slices.Reverse(fragments)
	runes := []rune(strings.Join(fragments, "\n"))
	if len(runes) > action.ChecklistLogMax {
		const cut = "[earlier part cut]\n"
		span = cut + string(runes[len(runes)-(action.ChecklistLogMax-len(cut)):])
	} else {
		span = string(runes)
	}
	return message, span, called
}

func agyStampOf(record map[string]any) (float64, bool) {
	if at, ok := record["created_at"].(string); ok && at != "" {
		return stampOf(map[string]any{"timestamp": at})
	}
	return stampOf(record)
}

// agyCalledTools reports whether a PLANNER_RESPONSE record called any tool
// other than the panel's own checklist tool (ignoring checklist avoids false
// triggers when created_at and checklist's second-resolution stamp tie).
func agyCalledTools(record map[string]any) bool {
	if record["type"] != "PLANNER_RESPONSE" {
		return false
	}
	calls, _ := record["tool_calls"].([]any)
	for _, v := range calls {
		c := object(v)
		name, _ := c["name"].(string)
		if name == "" {
			continue
		}
		if name == "call_mcp_tool" {
			args := object(c["args"])
			if args["ServerName"] == mcp.ServerName && args["ToolName"] == "checklist" {
				continue
			}
		}
		return true
	}
	return false
}

func agyChecklistRecordLines(record map[string]any) []string {
	var lines []string
	switch record["type"] {
	case "USER_INPUT":
		if text, _ := record["content"].(string); strings.TrimSpace(text) != "" {
			lines = append(lines, "USER: "+checklistExcerpt(text, 500))
		}
	case "PLANNER_RESPONSE":
		if text, _ := record["content"].(string); strings.TrimSpace(text) != "" {
			lines = append(lines, "ASSISTANT: "+checklistExcerpt(text, 1400))
		}
		calls, _ := record["tool_calls"].([]any)
		for _, v := range calls {
			c := object(v)
			name, _ := c["name"].(string)
			if name == "" {
				continue
			}
			args := object(c["args"])
			label := name
			arg := ""
			if name == "call_mcp_tool" {
				srv, _ := args["ServerName"].(string)
				tool, _ := args["ToolName"].(string)
				if srv != "" && tool != "" {
					label = srv + "/" + tool
				}
				raw, _ := json.Marshal(args["Arguments"])
				arg = string(raw)
			} else if cmd, ok := args["CommandLine"].(string); ok {
				arg = cmd
			} else {
				raw, _ := json.Marshal(args)
				arg = string(raw)
			}
			lines = append(lines, "CALL "+label+": "+checklistExcerpt(arg, 400))
		}
	case "GENERIC":
		prefix := "  -> "
		text := ""
		if errText, _ := record["error"].(string); errText != "" {
			prefix = "  ERR "
			text = errText
		} else {
			if record["status"] == "ERROR" {
				prefix = "  ERR "
			}
			content, _ := record["content"].(string)
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "Created At:") || strings.HasPrefix(trimmed, "Completed At:") {
					continue
				}
				text = trimmed
				break
			}
		}
		if text != "" {
			lines = append(lines, prefix+checklistExcerpt(text, 120))
		}
	}
	return lines
}

// agyMessageUUID derives a deterministic RFC 4122 UUID from a conversation and
// transcript tip key so repeated Stop hooks on the same step deduplicate in
// /api/checklist/idle.
func agyMessageUUID(conversation, tipKey string) string {
	sum := sha256.Sum256([]byte(conversation + "\x00" + tipKey))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

func reviewIdleChecklist(body idleChecklistRequest) Reply {
	block := Reply{Block: checklistReason}
	raw, err := json.Marshal(body)
	if err != nil {
		return block
	}
	ctx, cancel := context.WithTimeout(context.Background(), checklistTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(hostcfg.PanelURL(), "/")+"/api/checklist/idle", bytes.NewReader(raw))
	if err != nil {
		return block
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return block
	}
	defer resp.Body.Close()
	var verdict struct {
		Block *bool `json:"block"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&verdict) != nil || verdict.Block == nil || *verdict.Block {
		return block
	}
	return Reply{}
}

// loadNumbers is a JSON text read with its numbers as they are written, nil
// for one that does not read or is not UTF-8, which python's reading of a
// file, of stdin and of a line of bytes refuses.
func loadNumbers(raw []byte) any {
	if !utf8.Valid(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return v
}

// pyEqual is == of python between two values of the JSON: numbers by their
// value, true and false among them as 1 and 0.
func pyEqual(a, b any) bool {
	if x, ok := number(a); ok {
		y, ok := number(b)
		return ok && x == y
	}
	if _, ok := number(b); ok {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// ---- the claude running the hook ----

// claudeConfigDir is the config directory of the claude running the hook:
// the one it passes on, or its default.
func claudeConfigDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// statOf is the fields of /proc/<pid>/stat after the name of the process,
// nil when there are none to read.
func statOf(pid int) []string {
	raw, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "stat"))
	if err != nil || !utf8.Valid(raw) {
		return nil
	}
	i := bytes.LastIndexByte(raw, ')')
	if i < 0 {
		return nil
	}
	return strings.FieldsFunc(string(raw[i+1:]), pySpace)
}

// ancestors are the processes above the hook, its parent first, init left
// out.
func ancestors() []int {
	var out []int
	pid := parentPID()
	for pid > 1 && len(out) < claudeAncestors && !slices.Contains(out, pid) {
		out = append(out, pid)
		fields := statOf(pid)
		if len(fields) < 2 {
			break
		}
		next, err := strconv.Atoi(fields[1])
		if err != nil {
			break
		}
		pid = next
	}
	return out
}

// sessionFile is the file claude keeps of a process of its, or nil when the
// file is not that process's: another kind of claude's, or one a dead
// process with the same pid left.
func sessionFile(pid int) map[string]any {
	raw, err := os.ReadFile(filepath.Join(claudeConfigDir(), "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return nil
	}
	data, ok := loadNumbers(raw).(map[string]any)
	if !ok || !pyEqual(data["pid"], json.Number(strconv.Itoa(pid))) {
		return nil
	}
	if kind := data["kind"]; kind != nil && kind != "" && kind != "interactive" && kind != "bg" {
		return nil
	}
	fields := statOf(pid)
	if len(fields) < 20 || !truthy(data["procStart"]) || pyStr(data["procStart"]) != fields[19] {
		return nil
	}
	return data
}

// claudeOf is the pid of the claude running the hook and the file it keeps
// of itself, or nothing. The holder names its child explicitly; a settings
// hook takes the nearest process above it with a file. Either must name the
// conversation the hook is for: a
// claude run inside the work of a session has no file of its own, and the
// session above it is not the one whose turn ends.
func claudeOf(id any) (int, map[string]any) {
	if named := os.Getenv(PIDEnv); named != "" {
		pid, err := strconv.Atoi(named)
		if err != nil || pid <= 0 {
			return 0, nil
		}
		if data := sessionFile(pid); data != nil && pyEqual(data["sessionId"], id) {
			return pid, data
		}
		return 0, nil
	}
	for _, pid := range ancestors() {
		if data := sessionFile(pid); data != nil {
			if pyEqual(data["sessionId"], id) {
				return pid, data
			}
			return 0, nil
		}
	}
	return 0, nil
}

// argsOf is the command line of a process, split at its NULs the way python
// splits it: a last empty word after the last NUL.
func argsOf(pid int) []string {
	raw, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil
	}
	return strings.Split(string(raw), "\x00")
}

// hasTool tells whether a claude process was started with the checklist
// tool allowed, as the panel starts every session: a word of its arguments,
// split at white space, commas and equals signs, is the tool.
func hasTool(pid int) bool {
	for _, arg := range argsOf(pid) {
		words := strings.FieldsFunc(arg, func(r rune) bool { return strings.ContainsRune(" \t\n\r\f\v,=", r) })
		if slices.Contains(words, checklistTool) {
			return true
		}
	}
	return false
}

// sessionName is the name of the session of a claude, empty for one started
// without a name: the name claude keeps in the file of the session, or else
// the one the process was started with, in either form claude takes.
func sessionName(pid int, session map[string]any) string {
	if name, ok := session["name"].(string); ok && name != "" {
		return name
	}
	args := argsOf(pid)
	for i, arg := range args {
		for _, flag := range []string{"-n", "--name"} {
			if arg == flag && i+1 < len(args) {
				return args[i+1]
			}
			if after, ok := strings.CutPrefix(arg, flag+"="); ok {
				return after
			}
		}
	}
	return ""
}

// ---- the checklist ----

// readPlaced is the checklist of a session — its account, its repository and
// its name, empty for none — and when its file was written, in seconds of the
// Unix clock as python's stat gives them. It is looked for under the keys the
// executor keeps it by, its repository first and then its directory: a file
// of another place, or that does not read, is none.
func readPlaced(configDir string, cwd any, name string) (map[string]any, float64, bool) {
	dir, ok := cwd.(string)
	if !ok {
		return nil, 0, false
	}
	place := mcp.Place{ConfigDir: configDir, Dir: dir}
	where, _ := place.Clean()
	for _, k := range checklist.Keys(place, name) {
		path := filepath.Join(checklist.Dir(), k.File)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		found, ok := loadNumbers(raw).(map[string]any)
		own, _ := found["name"].(string)
		if !ok || found["configDir"] != where.ConfigDir || found[k.Field] != k.Where || own != name {
			continue
		}
		return found, checklistWritten(found, info.ModTime()), true
	}
	return nil, 0, false
}

func checklistWritten(list map[string]any, fallback time.Time) float64 {
	if at, known := stampOf(map[string]any{"timestamp": list["at"]}); known {
		return at
	}
	return seconds(fallback)
}

func checklistSpan(p map[string]any, written float64) (message, span string, called bool) {
	path, _ := p["transcript_path"].(string)
	final, _ := p["last_assistant_message"].(string)
	final = strings.TrimSpace(final)
	if final != "" {
		message, final = stopAgentText(p)
	}
	var fragments []string
	size := 0
	includedFinal := false
	for record := range checklistRecords(path) {
		if message == "" && record["type"] == "assistant" && !truthy(record["isMeta"]) {
			message, _ = record["uuid"].(string)
		}
		at, known := stampOf(record)
		if !known {
			continue
		}
		if at <= written {
			break
		}
		called = called || calledTools(record)
		if size < action.ChecklistLogMax {
			fragment := strings.Join(checklistRecordLines(record, message), "\n")
			if fragment != "" {
				fragments = append(fragments, fragment)
				size += utf8.RuneCountInString(fragment) + 1
				includedFinal = includedFinal || (final != "" && record["uuid"] == message && agentText(record) == final)
			}
		}
	}
	slices.Reverse(fragments)
	if final != "" && !includedFinal {
		fragments = append(fragments, "ASSISTANT: "+checklistExcerpt(final, 3000))
	}
	runes := []rune(strings.Join(fragments, "\n"))
	if len(runes) > action.ChecklistLogMax {
		const cut = "[earlier part cut]\n"
		span = cut + string(runes[len(runes)-(action.ChecklistLogMax-len(cut)):])
	} else {
		span = string(runes)
	}
	return message, span, called
}

func checklistRecordLines(record map[string]any, message string) []string {
	var lines []string
	if truthy(record["isMeta"]) || truthy(record["isCompactSummary"]) {
		return nil
	}
	role, _ := record["type"].(string)
	if role != "user" && role != "assistant" {
		return nil
	}
	label, limit := "USER", 500
	if role == "assistant" {
		label, limit = "ASSISTANT", 1400
		if record["uuid"] == message {
			limit = 3000
		}
	}
	content := contentOf(record)
	if text, ok := content.(string); ok {
		lines = append(lines, label+": "+checklistExcerpt(text, limit))
		return lines
	}
	blocks, _ := content.([]any)
	for _, value := range blocks {
		b := object(value)
		switch b["type"] {
		case "text":
			text, _ := b["text"].(string)
			lines = append(lines, label+": "+checklistExcerpt(text, limit))
		case "tool_use":
			name, _ := b["name"].(string)
			input := object(b["input"])
			arg, ok := input["command"].(string)
			if !ok {
				raw, _ := json.Marshal(input)
				arg = string(raw)
			}
			lines = append(lines, "CALL "+name+": "+checklistExcerpt(arg, 400))
		case "tool_result":
			prefix := "  -> "
			if truthy(b["is_error"]) {
				prefix = "  ERR "
			}
			text, ok := b["content"].(string)
			if !ok {
				parts, _ := b["content"].([]any)
				for _, part := range parts {
					if s, ok := object(part)["text"].(string); ok {
						text = s
						break
					}
				}
			}
			lines = append(lines, prefix+checklistExcerpt(strings.SplitN(text, "\n", 2)[0], 120))
		}
	}
	return lines
}

// Large tool results can put the call before the ordinary transcript tail.
// Read backwards in chunks until the checklist's timestamp, retaining only
// one line at a time instead of loading the whole conversation into memory.
func checklistRecords(path string) iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		offset, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return
		}
		emit := func(raw []byte) bool {
			record, ok := loadNumbers(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))).(map[string]any)
			return !ok || truthy(record["isSidechain"]) || yield(record)
		}
		var parts [][]byte
		join := func() []byte {
			slices.Reverse(parts)
			raw := bytes.Join(parts, nil)
			parts = nil
			return raw
		}
		for offset > 0 {
			n := min(offset, 64<<10)
			offset -= n
			chunk := make([]byte, n)
			if _, err := f.ReadAt(chunk, offset); err != nil {
				return
			}
			for {
				i := bytes.LastIndexByte(chunk, '\n')
				if i < 0 {
					parts = append(parts, chunk)
					break
				}
				raw := chunk[i+1:]
				if len(parts) > 0 {
					parts = append(parts, raw)
					raw = join()
				}
				if !emit(raw) {
					return
				}
				chunk = chunk[:i]
			}
		}
		emit(join())
	}
}

func checklistExcerpt(text string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit/2]) + " [...] " + string(runes[len(runes)-limit/2:])
}

// readChecklist is the checklist of a session and when its file was written.
// A named session without a file of its own has the checklist kept without a
// name — the one a server that does not tell the sessions of a place apart
// keeps writing — only while its conversation sent it last.
func readChecklist(configDir string, cwd any, name string, id any) (map[string]any, float64, bool) {
	found, written, ok := readPlaced(configDir, cwd, name)
	if !ok && name != "" {
		found, written, ok = readPlaced(configDir, cwd, "")
		if ok && !pyEqual(found["sessionId"], id) {
			return nil, 0, false
		}
	}
	return found, written, ok
}

// unfinished tells whether a step of the checklist is still to do or at work.
func unfinished(list map[string]any) bool {
	items, _ := list["items"].([]any)
	for _, it := range items {
		if item, ok := it.(map[string]any); ok && (item["status"] == checklist.Pending || item["status"] == checklist.Active) {
			return true
		}
	}
	return false
}

// ---- the turn ----

// newestFirst are the records of the tail of a transcript, newest first,
// those of the session's agents left out, each read only when it is asked
// for: a turn is a few records at the end of megabytes. A line that is no
// record is passed over, and so is the first line read when the tail starts
// within it.
func newestFirst(path string) iter.Seq[map[string]any] {
	return newestWithin(path, transcriptTail, nil)
}

// newestWithin reads the records of a tail of the given size, newest first,
// and only the lines keep takes, when it is given: a search for a rare record
// over many megabytes does not decode the rest.
func newestWithin(path string, tail int64, keep func([]byte) bool) iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		size, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return
		}
		if _, err := f.Seek(max(0, size-tail), io.SeekStart); err != nil {
			return
		}
		data, err := io.ReadAll(f)
		if err != nil {
			return
		}
		lines := bytes.Split(data, []byte("\n"))
		if size > tail {
			lines = lines[1:]
		}
		for _, raw := range slices.Backward(lines) {
			if len(bytes.Trim(raw, " \t\n\r\v\f")) == 0 || (keep != nil && !keep(raw)) {
				continue
			}
			// python reads a line of bytes past a mark of UTF-8 at its start.
			record, ok := loadNumbers(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))).(map[string]any)
			if ok && !truthy(record["isSidechain"]) && !yield(record) {
				return
			}
		}
	}
}

// stampOf is the time of a record in seconds of the Unix clock, as python's
// datetime.fromisoformat reads it with a Z for +00:00: the date, a character
// between, the time to the second with a fraction of up to six digits read
// and the rest let go, and the offset, Z, ±hh, ±hhmm or ±hh:mm, or none for
// the local time. python reads more forms of ISO 8601, none of which a
// transcript holds.
func stampOf(record map[string]any) (float64, bool) {
	at, _ := record["timestamp"].(string)
	if at == "" {
		return 0, false
	}
	t, ok := parseISO(strings.ReplaceAll(at, "Z", "+00:00"))
	if !ok {
		return 0, false
	}
	return float64(t.UnixMicro()) / 1e6, true
}

func parseISO(s string) (time.Time, bool) {
	if len(s) < 11 {
		return time.Time{}, false
	}
	_, w := utf8.DecodeRuneInString(s[10:])
	date, clock := s[:10], s[10+w:]
	if len(clock) < 8 {
		return time.Time{}, false
	}
	clock, rest := clock[:8], clock[8:]
	frac := ""
	if len(rest) > 0 && (rest[0] == '.' || rest[0] == ',') {
		n := 1
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		frac, rest = rest[1:min(n, 7)], rest[n:]
	}
	loc := time.Local
	if rest != "" {
		sign := 1
		switch rest[0] {
		case '+':
		case '-':
			sign = -1
		default:
			return time.Time{}, false
		}
		digits := strings.Replace(rest[1:], ":", "", 1)
		if len(digits) != 2 && len(digits) != 4 || strings.Trim(digits, "0123456789") != "" {
			return time.Time{}, false
		}
		h, _ := strconv.Atoi(digits[:2])
		m := 0
		if len(digits) == 4 {
			m, _ = strconv.Atoi(digits[2:])
		}
		if h > 23 || m > 59 {
			return time.Time{}, false
		}
		loc = time.FixedZone("", sign*(h*3600+m*60))
	}
	t, err := time.ParseInLocation("2006-01-02T15:04:05", date+"T"+clock, loc)
	if err != nil {
		return time.Time{}, false
	}
	if frac != "" {
		micro, _ := strconv.Atoi(frac + strings.Repeat("0", 6-len(frac)))
		t = t.Add(time.Duration(micro) * time.Microsecond)
	}
	return t, true
}

// isPrompt tells whether a record starts a turn: a message to the session,
// not a tool's result.
func isPrompt(record map[string]any) bool {
	if record["type"] != "user" || truthy(record["isMeta"]) || truthy(record["isCompactSummary"]) {
		return false
	}
	switch content := contentOf(record).(type) {
	case string:
		return strings.TrimFunc(content, pySpace) != ""
	case []any:
		text, result := false, false
		for _, b := range content {
			if block, ok := b.(map[string]any); ok {
				text = text || block["type"] == "text"
				result = result || block["type"] == "tool_result"
			}
		}
		return text && !result
	}
	return false
}

func calledTools(record map[string]any) bool {
	if record["type"] != "assistant" {
		return false
	}
	blocks, _ := contentOf(record).([]any)
	return slices.ContainsFunc(blocks, func(b any) bool {
		block, ok := b.(map[string]any)
		return ok && block["type"] == "tool_use"
	})
}

func contentOf(record map[string]any) any {
	message, _ := record["message"].(map[string]any)
	return message["content"]
}
