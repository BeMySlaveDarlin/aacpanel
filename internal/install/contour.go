package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/codex"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostproc"
)

// The move of a home of a contour into the panel's root: a claude
// configuration directory or a codex home the host lists becomes shared/ of
// its agent in contours/<contour>/, and the home of the contour's first
// account is made over it. The directory goes by rename on its own file
// system, never by a copy — a copy of a home would leave its sessions writing
// the old one — and its old place stays a link to the home of the account, so
// a start by hand, a wrapper and the links of other homes into it go on
// working. The host description lists the home no more, the panel is wired
// into shared/, and the map gets the account, bound at the contour. Every
// change is recorded before it is made, as migrate records its own, and a
// rollback walks the record back while the contour has no other account.

// ContourActions are the actions of ./install.sh contour, in the order a
// person takes them.
var ContourActions = []string{"plan", "apply", "verify", "rollback"}

// contourStep heads the steps of the move of one home; the old place follows
// it, so the record of each home is its own.
const contourStep = "contour"

// contourBackups keeps the copies of the host description a move rewrote.
const contourBackups = "contour"

// procRoot is where the processes of the machine are read; a test lays out
// processes of its own there.
var procRoot = "/proc"

// contourMove is the move of one home: where it is, the agent it is the home
// of, and, once they are known, the contour and the account it moves into.
type contourMove struct {
	Old   string
	Agent string
	// Contour and Account name the place; Named says where the contour's
	// name comes from. Of is the agent's directory in the contour.
	Contour, Account, Named string
	Of                      contourhome.Agent
	// Registry is the wrapper's registry, when it lists Old.
	Registry string
	// Moved is a move the manifest holds.
	Moved bool
}

func (c *contourMove) home() string { return c.Of.Account(c.Account) }

func (c *contourMove) id() string { return contourStep + " " + c.Old }

// meta is the line of the move: the names, escaped, since a line splits its
// meta by spaces and a name may hold one.
func (c *contourMove) meta() string {
	return "agent=" + c.Agent + " contour=" + url.PathEscape(c.Contour) + " account=" + url.PathEscape(c.Account)
}

// place makes the agent's directory of the contour known.
func (c *contourMove) place(root, contour string) error {
	a, err := contourhome.Of(root, contour, c.Agent)
	if err != nil {
		return err
	}
	c.Contour, c.Of = contour, a
	return nil
}

// ContourSteps are the steps of an action of ./install.sh contour for the
// home at dir.
func (in *Install) ContourSteps(action, dir string) ([]*Step, error) {
	if !slices.Contains(ContourActions, action) {
		return nil, fmt.Errorf("contour takes %s, not %q", strings.Join(ContourActions, ", "), action)
	}
	c, err := in.contourMove(dir)
	if err != nil {
		return nil, err
	}
	switch action {
	case "plan":
		return []*Step{in.contourPlanStep(c)}, nil
	case "apply":
		return in.contourApplySteps(c), nil
	}
	if !c.Moved {
		return nil, fmt.Errorf("%s was not moved: ./install.sh contour apply %s moves it first", in.short(c.Old), in.short(c.Old))
	}
	if action == "verify" {
		return []*Step{in.contourMapStep(c), in.contourVerifyStep(c)}, nil
	}
	return in.contourRollbackSteps(c), nil
}

// contourMove reads the move of the home at dir: from its record once it
// moved, else from what the host lists. Only the home of a working contour
// moves, and only into a root of the panel's own.
func (in *Install) contourMove(dir string) (*contourMove, error) {
	home := in.home()
	old := filepath.Clean(Expand(strings.TrimSpace(dir), home))
	if !filepath.IsAbs(old) {
		return nil, fmt.Errorf("%q is no absolute path: name the home of the contour as ~/… or /…", dir)
	}
	if old == contours.DefaultConfig(home) || old == filepath.Join(home, ".codex") || old == agyPersonal(home) {
		return nil, fmt.Errorf("%s is the personal contour: claude, codex and agy read it when nothing names another, "+
			"so it stays where it is", in.short(old))
	}
	if l := in.layout(); l.Root == "" || !l.marked(in.M) {
		return nil, errors.New("the panel's configuration is not in a root of its own: working contours live in the root, " +
			"and ./install.sh migrate apply moves the configuration there first")
	}
	c := &contourMove{Old: old}
	c.Agent, c.Registry = in.contourListed(old)
	if e, ok := in.contourLine(old); ok {
		contour, _ := url.PathUnescape(metaValue(e.Meta, "contour"))
		account, _ := url.PathUnescape(metaValue(e.Meta, "account"))
		c.Agent, c.Account, c.Named, c.Moved = metaValue(e.Meta, "agent"), account, "the record of the move", true
		if err := c.place(in.layout().Root, contour); err != nil {
			return nil, err
		}
		return c, nil
	}
	if c.Agent == "" {
		return nil, fmt.Errorf("the host lists no home at %s: neither %s nor %s of %s names it, nor the wrapper's registry",
			in.short(old), contours.HomeEnv, contours.CodexHomesEnv, in.short(in.hostEnvPath()))
	}
	return c, nil
}

// contourLine is the line of the move of the home at old, if it moved.
func (in *Install) contourLine(old string) (Entry, bool) {
	for _, e := range in.manifest() {
		if e.Kind == string(ContourMoved) && e.Target == old {
			return e, true
		}
	}
	return Entry{}, false
}

// contourLines are the lines the steps of the move of the home recorded.
func (in *Install) contourLines(c *contourMove, kind Kind) []Entry {
	var out []Entry
	for _, e := range in.manifest() {
		if e.Step == c.id() && e.Kind == string(kind) {
			out = append(out, e)
		}
	}
	return out
}

// contourListed is the agent of the home the host lists at dir, and the
// wrapper's registry when it lists the home: it knows claude's homes alone.
func (in *Install) contourListed(dir string) (agent, registry string) {
	raw, _ := in.M.ReadFile(in.hostEnvPath())
	host := hostcfg.Parse(raw)
	home := in.home()
	if slices.Contains(homeList(host[contours.HomeEnv], home), dir) {
		agent = "claude"
	}
	reg, listed := in.registered(host)
	for _, c := range listed {
		if filepath.Clean(c.Config) == dir {
			agent, registry = "claude", reg
		}
	}
	if agent == "" && slices.Contains(homeList(host[contours.CodexHomesEnv], home), dir) {
		agent = "codex"
	}
	return agent, registry
}

// registered is the wrapper's registry host.env names, and the contours it
// lists; nothing without one.
func (in *Install) registered(host map[string]string) (string, []contours.Contour) {
	reg := host[contours.RegistryEnv]
	if reg == "" {
		return "", nil
	}
	reg = Expand(reg, in.home())
	raw, err := in.M.ReadFile(reg)
	if err != nil {
		return reg, nil
	}
	return reg, contours.ParseRegistry(raw, in.home())
}

// codexPair is the map's contour a codex home of the name pairs with, the way
// the host pairs them: the contour whose claude home the registry names so —
// its directory's name where the registry does not list it — else the one
// whose claude home the installer would name so. A contour renamed on the map
// keeps its codex home this way, as it keeps its claude home by the directory.
func (in *Install) codexPair(v mapView, name string) *mapContour {
	raw, _ := in.M.ReadFile(in.hostEnvPath())
	_, listed := in.registered(hostcfg.Parse(raw))
	home := in.home()
	account := func(dir string) string {
		for _, c := range listed {
			if filepath.Clean(c.Config) == filepath.Clean(dir) {
				return c.Profile
			}
		}
		return strings.TrimLeft(filepath.Base(dir), ".")
	}
	suggested := func(dir string) string { return contours.SuggestedName(dir, home) }
	for _, nameOf := range []func(string) string{account, suggested} {
		for i, p := range v.Profiles {
			if p.ConfigDir != "" && nameOf(Expand(p.ConfigDir, home)) == name {
				return &v.Profiles[i]
			}
		}
	}
	return nil
}

// homeList is a list of homes of host.env, each as a path.
func homeList(list, home string) []string {
	var out []string
	for _, d := range strings.Split(list, ":") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, filepath.Clean(Expand(d, home)))
		}
	}
	return out
}

// contourName names the contour the home moves into: the map's contour of
// it when the panel answers — claude's by its directory, codex's by the name
// the installer puts a codex home on the map under, else by the claude home it
// pairs with — else that name, the one the installer gives the home. A move
// that is on record keeps its own.
func (in *Install) contourName(r *Run, c *contourMove) error {
	if c.Contour != "" {
		return nil
	}
	name := contourName(c.Old, in.home())
	if c.Agent == "codex" {
		name = contours.NameOfCodexHome(c.Old)
	}
	named := "the installer's name for " + in.short(c.Old) + ": the panel does not answer"
	if v, err := in.readMap(r); err == nil {
		named = "the installer's name for " + in.short(c.Old) + ": the map has no contour of it"
		switch p := v.contourOf(c.Old, ""); {
		case c.Agent == "claude" && p != nil:
			name, named = p.Name, "the map"
		case c.Agent == "codex" && v.named(name) != nil:
			named = "the map"
		case c.Agent == "codex":
			if p := in.codexPair(v, name); p != nil {
				name, named = p.Name, "the map"
			}
		}
	}
	if err := contourhome.Name(name); err != nil {
		return &Failed{Diagnosis: "the contour of " + in.short(c.Old) + " is no name of a directory: " + err.Error(),
			Fix: []string{"Rename the contour on the Profiles screen, then run it again."}}
	}
	c.Named = named
	return c.place(in.layout().Root, name)
}

// accountQuestion asks the name of the first account of the contour: the
// account the sign-in of the home becomes.
func (in *Install) accountQuestion(c *contourMove) Question {
	return Question{ID: "account", Tab: "Account", Prompt: "Name of the first " + c.Agent + " account of contour " + c.Contour + "?",
		Note:    "The sign-in of " + in.short(c.Old) + " becomes this account; more accounts are added on the panel's screens.",
		Form:    One,
		Options: []Option{{Value: c.Contour, Source: "the contour's name"}},
		Own:     typeOwn, Flag: "--account", Check: contourhome.Name, Default: c.Contour}
}

// contourBlocked says why the home cannot move now, a reason a line; nothing
// when it can. daemons counts a codex daemon on the home among what works on
// it: the plan leaves it out, since apply stops it first.
func (in *Install) contourBlocked(c *contourMove, daemons bool) []string {
	st, err := os.Lstat(c.Old)
	switch {
	case err != nil:
		return []string{in.short(c.Old) + " is not there"}
	case st.Mode()&fs.ModeSymlink != 0:
		return []string{in.short(c.Old) + " is a link: name the directory it leads to"}
	case !st.IsDir():
		return []string{in.short(c.Old) + " is not a directory"}
	}
	var out []string
	if there(c.Of.Shared()) || there(filepath.Join(c.Of.Dir, "accounts")) {
		out = append(out, "contour "+c.Contour+" has homes of "+c.Agent+" already, in "+in.short(c.Of.Dir)+
			": the home moves into an empty place, not over another")
	}
	if !sameDevice(c.Old, c.Of.Dir) {
		out = append(out, in.short(c.Old)+" and "+in.short(in.layout().Root)+" are on different file systems: "+
			"the home moves by rename, never by a copy")
	}
	links := escapingLinks(c.Old)
	for i, l := range links {
		if i == 3 {
			out = append(out, fmt.Sprintf("and %d more such links", len(links)-i))
			break
		}
		out = append(out, "the relative link "+in.short(l)+" leads out of the home and breaks once the home moves: make it absolute")
	}
	for _, p := range livesOn([]string{c.Old}, daemons) {
		out = append(out, "at work on it: "+p)
	}
	return out
}

// blockedFix is what a refused action of contour asks of the person: the
// sessions closed, and the action run again. The daemon of a codex home is
// the action's own to stop, once it holds no thread.
func (in *Install) blockedFix(c *contourMove, action string) []string {
	return []string{"Close the sessions on the home, then ./install.sh contour " + action + " " + in.short(c.Old) + " again."}
}

// stopCodexDaemon stops the daemon of a codex home before a move touches the
// home, with the codex program the install runs: the daemon lives in a unit
// of its own, so neither a stop of the executor nor the end of the session
// that started it ends it. The updater codex sets beside the daemon outlives
// the daemon's stop and goes with it, or alone when only it is left. A
// daemon that holds threads stays, and the action stops: the threads of live
// sessions are to be closed, and those closed a moment ago to be waited out.
func (in *Install) stopCodexDaemon(r *Run, c *contourMove, action, home string) error {
	if codex.Stopped(home) {
		return nil
	}
	again := "./install.sh contour " + action + " " + in.short(c.Old) + " again."
	running := codex.Running(home)
	program := in.S.codexCommand().Value
	if program == "" && running {
		return &Failed{Diagnosis: "a codex daemon runs on " + in.short(home) + ", and no codex program is found to stop it with",
			Fix: []string{"Stop it: CODEX_HOME=" + shellQuote(home) + " codex app-server daemon stop. Then " + again}}
	}
	ctx, cancel := context.WithTimeout(r.context(), 2*time.Minute)
	defer cancel()
	err := codex.StopDaemon(ctx, program, home)
	var busy *codex.BusyError
	var left *codex.LeftError
	switch {
	case errors.As(err, &busy):
		var why, fix []string
		if len(busy.Threads) > 0 {
			why = append(why, "holds the threads of the live sessions "+strings.Join(busy.Threads, ", "))
			fix = append(fix, "Close the sessions "+strings.Join(busy.Threads, ", ")+", then "+again)
		}
		if len(busy.Closed) > 0 {
			them := "them"
			if len(busy.Closed) == 1 {
				them = "it"
			}
			why = append(why, "still holds "+strings.Join(busy.Closed, ", ")+", closed a moment ago, and lets go of "+them+" within a few minutes")
			if len(busy.Threads) == 0 {
				fix = append(fix, "Wait a few minutes, then "+again)
			}
		}
		return &Failed{Diagnosis: in.short(c.Old) + " does not move now: the codex daemon of " + in.short(home) + " " +
			strings.Join(why, "; it "), Fix: fix}
	case errors.As(err, &left):
		var pids []string
		for _, pid := range slices.Concat(left.Daemons, left.Updaters) {
			pids = append(pids, strconv.Itoa(pid))
		}
		return &Failed{Diagnosis: in.short(c.Old) + " does not move now: " + left.Error(),
			Fix: []string{"Stop them: kill " + strings.Join(pids, " ") + ". Then " + again}}
	case err != nil:
		return &Failed{Diagnosis: "the codex daemon of " + in.short(home) + " did not stop: " + err.Error(),
			Fix: []string{"Stop it: CODEX_HOME=" + shellQuote(home) + " codex app-server daemon stop. Then " + again}}
	}
	if !running {
		r.Say(Pass, "the updater left of the codex daemon of "+in.short(home)+" stopped")
		r.Change("the updater of the codex daemon of " + home + " stopped")
		return nil
	}
	r.Say(Pass, "the codex daemon of "+in.short(home)+" stopped")
	r.Change("the codex daemon of " + home + " stopped")
	return nil
}

func (in *Install) contourPlanStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "The move of " + in.short(c.Old), Verify: func(r *Run) error {
		if c.Moved {
			r.Say(Pass, in.short(c.Old)+" moved into contour "+c.Contour+" already, as account "+c.Account+
				": ./install.sh contour verify checks it, contour rollback moves it back")
			return nil
		}
		if err := in.contourName(r, c); err != nil {
			return err
		}
		account, name := "asked at apply, "+c.Contour+" unless named otherwise", c.Contour
		if v, ok := r.Answers["--account"]; ok {
			account, name = v, v
		} else if r.Yes {
			account = c.Contour + " (--yes)"
		}
		r.Say(Note, c.Agent+" of contour "+c.Contour+" ("+c.Named+")")
		r.Say(Note, in.short(c.Old)+" → "+in.short(c.Of.Shared())+", renamed on its file system")
		var mine []string
		entries, _ := os.ReadDir(c.Old)
		for _, e := range entries {
			if c.Of.Owns(e.Name()) {
				mine = append(mine, e.Name())
			}
		}
		own := "nothing of its own yet"
		if len(mine) > 0 {
			own = strings.Join(mine, ", ")
		}
		r.Say(Note, "the first account: "+account+"; its own — "+own+" — goes to "+in.short(c.Of.Account(name))+
			", and every other entry is a link to shared/ there")
		r.Say(Note, in.short(c.Old)+" stays as a link to the home of the account: starts by hand, wrappers and links into it go on working")
		in.sayStatePlan(r, c)
		in.sayHostPlan(r, c)
		if codex := in.pairedCodex(c); codex != "" {
			r.Say(Note, "the codex home of contour "+c.Contour+", "+in.short(codex)+", stays the host's: ./install.sh contour apply "+
				in.short(codex)+" moves it next, or the contour's codex sessions part between it and the accounts")
		}
		r.Say(Note, "the panel wired into "+in.short(c.Of.Shared())+wiredHomes(c))
		r.Say(Note, "restarted: "+execService+" and "+in.agent()+" (sudo), which read the host description")
		r.Say(Note, "the map: the account of "+c.Agent+" in contour "+c.Contour+", bound at the contour, once the panel answers")
		if in.contourOnToken(c) {
			r.Say(Warn, tokenStep(c.Contour, name))
		}
		if c.Agent == "codex" && codex.Running(c.Old) {
			r.Say(Note, "the codex daemon of "+in.short(c.Old)+" runs: apply stops it first, and one that holds threads stops the move")
		}
		for _, why := range in.contourBlocked(c, c.Agent != "codex") {
			r.Say(Warn, "apply stops while "+why)
		}
		return nil
	}}
}

func wiredHomes(c *contourMove) string {
	if c.Agent == "claude" {
		return ", its server in .claude.json of the home"
	}
	return ""
}

// defaultHome is the home the host reads for a list of host.env that is
// empty: the personal contour's, the account the person signed in as.
func defaultHome(key, home string) string {
	if key == contours.CodexHomesEnv {
		return filepath.Join(home, ".codex")
	}
	return contours.DefaultConfig(home)
}

// pairedCodex is the codex home host.env lists that pairs with the claude home
// of the move, by the names the host pairs them by — the account's, as the
// registry or the directory names it, and the one the installer gives the
// contour on the map — or the contour's own name on the map; none for a codex
// home, or on a host that does not serve codex.
func (in *Install) pairedCodex(c *contourMove) string {
	if c.Agent != "claude" {
		return ""
	}
	raw, _ := in.M.ReadFile(in.hostEnvPath())
	host := hostcfg.Parse(raw)
	if agents := strings.TrimSpace(host[contours.AgentsEnv]); agents != "" && !slices.Contains(split(strings.ReplaceAll(agents, " ", "")), "codex") {
		return ""
	}
	home := in.home()
	names := []string{strings.TrimLeft(filepath.Base(c.Old), "."), contours.SuggestedName(c.Old, home), c.Contour}
	if c.Registry != "" {
		if reg, err := in.M.ReadFile(c.Registry); err == nil {
			for _, r := range contours.ParseRegistry(reg, home) {
				if filepath.Clean(r.Config) == c.Old {
					names = append(names, r.Profile)
				}
			}
		}
	}
	for _, dir := range homeList(host[contours.CodexHomesEnv], home) {
		if slices.Contains(names, contours.NameOfCodexHome(dir)) {
			return dir
		}
	}
	return ""
}

// sayHostPlan says what the move does to what lists the home.
func (in *Install) sayHostPlan(r *Run, c *contourMove) {
	raw, _ := in.M.ReadFile(in.hostEnvPath())
	if out, keys := unlist(raw, c.Old, in.home()); len(keys) > 0 {
		for _, k := range keys {
			line := "host.env " + k + ": " + in.short(c.Old) + " taken out, a copy of the file kept for a rollback"
			if strings.TrimSpace(hostcfg.Parse(out)[k]) == "" {
				line += "; the list is empty then, and the host reads " + in.short(defaultHome(k, in.home())) +
					", the personal contour's own, as with no list at all"
			}
			r.Say(Note, line)
		}
	} else {
		r.Say(Note, "host.env lists "+in.short(c.Old)+" nowhere: nothing to take out there")
	}
	if c.Registry != "" {
		r.Say(Warn, "the wrapper's registry "+in.short(c.Registry)+" names "+in.short(c.Old)+
			": its owner points it at the home of the account, or the panel finds the home twice. The installer leaves the registry as it is")
	}
}

func (in *Install) contourApplySteps(c *contourMove) []*Step {
	return []*Step{in.contourMoveStep(c), in.contourStateStep(c), in.contourWireStep(c), in.contourHostStep(c), in.contourRestartStep(c),
		in.contourMapStep(c), {ID: c.id(), Title: "Left to do", Verify: func(r *Run) error {
			if c.Registry != "" {
				r.Say(Warn, "the wrapper's registry "+in.short(c.Registry)+" still names "+in.short(c.Old)+
					": its owner points it at "+in.short(c.home()))
				r.Remind("The wrapper's registry " + in.short(c.Registry) + " names " + in.short(c.Old) + ": point it at " + in.short(c.home()) + ".")
			}
			if in.contourOnToken(c) {
				r.Say(Warn, tokenStep(c.Contour, c.Account))
				r.Remind("Put the token of account " + c.Account + " on the Accounts screen: its sessions do not start until then — " +
					"contour " + c.Contour + " ran on a token, and the move carries none.")
			}
			r.Say(Pass, "./install.sh contour verify "+in.short(c.Old)+" checks the move; contour rollback moves it back while the contour has no other account")
			return nil
		}}}
}

// contourOnToken says the wrapper's registry signs the claude home of the
// move in with a token of its own, at its old place or at the home of the
// account, where its owner points it after the move. The installer never
// reads, carries or prints a token: the account the move makes goes on the
// map on a token with none, and its sessions stand until the person puts the
// token on the panel's screen rather than start on the sign-in of the home.
func (in *Install) contourOnToken(c *contourMove) bool {
	if c.Agent != "claude" {
		return false
	}
	host, _ := in.M.ReadFile(in.hostEnvPath())
	reg := hostcfg.Parse(host)[contours.RegistryEnv]
	if reg == "" {
		return false
	}
	raw, err := in.M.ReadFile(Expand(reg, in.home()))
	if err != nil {
		return false
	}
	for _, row := range contours.ParseRegistry(raw, in.home()) {
		config := filepath.Clean(row.Config)
		if row.Token != "" && (config == c.Old || c.Account != "" && config == c.home()) {
			return true
		}
	}
	return false
}

// tokenStep is the step the person takes after the move of a home that ran
// on a token.
func tokenStep(contour, account string) string {
	return "contour " + contour + " runs on a token in the wrapper's registry, and the move carries none: account " +
		account + " goes on the map on a token, and the sessions of account " + account +
		" do not start until its token is put on the Accounts screen"
}

// contourMoveStep moves the home into shared/, makes the home of the first
// account over it and leaves a link at the old place. A run that died after
// the rename finds the home in shared/ and goes on from there.
func (in *Install) contourMoveStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "Move " + in.short(c.Old), Undo: UndoKind,
		Done: func(*Run) (bool, error) {
			return c.Moved && linked(c.Old, c.home()) && there(c.Of.Shared()) && there(c.home()), nil
		},
		Apply: func(r *Run) error {
			if err := in.contourName(r, c); err != nil {
				return err
			}
			if !c.Moved || !there(c.Of.Shared()) {
				if c.Agent == "codex" {
					if err := in.stopCodexDaemon(r, c, "apply", c.Old); err != nil {
						return err
					}
				}
				if why := in.contourBlocked(c, true); len(why) > 0 {
					return &Failed{Diagnosis: in.short(c.Old) + " does not move now: " + strings.Join(why, "; "), Fix: in.blockedFix(c, "apply")}
				}
				if err := in.contourAccount(r, c); err != nil {
					return err
				}
				if err := in.contourRename(r, c); err != nil {
					return err
				}
			}
			moved, _, err := c.Of.Adopt(c.Account)
			if err != nil {
				return fmt.Errorf("the home of account %s was not made over %s: %w", c.Account, in.short(c.Of.Shared()), err)
			}
			if !linked(c.Old, c.home()) {
				if err := os.Symlink(c.home(), c.Old); err != nil {
					return err
				}
			}
			r.Say(Pass, in.short(c.Old)+" → "+in.short(c.Of.Shared())+", linked from its old place to "+in.short(c.home()))
			if len(moved) > 0 {
				r.Say(Pass, "account "+c.Account+" keeps "+strings.Join(moved, ", "))
			}
			return nil
		}}
}

// contourAccount names the first account and records the move under it.
func (in *Install) contourAccount(r *Run, c *contourMove) error {
	if c.Moved {
		return nil
	}
	name, err := r.Answer(in.accountQuestion(c))
	if err != nil {
		return err
	}
	if err := contourhome.Name(name); err != nil {
		return &Failed{Diagnosis: "the account cannot be named so: " + err.Error()}
	}
	c.Account = name
	if err := r.Record(ContourMoved, c.Old, c.meta()); err != nil {
		return err
	}
	c.Moved = true
	return nil
}

// contourRename renames the home into shared/. A rename that fails moves
// nothing: the directories made for it go, and the record of the move with
// them.
func (in *Install) contourRename(r *Run, c *contourMove) error {
	var made []string
	for d := c.Of.Dir; !there(d); d = filepath.Dir(d) {
		made = append(made, d)
	}
	for i := len(made) - 1; i >= 0; i-- {
		if err := r.MakeDir(made[i], 0o700); err != nil {
			return err
		}
	}
	err := rename(c.Old, c.Of.Shared())
	if err == nil {
		return nil
	}
	for _, d := range made {
		_ = os.Remove(d)
	}
	if drop := r.Manifest.Drop(func(e Entry) bool { return e.Step == c.id() }); drop != nil {
		return drop
	}
	c.Moved = false
	if errors.Is(err, syscall.EXDEV) {
		return &Failed{Diagnosis: in.short(c.Old) + " and " + in.short(c.Of.Shared()) + " are on different file systems: " +
			"the home moves by rename, never by a copy, and it stays where it is",
			Fix: []string{"Point AACP_ROOT at a directory on the file system of the home, or leave the home where it is."}}
	}
	return fmt.Errorf("%s did not move to %s: %w", c.Old, c.Of.Shared(), err)
}

// contourAgentOf is the agent of the contour with the homes of its accounts
// and the old places of the homes moved into it, this one among them once
// its link is there.
func (in *Install) contourAgentOf(c *contourMove) contourAgent {
	homes, _ := AccountHomes(c.Of, "")
	return contourAgent{Agent: c.Of, Homes: homes, Old: movedInto(in.manifest(), homes)}
}

// contourWireStep wires the panel into shared/ and the home of the account:
// a home the install wired keeps its hooks and server, and codex trusts its
// hooks at the paths of shared/ and of the home besides. Each file of
// shared/ it rewrites is kept aside first, for a rollback.
func (in *Install) contourWireStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: wiringTitle(c), Undo: UndoKind,
		Done: func(*Run) (bool, error) { return contourWired(in.contourAgentOf(c), in.wiring()), nil },
		Apply: func(r *Run) error {
			return in.wireContour(r, in.contourAgentOf(c), in.wiring(), func(path string, was, will []byte) error {
				return in.contourKeep(r, c, path, was, will)
			})
		}}
}

// wiringTitle heads the wiring of the contour: by its name once it is known,
// and before apply names the contour — the steps are laid out first — by
// what it is.
func wiringTitle(c *contourMove) string {
	if c.Contour == "" {
		return "Wiring of the contour"
	}
	return "Wiring of contour " + c.Contour
}

// contourBackups is where the copies of the files the move of the home
// rewrote are kept.
func (in *Install) contourBackups(c *contourMove) string {
	return filepath.Join(in.f().InstallDir, "backups", contourBackups, url.PathEscape(c.Old))
}

// contourKeep keeps a copy of a file the move is about to rewrite and
// records the rewrite with what it will hold: a rollback gives the file back
// while it holds that. A file not there yet is kept as absent.
func (in *Install) contourKeep(r *Run, c *contourMove, path string, was, will []byte) error {
	orig := "absent"
	if was != nil {
		perm := os.FileMode(0o600)
		if st, err := os.Stat(path); err == nil {
			perm = st.Mode().Perm()
		}
		orig = filepath.Join(in.contourBackups(c), filepath.Base(path)+".orig")
		if err := os.MkdirAll(filepath.Dir(orig), 0o700); err != nil {
			return err
		}
		if err := writeFile(orig, was, perm); err != nil {
			return err
		}
	}
	return r.Record(Rewrote, path, "orig="+orig+" sha="+sha(will))
}

// contourHostStep takes the home out of the lists of host.env, a copy of the
// file kept first: listed there and found as the home of an account, it
// would be two homes to the host.
func (in *Install) contourHostStep(c *contourMove) *Step {
	file := in.hostEnvPath()
	return &Step{ID: c.id(), Title: "Host description", Undo: UndoKind,
		Done: func(*Run) (bool, error) {
			raw, err := in.M.ReadFile(file)
			if err != nil {
				return true, nil
			}
			_, keys := unlist(raw, c.Old, in.home())
			return len(keys) == 0, nil
		},
		Apply: func(r *Run) error {
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			out, keys := unlist(raw, c.Old, in.home())
			if len(keys) == 0 {
				return nil
			}
			st, err := os.Stat(file)
			if err != nil {
				return err
			}
			if err := in.contourKeep(r, c, file, raw, out); err != nil {
				return err
			}
			if err := writeFile(file, out, st.Mode().Perm()); err != nil {
				return err
			}
			r.Say(Pass, "host.env "+strings.Join(keys, ", ")+": "+in.short(c.Old)+" taken out")
			return nil
		}}
}

// unlist takes dir out of the lists of homes host.env holds, and names the
// keys it took it out of; the rest of each list stays as it was written.
func unlist(raw []byte, dir, home string) ([]byte, []string) {
	host := hostcfg.Parse(raw)
	var vars []Var
	var keys []string
	for _, key := range []string{contours.HomeEnv, contours.CodexHomesEnv} {
		list, ok := host[key]
		if !ok {
			continue
		}
		var kept []string
		found := false
		for _, d := range strings.Split(list, ":") {
			if t := strings.TrimSpace(d); t != "" && filepath.Clean(Expand(t, home)) == dir {
				found = true
				continue
			}
			kept = append(kept, d)
		}
		if found {
			vars = append(vars, Var{Key: key, Value: strings.Join(kept, ":")})
			keys = append(keys, key)
		}
	}
	if len(vars) == 0 {
		return raw, nil
	}
	return Edit(raw, vars, nil, nil), keys
}

// relist puts dir back into each list of host.env that held it in orig, at
// the place it had there, the lists as they are now otherwise.
func relist(raw, orig []byte, dir, home string) ([]byte, []string) {
	now, was := hostcfg.Parse(raw), hostcfg.Parse(orig)
	var vars []Var
	var keys []string
	for _, key := range []string{contours.HomeEnv, contours.CodexHomesEnv} {
		before := strings.Split(was[key], ":")
		at := slices.IndexFunc(before, func(d string) bool {
			t := strings.TrimSpace(d)
			return t != "" && filepath.Clean(Expand(t, home)) == dir
		})
		if at < 0 || slices.Contains(homeList(now[key], home), dir) {
			continue
		}
		var list []string
		if strings.TrimSpace(now[key]) != "" {
			list = strings.Split(now[key], ":")
		}
		list = slices.Insert(list, min(at, len(list)), before[at])
		vars = append(vars, Var{Key: key, Value: strings.Join(list, ":")})
		keys = append(keys, key)
	}
	if len(vars) == 0 {
		return raw, nil
	}
	return Edit(raw, vars, nil, nil), keys
}

// contourRestartStep restarts what reads the lists of homes of the host
// description: the executor, with the codex daemons it runs on the homes,
// and the collector. The service reads none of them.
func (in *Install) contourRestartStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "Restarts", Undo: UndoKind, Apply: func(r *Run) error {
		if _, err := r.Exec(Cmd{Argv: []string{"systemctl", "--user", "restart", execService}, Limit: time.Minute}); err != nil {
			return in.execDiagnosis(r, err)
		}
		r.Change(execService + " restarted")
		if err := r.AsRoot("Root command", "Restarts the collector, which reads the host description: "+in.agent()+".",
			"restart-agent", "--user", in.user()); err != nil {
			return err
		}
		r.Change(in.agent() + " restarted")
		return nil
	}}
}

// contourMapWait is how long the binding of the moved home waits for the
// collector to write a snapshot that knows the move.
const contourMapWait = 30 * time.Second

// mapAccountTarget is the line of an account the move put on the map.
func mapAccountTarget(c *contourMove) string {
	return "account " + c.Contour + "/" + c.Agent + "/" + c.Account
}

// contourMapStep puts the account on the map in its contour and binds the
// agent's sessions of the contour to it, through the panel's local listener:
// the executor makes the home of an account the map gets, and the home is
// there already. What the map holds is left as it is, so a step run again
// adds nothing. A panel that does not answer leaves the map to verify.
func (in *Install) contourMapStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "The map", Undo: UndoKind, Apply: func(r *Run) error {
		var v mapView
		up, _ := r.Until(time.Minute, 2*time.Second, func() (bool, error) {
			var err error
			v, err = in.readMap(r)
			return err == nil, nil
		})
		if !up {
			r.Say(Warn, "the panel does not answer at "+in.panelURL()+": account "+c.Account+" is not on the map yet")
			r.Remind("./install.sh contour verify " + in.short(c.Old) + " puts account " + c.Account + " on the map once the panel is up.")
			return nil
		}
		p := v.named(c.Contour)
		if p == nil {
			return &Failed{Diagnosis: "the map has no contour " + c.Contour + ": account " + c.Account + " has nowhere to stand",
				Fix: []string{"Add contour " + c.Contour + " on the Profiles screen, then ./install.sh contour verify " + in.short(c.Old) + "."}}
		}
		a := p.account(c.Agent, c.Account)
		if a == nil {
			if err := r.Record(Profile, mapAccountTarget(c), "created"); err != nil {
				return err
			}
			var made struct {
				Account mapAccount `json:"account"`
			}
			body := map[string]any{"agent": c.Agent, "name": c.Account}
			if in.contourOnToken(c) {
				body["auth"] = "token"
			}
			if err := in.call(r, http.MethodPost, "/api/profiles/"+strconv.Itoa(p.ID)+"/accounts", body, &made); err != nil {
				return mapFailed("account "+c.Account+" was not put on the map", err, "")
			}
			a = &made.Account
			r.Say(Pass, "account "+c.Account+" of "+c.Agent+" in contour "+c.Contour)
		} else {
			r.Say(Pass, "account "+c.Account+" · on the map already")
		}
		if p.Bindings[c.Agent] == a.ID {
			r.Say(Pass, "contour "+c.Contour+" · its "+c.Agent+" sessions start on "+c.Account+" already")
			return nil
		}
		path := "/api/profiles/" + strconv.Itoa(p.ID) + "/bindings/" + url.PathEscape(c.Agent)
		// The panel binds no account at a contour whose home the host keeps
		// as its own, and it knows the move by the collector's snapshot: one
		// written before the collector started again says the home is the
		// host's still, and the panel refuses until the next.
		var bound error
		if _, err := r.Until(contourMapWait, time.Second, func() (bool, error) {
			bound = in.call(r, http.MethodPut, path, map[string]any{"account": a.ID}, nil)
			var api *apiError
			return !errors.As(bound, &api) || api.Status != http.StatusConflict, nil
		}); err != nil {
			return err
		}
		if bound != nil {
			return mapFailed("contour "+c.Contour+" was not bound to account "+c.Account, bound, "")
		}
		r.Say(Pass, "contour "+c.Contour+" · its "+c.Agent+" sessions start on "+c.Account)
		return nil
	}}
}

func (in *Install) contourVerifyStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "The move of " + in.short(c.Old), Verify: func(r *Run) error {
		bad := 0
		say := func(ok bool, text string) {
			if ok {
				r.Say(Pass, text)
			} else {
				bad++
				r.Say(Stop, text)
			}
		}
		home := c.home()
		signed, who := contourhome.SignIn(c.Agent, home)
		if who != "" {
			who = ", " + who
		}
		say(signed, "account "+c.Account+" is signed in"+who)
		look, err := c.Of.Look(c.Account)
		say(err == nil && look.Clean(), "the home of account "+c.Account+" is in line with shared/")
		say(linked(c.Old, home), in.short(c.Old)+" links to "+in.short(home))
		for _, name := range []string{"projects", "sessions"} {
			if !there(filepath.Join(c.Of.Shared(), name)) {
				continue
			}
			st, err := os.Stat(filepath.Join(home, name))
			say(err == nil && st.IsDir(), name+"/ reads through the home of account "+c.Account)
		}
		say(contourWired(in.contourAgentOf(c), in.wiring()), "the panel is wired into contour "+c.Contour)
		raw, _ := in.M.ReadFile(in.hostEnvPath())
		_, listed := unlist(raw, c.Old, in.home())
		say(len(listed) == 0, "host.env lists "+in.short(c.Old)+" no more")
		if c.Registry != "" {
			r.Say(Warn, "the wrapper's registry "+in.short(c.Registry)+" still names "+in.short(c.Old)+": its owner points it at "+in.short(home))
		}
		switch v, err := in.readMap(r); {
		case err != nil:
			say(false, "the map is not read: "+err.Error())
		default:
			p := v.named(c.Contour)
			var a *mapAccount
			if p != nil {
				a = p.account(c.Agent, c.Account)
			}
			say(a != nil && p.Bindings[c.Agent] == a.ID, "the map holds account "+c.Account+", bound at contour "+c.Contour)
		}
		if bad > 0 {
			return &Failed{Diagnosis: unheld(bad),
				Fix: []string{"./install.sh contour apply " + in.short(c.Old) + " finishes a move that stopped; contour rollback moves it back."}}
		}
		return nil
	}}
}

// otherHomes are the homes in accounts/ of the agent in the contour besides
// the first account's.
func otherHomes(c *contourMove) []string {
	entries, _ := os.ReadDir(filepath.Join(c.Of.Dir, "accounts"))
	var out []string
	for _, e := range entries {
		if e.Name() != c.Account {
			out = append(out, e.Name())
		}
	}
	return out
}

// contourBeforeBack stops the codex daemon of the home, and of each home the
// accounts deleted on the panel left, and refuses the move back while
// anything else holds the contour: another account of the agent on the map,
// which goes on the panel's screens, and a process at work on the home or on
// one of those left. The homes left go with the move back, into the
// installer's backups.
func (in *Install) contourBeforeBack(r *Run, c *contourMove) error {
	if c.Agent == "codex" {
		if err := in.stopCodexDaemon(r, c, "rollback", c.home()); err != nil {
			return err
		}
	}
	var why, fix, left []string
	if homes := otherHomes(c); len(homes) > 0 {
		v, err := in.readMap(r)
		if err != nil {
			return &Failed{Diagnosis: in.short(c.Old) + " does not move back now: the homes of " + c.Agent + " accounts " +
				strings.Join(homes, ", ") + " are in contour " + c.Contour + ", and the panel does not answer to say whose they are",
				Fix: []string{"Start the panel, then ./install.sh contour rollback " + in.short(c.Old) + " again."}}
		}
		var mapped []string
		if p := v.named(c.Contour); p != nil {
			for _, a := range p.Accounts {
				if a.Agent == c.Agent && a.Name != c.Account {
					mapped = append(mapped, a.Name)
				}
			}
		}
		if len(mapped) > 0 {
			why = append(why, "contour "+c.Contour+" has the "+c.Agent+" accounts "+strings.Join(mapped, ", ")+" besides "+c.Account+
				": a rollback would lose their sign-ins with their homes")
			fix = append(fix, "Delete accounts "+strings.Join(mapped, ", ")+" of contour "+c.Contour+
				" on the panel's Accounts screen, then ./install.sh contour rollback "+in.short(c.Old)+" again.")
		}
		for _, h := range homes {
			if !slices.Contains(mapped, h) {
				left = append(left, c.Of.Account(h))
			}
		}
	}
	if c.Agent == "codex" {
		for _, home := range left {
			if err := in.stopCodexDaemon(r, c, "rollback", home); err != nil {
				return err
			}
		}
	}
	if at := livesOn(append([]string{c.Old, c.Of.Shared(), c.home()}, left...), true); len(at) > 0 {
		for _, p := range at {
			why = append(why, "at work on it: "+p)
		}
		fix = append(fix, in.blockedFix(c, "rollback")...)
	}
	if len(why) > 0 {
		return &Failed{Diagnosis: in.short(c.Old) + " does not move back now: " + strings.Join(why, "; "), Fix: fix}
	}
	return nil
}

// contourRollbackSteps move the home back while the contour has no other
// account: the account off the map first, so the panel starts nothing on it,
// then the host description, the home itself, the record, and the restarts.
func (in *Install) contourRollbackSteps(c *contourMove) []*Step {
	return []*Step{
		{ID: c.id(), Title: "Before the move back", Apply: func(r *Run) error { return in.contourBeforeBack(r, c) }},
		{ID: c.id(), Title: "The map", Undo: UndoKind, Apply: func(r *Run) error { return in.contourUnmap(r, c) }},
		{ID: c.id(), Title: "Host description", Undo: UndoKind, Apply: func(r *Run) error { return in.contourHostBack(r, c) }},
		{ID: c.id(), Title: wiringTitle(c), Undo: UndoKind, Apply: func(r *Run) error { return in.contourWireBack(r, c) }},
		{ID: c.id(), Title: "Move back " + in.short(c.Old), Undo: UndoKind, Apply: func(r *Run) error { return in.contourMoveBack(r, c) }},
		in.contourStateBack(c),
		{ID: c.id(), Title: "The record of the move", Undo: UndoKind, Apply: func(r *Run) error {
			if err := r.Manifest.Drop(func(e Entry) bool { return e.Step == c.id() || (e.Kind == string(ContourMoved) && e.Target == c.Old) }); err != nil {
				return err
			}
			if err := os.RemoveAll(in.contourBackups(c)); err != nil {
				return err
			}
			r.Say(Pass, in.short(c.Old)+" is where it was")
			in.agyLeft(r, c)
			return nil
		}},
		in.contourRestartStep(c),
	}
}

// agyLeft says what of agy the rollback of a home leaves in its contour: no
// contour rollback moves a home of agy, and the rollback of the migration
// takes them out of the root.
func (in *Install) agyLeft(r *Run, c *contourMove) {
	var names []string
	for _, h := range agyHomes(in.layout().Root) {
		if h.contour == c.Contour {
			names = append(names, h.account)
		}
	}
	if len(names) == 0 {
		return
	}
	dir := filepath.Join(filepath.Dir(c.Of.Dir), "agy", "accounts")
	r.Say(Note, "contour "+c.Contour+" keeps its accounts of agy "+strings.Join(names, ", ")+" in "+in.short(dir)+
		": no contour rollback moves them; ./install.sh migrate rollback takes them off the map and keeps their homes in the installer's backups")
}

// contourUnmap takes the account the move put on the map off it, with its
// bindings: its home is gone with the rollback.
func (in *Install) contourUnmap(r *Run, c *contourMove) error {
	if len(slices.DeleteFunc(in.contourLines(c, Profile), func(e Entry) bool { return e.Target != mapAccountTarget(c) })) == 0 {
		r.Say(Note, "the move put no account on the map")
		return nil
	}
	v, err := in.readMap(r)
	if err != nil {
		r.Say(Warn, "the panel does not answer: account "+c.Account+" of contour "+c.Contour+" stays on the map")
		r.Remind("Delete account " + c.Account + " of contour " + c.Contour + " on the panel's screens: its home is gone.")
		return nil
	}
	var a *mapAccount
	if p := v.named(c.Contour); p != nil {
		a = p.account(c.Agent, c.Account)
	}
	if a == nil {
		r.Say(Pass, "account "+c.Account+" · off the map already")
		return nil
	}
	if err := in.call(r, http.MethodDelete, "/api/accounts/"+strconv.Itoa(a.ID), nil, nil); err != nil {
		return mapFailed("account "+c.Account+" was not taken off the map", err, "")
	}
	r.Say(Pass, "account "+c.Account+" of contour "+c.Contour+" off the map, with its bindings")
	return nil
}

// contourHostBack gives host.env back: the copy, byte for byte, when the
// file is as the move left it; else the home goes back into each list at its
// place, and the rest stays as it is now.
func (in *Install) contourHostBack(r *Run, c *contourMove) error {
	for _, e := range in.contourLines(c, Rewrote) {
		if e.Target != in.hostEnvPath() {
			continue
		}
		raw, err := os.ReadFile(e.Target)
		if err != nil {
			return err
		}
		if sha(raw) == metaValue(e.Meta, "sha") {
			if err := undoRewrote(r, e); err != nil {
				return err
			}
			r.Say(Pass, in.short(e.Target)+" as it was")
			continue
		}
		orig, err := os.ReadFile(metaValue(e.Meta, "orig"))
		if err != nil {
			return fmt.Errorf("the copy of %s is gone: %w", e.Target, err)
		}
		out, keys := relist(raw, orig, c.Old, in.home())
		if len(keys) == 0 {
			continue
		}
		st, err := os.Stat(e.Target)
		if err != nil {
			return err
		}
		if err := writeFile(e.Target, out, st.Mode().Perm()); err != nil {
			return err
		}
		r.Say(Pass, in.short(e.Target)+" changed since the move: "+in.short(c.Old)+" is back in "+strings.Join(keys, ", ")+", the rest as it is now")
	}
	return nil
}

// contourWireBack gives back the files of shared/ the move wired, each
// while it holds what the move wrote: a file the agent or a person changed
// since keeps the change, and the panel's entries the move added with it.
func (in *Install) contourWireBack(r *Run, c *contourMove) error {
	kept := false
	for _, e := range in.contourLines(c, Rewrote) {
		if e.Target == in.hostEnvPath() {
			continue
		}
		raw, err := os.ReadFile(e.Target)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || sha(raw) != metaValue(e.Meta, "sha") {
			r.Say(Note, in.short(e.Target)+" changed since the move: it stays as it is, with what the move wired into it")
			kept = true
			continue
		}
		if err := undoRewrote(r, e); err != nil {
			return err
		}
		r.Say(Pass, in.short(e.Target)+" as it was")
	}
	if c.Agent != "codex" || !kept {
		return nil
	}
	// codex keys the trust of a hook by the path it reads hooks.json at, and
	// a held-event hook carries the home in its command: a file kept as it is
	// holds both for shared/, and codex reads it at the old place once shared/
	// moves back, so it is wired for the old place before. The trust the move
	// wrote for the paths of shared/ and of the homes of the accounts leads
	// under directories the rollback takes away, and goes with them.
	wired, untrusted := false, false
	wrote, err := rewireSharedCodex(c.Of, true, nil, func(hooks, config []byte) ([]byte, []byte, error) {
		hooksOut, configOut, changed, err := WireCodex(hooks, config, codexHooksFile(c.Old), in.wiring())
		if err != nil {
			return nil, nil, err
		}
		wired = changed
		configOut, untrusted = UntrustCodexUnder(configOut, c.Of.Dir)
		return hooksOut, configOut, nil
	})
	if err != nil {
		return err
	}
	if wrote && wired {
		r.Say(Pass, "the hooks of codex wired and trusted for "+in.short(c.Old))
	}
	if wrote && untrusted {
		r.Say(Pass, "the trust of the hooks under "+in.short(c.Of.Dir)+" taken out of config.toml")
	}
	return nil
}

// contourMoveBack takes the home of the account back into shared/ and
// shared/ back to the old place, then the directories the move made, as far
// as nothing else lives in them.
func (in *Install) contourMoveBack(r *Run, c *contourMove) error {
	if err := in.contourKeepHomes(r, c); err != nil {
		return err
	}
	if there(c.home()) {
		returned, err := c.Of.Release(c.Account)
		if err != nil {
			return fmt.Errorf("the home of account %s did not go back into %s: %w", c.Account, in.short(c.Of.Shared()), err)
		}
		if len(returned) > 0 {
			r.Say(Pass, strings.Join(returned, ", ")+" back in "+in.short(c.Of.Shared()))
		}
	}
	if linked(c.Old, c.home()) {
		if err := os.Remove(c.Old); err != nil {
			return err
		}
	}
	if there(c.Of.Shared()) {
		if there(c.Old) {
			return &Failed{Diagnosis: in.short(c.Old) + " is there again, and " + in.short(c.Of.Shared()) + " stays where it is",
				Fix: []string{"Move " + in.short(c.Old) + " away, then ./install.sh contour rollback " + in.short(c.Old) + " again."}}
		}
		if err := rename(c.Of.Shared(), c.Old); err != nil {
			return fmt.Errorf("%s did not move back to %s: %w", c.Of.Shared(), c.Old, err)
		}
	}
	if err := in.contourKeepDetached(r, c); err != nil {
		return err
	}
	for _, p := range []string{filepath.Join(c.Of.Dir, ".guard.lock"), filepath.Join(c.Of.Dir, "accounts")} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	dirs := in.contourLines(c, Dir)
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := undoDir(r, dirs[i]); err != nil {
			return err
		}
	}
	r.Say(Pass, in.short(c.Old)+" back in its place")
	return nil
}

// contourKeepHomes takes the homes the accounts deleted on the panel left in
// the contour into the installer's backups, a directory a rollback each: a
// deletion on the panel keeps the home and the sign-in in it, the home given
// back holds one account only, and left in the root, a home's links lead into
// a shared/ gone. The map no longer has them: contourBeforeBack checked.
func (in *Install) contourKeepHomes(r *Run, c *contourMove) error {
	homes := otherHomes(c)
	if len(homes) == 0 {
		return nil
	}
	to := filepath.Join(in.f().InstallDir, "backups", contourBackups+"-accounts", url.PathEscape(c.Old),
		time.Now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	for _, h := range homes {
		if err := movePath(c.Of.Account(h), filepath.Join(to, h)); err != nil {
			return fmt.Errorf("the home of the deleted account %s did not move to %s: %w", h, to, err)
		}
	}
	r.Say(Note, "the homes of the deleted accounts "+strings.Join(homes, ", ")+" are kept in "+in.short(to)+
		", their sign-ins in them: remove them once none is needed")
	r.Change(to)
	return nil
}

// contourKeepDetached takes detached/, the copies the guard set aside in the
// contour, out of the root into the installer's backups, a directory a
// rollback each. Left in the root, nothing reads them and they keep a
// rollback of the migration from removing the root; put into the home given
// back, the agent would carry them as its own, and the next move would take
// them into shared/. An empty detached/ just goes.
func (in *Install) contourKeepDetached(r *Run, c *contourMove) error {
	dir := filepath.Join(c.Of.Dir, "detached")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		inner, err := os.ReadDir(filepath.Join(dir, e.Name()))
		return err != nil || len(inner) > 0
	}) {
		return os.RemoveAll(dir)
	}
	to := filepath.Join(in.f().InstallDir, "backups", contourBackups+"-detached", url.PathEscape(c.Old),
		time.Now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := movePath(dir, to); err != nil {
		return fmt.Errorf("the copies the guard set aside in %s did not move to %s: %w", dir, to, err)
	}
	r.Say(Note, "the copies the guard set aside in the contour are kept in "+in.short(to)+": nothing reads them, remove them once none is needed")
	r.Change(to)
	return nil
}

// agyHome is the home of an account of agy in a working contour.
type agyHome struct{ contour, account string }

// agyHomes are the homes of the accounts of agy in the contours of root.
func agyHomes(root string) []agyHome {
	if root == "" {
		return nil
	}
	var out []agyHome
	contours, _ := os.ReadDir(filepath.Join(root, contourhome.Dir))
	for _, c := range contours {
		a, err := contourhome.Of(root, c.Name(), "agy")
		if err != nil {
			continue
		}
		accounts, _ := os.ReadDir(filepath.Join(a.Dir, "accounts"))
		for _, e := range accounts {
			if e.IsDir() {
				out = append(out, agyHome{c.Name(), e.Name()})
			}
		}
	}
	return out
}

// agyBackStep takes the accounts of agy out of the root before a rollback
// of the migration takes the root away. No contour rollback moves a home of
// agy: its accounts share nothing to give back, and its sign-in is the
// host's. Each account goes off the map first, so the panel starts nothing
// on its home, and the home then into the installer's backups, where the
// homes of the accounts deleted before a contour rollback lie. An account
// the panel keeps — agy runs on its home, or no panel answers — stays with
// its home, named: the rollback is the way back, and an account of agy does
// not lock it.
func (in *Install) agyBackStep(root string) *Step {
	return &Step{ID: migrateStep + "-agy", Title: "Accounts of agy", Undo: UndoKind, Apply: func(r *Run) error {
		homes := agyHomes(root)
		v, mapErr := in.readMap(r)
		stamp := time.Now().UTC().Format("20060102T150405Z")
		var touched []string
		for _, h := range homes {
			a, err := contourhome.Of(root, h.contour, "agy")
			if err != nil {
				return err
			}
			home, name := a.Account(h.account), "account "+h.account+" of agy in contour "+h.contour
			if mapErr != nil {
				r.Say(Warn, "the panel does not answer: "+name+" stays on the map, its home in "+in.short(home))
				r.Remind("Delete " + name + " on the panel's screens, then move " + in.short(home) + " out of " + in.short(root) + ".")
				continue
			}
			off := "is on the map no more"
			if p := v.named(h.contour); p != nil {
				if acc := p.account("agy", h.account); acc != nil {
					if err := in.call(r, http.MethodDelete, "/api/accounts/"+strconv.Itoa(acc.ID), nil, nil); err != nil {
						r.Say(Warn, name+" stays on the map, its home in "+in.short(home)+": "+err.Error())
						r.Remind("Delete " + name + " on the panel's screens once agy no longer runs on it, then move " +
							in.short(home) + " out of " + in.short(root) + ".")
						continue
					}
					off = "taken off the map"
				}
			}
			kept := filepath.Join(in.f().InstallDir, "backups", contourBackups+"-accounts", url.PathEscape(h.contour+"-agy"), stamp, h.account)
			if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
				return err
			}
			if err := movePath(home, kept); err != nil {
				return fmt.Errorf("the home of %s did not move to %s: %w", name, kept, err)
			}
			r.Say(Note, name+" "+off+", its home kept in "+in.short(kept)+": remove it once none of it is needed")
			r.Change(kept)
			touched = append(touched, h.contour)
		}
		// The directories the homes left, as far as nothing else lives in
		// them: an account that stayed keeps its contour.
		for _, c := range slices.Compact(touched) {
			a, err := contourhome.Of(root, c, "agy")
			if err != nil {
				return err
			}
			if err := removeEmpty(filepath.Join(a.Dir, "accounts")); err != nil || there(filepath.Join(a.Dir, "accounts")) {
				continue
			}
			if err := removeEmpty(filepath.Join(a.Dir, ".guard.lock"), a.Shared(), filepath.Join(a.Dir, "detached"), a.Dir, filepath.Dir(a.Dir)); err != nil {
				return err
			}
		}
		return removeEmpty(filepath.Join(root, contourhome.Dir))
	}}
}

// removeEmpty removes each path in its order, as far as it is gone or empty:
// a directory something lives in stays.
func removeEmpty(paths ...string) error {
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) &&
			!errors.Is(err, syscall.EEXIST) {
			return err
		}
	}
	return nil
}

// livesOn names the processes that work on one of dirs: whose environment
// points claude's configuration or codex's home into one, or that hold a file
// open under one. A process whose files cannot be read is another user's and
// is not counted, nor is the installer itself; a daemon of codex is counted
// when daemons says so.
func livesOn(dirs []string, daemons bool) []string {
	var under []string
	for _, d := range dirs {
		under = append(under, d)
		if real, err := filepath.EvalSymlinks(d); err == nil && real != d {
			under = append(under, real)
		}
	}
	in := func(p string) bool {
		return slices.ContainsFunc(under, func(d string) bool { return withinRoot(d, p) })
	}
	entries, _ := os.ReadDir(procRoot)
	var out []string
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		why := ""
		for _, kv := range hostproc.Environ(procRoot, pid) {
			key, v, _ := strings.Cut(kv, "=")
			if (key != "CLAUDE_CONFIG_DIR" && key != "CODEX_HOME") || !filepath.IsAbs(v) {
				continue
			}
			real, err := filepath.EvalSymlinks(v)
			if in(filepath.Clean(v)) || (err == nil && in(real)) {
				why = kv
				break
			}
		}
		if cmdline, _ := os.ReadFile(filepath.Join(dir, "cmdline")); !daemons && strings.HasPrefix(why, "CODEX_HOME=") &&
			strings.Contains(string(cmdline), "app-server") {
			continue
		}
		if why == "" {
			for _, to := range hostproc.OpenFiles(procRoot, pid) {
				if filepath.IsAbs(to) && in(to) {
					why = to + " open"
					break
				}
			}
		}
		if why != "" {
			comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
			out = append(out, fmt.Sprintf("pid %d %s, %s", pid, strings.TrimSpace(string(comm)), why))
		}
	}
	return out
}

// sameDevice tells whether dir lies on the file system of path, or would: a
// dir not there yet is where its nearest parent is.
func sameDevice(path, dir string) bool {
	for !there(dir) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
	}
	a, errA := os.Stat(path)
	b, errB := os.Stat(dir)
	if errA != nil || errB != nil {
		return false
	}
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	return okA && okB && sa.Dev == sb.Dev
}

// escapingLinks are the links under dir whose relative target leads out of
// it: in another place they would lead somewhere else.
func escapingLinks(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		to, err := os.Readlink(p)
		if err == nil && !filepath.IsAbs(to) && !withinRoot(dir, filepath.Join(filepath.Dir(p), to)) {
			out = append(out, p)
		}
		return nil
	})
	return out
}
