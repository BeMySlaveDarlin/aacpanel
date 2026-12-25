package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostpaths"
)

// ---- uninstall ----

// Datum is a kind of the panel's data: uninstall deletes it only when the
// person chose it, and names it with the command that deletes it otherwise.
type Datum struct {
	ID, Label, Detail, Flag string
}

// Data are the data uninstall may delete, in the order it asks.
var Data = []Datum{
	{"db", "The database volume", "the map, the journal, the enrolled devices; the tailnet node's keys with it", "--purge-db"},
	{"state", "The state directory", "the collector's snapshot, the questions of sessions, the index of conversations", "--purge-state"},
	{"env", "The .env of the clone", "the secrets of the panel: without it a volume kept does not open", "--purge-env"},
	{"files", "Files from the phone", "what a phone sent to sessions", "--purge-files"},
	{"exec", "The executor's and the stream's state", "the guards of the map, the checklists, the answers to permissions", "--purge-exec"},
}

// PurgeAll is the flag that chooses every datum of Data.
const PurgeAll = "--purge-data"

// Contours are the homes of the accounts of the working contours, in the
// panel's root. They are the person's work rather than the panel's data:
// asked about on a screen of their own, kept by Enter, and left out of
// PurgeAll, so that no command line written before them deletes them.
var Contours = Datum{"contours", "The contours of accounts", "sign-ins, transcripts, memory", "--purge-contours"}

// Removal is uninstall: the lines of the manifest, a line a thing, taken
// back part by part in the order that keeps the machine working until the
// end — the wiring of the agents first, while the executor its hooks run
// is there; the user's units; the executor's binary; the stack; the part as
// root, linger last of all that goes through systemd; the data chosen; the
// installer's cache; and its own directory last of everything.
type Removal struct {
	M       Machine
	Facts   Facts
	Place   *Place
	Entries []Entry
	// Cache is the installer's cache: Go, its modules, the builds. It goes
	// every time, since ./install.sh makes it again to build the installer.
	Cache string
	// Host is the name the person types to delete data.
	Host string

	purge      []string
	paths      hostpaths.Paths
	hostEnv    map[string]string
	imagesLeft []string
}

// NewRemoval reads the manifest into a removal. A thing written more than
// once counts once: by its first line, which says what it was before the
// installer, and for claude's settings by the last, whose sum says whether
// the file is still as the installer left it.
func NewRemoval(m Machine, f Facts, entries []Entry, cache string) *Removal {
	rm := &Removal{M: m, Facts: f, Place: &Place{Clone: f.Clone, User: f.Account.Name}, Cache: cache, paths: f.paths(m.Env)}
	at := map[string]int{}
	for _, e := range entries {
		k := e.Kind + "\x00" + e.Target
		i, seen := at[k]
		switch {
		case !seen:
			at[k] = len(rm.Entries)
			rm.Entries = append(rm.Entries, e)
		case e.Kind == string(JSON):
			rm.Entries[i] = e
		}
	}
	raw, _ := m.ReadFile(f.hostEnvPath(m.Env, f.StateDir))
	rm.hostEnv = hostcfg.Parse(raw)
	rm.Host = rm.hostEnv[hostcfg.HostEnv]
	if rm.Host == "" {
		rm.Host = shortHost(m)
	}
	return rm
}

// of are the lines of the kinds. The wiring the install put into a home
// moved into a working contour since is the contour's to take out, through
// shared/ and the account's home, and not of: a file written at its old
// place would replace a link of the account's home and set it apart from
// shared/.
func (rm *Removal) of(kinds ...Kind) []Entry {
	moved := movedHomes(rm.Entries)
	var out []Entry
	for _, e := range rm.Entries {
		if !slices.Contains(kinds, Kind(e.Kind)) {
			continue
		}
		if slices.Contains(homeWiring, Kind(e.Kind)) && slices.ContainsFunc(moved, func(d string) bool { return withinRoot(d, e.Target) }) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// homeWiring are the kinds of the wiring of a claude account or a codex home.
var homeWiring = []Kind{JSON, MCP, Codex, CodexMCP}

// unlinkMoved takes away the links at the old places of the homes moved into
// the contours that go: they would lead nowhere. A link that leads anywhere
// else is somebody's since, and stays.
func (rm *Removal) unlinkMoved(r *Run, contours string) error {
	for _, old := range movedHomes(rm.Entries) {
		if to, err := os.Readlink(old); err != nil || !withinRoot(contours, to) {
			continue
		}
		if err := os.Remove(old); err != nil {
			return err
		}
		r.Say(Pass, rm.short(old)+", the link of a home moved into the contours, removed with them")
	}
	return nil
}

// leftItsPlace tells whether a file the install made has left the place its
// line names — the TLS answers moved into the panel's root with the
// configuration, a link of the move at the place until finish — with no copy
// of the person's to give back there: uninstall has nothing to take away at
// the place but the link, which it names as one, and names no file.
func (rm *Removal) leftItsPlace(e Entry) bool {
	if orig := metaValue(e.Meta, "orig"); orig != "" && orig != "absent" {
		return false
	}
	for _, m := range rm.of(Relocated) {
		if metaValue(m.Meta, "from") == e.Target {
			return true
		}
	}
	_, err := os.Lstat(e.Target)
	return errors.Is(err, fs.ErrNotExist)
}

func (rm *Removal) state() string         { return rm.Facts.StateDir }
func (rm *Removal) short(p string) string { return rm.Facts.Short(p) }

// underState tells whether a path is the state directory or in it: the
// state goes whole, with the root part, or stays whole.
func (rm *Removal) underState(p string) bool {
	return p == rm.state() || strings.HasPrefix(p, rm.state()+"/")
}

// Purges tells whether a datum is chosen.
func (rm *Removal) Purges(id string) bool { return slices.Contains(rm.purge, id) }

// ErrNotTyped is a deletion of data the person did not confirm.
var ErrNotTyped = errors.New("the host name was not typed: the data stays")

// Choose takes the data to delete. Data goes only with the host name typed,
// or with --yes on a command line that named it: nothing else confirms a
// deletion that nothing takes back.
func (rm *Removal) Choose(ids []string, typed string, yes bool) error {
	var chosen []string
	for _, id := range ids {
		if id == "" {
			continue
		}
		if id != Contours.ID && !slices.ContainsFunc(Data, func(d Datum) bool { return d.ID == id }) {
			return fmt.Errorf("no data is called %q", id)
		}
		chosen = append(chosen, id)
	}
	if len(chosen) > 0 && !yes && typed != rm.Host {
		return ErrNotTyped
	}
	rm.purge = chosen
	return nil
}

// RemoveQuestion is whether to remove the panel at all.
func (rm *Removal) RemoveQuestion() Question {
	return Question{ID: "remove", Prompt: "Remove the panel?", Form: One,
		Options: []Option{
			{Value: no, Label: "No", Detail: "Nothing is touched."},
			{Value: yes, Label: "Yes", Detail: "Everything in the plan above, in its order."},
		},
		Flag: "--yes", Values: []string{yes, no}, Default: no}
}

// DataQuestion is which data goes too; nothing is checked for the person.
func (rm *Removal) DataQuestion() Question {
	q := Question{ID: "purge", Prompt: "Delete data as well?", Form: Many,
		Note: "Space checks, Enter takes the list as it stands: nothing checked keeps it all.", Flag: PurgeAll}
	for _, d := range Data {
		q.Options = append(q.Options, Option{Value: d.ID, Label: d.Label, Detail: d.Detail + " (" + d.Flag + ")"})
	}
	return q
}

// AsksContours tells whether the contours of accounts are a question: the
// panel's root goes, and holds them.
func (rm *Removal) AsksContours() bool { return rm.contours() != "" }

// ContoursQuestion is whether the contours of accounts go with the panel's
// root; Enter keeps them.
func (rm *Removal) ContoursQuestion() Question {
	return Question{ID: Contours.ID, Prompt: "Delete the contours of accounts: " + Contours.Detail + "?", Form: One,
		Options: []Option{
			{Value: no, Label: "Keep", Detail: rm.short(rm.contours()) + " stays where it is, and the report names it."},
			{Value: yes, Label: "Delete", Detail: "With the panel's root, once the host name is typed: nothing takes it back."},
		},
		Flag: Contours.Flag, Default: no}
}

// HostQuestion asks for the host name before data goes.
func (rm *Removal) HostQuestion() Question {
	return Question{ID: "typed", Prompt: "Type the host name (" + rm.Host + ") to delete the data", Form: Line, Required: true,
		Flag: "--yes", Check: func(v string) error {
			if v != rm.Host {
				return fmt.Errorf("type %s, or Esc to keep the data", rm.Host)
			}
			return nil
		}}
}

// Plan is the removal as the plan frame reads it.
func (rm *Removal) Plan() []PlanRow {
	row := func(text string) PlanRow { return PlanRow{Text: "  · " + text} }
	var rows []PlanRow
	add := func(head string, lines ...string) {
		if len(lines) == 0 {
			return
		}
		rows = append(rows, PlanRow{Text: head, Head: true})
		for _, l := range lines {
			rows = append(rows, row(l))
		}
	}
	var wired []string
	for _, a := range agents {
		wired = append(wired, a.removal(rm)...)
	}
	if root := rm.layout().Root; root != "" && fileThere(filepath.Join(root, contourhome.Dir)) {
		wired = append(wired, rm.short(filepath.Join(root, contourhome.Dir))+
			", if it stays: the panel taken out of what the accounts share and of every home of agy, and claude mcp remove aacpanel in every home of claude")
	}
	add("Agent settings — first, while the executor of their hooks is there", wired...)
	var units []string
	for _, e := range rm.of(UserUnit) {
		units = append(units, filepath.Base(e.Target)+": disabled and its file removed")
	}
	add("Your units", units...)
	var files []string
	for _, e := range rm.of(File) {
		if metaHas(e.Meta, "data") || rm.underState(e.Target) || rm.underRoot(e.Target) || strings.HasPrefix(e.Target, rm.Facts.InstallDir+"/") || rm.leftItsPlace(e) {
			continue
		}
		files = append(files, rm.short(e.Target))
	}
	add("Files", files...)
	var docker []string
	if len(rm.of(Compose)) > 0 {
		docker = append(docker, "docker compose down --rmi local: the containers, their network, the image built here")
	}
	for _, p := range parts {
		docker = append(docker, p.removal(rm)...)
	}
	for _, e := range rm.of(Image) {
		if metaHas(e.Meta, "pulled") {
			docker = append(docker, "the image "+e.Target+", pulled by the install")
		}
	}
	add("Docker", docker...)
	var root []string
	if len(rm.of(SysUnit)) > 0 || rm.hasSystemEnabled() {
		root = append(root, "aacpanel-agent@.service and aacpanel-agent@.socket: disabled and removed")
	}
	if rm.lingerOff() {
		root = append(root, "linger for "+rm.Place.User+", which the installer turned on — last")
	}
	add("As root — one sudo", root...)
	add("Data — stays unless chosen below", rm.kept()...)
	always := []string{"the installer's cache " + rm.short(rm.Cache) + " (Go, modules, builds)", "the executor's cache " + rm.short(rm.execCache())}
	var never []string
	if root := rm.layout().Root; root != "" {
		if why := rm.rootLeft(); why != "" {
			never = append(never, rm.short(root)+": "+why)
		} else {
			whole := " whole"
			if rm.AsksContours() {
				whole = ", all but " + contourhome.Dir + "/"
			}
			always = append(always, "the panel's configuration "+rm.short(root)+whole+": the host description, the TLS answers, lego's account and certificates")
		}
	}
	if root := rm.strayRoot(); root != "" {
		never = append(never, rm.short(root)+": "+strayWhy)
	}
	always = append(always, "its own directory "+rm.short(rm.Facts.InstallDir)+", last")
	for _, b := range rm.keptBackups() {
		always = append(always, "with it "+rm.short(b.dir)+": "+b.what+" — nothing else keeps them, copy out any still needed first")
	}
	add("Always", always...)
	for _, e := range rm.of(Pkg) {
		never = append(never, pkgName(e))
	}
	for _, a := range agents {
		never = append(never, a.left(rm)...)
	}
	for _, e := range rm.of(Group) {
		never = append(never, "the group "+e.Target)
	}
	for _, e := range rm.of(Linger) {
		if !rm.lingerOffFor(e) {
			never = append(never, "linger for "+e.Target+": it was on before the installer")
		}
	}
	never = append(never, "~/.cache/claude-tmp, trust marks in .claude.json, the tailnet node, the clone")
	add("Never touched", never...)
	return rows
}

// kept are the data of the manifest, as the plan names them.
func (rm *Removal) kept() []string {
	var out []string
	for _, e := range rm.of(Volume) {
		out = append(out, "the volume "+e.Target)
	}
	if rm.stateOwned() {
		out = append(out, rm.state())
	}
	for _, e := range rm.of(File) {
		if metaHas(e.Meta, "data") && !rm.underState(e.Target) && !rm.underRoot(e.Target) {
			out = append(out, rm.short(e.Target))
		}
	}
	if rm.AsksContours() {
		line := rm.short(rm.contours()) + ": " + strings.ToLower(Contours.Label) + " — " + Contours.Detail
		if moved := movedHomes(rm.Entries); len(moved) > 0 {
			var short []string
			for _, d := range moved {
				short = append(short, rm.short(d))
			}
			line += "; the links at " + strings.Join(short, ", ") + " lead into it, and go with it"
		}
		if leads := rm.leadInto(rm.contours()); len(leads) > 0 {
			var short []string
			for _, p := range leads {
				short = append(short, rm.short(p))
			}
			verb := " lead to"
			if len(short) == 1 {
				verb = " leads to"
			}
			line += "; deleted, it takes what " + strings.Join(short, ", ") + verb + ": a home whose sign-in is one of them is left signed out"
		}
		out = append(out, line)
	}
	return append(out, rm.short(rm.filesDir()), rm.short(rm.paths.State())+" and aacpanel-stream")
}

// leadInto are the entries of the homes the host lists, outside the
// working contours, that lead into dir: a codex home whose auth.json is a
// link to the one of a home moved into a contour shares its sign-in that way.
// A home that is itself a link into dir — the old place of a moved one — goes
// with the contours, and is not one of them.
func (rm *Removal) leadInto(dir string) []string {
	if dir == "" {
		return nil
	}
	home := rm.Facts.Account.Home
	var out []string
	for _, key := range []string{contours.HomeEnv, contours.CodexHomesEnv} {
		list := rm.hostEnv[key]
		if strings.TrimSpace(list) == "" {
			list = defaultHome(key, home)
		}
		for _, d := range strings.Split(list, ":") {
			if d = strings.TrimSpace(d); d == "" {
				continue
			}
			d = filepath.Clean(Expand(d, home))
			if st, err := os.Lstat(d); err != nil || !st.IsDir() {
				continue
			}
			entries, _ := os.ReadDir(d)
			for _, e := range entries {
				p := filepath.Join(d, e.Name())
				if e.Type()&fs.ModeSymlink == 0 {
					continue
				}
				if real, err := filepath.EvalSymlinks(p); err == nil && withinRoot(dir, real) {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// contours is the directory of the working contours in a root that goes, or
// nothing: no root, a root that stays anyway, or no contours in it.
func (rm *Removal) contours() string {
	root := rm.layout().Root
	if root == "" || rm.rootLeft() != "" {
		return ""
	}
	if dir := filepath.Join(root, contourhome.Dir); fileThere(dir) {
		return dir
	}
	return ""
}

// keptContours is the directory of the contours the root goes without.
func (rm *Removal) keptContours() string {
	if rm.Purges(Contours.ID) {
		return ""
	}
	return rm.contours()
}

func (rm *Removal) hasSystemEnabled() bool {
	for _, e := range rm.of(Enabled) {
		if strings.HasPrefix(e.Target, "system ") {
			return true
		}
	}
	return false
}

// lingerOffFor tells whether a line of linger is the installer's to turn
// off: turned on by it, and not found on.
func (rm *Removal) lingerOffFor(e Entry) bool {
	return metaHas(e.Meta, "by-installer") && !metaHas(e.Meta, Adopted)
}

func (rm *Removal) lingerOff() bool {
	return slices.ContainsFunc(rm.of(Linger), rm.lingerOffFor)
}

// stateOwned tells whether the manifest names the state directory: made by
// the root part, or found in place.
func (rm *Removal) stateOwned() bool {
	return slices.ContainsFunc(rm.of(Dir, File), func(e Entry) bool { return rm.underState(e.Target) })
}

func (rm *Removal) filesDir() string {
	if rm.M.Env("AACP_FILES") != "" {
		return rm.paths.Files()
	}
	return filepath.Dir(rm.paths.Files())
}

// execCache is the executor's cache: the directory its probe of the limits
// starts claude in.
func (rm *Removal) execCache() string {
	return rm.paths.Cache()
}

// RootArgs are the arguments of the one call of root.sh remove, and whether
// there is anything for root to do at all.
func (rm *Removal) RootArgs() ([]string, bool) {
	args := []string{"remove", "--user", rm.Place.User, "--state", rm.state()}
	any := len(rm.of(SysUnit)) > 0 || rm.hasSystemEnabled()
	if rm.lingerOff() {
		args, any = append(args, "--linger"), true
	}
	if rm.Purges("state") && rm.stateOwned() {
		args, any = append(args, "--purge-state"), true
	}
	return args, any
}

// Steps are uninstall's parts in their order, U2 to U7; the report comes
// after them, and the installer's directory last of all.
func (rm *Removal) Steps() []*Step {
	return []*Step{
		{ID: "u-agents", Title: "Agent settings", Apply: rm.unwire},
		{ID: "u-units", Title: "Your units", Apply: rm.units},
		{ID: "u-files", Title: "The executor", Apply: rm.files},
		{ID: "u-docker", Title: "The stack", Apply: rm.docker},
		{ID: "u-root", Title: "Root part", Apply: rm.root},
		{ID: "u-data", Title: "Data and the installer's cache", Apply: rm.data},
	}
}

// LastStep is U9: the panel's configuration in layout 1, whose root goes
// whole but for the contours of accounts kept, and the installer's own
// directory, the manifest with it.
func (rm *Removal) LastStep() *Step {
	return &Step{ID: "u-last", Title: "The installer's directory", Apply: func(r *Run) error {
		if root := rm.layout().Root; root != "" && fileThere(root) {
			// Read before anything goes: the marker that lets the root go
			// goes with it.
			why, kept := rm.rootLeft(), rm.keptContours()
			switch {
			case why != "":
				r.Say(Warn, rm.short(root)+" is left: "+why)
			case kept != "":
				if err := removeAllBut(root, kept); err != nil {
					return err
				}
				r.Say(Pass, rm.short(root)+": the panel's configuration removed, "+rm.short(kept)+" kept")
			default:
				if err := rm.unlinkMoved(r, filepath.Join(root, contourhome.Dir)); err != nil {
					return err
				}
				if err := removeCache(root); err != nil {
					return err
				}
				r.Say(Pass, rm.short(root)+" removed, the panel's configuration with it")
			}
			if why == "" {
				if err := rm.forgetRoot(r, root); err != nil {
					return err
				}
			}
		}
		if root := rm.strayRoot(); root != "" {
			r.Say(Warn, rm.short(root)+" is left: "+strayWhy)
		}
		for _, b := range rm.keptBackups() {
			r.Say(Warn, rm.short(b.dir)+" goes with "+rm.short(rm.Facts.InstallDir)+": "+b.what)
		}
		if err := removeCache(rm.Facts.InstallDir); err != nil {
			return err
		}
		r.Say(Pass, rm.short(rm.Facts.InstallDir)+" removed: nothing of the install is on record any more")
		return nil
	}}
}

// strayRoot is the panel's root of layout 1 on the disk of an install of
// layout 0: a rollback of the migration leaves it where something still
// lives in it — the home of an account of agy the panel kept. The removal
// has no record of what is in it, leaves it and names it.
func (rm *Removal) strayRoot() string {
	if rm.layout().Root != "" {
		return ""
	}
	if root := rm.Facts.layoutAt(1, rm.M.Env, rm.state()).Root; root != "" && fileThere(root) {
		return root
	}
	return ""
}

// strayWhy is why the removal leaves a root of layout 1 at layout 0.
const strayWhy = "the panel's root of a move rolled back, with what was left in it; this install does not use it, so not removed"

// keptBackup is a directory of what the installer keeps of the contours
// rolled back, and what it is.
type keptBackup struct{ dir, what string }

// keptBackups are the directories the installer keeps of the contours
// rolled back, those it has: the copies the guard set aside in a contour
// (contourKeepDetached), the homes the accounts deleted on the panel left
// (contourKeepHomes) and the homes of agy the rollback of the migration took
// out (agyBackStep). They lie in the installer's own directory, which the
// removal takes whole.
func (rm *Removal) keptBackups() []keptBackup {
	var out []keptBackup
	for _, b := range []keptBackup{
		{contourBackups + "-detached", "the copies the guard set aside in the contours rolled back"},
		{contourBackups + "-accounts", "the homes of the accounts a rollback took out of the contours, the sign-ins of claude and codex in them"},
	} {
		if dir := filepath.Join(rm.Facts.InstallDir, "backups", b.dir); fileThere(dir) {
			out = append(out, keptBackup{dir, b.what})
		}
	}
	return out
}

// forgetRoot takes out of the .env that outlives the removal the keys that
// name the removed root. An install over that .env keeps keys it does not
// write, and compose would mount a directory that is gone: docker makes it
// again as root, and the panel reads an empty description.
func (rm *Removal) forgetRoot(r *Run, root string) error {
	path := filepath.Join(rm.Facts.Clone, ".env")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var drop []string
	for k, v := range hostcfg.Parse(raw) {
		if withinRoot(root, v) {
			drop = append(drop, k)
		}
	}
	if len(drop) == 0 {
		return nil
	}
	slices.Sort(drop)
	template, _ := os.ReadFile(filepath.Join(rm.Facts.Clone, ".env.example"))
	if err := writeFile(path, Edit(raw, nil, drop, template), 0o600); err != nil {
		return err
	}
	r.Say(Pass, rm.short(path)+": "+strings.Join(drop, ", ")+" named "+rm.short(root)+", taken out")
	return nil
}

// rootLeft says why the panel's root stays, or nothing when it may go
// whole: only with the marker the installer wrote in it, and never when it
// is the home or above it — AACP_ROOT pointed at the home would otherwise
// take the home along.
func (rm *Removal) rootLeft() string {
	if why := rm.Facts.rootUnfit(rm.M); why != "" {
		return why + ", so not removed"
	}
	if !rm.layout().marked(rm.M) {
		return "no layout marker in it, so not removed"
	}
	return ""
}

// U2: the wiring of every agent, first, while the executor the hooks run
// is there, and then the panel's out of the working contours it leaves.
func (rm *Removal) unwire(r *Run) error {
	for _, a := range agents {
		if err := a.unwire(rm, r); err != nil {
			return err
		}
	}
	return rm.unwireContours(r)
}

// contoursLeft is the directory of the working contours the removal leaves
// on the machine: kept when the root goes, or in a root that stays anyway.
func (rm *Removal) contoursLeft() string {
	root := rm.layout().Root
	if root == "" {
		return ""
	}
	dir := filepath.Join(root, contourhome.Dir)
	if !fileThere(dir) || (rm.rootLeft() == "" && rm.Purges(Contours.ID)) {
		return ""
	}
	return dir
}

// unwireContours takes the panel out of the working contours the removal
// leaves: out of what the accounts of each agent share and every home of
// agy, and the panel's server out of every home of claude, by claude mcp
// remove of claude's own program on the home, never a claude of PATH.
// Every session of a contour left
// would otherwise run the hooks of an executor that is gone. A file that
// does not parse keeps the panel and is named.
func (rm *Removal) unwireContours(r *Run) error {
	dir := rm.contoursLeft()
	if dir == "" {
		return nil
	}
	claude := NativeClaude(rm.Facts.Account.Home)
	for _, a := range contourAgents(filepath.Dir(dir), rm.Entries) {
		// codex keyed the trust of the hooks of a home moved here by its old
		// place as well, which a start by hand still reads them at.
		changed, err := unwireShared(a.Agent, a.readers())
		switch {
		case err != nil:
			r.Say(Warn, err.Error())
		case changed:
			r.Say(Pass, rm.short(wiredAt(a.Agent))+": the panel taken out, the rest as you left it")
		}
		if a.Name != "claude" {
			continue
		}
		for _, home := range a.Homes {
			raw, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
			if there, _ := HasServer(raw, Wiring{}); !there {
				continue
			}
			if !nativeThere(rm.M, claude) {
				r.Say(Warn, "the panel's server stays in "+rm.short(filepath.Join(home, ".claude.json"))+": "+noNative(rm.short(claude)))
				continue
			}
			_, err := r.Exec(Cmd{Argv: MCPRemove(claude), Env: []string{"CLAUDE_CONFIG_DIR=" + home}, Limit: time.Minute})
			if err != nil && !gone(err, MCPGone) {
				return fail("claude mcp remove aacpanel failed in "+rm.short(home), err)
			}
			r.Say(Pass, "no aacpanel server in "+rm.short(home))
		}
	}
	return nil
}

// U3: the user's units, disabled and their files and links removed as
// files, so they go even with the user's manager away.
func (rm *Removal) units(r *Run) error {
	if exec := rm.paths.Executor(); fileThere(exec) {
		out, _ := r.Exec(Cmd{Argv: []string{exec, "-sessions"}, Limit: 30 * time.Second})
		if live := strings.TrimSpace(out); live != "" {
			r.Say(Warn, "sessions on the stream end with the executor: "+strings.Join(strings.Fields(live), " "))
		}
	}
	return takeUnits(r, rm.of(Enabled), rm.of(UserUnit))
}

// takeUnits takes units of the user back by their lines: each one enabled
// is disabled, and each file is disabled and removed with its links, as
// files, so they go even with the user's manager away. The manager is
// reloaded once, after the last.
func takeUnits(r *Run, enabled, files []Entry) error {
	for _, e := range enabled {
		scope, unit, _ := strings.Cut(e.Target, " ")
		if scope != "user" {
			continue
		}
		if err := userctl(r, "disable", "--now", unit); err != nil {
			r.Say(Warn, "systemctl --user disable "+unit+" failed: its files go all the same")
		}
	}
	for _, e := range files {
		unit := filepath.Base(e.Target)
		if err := userctl(r, "disable", "--now", unit); err != nil {
			r.Say(Warn, "systemctl --user disable "+unit+" failed: its files go all the same")
		}
		links, _ := filepath.Glob(filepath.Join(filepath.Dir(e.Target), "*.wants", unit))
		for _, l := range links {
			if st, err := os.Lstat(l); err == nil && st.Mode()&fs.ModeSymlink != 0 {
				if err := os.Remove(l); err != nil {
					return err
				}
			}
		}
		if err := undoFile(r, e); err != nil {
			return err
		}
		r.Say(Pass, unit+" disabled, its file removed")
	}
	if len(files) > 0 {
		_ = userctl(r, "daemon-reload")
	}
	return nil
}

func fileThere(p string) bool { _, err := os.Stat(p); return err == nil }

// U4: the executor's binary and the directories the installer made for it
// and for the units, each only if nothing else lives in it now.
func (rm *Removal) files(r *Run) error {
	// A move of the configuration not finished leaves links at the old
	// places; the pieces themselves go with the panel's root.
	for _, e := range rm.of(Relocated) {
		if old := metaValue(e.Meta, "from"); linked(old, e.Target) {
			if err := os.Remove(old); err != nil {
				return err
			}
			r.Say(Pass, rm.short(old)+", the link of a move")
		}
	}
	for _, e := range rm.of(File) {
		if metaHas(e.Meta, "data") || rm.underState(e.Target) || rm.underRoot(e.Target) || rm.leftItsPlace(e) {
			continue
		}
		if err := undoFile(r, e); err != nil {
			return err
		}
		r.Say(Pass, rm.short(e.Target))
	}
	dirs := rm.of(Dir)
	for i := len(dirs) - 1; i >= 0; i-- {
		e := dirs[i]
		if e.Target == rm.Facts.InstallDir || metaHas(e.Meta, "cache") || rm.underState(e.Target) || rm.underRoot(e.Target) {
			continue
		}
		if err := undoDir(r, e); err != nil {
			return err
		}
	}
	return nil
}

// U5: the stack, what the parts of the kit keep beside it, and the images
// the install brought.
func (rm *Removal) docker(r *Run) error {
	for _, e := range rm.of(Compose) {
		if err := undoCompose(r, e); err != nil {
			return fail("docker compose down failed", err)
		}
		r.Say(Pass, "compose project "+e.Target+" down, its local image removed")
	}
	for _, p := range parts {
		if err := p.remove(rm, r); err != nil {
			return err
		}
	}
	for _, e := range rm.of(Image) {
		if err := undoImage(r, e); err != nil {
			return fail("the image "+e.Target+" was not removed", err)
		}
	}
	rm.oldImages(r)
	return nil
}

// U6: the part as root in one call: the collector's unit, linger — last of
// what goes through systemd, and only when the installer turned it on — and
// the state directory when it was chosen.
func (rm *Removal) root(r *Run) error {
	args, any := rm.RootArgs()
	if !any {
		r.Say(Note, "nothing of root's to take back")
		return nil
	}
	if rm.rootGone(args) {
		r.Say(Pass, "taken back already: the collector's unit, and linger and the state directory where asked, are gone")
		return nil
	}
	says := "Disables the collector and removes its unit"
	if slices.Contains(args, "--linger") {
		says += ", turns linger off"
	}
	if slices.Contains(args, "--purge-state") {
		says += ", deletes " + rm.state()
	}
	return r.AsRoot("Root command", says+". Nothing else runs as root.", args...)
}

// rootGone tells whether what the call as root would take back is gone
// already — an administrator ran the command a stop without a terminal
// named — so that the uninstall run again goes on instead of asking for
// root once more.
func (rm *Removal) rootGone(args []string) bool {
	paths := []string{collectorUnitPath, "/etc/systemd/system/multi-user.target.wants/aacpanel-agent@" + rm.Place.User + ".service",
		collectorSocketPath, "/etc/systemd/system/sockets.target.wants/aacpanel-agent@" + rm.Place.User + ".socket"}
	if slices.Contains(args, "--linger") {
		paths = append(paths, lingerPath(rm.Place.User))
	}
	if slices.Contains(args, "--purge-state") {
		paths = append(paths, rm.state())
	}
	for _, p := range paths {
		if _, err := rm.M.Stat(p); err == nil {
			return false
		}
	}
	return true
}

// U7: the data chosen, and the installer's cache every time.
func (rm *Removal) data(r *Run) error {
	if rm.Purges("db") {
		for _, e := range rm.of(Volume) {
			_, err := r.Exec(Cmd{Argv: []string{"docker", "volume", "rm", e.Target}, Limit: time.Minute})
			if err != nil && !gone(err, "no such volume") {
				return fail("the volume "+e.Target+" was not deleted", err)
			}
			r.Say(Pass, "the volume "+e.Target+" deleted")
		}
	}
	if rm.Purges("env") {
		for _, e := range rm.of(File) {
			if !metaHas(e.Meta, "data") || rm.underState(e.Target) || rm.underRoot(e.Target) {
				continue
			}
			if err := purgeFile(e); err != nil {
				return err
			}
			r.Say(Pass, rm.short(e.Target)+" deleted")
		}
	}
	if rm.Purges("files") {
		if err := os.RemoveAll(rm.filesDir()); err != nil {
			return err
		}
		r.Say(Pass, rm.short(rm.filesDir())+" deleted")
	}
	if rm.Purges("exec") {
		paths := rm.paths
		for _, p := range []string{paths.State(), paths.Stream()} {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
			r.Say(Pass, rm.short(p)+" deleted")
		}
	}
	if err := removeCache(rm.Cache); err != nil {
		return err
	}
	r.Say(Pass, "the installer's cache "+rm.short(rm.Cache)+" removed")
	if fileThere(rm.execCache()) {
		if err := os.RemoveAll(rm.execCache()); err != nil {
			return err
		}
		r.Say(Pass, "the executor's cache "+rm.short(rm.execCache())+" removed")
	}
	return nil
}

// purgeFile deletes a file of data: back to the file that was there before
// the installer, or gone when there was none.
func purgeFile(e Entry) error {
	if orig := metaValue(e.Meta, "orig"); orig != "" {
		raw, err := os.ReadFile(orig)
		if err == nil {
			return writeFile(e.Target, raw, 0o600)
		}
	}
	return removeIfThere(e.Target)
}

// removeCache takes the installer's cache away whole. Go keeps its modules
// read-only, so the tree is made writable first.
func removeCache(dir string) error {
	if dir == "" {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// removeAllBut takes a directory away but for the one entry kept in it.
func removeAllBut(dir, keep string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if p := filepath.Join(dir, e.Name()); p != keep {
			if err := removeCache(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// Left is U8: what uninstall leaves on the machine, with the command that
// deletes each, and what it never touches.
func (rm *Removal) Left() []string {
	out := slices.Clone(rm.imagesLeft)
	if !rm.Purges("db") {
		for _, e := range rm.of(Volume) {
			out = append(out, "the volume "+e.Target+": docker volume rm "+e.Target)
		}
	}
	if !rm.Purges("state") && rm.stateOwned() {
		out = append(out, rm.state()+": sudo rm -r "+rm.state())
	}
	if !rm.Purges("env") {
		for _, e := range rm.of(File) {
			if metaHas(e.Meta, "data") && !rm.underState(e.Target) && !rm.underRoot(e.Target) && fileThere(e.Target) {
				out = append(out, rm.short(e.Target)+": rm "+rm.short(e.Target))
			}
		}
	}
	if !rm.Purges("files") && fileThere(rm.filesDir()) {
		out = append(out, rm.short(rm.filesDir())+": rm -r "+rm.short(rm.filesDir()))
	}
	for _, p := range parts {
		out = append(out, p.left(rm)...)
	}
	for _, e := range rm.of(Pkg) {
		out = append(out, pkgName(e)+": "+pkgRemove(e))
	}
	for _, a := range agents {
		out = append(out, a.left(rm)...)
	}
	for _, e := range rm.of(Group) {
		group, user, _ := strings.Cut(e.Target, " ")
		out = append(out, user+" in the group "+group+": sudo gpasswd -d "+user+" "+group)
	}
	for _, e := range rm.of(Linger) {
		if !rm.lingerOffFor(e) {
			out = append(out, "linger for "+e.Target+", on before the installer: sudo loginctl disable-linger "+e.Target)
		}
	}
	for _, p := range parts {
		out = append(out, p.beyond(rm)...)
	}
	// The build of the image fills docker's build cache, a gigabyte or so,
	// and docker keeps no mark of which build a piece of it came from.
	if slices.ContainsFunc(rm.of(Image), func(e Entry) bool { return metaHas(e.Meta, "local") }) {
		out = append(out, "docker's build cache, which the build of the image filled: docker builder prune — the cache of every build of this machine")
	}
	if root := rm.layout().Root; root != "" && fileThere(root) {
		if why := rm.rootLeft(); why != "" {
			out = append(out, rm.short(root)+": "+why)
		} else if kept := rm.keptContours(); kept != "" {
			out = append(out, rm.short(kept)+", "+strings.ToLower(Contours.Label)+" ("+Contours.Detail+"), all that is left of "+rm.short(root)+": rm -r "+rm.short(root))
		}
	}
	return append(out, "never touched: ~/.cache/claude-tmp, trust marks in .claude.json, the clone "+rm.short(rm.Place.Clone))
}

// Traces are what the machine holds of the panel without a manifest: the
// refusal of uninstall names them, since nothing on record says which are
// the installer's to take.
func Traces(in Inspection) []string {
	var out []string
	for _, t := range in.Traces {
		out = append(out, in.Short(t))
	}
	if len(out) == 0 {
		out = []string{"no trace of the panel either"}
	}
	return out
}

// NoManifest is the refusal of uninstall on a machine the installer has no
// record of.
func NoManifest(f Facts) error {
	return fmt.Errorf("stop: %s is not here, and it is the one account of what the installer put on this machine: "+
		"uninstall takes back nothing else. What the machine holds of the panel is listed below; INSTALL.md, "+
		"\"Removing the panel\", takes an install by hand away, or ./install.sh --adopt takes it over first",
		f.Short(filepath.Join(f.InstallDir, ManifestName)))
}

// MoveUnfinished is the refusal of uninstall in the middle of a move of the
// configuration into the panel's root that stopped before its marker, with
// the pieces moved: the removal knows the root by the marker, and would take
// the links at the old places and leave what moved behind them, the host
// description among it, without a word. The move ends one way or the other
// first.
func (rm *Removal) MoveUnfinished() ([]string, error) {
	if rm.layout().Root != "" {
		return nil, nil
	}
	var moved []string
	for _, e := range rm.of(Relocated) {
		if strings.HasPrefix(e.Step, migrateStep) {
			moved = append(moved, rm.short(e.Target)+", moved from "+rm.short(metaValue(e.Meta, "from")))
		}
	}
	if len(moved) == 0 {
		return nil, nil
	}
	return moved, errors.New("stop: the move of the configuration into the panel's root stopped before its end, and " +
		"uninstall would leave what moved there: ./install.sh migrate apply finishes the move, ./install.sh migrate " +
		"rollback takes it back; uninstall after either")
}

// CacheDir is the installer's cache, as install.sh names it.
func CacheDir(env func(string) string) string {
	return hostpaths.New(env).InstallCache()
}

// UserBus gives a run the user's manager, as S5 does: an uninstall over ssh
// without a login of its own reaches it by its address.
func UserBus(r *Run, uid int) {
	if os.Getenv("XDG_RUNTIME_DIR") != "" {
		return
	}
	rt := "/run/user/" + strconv.Itoa(uid)
	if r.Env == nil {
		r.Env = map[string]string{}
	}
	r.Env["XDG_RUNTIME_DIR"] = rt
	r.Env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + rt + "/bus"
}

// underRoot tells whether a path goes with the panel's root, taken whole
// last; a root that stays is walked like any other place.
func (rm *Removal) underRoot(path string) bool {
	root := rm.layout().Root
	return root != "" && withinRoot(root, path) && rm.rootLeft() == ""
}

func (rm *Removal) layout() panelLayout { return rm.Facts.layout(rm.M.Env, rm.state()) }
