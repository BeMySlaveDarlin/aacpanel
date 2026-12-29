package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/contours"
	"aacpanel/internal/guards"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/role"
)

// The prompt stamp: before every prompt the model is told the date, the
// context of its session, the limits of its account and the load of the machine,
// from the collector's snapshot. Without a confirmed automatic restart, it
// also names where to finalize.
// The role of the session comes last, only when the conversation needs to be
// told it (lineRole). Each prompt sweeps the stamp's state files and the role
// marks after stampKeep untouched, so a closed conversation leaves no files
// behind indefinitely.
//
// The cases in deploy/claude/testdata/prompt-stamp.json hold the text to the
// byte. The snapshot follows the collector's python JSON conventions: true
// and false count as 1 and 0 where a number is looked for, a number is
// rounded half to even, and a value said as it is — the limits of an
// account — is said as python's str says it: 41 as 41, 41.0 as 41.0, null as
// None. A value of an unexpected type leaves out only the line it is for.

const (
	stampKeep = 7 * 86400 // seconds a stamp state file stays untouched before it goes
	// policyWait bounds the question to the service: the stamp runs before
	// every prompt, and a loaded service answers in milliseconds, not in this.
	policyWait = 500 * time.Millisecond
	staleSec   = 120      // seconds a snapshot is old before the stamp says so
	diskMin    = 10 << 30 // bytes a disk holds at least to be listed
	gib        = 1 << 30
)

// stampDate is the date line, as time.strftime("[%a %d.%m.%Y %H:%M %z]")
// writes it in the C locale.
const stampDate = "[Mon 02.01.2006 15:04 -0700]"

func stampPrompt(_ string, payload []byte, now time.Time) Reply {
	var p any
	_ = json.Unmarshal(payload, &p)
	fields, _ := p.(map[string]any)
	id, _ := fields["session_id"].(string)
	g := capOf(fields)
	dir := hostcfg.Load().StateDir
	state := readState(filepath.Join(dir, "state.json"))
	unsure := false
	if g.Restart {
		g.Restart = false
		if sessionOf(state, id) != nil {
			cap, automatic, answered := panelRestartPolicy(id)
			g.Restart, unsure = automatic, !answered
			if cap > 0 {
				g.Cap = cap
			}
		}
	}
	limits := lineLimits(state, os.Getenv("CLAUDE_CONFIG_DIR"))
	codexDir, isCodex := codexHome(state, fields)
	if isCodex {
		limits = lineCodexLimits(state, codexDir)
	}
	if fromAgy() {
		limits = lineAgyLimits(state, id, fields)
	}
	lines := stampLines(state, id, limits, g, unsure, now)
	// The role belongs to the main conversation. A payload naming a subagent
	// must not mark it as told: that would keep it from the one it is for.
	if agent, _ := fields["agent_id"].(string); agent == "" {
		row := sessionOf(state, id)
		if role := lineRole(dir, id, row); role != "" {
			lines = append(lines, role)
		}
		if note := lineChecklist(row); note != "" {
			lines = append(lines, note)
		}
		lines = append(lines, takeCards(dir, id)...)
	}
	sweepStamps(dir, float64(now.Unix()-stampKeep))
	return Reply{Context: strings.Join(lines, "\n")}
}

// Directory guards cannot know a session's transport, map membership or
// pause. Only the service can confirm its cycle will handle this conversation;
// answered is false when it could not say — unreachable, slow, or not knowing
// the conversation yet — and that is neither a promise nor a no.
func panelRestartPolicy(id string) (cap int, automatic, answered bool) {
	if id == "" {
		return 0, false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), policyWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(hostcfg.PanelURL(), "/")+"/api/session/restart-policy?conversation="+url.QueryEscape(id), nil)
	if err != nil {
		return 0, false, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, false, false
	}
	defer resp.Body.Close()
	var policy struct {
		Automatic *bool `json:"automatic"`
		Cap       int   `json:"cap"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&policy) != nil || policy.Automatic == nil {
		return 0, false, false
	}
	return policy.Cap, *policy.Automatic, true
}

// lineRole is the role of the session, said once a conversation and again
// when it changes or the conversation is compacted, nothing otherwise. Claude
// keeps the word of the panel's server a conversation started with: a resume
// or a reconnect does not read it again, so a role set or changed after the
// start reaches the model only here. What a conversation was last told — a
// hash of the role and the count of its compactions, from the collector's row
// — lies in role-<conversation>.state and goes with the stamp's sweep. A role
// cleared after it was told is said to be gone, once. A conversation the
// snapshot does not know is told nothing, and nothing is written.
func lineRole(dir, id string, row map[string]any) string {
	if id == "" || row == nil {
		return ""
	}
	path := dir + string(filepath.Separator) + "role-" + id + ".state"
	said, err := os.ReadFile(path)
	told := err == nil
	text, _ := row["role"].(string)
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		if !told {
			return ""
		}
		_ = os.Remove(path)
		return "Role:     none now: the role this session was told is cleared"
	}
	compacts, _ := number(row["compacts"])
	sum := sha256.Sum256([]byte(text))
	mark := hex.EncodeToString(sum[:8]) + ":" + whole(compacts)
	if told && string(said) == mark {
		return ""
	}
	if os.WriteFile(path+".tmp", []byte(mark), 0o666) == nil {
		_ = os.Rename(path+".tmp", path)
	}
	return "Role:     " + text
}

// lineChecklist reminds the model on every prompt while a person edit sits
// unread on the session's checklist. The flag clears when the tool is read or
// called, so no separate state file is needed.
func lineChecklist(row map[string]any) string {
	if row == nil {
		return ""
	}
	if edited, _ := object(row["checklist"])["edited"].(string); edited == "" {
		return ""
	}
	return "Checklist: the person changed it; read it with the checklist tool before going on"
}

// capOf is the guard of the place the session works in, as the panel's map
// says it, or the default cap with no restart where the map names none. A
// linked worktree the map does not name takes the guard of its main
// checkout, as the service's restart cycle does: kept outside the project,
// it would otherwise fall to the contour's own guard.
func capOf(payload map[string]any) action.Guard {
	dir := where(payload)
	g, ok := guards.Of(dir)
	if top, main, linked := linkedWorktree(dir); linked && (!ok || !inside(g.Path, top)) {
		rel, err := filepath.Rel(top, filepath.Clean(dir))
		if err == nil {
			if mg, mok := guards.Of(filepath.Join(main, rel)); mok {
				g, ok = mg, true
			}
		}
	}
	if ok {
		return g
	}
	return action.Guard{Cap: guards.CapDefault}
}

// linkedWorktree is the top of the linked git worktree a directory lies in
// and the main checkout it belongs to, read from git's files as role.Repo
// reads them; linked is false in a main checkout or outside any.
func linkedWorktree(dir string) (top, main string, linked bool) {
	if dir == "" {
		return "", "", false
	}
	for at := filepath.Clean(dir); ; at = filepath.Dir(at) {
		info, err := os.Stat(filepath.Join(at, ".git"))
		if err == nil {
			if info.IsDir() {
				return "", "", false
			}
			common := role.Repo(at)
			if filepath.Base(common) != ".git" {
				return "", "", false
			}
			return at, filepath.Dir(common), true
		}
		if filepath.Dir(at) == at {
			return "", "", false
		}
	}
}

// inside tells whether path is dir or lies under it.
func inside(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimRight(dir, "/")+"/")
}

// where is the directory a session belongs to: the project directory claude
// names for its hooks, not the working directory, which follows every cd the
// agent makes — the cap would jump to whatever project the agent is looking
// into.
func where(payload map[string]any) string {
	if dir := os.Getenv("CLAUDE_PROJECT_DIR"); dir != "" {
		return dir
	}
	if cwd, _ := payload["cwd"].(string); cwd != "" {
		return cwd
	}
	cwd, _ := os.Getwd()
	return cwd
}

// readState is the collector's snapshot, the parts the hooks read, or nil
// when there is none: no file, a file that is not JSON, or not an object.
func readState(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || top == nil {
		return nil
	}
	state := map[string]any{}
	for _, key := range []string{"at", "sessions", "limits", "host"} {
		if part, ok := top[key]; ok {
			state[key] = loose(part)
		}
	}
	return state
}

// loose is a part of the snapshot with its numbers as they are written.
func loose(raw json.RawMessage) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	_ = dec.Decode(&v)
	return v
}

// stampLines are the lines of the stamp, top to bottom.
func stampLines(state map[string]any, id, limits string, g action.Guard, unsure bool, now time.Time) []string {
	lines := []string{now.Format(stampDate)}
	if state == nil {
		lines = append(lines, "The host snapshot is unavailable: the aacpanel collector writes no state")
		return lines
	}
	at, _ := number(state["at"])
	age := seconds(now) - at
	for _, line := range []string{lineContext(state, id, g, unsure), limits, lineResources(state),
		lineDisks(state), lineAlarms(state, id, g)} {
		if line != "" {
			lines = append(lines, line)
		}
	}
	if age > staleSec && len(lines) > 1 {
		lines = append(lines, "          the snapshot is "+whole(age/60)+" min old — is the collector stopped?")
	}
	return lines
}

// lineContext measures context against the model's window, its hard limit.
// A session without automatic restart also sees where to finalize. An
// automatic restart leaves the cap out: anticipating it can stop work short
// of the cycle's threshold and leave the session waiting for another prompt.
// When the panel could not say (unsure), the line names neither: a slow
// answer must not tell a session the panel manages to wind its work down.
func lineContext(state map[string]any, id string, g action.Guard, unsure bool) string {
	s := sessionOf(state, id)
	if s == nil || s["pct"] == nil || !truthy(s["limit"]) {
		return ""
	}
	pct, okPct := number(s["pct"])
	tokens, okTokens := number(s["tokens"])
	limit, okLimit := number(s["limit"])
	if !okPct || !okTokens || !okLimit {
		return ""
	}
	line := "Context:  " + whole(tokens/1000) + "k/" + window(limit) + " (" + fixed(pct) + "%)"
	if !g.Restart && !unsure {
		at := whole(limit * float64(g.Cap) / 100 / 1000)
		line += " · finalize from " + at + "k"
	}
	if known, ok := s["limitKnown"]; ok && !truthy(known) {
		line += " · the model window is not exact"
	}
	return line
}

// window names a window: a round million as 1M — "1000k" does not read as
// the model's limit.
func window(tokens float64) string {
	k := pyRound(tokens / 1000)
	if k >= 1000 && math.Mod(k, 1000) == 0 {
		return whole(math.Floor(k/1000)) + "M"
	}
	return whole(k) + "k"
}

// lineLimits is the subscription limits of the account the session runs
// under: the row whose config directory is the session's own, a contour's or
// the home of an account of a working contour, and the first row for a
// session that names none, which runs on the default one. A directory no row
// is of has no line: the limits of another account are not the session's.
func lineLimits(state map[string]any, configDir string) string {
	limits := object(state["limits"])
	rows := []any{limits}
	if list, ok := limits["contours"].([]any); ok && len(list) > 0 {
		rows = list
	}
	var row map[string]any
	if configDir == "" {
		row, _ = rows[0].(map[string]any)
	} else {
		want := filepath.Clean(configDir)
		for _, candidate := range slices.Concat(rows, accountRows(limits, "claude")) {
			if dir, _ := object(candidate)["configDir"].(string); dir != "" && filepath.Clean(dir) == want {
				row = object(candidate)
				break
			}
		}
	}
	parts := claudeWindows(row)
	if len(parts) == 0 {
		return ""
	}
	said := "Limits:   " + strings.Join(parts, " · ")
	if age, ok := number(row["ageSec"]); ok && age > staleSec {
		said += " (the snapshot is " + whole(age/60) + " min old)"
	}
	return said
}

// accountRows are the rows of the limits of the agent's accounts of the
// working contours.
func accountRows(limits map[string]any, agent string) []any {
	var out []any
	for _, row := range list(limits["accounts"]) {
		if object(row)["agent"] == agent {
			out = append(out, row)
		}
	}
	return out
}

// codexHome first trusts the thread's row, then the CODEX_HOME codex runs
// with, then the installed hook's home. The accounts of a working contour
// read one hooks.json of shared/, whose commands name shared/ as the home
// that installed them: the home of the account is the CODEX_HOME its daemon
// starts with. A default home need not be in the daemon's environment, and
// the installed home names it then. turn_id is a codex extension shared by
// its prompt and Stop payloads; it also identifies hooks installed before the
// home was added to their command.
func codexHome(state, payload map[string]any) (string, bool) {
	id, _ := payload["session_id"].(string)
	row := sessionOf(state, id)
	home, _ := row["codexHome"].(string)
	installed := os.Getenv(CodexHomeEnv)
	turn, _ := payload["turn_id"].(string)
	if row["agent"] != "codex" && installed == "" && turn == "" {
		return "", false
	}
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		home = installed
	}
	if home == "" {
		owner, _ := os.UserHomeDir()
		home = filepath.Join(owner, ".codex")
	}
	return filepath.Clean(home), true
}

// claudeWindows names the windows of claude's limits a row tells; an account
// with no five-hour window open is told the week alone.
func claudeWindows(row map[string]any) []string {
	var parts []string
	for _, w := range []struct{ key, label string }{{"fiveHour", "5h"}, {"sevenDay", "week"}} {
		if pct := object(row[w.key])["pct"]; pct != nil {
			parts = append(parts, w.label+" "+pyStr(pct)+"%")
		}
	}
	return parts
}

// lineCodexLimits is the limits of the codex home a thread runs in: the codex
// block of a contour's row, or the row of an account of a working contour,
// which carries codex's windows itself.
func lineCodexLimits(state map[string]any, home string) string {
	limits := object(state["limits"])
	rows := []any{limits}
	if contours, ok := limits["contours"].([]any); ok && len(contours) > 0 {
		rows = contours
	}
	var blocks []any
	for _, value := range rows {
		blocks = append(blocks, object(value)["codex"])
	}
	// A codex started by hand at the old place of a moved home runs with a
	// link to the home of its account for CODEX_HOME: a home of no row by
	// its path is matched by where it leads.
	candidates := append(blocks, accountRows(limits, "codex")...)
	row := rowOfHome(candidates, func(got string) bool { return filepath.Clean(got) == home })
	if row == nil {
		row = rowOfHome(candidates, func(got string) bool { return realPath(got) == realPath(home) })
	}
	if row == nil {
		return ""
	}
	var parts []string
	for _, value := range list(row["windows"]) {
		w := object(value)
		if w["pct"] == nil {
			continue
		}
		label := "window"
		if mins, ok := number(w["windowMins"]); ok && mins > 0 {
			switch {
			case mins == 7*24*60:
				label = "week"
			case math.Mod(mins, 60) == 0:
				label = whole(mins/60) + "h"
			default:
				label = whole(mins) + "m"
			}
		}
		parts = append(parts, label+" "+pyStr(w["pct"])+"%")
	}
	if len(parts) == 0 {
		parts = claudeWindows(row)
	}
	if len(parts) == 0 {
		return ""
	}
	said := "Limits:   " + strings.Join(parts, " · ")
	if age, ok := number(row["ageSec"]); ok && age > staleSec {
		said += " (the snapshot is " + whole(age/60) + " min old)"
	}
	return said
}

// rowOfHome is the first row whose codexHome is the one same tells.
func rowOfHome(rows []any, same func(string) bool) map[string]any {
	for _, value := range rows {
		if got, _ := object(value)["codexHome"].(string); got != "" && same(got) {
			return object(value)
		}
	}
	return nil
}

// lineAgyLimits is the Gemini quota of the agy home a conversation runs in:
// the matching account row for a working contour, or the gemini block of its
// contour row. Claude's own windows are never read for agy.
func lineAgyLimits(state map[string]any, id string, fields map[string]any) string {
	limits := object(state["limits"])
	if len(limits) == 0 {
		return ""
	}
	sess := sessionOf(state, id)
	home, _ := sess["agyHome"].(string)
	if home == "" {
		artifact, _ := fields["agy_artifact_dir"].(string)
		home = agyHomeFromArtifact(artifact)
	}
	contour, _ := sess["profile"].(string)
	var row map[string]any
	if home != "" {
		clean := filepath.Clean(home)
		accounts := accountRows(limits, "agy")
		for _, candidate := range accounts {
			if dir, _ := object(candidate)["configDir"].(string); dir != "" && filepath.Clean(dir) == clean {
				row = object(candidate)
				break
			}
		}
		if row == nil {
			real := realPath(clean)
			for _, candidate := range accounts {
				if dir, _ := object(candidate)["configDir"].(string); dir != "" && realPath(dir) == real {
					row = object(candidate)
					break
				}
			}
		}
	}
	if row == nil {
		rows := []any{limits}
		if list, ok := limits["contours"].([]any); ok && len(list) > 0 {
			rows = list
		}
		wantContour := contour
		if wantContour == "" {
			personal := agyPersonalHome()
			if home == "" || (personal != "" && (filepath.Clean(home) == filepath.Clean(personal) || realPath(home) == realPath(personal))) {
				wantContour = contours.Personal
			}
		}
		if wantContour != "" {
			for _, candidate := range rows {
				c := object(candidate)
				profile, _ := c["profile"].(string)
				if profile == wantContour || (profile == "" && wantContour == contours.Personal) {
					if g := object(c["gemini"]); len(g) > 0 {
						row = g
						break
					}
				}
			}
		}
	}
	if row == nil {
		return ""
	}
	parts := claudeWindows(row)
	if len(parts) == 0 {
		return ""
	}
	said := "Limits:   " + strings.Join(parts, " · ")
	if age, ok := number(row["ageSec"]); ok && age > staleSec {
		said += " (the snapshot is " + whole(age/60) + " min old)"
	}
	return said
}

// realPath is where a path leads, links resolved; one that leads nowhere is
// itself.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// lineResources is the load of the machine. The temperature stands in
// brackets by its device: a field of its own beside it read as a second
// measure of the same name.
func lineResources(state map[string]any) string {
	host := object(state["host"])
	var parts []string
	if cpu, ok := number(host["cpuPct"]); ok {
		part := "CPU " + fixed(cpu) + "%"
		if temp, ok := number(host["cpuTemp"]); ok {
			part += " (" + fixed(temp) + "°C)"
		}
		parts = append(parts, part)
	}
	if mem, ok := number(object(host["mem"])["pct"]); ok {
		parts = append(parts, "RAM "+fixed(mem)+"%")
	}
	if len(parts) == 0 {
		return ""
	}
	return "Load:     " + strings.Join(parts, " · ")
}

// lineDisks is the use of the three largest disks of diskMin or more.
func lineDisks(state map[string]any) string {
	type disk struct {
		fields map[string]any
		total  float64
	}
	var disks []disk
	for _, d := range list(object(state["host"])["disks"]) {
		fields, ok := d.(map[string]any)
		if !ok || !truthy(fields["total"]) {
			continue
		}
		if total, ok := number(fields["total"]); ok && total >= diskMin {
			disks = append(disks, disk{fields, total})
		}
	}
	slices.SortStableFunc(disks, func(a, b disk) int {
		switch {
		case a.total > b.total:
			return -1
		case a.total < b.total:
			return 1
		}
		return 0
	})
	var said []string
	for _, d := range disks[:min(3, len(disks))] {
		used := 0.0
		if v, ok := d.fields["used"]; ok {
			var isNumber bool
			if used, isNumber = number(v); !isNumber {
				continue
			}
		}
		said = append(said, mount(d.fields)+" "+fixed(used/gib)+"G/"+fixed(d.total/gib)+"G")
	}
	if len(said) == 0 {
		return ""
	}
	return "          Disks " + strings.Join(said, " · ")
}

// lineAlarms names what is wrong. A session past its cap must leave room
// to save its state when the panel asks, including by starting no background work.
func lineAlarms(state map[string]any, id string, g action.Guard) string {
	var alarms []string
	if id != "" && pastCap(state, id, g.Cap) {
		if g.Restart {
			alarms = append(alarms, "CONTEXT past the cap: start no new work, background included; "+
				"the panel asks this session to save its state before the restart")
		} else {
			alarms = append(alarms, "CONTEXT past the cap")
		}
	}
	host := object(state["host"])
	for _, d := range list(host["disks"]) {
		fields, _ := d.(map[string]any)
		if pct, ok := number(fields["pct"]); ok && pct >= 90 {
			alarms = append(alarms, "DISK "+mount(fields)+" "+fixed(pct)+"%")
		}
	}
	if mem, ok := number(object(host["mem"])["pct"]); ok && mem >= 90 {
		alarms = append(alarms, "MEMORY "+fixed(mem)+"%")
	}
	if len(alarms) == 0 {
		return ""
	}
	return "Alarms:   " + strings.Join(alarms, " · ")
}

// pastCap tells whether the session's context is past the cap of its project.
func pastCap(state map[string]any, id string, limit int) bool {
	s := sessionOf(state, id)
	pct, ok := number(s["pct"])
	return ok && truthy(s["limit"]) && pct >= float64(limit)
}

// sessionOf is the collector's row of the session, or nil.
func sessionOf(state map[string]any, id string) map[string]any {
	for _, r := range list(state["sessions"]) {
		row, _ := r.(map[string]any)
		if sid, ok := row["sessionId"].(string); ok && sid == id {
			return row
		}
	}
	return nil
}

// mount is the mount point a disk is said by, ? when the snapshot names none.
func mount(disk map[string]any) string {
	if m, ok := disk["mount"]; ok {
		return pyStr(m)
	}
	return "?"
}

// sweepStamps takes away the stamp state files and the marks of the role written
// before a moment, in seconds. The state directory is shared with the
// collector: only the stamp's own files go.
func sweepStamps(dir string, before float64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		own := strings.HasPrefix(name, "stamp-") || strings.HasPrefix(name, "role-") || strings.HasPrefix(name, cardPrefix)
		if !own || !(strings.HasSuffix(name, ".state") || strings.HasSuffix(name, ".state.tmp")) {
			continue
		}
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && seconds(info.ModTime()) < before {
			_ = os.Remove(path)
		}
	}
}

// ---- JSON as python reads it ----

// object is a value that is an object; a value that is not is an empty one.
func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// list is a value that is a list; a value that is not is an empty one.
func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// number is a value python takes for a number: a number of the JSON, or true
// and false, which python counts as 1 and 0. A number past the range of a
// float is python's infinity.
func number(v any) (float64, bool) {
	switch v := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(v), 64)
		return f, err == nil || errors.Is(err, strconv.ErrRange)
	case float64:
		return v, true
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

// seconds is a moment in seconds of the Unix clock, as time.time() gives it.
func seconds(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e9
}

// pyRound is round(): to the nearest whole number, half to even.
func pyRound(f float64) float64 {
	r := math.RoundToEven(f)
	if r == 0 {
		return 0 // round(-0.4) is 0, not -0
	}
	return r
}

// whole is round(f) as python writes the int it gives.
func whole(f float64) string {
	return strconv.FormatFloat(pyRound(f), 'f', 0, 64)
}

// fixed is f"{f:.0f}": the nearest whole number, half to even, a minus kept
// on a negative that rounds to nought.
func fixed(f float64) string {
	return strconv.FormatFloat(f, 'f', 0, 64)
}

// pyStr is str() of a value of the JSON.
func pyStr(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case string:
		return v
	case json.Number:
		s := string(v)
		if !strings.ContainsAny(s, ".eE") {
			if s == "-0" {
				return "0"
			}
			return s
		}
		f, _ := number(v)
		return pyFloat(f)
	}
	// A list or an object, which python would write as its repr: no
	// snapshot holds one where a value is said.
	raw, _ := json.Marshal(v)
	return string(raw)
}

// pyFloat is repr() of a float: the shortest digits that read back, in
// positional notation from 1e-4 up to 1e16 with ".0" on a whole number, and
// with an exponent of two digits at least outside that.
func pyFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case math.IsNaN(f):
		return "nan"
	}
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	e, _ := strconv.Atoi(exp)
	if e < -4 || e >= 16 {
		return mantissa + "e" + fmt.Sprintf("%+03d", e)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}
