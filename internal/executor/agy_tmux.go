package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostproc"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/observer"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

// agyTmux describes a live panel-launched interactive agy session running in tmux.
// It is discovered from /proc/<pid> (environ, cmdline, fd, parent tmux server)
// without writing hooks or settings into the agy home.
type agyTmux struct {
	PID           int
	ProcStart     string
	Name          string
	SessionID     string
	CWD           string
	AgyHome       string
	Contour       string
	Parent        string
	StartModel    string
	StartEffort   string
	StartMode     string
	RemoteControl bool
	PanelTools    bool
}

var (
	agyUUIDRe        = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	agyQuestionHead  = regexp.MustCompile(`^Question\s+(\d+)/(\d+):\s*(.+)$`)
	agyOptCheckRe    = regexp.MustCompile(`^\[([ xX])\]\s*(.*)$`)
	agyHelperSubcmds = map[string]bool{
		"acp": true, "usage": true, "models": true, "login": true, "logout": true,
		"update": true, "remote-control": true, "conversations": true, "help": true,
		"version": true, "auth": true,
	}
	agyEffortWords = map[string]bool{
		"low": true, "medium": true, "high": true, "xhigh": true, "max": true,
	}
	agyModeWords = map[string]bool{
		agy.ModePlan: true, agy.ModeAcceptEdits: true, agy.ModeAuto: true,
	}
)

const agyShiftTabKey = "\x1b[Z"

func (s agyTmux) place() mcp.Place {
	return mcp.Place{ConfigDir: s.AgyHome, Dir: s.CWD}
}

// ------------------------------------------------------------ discovery

func allAgyTmuxSessions() []agyTmux {
	entries, err := os.ReadDir(procDir())
	if err != nil {
		return nil
	}
	var out []agyTmux
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if ts, ok := readAgyTmuxProc(pid); ok {
			out = append(out, ts)
		}
	}
	slices.SortFunc(out, func(a, b agyTmux) int { return a.PID - b.PID })
	return out
}

func readAgyTmuxProc(pid int) (agyTmux, bool) {
	if agyProcComm(pid) != "agy" {
		return agyTmux{}, false
	}
	args, err := procArgs(pid)
	if err != nil || len(args) == 0 {
		return agyTmux{}, false
	}
	rest := args[1:]
	if agyHelperSubcmds[agySubcommand(rest)] {
		return agyTmux{}, false
	}
	ppid, ok := procParent(pid)
	if !ok || ppid <= 1 || agyProcComm(ppid) != "tmux: server" {
		return agyTmux{}, false
	}
	if !isPanelTmuxServer(ppid) {
		return agyTmux{}, false
	}
	name := strings.TrimSpace(hostproc.Getenv(procDir(), pid, launcher.AgySessionEnvName))
	if name == "" {
		return agyTmux{}, false
	}
	start, ok := procStart(pid)
	if !ok || start == "" {
		return agyTmux{}, false
	}
	cwd := procCwd(pid)
	home := agyHomeOfArgs(pid, rest, cwd)
	contour := strings.TrimSpace(hostproc.Getenv(procDir(), pid, launcher.AgyContourEnvName))
	if contour == "" && home != "" {
		if h, ok := registry.AgyHomeOf(home); ok {
			contour = h.Contour
		}
	}
	parent := keptParent(pid, strings.TrimSpace(hostproc.Getenv(procDir(), pid, launcher.ParentEnv)))
	sid := agyConversationOfProc(pid, home, rest)
	startModel, _ := agyFlagValue(rest, "--model")
	startEffort, _ := agyFlagValue(rest, "--effort")
	startMode, _ := agyFlagValue(rest, "--mode")
	return agyTmux{
		PID:           pid,
		ProcStart:     start,
		Name:          name,
		SessionID:     sid,
		CWD:           cwd,
		AgyHome:       home,
		Contour:       contour,
		Parent:        parent,
		StartModel:    startModel,
		StartEffort:   startEffort,
		StartMode:     startMode,
		RemoteControl: slices.Contains(rest, "--remote-control"),
		PanelTools:    hostproc.Getenv(procDir(), pid, agy.MCPOffEnv) != "1",
	}, true
}

func agyProcComm(pid int) string {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(pid), "comm"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// isPanelTmuxServer reports whether a tmux: server pid serves either the user's
// default socket or the panel's terminal socket (matching agent/ctx.py).
func isPanelTmuxServer(pid int) bool {
	args, err := procArgs(pid)
	if err != nil || len(args) == 0 {
		return false
	}
	label, path := "default", ""
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || len(arg) < 2 || !strings.HasPrefix(arg, "-") {
			break
		}
		for at := 1; at < len(arg); at++ {
			flag := arg[at]
			if !strings.ContainsRune("cfLST", rune(flag)) {
				continue
			}
			val := arg[at+1:]
			if val == "" && i+1 < len(args) {
				i++
				val = args[i]
			}
			if flag == 'L' {
				label = val
			} else if flag == 'S' {
				path = val
			}
			break
		}
	}
	if path != "" {
		return false
	}
	return label == "default" || label == panelTermSocket
}

func agySubcommand(args []string) string {
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		switch a {
		case "--gemini_dir", "--gemini-dir", "--model", "--effort", "--mode",
			"--conversation", "-r", "--resume", "-i", "--prompt-interactive",
			"--settings", "--log-file", "--agent", "--project", "--add-dir":
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

func agyFlagValue(args []string, flags ...string) (string, bool) {
	for i, a := range args {
		for _, flag := range flags {
			if v, ok := strings.CutPrefix(a, flag+"="); ok {
				return v, true
			}
			if a == flag && i+1 < len(args) {
				return args[i+1], true
			}
		}
	}
	return "", false
}

func agyHomeOfArgs(pid int, args []string, cwd string) string {
	if v, ok := agyFlagValue(args, "--gemini_dir", "--gemini-dir"); ok && v != "" {
		if !filepath.IsAbs(v) && cwd != "" && filepath.IsAbs(cwd) {
			v = filepath.Join(cwd, v)
		}
		return filepath.Clean(v)
	}
	home := hostproc.Getenv(procDir(), pid, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini")
}

func agyConversationOfProc(pid int, home string, args []string) string {
	if found := hostproc.AgyConversations(procDir(), pid, home); len(found) > 0 {
		return found[0]
	}
	if v, ok := agyFlagValue(args, "--conversation", "-r", "--resume"); ok && agyUUIDRe.MatchString(v) {
		return v
	}
	return ""
}

func agyTmuxByName(target string) []agyTmux {
	var out []agyTmux
	for _, s := range allAgyTmuxSessions() {
		if s.Name == target {
			out = append(out, s)
		}
	}
	return out
}

func agyTmuxByConversation(sid string) (agyTmux, bool) {
	if sid == "" {
		return agyTmux{}, false
	}
	for _, s := range allAgyTmuxSessions() {
		if s.SessionID == sid {
			return s, true
		}
	}
	return agyTmux{}, false
}

func (e *Executor) agyTmuxSession(target string) (*agyTmux, error) {
	found := agyTmuxByName(target)
	if len(found) == 0 {
		return nil, nil
	}
	held := agy.ByName(target)
	claude, _, err := liveSessionsByName(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var codexMatches []string
	if e.codex != nil {
		for _, th := range e.codex.Find(target) {
			if th.Name == target {
				codexMatches = append(codexMatches, fmt.Sprintf("%s (Codex, %s, %s)", th.Name, th.ID, th.Link.Home()))
			}
		}
	}
	if len(found)+len(held)+len(claude)+len(codexMatches) > 1 {
		var names []string
		for _, ts := range found {
			names = append(names, fmt.Sprintf("%s (Gemini tmux, pid %d)", ts.Name, ts.PID))
		}
		for _, sum := range held {
			names = append(names, fmt.Sprintf("%s (Gemini, pid %d)", sum.Name, sum.PID))
		}
		for _, s := range claude {
			names = append(names, fmt.Sprintf("%s (Claude, pid %d)", s.Name, s.PID))
		}
		names = append(names, codexMatches...)
		slices.Sort(names)
		return nil, fmt.Errorf("%w: sessions named %s: %s — it is unclear which one to take", action.ErrSessionAmbiguous,
			target, strings.Join(names, "; "))
	}
	return &found[0], nil
}

// ------------------------------------------------------------ screen-driven TUI parser

// agyComposerAt finds interactive agy's boxed composer (a horizontal rule above
// a prompt line and a horizontal rule below it) and returns its inner body,
// the line index of the closing rule, and whether it was found.
func agyComposerAt(screen string) (body string, endRule int, ok bool) {
	lines := strings.Split(screen, "\n")
	end := agyLastRule(lines, len(lines)-1)
	if end <= 0 {
		return "", -1, false
	}
	// The live composer sits at the very bottom of the screen: at most a
	// hint/status footer appears below its closing rule (never a dialog body
	// or numbered options).
	below := 0
	for _, line := range lines[end+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if agyQuestionHead.MatchString(trimmed) {
			return "", -1, false
		}
		if permOptionRe.MatchString(trimmed) {
			return "", -1, false
		}
		below++
	}
	if below > 2 {
		return "", -1, false
	}
	start := agyLastRule(lines, end-1)
	if start < 0 || end-start > 12 {
		return "", -1, false
	}
	inner := lines[start+1 : end]
	if !promptStarts(inner) {
		return "", -1, false
	}
	for _, line := range inner {
		if strings.HasPrefix(strings.TrimSpace(line), "● ") {
			return "", -1, false
		}
	}
	return strings.Join(inner, "\n"), end, true
}

func agyComposerOnScreen(screen string) bool {
	_, _, ok := agyComposerAt(screen)
	return ok
}

// agyWorkingOnScreen reports whether agy is currently running a turn on screen.
// Interactive agy keeps the boxed composer visible while working and shows
// "Working..." above it and "esc to cancel" on the left of its status bar.
func agyWorkingOnScreen(screen string) bool {
	lines := strings.Split(screen, "\n")
	_, end, ok := agyComposerAt(screen)
	if !ok {
		return false
	}
	for _, line := range lines[end+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "esc to cancel") {
			return true
		}
		break
	}
	start := agyLastRule(lines, end-1)
	for i := start - 1; i >= 0 && start-i <= 4; i-- {
		if strings.Contains(lines[i], "Working...") {
			return true
		}
	}
	return false
}

func agyLastRule(lines []string, from int) int {
	for i := from; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "────") {
			return i
		}
	}
	return -1
}

// parseAgyStatusBar reads mode, model id, and effort from interactive agy's
// bottom status bar (e.g. "accept-edits · Gemini 4 Neon · high" or
// "Gemini 4 Neon · low" when in default/ask mode).
func parseAgyStatusBar(screen string) (mode, model, effort string, ok bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(lines[i])
		if raw == "" {
			continue
		}
		// The status bar sits on the bottom-most non-blank line; its right-hand
		// segment is separated from left-hand hints ("? for shortcuts" or
		// "esc to cancel") by multiple spaces.
		segment := raw
		if idx := strings.LastIndex(raw, "  "); idx >= 0 {
			segment = strings.TrimSpace(raw[idx:])
		}
		parts := strings.Split(segment, " · ")
		for j := range parts {
			parts[j] = strings.TrimSpace(parts[j])
		}
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		if agyModeWords[parts[0]] {
			mode = parts[0]
			parts = parts[1:]
		} else {
			mode = agy.ModeDefault
		}
		if len(parts) == 0 {
			continue
		}
		if len(parts) >= 2 && agyEffortWords[strings.ToLower(parts[len(parts)-1])] {
			effort = strings.ToLower(parts[len(parts)-1])
			parts = parts[:len(parts)-1]
		}
		display := strings.Join(parts, " ")
		if id := agyModelIDFromDisplay(display); id != "" {
			return mode, id, effort, true
		}
		return "", "", "", false
	}
	return "", "", "", false
}

// agyModelIDFromDisplay maps a status-bar model label like "Gemini 4 Neon" to
// its canonical Gemini model id ("gemini-4-neon"), rejecting non-Gemini text.
func agyModelIDFromDisplay(display string) string {
	s := strings.TrimSpace(display)
	if s == "" {
		return ""
	}
	if agy.IsGeminiModel(s) {
		base, _ := agy.SplitModelID(s)
		return base
	}
	slug := strings.ToLower(strings.Join(strings.Fields(s), "-"))
	if agy.IsGeminiModel(slug) {
		base, _ := agy.SplitModelID(slug)
		return base
	}
	return ""
}

// agyPermissionFor reads a tmux agy screen and returns:
//   - nil when the composer is active (idle or working) or a known Question dialog is open;
//   - a parsed Permission when a known permission or workspace-trust dialog is recognized;
//   - Permission{Unknown: true, Raw: ...} when an unrecognized dialog holds the screen.
func agyPermissionFor(screen string) *action.Permission {
	if agyComposerOnScreen(screen) {
		return nil
	}
	if d, ok := parseAgyPermission(screen); ok {
		return &d
	}
	if _, ok := parseAgyQuestion(screen); ok {
		return nil
	}
	if agyUnknownDialogOnScreen(screen) {
		return &action.Permission{Unknown: true, Raw: agyRawDialog(screen)}
	}
	return nil
}

// agyTrustOnScreen reports whether screen displays agy's workspace trust dialog
// and which option currently holds the cursor (1 = Yes, 2 = No).
func agyTrustOnScreen(screen string) (action.Permission, int, bool) {
	if agyComposerOnScreen(screen) {
		return action.Permission{}, 0, false
	}
	lines := strings.Split(screen, "\n")
	var (
		hasQuestion bool
		hasConfirm  bool
		yesLine     string
		noLine      string
		cursor      int
		dir         string
		afterAccess bool
	)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		switch {
		case line == "Accessing workspace:":
			afterAccess = true
		case afterAccess && line != "" && dir == "":
			dir = line
			afterAccess = false
		case line == "Do you trust the contents of this project?":
			hasQuestion = true
		case strings.Contains(line, "Yes, I trust this folder"):
			yesLine = "Yes, I trust this folder"
			if strings.HasPrefix(line, ">") || strings.HasPrefix(line, "❯") {
				cursor = 1
			}
		case strings.Contains(line, "No, exit"):
			noLine = "No, exit"
			if strings.HasPrefix(line, ">") || strings.HasPrefix(line, "❯") {
				cursor = 2
			}
		case strings.Contains(strings.ToLower(line), "enter confirm"):
			hasConfirm = true
		}
	}
	if !hasQuestion || !hasConfirm || yesLine == "" || noLine == "" || cursor == 0 {
		return action.Permission{}, 0, false
	}
	act := []string{}
	if dir != "" {
		act = append(act, dir)
	}
	d := action.Permission{
		Tool:   "Workspace trust",
		Action: act,
		Note:   []string{"Do you trust the contents of this project?"},
		Options: []action.PermOption{
			{N: 1, Text: yesLine, Lasting: true},
			{N: 2, Text: noLine, Lasting: false},
		},
		Raw: []string{},
	}
	d.Fingerprint = permFingerprint(d)
	d.Tail = permSaid(d)
	return d, cursor, true
}

// parseAgyPermission parses interactive agy's permission and trust dialogs from
// captured tmux screen text.
//
// Interactive agy draws permission dialogs with a heading line directly above a
// full-width rule ("Command", "Create file", ...), the action preview and
// question below the rule, numbered options ("> 1. ..."), a navigation hint
// ("↑/↓ Navigate · ..."), and "esc to cancel" on the status bar.
func parseAgyPermission(screen string) (action.Permission, bool) {
	if agyComposerOnScreen(screen) {
		return action.Permission{}, false
	}
	if trust, _, ok := agyTrustOnScreen(screen); ok {
		return trust, true
	}

	rawLines := strings.Split(screen, "\n")
	rule := agyLastRule(rawLines, len(rawLines)-1)
	if rule < 0 {
		return action.Permission{}, false
	}
	heading := ""
	for i := rule - 1; i >= 0 && rule-i <= 2; i-- {
		if t := strings.TrimSpace(rawLines[i]); t != "" {
			heading = t
			break
		}
	}
	if heading == "" || strings.EqualFold(heading, "Question") {
		return action.Permission{}, false
	}

	bodyLines := rawLines[rule+1:]
	trimmed := make([]string, len(bodyLines))
	indents := make([]int, len(bodyLines))
	widths := make([]int, len(bodyLines))
	maxWidth := 0
	for i, raw := range bodyLines {
		trimmed[i] = strings.TrimSpace(raw)
		indents[i] = len(raw) - len(strings.TrimLeft(raw, " "))
		widths[i] = len([]rune(raw))
		if widths[i] > maxWidth {
			maxWidth = widths[i]
		}
	}

	// Find footer ("↑/↓ Navigate" or "esc to cancel") and option 1 above it.
	footer := -1
	for i := len(trimmed) - 1; i >= 0; i-- {
		low := strings.ToLower(trimmed[i])
		if strings.Contains(low, "↑/↓ navigate") || strings.HasPrefix(low, "esc to cancel") {
			footer = i
		}
	}
	if footer <= 0 {
		return action.Permission{}, false
	}
	firstOpt := -1
	for i := footer - 1; i >= 0; i-- {
		if m := permOptionRe.FindStringSubmatch(trimmed[i]); m != nil && m[1] == "1" {
			firstOpt = i
			break
		}
	}
	if firstOpt < 0 {
		return action.Permission{}, false
	}

	// Parse contiguous numbered options between firstOpt and footer.
	var opts []action.PermOption
	seen := map[int]bool{}
	partial := false
	wrapAt := -1
	for i := firstOpt; i < footer; i++ {
		line := trimmed[i]
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "↑/↓ navigate") || strings.HasPrefix(low, "esc to cancel") {
			break
		}
		if m := permOptionRe.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil || seen[n] {
				partial = true
				continue
			}
			seen[n] = true
			text := strings.TrimSpace(m[2])
			opts = append(opts, action.PermOption{N: n, Text: text, Lasting: agyLasting(text)})
			wrapAt = indents[i] + len(m[1]) + 2
			continue
		}
		if wrapAt >= 0 && len(opts) > 0 && indents[i] >= wrapAt {
			glue := " "
			if widths[i-1] >= maxWidth {
				glue = ""
			}
			last := &opts[len(opts)-1]
			last.Text = strings.TrimSpace(last.Text + glue + line)
			last.Lasting = agyLasting(last.Text)
			continue
		}
		partial = true
	}
	if len(opts) == 0 {
		return action.Permission{}, false
	}
	partial = partial || !contiguous(seen)

	// Extract action lines and the prompt question above firstOpt.
	questionLine := ""
	actionEnd := firstOpt
	for i := firstOpt - 1; i >= 0; i-- {
		if trimmed[i] != "" {
			questionLine = trimmed[i]
			actionEnd = i
			break
		}
	}
	act := []string{}
	for i := 0; i < actionEnd; i++ {
		if trimmed[i] == "" {
			continue
		}
		act = append(act, trimmed[i])
	}
	notes := []string{}
	if questionLine != "" {
		notes = append(notes, questionLine)
	}
	if len(act) > permLines {
		act = append(act[:permLines], fmt.Sprintf("… %d more lines", len(act)-permLines))
	}

	d := action.Permission{
		Tool:    heading,
		Action:  act,
		Note:    notes,
		Options: opts,
		Partial: partial,
		Raw:     []string{},
	}
	d.Fingerprint = permFingerprint(d)
	d.Tail = permSaid(d)
	return d, true
}

// agyLasting reports whether an agy permission option grants lasting approval.
// Single-use approvals in agy read "Yes, run command" or "Yes, allow creation",
// while lasting ones carry "always", "persist", or "settings.json". Unfamiliar
// wordings fail safe as lasting so nothing persistent is granted by surprise.
func agyLasting(text string) bool {
	low := strings.ToLower(strings.TrimRight(strings.TrimSpace(text), ". "))
	first, _, _ := strings.Cut(low, ",")
	if first == "no" || first == "deny" || first == "cancel" {
		return false
	}
	for _, mark := range []string{"always", "persist", "settings.json", "switch to", "don't ask", "do not ask"} {
		if strings.Contains(low, mark) {
			return true
		}
	}
	if low == "yes" ||
		strings.HasPrefix(low, "yes, run") ||
		strings.HasPrefix(low, "yes, allow") ||
		strings.HasPrefix(low, "yes, approve") ||
		strings.HasPrefix(low, "yes, once") {
		return false
	}
	return true
}

// agyTUIQuestion is a recognized Question dialog drawn by interactive agy.
type agyTUIQuestion struct {
	Index    int
	Total    int
	Text     string
	Multi    bool
	Options  []string
	WriteInN int // option number for "Write-in...", 0 if absent
}

// parseAgyQuestion recognizes interactive agy's Question dialog (single-select
// and multi-select with "[ ]"/"[x]" checkboxes).
func parseAgyQuestion(screen string) (agyTUIQuestion, bool) {
	if agyComposerOnScreen(screen) {
		return agyTUIQuestion{}, false
	}
	rawLines := strings.Split(screen, "\n")
	rule := agyLastRule(rawLines, len(rawLines)-1)
	if rule < 0 {
		return agyTUIQuestion{}, false
	}
	heading := ""
	for i := rule - 1; i >= 0 && rule-i <= 2; i-- {
		if t := strings.TrimSpace(rawLines[i]); t != "" {
			heading = t
			break
		}
	}
	if !strings.EqualFold(heading, "Question") {
		return agyTUIQuestion{}, false
	}

	var q agyTUIQuestion
	var foundHeader bool
	for _, raw := range rawLines[rule+1:] {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "↑/↓ navigate") || strings.HasPrefix(low, "esc to cancel") {
			if strings.Contains(low, "space toggle") {
				q.Multi = true
			}
			continue
		}
		if !foundHeader {
			if m := agyQuestionHead.FindStringSubmatch(line); m != nil {
				q.Index, _ = strconv.Atoi(m[1])
				q.Total, _ = strconv.Atoi(m[2])
				q.Text = strings.TrimSpace(m[3])
				foundHeader = true
				continue
			}
		}
		if m := permOptionRe.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				continue
			}
			label := strings.TrimSpace(m[2])
			if cm := agyOptCheckRe.FindStringSubmatch(label); cm != nil {
				q.Multi = true
				label = strings.TrimSpace(cm[2])
			}
			if strings.EqualFold(label, "Write-in...") || strings.EqualFold(label, "Write-in") {
				q.WriteInN = n
			} else {
				q.Options = append(q.Options, label)
			}
		}
	}
	if !foundHeader || len(q.Options) == 0 {
		return agyTUIQuestion{}, false
	}
	return q, true
}

// agyUnknownDialogOnScreen detects a non-composer screen holding an unfamiliar
// interactive prompt (onboarding, /config, future agy prompts) so the panel
// surfaces Unknown + Raw instead of guessing or hiding it.
func agyUnknownDialogOnScreen(screen string) bool {
	if agyComposerOnScreen(screen) {
		return false
	}
	lines := strings.Split(screen, "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	start := end - permTail
	if start < 0 {
		start = 0
	}
	for _, raw := range lines[start:end] {
		if permFrameRe.MatchString(raw) && strings.ContainsAny(raw, permCorners) {
			return true
		}
		line := strings.TrimSpace(strings.Map(unbox, raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "> ") || strings.HasPrefix(line, "❯ ") || strings.HasPrefix(line, "› ") {
			return true
		}
		low := strings.ToLower(line)
		for _, hint := range []string{
			"↑/↓ navigate", "enter confirm", "enter select", "enter submit",
			"esc to cancel", "esc to close", "esc clear search/exit",
		} {
			if strings.Contains(low, hint) {
				return true
			}
		}
	}
	return false
}

// agyRawDialog extracts the bottom visible dialog lines for Unknown fallback.
func agyRawDialog(screen string) []string {
	lines := strings.Split(screen, "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end == 0 {
		return nil
	}
	top := 0
	if rule := agyLastRule(lines[:end], end-1); rule >= 0 {
		top = rule
		if rule > 0 && strings.TrimSpace(lines[rule-1]) != "" {
			top = rule - 1
		}
	} else if end > permRawDown {
		top = end - permRawDown
	}
	out := make([]string, 0, end-top)
	for _, raw := range lines[top:end] {
		cleaned := strings.TrimRight(strings.Map(unbox, raw), " ")
		if strings.TrimSpace(cleaned) == "" && len(out) == 0 {
			continue
		}
		out = append(out, cleaned)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return nil
	}
	indent := -1
	for _, line := range out {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, " "))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	if indent > 0 {
		for i, line := range out {
			if len(line) >= indent {
				out[i] = line[indent:]
			} else {
				out[i] = ""
			}
		}
	}
	return out
}

// ------------------------------------------------------------ tmux I/O

// tmuxLoadAndPaste sends text to a tmux pane via load-buffer + paste-buffer -p -d
// followed by Enter, preserving multiline messages and avoiding command-length limits.
func (p tmuxPane) loadAndPaste(ctx context.Context, text string) error {
	if strings.ContainsRune(text, 0) {
		return fmt.Errorf("there is a NUL byte in the text — terminals are not written to like that")
	}
	bufName := fmt.Sprintf("aacp-agy-%d-%d", os.Getpid(), time.Now().UnixNano())
	callCtx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()
	loadCmd := exec.CommandContext(callCtx, tmuxBin(), p.Server.argv("load-buffer", "-b", bufName, "-")...)
	loadCmd.Stdin = strings.NewReader(keystrokes(text))
	if out, err := loadCmd.CombinedOutput(); err != nil {
		said := strings.TrimSpace(string(out))
		if said != "" {
			return fmt.Errorf("tmux load-buffer failed: %w: %s", err, said)
		}
		return fmt.Errorf("tmux load-buffer failed: %w", err)
	}
	if _, err := p.Server.run(ctx, "paste-buffer", "-p", "-d", "-b", bufName, "-t", p.Target); err != nil {
		_, _ = p.Server.run(ctx, "delete-buffer", "-b", bufName)
		return fmt.Errorf("tmux paste-buffer failed: %w", err)
	}
	return p.send(ctx, enterKey)
}

func agyTranscriptPath(home, sid string) string {
	if home == "" || sid == "" {
		return ""
	}
	return filepath.Join(home, "antigravity-cli", "brain", sid, ".system_generated", "logs", "transcript_full.jsonl")
}

func agyTranscriptSize(path string) int64 {
	if path == "" {
		return -1
	}
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

func agyTmuxSendText(ctx context.Context, ts agyTmux, text string) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s accepts no input: %w", ts.Name, err)
	}
	screen, seen := pane.screen(ctx)
	if seen && !agyComposerOnScreen(screen) {
		return "", fmt.Errorf("nothing was typed into %s: %s. Press Esc or answer it in the Terminal tab first",
			ts.Name, withTail("the session is showing a dialog or screen of its own, not its composer", screen))
	}
	tpath := agyTranscriptPath(ts.AgyHome, ts.SessionID)
	wasSize := agyTranscriptSize(tpath)

	if err := pane.loadAndPaste(ctx, text); err != nil {
		return "", fmt.Errorf("session %s did not accept the input: %w", ts.Name, err)
	}

	mark := composerMark(text)
	arrived := false
	deadline := time.Now().Add(arriveWait)
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("the text was typed into %s, but there was no time to confirm it", ts.Name)
		case <-time.After(pastePoll):
		}
		if wasSize >= 0 && agyTranscriptSize(tpath) > wasSize {
			return fmt.Sprintf("typed into %s (tmux), %d characters", ts.Name, utf8.RuneCountInString(text)), nil
		}
		nowScreen, ok := pane.screen(ctx)
		if !ok {
			return fmt.Sprintf("typed into %s (tmux), %d characters; the tmux screen could not be read to confirm", ts.Name, utf8.RuneCountInString(text)), nil
		}
		if !agyComposerOnScreen(nowScreen) || agyWorkingOnScreen(nowScreen) {
			return fmt.Sprintf("typed into %s (tmux), %d characters", ts.Name, utf8.RuneCountInString(text)), nil
		}
		body, _, _ := agyComposerAt(nowScreen)
		packedBody := squeeze(body)
		held := mark != "" && strings.Contains(packedBody, mark)
		if held {
			if !arrived {
				arrived = true
				deadline = time.Now().Add(sendWait)
			}
			_ = pane.send(ctx, enterKey)
		} else if arrived || (mark != "" && strings.Contains(squeeze(nowScreen), mark)) {
			return fmt.Sprintf("typed into %s (tmux), %d characters", ts.Name, utf8.RuneCountInString(text)), nil
		}
		if time.Now().After(deadline) {
			if arrived {
				return "", fmt.Errorf("what was typed stayed in the composer of %s: Enter did not send it within %s", ts.Name, sendWait)
			}
			return fmt.Sprintf("typed into %s (tmux), %d characters", ts.Name, utf8.RuneCountInString(text)), nil
		}
	}
}

// ------------------------------------------------------------ askers

func agyTmuxPermission(ctx context.Context, ts agyTmux) (*action.Permission, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return nil, fmt.Errorf("the screen of session %s cannot be read: %w", ts.Name, err)
	}
	screen, ok := pane.screen(ctx)
	if !ok {
		return nil, fmt.Errorf("the screen of session %s was not captured: the tmux terminal is silent", ts.Name)
	}
	return agyPermissionFor(screen), nil
}

func agyTmuxWindow(ctx context.Context, ts agyTmux) (*action.Window, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return nil, err
	}
	clients, err := foreignClients(ctx, pane.Server, tmuxSessionOf(pane.Target))
	if err != nil {
		return nil, err
	}
	return &action.Window{Open: len(clients) > 0}, nil
}

func (e *Executor) agyTmuxModelsView(ctx context.Context, ts agyTmux) (*action.Models, error) {
	mode, model, effort := ts.StartMode, ts.StartModel, ts.StartEffort
	if pane, err := tmuxPaneFor(ctx, ts.PID); err == nil {
		if screen, ok := pane.screen(ctx); ok {
			if sm, smodel, seff, sok := parseAgyStatusBar(screen); sok {
				mode, model, effort = sm, smodel, seff
			}
		}
	}
	if model == "" {
		tm, te := agyTranscriptModel(ts.AgyHome, ts.SessionID)
		if tm != "" {
			model = tm
		}
		if effort == "" && te != "" {
			effort = te
		}
	}
	out := &action.Models{
		Transport: action.SwitchConsole,
		Agent:     agy.Agent,
		List:      []action.Model{},
		Mode:      agy.PermissionFromACP(mode),
		Effort:    effort,
		Picked:    model,
	}
	if catalog, err := e.AgyModels(ctx); err == nil {
		for _, m := range catalog {
			out.List = append(out.List, action.Model{
				Value:   m.Model,
				Name:    m.Name,
				Efforts: m.Efforts,
				Effort:  m.Effort,
			})
		}
	}
	return out, nil
}

func agyTmuxCommandsView() *action.SessionCommands {
	return &action.SessionCommands{
		Transport: action.SwitchConsole,
		List: []action.SlashCommand{
			{Name: "compact", Description: "Compact conversation history"},
			{Name: "model", Description: "Switch Gemini model"},
			{Name: "effort", Description: "Set reasoning effort"},
		},
	}
}

func agyTmuxStatusView() *action.Status {
	return &action.Status{Transport: action.SwitchConsole}
}

func agyTmuxMcpView(ts agyTmux) (*action.Mcp, error) {
	out, err := agyMcpView(agy.Summary{Summary: stream.Summary{Name: ts.Name}, AgyHome: ts.AgyHome})
	if err != nil {
		return nil, err
	}
	out.Transport = action.SwitchConsole
	return out, nil
}

// ------------------------------------------------------------ actions

func (e *Executor) agyTmuxAction(ctx context.Context, ts agyTmux, req action.Request) (string, error) {
	switch req.Kind {
	case action.SessionSend:
		if req.Asked != "" {
			return "", fmt.Errorf("%s is no codex session: only codex asks a question it does not wait for", ts.Name)
		}
		return agyTmuxSendText(ctx, ts, req.Text)
	case action.SessionFile:
		return agyTmuxFile(ctx, ts, req.Text, req.Files)
	case action.SessionCommand:
		return agyTmuxCommand(ctx, ts, req.Command)
	case action.SessionSet:
		return agyTmuxSet(ctx, ts, req.Setting)
	case action.SessionStop:
		return agyTmuxStop(ctx, ts)
	case action.SessionEscape:
		return agyTmuxEscape(ctx, ts)
	case action.SessionPermit:
		return agyTmuxPermit(ctx, ts, req.Permit)
	case action.SessionAnswer:
		return agyTmuxAnswer(ctx, ts, req.Answer)
	case action.SessionDismiss:
		return agyTmuxDismiss(ctx, ts, req.Answer)
	case action.SessionSwitch:
		return e.agySwitchFromTmux(ctx, ts, req.Switch, req.Project)
	case action.WindowOpen:
		return e.agyTmuxWindowOpen(ctx, ts)
	case action.WindowClose:
		return e.agyTmuxWindowClose(ctx, ts)
	case action.SessionClose:
		return e.agyTmuxClose(ctx, ts, req.Conversation, req.Sleeping)
	case action.SessionRestart:
		detail, _, err := e.agyTmuxRestart(ctx, ts, req)
		return detail, err
	case action.SessionRename:
		return "", fmt.Errorf("session %s runs in tmux: rename it on ACP or open it under the desired name", ts.Name)
	case action.SessionRole:
		return keepRole(ts.place(), ts.Name, *req.Role)
	case action.SessionIntent:
		return keepIntent(ts.place(), ts.Name, req.Intents)
	case action.SessionPin:
		return keepPin(ts.place(), ts.Name, *req.Pin)
	case action.SessionParent:
		return agyTmuxParent(ts, req.Parent)
	case action.SessionDetach:
		return agyTmuxParent(ts, "")
	case action.ObserverStop:
		return e.observerStop(ctx, ts.Name, ts.SessionID, req.Work)
	case action.AlarmCancel:
		return e.alarmCancel(ctx, ts.Name, ts.SessionID, req.Work)
	case action.SecretPut:
		return saveSecret(req.Secret, func(text string) (string, error) {
			if _, err := agyTmuxSendText(ctx, ts, text); err != nil {
				return "", err
			}
			return ts.Name, nil
		})
	case action.SessionLetter:
		return e.agyTmuxLetterTo(ctx, ts, req.From, req.FromCodex, req.Text)
	case action.SessionFreeze, action.SessionThaw:
		return "", fmt.Errorf("session %s runs in tmux: tmux sessions sleep by closing and resuming, not freezing", ts.Name)
	case action.SessionMcp:
		return "", fmt.Errorf("session %s runs in tmux: restart it or switch to ACP to reload MCP servers", ts.Name)
	}
	return "", agyRefusal(ts.Name)
}

func agyTmuxFile(ctx context.Context, ts agyTmux, caption string, files []action.File) (string, error) {
	if len(files) == 0 {
		return "", fmt.Errorf("no file arrived: there is nothing to send")
	}
	var paths, bare []string
	for i := range files {
		path, err := storeFile(&files[i])
		if err != nil {
			return "", fmt.Errorf("%w%s", err, landed(paths))
		}
		paths = append(paths, path)
		if err := storePreview(path, files[i].Preview); err != nil {
			bare = append(bare, fmt.Sprintf("%s (%v)", files[i].Name, err))
		}
	}
	text := strings.Join(append(nonEmpty(caption), paths...), "\n")
	detail, err := agyTmuxSendText(ctx, ts, text)
	if err != nil {
		return "", fmt.Errorf("%w%s", err, landed(paths))
	}
	detail += " · " + describeFiles(files, paths)
	if len(bare) > 0 {
		detail += "; the feed shows a path in place of " + strings.Join(bare, ", ")
	}
	return detail, nil
}

func agyTmuxCommand(ctx context.Context, ts agyTmux, cmd *action.Command) (string, error) {
	if cmd == nil || !action.AgyCommands[cmd.Name] {
		name := ""
		if cmd != nil {
			name = cmd.Name
		}
		return "", fmt.Errorf("/%s is not sent to Gemini from the panel: %s accepts /compact", name, ts.Name)
	}
	if _, err := agyTmuxSendText(ctx, ts, "/"+cmd.Name); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s compacts its context: /compact typed into tmux", ts.Name), nil
}

func agyTmuxSet(ctx context.Context, ts agyTmux, set *action.Setting) (string, error) {
	switch {
	case set == nil:
		return "", fmt.Errorf("no setting arrived: there is nothing to change")
	case set.Scope == action.ScopeDefault:
		return "", fmt.Errorf("%s is a Gemini session: defaults are set on the map, and the panel changes only the live session", ts.Name)
	case set.Plan != nil:
		return "", fmt.Errorf("%s plans in permission mode plan, not a separate plan switch", ts.Name)
	}
	if set.Model != "" {
		if !agy.IsGeminiModel(set.Model) {
			return "", fmt.Errorf("model %q is not a Gemini model", set.Model)
		}
		targetModel := set.Model
		if set.Effort != "" {
			targetModel += "-" + set.Effort
		}
		if _, err := agyTmuxSendText(ctx, ts, "/model "+targetModel); err != nil {
			return "", err
		}
		if set.Effort != "" {
			return fmt.Sprintf("%s runs on %s (effort %s) now", ts.Name, set.Model, set.Effort), nil
		}
		return fmt.Sprintf("%s runs on %s now", ts.Name, set.Model), nil
	}
	if set.Effort != "" {
		if _, err := agyTmuxSendText(ctx, ts, "/effort "+set.Effort); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s runs with effort %s now", ts.Name, set.Effort), nil
	}
	wantMode, ok := agy.PermissionToACP(set.Mode)
	if !ok {
		return "", fmt.Errorf("there is no Gemini permission mode %q; it has %s", set.Mode, strings.Join(agy.PanelModes, ", "))
	}
	return agyTmuxCycleMode(ctx, ts, wantMode, set.Mode)
}

// agyTmuxCycleMode moves interactive agy to wantMode via Shift+Tab, reading the
// status bar before every keypress so keys are never sent blind.
func agyTmuxCycleMode(ctx context.Context, ts agyTmux, wantACP, wantLabel string) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("permission mode of %s cannot be switched: %w", ts.Name, err)
	}
	for step := 0; step <= 4; step++ {
		screen, ok := pane.screen(ctx)
		if !ok {
			return "", fmt.Errorf("the screen of session %s cannot be read — permission mode was not changed blindly", ts.Name)
		}
		if !agyComposerOnScreen(screen) {
			return "", fmt.Errorf("session %s is not at its composer — close the open dialog before changing mode", ts.Name)
		}
		cur, _, _, sok := parseAgyStatusBar(screen)
		if !sok {
			return "", fmt.Errorf("the status bar of session %s was not recognized — permission mode was not changed blindly", ts.Name)
		}
		if cur == wantACP {
			return fmt.Sprintf("%s runs in the %s mode now", ts.Name, wantLabel), nil
		}
		if step == 4 {
			break
		}
		if err := pane.send(ctx, agyShiftTabKey); err != nil {
			return "", fmt.Errorf("Shift+Tab did not reach %s: %w", ts.Name, err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(keyPause):
		}
	}
	return "", fmt.Errorf("session %s did not reach mode %s after cycling Shift+Tab", ts.Name, wantLabel)
}

func agyTmuxStop(ctx context.Context, ts agyTmux) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s accepts no stop: %w", ts.Name, err)
	}
	if err := pane.send(ctx, escKey); err != nil {
		return "", fmt.Errorf("session %s did not accept Esc: %w", ts.Name, err)
	}
	return fmt.Sprintf("%s stopped: Esc sent to the tmux session", ts.Name), nil
}

func agyTmuxEscape(ctx context.Context, ts agyTmux) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s takes no Esc: %w", ts.Name, err)
	}
	screen, seen := pane.screen(ctx)
	if !seen {
		return "", fmt.Errorf("the screen of session %s cannot be read, and Esc would go in blind", ts.Name)
	}
	if agyComposerOnScreen(screen) {
		return fmt.Sprintf("%s: nothing was pressed, its composer is free as it is", ts.Name), nil
	}
	if err := pane.send(ctx, escKey); err != nil {
		return "", fmt.Errorf("session %s did not accept Esc: %w", ts.Name, err)
	}
	deadline := time.Now().Add(freeWait)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(pastePoll):
		}
		after, ok := pane.screen(ctx)
		if !ok {
			return "", fmt.Errorf("Esc went into session %s, and its screen can no longer be read", ts.Name)
		}
		if agyComposerOnScreen(after) {
			return fmt.Sprintf("Esc pressed in %s: its composer is free", ts.Name), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("Esc went into session %s and its composer did not come back: %s", ts.Name, screenTail(after))
		}
	}
}

// agyTmuxPermit answers a recognized permission or workspace-trust dialog in
// interactive agy. It always re-reads the live screen, refuses Unknown dialogs
// and fingerprint mismatches, sends a single digit WITHOUT Enter for numbered
// permission dialogs (empirically confirmed to confirm immediately in agy), and
// navigates + Enter for the unnumbered workspace-trust dialog.
func agyTmuxPermit(ctx context.Context, ts agyTmux, pick *action.Permit) (string, error) {
	if pick == nil {
		return "", fmt.Errorf("it is not said which item to press")
	}
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("the permission prompt of session %s cannot be answered: %w", ts.Name, err)
	}
	screen, ok := pane.screen(ctx)
	if !ok {
		return "", fmt.Errorf("the screen of session %s cannot be read — nothing was pressed blindly", ts.Name)
	}
	d := agyPermissionFor(screen)
	if d == nil {
		return "", fmt.Errorf("session %s is asking nothing — the dialog is already closed", ts.Name)
	}
	if d.Unknown {
		return "", fmt.Errorf("the screen of session %s holds a dialog the panel does not know — nothing is pressed in it blindly", ts.Name)
	}
	if !permSame(d, pick) {
		return "", fmt.Errorf("the dialog of session %s changed while you were looking — look again", ts.Name)
	}
	chosen := -1
	for _, o := range d.Options {
		if o.N == pick.Option {
			chosen = o.N
			break
		}
	}
	if chosen < 0 {
		return "", fmt.Errorf("there is no item %d in the dialog of session %s", pick.Option, ts.Name)
	}

	// Workspace trust has unnumbered options navigated with Up/Down + Enter.
	if _, cursor, isTrust := agyTrustOnScreen(screen); isTrust {
		if chosen != cursor {
			key := workDownKey
			if chosen < cursor {
				key = workUpKey
			}
			if err := pane.send(ctx, key); err != nil {
				return "", fmt.Errorf("the navigation key did not go through: %w", err)
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(keyPause):
			}
		}
		if err := pane.send(ctx, enterKey); err != nil {
			return "", fmt.Errorf("Enter did not go through: %w", err)
		}
		return fmt.Sprintf("item %d confirmed in session %s", chosen, ts.Name), nil
	}

	// Numbered permission dialogs in agy confirm immediately on the single digit.
	if chosen > dialogMax {
		return "", fmt.Errorf("item %d cannot be pressed with a single digit in session %s", chosen, ts.Name)
	}
	if err := pane.send(ctx, strconv.Itoa(chosen)); err != nil {
		return "", fmt.Errorf("the keypress did not go through: %w", err)
	}
	return fmt.Sprintf("item %d pressed in session %s", chosen, ts.Name), nil
}

// agyTmuxAnswer answers an ask_question TUI dialog in interactive agy after
// verifying the Question dialog is actually drawn on screen.
//   - Single-select: single digit alone submits immediately (no Enter).
//   - Multi-select: digits toggle [x] without submitting, then Enter submits.
//   - Write-in: selects the Write-in option digit, pastes text, then Enter.
func agyTmuxAnswer(ctx context.Context, ts agyTmux, ans *action.Answer) (string, error) {
	if ans == nil {
		return "", fmt.Errorf("answer with no options picked")
	}
	for _, note := range ans.Notes {
		if strings.TrimSpace(note) != "" {
			return "", fmt.Errorf("session %s runs in a terminal, and its question dialog has no separate note field — send without the note or write in the conversation", ts.Name)
		}
	}
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("the question of session %s cannot be answered: %w", ts.Name, err)
	}

	for qIdx := 0; qIdx < len(ans.Picks); qIdx++ {
		if qIdx > 0 {
			if err := waitAgyQuestionStep(ctx, pane, qIdx+1); err != nil {
				return "", fmt.Errorf("session %s did not advance to question %d: %w", ts.Name, qIdx+1, err)
			}
		}
		screen, ok := pane.screen(ctx)
		if !ok {
			return "", fmt.Errorf("the screen of session %s cannot be read — nothing was pressed blindly", ts.Name)
		}
		q, shown := parseAgyQuestion(screen)
		if !shown {
			return "", fmt.Errorf("the question dialog is not on the screen of session %s: nothing was pressed", ts.Name)
		}
		if q.Total > 0 && q.Total != len(ans.Picks) {
			return "", fmt.Errorf("there are %d questions on screen, but %d answers arrived", q.Total, len(ans.Picks))
		}
		picks := ans.Picks[qIdx]
		text := ""
		if qIdx < len(ans.Texts) {
			text = strings.TrimSpace(ans.Texts[qIdx])
		}
		if !q.Multi && len(picks) > 1 {
			return "", fmt.Errorf("question %d takes one option, not %d", qIdx+1, len(picks))
		}
		if len(picks) > 0 && text != "" {
			return "", fmt.Errorf("question %d takes either options or write-in text, not both", qIdx+1)
		}
		if text != "" {
			if q.WriteInN <= 0 || q.WriteInN > dialogMax {
				return "", fmt.Errorf("question %d has no single-digit Write-in option on screen", qIdx+1)
			}
			if err := pane.send(ctx, strconv.Itoa(q.WriteInN)); err != nil {
				return "", err
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(keyPause):
			}
			if err := pasteIntoDialog(ctx, pane, text); err != nil {
				return "", err
			}
			if err := pane.send(ctx, enterKey); err != nil {
				return "", err
			}
			continue
		}
		if len(picks) == 0 {
			return "", fmt.Errorf("question %d has no answer", qIdx+1)
		}
		for i, pick := range picks {
			if pick < 1 || pick > len(q.Options) {
				return "", fmt.Errorf("question %d has only %d options, not %d", qIdx+1, len(q.Options), pick)
			}
			if pick > dialogMax {
				return "", fmt.Errorf("option %d cannot be picked with a single digit", pick)
			}
			if i > 0 {
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(keyPause):
				}
			}
			if err := pane.send(ctx, strconv.Itoa(pick)); err != nil {
				return "", err
			}
		}
		if q.Multi {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(keyPause):
			}
			if err := pane.send(ctx, enterKey); err != nil {
				return "", err
			}
		}
	}
	return fmt.Sprintf("answer sent to %s: %s", ts.Name, plural(len(ans.Picks), "question", "questions")), nil
}

func waitAgyQuestionStep(ctx context.Context, pane tmuxPane, wantIndex int) error {
	deadline := time.Now().Add(freeWait)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(keyPause):
		}
		screen, ok := pane.screen(ctx)
		if !ok {
			return fmt.Errorf("the screen could not be read")
		}
		if q, shown := parseAgyQuestion(screen); shown && q.Index == wantIndex {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for question %d", wantIndex)
		}
	}
}

func agyTmuxDismiss(ctx context.Context, ts agyTmux, ans *action.Answer) (string, error) {
	if ans == nil {
		return "", fmt.Errorf("it is not said which question to dismiss")
	}
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("the question of session %s cannot be dismissed: %w", ts.Name, err)
	}
	screen, ok := pane.screen(ctx)
	if !ok {
		return "", fmt.Errorf("the screen of session %s cannot be read — nothing was pressed blindly", ts.Name)
	}
	if _, shown := parseAgyQuestion(screen); !shown {
		return "", fmt.Errorf("the question dialog is not on the screen of session %s: nothing was pressed", ts.Name)
	}
	if err := pane.send(ctx, escKey); err != nil {
		return "", fmt.Errorf("Esc did not reach %s: %w", ts.Name, err)
	}
	return fmt.Sprintf("question dismissed in %s: Esc sent to the tmux session", ts.Name), nil
}

func (e *Executor) agyTmuxWindowOpen(ctx context.Context, ts agyTmux) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s does not live in tmux: %w", ts.Name, err)
	}
	dir, err := paneDir(ctx, pane)
	if err != nil {
		return "", err
	}
	return e.openWindowTo(ctx, pane.Server, dir, tmuxSessionOf(pane.Target))
}

func (e *Executor) agyTmuxWindowClose(ctx context.Context, ts agyTmux) (string, error) {
	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s does not live in tmux: %w", ts.Name, err)
	}
	name := tmuxSessionOf(pane.Target)
	clients, err := foreignClients(ctx, pane.Server, name)
	if err != nil {
		return "", err
	}
	if len(clients) == 0 {
		return "session " + name + " had no windows", nil
	}
	var closed, failed []string
	for _, c := range clients {
		if _, err := pane.Server.run(ctx, "detach-client", "-t", c.TTY); err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", c.TTY, err))
			continue
		}
		closed = append(closed, c.TTY)
	}
	switch {
	case len(closed) == 0:
		return "", fmt.Errorf("the window of session %s did not close: %s", name, strings.Join(failed, "; "))
	case len(failed) > 0:
		return "", fmt.Errorf("detached %s, failed to detach %s", strings.Join(closed, ", "), strings.Join(failed, "; "))
	case len(closed) == 1:
		return "the window of session " + name + " is closed", nil
	default:
		return fmt.Sprintf("windows closed for session %s: %d", name, len(closed)), nil
	}
}

func (e *Executor) agyTmuxClose(ctx context.Context, ts agyTmux, conversation string, sleeping bool) (detail string, err error) {
	if conversation != "" && ts.SessionID != "" && conversation != ts.SessionID {
		return "", fmt.Errorf("session %s runs conversation %s, not %s: a close closes only the conversation it names",
			ts.Name, ts.SessionID, conversation)
	}
	if sleeping && ts.SessionID != "" {
		owner := observer.Owner{Session: ts.Name, Conversation: ts.SessionID, PID: ts.PID, Start: ts.ProcStart, Agy: true}
		defer func() {
			if err != nil {
				err = errors.Join(err, e.Observers().SetAlarmsSleeping(owner, false))
			}
		}()
		if err = e.Observers().SetAlarmsSleeping(owner, true); err != nil {
			return "", err
		}
	}
	return e.closeAgyTmux(ctx, ts)
}

func (e *Executor) closeAgyTmux(ctx context.Context, ts agyTmux) (string, error) {
	var launched tmuxPane
	if pane, err := tmuxPaneFor(ctx, ts.PID); err == nil && pane.launchedAgy(ctx) {
		launched = pane
	}
	if k := konsoleOf(ts.PID); k > 0 {
		_ = e.signal(k, syscall.SIGTERM)
	}
	if err := e.signal(ts.PID, syscall.SIGTERM); err != nil {
		return "", fmt.Errorf("could not send TERM to agy %d of session %s: %w", ts.PID, ts.Name, err)
	}
	if e.waitGone(ctx, ts.PID, e.softWait()) {
		_ = launched.killSession(ctx)
		return fmt.Sprintf("session %s closed gracefully", ts.Name), nil
	}
	return "", fmt.Errorf("session %s did not close within %s: agy %d is still alive", ts.Name, e.softWait(), ts.PID)
}

func (p tmuxPane) launchedAgy(ctx context.Context) bool {
	if p.Target == "" {
		return false
	}
	out, err := p.Server.run(ctx, "display", "-p", "-t", p.Target, "#{pane_start_command}")
	return err == nil && launcher.LaunchedAgy(strings.TrimSpace(out), "")
}

func agyTmuxParent(ts agyTmux, parent string) (string, error) {
	body, err := json.Marshal(stream.ProcessParent{Session: parent, Start: ts.ProcStart})
	if err == nil {
		err = stream.Keep(stream.ProcessParentPath(ts.PID), body)
	}
	if err != nil {
		return "", fmt.Errorf("parent of session %s was not saved: %w", ts.Name, err)
	}
	if parent == "" {
		return fmt.Sprintf("session %s stands on its own now", ts.Name), nil
	}
	return fmt.Sprintf("session %s stands under %s now", ts.Name, parent), nil
}

func (e *Executor) agyTmuxLetterTo(ctx context.Context, ts agyTmux, from string, fromCodex *action.CodexSender, text string) (string, error) {
	sender, err := letterSenderOf(from, fromCodex)
	if err != nil {
		return "", err
	}
	if ts.SessionID != "" && sender.Conversation == ts.SessionID {
		return "", fmt.Errorf("session %s is the one writing: a session writes no letter to itself", ts.Name)
	}
	framed := codexLetter(sender, text)
	if ts.SessionID != "" {
		if owner := stream.OwnerOf(ts.SessionID); owner.Conversation != "" && owner.Conversation == sender.Conversation {
			framed = parentTaskLetter(sender, text)
		}
	}
	if _, err := agyTmuxSendText(ctx, ts, framed); err != nil {
		return "", fmt.Errorf("session %s did not take the letter: %w", ts.Name, err)
	}
	return fmt.Sprintf("a letter from %s to %s (Gemini), %d characters",
		sender.Name, ts.Name, utf8.RuneCountInString(text)), nil
}

func (e *Executor) agyTmuxRestart(ctx context.Context, ts agyTmux, req action.Request) (string, *action.OwnerTransfer, error) {
	if req.Conversation != "" && ts.SessionID != "" && req.Conversation != ts.SessionID {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a restart replaces only the conversation it names",
			ts.Name, ts.SessionID, req.Conversation)
	}
	if req.Resume != "" && ts.SessionID != "" && req.Resume != ts.SessionID {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a restart resumes only its own conversation",
			ts.Name, ts.SessionID, req.Resume)
	}
	if !e.restarting.take(ts.Name) {
		return "", nil, fmt.Errorf("session %s is being restarted already", ts.Name)
	}
	defer e.restarting.give(ts.Name)

	dir, home, contour, parent := ts.CWD, ts.AgyHome, ts.Contour, ts.Parent
	model, effort, mode := agyTmuxLiveSettings(ctx, ts)
	toolsOn := ts.PanelTools
	panelTools := &toolsOn
	rcOn := ts.RemoteControl
	remoteControl := &rcOn
	transport := launcher.TransportTmux
	var launch json.RawMessage
	var warns []string
	var mapIntent string

	if req.Project != nil {
		next, err := chooseProject(ts.Name, req.Project)
		if err != nil {
			return "", nil, err
		}
		dir = next.Path
		launch = next.Launch
		if parent == "" {
			parent = next.Parent
		}
		if h, ok := agyHomeOf(next); ok {
			home, contour = h.Dir, h.Contour
		}
		parsed, pwarns := launcher.ParseAgy(next.Launch)
		warns = append(warns, pwarns...)
		if parsed.Transport != "" {
			transport = parsed.Transport
		}
		panelTools = parsed.PanelTools
		remoteControl = parsed.RemoteControl
		mapIntent = parsed.Intent
		if req.Resume == "" {
			if parsed.Model != "" {
				model = parsed.Model
			}
			if parsed.Effort != "" {
				effort = parsed.Effort
			}
			if parsed.PermissionMode != "" {
				if acpMode := parsed.ACPMode(); acpMode != "" {
					mode = acpMode
				}
			}
		}
	}

	var intent, intentKey string
	if req.Resume != "" {
		intent = req.Text
	} else {
		switch {
		case req.Text != "":
			intent = req.Text
		case req.Clean:
			intent = ""
		default:
			intent = mapIntent
			intentKey = sessionintent.Restart
		}
	}

	var owner stream.SessionOwner
	if ts.SessionID != "" {
		owner = stream.OwnerOf(ts.SessionID)
	}
	if _, err := e.closeAgyTmux(ctx, ts); err != nil {
		return "", nil, fmt.Errorf("the restart stopped at closing, nothing was started: %w", err)
	}
	bin, err := launcherPath()
	if err != nil {
		return "", nil, err
	}
	nextSpec := launcher.Spec{
		Dir:       dir,
		Session:   ts.Name,
		Resume:    req.Resume,
		Launch:    launch,
		ConfigDir: home,
		Parent:    parent,
		IntentKey: intentKey,
		Agy: &launcher.AgySpec{
			Home:          home,
			Contour:       contour,
			Transport:     transport,
			Model:         model,
			Effort:        effort,
			Mode:          mode,
			RemoteControl: remoteControl,
			Intent:        intent,
			PanelTools:    panelTools,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "restarting agy session", e.memory.Session, nextSpec)
	if err != nil {
		return "", nil, fmt.Errorf("session %s closed; the new session did not start: %w", ts.Name, err)
	}
	if err := keepAgyOwner(rep, contour, owner); err != nil {
		warns = append(warns, err.Error())
	}
	var ownership *action.OwnerTransfer
	if req.Resume == "" && ts.SessionID != "" && rep.Conversation != "" && rep.Conversation != ts.SessionID {
		var passErr error
		ownership, passErr = stream.PassOwners(ts.SessionID, stream.SessionOwner{
			Name:         rep.Session,
			Conversation: rep.Conversation,
		})
		if passErr != nil {
			warns = append(warns, "the children's opening records were not all transferred: "+passErr.Error())
		}
	}
	if rep.Session != ts.Name {
		place := ts.place()
		_ = role.Move(role.Dir(), place, ts.Name, rep.Session)
		_ = sessionintent.Move(sessionintent.Dir(), place, ts.Name, rep.Session)
		_ = checklist.Move(checklist.Dir(), place, ts.Name, rep.Session)
	}

	detail := fmt.Sprintf("session %s restarted in agy (%s)", rep.Session, transport)
	if req.Resume != "" {
		detail += ", going on with conversation " + req.Resume
	} else {
		detail += " with an empty context"
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

// ------------------------------------------------------------ ACP <-> tmux switching

// agySwitchFromStream moves a live Gemini ACP holder session to tmux, keeping
// the conversation history, model, effort, permission mode, parent and owner.
func (e *Executor) agySwitchFromStream(ctx context.Context, sum agy.Summary, sw *action.Switch, want *action.Project) (string, error) {
	if sw == nil {
		return "", fmt.Errorf("a switch needs where to move the session")
	}
	if sw.To == action.SwitchStream {
		return "", fmt.Errorf("session %s is on ACP already", sum.Name)
	}
	if sw.To != action.SwitchConsole {
		return "", fmt.Errorf("a session moves to %q or %q, not to %q", action.SwitchConsole, action.SwitchStream, sw.To)
	}
	if sum.SessionID == "" {
		return "", fmt.Errorf("session %s has no conversation id the panel can resume", sum.Name)
	}
	if agyFrozen(sum) {
		if _, err := e.agySleep(ctx, sum, sum.SessionID, false); err != nil {
			return "", err
		}
	}
	st, err := agyState(ctx, sum)
	if err != nil {
		return "", err
	}
	switch {
	case st.Busy:
		return "", fmt.Errorf("session %s is answering right now: a switch would cut the answer off. Switch once it finishes, or stop it first", sum.Name)
	case len(st.Pending) > 0 || st.Ask != nil:
		return "", fmt.Errorf("session %s is waiting for an answer: answer it or put it away first — a switch would drop the request", sum.Name)
	case len(st.Queue) > 0:
		return "", fmt.Errorf("session %s has %s in its queue: let it take them first — a switch would lose them", sum.Name, plural(len(st.Queue), "message", "messages"))
	}

	var prevSpec launcher.Spec
	if len(st.Launched) > 0 {
		_ = json.Unmarshal(st.Launched, &prevSpec)
	}
	dir, home, contour, parent := sum.CWD, sum.AgyHome, sum.Contour, sum.Parent
	launch := prevSpec.Launch
	var panelTools, remoteControl *bool
	if prevSpec.Agy != nil {
		panelTools = prevSpec.Agy.PanelTools
		remoteControl = prevSpec.Agy.RemoteControl
	}
	var warns []string
	if want != nil {
		p, err := chooseProject(sum.Name, want)
		if err != nil {
			return "", err
		}
		if filepath.Clean(dir) != p.Path {
			return "", fmt.Errorf("session %s runs in %s, while its project is %s — the panel would resume it somewhere else",
				sum.Name, dir, p.Path)
		}
		launch = p.Launch
		if parent == "" {
			parent = p.Parent
		}
		parsed, pwarns := launcher.ParseAgy(p.Launch)
		warns = append(warns, pwarns...)
		panelTools = parsed.PanelTools
		remoteControl = parsed.RemoteControl
	} else if len(launch) > 0 {
		parsed, _ := launcher.ParseAgy(launch)
		if remoteControl == nil {
			remoteControl = parsed.RemoteControl
		}
	}

	model, effort, mode := st.Model, st.Effort, st.Mode
	if mode == "" && prevSpec.Agy != nil {
		mode = prevSpec.Agy.Mode
	}
	var kept []string
	if model != "" {
		kept = append(kept, "model "+model)
	}
	if effort != "" {
		kept = append(kept, "effort "+effort)
	}
	if mode != "" {
		kept = append(kept, "mode "+mode)
	}

	owner := stream.OwnerOf(sum.SessionID)
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpClose}); err != nil {
		return "", fmt.Errorf("the switch stopped at closing, nothing was started: %w", err)
	}
	if err := e.waitAgyGone(ctx, sum.Holder, sum.PID); err != nil {
		return "", fmt.Errorf("the switch stopped at closing, nothing was started: %w", err)
	}

	bin, err := launcherPath()
	if err != nil {
		return "", err
	}
	nextSpec := launcher.Spec{
		Dir:       dir,
		Session:   sum.Name,
		Resume:    sum.SessionID,
		Launch:    launch,
		ConfigDir: home,
		Parent:    parent,
		IntentKey: "",
		Agy: &launcher.AgySpec{
			Home:          home,
			Contour:       contour,
			Transport:     launcher.TransportTmux,
			Model:         model,
			Effort:        effort,
			Mode:          mode,
			RemoteControl: remoteControl,
			PanelTools:    panelTools,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "switching agy session to tmux", e.memory.Session, nextSpec)
	if err != nil {
		return "", fmt.Errorf("session %s closed; the conversation did not come up in tmux: %w — it is whole on disk, resume it from the archive",
			sum.Name, err)
	}
	if err := keepAgyOwner(rep, contour, owner); err != nil {
		warns = append(warns, err.Error())
	}

	detail := fmt.Sprintf("session %s moved to tmux, conversation %s", rep.Session, sum.SessionID)
	if len(kept) > 0 {
		detail += "; kept: " + strings.Join(kept, ", ")
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	if sw.Window {
		opened, err := e.openWindowTo(ctx, userTmux, dir, rep.Session)
		if err != nil {
			opened = "WARNING: the window did not open (" + err.Error() + ") — open it with the button in the header"
		}
		detail += "; " + opened
	}
	return detail, nil
}

// agySwitchFromTmux moves a live interactive tmux agy session onto its ACP
// holder (stream), preserving conversation history, model, effort, permission
// mode, parent and owner.
func (e *Executor) agySwitchFromTmux(ctx context.Context, ts agyTmux, sw *action.Switch, want *action.Project) (string, error) {
	if sw == nil {
		return "", fmt.Errorf("a switch needs where to move the session")
	}
	if sw.To == action.SwitchConsole {
		return "", fmt.Errorf("session %s is in tmux already", ts.Name)
	}
	if sw.To != action.SwitchStream {
		return "", fmt.Errorf("a session moves to %q or %q, not to %q", action.SwitchConsole, action.SwitchStream, sw.To)
	}
	if ts.SessionID == "" {
		return "", fmt.Errorf("session %s has no conversation id yet: send a message before moving to ACP", ts.Name)
	}

	pane, err := tmuxPaneFor(ctx, ts.PID)
	if err != nil {
		return "", fmt.Errorf("session %s does not live in tmux: %w", ts.Name, err)
	}
	clients, err := foreignClients(ctx, pane.Server, tmuxSessionOf(pane.Target))
	if err != nil {
		return "", fmt.Errorf("whether a window shows session %s is unknown: %w", ts.Name, err)
	}
	if len(clients) > 0 {
		return "", fmt.Errorf("a window on the host shows session %s and holds it in tmux: close the window first", ts.Name)
	}
	if screen, seen := pane.screen(ctx); seen {
		if !agyComposerOnScreen(screen) {
			return "", fmt.Errorf("session %s is waiting on a dialog: answer it or put it away first — a switch would drop it", ts.Name)
		}
		if agyWorkingOnScreen(screen) {
			return "", fmt.Errorf("session %s is answering right now: a switch would cut the answer off. Switch once it finishes, or stop it first", ts.Name)
		}
	}

	dir, home, contour, parent := ts.CWD, ts.AgyHome, ts.Contour, ts.Parent
	toolsOn := ts.PanelTools
	panelTools := &toolsOn
	var launch json.RawMessage
	var warns []string
	if want != nil {
		p, err := chooseProject(ts.Name, want)
		if err != nil {
			return "", err
		}
		if dir != "" && filepath.Clean(dir) != p.Path {
			return "", fmt.Errorf("session %s runs in %s, while its project is %s — the panel would resume it somewhere else",
				ts.Name, dir, p.Path)
		}
		if dir == "" {
			dir = p.Path
		}
		launch = p.Launch
		if parent == "" {
			parent = p.Parent
		}
		parsed, pwarns := launcher.ParseAgy(p.Launch)
		warns = append(warns, pwarns...)
		if parsed.PanelTools != nil {
			panelTools = parsed.PanelTools
		}
	}

	model, effort, mode := agyTmuxLiveSettings(ctx, ts)
	var kept []string
	if model != "" {
		kept = append(kept, "model "+model)
	}
	if effort != "" {
		kept = append(kept, "effort "+effort)
	}
	if mode != "" {
		kept = append(kept, "mode "+mode)
	}

	owner := stream.OwnerOf(ts.SessionID)
	if _, err := e.closeAgyTmux(ctx, ts); err != nil {
		return "", fmt.Errorf("the switch stopped at closing, nothing was started: %w", err)
	}

	bin, err := launcherPath()
	if err != nil {
		return "", err
	}
	nextSpec := launcher.Spec{
		Dir:       dir,
		Session:   ts.Name,
		Resume:    ts.SessionID,
		Launch:    launch,
		ConfigDir: home,
		Parent:    parent,
		IntentKey: "",
		Agy: &launcher.AgySpec{
			Home:       home,
			Contour:    contour,
			Transport:  launcher.TransportStream,
			Model:      model,
			Effort:     effort,
			Mode:       mode,
			PanelTools: panelTools,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "switching agy session to stream", e.memory.Session, nextSpec)
	if err != nil {
		return "", fmt.Errorf("session %s closed; the conversation did not come up on ACP: %w — it is whole on disk, resume it from the archive",
			ts.Name, err)
	}
	if err := keepAgyOwner(rep, contour, owner); err != nil {
		warns = append(warns, err.Error())
	}

	detail := fmt.Sprintf("session %s moved to the stream, conversation %s", rep.Session, ts.SessionID)
	if len(kept) > 0 {
		detail += "; kept: " + strings.Join(kept, ", ")
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	return detail, nil
}

// agyTmuxLiveSettings resolves the current model, effort, and ACP permission mode
// of a tmux agy session from its live status bar, falling back to transcript tail
// and CLI launch flags so in-session /model, /effort, and Shift+Tab changes travel.
func agyTmuxLiveSettings(ctx context.Context, ts agyTmux) (model, effort, mode string) {
	if pane, err := tmuxPaneFor(ctx, ts.PID); err == nil {
		if screen, ok := pane.screen(ctx); ok {
			if sm, smodel, seff, sok := parseAgyStatusBar(screen); sok {
				mode, model, effort = sm, smodel, seff
			}
		}
	}
	if model == "" || effort == "" {
		tm, te := agyTranscriptModel(ts.AgyHome, ts.SessionID)
		if model == "" && tm != "" {
			model = tm
		}
		if effort == "" && te != "" {
			effort = te
		}
	}
	if model == "" && ts.StartModel != "" {
		base, eff := agy.SplitModelID(ts.StartModel)
		if agy.IsGeminiModel(base) {
			model = base
		}
		if effort == "" && eff != "" {
			effort = eff
		}
	}
	if effort == "" && ts.StartEffort != "" {
		effort = ts.StartEffort
	}
	if mode == "" && ts.StartMode != "" {
		if m, ok := agy.PermissionToACP(ts.StartMode); ok {
			mode = m
		}
	}
	return model, effort, mode
}

// agyTranscriptModel reads the last PLANNER_RESPONSE model and effort from the
// tail of transcript_full.jsonl.
func agyTranscriptModel(home, sid string) (model, effort string) {
	path := agyTranscriptPath(home, sid)
	if path == "" {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > transcriptTailBytes {
		if _, err := f.Seek(-transcriptTailBytes, io.SeekEnd); err == nil {
			_, _ = bufio.NewReader(f).ReadBytes('\n')
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var rec struct {
			Type  string `json:"type"`
			Model string `json:"model"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Type != "PLANNER_RESPONSE" || rec.Model == "" {
			continue
		}
		base, eff := agy.SplitModelID(rec.Model)
		if agy.IsGeminiModel(base) {
			model, effort = base, eff
		}
	}
	return model, effort
}
