package install

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
)

// The blocks of questions, in the order a run asks them. A block that does
// not apply to the machine or to the answers so far has no questions and is
// passed by.
const (
	BlockG BlockID = "G" // the agents the panel runs
	BlockP BlockID = "P" // prerequisites the machine lacks
	BlockA BlockID = "A" // this machine
	BlockB BlockID = "B" // session windows and the locale
	BlockC BlockID = "C" // claude
	BlockL BlockID = "L" // signing in to the accounts that are not
	BlockX BlockID = "X" // codex, when installed
	BlockY BlockID = "Y" // agy, when installed
	BlockK BlockID = "K" // the kit
	BlockD BlockID = "D" // the ways in the kit checked
	BlockT BlockID = "T" // whether to tune the rare settings
	BlockF BlockID = "F" // the rare settings
	BlockM BlockID = "M" // the map
)

// Blocks is the order of the run. The agents are chosen first: what the
// machine lacks is asked of them too. The blocks of the agents stand after
// the windows and before the kit, in the order of agents.
var Blocks = runBlocks()

func runBlocks() []BlockID {
	out := []BlockID{BlockG, BlockP, BlockA, BlockB}
	for _, a := range agents {
		for _, b := range a.blocks() {
			out = append(out, b.ID)
		}
	}
	return append(out, BlockK, BlockD, BlockT, BlockF, BlockM)
}

// Title heads the answers of the block in the feed.
func (b BlockID) Title() string {
	if _, ab, ok := agentBlockOf(b); ok {
		return ab.Title
	}
	switch b {
	case BlockG:
		return "Agents"
	case BlockP:
		return "Prerequisites"
	case BlockA:
		return "This machine"
	case BlockB:
		return "Session windows"
	case BlockK:
		return "Kit"
	case BlockD:
		return "Access"
	case BlockT, BlockF:
		return "More settings"
	case BlockM:
		return "Map"
	}
	return string(b)
}

// Part is a part of the kit: what goes into the install besides the panel.
type Part struct {
	ID, Label, Detail, Group string
	// Trace is how an install by hand is told to have the part: the script
	// its hook runs or ran before it moved into the executor, or the allow
	// rule it adds, as claude settings carry it. A hook part is told by its
	// hook in the executor's form as well.
	Trace string
}

// The groups of the kit. The first is the panel itself and does not come
// off; the second is checked for the person and stays quiet; the rest waits
// to be asked for.
const (
	GroupAlways = "Always"
	GroupQuiet  = "Quiet — checked for you"
	GroupAsk    = "On request"
	GroupLegs   = "Ways in besides this machine"
	GroupDev    = "For development"
)

// Kit is every part, in the order of the screen.
var Kit = kitLines()

// kitLines are the parts that wire a hook into the agents, then the parts
// with a household of their own.
func kitLines() []Part {
	return append([]Part{
		{"relay", "Question relay", "a session's questions reach your phone", GroupAlways, "agent/ask-hook.py"},
		{"limits", "Limits snapshot", "5-hour and weekly limits, before your status line", GroupAlways, "aacpanel-exec statusline"},
		{"tools", "Panel tools", "checklist, role, briefs, secrets, a phone call, its own close, its observers, alarms", GroupAlways, ""},
		{"copies", "Page copies", "a published page opens on the phone under any account", GroupQuiet, "deploy/claude/artifact-copy.py"},
		{"nudge", "Checklist nudge", "reminds a session that forgot its checklist", GroupQuiet, "deploy/claude/checklist-reminder.py"},
		{"restart", "Self-restart", "a session may restart itself without asking you", GroupQuiet, restartRule},
		{"stamp", "Prompt stamp", "time, context, limits, load; the role after a restart", GroupQuiet, "deploy/claude/prompt-stamp.py"},
		{"background", "Background work", "reminds a session of work left running over an hour", GroupAsk, "deploy/claude/background-reminder.py"},
		{"heavy", "Heavy-run queue", "tests and builds of sessions wait their turn", GroupAsk, ""},
	}, partKit()...)
}

// hookParts are the parts that wire a hook into claude, besides the relay.
var hookParts = []string{"copies", "nudge", "stamp", "background", "heavy", "tools"}

const (
	typeOwn  = "Type something."
	typePath = "Type a path."
	yes      = "yes"
	no       = "no"
)

// The defaults of a sign-in, as docker-compose.yml passes them to the panel.
const (
	defaultIdle = "24h"
	defaultMax  = "720h"
)

var (
	hostName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	cleanPath   = regexp.MustCompile(`^(~|/)[A-Za-z0-9._/-]*$`)
	duration    = regexp.MustCompile(`^[0-9]+(m|h)$`)
	probe       = regexp.MustCompile(`^[A-Za-z0-9_-]+=[A-Za-z0-9.:-]+:[0-9]+$`)
)

func checkHost(s string) error {
	if !hostName.MatchString(s) {
		return errors.New("a host name takes letters, digits, dots and dashes")
	}
	return nil
}

func checkName(s string) error {
	if !sessionName.MatchString(s) {
		return errors.New("a name takes lower-case letters, digits, dashes and underscores")
	}
	return nil
}

// checkPaths takes a path or a list of them joined by commas: a path goes
// into unit files and hook commands, which cannot carry spaces or quotes.
func checkPaths(s string) error {
	for _, p := range strings.Split(s, ",") {
		if !cleanPath.MatchString(p) {
			return errors.New("a path starts with / or ~ and carries no spaces or quotes: unit files cannot hold them")
		}
	}
	return nil
}

func checkLife(s string) error {
	idle, max, ok := strings.Cut(s, "/")
	if !ok || !duration.MatchString(idle) || !duration.MatchString(max) {
		return errors.New("idle/max, each a number of minutes or hours: 30m/12h")
	}
	return nil
}

func checkProbes(s string) error {
	for _, p := range strings.Split(s, ",") {
		if !probe.MatchString(p) {
			return errors.New("a probe is name=host:port, like pg=127.0.0.1:5432")
		}
	}
	return nil
}

// questions are the questions of block b that apply to the machine and to
// the answers given so far, with their options and suggested answers.
func (s *Survey) questions(b BlockID) []Question {
	var qs []Question
	switch b {
	case "":
		if s.Earlier() {
			qs = []Question{s.KeepQuestion()}
		}
	case BlockG:
		qs = []Question{s.agentsQuestion()}
	case BlockP:
		qs = s.prerequisites()
	case BlockA:
		qs = s.thisMachine()
	case BlockB:
		qs = s.windows()
	case BlockK:
		qs = s.kit()
	case BlockD:
		qs = s.access()
	case BlockT:
		qs = s.tune()
	case BlockF:
		qs = s.more()
	case BlockM:
		qs = s.mapQuestions()
	default:
		if a, _, ok := agentBlockOf(b); ok && s.uses(a) {
			qs = a.questions(s, b)
		}
	}
	for i := range qs {
		qs[i].Block = b
	}
	return qs
}

// prerequisites turns each program the check found missing into a question:
// the root step installs it, or the run stops with the command that does.
func (s *Survey) prerequisites() []Question {
	why := map[string]string{
		"docker":         "The panel, its database and the socket proxy run as containers. The root step installs docker with apt and adds you to its group; the rest of the run reaches docker through that group without logging out.",
		"docker compose": "The panel is a stack of compose services, and this docker has no compose v2. The root step installs it with apt.",
		"tmux":           "Sessions without the stream live in tmux, and a session on the stream moves into it when the panel is down (tmux attach). Windows to a session and the panel's live terminal go through it too. Without tmux the executor turns off every action on sessions: their buttons go grey. Choosing the stream still keeps tmux as the way back.",
	}
	prompt := map[string]string{
		"docker":         "docker is not installed. Install it with apt as part of the root step?",
		"docker compose": "docker compose v2 is missing. Install it with apt as part of the root step?",
		"tmux":           "tmux is missing. Install it?",
	}
	var qs []Question
	for _, m := range s.lacking() {
		if a, ok := agentNamed(m.Name); ok {
			qs = append(qs, a.prerequisite(s, m))
			continue
		}
		qs = append(qs, prerequisite(m, prompt[m.Name], why[m.Name], "Yes — with apt, in the root step"))
	}
	return qs
}

// prerequisite is the question of a program the check found missing:
// install it, or stop with the command that does.
func prerequisite(m Missing, prompt, note, yesLabel string) Question {
	return Question{
		ID: "pkg:" + m.Name, Tab: m.Name, Prompt: prompt, Note: note, Form: One,
		Options: []Option{
			{Value: yes, Label: yesLabel, Source: "recommended"},
			{Value: no, Label: "No — show me the command", Detail: "The run stops here with the command that installs it by hand."},
		},
		Flag: "--install-" + strings.ReplaceAll(strings.TrimPrefix(m.Name, "docker "), " ", "-"), Values: []string{yes, no},
		Default: yes, Writes: []Target{{File: "root step", Key: m.Name}},
	}
}

func (s *Survey) thisMachine() []Question {
	f := s.Facts
	host := Question{
		ID: "host", Tab: "Host", Prompt: "What does the panel call this machine?", Form: One,
		Own: typeOwn, Flag: "--host", Check: checkHost,
		Writes: []Target{{HostEnvFile, hostcfg.HostEnv}},
	}
	if s.Found.Host != "" {
		host.Options = []Option{{Value: s.Found.Host, Source: "hostname",
			Detail: "From hostname. Metrics history is keyed by this name: changing it later starts a new history."}}
	}
	s.prefer(&host, HostEnvFile, hostcfg.HostEnv, "The current name. Metrics history is keyed by it: a new name starts a new history.")
	settleDefault(&host)

	home := Question{
		ID: "home", Tab: "Session", Prompt: "Name of the home session (the machine's own agent session)?", Form: One,
		Own: typeOwn, Flag: "--home-session", Check: checkName,
		Writes: []Target{{HostEnvFile, hostcfg.HomeSessionEnv}},
	}
	if name := strings.ToLower(s.valueOr("host", host.Default)); name != "" {
		home.Options = []Option{{Value: name, Source: "host name", Detail: "The host name in lower case."}}
	}
	s.prefer(&home, HostEnvFile, hostcfg.HomeSessionEnv, "The current name.")

	roots := Question{
		ID: "roots", Tab: "Projects", Prompt: "Where do your projects live?", Form: Many,
		Note: "The panel opens sessions under these and looks for projects three levels down; the home directory is never walked whole.",
		Own:  typePath, Flag: "--projects-root", Check: checkPaths,
		Writes: []Target{{HostEnvFile, hostcfg.ProjectRootsEnv}, {HostEnvFile, "AACP_PROJECT_SCAN"}},
	}
	for i, r := range s.Found.Roots {
		detail := count(r.Projects, "project")
		if r.Opened > 0 {
			detail += fmt.Sprintf(" · claude opened %d of them", r.Opened)
		}
		roots.Options = append(roots.Options, Option{Value: r.Path, Label: f.Short(r.Path), Detail: detail, Source: "found", On: i == 0})
	}
	roots.Options = append(roots.Options, Option{Value: f.Account.Home, Label: "~",
		Detail: "only the home directory itself, not walked deeper", Source: "the home directory", On: len(s.Found.Roots) == 0})
	roots.source = "found"
	if len(s.Found.Roots) == 0 {
		roots.source = "no projects found elsewhere"
	}
	s.preferList(&roots, HostEnvFile, hostcfg.ProjectRootsEnv, ":")

	state := Question{
		ID: "state", Tab: "State", Prompt: "Where does the panel keep its state?", Form: One,
		Options: []Option{{Value: DefaultStateDir, Source: "recommended",
			Detail: "Recommended. The root step creates it for " + f.Account.Name + ", and the collector's unit points there as written."}},
		Own: typeOwn, Flag: "--state-dir", Check: checkPaths,
		Writes: []Target{{HostEnvFile, hostcfg.StateDirEnv}, {DotEnvFile, hostcfg.StateDirEnv}},
	}
	s.prefer(&state, DotEnvFile, hostcfg.StateDirEnv, "The current directory: the panel's state is there.")
	qs := []Question{host, home, roots, state}
	if q, ok := s.moveQuestion(); ok {
		qs = append(qs, q)
	}
	return qs
}

// Graphics tells whether there is a display to open windows on. A terminal
// without a display opens nothing, so the display decides.
func (s *Survey) Graphics() bool { return len(s.Found.Displays) > 0 }

func (s *Survey) windows() []Question {
	locale := Question{
		ID: "locale", Tab: "Locale", Prompt: "Which locale do sessions run in?", Form: One,
		Note: "Sessions start in a clean environment: without a UTF-8 locale non-ASCII text turns into question marks.",
		Flag: "--locale", Own: typeOwn, Writes: []Target{{HostEnvFile, hostcfg.LangEnv}},
	}
	for _, l := range s.Found.Locales {
		locale.Options = append(locale.Options, Option{Value: l.Value, Detail: l.Source, Source: l.Source})
	}
	if v, ok := s.before(HostEnvFile, hostcfg.LangEnv); ok && v == "" {
		s.preferValue(&locale, hostcfg.DefaultLang, "The current setting: empty means "+hostcfg.DefaultLang+".")
	} else {
		s.prefer(&locale, HostEnvFile, hostcfg.LangEnv, "The current setting.")
	}
	if !s.Graphics() {
		return []Question{locale}
	}

	terminal := Question{
		ID: "terminal", Tab: "Terminal", Prompt: "How should the panel open a window to a session?", Form: One,
		Note: "A template of your own takes %s where tmux attach goes.",
		Own:  "Type a template.", Flag: "--terminal", Writes: []Target{{HostEnvFile, "AACP_TERMINAL"}},
	}
	for _, t := range s.Found.Terminals {
		terminal.Options = append(terminal.Options, Option{Value: t.Value, Detail: t.Source, Source: "found on PATH"})
	}
	terminal.Options = append(terminal.Options, Option{
		Value: "", Label: "No windows — sessions live in tmux only", Source: "no terminal found",
		Detail: "The panel still shows every session and its terminal; a window opens by hand, with tmux attach.",
	})
	s.prefer(&terminal, HostEnvFile, "AACP_TERMINAL", "The current template.")
	settleDefault(&terminal)
	// Without windows there is nothing to open on start and no display to
	// open it on; the locale is asked all the same.
	none := s.valueOr("terminal", terminal.Default) == ""

	auto := Question{
		ID: "auto", Tab: "On start", Prompt: "Open a window when a session starts?", Form: One,
		Options: []Option{
			{Value: yes, Label: "Yes", Source: "default", Detail: "A window opens on the display the moment a session starts."},
			{Value: no, Label: "No, only on request", Detail: "A window opens when you ask for one on the panel."},
		},
		Flag: "--window-on-start", Values: []string{yes, no}, Writes: []Target{{HostEnvFile, "AACP_TERMINAL_AUTO"}},
		Moot: none,
	}
	if v, ok := s.before(HostEnvFile, "AACP_TERMINAL_AUTO"); ok {
		was := yes
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "0", "no", "off", "false":
			was = no
		}
		s.preferValue(&auto, was, "")
	}

	display := Question{
		ID: "display", Tab: "Display", Prompt: "Which display do the windows open on?", Form: One,
		Own: typeOwn, Flag: "--display", Writes: []Target{{HostEnvFile, hostcfg.DisplayEnv}},
		Moot: none,
	}
	for _, d := range s.Found.Displays {
		display.Options = append(display.Options, Option{Value: d.Value, Detail: d.Source, Source: d.Source})
	}
	s.prefer(&display, HostEnvFile, hostcfg.DisplayEnv, "The current display.")
	return []Question{terminal, auto, display, locale}
}

// moveLaterEnv keeps, in host.env, that the person chose not to move the
// configuration of an install made before the panel's root: only the
// installer reads it, so the question is asked once.
const moveLaterEnv = "AACP_CONFIG_MOVE"

// moveQuestion is asked of an install whose configuration is at the places
// of layout 0, until it is answered: the move is the person's to choose.
func (s *Survey) moveQuestion() (Question, bool) {
	if s.Facts.Mode == Fresh || s.layout().Marker != "" {
		return Question{}, false
	}
	if _, asked := s.before(HostEnvFile, moveLaterEnv); asked {
		return Question{}, false
	}
	return Question{
		ID: "move", Tab: "Configuration", Prompt: "Move the panel's configuration into ~/.aacpanel?", Form: One,
		Options: []Option{
			{Value: "later", Label: "Not now", Source: "default",
				Detail: "It stays where it is, and every update says how to move it: ./install.sh migrate plan."},
			{Value: yes, Label: "Yes, after this run",
				Detail: "./install.sh migrate apply runs after the steps; migrate rollback undoes it until migrate finish."},
		},
		Default: "later", DefaultInPlain: true, Flag: "--move-config", Values: []string{yes, "later"},
		Writes: []Target{{HostEnvFile, moveLaterEnv}},
	}, true
}

// moveReminder is the line of the report of a run that leaves the
// configuration at the places of layout 0.
func (in *Install) moveReminder() string {
	if in.layout().Marker != "" || in.S.valueOr("move", "") == yes {
		return ""
	}
	return "The configuration is at its old places: ./install.sh migrate plan shows its move into ~/.aacpanel."
}

func (s *Survey) kit() []Question {
	q := Question{
		ID: "kit", Tab: "Kit", Prompt: "What goes into this install?", Form: Many,
		Note: "Space checks a part, Enter takes the list as it stands.",
		Flag: "--kit", Writes: []Target{{File: "kit"}},
	}
	for _, p := range Kit {
		q.Options = append(q.Options, Option{Value: p.ID, Label: p.Label, Detail: p.Detail, Group: p.Group,
			Locked: p.Group == GroupAlways, On: p.Group == GroupAlways || p.Group == GroupQuiet, Source: "suggested"})
	}
	if s.was.kit != nil {
		s.preferParts(&q, s.was.kit)
	}
	q.Default = picked(q)
	return []Question{q}
}

// kitFlag reads --kit: a list names the whole kit, and +part,-part changes
// the suggested one. The parts that are always in stay in either way.
func kitFlag(raw, suggested string) (string, error) {
	on := map[string]bool{}
	relative := raw != "" && (raw[0] == '+' || raw[0] == '-')
	if relative {
		for _, p := range split(suggested) {
			on[p] = true
		}
	}
	for _, item := range split(raw) {
		name, drop := strings.TrimPrefix(item, "+"), strings.HasPrefix(item, "-")
		name = strings.TrimPrefix(name, "-")
		if !isPart(name) {
			var ids []string
			for _, p := range Kit {
				ids = append(ids, p.ID)
			}
			return "", fmt.Errorf("--kit knows %s, not %q", strings.Join(ids, ", "), name)
		}
		on[name] = !drop
	}
	var out []string
	for _, p := range Kit {
		if on[p.ID] || p.Group == GroupAlways {
			out = append(out, p.ID)
		}
	}
	return strings.Join(out, ","), nil
}

func isPart(id string) bool {
	for _, p := range Kit {
		if p.ID == id {
			return true
		}
	}
	return false
}

// Has tells whether the kit answered so far holds the part.
func (s *Survey) Has(part string) bool {
	for _, p := range split(s.valueOr("kit", "")) {
		if p == part {
			return true
		}
	}
	return false
}

// PasskeyHome is where passkeys live: the address of the main listener. The
// other ways in have listeners of their own that hand the sign-in over to
// it, so there is one passkey address, and the kit decides it: the way in
// that holds the passkeys, or this machine when none does.
func (s *Survey) PasskeyHome() (host, why string) {
	for _, p := range parts {
		if host, why, ok := p.passkeys(s); ok {
			return host, why
		}
	}
	return "localhost", "only this machine signs in with a passkey"
}

// passkeysHeld tells whether a way in of the kit holds the passkeys.
func (s *Survey) passkeysHeld() bool {
	return slices.ContainsFunc(parts, func(p part) bool { _, _, ok := p.passkeys(s); return ok })
}

// passkeyWas is the passkey address an earlier install set, and whether it
// set one.
func (s *Survey) passkeyWas() (string, bool) {
	v, ok := s.before(DotEnvFile, "AACP_RP_ID")
	return strings.TrimSpace(v), ok && strings.TrimSpace(v) != ""
}

// passkeyMoves tells whether this run moves the passkeys to another address,
// which voids every one of them. A tailnet name is known only once the node
// signs in, so a tailnet address stays when the node keeps its name.
func (s *Survey) passkeyMoves() (from, to string, moves bool) {
	from, ok := s.passkeyWas()
	if !ok {
		return "", "", false
	}
	to, _ = s.PasskeyHome()
	if strings.HasSuffix(to, ".<tailnet>.ts.net") && strings.HasSuffix(from, ".ts.net") {
		node := strings.TrimSuffix(to, ".<tailnet>.ts.net")
		return from, to, !strings.HasPrefix(from, node+".")
	}
	return from, to, from != to
}

func (s *Survey) access() []Question {
	f := s.Facts
	var qs []Question
	for _, p := range parts {
		qs = append(qs, p.questions(s)...)
	}
	if len(qs) == 0 {
		return nil
	}
	// The move of the passkeys is asked in the block that makes it, so it
	// stands there from the start and shows once an answer above moves them.
	if _, was := s.passkeyWas(); was {
		from, to, moves := s.passkeyMoves()
		qs = append(qs, Question{
			ID: "passkey", Tab: "Passkeys", Form: Line, Required: true, Moot: !moves,
			Prompt: "Changing the passkey domain from " + from + " to " + to + " voids every enrolled passkey; devices enroll again with a code. Type " + to + " to go on.",
			Note:   "Esc goes back: leaving the kit as it was keeps the passkeys.",
			Flag:   "--passkey-home", Writes: []Target{{DotEnvFile, "AACP_RP_ID"}, {DotEnvFile, "AACP_RP_ORIGINS"}},
			Check: func(v string) error {
				if v != to {
					return fmt.Errorf("type %s to move the passkeys there", to)
				}
				return nil
			},
		})
	}
	if s.LANOnly() {
		token := Question{
			ID: "token", Tab: "Phone sign-in", Prompt: "How does a phone sign in over the home network?", Form: One,
			Note: "Without a domain or Tailscale, passkeys live at localhost: the home-network address hands a sign-in over to this machine, which a phone cannot open.",
			Options: []Option{
				{Value: yes, Label: "With a token (Recommended)", Source: "recommended",
					Detail: "A token made once on this machine goes into .env as AACP_TOKEN, and the sign-in screen takes it. Keep it like a password: it lets its holder in as a passkey does."},
				{Value: no, Label: "No token — only this machine signs in",
					Detail: "A phone reaches the address and stops at the sign-in until a domain or Tailscale is added."},
			},
			Flag: "--lan-token", Values: []string{yes, no}, Default: yes, Writes: []Target{{DotEnvFile, "AACP_TOKEN"}},
		}
		if v, ok := s.before(DotEnvFile, "AACP_TOKEN"); ok {
			was := no
			if strings.TrimSpace(v) != "" {
				was = yes
			}
			s.preferValue(&token, was, "")
		}
		qs = append(qs, token)
	}
	term := Question{
		ID: "term", Tab: "Terminal", Prompt: "Terminal of live sessions from other devices?", Form: One,
		Options: []Option{
			{Value: no, Label: "No — local panel only (Recommended)", Source: "recommended",
				Detail: "The live terminal opens only on the panel of this machine."},
			{Value: yes, Label: "Yes — behind a passkey",
				Detail: "Raw input into a live session, past the confirmation gate: whoever holds a passkey of the panel gets a shell as " + f.Account.Name + " here, from wherever the panel is reachable. The journal keeps the connection, not the keys typed."},
		},
		Flag: "--term-public", Values: []string{yes, no}, Writes: []Target{{DotEnvFile, "AACP_TERM_PUBLIC"}},
	}
	term.Default = no
	if v, ok := s.before(DotEnvFile, "AACP_TERM_PUBLIC"); ok {
		was := no
		if strings.TrimSpace(v) == "1" {
			was = yes
		}
		s.preferValue(&term, was, "")
	}
	return append(qs, term)
}

// LANOnly tells whether the kit has ways in besides this machine and none
// of them holds the passkeys — the home network alone: its listener then
// hands a sign-in over to localhost, where the passkeys live, and a phone
// has no way to sign in but a token.
func (s *Survey) LANOnly() bool {
	return len(s.legs()) > 0 && !s.passkeysHeld()
}

func (s *Survey) tune() []Question {
	return []Question{{
		ID: "tune", Prompt: "Tune more settings?", Form: One,
		Options: []Option{
			{Value: no, Label: "No — defaults", Source: "default",
				Detail: "Cores for sessions, probes of local services, the contact for pushes and the length of a sign-in keep their defaults."},
			{Value: yes, Label: "Yes", Detail: "Four more questions."},
		},
		Flag: "--more", Values: []string{yes, no}, Default: no,
	}}
}

// tuneFlags are the flags of block F: any of them answers "Tune more
// settings?" with yes.
var tuneFlags = []string{"--cores", "--probe", "--push-contact", "--login-life"}

func (s *Survey) cores() Question {
	q := Question{
		ID: "cores", Tab: "Cores", Prompt: "Which cores should sessions run on?", Form: One,
		Options: []Option{{Value: "", Label: "No binding — the system picks the cores", Source: "default"}},
		Own:     "Type the cores.", Flag: "--cores", DefaultInPlain: true,
		Writes: []Target{{HostEnvFile, hostcfg.CoresEnv}},
		Check: func(v string) error {
			_, err := hostcfg.ValidateCores(v, s.Found.PresentCores)
			return err
		},
	}
	if v := s.Found.EfficiencyCores; v != "" {
		q.Options = append(q.Options, Option{Value: v, Label: "The efficiency cores of this machine (" + v + ")", Source: "the kernel"})
	}
	if v, ok := s.before(HostEnvFile, hostcfg.CoresEnv); ok {
		if err := q.Check(v); err != nil {
			q.Note = "Current setting: " + err.Error() + "."
		} else {
			s.preferValue(&q, v, "The current setting.")
		}
	}
	// A machine may have no efficiency cores, and a saved binding is still
	// a choice to make: Enter always leaves placement to the system.
	q.chosen, q.Default, q.source = true, "", "default"
	return q
}

func (s *Survey) more() []Question {
	probes := Question{
		ID: "probes", Tab: "Probes", Prompt: "Which local services should the Machine screen probe?", Form: Many,
		Note: "Listening ports found with ss; the panel's own are left out.",
		Own:  "Type name=host:port.", Flag: "--probe", Check: checkProbes,
		Writes: []Target{{HostEnvFile, "AACP_PROBE_PORTS"}},
	}
	for _, p := range s.Found.Ports {
		probes.Options = append(probes.Options, Option{Value: p.Value, Detail: p.Source, Source: "found with ss"})
	}
	probes.source = "default"
	s.preferList(&probes, HostEnvFile, "AACP_PROBE_PORTS", ",")

	push := Question{
		ID: "push", Tab: "Push contact", Prompt: "Contact for push services?", Form: One,
		Own: typeOwn, Flag: "--push-contact", Writes: []Target{{DotEnvFile, "AACP_PUSH_CONTACT"}},
	}
	if s.Found.Email != "" {
		push.Options = append(push.Options, Option{Value: "mailto:" + s.Found.Email, Source: "git config user.email",
			Detail: "From git config user.email. A push service writes here when pushes misbehave."})
	}
	push.Options = append(push.Options, Option{Value: "", Label: "Leave it to the panel", Source: "the panel's default",
		Detail: "The panel names its passkey address: https://<passkey domain>."})
	s.prefer(&push, DotEnvFile, "AACP_PUSH_CONTACT", "The current contact.")

	life := Question{
		ID: "life", Tab: "Sign-in", Prompt: "How long does a sign-in last?", Form: One,
		Options: []Option{
			{Value: defaultIdle + "/" + defaultMax, Label: defaultIdle + " idle · 30 days at most", Source: "the panel's default",
				Detail: "The defaults of the compose file."},
			{Value: "30m/12h", Label: "30m idle · 12h at most", Detail: "For a panel reached from outside the home."},
		},
		Own: "Type idle/max, like 1h/24h.", Flag: "--login-life", Check: checkLife,
		Writes: []Target{{DotEnvFile, "AACP_SESSION_IDLE"}, {DotEnvFile, "AACP_SESSION_MAX"}},
	}
	idle, iok := s.before(DotEnvFile, "AACP_SESSION_IDLE")
	max, mok := s.before(DotEnvFile, "AACP_SESSION_MAX")
	if iok || mok {
		if idle == "" {
			idle = defaultIdle
		}
		if max == "" {
			max = defaultMax
		}
		s.preferValue(&life, idle+"/"+max, "The current setting.")
	}
	return []Question{s.cores(), probes, push, life}
}

func (s *Survey) mapQuestions() []Question {
	if s.keep == "yes" || s.keep == "access" {
		return nil
	}
	var qs []Question
	accounts := split(s.valueOr("accounts", ""))
	for n, dir := range accounts {
		tab := "Contour"
		if len(accounts) > 1 {
			tab = fmt.Sprintf("Contour %d", n+1)
		}
		qs = append(qs, Question{
			ID: "contour:" + dir, Tab: tab, Prompt: "Name of the contour for " + s.Facts.Short(dir) + "?", Form: One, For: dir,
			Options: []Option{{Value: contourName(dir, s.Facts.Account.Home), Source: "the account's directory",
				Detail: "A contour gathers the sessions of one account on the Profiles screen."}},
			Own: typeOwn, Flag: "--contour", Check: checkName, Writes: []Target{{File: "map", Key: "contour"}},
		})
	}
	group := Question{
		ID: "group", Tab: "Group", Prompt: "Create a group for your projects?", Form: One,
		Options: []Option{
			{Value: "Projects", Source: "suggested", Detail: "The first group of the contour; more come on the Profiles screen."},
			{Value: "", Label: "Skip", Detail: "No group now, and no projects in it."},
		},
		Own: typeOwn, Flag: "--group", Writes: []Target{{File: "map", Key: "group"}},
	}
	group.Default = "Projects"
	qs = append(qs, group)
	name := s.valueOr("group", group.Default)
	projects := Question{
		ID: "projects", Tab: "Projects", Prompt: fmt.Sprintf("Which projects go into the group %q?", name), Form: Many,
		Own: typePath, Skip: "Skip — add projects on the Profiles screen later", Flag: "--project", Check: checkPaths,
		Writes: []Target{{File: "map", Key: "projects"}},
		Moot:   name == "",
	}
	for _, p := range s.projects() {
		projects.Options = append(projects.Options, Option{Value: p.Path, Label: s.Facts.Short(p.Path),
			Detail: s.projectDetail(p), Source: "found", On: !p.Opened.IsZero() && s.now.Sub(p.Opened) < recent})
	}
	projects.source = "claude opened them lately"
	return append(qs, projects)
}

// recent is how lately claude has to have opened a project for the map to
// check it for the person.
const recent = 14 * 24 * time.Hour

// contourName is the suggested name of the contour of an account: the
// personal one for ~/.claude, the rest by their directory. A codex home of
// that name pairs with the account, so the rule is the one of package
// contours.
func contourName(dir, home string) string {
	name := contours.SuggestedName(dir, home)
	if checkName(name) != nil {
		return "contour"
	}
	return name
}

func (s *Survey) projectDetail(p ProjectDir) string {
	var parts []string
	if p.Git {
		parts = append(parts, "git")
	}
	if !p.Opened.IsZero() {
		parts = append(parts, "claude opened it "+ago(s.now.Sub(p.Opened)))
	}
	return strings.Join(parts, " · ")
}

func ago(d time.Duration) string {
	days := int(d / (24 * time.Hour))
	switch {
	case days <= 0:
		return "today"
	case days == 1:
		return "yesterday"
	}
	return fmt.Sprintf("%d days ago", days)
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// picked is the checked values of a Many question, joined by commas.
func picked(q Question) string {
	var out []string
	for _, o := range q.Options {
		if o.On || o.Locked {
			out = append(out, o.Value)
		}
	}
	return strings.Join(out, ",")
}

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}
