// Package contours reads the layout of claude contours.
package contours

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostpaths"
)

// RegistryEnv is the variable holding the path to the wrapper registry.
const RegistryEnv = "AACP_CLAUDE_REGISTRY"

// HomeEnv lists the config directories of the contours, separated by colons.
const HomeEnv = "AACP_CLAUDE_HOME"

// Personal is the name of the personal contour.
const Personal = "personal"

// AgentsEnv lists the agents the install chose for the panel to serve, by
// name and apart by commas: claude,codex. Names are words, not paths, so the
// list is written as the installer's --agents takes it rather than with the
// colons of the lists of directories.
const AgentsEnv = "AACP_AGENTS"

// Serves tells whether the host serves the agent: AgentsEnv names it, or is
// not set at all — an install made before the choice serves every agent it
// finds, as it did. Every list of an agent's contours and homes asks this
// first, so an agent taken off is offered nowhere though the keys of its
// homes stay in host.env for the day it is chosen again. The collector reads
// the same rule (agent/contours.py, served).
func Serves(agent string) bool {
	raw := strings.TrimSpace(os.Getenv(AgentsEnv))
	if raw == "" {
		return true
	}
	for _, name := range strings.Split(raw, ",") {
		if strings.TrimSpace(name) == agent {
			return true
		}
	}
	return false
}

// DefaultAgent returns the first known agent listed in AgentsEnv, or "claude"
// when unset, empty, or matching none of claude, codex, agy.
func DefaultAgent() string {
	raw := strings.TrimSpace(os.Getenv(AgentsEnv))
	if raw == "" {
		return "claude"
	}
	for _, name := range strings.Split(raw, ",") {
		switch strings.TrimSpace(name) {
		case "claude", "codex", "agy":
			return strings.TrimSpace(name)
		}
	}
	return "claude"
}

// DefaultConfig is the config directory claude reads when nothing names
// another: .claude in the home directory. The contour kept there is the
// personal one, whatever the map calls it and wherever it stands on it.
func DefaultConfig(home string) string {
	return filepath.Join(home, ".claude")
}

// IsDefaultConfig reports that dir, a leading ~ read as home, is the default
// config directory of home.
func IsDefaultConfig(dir, home string) bool {
	return home != "" && filepath.Clean(expand(dir, home)) == DefaultConfig(home)
}

// Contour is a claude contour: its own config directory for a group of projects.
type Contour struct {
	Profile string
	Prefix  string
	Config  string
	// Token is the file the wrapper signs the account in with, instead of
	// a sign-in claude keeps in the directory; empty when there is none.
	Token string
}

// Load returns the contours from the registry, in file order, and none on a
// host that does not serve claude: not even the personal one.
func Load() []Contour {
	if !Serves("claude") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	out := fromRegistry(home)
	if len(out) == 0 {
		return []Contour{{Profile: "personal", Prefix: "*", Config: DefaultConfig(home)}}
	}
	return out
}

func fromRegistry(home string) []Contour {
	reg := os.Getenv(RegistryEnv)
	if reg == "" {
		return nil
	}
	raw, err := os.ReadFile(reg)
	if err != nil {
		return nil
	}
	return ParseRegistry(raw, home)
}

// ParseRegistry reads a wrapper registry: a contour a line, as
// profile|prefix|config directory|token, with # for a comment. The token is
// the file the wrapper signs the account in with, "-" for none; the fields
// after it are not the contour's.
func ParseRegistry(raw []byte, home string) []Contour {
	var out []Contour
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 3 {
			continue
		}
		c := Contour{
			Profile: strings.TrimSpace(parts[0]),
			Prefix:  strings.TrimSpace(parts[1]),
			Config:  expand(strings.TrimSpace(parts[2]), home),
		}
		if len(parts) > 3 {
			if token := strings.TrimSpace(parts[3]); token != "-" {
				c.Token = expand(token, home)
			}
		}
		out = append(out, c)
	}
	return out
}

// ConfigDirs returns every config directory claude runs with on this host:
// those of the contours it lists, the personal one first, then the home of
// every claude account of a working contour, by contour and account. shared/
// of a working contour is none of them: no session starts on it.
func ConfigDirs() []string {
	out := ContourDirs()
	for _, h := range AccountHomes("claude") {
		if !slices.Contains(out, h.Dir) {
			out = append(out, h.Dir)
		}
	}
	return out
}

// ContourDirs returns the config directories of the contours the host lists
// — its environment and the wrapper's registry — the personal one first,
// without the homes of accounts. A host that does not serve claude lists
// none, ~/.claude included, which is otherwise there by default.
func ContourDirs() []string {
	if !Serves("claude") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var out []string
	add := func(dir string) {
		dir = expand(strings.TrimSpace(dir), home)
		if dir == "" || slices.Contains(out, dir) {
			return
		}
		out = append(out, dir)
	}
	for _, dir := range envDirs(home) {
		add(dir)
	}
	for _, c := range fromRegistry(home) {
		add(c.Config)
	}
	return out
}

// AccountHome is the home of an account of a working contour.
type AccountHome struct {
	Contour, Account, Dir string
}

// AccountHomes are the homes of the agent's accounts in the working contours
// of the panel's root, by contour and account, as the disk has them: the host
// does not read the map. A host whose panel has no root of its own yet has
// none, and neither has one that does not serve the agent.
func AccountHomes(agent string) []AccountHome {
	if !Serves(agent) {
		return nil
	}
	paths := hostpaths.New(os.Getenv)
	if paths.Layout() != 1 {
		return nil
	}
	held, err := os.ReadDir(filepath.Join(paths.Root(), contourhome.Dir))
	if err != nil {
		return nil
	}
	var out []AccountHome
	for _, c := range held {
		if !c.IsDir() || contourhome.Name(c.Name()) != nil {
			continue
		}
		of, err := contourhome.Of(paths.Root(), c.Name(), agent)
		if err != nil {
			continue
		}
		accounts, err := os.ReadDir(filepath.Join(of.Dir, "accounts"))
		if err != nil {
			continue
		}
		for _, a := range accounts {
			if a.IsDir() && contourhome.Name(a.Name()) == nil {
				out = append(out, AccountHome{Contour: c.Name(), Account: a.Name(), Dir: of.Account(a.Name())})
			}
		}
	}
	return out
}

// WorkingContour names the working contour a path lies in: anything under
// contours/<contour>/ of the panel's root is that contour's.
func WorkingContour(dir string) (string, bool) {
	paths := hostpaths.New(os.Getenv)
	if paths.Layout() != 1 || !filepath.IsAbs(dir) {
		return "", false
	}
	return contourUnder(filepath.Join(paths.Root(), contourhome.Dir), filepath.Clean(dir))
}

// WorkingOf names the working contour a path lies in or leads into. The old
// place of a home moved into a working contour is a link to the home of its
// account, and a session started there runs on that account: named after the
// link, it would be a contour the map does not have.
func WorkingOf(dir string) (string, bool) {
	if contour, ok := WorkingContour(dir); ok {
		return contour, true
	}
	paths := hostpaths.New(os.Getenv)
	if paths.Layout() != 1 || !filepath.IsAbs(dir) {
		return "", false
	}
	base, errBase := filepath.EvalSymlinks(filepath.Join(paths.Root(), contourhome.Dir))
	real, errReal := filepath.EvalSymlinks(dir)
	if errBase != nil || errReal != nil {
		return "", false
	}
	return contourUnder(base, real)
}

// contourUnder names the contour of dir under the directory of the working
// contours.
func contourUnder(base, dir string) (string, bool) {
	rel, err := filepath.Rel(base, dir)
	if err != nil {
		return "", false
	}
	name, _, _ := strings.Cut(rel, string(filepath.Separator))
	if contourhome.Name(name) != nil {
		return "", false
	}
	return name, true
}

func envDirs(home string) []string {
	raw, ok := os.LookupEnv(HomeEnv)
	if !ok || strings.TrimSpace(raw) == "" {
		if home == "" {
			return nil
		}
		return []string{DefaultConfig(home)}
	}
	return strings.Split(raw, string(os.PathListSeparator))
}

// CodexHomesEnv lists the CODEX_HOME directories of the codex contours,
// separated by colons.
const CodexHomesEnv = "AACP_CODEX_HOMES"

// CodexHome is the home directory of one codex contour: where its daemon keeps
// its control socket and its conversations.
type CodexHome struct {
	Dir     string
	Contour string
	// Account is the account of a working contour whose home this is; empty
	// for a home the host lists.
	Account string
}

// Name is how the panel tells a home from the others: its contour, and for
// the home of an account of a working contour the account after it — a
// contour holds several of those, and a daemon runs in each.
func (h CodexHome) Name() string {
	if h.Account == "" {
		return h.Contour
	}
	return h.Contour + "/" + h.Account
}

// CodexHomes returns every codex home of the host: the homes of the contours
// it lists, then the home of every codex account of a working contour, by
// contour and account, under the contour it lies in. shared/ of a working
// contour is none of them: no daemon runs on it.
func CodexHomes() []CodexHome {
	out := listedCodexHomes()
	for _, h := range AccountHomes("codex") {
		if !slices.ContainsFunc(out, func(l CodexHome) bool { return l.Dir == h.Dir }) {
			out = append(out, CodexHome{Dir: h.Dir, Contour: h.Contour, Account: h.Account})
		}
	}
	return out
}

// listedCodexHomes returns the codex homes of the contours, ~/.codex when
// none is named, each under the contour it pairs with.
//
// A home is named the way a claude config directory is — ~/.codex is the
// personal one, any other its directory's name without the leading dot — and
// pairs with the claude contour whose account bears that name, ContourOf's
// name: ~/.codex-profiles/claude-work with the account of ~/.claude-work.
// Failing that, it pairs with the contour the installer puts on the map under
// that name, SuggestedName's: ~/.codex-profiles/work with the same account,
// which the installer offers to call work. Either way the home stands under
// the account's name, so the archive, the threads and New of the contour find
// it the same.
//
// A contour pairs with one home. The home named after the account wins over
// the one named after the map, and of two of one name the first listed; a home
// left over, like one that claims no contour, stands as a contour of its own
// name, paired with no account. The host does not read the map: a contour
// renamed there after the install pairs only by its account's name.
//
// A host that does not serve codex lists none, ~/.codex included, which is
// otherwise there by default. One that does not serve claude has no claude
// account to pair a home with: every home stands under its own name, the one
// the installer gives its contour on the map.
func listedCodexHomes() []CodexHome {
	if !Serves("codex") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	raw := strings.TrimSpace(os.Getenv(CodexHomesEnv))
	if raw == "" {
		if home == "" {
			return nil
		}
		raw = filepath.Join(home, ".codex")
	}
	var dirs []string
	for _, dir := range strings.Split(raw, string(os.PathListSeparator)) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(expand(dir, home))
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return paired(dirs, home)
}

// paired puts each codex home under the contour it pairs with, by the rule of
// CodexHomes: every home named after an account first, whatever its place in
// the list, then the homes named after the map.
func paired(dirs []string, home string) []CodexHome {
	var accounts, suggested []string
	// A home of a working contour's account is named by the contour: taken
	// for an account of the host, it would pair a codex home of that name
	// away from the contour of the registry it pairs with.
	for _, dir := range ContourDirs() {
		accounts = append(accounts, ContourOf(dir))
		suggested = append(suggested, SuggestedName(dir, home))
	}
	out := make([]CodexHome, len(dirs))
	claimed := map[string]bool{}
	for i, dir := range dirs {
		out[i].Dir = dir
		if name := codexName(dir); slices.Contains(accounts, name) && !claimed[name] {
			out[i].Contour, claimed[name] = name, true
		}
	}
	for i := range out {
		if out[i].Contour != "" {
			continue
		}
		name := codexName(out[i].Dir)
		if at := slices.Index(suggested, name); at >= 0 && !claimed[accounts[at]] {
			out[i].Contour, claimed[accounts[at]] = accounts[at], true
			continue
		}
		out[i].Contour = name
	}
	return out
}

// NameOfCodexHome is the name of a codex home the way a claude contour is
// named by its config directory: the default one is the personal contour,
// any other its directory's name without the leading dot.
func NameOfCodexHome(dir string) string { return codexName(dir) }

// codexName is the name of a codex home the way a claude contour is named by
// its config directory: the default one is the personal contour, any other is
// its directory's name without the leading dot.
func codexName(dir string) string {
	name := filepath.Base(dir)
	if name == ".codex" {
		return Personal
	}
	return strings.TrimLeft(name, ".")
}

// CodexContour names the contour of a codex home: the working contour it lies
// in or leads into, else the one it pairs with where it is listed, and its
// own name otherwise — the contour a home of that directory would stand as on
// its own.
func CodexContour(dir string) string {
	dir = filepath.Clean(dir)
	if contour, ok := WorkingOf(dir); ok {
		return contour
	}
	for _, h := range listedCodexHomes() {
		if h.Dir == dir {
			return h.Contour
		}
	}
	return codexName(dir)
}

// SuggestedName is the name the installer offers for the contour of a claude
// config directory on the map: the personal contour for the default one, any
// other its directory's name without a leading ".claude-" or dot, in lower
// case — ~/.claude-work is work, where the account's own name is claude-work.
func SuggestedName(dir, home string) string {
	if IsDefaultConfig(dir, home) {
		return Personal
	}
	name := strings.TrimPrefix(filepath.Base(dir), ".claude-")
	return strings.ToLower(strings.TrimPrefix(name, "."))
}

// ContourOf names the contour of a claude config directory: the working
// contour it lies in or leads into, else as the registry names it, and otherwise after the
// directory, the way a codex home is named — the default one is the personal
// contour, any other is its name without the leading dot. No directory is the
// default one.
func ContourOf(configDir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	if strings.TrimSpace(configDir) == "" {
		return Personal
	}
	dir := filepath.Clean(expand(strings.TrimSpace(configDir), home))
	if contour, ok := WorkingOf(dir); ok {
		return contour
	}
	for _, c := range fromRegistry(home) {
		if filepath.Clean(c.Config) == dir {
			return c.Profile
		}
	}
	if IsDefaultConfig(dir, home) {
		return Personal
	}
	return strings.TrimLeft(filepath.Base(dir), ".")
}

// CodexHomeOf is the codex home of the contour a claude config directory
// stands for: the home the host lists that pairs with it, by the rule of
// CodexHomes. A contour without one has no codex daemon for its projects; the
// home of an account is started on by the account's names alone.
func CodexHomeOf(configDir string) (CodexHome, bool) {
	return ListedCodexHome(ContourOf(configDir))
}

// ListedCodexHome is the codex home the host lists that pairs with the
// contour of the name, by the rule of CodexHomes: the home a project of a
// contour with no config directory of its own starts its codex threads on.
// No name is no contour, and has none: an empty one never stands for the
// personal contour's ~/.codex.
func ListedCodexHome(contour string) (CodexHome, bool) {
	if contour == "" {
		return CodexHome{}, false
	}
	for _, h := range listedCodexHomes() {
		if h.Contour == contour {
			return h, true
		}
	}
	return CodexHome{Contour: contour}, false
}

// AgyHomesEnv lists the --gemini_dir data directories of the agy contours,
// separated by colons.
const AgyHomesEnv = "AACP_AGY_HOMES"

// AgyHome is the data directory of one agy contour or working-contour account.
type AgyHome struct {
	Dir     string
	Contour string
	// Account is the account of a working contour whose home this is; empty
	// for a home the host lists.
	Account string
}

// Name tells one agy home from the others: its contour, and for a working
// contour's account home the account after it.
func (h AgyHome) Name() string {
	if h.Account == "" {
		return h.Contour
	}
	return h.Contour + "/" + h.Account
}

// AgyHomes returns every agy home of the host: the homes the host lists
// (~/.gemini by default for personal), then every agy account home of a
// working contour. A host that does not serve agy lists none.
func AgyHomes() []AgyHome {
	out := listedAgyHomes()
	for _, h := range AccountHomes("agy") {
		if !slices.ContainsFunc(out, func(l AgyHome) bool { return l.Dir == h.Dir }) {
			out = append(out, AgyHome{Dir: h.Dir, Contour: h.Contour, Account: h.Account})
		}
	}
	return out
}

func listedAgyHomes() []AgyHome {
	if !Serves("agy") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	raw := strings.TrimSpace(os.Getenv(AgyHomesEnv))
	if raw == "" {
		if home == "" {
			return nil
		}
		raw = filepath.Join(home, ".gemini")
	}
	var dirs []string
	for _, dir := range strings.Split(raw, string(os.PathListSeparator)) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(expand(dir, home))
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return pairedAgy(dirs, home)
}

func pairedAgy(dirs []string, home string) []AgyHome {
	var accounts, suggested []string
	for _, dir := range ContourDirs() {
		accounts = append(accounts, ContourOf(dir))
		suggested = append(suggested, SuggestedName(dir, home))
	}
	out := make([]AgyHome, len(dirs))
	claimed := map[string]bool{}
	for i, dir := range dirs {
		out[i].Dir = dir
		if name := agyName(dir); slices.Contains(accounts, name) && !claimed[name] {
			out[i].Contour, claimed[name] = name, true
		}
	}
	for i := range out {
		if out[i].Contour != "" {
			continue
		}
		name := agyName(out[i].Dir)
		if at := slices.Index(suggested, name); at >= 0 && !claimed[accounts[at]] {
			out[i].Contour, claimed[accounts[at]] = accounts[at], true
			continue
		}
		out[i].Contour = name
	}
	return out
}

// NameOfAgyHome is the name of an agy data directory: ~/.gemini is personal,
// any other its base name without leading dots.
func NameOfAgyHome(dir string) string { return agyName(dir) }

func agyName(dir string) string {
	name := filepath.Base(dir)
	if name == ".gemini" {
		return Personal
	}
	return strings.TrimLeft(name, ".")
}

// AgyContour names the contour of an agy data directory: the working contour
// it lies in or leads into, else the listed contour it pairs with, else its
// own directory name.
func AgyContour(dir string) string {
	dir = filepath.Clean(dir)
	if contour, ok := WorkingOf(dir); ok {
		return contour
	}
	for _, h := range listedAgyHomes() {
		if h.Dir == dir {
			return h.Contour
		}
	}
	return agyName(dir)
}

// AgyHomeOf is the listed agy home paired with the contour of a claude config
// directory. A working contour with no listed agy home returns false: ~/.gemini
// stands for the personal contour alone.
func AgyHomeOf(configDir string) (AgyHome, bool) {
	return ListedAgyHome(ContourOf(configDir))
}

// ListedAgyHome is the listed agy home paired with contour. Empty contour
// returns false so it never falls back to ~/.gemini.
func ListedAgyHome(contour string) (AgyHome, bool) {
	if contour == "" {
		return AgyHome{}, false
	}
	for _, h := range listedAgyHomes() {
		if h.Contour == contour {
			return h, true
		}
	}
	return AgyHome{Contour: contour}, false
}

func expand(dir, home string) string {
	if home != "" && strings.HasPrefix(dir, "~/") {
		return filepath.Join(home, dir[2:])
	}
	return dir
}
