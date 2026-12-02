package install

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/contours"
	"aacpanel/internal/mcp"
	"aacpanel/internal/toolset"
)

// ---- agy, as one of the agents ----

// agyAgent is agy, Google's Antigravity CLI: the program its install script
// puts in place, and in its home the panel's server and the allow rules of
// the panel's tools. agy keeps its home in ~/.gemini and nothing moves it,
// so a user has one home of agy, and it stands for the personal contour.
type agyAgent struct{}

// The kinds of the lines agy's wiring records.
const (
	AgyMCP   Kind = "agymcp"   // the panel's MCP server in agy's mcp_config.json; meta: created or orig=<copy>
	AgyAllow Kind = "agyallow" // the allow rules of the panel's tools in agy's settings.json; meta: created or orig=<copy>
)

// agyStepID is the step that wires agy's home: the directories of the home
// it makes are agy's wiring too, and go with it.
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

// wired tells whether agy's home carries the panel's server or the allow
// rules of its tools.
func (agyAgent) wired(s *Survey) bool {
	home := s.Facts.Account.Home
	if raw, err := s.m.ReadFile(agyMCPFile(home)); err == nil && agyHasServer(raw) {
		return true
	}
	raw, err := s.m.ReadFile(agySettingsFile(home))
	return err == nil && agyHasRules(raw)
}

func (agyAgent) flagged(r *Run) bool { return r.answers("--agy", "--install-agy") }

func (agyAgent) blocks() []agentBlock {
	return []agentBlock{{ID: BlockY, Title: "Antigravity", Asks: []string{"agy"}}}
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
	home := s.Facts.Account.Home
	switch {
	case at == stageInstall && s.installsAgy():
		return []PlanRow{planLine("agy, with Google's install script", TagNew)}
	case at == stageWire:
		return []PlanRow{
			{Text: "In agy settings — " + s.Facts.Short(agyMCPFile(home)) + ", " + s.Facts.Short(agySettingsFile(home)), Head: true},
			{Text: "  · MCP server · " + count(len(agyRules()), "allow rule")},
		}
	}
	return nil
}

func (agyAgent) values(s *Survey) [][]string { return [][]string{{s.shown("agy", "agy ")}} }

// mind says how agy signs in: nothing on the machine tells whether it has,
// and asking agy costs a request to its model.
func (agyAgent) mind(s *Survey) []string {
	return []string{"agy signs in on its first start: " + s.agyStart()}
}

func (agyAgent) warnings(*Survey) []string { return nil }

func (agyAgent) links(in *Install, _ *Run) []chainLink {
	if miss := in.agyMiss(); miss != "" {
		return []chainLink{broken("./install.sh wires agy again.", "agy tools: %s", miss)}
	}
	return []chainLink{pass("agy tools in %s: the server %s listed, %s allowed", in.short(agyHome(in.home())),
		mcp.ServerName, count(len(agyRules()), "tool"))}
}

func (agyAgent) traces(in *Install) []trace {
	var out []trace
	home := in.home()
	if raw, err := in.M.ReadFile(agyMCPFile(home)); err == nil && agyHasServer(raw) {
		out = append(out, trace{AgyMCP, agyMCPFile(home), ""})
	}
	if raw, err := in.M.ReadFile(agySettingsFile(home)); err == nil && agyHasRules(raw) {
		out = append(out, trace{AgyAllow, agySettingsFile(home), ""})
	}
	return out
}

// contours is agy's home, the personal contour: with ~/.codex and the claude
// account of that name it is one contour.
func (agyAgent) contours(s *Survey) []contour {
	return []contour{{Dir: agyHome(s.Facts.Account.Home), Name: contours.Personal}}
}

func (agyAgent) undos() map[Kind]func(*Run, Entry) error {
	return map[Kind]func(*Run, Entry) error{AgyMCP: undoAgyMCP, AgyAllow: undoAgyAllow}
}

// owns tells whether a line is of the wiring of agy's home, the directories
// of the home the wiring made among them.
func (agyAgent) owns(e Entry) bool {
	switch Kind(e.Kind) {
	case AgyMCP, AgyAllow:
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
	return out
}

// unwire takes the panel's server and rules out of agy's home, and then the
// directories of the home the wiring made, the deepest first, once nothing
// else lives in them: one agy has filled since is agy's.
func (agyAgent) unwire(rm *Removal, r *Run) error {
	if len(rm.of(AgyMCP, AgyAllow)) == 0 {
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

func agyHome(home string) string { return filepath.Join(home, ".gemini") }

func agyMCPFile(home string) string { return filepath.Join(agyHome(home), "config", "mcp_config.json") }

func agySettingsFile(home string) string {
	return filepath.Join(agyHome(home), "antigravity-cli", "settings.json")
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

// ---- the step ----

// agyFile is a file of agy's home the wiring edits: the kind of its line,
// what the panel puts in it, and the edit that does.
type agyFile struct {
	kind Kind
	path string
	what string
	wire func([]byte) ([]byte, bool, error)
}

func (in *Install) agyFiles() []agyFile {
	home, want := in.home(), in.mcpWant()
	return []agyFile{
		{AgyMCP, agyMCPFile(home), "the server " + mcp.ServerName, func(raw []byte) ([]byte, bool, error) { return WireAgyServer(raw, want) }},
		{AgyAllow, agySettingsFile(home), "the allow rules of the panel's tools", func(raw []byte) ([]byte, bool, error) { return WireAgyRules(raw, agyRules()) }},
	}
}

// agyMiss says what agy's home lacks of the wiring of this install, nothing
// when it holds it all.
func (in *Install) agyMiss() string {
	for _, f := range in.agyFiles() {
		raw, err := in.M.ReadFile(f.path)
		if err != nil {
			return in.short(f.path) + " is not there"
		}
		if _, changed, err := f.wire(raw); err != nil {
			return in.short(f.path) + ": " + err.Error()
		} else if changed {
			return in.short(f.path) + " holds no " + f.what + " of this install"
		}
	}
	return ""
}

func (in *Install) agyStep() *Step {
	return &Step{ID: agyStepID, Title: "Antigravity tools",
		Done:  func(*Run) (bool, error) { return in.agyMiss() == "", nil },
		Apply: in.wireAgy,
		Verify: func(r *Run) error {
			if miss := in.agyMiss(); miss != "" {
				return &Failed{Diagnosis: miss + " after the wiring", Fix: []string{"./install.sh wires agy again."}}
			}
			r.Say(Pass, fmt.Sprintf("%s · the server %s, %s allowed", in.short(agyHome(in.home())), mcp.ServerName, count(len(agyRules()), "tool")))
			return nil
		},
		Undo: UndoKind,
	}
}

// wireAgy puts the panel's server and the allow rules of its tools into
// agy's home. Both files are edited before either is written: one that does
// not parse, or holds what the wiring edits in another shape, leaves both as
// they are. The first change of each keeps it aside, or marks it made by the
// installer, and the directories of the home it makes are on record too.
func (in *Install) wireAgy(r *Run) error {
	type edit struct {
		agyFile
		was, out []byte
		there    bool
	}
	var edits []edit
	for _, f := range in.agyFiles() {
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
		edits = append(edits, edit{f, raw, out, there})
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
		Own:  typePath, Flag: "--agy", Check: checkPaths, Writes: []Target{{HostEnvFile, agyEnv}},
	}
	if cmd.Value != "" {
		cmd.Label = s.Facts.Short(cmd.Value)
		q.Options = []Option{cmd}
	}
	return []Question{q}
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
