package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/contours"
	"aacpanel/internal/toolset"
)

// ---- claude, as one of the agents ----

// claudeAgent is claude: the program the check finds or Anthropic's native
// installer puts in place, the accounts a run chooses, and the panel's
// hooks, status line, rules and server in each of them.
type claudeAgent struct{}

// The kinds of the lines claude's wiring records.
const (
	JSON Kind = "json" // claude's settings.json of an account; meta: created or orig=, sha= of the write, and CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH= what its env held before the installer raised it
	MCP  Kind = "mcp"  // the panel's MCP server of an account; meta: claude=, file=
)

func (claudeAgent) name() string { return "claude" }

func (claudeAgent) inspect(c *checker) { c.claude() }

func (claudeAgent) program(s *Survey) string { return s.Facts.Claude }

// native is what Anthropic's documentation gives for its native installer.
func (claudeAgent) native() (how, remove string) {
	return "with Anthropic's native installer", "rm -f ~/.local/bin/claude && rm -rf ~/.local/share/claude"
}

// missing is claude as the check found it missing.
func (claudeAgent) missing(s *Survey) (Missing, bool) {
	for _, m := range s.missing {
		if m.Name == "claude" {
			return m, true
		}
	}
	return Missing{}, false
}

func (claudeAgent) prerequisite(s *Survey, m Missing) Question {
	note := "The panel starts and watches claude sessions. Anthropic's native installer puts claude into ~/.local/bin as you, without root; signing in is asked with the accounts."
	label := "Yes — as you, no root needed"
	if len(m.Needs) > 0 {
		label = "Yes — as you; " + strings.Join(m.Needs, " ") + " with apt, in the root step"
		note += " Its installer downloads claude with curl or wget, and the machine has neither: the root step installs curl."
	}
	return prerequisite(m, "claude is not installed. Install it with Anthropic's native installer?", note, label)
}

// wired tells whether the settings of an account the earlier install
// served carry anything of the panel's.
func (claudeAgent) wired(s *Survey) bool {
	home := s.Facts.Account.Home
	dirs := []string{contours.DefaultConfig(home)}
	if list, ok := s.before(HostEnvFile, contours.HomeEnv); ok && list != "" {
		dirs = nil
		for _, d := range strings.Split(list, ":") {
			dirs = append(dirs, Expand(d, home))
		}
	}
	for _, d := range dirs {
		if raw, err := s.m.ReadFile(filepath.Join(d, "settings.json")); err == nil {
			if _, wired, err := Unwire(raw); err == nil && wired {
				return true
			}
		}
	}
	return false
}

func (claudeAgent) flagged(r *Run) bool {
	return r.answers("--claude", "--account", "--transport", "--claude-login", "--install-claude")
}

func (claudeAgent) blocks() []agentBlock {
	return []agentBlock{
		{ID: BlockC, Title: "Claude", Asks: []string{"claude", "accounts", "transport"}},
		{ID: BlockL, Title: "Sign in", Asks: []string{"login"}},
	}
}

func (claudeAgent) questions(s *Survey, b BlockID) []Question {
	if b == BlockL {
		return s.signIn()
	}
	return s.claude()
}

func (claudeAgent) steps(in *Install, at stage) []*Step {
	switch {
	case at == stageInstall && in.nativeInstalls():
		return []*Step{in.claudeInstallStep()}
	case at == stageUnits:
		return []*Step{in.claudeTimerStep()}
	case at == stageWire:
		return []*Step{in.claudeStep()}
	}
	return nil
}

func (claudeAgent) plan(s *Survey, at stage) []PlanRow {
	f := s.Facts
	switch at {
	case stageInstall:
		if s.valueOr("pkg:claude", "") == yes {
			return []PlanRow{planLine("claude, with Anthropic's native installer", TagNew)}
		}
		return nil
	case stageUnits:
		return []PlanRow{planLine(claudeTimer+", daily",
			s.tagOf(filepath.Join(f.Account.Home, ".config", "systemd", "user", claudeTimer)))}
	case stageWire:
	default:
		return nil
	}
	var settings []string
	for _, dir := range split(s.valueOr("accounts", "")) {
		settings = append(settings, f.Short(filepath.Join(dir, "settings.json")))
	}
	rows := []PlanRow{
		{Text: "In claude settings — " + strings.Join(settings, ", "), Head: true},
		{Text: "  · question hook · status line before yours · MCP server"},
		{Text: fmt.Sprintf("  · %s · %s", count(s.allows(), "allow rule"), count(s.hooks(), "hook"))},
	}
	if s.Has("tools") {
		rows = append(rows, PlanRow{Text: fmt.Sprintf("  · env %s raised to %d", toolset.WordEnv, toolset.WordMax)})
	}
	for _, dir := range split(s.valueOr("accounts", "")) {
		if s.valueOr("login:"+dir, "") == "now" {
			rows = append(rows, PlanRow{Text: "  · sign in to " + f.Short(dir) + ": claude opens here"})
		}
	}
	return rows
}

func (claudeAgent) values(s *Survey) [][]string {
	sessions := ""
	if g, ok := s.Value("transport"); ok {
		sessions = map[string]string{"stream": "sessions on the stream", "tmux": "sessions in tmux"}[g.Value] + s.src(g)
	}
	return [][]string{{s.shown("claude", "claude "), sessions}, {s.shown("accounts", "accounts ")}}
}

func (claudeAgent) mind(s *Survey) []string     { return s.signInMind() }
func (claudeAgent) warnings(s *Survey) []string { return s.onboardingMind() }

func (claudeAgent) links(in *Install, _ *Run) []chainLink {
	out := in.wiringLink()
	for _, warning := range in.S.onboardingMind() {
		out = append(out, chainLink{mark: Warn, text: warning})
	}
	return out
}

func (claudeAgent) traces(in *Install) []trace {
	var out []trace
	for _, dir := range in.accounts() {
		path := in.settingsPath(dir)
		if raw, err := in.M.ReadFile(path); err == nil {
			if _, wired, err := Unwire(raw); err == nil && wired {
				out = append(out, trace{JSON, path, ""})
			}
		}
		if _, ok := in.mcpHas(dir); ok {
			out = append(out, trace{MCP, dir, "claude=" + in.claude() + " file=" + in.mcpFile(dir)})
		}
	}
	return out
}

// contours are the accounts, each a contour of the name its answer gives.
func (claudeAgent) contours(s *Survey) []contour {
	var out []contour
	for _, dir := range split(s.valueOr("accounts", "")) {
		out = append(out, contour{Dir: dir, Name: s.valueOr("contour:"+dir, ""), ConfigDir: dir,
			Transport: s.valueOr("transport", "stream")})
	}
	return out
}

func (claudeAgent) undos() map[Kind]func(*Run, Entry) error {
	return map[Kind]func(*Run, Entry) error{JSON: undoJSON, MCP: undoMCP}
}

func (claudeAgent) owns(e Entry) bool {
	return Kind(e.Kind) == JSON || Kind(e.Kind) == MCP || ownsTimer(e, claudeService, claudeTimer)
}

func (claudeAgent) left(*Removal) []string { return nil }

func (claudeAgent) removal(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(JSON) {
		how := "the panel taken out, the rest as you left it"
		if !metaHas(e.Meta, Adopted) && metaValue(e.Meta, "sha") != "" {
			how = "back as it was, if untouched since"
		}
		out = append(out, rm.short(e.Target)+": "+how)
	}
	for _, e := range rm.of(MCP) {
		out = append(out, "claude mcp remove aacpanel in "+rm.short(e.Target))
	}
	return out
}

// unwire takes the panel out of every account, and then what the status
// line and the executor wrote into it.
func (claudeAgent) unwire(rm *Removal, r *Run) error {
	var dirs []string
	for _, e := range rm.of(JSON) {
		if err := undoJSON(r, e); err != nil {
			return err
		}
		dirs = append(dirs, filepath.Dir(e.Target))
		r.Say(Pass, rm.short(e.Target))
	}
	for _, e := range rm.of(MCP) {
		if err := undoMCP(r, e); err != nil {
			return fail("claude mcp remove aacpanel failed in "+rm.short(e.Target), err)
		}
		dirs = append(dirs, e.Target)
		r.Say(Pass, "no aacpanel server in "+rm.short(e.Target))
	}
	for _, dir := range dirs {
		for _, p := range []string{filepath.Join(dir, "rate-limits.json"), filepath.Join(dir, "session-models")} {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
	}
	if len(dirs) == 0 {
		r.Say(Note, "the manifest holds no claude settings")
	}
	return nil
}

const (
	claudeService = "aacpanel-claude-update.service"
	claudeTimer   = "aacpanel-claude-update.timer"
)

func (in *Install) claudeTimerStep() *Step {
	return in.timerStep("claude-timer", "Claude update timer", claudeService, claudeTimer, "daily: update and check the feed when AACP_CLAUDE_AUTOUPDATE=1")
}

// ---- finding claude ----
// NativeClaude is where Anthropic's native installer puts the launcher of
// claude under a home directory. The homes of the accounts of working
// contours get the panel's server through it and through nothing else: a
// wrapper of PATH may drop CLAUDE_CONFIG_DIR, and the server would go into
// the personal ~/.claude.json without a word. The executor starts and signs
// in an account with it too.
func NativeClaude(home string) string { return filepath.Join(home, ".local", "bin", "claude") }

func (c *checker) claude() {
	path, err := c.m.LookPath("claude")
	if err != nil {
		// A native install is found off PATH too: ~/.local/bin reaches PATH
		// only with the next login, and the run after the install comes
		// sooner.
		native := NativeClaude(c.f.Account.Home)
		if st, err := c.m.Stat(native); err == nil && st.Mode.IsRegular() {
			path, c.f.ClaudeOffPath = native, true
		}
	}
	if path == "" {
		m := Missing{Name: "claude", Why: "the panel starts and watches claude sessions", Command: nativeCommand}
		_, curl := c.m.LookPath("curl")
		_, wget := c.m.LookPath("wget")
		if curl != nil && wget != nil {
			// The native installer downloads claude with one of them.
			m.Needs = []string{"curl"}
			m.Command = "sudo apt install curl && " + nativeCommand
		}
		c.missing(m)
		c.out[len(c.out)-1].Agent = "claude"
		return
	}
	c.f.Claude = path
	if head, err := c.m.Head(path, 256); err == nil && strings.HasPrefix(string(head), "#!") {
		f := strings.Fields(strings.TrimPrefix(firstLine(string(head)), "#!"))
		if len(f) >= 2 && filepath.Base(f[0]) == "env" && f[len(f)-1] == "node" && !c.onUnitPath("node") {
			where := "a directory of your shell's PATH"
			if node, err := c.m.LookPath("node"); err == nil {
				where = filepath.Dir(node)
			}
			c.out = append(c.out, Finding{Mark: Stop, Agent: "claude", Text: fmt.Sprintf("stop: claude runs on node from %s, which the executor's unit does not see: "+
				"panel sessions would not start. Install claude natively.", c.short(where))})
			return
		}
	}
	line := "claude"
	if out, err := c.m.Run(path, "--version"); err == nil {
		if f := strings.Fields(out); len(f) > 0 {
			line += " " + f[0]
		}
	}
	if c.f.ClaudeOffPath {
		c.add(Pass, "%s · %s, where the native installer puts it: not on PATH", line, c.short(path))
		return
	}
	c.add(Pass, "%s · %s", line, c.short(path))
}

// ClaudeHome is a claude configuration directory: an account, with its own
// login, conversations and limits.
type ClaudeHome struct {
	Dir      string
	SignedIn bool // a login is stored there
}

// claudeConfigFile is beside the default home, but inside an explicit
// CLAUDE_CONFIG_DIR. Reading the other file mistakes a working account for new.
func claudeConfigFile(dir, home string) string {
	if contours.IsDefaultConfig(dir, home) {
		return filepath.Join(home, ".claude.json")
	}
	return filepath.Join(dir, ".claude.json")
}

func needsOnboarding(m Machine, dir, home string) bool {
	if !exists(m, filepath.Join(dir, ".credentials.json")) {
		return false
	}
	raw, err := m.ReadFile(claudeConfigFile(dir, home))
	var config struct {
		Completed bool `json:"hasCompletedOnboarding"`
	}
	return err != nil || json.Unmarshal(raw, &config) != nil || !config.Completed
}

// accountMarkers are what claude puts into its configuration directory
// itself; any one is enough. settings.json is a name many programs use, so
// only the name of the directory (.claude or .claude-*) keeps
// ~/.config/settings.json from making ~/.config an account.
var accountMarkers = []string{".credentials.json", "settings.json", "projects", "sessions", "statsig"}

// ClaudeHomes are the claude accounts in the home directory, ~/.claude first:
// the panel takes the hooks and limits of the first as the reference. Only
// the direct children are looked at; an empty directory made for a future
// account is not offered, since there is nothing in it to manage yet.
func ClaudeHomes(m Machine, home string) []ClaudeHome {
	if home == "" {
		return nil
	}
	entries, err := m.List(home)
	if err != nil {
		return nil
	}
	var out []ClaudeHome
	for _, e := range entries {
		// A link is taken here, unlike in the walk: it is one name looked
		// up, not a way into other trees, and ~/.claude is often a link to
		// a bigger disk.
		if !(e.Dir || e.Link) || (e.Name != ".claude" && !strings.HasPrefix(e.Name, ".claude-")) {
			continue
		}
		dir := filepath.Join(home, e.Name)
		if !slices.ContainsFunc(accountMarkers, func(mk string) bool { return exists(m, filepath.Join(dir, mk)) }) {
			continue
		}
		out = append(out, ClaudeHome{Dir: dir, SignedIn: exists(m, filepath.Join(dir, ".credentials.json"))})
	}
	slices.SortFunc(out, func(a, b ClaudeHome) int {
		if pa, pb := filepath.Base(a.Dir) == ".claude", filepath.Base(b.Dir) == ".claude"; pa != pb {
			if pa {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return out
}

// ---- claude itself, when the machine has none ----

// NativeInstaller is Anthropic's installer of claude. The script downloads
// the claude of this machine's platform, checks it against the checksum its
// release publishes and sets it up under the home directory — the launcher
// ~/.local/bin/claude, the versions in ~/.local/share/claude — as the user,
// never as root. The installer fetches the script itself; the script
// downloads claude with curl or wget, and on a machine with neither the root
// step installs curl first.
const NativeInstaller = "https://claude.ai/install.sh"

// nativeCommand is the native install as a person types it.
const nativeCommand = "curl -fsSL " + NativeInstaller + " | bash"

// nativeInstalls tells whether the run installs claude: the check found
// none, and the answer is to install it.
func (in *Install) nativeInstalls() bool {
	return in.f().Claude == "" && in.S.valueOr("pkg:claude", "") == yes
}

// claudeVersion is what claude answers to --version where the install
// expects it, and whether it answered.
func (in *Install) claudeVersion(r *Run) (string, bool) {
	out, err := r.Exec(Cmd{Argv: []string{in.claude(), "--version"}, Limit: 30 * time.Second})
	if err != nil {
		return "", false
	}
	if f := strings.Fields(out); len(f) > 0 {
		return f[0], true
	}
	return "", true
}

func (in *Install) claudeInstallStep() *Step {
	return &Step{ID: "claude-install", Title: "Install claude",
		Done: func(r *Run) (bool, error) {
			_, ok := in.claudeVersion(r)
			return ok, nil
		},
		Apply: func(r *Run) error {
			status, body, err := in.M.Fetch(NativeInstaller)
			switch {
			case err != nil:
				return &Failed{Diagnosis: NativeInstaller + " did not download: " + firstLine(err.Error()),
					Fix: []string{"Check the network or a proxy (HTTPS_PROXY) and run ./install.sh again."}}
			case status != 200 || !bytes.HasPrefix(body, []byte("#!")):
				return &Failed{Diagnosis: fmt.Sprintf("%s gave no installer script (status %d)", NativeInstaller, status),
					Fix: []string{"claude.ai may not serve this region: " + nativeCommand + " by hand says more."}}
			}
			// A program the installer puts on the machine is recorded as the
			// packages of apt are: uninstall names it and leaves it.
			if err := r.Once(Pkg, "claude", "by-installer native"); err != nil {
				return err
			}
			script := filepath.Join(in.f().InstallDir, "claude-install.sh")
			if err := writeFile(script, body, 0o600); err != nil {
				return err
			}
			defer os.Remove(script)
			if _, err := r.Exec(Cmd{Argv: []string{"bash", script}, Limit: 15 * time.Minute}); err != nil {
				return fail("Anthropic's native installer did not install claude", err,
					"The lines above are its own; "+nativeCommand+" runs it by hand, and ./install.sh goes on after it.")
			}
			return nil
		},
		Verify: func(r *Run) error {
			v, ok := in.claudeVersion(r)
			if !ok {
				return &Failed{Diagnosis: in.short(in.claude()) + " --version does not answer after the native installer",
					Fix: []string{"The native installer puts claude into ~/.local/bin; the answer to \"What starts claude?\" names " + in.short(in.claude()) + "."}}
			}
			r.Say(Pass, "claude "+v+" · "+in.short(in.claude()))
			return nil
		},
		Undo: UndoKind,
	}
}

// ---- S12: claude in every account ----

// accounts are the claude accounts the answers chose.
func (in *Install) accounts() []string { return split(in.S.valueOr("accounts", "")) }

// claude is what starts claude: the answer, a wrapper of the person's own
// included, since a wrapper is what knows the accounts.
func (in *Install) claude() string {
	if c := in.S.valueOr("claude", ""); c != "" {
		return c
	}
	return "claude"
}

// mcpFile is where claude keeps the servers of an account: .claude.json in
// its directory, and next to the directory for ~/.claude, which claude
// reads without CLAUDE_CONFIG_DIR — naming ~/.claude there would make
// claude keep a second file inside it.
func (in *Install) mcpFile(dir string) string {
	return claudeConfigFile(dir, in.home())
}

// accountEnv is the environment claude runs in for an account: its
// directory, or none at all for the account whose file lies beside it.
func accountEnv(dir, file string) (env, unset []string) {
	if file != filepath.Join(dir, ".claude.json") {
		return nil, []string{"CLAUDE_CONFIG_DIR"}
	}
	return []string{"CLAUDE_CONFIG_DIR=" + dir}, nil
}

// signInLine is the command that signs an account in by hand.
func (in *Install) signInLine(dir string) string {
	if in.mcpFile(dir) != filepath.Join(dir, ".claude.json") {
		return in.claude()
	}
	return "CLAUDE_CONFIG_DIR=" + in.short(dir) + " " + in.claude()
}

// mcpHas is the panel's server as the account has it. The installer only
// reads the file: claude rewrites it all the time, so claude mcp writes it.
func (in *Install) mcpHas(dir string) (mcpServer, bool) {
	raw, err := in.M.ReadFile(in.mcpFile(dir))
	if err != nil {
		return mcpServer{}, false
	}
	return serverIn(raw)
}

// serverIn is the panel's server a .claude.json holds.
func serverIn(raw []byte) (mcpServer, bool) {
	var cfg struct {
		Servers map[string]mcpServer `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return mcpServer{}, false
	}
	s, ok := cfg.Servers["aacpanel"]
	return s, ok
}

// HasServer tells whether a .claude.json holds a server of the panel, and
// whether it is the one of the wiring.
func HasServer(raw []byte, w Wiring) (there, same bool) {
	have, there := serverIn(raw)
	return there, there && have.same(PanelServer(w))
}

// MCPAdd is the command that gives a claude account the panel's server of
// the wiring, run with the account's CLAUDE_CONFIG_DIR: claude rewrites
// .claude.json all the time, so claude mcp writes it.
func MCPAdd(claude string, w Wiring) []string {
	want := PanelServer(w)
	argv := []string{claude, "mcp", "add", "--scope", "user", "aacpanel"}
	for _, k := range slices.Sorted(maps.Keys(want.Env)) {
		argv = append(argv, "-e", k+"="+want.Env[k])
	}
	return append(append(argv, "--", want.Command), want.Args...)
}

// MCPRemove is the command that takes the panel's server out of a claude
// account: claude refuses a second server of a name, so one of another path
// goes before the server of the wiring is added.
func MCPRemove(claude string) []string {
	return []string{claude, "mcp", "remove", "aacpanel", "-s", "user"}
}

// MCPGone is what claude mcp remove says of a server that is not there: a
// removal that found nothing to take out is no failure.
const MCPGone = "no mcp server named"

func (in *Install) settingsPath(dir string) string { return filepath.Join(dir, "settings.json") }

// wired tells whether the settings of the account carry the kit as it is.
func (in *Install) wired(dir string) bool {
	raw, err := in.M.ReadFile(in.settingsPath(dir))
	if err != nil {
		return false
	}
	_, changed, err := Wire(raw, in.wiring())
	return err == nil && !changed
}

// toSignIn tells whether the person asked to sign in to the account now and
// it is not signed in yet.
func (in *Install) toSignIn(dir string) bool {
	signed, _ := in.S.SignedIn(dir)
	return !signed && in.S.valueOr("login:"+dir, "") == "now"
}

func (in *Install) claudeStep() *Step {
	return &Step{ID: "claude", Title: "Claude settings",
		Done: func(*Run) (bool, error) {
			for _, dir := range in.accounts() {
				want := in.mcpWant()
				have, ok := in.mcpHas(dir)
				if !in.wired(dir) || !ok || !have.same(want) || in.toSignIn(dir) {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			for _, dir := range in.accounts() {
				if err := in.wireSettings(r, dir); err != nil {
					return err
				}
				if err := in.wireMCP(r, dir); err != nil {
					return err
				}
				in.signIn(r, dir)
			}
			return nil
		},
		Verify: func(r *Run) error {
			for _, dir := range in.accounts() {
				path := in.settingsPath(dir)
				raw, err := in.M.ReadFile(path)
				if err != nil {
					return fail(path+" is not there after the wiring", err)
				}
				if n, err := wiredHooks(raw, askHook); err != nil || n != 1 {
					return &Failed{Diagnosis: fmt.Sprintf("%s runs the question hook %d times after the wiring, not once", path, n)}
				}
				if !ownsStatus(statusLineOf(raw)) {
					return &Failed{Diagnosis: path + " has no limits snapshot in its status line after the wiring"}
				}
				if v, _ := wordIn(raw); in.S.Has("tools") && !wordAtLeast(v) {
					return &Failed{Diagnosis: fmt.Sprintf("%s does not give %s %d or more in its env after the wiring", path, toolset.WordEnv, toolset.WordMax)}
				}
				if have, ok := in.mcpHas(dir); !ok || !have.same(in.mcpWant()) {
					return &Failed{Diagnosis: in.mcpFile(dir) + " holds no aacpanel server of this install after claude mcp add",
						Fix: []string{in.claude() + " --version, and " + in.signInLine(dir) + " mcp get aacpanel"}}
				}
			}
			// The status line runs on every key: a command that fails on
			// nothing fails in every session.
			command := in.execPath()
			if _, err := r.Exec(Cmd{Argv: []string{command, "statusline"}, Unset: []string{StatusNextEnv}, Limit: 30 * time.Second}); err != nil {
				return fail("the status line fails on an empty payload: "+command+" statusline </dev/null", err)
			}
			return nil
		},
		Undo: UndoKind,
	}
}

// wireSettings puts the kit into the settings of an account. A file that
// does not parse stops the run and is left as it is; the first change keeps
// the file aside, and every write names the sum of what it wrote, so the
// undo knows whether the file is still the installer's.
func (in *Install) wireSettings(r *Run, dir string) error {
	path := in.settingsPath(dir)
	raw, err := in.M.ReadFile(path)
	there := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, changed, err := Wire(raw, in.wiring())
	if err != nil {
		return &Failed{Diagnosis: (&BrokenSettings{Path: path, Err: err}).Error() + ": nothing was written to it",
			Fix: []string{"python3 -m json.tool " + path + " shows where; fix it and run ./install.sh again."}}
	}
	if !changed && there {
		r.Say(Pass, in.short(path)+" · in place already")
		return nil
	}
	if err := in.makeDirs(r, dir); err != nil {
		return err
	}
	orig, err := in.jsonOrig(r, path, there)
	if err != nil {
		return err
	}
	if err := r.Record(JSON, path, orig+" sha="+sha(out)+wordWas(r, path, raw, out)); err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	if err := writeFile(path, out, perm); err != nil {
		return err
	}
	r.Say(Pass, in.short(path)+" · "+in.wiredSays())
	return nil
}

// jsonOrig is what the settings were before the installer first touched
// them: none, or the copy kept aside then.
func (in *Install) jsonOrig(r *Run, path string, there bool) (string, error) {
	if e, ok := r.First(JSON, path); ok {
		switch {
		case metaHas(e.Meta, "created"):
			return "created", nil
		case metaHas(e.Meta, Adopted):
			// Wired by hand before the installer: no copy of it as it was
			// before the panel exists, so the undo only takes the panel out.
			return Adopted, nil
		}
		return "orig=" + metaValue(e.Meta, "orig"), nil
	}
	if !there {
		return "created", nil
	}
	b, err := in.backup(path)
	if err != nil {
		return "", fmt.Errorf("%s was not kept aside before the change: %w", path, err)
	}
	return "orig=" + b, nil
}

// wordWas is what the env of the settings held for the length of the panel's
// word before the installer raised it, as a word of the line of the manifest:
// carried from an earlier line that says it, else taken from the file when
// this write raises it or the file holds the panel's value already — the
// unwiring takes that value out as the panel's. Else nothing. An empty value
// is a key that was not there.
func wordWas(r *Run, path string, raw, out []byte) string {
	key := toolset.WordEnv + "="
	if r.Manifest != nil {
		es, _ := ReadManifest(r.Manifest.Path)
		for _, e := range es {
			if e.Kind == string(JSON) && e.Target == path && metaHas(e.Meta, key) {
				return " " + key + metaValue(e.Meta, toolset.WordEnv)
			}
		}
	}
	before, _ := wordIn(raw)
	if after, _ := wordIn(out); after == before && before != strconv.Itoa(toolset.WordMax) {
		return ""
	}
	return " " + key + url.QueryEscape(before)
}

// wiredSays is what the wiring put in, in a line.
func (in *Install) wiredSays() string {
	w := in.wiring()
	hooks := 0
	for _, h := range kitHooks {
		if w.has(h.Part) {
			hooks++
		}
	}
	return fmt.Sprintf("%s, the status line before yours, %s", count(hooks, "hook"),
		count(AllowRules(w.has), "allow rule"))
}

// wireMCP gives the account the panel's server, through claude's own
// command. An entry of another path or another state directory is taken out
// and put in again: claude refuses a second one of a name.
func (in *Install) wireMCP(r *Run, dir string) error {
	want := in.mcpWant()
	have, there := in.mcpHas(dir)
	if there && have.same(want) {
		return nil
	}
	file := in.mcpFile(dir)
	if err := r.Once(MCP, dir, "claude="+in.claude()+" file="+file); err != nil {
		return err
	}
	env, unset := accountEnv(dir, file)
	return in.addMCP(r, in.claude(), dir, file, there, env, unset)
}

// addMCP gives the account the panel's server of this install by claude mcp
// add of the claude named, a server of another path taken out first.
func (in *Install) addMCP(r *Run, claude, dir, file string, there bool, env, unset []string) error {
	if there {
		_, err := r.Exec(Cmd{Argv: MCPRemove(claude), Env: env, Unset: unset, Limit: time.Minute})
		if err != nil && !gone(err, MCPGone) {
			return fail("claude mcp remove failed for "+in.short(dir)+": "+claude+" --version and the lines above say more", err)
		}
	}
	if _, err := r.Exec(Cmd{Argv: MCPAdd(claude, in.wiring()), Env: env, Unset: unset, Limit: time.Minute}); err != nil {
		return fail("claude mcp add failed for "+in.short(dir)+": "+claude+" --version and the lines above say more", err)
	}
	r.Say(Pass, in.short(file)+" · the panel's tools, by claude mcp add")
	return nil
}

// signIn hands the terminal to claude for an account the person chose to
// sign in to now, and looks again once claude is back. A sign-in that did
// not happen stops nothing: the account's sessions start once it does.
func (in *Install) signIn(r *Run, dir string) {
	if !in.toSignIn(dir) {
		return
	}
	later := "claude is not signed in to " + in.short(dir) + ": " + in.signInLine(dir) + " signs in, and its sessions start after that"
	if r.Hand == nil {
		r.Say(Warn, "no terminal to sign in at: "+in.signInLine(dir))
		r.Remind(later)
		return
	}
	env, unset := accountEnv(dir, in.mcpFile(dir))
	err := r.Hand(Handover{Title: "Sign in", Argv: []string{in.claude()}, Direct: true, Env: env, Unset: unset,
		Says: "claude opens here to sign in to " + in.short(dir) + " · /exit brings you back"})
	if signed, how := in.S.SignedIn(dir); signed {
		r.Say(Pass, in.short(dir)+" · "+how)
		return
	}
	why := "claude came back and " + in.short(dir) + " is not signed in"
	if err != nil {
		why = "claude ended: " + firstLine(err.Error())
	}
	r.Say(Warn, why+"; "+in.signInLine(dir)+" signs in later")
	r.Remind(later)
}

// undoJSON takes the panel out of claude's settings. A file as the
// installer last wrote it goes back to what it was, byte for byte: the copy
// kept aside, or no file. One changed since loses the panel's hooks, status
// line and rules by the tails of their paths and keeps the rest.
func undoJSON(r *Run, e Entry) error {
	raw, err := os.ReadFile(e.Target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	st, err := os.Stat(e.Target)
	if err != nil {
		return err
	}
	if sha(raw) == metaValue(e.Meta, "sha") {
		if orig := metaValue(e.Meta, "orig"); orig != "" {
			back, err := os.ReadFile(orig)
			if err != nil {
				return fmt.Errorf("the copy of %s kept aside is gone: %w", e.Target, err)
			}
			return writeFile(e.Target, back, st.Mode().Perm())
		}
		if metaHas(e.Meta, "created") {
			return removeIfThere(e.Target)
		}
	}
	out, changed, err := Unwire(raw)
	if err != nil {
		r.Say(Warn, (&BrokenSettings{Path: e.Target, Err: err}).Error()+": the panel's hooks stay in it until it parses")
		return nil
	}
	if metaHas(e.Meta, toolset.WordEnv+"=") {
		was, _ := url.QueryUnescape(metaValue(e.Meta, toolset.WordEnv))
		var restored bool
		out, restored = restoreWord(raw, out, was)
		changed = changed || restored
	}
	if !changed {
		return nil
	}
	if metaHas(e.Meta, "created") && emptySettings(out) {
		return removeIfThere(e.Target)
	}
	r.Say(Note, e.Target+": the panel is taken out, the rest stays as you left it, laid out as claude lays it out")
	return writeFile(e.Target, out, st.Mode().Perm())
}

// undoMCP takes the panel's server out of an account, through claude.
func undoMCP(r *Run, e Entry) error {
	claude := metaValue(e.Meta, "claude")
	if claude == "" {
		claude = "claude"
	}
	file := metaValue(e.Meta, "file")
	if file == "" {
		file = filepath.Join(e.Target, ".claude.json")
	}
	env, unset := accountEnv(e.Target, file)
	_, err := r.Exec(Cmd{Argv: []string{claude, "mcp", "remove", "aacpanel", "-s", "user"}, Env: env, Unset: unset, Limit: time.Minute})
	if err != nil && gone(err, "no mcp server named") {
		return nil
	}
	return err
}

// Credentials copied onto a machine let stream sessions run, but leave
// interactive claude at its first-run screen. Only the person completes it.
func (s *Survey) onboardingMind() []string {
	var out []string
	for _, dir := range split(s.valueOr("accounts", "")) {
		if needsOnboarding(s.m, dir, s.Facts.Account.Home) {
			out = append(out, "claude onboarding is incomplete in "+s.Facts.Short(dir)+
				": tmux sessions stop on the first-run screen; stream sessions work. Run "+s.signInLine(dir)+" once in a terminal.")
		}
	}
	return out
}

// signInMind are the accounts the person left to sign in to later.
func (s *Survey) signInMind() []string {
	var out []string
	for _, dir := range split(s.valueOr("accounts", "")) {
		if s.valueOr("login:"+dir, "") != "later" {
			continue
		}
		if signed, _ := s.SignedIn(dir); signed {
			continue
		}
		out = append(out, "claude is not signed in to "+s.Facts.Short(dir)+": "+s.signInLine(dir)+" signs in, and its sessions start after that")
	}
	return out
}

// signInLine is the command that signs an account in by hand, as the
// answers so far name claude: ~/.claude without CLAUDE_CONFIG_DIR, which
// would make claude keep a second .claude.json inside it.
func (s *Survey) signInLine(dir string) string {
	line := s.valueOr("claude", "claude")
	if !contours.IsDefaultConfig(dir, s.Facts.Account.Home) {
		line = "CLAUDE_CONFIG_DIR=" + s.Facts.Short(dir) + " " + line
	}
	return line
}

// ---- the questions of claude ----

func (s *Survey) claude() []Question {
	f := s.Facts
	cmd := Question{
		ID: "claude", Tab: "claude", Prompt: "What starts claude?", Form: One,
		Own: typeOwn, Flag: "--claude", Check: checkPaths,
	}
	switch {
	case f.ClaudeOffPath:
		cmd.Options = []Option{{Value: f.Claude, Label: f.Short(f.Claude), Source: "the native installer",
			Detail: "Where Anthropic's native installer puts it; not on PATH until your next login."}}
	case f.Claude != "":
		cmd.Options = []Option{{Value: f.Claude, Label: f.Short(f.Claude), Source: "command -v claude",
			Detail: "Found with command -v claude. The link is kept as it is, so an update of claude reaches the panel."}}
	case s.valueOr("pkg:claude", "") == yes:
		native := NativeClaude(f.Account.Home)
		cmd.Options = []Option{{Value: native, Label: f.Short(native), Source: "the native installer",
			Detail: "Where Anthropic's native installer puts it."}}
	}
	s.prefer(&cmd, HostEnvFile, "AACP_CLAUDE", "The current command: a wrapper of your own stays.")

	accounts := Question{
		ID: "accounts", Tab: "Accounts", Prompt: "Which claude accounts does the panel serve?", Form: Many,
		Note: "Each account gets the panel's hooks and tools and becomes a contour on the map.",
		Own:  typePath, Flag: "--account", Check: checkPaths,
	}
	personal := contours.DefaultConfig(f.Account.Home)
	for i, a := range s.Found.Accounts {
		accounts.Options = append(accounts.Options, Option{Value: a.Dir, Label: f.Short(a.Dir),
			Source: "found", On: a.Dir == personal || i == 0})
	}
	accounts.source = "found"
	if len(accounts.Options) == 0 {
		accounts.Options = []Option{{Value: personal, Label: f.Short(personal), On: true, Source: "claude's own",
			Detail: "not there yet: claude makes it on its first start"}}
		accounts.source = "claude's own"
	}
	if _, ok := s.before(HostEnvFile, contours.HomeEnv); ok {
		s.preferList(&accounts, HostEnvFile, contours.HomeEnv, ":")
	} else if dirs := s.registered(); len(dirs) > 0 {
		s.preferParts(&accounts, dirs)
	}
	for i, o := range accounts.Options {
		if o.Source != "claude's own" {
			_, accounts.Options[i].Detail = s.SignedIn(o.Value)
		}
	}

	transport := Question{
		ID: "transport", Tab: "Sessions", Prompt: "How are sessions kept?", Form: One,
		Options: []Option{
			{Value: "stream", Label: "On the stream", Source: "recommended",
				Detail: "The panel speaks claude's own protocol: the feed, questions and permissions as in the native client. tmux stays as the way back."},
			{Value: "tmux", Label: "In tmux",
				Detail: "claude runs in a terminal and the panel types the keys; tmux attach reaches a session whatever happens to the panel."},
		},
		Flag: "--transport", Values: []string{"stream", "tmux"},
	}
	transport.Default = transport.Options[0].Value
	return []Question{cmd, accounts, transport}
}

// registered are the accounts of the wrapper registry an earlier install
// names instead of a list of accounts.
func (s *Survey) registered() []string {
	var out []string
	for _, c := range s.registry() {
		if c.Config != "" && !slices.Contains(out, c.Config) {
			out = append(out, c.Config)
		}
	}
	return out
}

// registry is the wrapper registry an earlier install names in host.env.
func (s *Survey) registry() []contours.Contour {
	reg, ok := s.before(HostEnvFile, contours.RegistryEnv)
	if !ok || reg == "" {
		return nil
	}
	home := s.Facts.Account.Home
	raw, err := s.m.ReadFile(Expand(reg, home))
	if err != nil {
		return nil
	}
	return contours.ParseRegistry(raw, home)
}

// SignedIn tells whether claude can work under an account, and how that is
// known. claude keeps its own sign-in in .credentials.json; an account the
// wrapper of the registry signs in with a token of its file, or whose
// settings hand claude a key, has none there and is signed in all the same.
func (s *Survey) SignedIn(dir string) (bool, string) {
	dir = Expand(dir, s.Facts.Account.Home)
	if exists(s.m, filepath.Join(dir, ".credentials.json")) {
		return true, "signed in"
	}
	for _, c := range s.registry() {
		if filepath.Clean(c.Config) == filepath.Clean(dir) && c.Token != "" && exists(s.m, c.Token) {
			return true, "signed in by the wrapper, with " + s.Facts.Short(c.Token)
		}
	}
	if raw, err := s.m.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		var set struct {
			APIKeyHelper string            `json:"apiKeyHelper"`
			Env          map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &set) == nil &&
			(set.APIKeyHelper != "" || set.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "" || set.Env["ANTHROPIC_API_KEY"] != "") {
			return true, "signed in by its settings"
		}
	}
	return false, "not signed in"
}

// signInLaterEnv lists, in host.env, the accounts whose sign-in the install
// left for later. Only the installer reads it: a run that keeps the settings
// keeps that answer rather than hand the terminal to claude again.
const signInLaterEnv = "AACP_SIGN_IN_LATER"

// signIn asks, for every chosen account claude is not signed in to, whether
// to sign in now. The sign-in itself hands the terminal to claude.
func (s *Survey) signIn() []Question {
	var qs []Question
	later, _ := s.before(HostEnvFile, signInLaterEnv)
	left := split(s.expandAll(strings.ReplaceAll(later, ":", ",")))
	for _, dir := range split(s.valueOr("accounts", "")) {
		if in, _ := s.SignedIn(dir); in {
			continue
		}
		short := s.Facts.Short(dir)
		q := Question{
			ID: "login:" + dir, Tab: short, Prompt: "Sign in to " + short + " now?", Form: One, For: dir,
			Options: []Option{
				{Value: "now", Label: "Yes — claude opens here, /exit brings you back", Source: "a person at the terminal"},
				{Value: "later", Label: "Later", Source: "no terminal to sign in at",
					Detail: "The account's sessions start once you sign in: " + s.signInLine(dir)},
			},
			Flag: "--claude-login", Values: []string{"now", "later"},
		}
		q.Default = "later"
		if s.m.Terminal() {
			q.Default = "now"
		}
		if slices.Contains(left, dir) {
			s.preferValue(&q, "later", "")
		}
		qs = append(qs, q)
	}
	return qs
}

// ---- the plan and the check ----

// hooks is how many hooks the kit wires into claude: the question relay and
// every hook part that is checked.
func (s *Survey) hooks() int {
	return Hooks(s.Has)
}

// allows is how many allow rules go into permissions: the panel's tools, and
// the restart with Self-restart.
func (s *Survey) allows() int {
	return AllowRules(s.Has)
}

// wiringLink is claude's wiring in every account: the question hook once and
// the limits in the status line hold the chain. The panel's server in the
// account serves sessions started by hand — the panel gives its own
// sessions the server at their start — so one missing is a warning.
func (in *Install) wiringLink() []chainLink {
	var bad, dirs, bare []string
	for _, dir := range in.accounts() {
		dirs = append(dirs, in.short(dir))
		raw, err := in.M.ReadFile(in.settingsPath(dir))
		if err != nil {
			bad = append(bad, in.short(dir)+" has no settings.json")
			continue
		}
		if n, err := wiredHooks(raw, askHook); err != nil || n != 1 {
			bad = append(bad, fmt.Sprintf("%s runs the question hook %d times", in.short(dir), n))
		}
		if !ownsStatus(statusLineOf(raw)) {
			bad = append(bad, in.short(dir)+" has no limits snapshot in its status line")
		}
		if have, ok := in.mcpHas(dir); !ok || !have.same(in.mcpWant()) {
			bare = append(bare, in.short(dir))
		}
	}
	if len(bad) > 0 {
		return []chainLink{broken("./install.sh wires the accounts again.", "claude wiring: %s", strings.Join(bad, "; "))}
	}
	if len(bare) > 0 {
		return []chainLink{pass("claude wiring in %s: hook once, status line chained", strings.Join(dirs, ", ")),
			{mark: Warn, text: "no aacpanel server of this install in " + strings.Join(bare, ", ") +
				": the sessions the panel starts get it at their start, a session started by hand has none of the panel's tools"}}
	}
	return []chainLink{pass("claude wiring in %s: hook once, status line chained, MCP server listed", strings.Join(dirs, ", "))}
}
