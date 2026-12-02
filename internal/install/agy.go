package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/contours"
	"aacpanel/internal/hook"
	"aacpanel/internal/mcp"
	"aacpanel/internal/shadow"
	"aacpanel/internal/toolset"
)

// ---- agy, as one of the agents ----

// agyAgent is agy, Google's Antigravity CLI: the program its install script
// puts in place, and in each profile the panel's server, the allow rules of
// the panel's tools and the hooks of the kit agy runs. agy keeps its home in
// ~/.gemini of $HOME and takes neither a variable nor a flag to move it, so
// a profile is the HOME agy runs with: the home itself is the personal one,
// any other a shadow of it (package shadow) with a .gemini of its own, the
// contour of its name.
type agyAgent struct{}

// The kinds of the lines agy's wiring records.
const (
	AgyMCP   Kind = "agymcp"   // the panel's MCP server in agy's mcp_config.json; meta: created or orig=<copy>
	AgyAllow Kind = "agyallow" // the allow rules of the panel's tools in agy's settings.json; meta: created or orig=<copy>
	AgyHooks Kind = "agyhooks" // the panel's group of hooks in agy's hooks.json; meta: created or orig=<copy>
	// A profile of agy the installer made, a shadow of the home: data, its
	// conversations in it, which uninstall names and leaves; meta: created.
	AgyProfile Kind = "agyprofile"
)

// agyStepID is the step that wires agy's profiles: the directories of agy's
// it makes in them are agy's wiring too, and go with it.
const agyStepID = "agy"

// agyEnv names in host.env what starts agy. Only the installer reads it: the
// run after keeps a wrapper of the person's own.
const agyEnv = "AACP_AGY"

func (agyAgent) name() string { return "agy" }

// The check finds agy by the answer to its question, as it finds codex.
func (agyAgent) inspect(*checker) {}

func (agyAgent) program(s *Survey) string { return s.agyCommand().Value }

// native takes away what Google's install script puts in place: agy in
// ~/.local/bin. Google documents no removal; the script's own layout is what
// this follows.
func (agyAgent) native() (how, remove string) {
	return "with Google's install script", "rm -f ~/.local/bin/agy"
}

// missing is agy where neither the earlier install, the environment, PATH
// nor Google's install script names a program.
func (agyAgent) missing(s *Survey) (Missing, bool) {
	if s.agyCommand().Value != "" {
		return Missing{}, false
	}
	m := Missing{Name: "agy", Why: "agy sessions get the panel's tools", Command: agyNativeCommand}
	_, curl := s.m.LookPath("curl")
	_, wget := s.m.LookPath("wget")
	if curl != nil && wget != nil {
		// The install script downloads agy with one of them.
		m.Needs = []string{"curl"}
		m.Command = "sudo apt install curl && " + agyNativeCommand
	}
	return m, true
}

func (agyAgent) prerequisite(s *Survey, m Missing) Question {
	note := "agy sessions get the panel's tools. Google's install script puts agy into ~/.local/bin as you, without root, checks the download against the sum its release names, and has agy put ~/.local/bin on PATH in the profile of your shell and take an alias named agy out of it."
	label := "Yes — as you, no root needed"
	if len(m.Needs) > 0 {
		label = "Yes — as you; " + strings.Join(m.Needs, " ") + " with apt, in the root step"
		note += " It downloads agy with curl or wget, and the machine has neither: the root step installs curl."
	}
	return prerequisite(m, "agy is not installed. Install it with Google's install script?", note, label)
}

// wired tells whether a profile the earlier install named carries the
// panel's server, the allow rules of its tools or its hooks.
func (agyAgent) wired(s *Survey) bool {
	return slices.ContainsFunc(s.agyHomesNamed(), func(profile string) bool {
		return len(agyTraces(s.m, profile)) > 0
	})
}

func (agyAgent) flagged(r *Run) bool { return r.answers("--agy", "--agy-home", "--install-agy") }

func (agyAgent) blocks() []agentBlock {
	return []agentBlock{{ID: BlockY, Title: "Antigravity", Asks: []string{"agy", "agyhomes"}}}
}

func (agyAgent) questions(s *Survey, _ BlockID) []Question { return s.agy() }

func (agyAgent) steps(in *Install, at stage) []*Step {
	switch {
	case at == stageInstall && in.S.installsAgy():
		return []*Step{in.agyInstallStep()}
	case at == stageWire:
		return []*Step{in.agyStep()}
	}
	return nil
}

func (agyAgent) plan(s *Survey, at stage) []PlanRow {
	switch {
	case at == stageInstall && s.installsAgy():
		return []PlanRow{planLine("agy, with Google's install script", TagNew)}
	case at != stageWire:
		return nil
	}
	var dirs []string
	var made []PlanRow
	for _, p := range s.agyHomes() {
		dirs = append(dirs, s.Facts.Short(agyHome(p)))
		if _, err := s.m.Stat(p); err != nil {
			made = append(made, planLine("the profile "+s.Facts.Short(p)+", a shadow of your home", TagNew))
		}
	}
	// The heading names agy's directory in each profile, the lines under it
	// the files there: three full paths a profile do not fit a line.
	rel := func(file func(string) string) string {
		r, _ := filepath.Rel(agyHome(""), file(""))
		return r
	}
	return append([]PlanRow{
		{Text: "In agy settings — " + strings.Join(dirs, ", "), Head: true},
		{Text: "  · MCP server in " + rel(agyMCPFile)},
		{Text: "  · " + count(len(agyRules()), "tool") + " approved in " + rel(agySettingsFile)},
		{Text: "  · " + count(len(agyHooks(s.Has)), "hook") + " in " + rel(agyHooksFile)},
	}, made...)
}

// values name agy's own profile by its .gemini: the profile is the home, and
// "~" reads as the whole of it.
func (agyAgent) values(s *Survey) [][]string {
	profiles := ""
	if g, ok := s.Value("agyhomes"); ok {
		var dirs []string
		for _, p := range s.agyHomes() {
			if p == s.Facts.Account.Home {
				p = agyHome(p)
			}
			dirs = append(dirs, s.Facts.Short(p))
		}
		profiles = "profiles " + strings.Join(dirs, ", ") + s.src(g)
	}
	return [][]string{{s.shown("agy", "agy "), profiles}}
}

// mind says how agy signs in: nothing on the machine tells whether it has,
// and asking agy costs a request to its model.
func (agyAgent) mind(s *Survey) []string {
	return []string{"agy signs in on its first start: " + s.agyStart()}
}

func (agyAgent) warnings(*Survey) []string { return nil }

// links are, for each profile, its tools, its hooks and, for a shadow, the
// shadow itself: a link whose entry left the home is a profile in which
// something agy's commands reach for is not there.
func (agyAgent) links(in *Install, _ *Run) []chainLink {
	var out []chainLink
	hooks := len(agyHooks(in.wiring().has))
	for _, p := range in.S.agyHomes() {
		if p != in.home() {
			out = append(out, in.agyShadowLink(p))
		}
		if miss := in.agyMiss(p, AgyMCP, AgyAllow); miss != "" {
			out = append(out, broken("./install.sh wires agy again.", "agy tools: %s", miss))
		} else {
			out = append(out, pass("agy tools in %s: the server %s listed, %s allowed", in.short(agyHome(p)),
				mcp.ServerName, count(len(agyRules()), "tool")))
		}
		switch miss := in.agyMiss(p, AgyHooks); {
		case miss != "":
			out = append(out, broken("./install.sh wires agy again.", "agy hooks: %s", miss))
		case hooks > 0:
			out = append(out, pass("agy hooks in %s: %s of the kit", in.short(agyHooksFile(p)), count(hooks, "hook")))
		}
	}
	return out
}

// agyShadowLink is the link of the check of a profile that is a shadow.
func (in *Install) agyShadowLink(profile string) chainLink {
	r, err := shadow.LookAgy(in.home(), profile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return broken("./install.sh makes it.", "agy profile %s is not there", in.short(profile))
	case err != nil:
		return broken("./install.sh tidies the profile again.", "agy profile %s: %s", in.short(profile), err)
	case len(r.Unlinked) > 0:
		return broken("./install.sh tidies the profile again.", "agy profile %s links to what left the home: %s",
			in.short(profile), strings.Join(r.Unlinked, ", "))
	}
	return pass("agy profile %s: a shadow of the home", in.short(profile))
}

func (agyAgent) traces(in *Install) []trace {
	var out []trace
	for _, p := range in.S.agyHomes() {
		out = append(out, agyTraces(in.M, p)...)
	}
	return out
}

// agyTraces are the panel's server, rules and hooks a profile holds.
func agyTraces(m Machine, profile string) []trace {
	var out []trace
	if raw, err := m.ReadFile(agyMCPFile(profile)); err == nil && agyHasServer(raw) {
		out = append(out, trace{AgyMCP, agyMCPFile(profile), ""})
	}
	if raw, err := m.ReadFile(agySettingsFile(profile)); err == nil && agyHasRules(raw) {
		out = append(out, trace{AgyAllow, agySettingsFile(profile), ""})
	}
	if raw, err := m.ReadFile(agyHooksFile(profile)); err == nil && agyHasHooks(raw) {
		out = append(out, trace{AgyHooks, agyHooksFile(profile), ""})
	}
	return out
}

// contours are the profiles, each the contour of its name: the home itself
// the personal one, ~/.gemini-profiles/work work — with the codex home and
// the claude account of that name, one contour.
func (agyAgent) contours(s *Survey) []contour {
	var out []contour
	for _, p := range s.agyHomes() {
		out = append(out, contour{Dir: agyHome(p), Name: contours.NameOfAgyHome(p, s.Facts.Account.Home)})
	}
	return out
}

func (agyAgent) undos() map[Kind]func(*Run, Entry) error {
	return map[Kind]func(*Run, Entry) error{AgyMCP: undoAgyMCP, AgyAllow: undoAgyAllow, AgyHooks: undoAgyHooks, AgyProfile: undoNothing}
}

// owns tells whether a line is of the wiring of agy's profiles, the
// directories the wiring made and the profiles it made among them.
func (agyAgent) owns(e Entry) bool {
	switch Kind(e.Kind) {
	case AgyMCP, AgyAllow, AgyHooks, AgyProfile:
		return true
	case Dir:
		return e.Step == agyStepID
	}
	return false
}

func (agyAgent) removal(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(AgyMCP) {
		out = append(out, rm.short(e.Target)+": the server "+mcp.ServerName+" taken out")
	}
	for _, e := range rm.of(AgyAllow) {
		out = append(out, rm.short(e.Target)+": the allow rules of the panel's tools taken out")
	}
	for _, e := range rm.of(AgyHooks) {
		out = append(out, rm.short(e.Target)+": the hooks "+agyGroup+" taken out")
	}
	return out
}

// left are the profiles the installer made: data, with the conversations
// agy keeps in their .gemini. rm -r takes the links of a shadow, not what
// they lead to.
func (agyAgent) left(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(AgyProfile) {
		if fileThere(e.Target) {
			out = append(out, "the agy profile "+rm.short(e.Target)+", its conversations in .gemini with it: rm -r "+rm.short(e.Target))
		}
	}
	return out
}

// unwire takes the panel's server, rules and hooks out of every profile,
// and then the directories the wiring made, the deepest first, once nothing
// else lives in them: one agy has filled since is agy's. A profile the
// installer made stays whole: left names it.
func (agyAgent) unwire(rm *Removal, r *Run) error {
	if len(rm.of(AgyMCP, AgyAllow, AgyHooks)) == 0 {
		r.Say(Note, "the manifest holds no agy settings")
		return nil
	}
	for _, e := range rm.of(AgyMCP) {
		if err := undoAgyMCP(r, e); err != nil {
			return err
		}
		r.Say(Pass, "no "+mcp.ServerName+" server in "+rm.short(e.Target))
	}
	for _, e := range rm.of(AgyAllow) {
		if err := undoAgyAllow(r, e); err != nil {
			return err
		}
		r.Say(Pass, "no allow rules of the panel's tools in "+rm.short(e.Target))
	}
	for _, e := range rm.of(AgyHooks) {
		if err := undoAgyHooks(r, e); err != nil {
			return err
		}
		r.Say(Pass, "no hooks "+agyGroup+" in "+rm.short(e.Target))
	}
	dirs := rm.of(Dir)
	for i := len(dirs) - 1; i >= 0; i-- {
		if dirs[i].Step != agyStepID {
			continue
		}
		// ENOTEMPTY counts as ErrExist.
		if err := os.Remove(dirs[i].Target); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// ---- agy's home ----

// agy reads the MCP servers of every project from config/mcp_config.json of
// its home, {"mcpServers": {"<name>": {"command", "args", "env", ...}}} — a
// file it makes empty, and has no command to add a server to — and asks the
// person before every call of a tool of a server unless an allow rule of
// antigravity-cli/settings.json, mcp(<server>/<tool>), lets it run. The
// wiring puts the panel's server into the first with the command, the
// arguments and the state directory of claude's, and into the second the
// rules of the tools a thread of codex the panel starts calls without
// asking. A server of the name already there is the panel's: its command,
// arguments and environment are put in place where they stand, the rest of
// its entry stays. Both files are JSON the wiring edits keeping the order of
// their keys, as it edits claude's settings; agy writes settings.json for its
// user alone, and so does the wiring.

// agyHome is agy's directory in a profile, the HOME agy runs with.
func agyHome(profile string) string { return filepath.Join(profile, shadow.AgyOwn) }

func agyMCPFile(profile string) string {
	return filepath.Join(agyHome(profile), "config", "mcp_config.json")
}

func agySettingsFile(profile string) string {
	return filepath.Join(agyHome(profile), "antigravity-cli", "settings.json")
}

func agyHooksFile(profile string) string {
	return filepath.Join(agyHome(profile), "config", "hooks.json")
}

// agyRules are the allow rules of the panel's tools in agy's settings.
func agyRules() []string {
	var out []string
	for _, tool := range toolset.CodexAllowed() {
		out = append(out, "mcp("+mcp.ServerName+"/"+tool+")")
	}
	return out
}

// WireAgyServer puts the panel's server into an mcp_config.json of agy. A
// file that needs nothing comes back as it was, and changed says whether
// anything had to change; a file that does not parse, or holds the servers
// or the panel's in another shape than an object, is an error.
func WireAgyServer(raw []byte, want mcpServer) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	servers := o.child("mcpServers")
	if servers == nil {
		return nil, false, errors.New("mcpServers is not an object")
	}
	v, there := servers.get(mcp.ServerName)
	entry, ok := v.(*object)
	switch {
	case there && !ok:
		return nil, false, fmt.Errorf("the server %s is not an object", mcp.ServerName)
	case !there:
		entry = &object{}
		servers.set(mcp.ServerName, entry)
	}
	changed := !there
	if c, ok := entry.get("command"); !ok || c != want.Command {
		entry.set("command", want.Command)
		changed = true
	}
	if args, ok := jsonStrings(entry.get("args")); !ok || !slices.Equal(args, want.Args) {
		list := []any{}
		for _, a := range want.Args {
			list = append(list, a)
		}
		entry.set("args", list)
		changed = true
	}
	v, hasEnv := entry.get("env")
	env, _ := v.(*object)
	switch {
	case len(want.Env) == 0 && hasEnv:
		entry.del("env")
		changed = true
	case len(want.Env) > 0 && (env == nil || !sameEnv(env, want.Env)):
		env = &object{}
		for _, k := range slices.Sorted(maps.Keys(want.Env)) {
			env.set(k, want.Env[k])
		}
		entry.set("env", env)
		changed = true
	}
	if !changed {
		return raw, false, nil
	}
	return encodeSettings(o), true, nil
}

// UnwireAgyServer takes the panel's server out of an mcp_config.json of agy;
// the servers go with it when it was the last.
func UnwireAgyServer(raw []byte) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	v, _ := o.get("mcpServers")
	servers, ok := v.(*object)
	if !ok {
		return raw, false, nil
	}
	if _, there := servers.get(mcp.ServerName); !there {
		return raw, false, nil
	}
	servers.del(mcp.ServerName)
	if len(servers.members) == 0 {
		o.del("mcpServers")
	}
	return encodeSettings(o), true, nil
}

// agyHasServer tells whether an mcp_config.json names the panel's server.
func agyHasServer(raw []byte) bool {
	o, err := parseSettings(raw)
	if err != nil {
		return false
	}
	v, _ := o.get("mcpServers")
	servers, ok := v.(*object)
	if !ok {
		return false
	}
	_, there := servers.get(mcp.ServerName)
	return there
}

// WireAgyRules puts the rules into permissions.allow of agy's settings.json,
// each once, after the person's. A file that needs nothing comes back as it
// was; one that does not parse, or holds the permissions or the list in
// another shape, is an error.
func WireAgyRules(raw []byte, rules []string) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	if v, ok := o.get("permissions"); ok {
		perms, isObject := v.(*object)
		if !isObject {
			return nil, false, errors.New("permissions is not an object")
		}
		if l, ok := perms.get("allow"); ok {
			if _, isList := l.([]any); !isList {
				return nil, false, errors.New("permissions.allow is not a list")
			}
		}
	}
	if !allow(o, rules) {
		return raw, false, nil
	}
	return encodeSettings(o), true, nil
}

// UnwireAgyRules takes the rules out of permissions.allow; the list and the
// permissions go only when that emptied them.
func UnwireAgyRules(raw []byte, rules []string) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	if !disallow(o, rules) {
		return raw, false, nil
	}
	return encodeSettings(o), true, nil
}

// agyHasRules tells whether agy's settings.json allows a tool of the panel.
func agyHasRules(raw []byte) bool {
	o, err := parseSettings(raw)
	if err != nil {
		return false
	}
	v, _ := o.get("permissions")
	perms, ok := v.(*object)
	if !ok {
		return false
	}
	rules := agyRules()
	return slices.ContainsFunc(perms.list("allow"), func(e any) bool {
		s, ok := e.(string)
		return ok && slices.Contains(rules, s)
	})
}

// jsonStrings is a JSON list of strings as one, and whether it is one.
func jsonStrings(v any, there bool) ([]string, bool) {
	list, ok := v.([]any)
	if !there || !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// sameEnv tells whether a JSON object holds the strings of want, and only
// them.
func sameEnv(env *object, want map[string]string) bool {
	if len(env.members) != len(want) {
		return false
	}
	for _, m := range env.members {
		if s, ok := m.Val.(string); !ok || want[m.Key] != s {
			return false
		}
	}
	return true
}

// sameJSON tells whether two files of JSON read the same, their keys in the
// same order.
func sameJSON(a, b []byte) bool {
	oa, err := parseSettings(a)
	if err != nil {
		return false
	}
	ob, err := parseSettings(b)
	return err == nil && bytes.Equal(encodeSettings(oa), encodeSettings(ob))
}

// ---- the hooks of agy ----

// agy runs the hooks of config/hooks.json of its home: groups by their name,
// each of events, an event a list of handlers {"type": "command", "command",
// "timeout"} — and for PreToolUse a list of {"matcher": <a pattern of tool
// names>, "hooks": [handlers]}. The wiring puts the hooks of the kit agy runs
// into a group of the panel's own, aacpanel: its events are the panel's, put
// in place as the kit has them, and the other keys of the group — enabled,
// which the person may set false — and every other group stay as they are.
// Each command carries hook.AgyEnv, which has the executor read agy's
// protocol. The checklist nudge is not among them: it finds the checklist of
// a session and the work since by the files of claude's or codex's sessions,
// and agy keeps neither.

// agyGroup is the name of the panel's group of hooks.
const agyGroup = mcp.ServerName

// agyHooks are the hooks of the kit agy runs, of the parts has says are
// checked.
func agyHooks(has func(string) bool) []kitHook {
	var out []kitHook
	for _, h := range kitHooks {
		if h.Agy && has(h.Part) {
			out = append(out, h)
		}
	}
	return out
}

// agyGroupOf is the panel's group as the wiring writes it.
func agyGroupOf(w Wiring) *object {
	group := &object{}
	for _, h := range agyHooks(w.has) {
		handler := &object{}
		handler.set("type", "command")
		handler.set("command", hook.AgyEnv+"=1 "+w.command(h))
		handler.set("timeout", json.Number(strconv.Itoa(h.Timeout)))
		var entry any = handler
		if h.Matcher != "" {
			matched := &object{}
			matched.set("matcher", hook.AgyTool(h.Matcher))
			matched.set("hooks", []any{handler})
			entry = matched
		}
		event := hook.AgyEvent(h.Event)
		list, _ := group.get(event)
		entries, _ := list.([]any)
		group.set(event, append(entries, entry))
	}
	return group
}

// agyHookEvents are agy's events the panel's group may hold.
var agyHookEvents = []string{"SessionStart", "PreToolUse", "PreInvocation", "PostToolUse", "PostInvocation", "Stop"}

// WireAgyHooks puts the panel's group of hooks into agy's hooks.json: the
// events of the kit's hooks in, the events of none out, a group of nothing
// out with them. A file that needs nothing comes back as it was; one that
// does not parse, or holds the panel's group in another shape than an
// object, is an error.
func WireAgyHooks(raw []byte, w Wiring) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	v, there := o.get(agyGroup)
	group, ok := v.(*object)
	if there && !ok {
		return nil, false, fmt.Errorf("the hooks %s are not an object", agyGroup)
	}
	want := agyGroupOf(w)
	changed := false
	switch {
	case !there && len(want.members) == 0:
	case !there:
		o.set(agyGroup, want)
		changed = true
	default:
		for _, event := range agyHookEvents {
			have, has := group.get(event)
			wanted, wants := want.get(event)
			switch {
			case wants && (!has || !sameJSONValue(have, wanted)):
				group.set(event, wanted)
				changed = true
			case !wants && has:
				group.del(event)
				changed = true
			}
		}
		// A group left with nothing but whether it is enabled goes.
		if !slices.ContainsFunc(group.members, func(m member) bool { return m.Key != "enabled" }) {
			o.del(agyGroup)
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	return encodeSettings(o), true, nil
}

// UnwireAgyHooks takes the panel's group out of agy's hooks.json.
func UnwireAgyHooks(raw []byte) ([]byte, bool, error) {
	o, err := parseSettings(raw)
	if err != nil {
		return nil, false, err
	}
	if _, there := o.get(agyGroup); !there {
		return raw, false, nil
	}
	o.del(agyGroup)
	return encodeSettings(o), true, nil
}

// agyHasHooks tells whether agy's hooks.json holds the panel's group.
func agyHasHooks(raw []byte) bool {
	o, err := parseSettings(raw)
	if err != nil {
		return false
	}
	_, there := o.get(agyGroup)
	return there
}

// sameJSONValue tells whether two values of JSON read the same.
func sameJSONValue(a, b any) bool {
	return bytes.Equal(encodeSettings(&object{members: []member{{"v", a}}}), encodeSettings(&object{members: []member{{"v", b}}}))
}

// ---- the step ----

// agyFile is a file of agy's home the wiring edits: the kind of its line,
// what the panel puts in it, and the edit that does.
type agyFile struct {
	kind Kind
	path string
	what string
	wire func([]byte) ([]byte, bool, error)
}

func (in *Install) agyFiles(profile string) []agyFile {
	want, w := in.mcpWant(), in.wiring()
	return []agyFile{
		{AgyMCP, agyMCPFile(profile), "the server " + mcp.ServerName, func(raw []byte) ([]byte, bool, error) { return WireAgyServer(raw, want) }},
		{AgyAllow, agySettingsFile(profile), "the allow rules of the panel's tools", func(raw []byte) ([]byte, bool, error) { return WireAgyRules(raw, agyRules()) }},
		{AgyHooks, agyHooksFile(profile), "the hooks " + agyGroup, func(raw []byte) ([]byte, bool, error) { return WireAgyHooks(raw, w) }},
	}
}

// agyMiss says what the files of a profile of the kinds — all of them for
// none — lack of the wiring of this install, nothing when they hold it all.
// A file not there lacks nothing when the wiring puts nothing in it.
func (in *Install) agyMiss(profile string, kinds ...Kind) string {
	for _, f := range in.agyFiles(profile) {
		if len(kinds) > 0 && !slices.Contains(kinds, f.kind) {
			continue
		}
		raw, err := in.M.ReadFile(f.path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return in.short(f.path) + ": " + err.Error()
		}
		_, changed, err := f.wire(raw)
		switch {
		case err != nil:
			return in.short(f.path) + ": " + err.Error()
		case changed && raw == nil:
			return in.short(f.path) + " is not there"
		case changed:
			return in.short(f.path) + " holds no " + f.what + " of this install"
		}
	}
	return ""
}

func (in *Install) agyStep() *Step {
	return &Step{ID: agyStepID, Title: "Antigravity tools",
		Done: func(*Run) (bool, error) {
			for _, p := range in.S.agyHomes() {
				if !in.agyShadowTidy(p) || in.agyMiss(p) != "" {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			for _, p := range in.S.agyHomes() {
				if err := in.agyProfile(r, p); err != nil {
					return err
				}
				if err := in.wireAgy(r, p); err != nil {
					return err
				}
			}
			return nil
		},
		Verify: func(r *Run) error {
			for _, p := range in.S.agyHomes() {
				if !in.agyShadowTidy(p) {
					return &Failed{Diagnosis: "the agy profile " + in.short(p) + " is not a shadow of the home after it was tidied",
						Fix: []string{"./install.sh tidies the profile again."}}
				}
				if miss := in.agyMiss(p); miss != "" {
					return &Failed{Diagnosis: miss + " after the wiring", Fix: []string{"./install.sh wires agy again."}}
				}
				r.Say(Pass, fmt.Sprintf("%s · the server %s, %s allowed, %s", in.short(agyHome(p)), mcp.ServerName,
					count(len(agyRules()), "tool"), count(len(agyHooks(in.wiring().has)), "hook")))
			}
			return nil
		},
		Undo: UndoKind,
	}
}

// agyShadowTidy tells whether a profile is in line with the home: the home
// itself, or a shadow a tidy has nothing to do in.
func (in *Install) agyShadowTidy(profile string) bool {
	if profile == in.home() {
		return true
	}
	r, err := shadow.LookAgy(in.home(), profile)
	return err == nil && r.Clean()
}

// agyProfile makes a profile that is not there a shadow of the home, with a
// .gemini of its own, and brings one that is there in line with the home.
// The profile is on record before it is made; its .gemini is part of it, and
// stays with it.
func (in *Install) agyProfile(r *Run, profile string) error {
	if profile == in.home() {
		return nil
	}
	if _, err := os.Stat(profile); errors.Is(err, fs.ErrNotExist) {
		if err := r.Once(AgyProfile, profile, "created"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	res, err := shadow.Agy(in.home(), profile)
	if err != nil {
		return &Failed{Diagnosis: "the agy profile " + in.short(profile) + " was not made a shadow of the home: " + err.Error(),
			Fix: []string{"A profile is a directory of its own, outside the home's own entries: name another with --agy-home."}}
	}
	if err := os.Mkdir(agyHome(profile), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if !res.Clean() {
		r.Change(profile)
	}
	if len(res.Linked) > 0 {
		r.Say(Pass, in.short(profile)+" · "+count(len(res.Linked), "link")+" to the home")
	}
	if len(res.Unlinked) > 0 {
		r.Say(Pass, in.short(profile)+" · the links to what left the home taken out: "+strings.Join(res.Unlinked, ", "))
	}
	if len(res.Apart) > 0 {
		r.Say(Note, in.short(profile)+" holds "+strings.Join(res.Apart, ", ")+" of its own: agy's commands there see it, not the home's")
	}
	return nil
}

// wireAgy puts the panel's server, the allow rules of its tools and its
// hooks into a profile. The files are all edited before any is written: one
// that does not parse, or holds what the wiring edits in another shape,
// leaves them all as they are. The first change of each keeps it aside, or
// marks it made by the installer, and the directories it makes are on
// record too.
func (in *Install) wireAgy(r *Run, profile string) error {
	type edit struct {
		agyFile
		out   []byte
		there bool
	}
	var edits []edit
	for _, f := range in.agyFiles(profile) {
		raw, err := in.M.ReadFile(f.path)
		there := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		out, changed, err := f.wire(raw)
		if err != nil {
			return &Failed{Diagnosis: "agy's settings are left as they are: " + in.short(f.path) + ": " + err.Error(),
				Fix: []string{"Fix the file, or take the key out, and run ./install.sh again."}}
		}
		if !changed {
			r.Say(Pass, in.short(f.path)+" · in place already")
			continue
		}
		edits = append(edits, edit{f, out, there})
	}
	for _, e := range edits {
		if err := in.makeDirs(r, filepath.Dir(e.path)); err != nil {
			return err
		}
		if !r.Recorded(e.kind, e.path) {
			meta := "created"
			if e.there {
				b, err := in.backup(e.path)
				if err != nil {
					return fmt.Errorf("%s was not kept aside before the change: %w", e.path, err)
				}
				meta = "orig=" + b
			}
			if err := r.Record(e.kind, e.path, meta); err != nil {
				return err
			}
		}
		if err := writeKeeping(e.path, e.out); err != nil {
			return err
		}
		r.Say(Pass, in.short(e.path)+" · "+e.what)
	}
	return nil
}

// undoAgyMCP takes the panel's server out of agy's mcp_config.json.
func undoAgyMCP(r *Run, e Entry) error {
	return undoAgyFile(r, e, UnwireAgyServer, "the server "+mcp.ServerName)
}

// undoAgyHooks takes the panel's group of hooks out of agy's hooks.json.
func undoAgyHooks(r *Run, e Entry) error {
	return undoAgyFile(r, e, UnwireAgyHooks, "the hooks "+agyGroup)
}

// undoAgyAllow takes the allow rules of the panel's tools out of agy's
// settings.json.
func undoAgyAllow(r *Run, e Entry) error {
	return undoAgyFile(r, e, func(raw []byte) ([]byte, bool, error) { return UnwireAgyRules(raw, agyRules()) },
		"the allow rules of the panel's tools")
}

// undoAgyFile takes the panel's part out of a file of agy's home, whatever
// agy and the person wrote there since. A file the installer made that holds
// nothing else goes; one that, the panel out, reads as it read before the
// installer gets the copy kept aside back, byte for byte, the layout agy
// may have given it since with it. A file that does not parse keeps the
// panel's part.
func undoAgyFile(r *Run, e Entry, unwire func([]byte) ([]byte, bool, error), what string) error {
	raw, err := os.ReadFile(e.Target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	out, changed, err := unwire(raw)
	if err != nil {
		r.Say(Warn, e.Target+": "+err.Error()+"; "+what+" stay in it until it parses")
		return nil
	}
	if !changed {
		return nil
	}
	if metaHas(e.Meta, "created") && emptySettings(out) {
		return removeIfThere(e.Target)
	}
	if orig := metaValue(e.Meta, "orig"); orig != "" {
		if was, err := os.ReadFile(orig); err == nil && sameJSON(was, out) {
			out = was
		}
	}
	return writeKeeping(e.Target, out)
}

// ---- the questions of agy ----

func (s *Survey) agy() []Question {
	cmd := s.agyCommand()
	if cmd.Value == "" && s.installsAgy() {
		cmd = Option{Value: NativeAgy(s.Facts.Account.Home), Source: "the install script", Detail: "Where Google's install script puts it."}
	}
	q := Question{
		ID: "agy", Tab: "agy", Prompt: "What starts agy?", Form: One,
		Note: "The installer uses this program even when it is not on its PATH.",
		Own:  typePath, Flag: "--agy", Check: checkPaths,
	}
	if cmd.Value != "" {
		cmd.Label = s.Facts.Short(cmd.Value)
		q.Options = []Option{cmd}
	}
	return []Question{q, s.agyHomesQuestion()}
}

// agyHomesQuestion asks which profiles of agy the panel serves: the ones
// host.env lists, or the home itself and every profile ~/.gemini-profiles
// holds. A profile that is not there is made, a shadow of the home.
func (s *Survey) agyHomesQuestion() Question {
	f := s.Facts
	home := f.Account.Home
	q := Question{
		ID: "agyhomes", Tab: "Profiles", Prompt: "Which agy profiles does the panel serve?", Form: Many,
		Note: "A profile is the HOME agy runs with: ~ is your own, any other a shadow of it — links to everything in your home, a .gemini of its own. " +
			"Its conversations show under the contour of its name, and it gets the panel's hooks and tools.",
		Own: typePath, Flag: "--agy-home", Check: checkPaths,
	}
	q.Options = []Option{{Value: home, Label: f.Short(home), On: true, Source: "your own"}}
	for _, p := range s.agyProfilesThere() {
		q.Options = append(q.Options, Option{Value: p, Label: f.Short(p), On: true, Source: "found on this machine"})
	}
	if v, ok := s.before(HostEnvFile, contours.AgyHomesEnv); ok && strings.TrimSpace(v) != "" {
		s.preferParts(&q, s.agyHomesNamed())
	}
	for i, o := range q.Options {
		if _, err := s.m.Stat(o.Value); err != nil {
			q.Options[i].Detail = "not there yet: the installer makes it, a shadow of your home"
		}
	}
	return q
}

// agyProfilesThere are the directories of ~/.gemini-profiles.
func (s *Survey) agyProfilesThere() []string {
	dir := filepath.Join(s.Facts.Account.Home, shadow.AgyProfiles)
	entries, _ := s.m.List(dir)
	var out []string
	for _, e := range entries {
		p := filepath.Join(dir, e.Name)
		if st, err := s.m.Stat(p); err == nil && st.Mode.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

// agyHomesNamed are the profiles host.env lists, or the home and the
// profiles ~/.gemini-profiles holds where it lists none.
func (s *Survey) agyHomesNamed() []string {
	if v, ok := s.before(HostEnvFile, contours.AgyHomesEnv); ok && strings.TrimSpace(v) != "" {
		return s.agyHomeList(strings.Split(v, ":"))
	}
	return append([]string{s.Facts.Account.Home}, s.agyProfilesThere()...)
}

// agyHomes are the profiles the install serves: the ones the answer names,
// or before it is given the named ones. An answer of none is the home alone.
func (s *Survey) agyHomes() []string {
	g, ok := s.Value("agyhomes")
	if !ok {
		return s.agyHomesNamed()
	}
	if out := s.agyHomeList(split(g.Value)); len(out) > 0 {
		return out
	}
	return []string{s.Facts.Account.Home}
}

func (s *Survey) agyHomeList(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d == "" {
			continue
		}
		if d = filepath.Clean(Expand(d, s.Facts.Account.Home)); !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// agyCommand keeps the configured program ahead of discovery, as
// codexCommand does.
func (s *Survey) agyCommand() Option {
	if v, ok := s.before(HostEnvFile, agyEnv); ok && strings.TrimSpace(v) != "" {
		return Option{Value: v, Source: "current setting", Detail: "The current command: a wrapper of your own stays."}
	}
	if v := strings.TrimSpace(s.m.Env(agyEnv)); v != "" {
		return Option{Value: v, Source: "$" + agyEnv}
	}
	if path, err := s.m.LookPath("agy"); err == nil {
		return Option{Value: path, Source: "command -v agy"}
	}
	native := NativeAgy(s.Facts.Account.Home)
	if st, err := s.m.Stat(native); err == nil && st.Mode.IsRegular() && st.Mode&0o111 != 0 {
		return Option{Value: native, Source: "the install script", Detail: "Found outside PATH, where Google's install script puts it."}
	}
	return Option{}
}

// installsAgy tells whether the run installs agy: chosen, missing, and the
// answer is to install it.
func (s *Survey) installsAgy() bool {
	return s.uses(agyAgent{}) && s.valueOr("pkg:agy", "") == yes && s.agyCommand().Value == ""
}

// agyStart is how a person starts agy in a terminal: agy, when PATH finds
// the program the answers name, else its path.
func (s *Survey) agyStart() string {
	program := s.valueOr("agy", s.agyCommand().Value)
	if program == "" {
		program = NativeAgy(s.Facts.Account.Home)
	}
	if path, err := s.m.LookPath("agy"); err == nil && path == program {
		return "agy"
	}
	return s.Facts.Short(program)
}

// ---- agy itself, when the machine has none ----

// AgyInstaller is Google's install script of agy, as the documentation of
// Antigravity gives it. It downloads the build of this machine's platform,
// checks it against the SHA-512 sum the release names and puts agy into
// ~/.local/bin as the user, never as root; then agy sets up the profile of
// the shell, ~/.local/bin on PATH among it. The script takes no word that
// turns that off. agy updates itself after.
const AgyInstaller = "https://antigravity.google/cli/install.sh"

// agyNativeCommand is the install as a person types it.
const agyNativeCommand = "curl -fsSL " + AgyInstaller + " | bash"

// NativeAgy is where Google's install script puts agy under a home
// directory.
func NativeAgy(home string) string { return filepath.Join(home, ".local", "bin", "agy") }

// agy is what starts agy: the answer, or where the install script puts it.
func (in *Install) agy() string {
	return in.S.valueOr("agy", NativeAgy(in.home()))
}

// agyVersion is what agy answers to --version where the install expects
// it, and whether it answered.
func (in *Install) agyVersion(r *Run) (string, bool) {
	out, err := r.Exec(Cmd{Argv: []string{in.agy(), "--version"}, Limit: 30 * time.Second})
	if err != nil {
		return "", false
	}
	if f := strings.Fields(out); len(f) > 0 {
		return f[len(f)-1], true
	}
	return "", true
}

func (in *Install) agyInstallStep() *Step {
	return &Step{ID: "agy-install", Title: "Install agy",
		Done: func(r *Run) (bool, error) {
			_, ok := in.agyVersion(r)
			return ok, nil
		},
		Apply: func(r *Run) error {
			status, body, err := in.M.Fetch(AgyInstaller)
			switch {
			case err != nil:
				return &Failed{Diagnosis: AgyInstaller + " did not download: " + firstLine(err.Error()),
					Fix: []string{"Check the network or a proxy (HTTPS_PROXY) and run ./install.sh again."}}
			case status != 200 || !bytes.HasPrefix(body, []byte("#!")):
				return &Failed{Diagnosis: fmt.Sprintf("%s gave no installer script (status %d)", AgyInstaller, status),
					Fix: []string{agyNativeCommand + " by hand says more."}}
			}
			// A program the installer puts on the machine is recorded as the
			// packages of apt are: uninstall names it and leaves it.
			if err := r.Once(Pkg, "agy", "by-installer native"); err != nil {
				return err
			}
			script := filepath.Join(in.f().InstallDir, "agy-install.sh")
			if err := writeFile(script, body, 0o600); err != nil {
				return err
			}
			defer os.Remove(script)
			if _, err := r.Exec(Cmd{Argv: []string{"bash", script}, Limit: 15 * time.Minute}); err != nil {
				return fail("Google's install script did not install agy", err,
					"The lines above are its own; "+agyNativeCommand+" runs it by hand, and ./install.sh goes on after it.")
			}
			return nil
		},
		Verify: func(r *Run) error {
			v, ok := in.agyVersion(r)
			if !ok {
				return &Failed{Diagnosis: in.short(in.agy()) + " --version does not answer after the install script",
					Fix: []string{"The install script puts agy into ~/.local/bin; the answer to \"What starts agy?\" names " + in.short(in.agy()) + "."}}
			}
			r.Say(Pass, "agy "+v+" · "+in.short(in.agy()))
			return nil
		},
		Undo: UndoKind,
	}
}
