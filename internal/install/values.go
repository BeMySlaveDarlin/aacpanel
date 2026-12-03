package install

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
)

// StateDir is the state directory the answers chose.
func (s *Survey) StateDir() string { return s.valueOr("state", DefaultStateDir) }

// HostCfgDirEnv is the key of the .env that names the directory compose
// mounts the host description from.
const HostCfgDirEnv = "AACP_HOSTCFG_DIR"

// ExecDir is where the executor keeps its socket: the directory compose
// mounts into the service.
func (f Facts) ExecDir() string {
	return fmt.Sprintf("/run/user/%d/aacpanel-exec", f.Account.UID)
}

// HostEnv is what the answers write into host.env: the keys every process
// of the panel reads, and the two the machine gives without asking — the
// clone and the user.
func (s *Survey) HostEnv() []Var {
	f := s.Facts
	home := f.Account.Home
	out := []Var{
		{Key: hostcfg.StateDirEnv, Value: s.StateDir()},
		{Key: hostcfg.HostEnv, Value: s.valueOr("host", "")},
		{Key: hostcfg.RepoEnv, Value: f.Clone},
		{Key: hostcfg.UnixUserEnv, Value: f.Account.Name},
		{Key: hostcfg.HomeSessionEnv, Value: s.valueOr("home", "")},
		{Key: hostcfg.LangEnv, Value: s.valueOr("locale", "")},
	}
	// No windows is an answer of its own: the empty template, and no
	// display to open anything on.
	terminal, display := s.valueOr("terminal", ""), ""
	if terminal != "" {
		display = s.valueOr("display", "")
	}
	out = append(out, Var{Key: "AACP_TERMINAL", Value: terminal}, Var{Key: hostcfg.DisplayEnv, Value: display})
	if g, ok := s.Value("auto"); ok && terminal != "" {
		v := "1"
		if g.Value == no {
			v = "0"
		}
		out = append(out, Var{Key: "AACP_TERMINAL_AUTO", Value: v})
	}
	// The agents of the run, on every run: an agent taken off leaves the
	// list, and the host offers it nowhere, though the keys of its program
	// and homes below stay for the run that chooses it again.
	var served []string
	for _, a := range s.inRun() {
		served = append(served, a.name())
	}
	out = append(out, Var{Key: contours.AgentsEnv, Value: strings.Join(served, ",")})
	if c := s.valueOr("claude", ""); c != "" {
		out = append(out, Var{Key: "AACP_CLAUDE", Value: c})
	}
	if c := s.valueOr("codex", ""); c != "" {
		out = append(out, Var{Key: "AACP_CODEX", Value: c})
	}
	if c := s.valueOr("agy", ""); c != "" {
		out = append(out, Var{Key: agyEnv, Value: c})
	}
	if g, ok := s.Value("codexhomes"); ok {
		out = append(out, Var{Key: contours.CodexHomesEnv, Value: strings.Join(split(g.Value), ":")})
	}
	if g, ok := s.Value("agyhomes"); ok {
		out = append(out, Var{Key: contours.AgyHomesEnv, Value: strings.Join(split(g.Value), ":")})
	}
	roots := split(s.valueOr("roots", home))
	var scan []string
	for _, r := range roots {
		if r != home {
			scan = append(scan, r)
		}
	}
	if len(scan) == 0 {
		scan = []string{home}
	}
	out = append(out,
		Var{Key: hostcfg.ProjectRootsEnv, Value: strings.Join(roots, ":")},
		Var{Key: "AACP_PROJECT_SCAN", Value: strings.Join(scan, ":")},
	)
	if accounts := split(s.valueOr("accounts", "")); len(accounts) > 0 {
		out = append(out, Var{Key: contours.HomeEnv, Value: strings.Join(accounts, ":")})
	}
	// The sign-ins left for later, once the run asked about any: an empty
	// list says every account asked about was to be signed in now.
	var later []string
	asked := false
	for _, dir := range split(s.valueOr("accounts", "")) {
		if g, ok := s.Value("login:" + dir); ok {
			asked = true
			if g.Value == "later" {
				later = append(later, dir)
			}
		}
	}
	if asked {
		out = append(out, Var{Key: signInLaterEnv, Value: strings.Join(later, ":")})
	}
	if g, ok := s.Value("move"); ok && g.Value == "later" {
		out = append(out, Var{Key: moveLaterEnv, Value: "later"})
	}
	if g, ok := s.tuned("probes"); ok {
		out = append(out, Var{Key: "AACP_PROBE_PORTS", Value: g.Value})
	}
	if g, ok := s.tuned("cores"); ok {
		out = append(out, Var{Key: hostcfg.CoresEnv, Value: g.Value})
	}
	return out
}

// tuned is the answer to a rare setting, when the person chose to tune
// them: untuned, they keep whatever the files hold, the defaults included.
func (s *Survey) tuned(id string) (Given, bool) {
	if s.valueOr("tune", no) != yes {
		return Given{}, false
	}
	return s.Value(id)
}

// DotEnv is what the answers write into the .env of the clone, besides the
// secrets, and what they take back: the keys of a part of the kit the
// earlier install had and this kit does not. An install whose kit is
// unknown — by hand, with nothing wired — loses no key.
func (s *Survey) DotEnv() (set []Var, drop []string) {
	f := s.Facts
	set = []Var{
		{Key: "AACP_UID", Value: strconv.Itoa(f.Account.UID)},
		{Key: "AACP_GID", Value: strconv.Itoa(f.Account.GID)},
		{Key: "AACP_EXEC_DIR", Value: f.ExecDir()},
		{Key: hostcfg.StateDirEnv, Value: s.StateDir()},
	}
	// Without the key compose mounts the state directory for the description.
	if r := s.layout().ref(refEnvKey, dotEnvTarget, HostCfgDirEnv); r.Value != "" {
		set = append(set, Var{Key: r.Key, Value: r.Value})
	}
	if f.LANPort != 0 && f.LANPort != PortLAN {
		set = append(set, Var{Key: "AACP_LAN_PORT", Value: strconv.Itoa(f.LANPort)})
	}
	set = append(set, s.passkeyVars()...)

	for _, p := range partsIn(envOrder) {
		on, off := p.dotEnv(s)
		set = append(set, on...)
		drop = append(drop, off...)
	}
	if len(s.legs()) > 0 {
		if g, ok := s.Value("term"); ok {
			v := "0"
			if g.Value == yes {
				v = "1"
			}
			set = append(set, Var{Key: "AACP_TERM_PUBLIC", Value: v})
		}
	}
	if g, ok := s.tuned("push"); ok {
		set = append(set, Var{Key: "AACP_PUSH_CONTACT", Value: g.Value})
	}
	if g, ok := s.tuned("life"); ok {
		idle, max, _ := strings.Cut(g.Value, "/")
		set = append(set, Var{Key: "AACP_SESSION_IDLE", Value: idle}, Var{Key: "AACP_SESSION_MAX", Value: max})
	}

	if want, asked := s.Token(); asked && !want {
		drop = append(drop, "AACP_TOKEN")
	}
	for _, p := range parts {
		if id := p.kit().ID; slices.Contains(s.was.kit, id) && !s.Has(id) {
			drop = append(drop, p.envKeys(s)...)
		}
	}
	var kept []string
	for _, k := range drop {
		if !slices.ContainsFunc(set, func(v Var) bool { return v.Key == k }) && !slices.Contains(kept, k) {
			kept = append(kept, k)
		}
	}
	return set, kept
}

// Token tells whether the .env is to hold a token a phone signs in with,
// and whether the answers said: only a home network without a domain or a
// tailnet asks, and a token nobody asked about stays as it is.
func (s *Survey) Token() (want, asked bool) {
	if !s.LANOnly() {
		return false, false
	}
	g, ok := s.Value("token")
	if !ok {
		return false, false
	}
	return g.Value == yes, true
}

// Mind are what the person should know before the plan goes and after the
// run ends: what the answers leave undone.
func (s *Survey) Mind() []string {
	var out []string
	if want, asked := s.Token(); asked && !want {
		out = append(out, "A phone cannot sign in over the home network: without a domain or Tailscale the passkeys live at localhost, and there is no token.")
	}
	for _, p := range parts {
		out = append(out, p.mind(s)...)
	}
	for _, a := range s.inRun() {
		out = append(out, a.mind(s)...)
	}
	for _, a := range s.inRun() {
		out = append(out, a.warnings(s)...)
	}
	return out
}

// Closing is what the end of an install says of the answers: where the
// token of a phone lies, and what the answers leave undone.
func (s *Survey) Closing() []string {
	var out []string
	if want, _ := s.Token(); want {
		out = append(out, "A phone signs in over the home network with the token: AACP_TOKEN in "+s.Facts.Short(filepath.Join(s.Facts.Clone, ".env"))+".")
	}
	return append(out, s.Mind()...)
}

// passkeyVars are the passkey address and its origin, when this run knows
// them and may set them: a move voids every passkey and goes only with the
// person's word, and a tailnet's name is known only once its node signs in.
func (s *Survey) passkeyVars() []Var {
	to, _ := s.PasskeyHome()
	if strings.HasSuffix(to, ".<tailnet>.ts.net") {
		return nil
	}
	if _, target, moves := s.passkeyMoves(); moves {
		if g, ok := s.Value("passkey"); !ok || g.Value != target {
			return nil
		}
	}
	origin := "https://" + to
	if to == "localhost" {
		origin = fmt.Sprintf("http://localhost:%d", PortPanel)
	}
	return []Var{{Key: "AACP_RP_ID", Value: to}, {Key: "AACP_RP_ORIGINS", Value: origin}}
}

// Packages are the apt packages the root step installs: what the person
// agreed to in block P, claude aside, which installs as the person — but
// with curl where its installer has nothing to download claude with.
func (s *Survey) Packages() []string { return s.packages() }
