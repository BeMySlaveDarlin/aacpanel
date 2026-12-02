package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
)

var now = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

// desktop is healthy() with a display, a terminal, a locale of its own, one
// account claude is signed in to and two repositories under ~/code, one of
// them opened by claude two days ago.
func desktop() *fake {
	m := healthy()
	m.Vars["LANG"] = "en_US.UTF-8"
	m.Files["/proc/sys/kernel/hostname"] = "lab.example.org\n"
	m.Files[home+"/.claude/.credentials.json"] = "{}"
	m.Files[home+"/code/shop/.git/HEAD"] = "ref: refs/heads/main\n"
	m.Files[home+"/code/landing/.git/HEAD"] = "ref: refs/heads/main\n"
	m.Stats["/tmp/.X11-unix/X0"] = Stat{Mode: fs.ModeSocket | 0o777}
	m.Stats[home+"/.claude/projects/-home-u-code-shop"] = Stat{Mode: fs.ModeDir | 0o700, Mod: now.Add(-50 * time.Hour)}
	m.Path["konsole"] = "/usr/bin/konsole"
	m.Cmds[key("systemctl", "--user", "show-environment")] = ok("DISPLAY=:0\nLANG=en_US.UTF-8\n")
	m.Cmds[key("locale", "-a")] = ok("C\nC.utf8\nen_US.utf8\nPOSIX\n")
	m.Cmds[key("ip", "-4", "-o", "addr")] = ok("1: lo    inet 127.0.0.1/8 scope host lo\n" +
		"2: enp3s0    inet 192.168.1.20/24 brd 192.168.1.255 scope global enp3s0\n" +
		"3: docker0    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\n")
	m.Cmds[key("git", "-C", clone, "config", "user.email")] = ok("u@example.org\n")
	return m
}

func survey(m *fake, r *Run) *Survey {
	return NewSurvey(m, Inspect(m, clone), r, now)
}

// ids are the questions of a block, the moot ones marked.
func ids(qs []Question) []string {
	var out []string
	for _, q := range qs {
		if q.Moot {
			out = append(out, "("+q.ID+")")
			continue
		}
		out = append(out, q.ID)
	}
	return out
}

func find(t *testing.T, s *Survey, b BlockID, id string) Question {
	t.Helper()
	for _, q := range s.Questions(b) {
		if q.ID == id {
			return q
		}
	}
	t.Fatalf("block %s has no question %q: %v", b, id, ids(s.Questions(b)))
	return Question{}
}

// answerAll takes every suggested answer, block by block, and fails on a
// question left to ask.
func answerAll(t *testing.T, s *Survey) {
	t.Helper()
	for _, b := range Blocks {
		open, err := s.Settle(b)
		if err != nil || len(open) > 0 {
			t.Fatalf("block %s: %v, left to ask %v", b, err, ids(open))
		}
	}
}

func TestTheQuestionsOfAFreshDesktop(t *testing.T) {
	s := survey(desktop(), &Run{Yes: true})
	answerAll(t, s)
	for _, c := range []struct{ id, value, source string }{
		{"host", "lab", "hostname"},
		{"home", "lab", "host name"},
		{"roots", home + "/code", "found"},
		{"state", DefaultStateDir, "recommended"},
		{"terminal", "konsole", "found on PATH"},
		{"auto", yes, "default"},
		{"display", ":0", "from the user manager"},
		{"locale", "en_US.UTF-8", "$LANG, and in locale -a"},
		{"claude", home + "/.local/bin/claude", "command -v claude"},
		{"accounts", home + "/.claude", "found"},
		{"transport", "stream", "recommended"},
		{"kit", "relay,limits,tools,copies,nudge,restart,stamp", "suggested"},
		{"tune", no, "default"},
		{"push", "mailto:u@example.org", "git config user.email"},
		{"life", "24h/720h", "the panel's default"},
		{"contour:" + home + "/.claude", contours.Personal, "the account's directory"},
		{"group", "Projects", "suggested"},
		{"projects", home + "/code/shop", "claude opened them lately"},
	} {
		g, ok := s.Value(c.id)
		if !ok || g.Value != c.value || g.Source != c.source {
			t.Errorf("%s: %+v (answered %v), want %q from %q", c.id, g, ok, c.value, c.source)
		}
	}
	for _, id := range []string{"tskey", "lanaddr", "domain", "term", "passkey", "login:" + home + "/.claude"} {
		if g, ok := s.Value(id); ok {
			t.Errorf("%s was answered on a machine that does not ask it: %+v", id, g)
		}
	}
	if got := ids(s.Questions(BlockB)); !slices.Equal(got, []string{"terminal", "auto", "display", "locale"}) {
		t.Errorf("block B asks %v", got)
	}
}

func TestCodexCommandComesFromTheMachineAndKeepsTheSavedChoice(t *testing.T) {
	standalone := home + "/.codex/packages/standalone/current/bin/codex"
	local := home + "/.local/bin/codex"
	for _, c := range []struct {
		name, saved, env, path, flag, want, source string
		native, shim                               bool
	}{
		{name: "standalone", native: true, shim: true, want: standalone, source: "the native installer"},
		{name: "local link", shim: true, want: local, source: "the native installer"},
		{name: "PATH", native: true, shim: true, path: "/opt/bin/codex", want: "/opt/bin/codex", source: "command -v codex"},
		{name: "environment", native: true, path: "/opt/bin/codex", env: "/opt/env/codex", want: "/opt/env/codex", source: "$AACP_CODEX"},
		{name: "saved", native: true, path: "/opt/bin/codex", env: "/opt/env/codex", saved: "/opt/saved/codex", want: "/opt/saved/codex", source: "current setting"},
		{name: "empty saved", native: true, saved: " ", want: standalone, source: "the native installer"},
		{name: "flag", native: true, saved: "/opt/saved/codex", flag: "~/bin/my-codex", want: home + "/bin/my-codex", source: "flag"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := desktop()
			if c.native {
				m.Stats[standalone] = Stat{Mode: 0o755}
			}
			if c.shim {
				m.Stats[local] = Stat{Mode: 0o755}
			}
			if c.path != "" {
				m.Path["codex"] = c.path
			}
			m.Vars["AACP_CODEX"] = c.env
			if c.saved != "" {
				m.Files[DefaultStateDir+"/host.env"] = "AACP_CODEX=" + c.saved + "\n"
			}
			r := &Run{Yes: true, Answers: map[string]string{}}
			if c.flag != "" {
				r.Answers["--codex"] = c.flag
			}
			s := survey(m, r)
			answerAll(t, s)
			g, ok := s.Value("codex")
			if !ok || g.Value != c.want || g.Source != c.source {
				t.Fatalf("codex = %+v, answered %v; want %s from %s", g, ok, c.want, c.source)
			}
			if !slices.Contains(s.HostEnv(), Var{Key: "AACP_CODEX", Value: c.want}) {
				t.Fatalf("host.env does not carry %s", c.want)
			}
			if !strings.Contains(planText(s), "codex "+s.Facts.Short(c.want)+" ("+c.source+")") {
				t.Fatalf("the plan does not name codex: %s", planText(s))
			}
			s.Clear(BlockX)
			if _, ok := s.Value("codex"); ok {
				t.Fatal("reviewing the codex block kept its old answer")
			}
		})
	}
}

// TestCodexIsAskedOnlyWhenChosen: a machine without a program of codex does
// not suggest it, whatever homes it has, and asks nothing of it; chosen,
// codex is installed where OpenAI's script links it, and its homes are
// asked.
func TestCodexIsAskedOnlyWhenChosen(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(*fake)
		homes string
	}{
		{"absent", func(*fake) {}, home + "/.codex"},
		{"not executable", func(m *fake) { m.Stats[home+"/.local/bin/codex"] = Stat{Mode: 0o644} }, home + "/.codex"},
		{"directory", func(m *fake) { m.Stats[home+"/.local/bin/codex"] = Stat{Mode: fs.ModeDir | 0o755} }, home + "/.codex"},
		{"personal home", func(m *fake) { m.Stats[home+"/.codex"] = Stat{Mode: fs.ModeDir | 0o700} }, home + "/.codex"},
		{"configured home", func(m *fake) {
			m.Files[DefaultStateDir+"/host.env"] = contours.CodexHomesEnv + "=/srv/codex-work\n"
			m.Stats["/srv/codex-work"] = Stat{Mode: fs.ModeDir | 0o700}
		}, "/srv/codex-work"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := desktop()
			c.set(m)
			s := survey(m, &Run{Yes: true})
			answerAll(t, s)
			if got := ids(s.Questions(BlockX)); len(got) > 0 {
				t.Fatalf("codex not chosen asks %v", got)
			}
			if _, ok := s.Value("codex"); ok || strings.Contains(planText(s), "codex ") {
				t.Fatal("a machine without codex answered its question")
			}
			for _, v := range s.HostEnv() {
				if v.Key == "AACP_CODEX" {
					t.Fatal("a machine without codex writes its command")
				}
			}

			s = survey(m, &Run{Yes: true, Answers: map[string]string{"--agents": "claude,codex"}})
			answerAll(t, s)
			if g, _ := s.Value("pkg:codex"); g.Value != yes {
				t.Fatalf("codex chosen and missing is not installed: %+v", g)
			}
			qs := s.Questions(BlockX)
			if got := ids(qs); !slices.Equal(got, []string{"codex", "codexhomes"}) {
				t.Fatalf("codex chosen asks %v", got)
			}
			if qs[0].Default != NativeCodex(home) || qs[1].Default != c.homes {
				t.Fatalf("codex chosen suggests %q in %q", qs[0].Default, qs[1].Default)
			}
		})
	}
}

// The homes of codex the panel watches are asked with codex: the ones
// host.env lists, or codex's own, and the answer goes into host.env. A home
// codex has not made yet is watched all the same and gets nothing: the plan
// and the end of the run say what makes it.
func TestTheCodexHomesAreAskedAndWritten(t *testing.T) {
	for _, c := range []struct {
		name, saved, flag string
		dirs              []string
		want              string
		missing           []string
	}{
		{name: "codex's own", dirs: []string{home + "/.codex"}, want: home + "/.codex"},
		{name: "codex's own, not made yet", want: home + "/.codex",
			missing: []string{"the codex home ~/.codex is not there yet and gets no hooks or tools: start codex once"}},
		{name: "saved", saved: "/srv/codex-work:~/.codex-profiles/later", dirs: []string{"/srv/codex-work"},
			want:    "/srv/codex-work," + home + "/.codex-profiles/later",
			missing: []string{"start CODEX_HOME=~/.codex-profiles/later codex once"}},
		{name: "flag", saved: "/srv/codex-work", flag: "~/.codex,/srv/codex-work", dirs: []string{"/srv/codex-work", home + "/.codex"},
			want: home + "/.codex,/srv/codex-work"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := desktop()
			m.Path["codex"] = "/usr/bin/codex"
			for _, d := range c.dirs {
				m.Stats[d] = Stat{Mode: fs.ModeDir | 0o700}
			}
			if c.saved != "" {
				m.Files[DefaultStateDir+"/host.env"] = contours.CodexHomesEnv + "=" + c.saved + "\n"
			}
			r := &Run{Yes: true, Answers: map[string]string{}}
			if c.flag != "" {
				r.Answers["--codex-home"] = c.flag
			}
			s := survey(m, r)
			answerAll(t, s)
			if g, _ := s.Value("codexhomes"); g.Value != c.want {
				t.Fatalf("the homes are %q, want %q", g.Value, c.want)
			}
			if want := strings.ReplaceAll(c.want, ",", ":"); !slices.Contains(s.HostEnv(), Var{Key: contours.CodexHomesEnv, Value: want}) {
				t.Errorf("host.env does not carry %s", want)
			}
			there := s.codexHomes()
			for _, d := range split(c.want) {
				if slices.Contains(there, d) != slices.Contains(c.dirs, d) {
					t.Errorf("%s is wired: %v", d, slices.Contains(there, d))
				}
			}
			mind := strings.Join(s.Mind(), "\n")
			for _, want := range c.missing {
				if !strings.Contains(mind, want) || !strings.Contains(planText(s), want) {
					t.Errorf("the plan and the end of the run do not say %q:\n%s", want, planText(s))
				}
			}
			if len(c.missing) == 0 && strings.Contains(mind, "codex home") {
				t.Errorf("a home in place is said to be missing: %s", mind)
			}
		})
	}
}

// TestWithoutADisplayOnlyTheLocaleIsAsked: the windows need a display, the
// locale is asked all the same.
func TestWithoutADisplayOnlyTheLocaleIsAsked(t *testing.T) {
	m := desktop()
	delete(m.Stats, "/tmp/.X11-unix/X0")
	delete(m.Cmds, key("systemctl", "--user", "show-environment"))
	s := survey(m, &Run{Yes: true})
	if got := ids(s.Questions(BlockB)); !slices.Equal(got, []string{"locale"}) {
		t.Errorf("block B without a display asks %v", got)
	}
	answerAll(t, s)
	if plan := planText(s); !strings.Contains(plan, "no windows: sessions live in tmux only (no display found)") {
		t.Errorf("the plan does not say why there are no windows:\n%s", plan)
	}
}

func planText(s *Survey) string {
	var b strings.Builder
	for _, r := range s.Plan() {
		b.WriteString(r.Text + " " + r.Tag + "\n")
	}
	return b.String()
}

// TestNoWindowsMakesTheWindowQuestionsMoot: the question of windows on start
// and of the display stay in the block, hidden and unanswered.
func TestNoWindowsMakesTheWindowQuestionsMoot(t *testing.T) {
	s := survey(desktop(), &Run{Yes: true, Answers: map[string]string{"--terminal": ""}})
	if _, err := s.Settle(BlockB); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Questions(BlockB)); !slices.Equal(got, []string{"terminal", "(auto)", "(display)", "locale"}) {
		t.Errorf("block B with no windows: %v", got)
	}
	if g, ok := s.Value("terminal"); !ok || g.Value != "" || g.Source != "flag" {
		t.Errorf("no windows is an answer: %+v %v", g, ok)
	}
	for _, id := range []string{"auto", "display"} {
		if _, ok := s.Value(id); ok {
			t.Errorf("the moot %s was answered", id)
		}
	}
}

// TestTheCursorStandsOnTheEarlierAnswerOnlyWhenItsKeyIsThere: a key an
// earlier install wrote is its answer, empty or not; a key it did not write
// leaves the question to what the machine suggests.
func TestTheCursorStandsOnTheEarlierAnswerOnlyWhenItsKeyIsThere(t *testing.T) {
	for _, c := range []struct {
		name, hostEnv    string
		terminal, source string
		host             string
	}{
		{"no key", "AACP_REPO=" + clone + "\n#AACP_TERMINAL=konsole\n", "konsole", "found on PATH", "lab"},
		{"an empty key", "AACP_REPO=" + clone + "\nAACP_TERMINAL=\n", "", "current setting", "lab"},
		{"a key", "AACP_REPO=" + clone + "\nAACP_TERMINAL=xterm -e\nAACP_HOST=LAB\n", "xterm -e", "current setting", "LAB"},
	} {
		m := desktop()
		m.Files[DefaultStateDir+"/host.env"] = c.hostEnv
		s := survey(m, &Run{})
		if !s.Earlier() {
			t.Fatalf("%s: host.env is there, and the survey sees no earlier install", c.name)
		}
		q := find(t, s, BlockB, "terminal")
		if q.Default != c.terminal || s.defaultSource(q) != c.source {
			t.Errorf("%s: the cursor of the terminal is on %q from %q, want %q from %q", c.name, q.Default, s.defaultSource(q), c.terminal, c.source)
		}
		if q := find(t, s, BlockA, "host"); q.Default != c.host {
			t.Errorf("%s: the cursor of the host is on %q, want %q", c.name, q.Default, c.host)
		}
	}
}

// TestEveryQuestionHasAFlag walks a machine that asks every question there
// is and holds that each has a flag the command line knows, and that no
// flag stands for a question that is gone.
func TestEveryQuestionHasAFlag(t *testing.T) {
	m := desktop()
	noClaude(m)
	for _, name := range []string{"tmux", "docker"} {
		delete(m.Path, name)
	}
	m.Files[home+"/.claude-work/settings.json"] = "{}"
	m.Files[DefaultStateDir+"/host.env"] = "AACP_REPO=" + clone + "\n"
	m.Files[clone+"/.env"] = "AACP_RP_ID=old.example.org\nAACP_DB_PASSWORD=x\n"
	r := &Run{Answers: map[string]string{
		"--kit": "+tailscale,+lan,+domain", "--more": yes, "--domain": "panel.example.org",
		"--account": home + "/.claude," + home + "/.claude-work", "--agents": "claude,codex,agy",
	}}
	s := survey(m, r)
	s.Keep(Given{Value: "review"})
	used := map[string]bool{"--keep": true}
	check := func(q Question) {
		if q.Flag == "" {
			t.Errorf("%s (%q) has no flag: a run without a terminal cannot answer it", q.ID, q.Prompt)
			return
		}
		if !slices.ContainsFunc(Flags, func(f Flag) bool { return f.Name == q.Flag }) {
			t.Errorf("%s answers to %s, which the command line does not know", q.ID, q.Flag)
		}
		used[q.Flag] = true
	}
	check(s.KeepQuestion())
	check((&Install{S: s, M: m}).SessionQuestion())
	for _, b := range Blocks {
		qs, _ := s.Settle(b)
		for _, q := range s.Questions(b) {
			check(q)
		}
		for _, q := range qs {
			s.Set(q, q.Default, "test")
		}
	}
	for _, id := range []string{"agents", "pkg:tmux", "pkg:claude", "pkg:codex", "pkg:agy", "agy", "agyhomes", "pkg:docker", "login:" + home + "/.claude-work",
		"codexhomes", "tskey", "lancert", "domain", "bind", "passkey", "term", "probes", "contour:" + home + "/.claude-work", "projects"} {
		if _, ok := s.given[id]; !ok {
			t.Errorf("the walk never met %s: the test no longer covers every question", id)
		}
	}
	// The token of a phone is asked only where the home network is the one
	// way in besides this machine.
	lan := survey(desktop(), &Run{Yes: true, Answers: map[string]string{"--kit": "+lan"}})
	answerAll(t, lan)
	check(find(t, lan, BlockD, "token"))
	for _, q := range lan.tlsQuestions() {
		check(q)
	}
	for _, f := range Flags {
		if !used[f.Name] && f.Name != "--install-compose" {
			t.Errorf("%s answers no question", f.Name)
		}
	}
}

// TestYesAsksNothing: with --yes a fresh machine and an earlier install
// alike go through without one question.
func TestYesAsksNothing(t *testing.T) {
	m := desktop()
	delete(m.Path, "tmux")
	answerAll(t, survey(m, &Run{Yes: true}))

	m = desktop()
	m.Files[DefaultStateDir+"/host.env"] = "AACP_REPO=" + clone + "\nAACP_HOST=LAB\n"
	s := survey(m, &Run{Yes: true})
	g, err := s.Answer(s.KeepQuestion())
	if err != nil || g.Value != "yes" {
		t.Fatalf("keep under --yes: %+v %v", g, err)
	}
	s.Keep(g)
	answerAll(t, s)
	if v, _ := s.Value("host"); v.Value != "LAB" {
		t.Errorf("keeping the settings changed the host to %+v", v)
	}
}

// TestAPlainRunStopsAtTheFirstQuestion names the flag that answers it.
func TestAPlainRunStopsAtTheFirstQuestion(t *testing.T) {
	s := survey(desktop(), &Run{})
	open, err := s.Settle(BlockA)
	if err != nil || len(open) != 4 {
		t.Fatalf("block A left %v to ask, error %v", ids(open), err)
	}
	if got := Unasked(open[0]).Error(); got != `stop: no terminal to ask "What does the panel call this machine?"; pass --host <value> or --yes` {
		t.Errorf("the stop says %q", got)
	}
}

// TestTheWaysInAskOnlyWhatIsChecked: block D has the questions of the legs
// the kit checked, and none of the others.
func TestTheWaysInAskOnlyWhatIsChecked(t *testing.T) {
	for _, c := range []struct {
		kit  string
		want []string
	}{
		{"", nil},
		{"+lan", []string{"lanaddr", "lancert", "(tlsdomain)", "(tlsemail)", "(tlsstate)", "(tlsprovider)", "(tlszone)", "(tlstoken)", "(tlshook)", "token", "term"}},
		{"+tailscale", []string{"tskey", "tsname", "term"}},
		{"+domain", []string{"domain", "bind", "term"}},
		{"+tailscale,+lan,+domain", []string{"tskey", "tsname", "lanaddr", "lancert", "(tlsdomain)", "(tlsemail)", "(tlsstate)", "(tlsprovider)", "(tlszone)", "(tlstoken)", "(tlshook)", "domain", "bind", "term"}},
	} {
		r := &Run{Yes: true, Answers: map[string]string{}}
		if c.kit != "" {
			r.Answers["--kit"] = c.kit
		}
		s := survey(desktop(), r)
		if _, err := s.Settle(BlockK); err != nil {
			t.Fatal(err)
		}
		if got := ids(s.Questions(BlockD)); !slices.Equal(got, c.want) {
			t.Errorf("kit %q: block D asks %v, want %v", c.kit, got, c.want)
		}
	}
}

func TestTheKitFlag(t *testing.T) {
	suggested := "relay,limits,tools,copies,nudge,restart"
	for _, c := range []struct{ raw, want, err string }{
		{"+stamp,-copies", "relay,limits,tools,nudge,restart,stamp", ""},
		{"+background", suggested + ",background", ""},
		{"gc,lan", "relay,limits,tools,gc,lan", ""},
		{"-relay", suggested, ""},
		{"+wings", "", `--kit knows`},
	} {
		got, err := kitFlag(c.raw, suggested)
		if got != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("--kit %s: %q, %v", c.raw, got, err)
		}
	}
}

// TestNoToAPrerequisiteStops with the command that installs it by hand; yes
// puts it into the root step.
func TestNoToAPrerequisiteStops(t *testing.T) {
	m := desktop()
	delete(m.Path, "tmux")
	s := survey(m, &Run{Answers: map[string]string{"--install-tmux": no}})
	_, err := s.Settle(BlockP)
	if err == nil || err.Error() != "stop: tmux is needed: sessions live in it, and without it the executor turns off every action on sessions. sudo apt install tmux, then run again." {
		t.Errorf("no to tmux: %v", err)
	}
	s = survey(m, &Run{Yes: true})
	answerAll(t, s)
	if plan := planText(s); !strings.Contains(plan, "apt install tmux new") {
		t.Errorf("yes to tmux leaves it out of the root step:\n%s", plan)
	}
}

// TestPasskeysMoveOnlyByConsent: a new domain moves the passkeys off the
// address an earlier install gave them, which voids them all, so the move
// takes the domain typed again — or --passkey-home under --yes.
func TestPasskeysMoveOnlyByConsent(t *testing.T) {
	m := desktop()
	m.Files[DefaultStateDir+"/host.env"] = "AACP_REPO=" + clone + "\n"
	m.Files[clone+"/.env"] = "AACP_RP_ID=old.example.org\nAACP_DB_PASSWORD=x\n"
	base := map[string]string{"--keep": "access", "--kit": "+domain", "--domain": "new.example.org"}
	with := func(extra map[string]string) *Survey {
		a := map[string]string{}
		for k, v := range base {
			a[k] = v
		}
		for k, v := range extra {
			a[k] = v
		}
		s := survey(m, &Run{Yes: true, Answers: a})
		g, _ := s.Answer(s.KeepQuestion())
		s.Keep(g)
		return s
	}
	s := with(nil)
	s.Settle(BlockK)
	open, err := s.Settle(BlockD)
	if err != nil || !slices.Equal(ids(open), []string{"passkey"}) || !strings.Contains(Unasked(open[0]).Error(), "pass --passkey-home") {
		t.Errorf("--yes moved the passkeys without --passkey-home: left %v, %v", ids(open), err)
	}
	s = with(map[string]string{"--passkey-home": "elsewhere.org"})
	s.Settle(BlockK)
	if _, err := s.Settle(BlockD); err == nil {
		t.Error("--passkey-home with another domain moved the passkeys")
	}
	s = with(map[string]string{"--passkey-home": "new.example.org"})
	s.Settle(BlockK)
	if _, err := s.Settle(BlockD); err != nil {
		t.Errorf("--passkey-home with the new domain: %v", err)
	}
	if host, _ := s.PasskeyHome(); host != "new.example.org" {
		t.Errorf("the passkeys went to %s", host)
	}
}

func TestThePasskeyHomeIsTheMainListener(t *testing.T) {
	for _, c := range []struct{ kit, want string }{
		{"", "localhost"},
		{"+lan", "localhost"},
		{"+tailscale,+lan", "aacpanel.<tailnet>.ts.net"},
		{"+tailscale,+domain", "panel.example.org"},
	} {
		m := desktop()
		m.Files["/k"] = "tskey-auth-k\n"
		s := survey(m, &Run{Yes: true, Answers: map[string]string{"--kit": c.kit, "--domain": "panel.example.org", "--ts-authkey-file": "/k"}})
		if c.kit == "" {
			delete(s.run.Answers, "--kit")
		}
		s.Settle(BlockK)
		s.Settle(BlockD)
		if host, _ := s.PasskeyHome(); host != c.want {
			t.Errorf("kit %q: passkeys at %s, want %s", c.kit, host, c.want)
		}
	}
}

func TestContoursAreNamedByTheirAccount(t *testing.T) {
	for dir, want := range map[string]string{
		home + "/.claude":      contours.Personal,
		"~/.claude":            contours.Personal,
		home + "/.claude-work": "work",
		home + "/.claude-Ops":  "ops",
	} {
		if got := contourName(dir, home); got != want {
			t.Errorf("%s: %q, want %q", dir, got, want)
		}
	}
}

// TestAnAccountFlagNamesItsAccount: --contour dir=name answers the question
// of that account only, a bare --claude-login every account alike.
func TestAnAccountFlagNamesItsAccount(t *testing.T) {
	m := desktop()
	m.Files[home+"/.claude-work/settings.json"] = "{}"
	s := survey(m, &Run{Yes: true, Answers: map[string]string{
		"--account":                           home + "/.claude," + home + "/.claude-work",
		"--contour " + home + "/.claude-work": "job",
		"--claude-login":                      "later",
	}})
	answerAll(t, s)
	for id, want := range map[string]string{
		"contour:" + home + "/.claude":      contours.Personal,
		"contour:" + home + "/.claude-work": "job",
		"login:" + home + "/.claude-work":   "later",
	} {
		if g, _ := s.Value(id); g.Value != want {
			t.Errorf("%s: %+v, want %q", id, g, want)
		}
	}
}

// TestAnInstallByHandKeepsItsKit: the parts of the kit an install by hand
// wired into claude are the kit it keeps. The restart is the launch's where
// the settings allow none of the panel's tools, as a session the panel
// starts is allowed them all; a rule of the whole server allows it too, and
// the tools allowed one by one without it leave it out.
func TestAnInstallByHandKeepsItsKit(t *testing.T) {
	hooks := `"hooks":{"PreToolUse":[{"hooks":[{"command":"python3 ` + clone +
		`/agent/ask-hook.py"}]}],"Stop":[{"hooks":[{"command":"python3 ` + clone + `/deploy/claude/context-guard.py"}]},` +
		`{"hooks":[{"command":"python3 ` + clone + `/deploy/claude/background-reminder.py"}]}]}`
	for _, c := range []struct{ allow, kit string }{
		{``, "relay,limits,tools,restart,background,tailscale"},
		{`,"permissions":{"allow":["mcp__aacpanel"]}`, "relay,limits,tools,restart,background,tailscale"},
		{`,"permissions":{"allow":["mcp__aacpanel__*"]}`, "relay,limits,tools,restart,background,tailscale"},
		{`,"permissions":{"allow":["mcp__aacpanel__checklist","mcp__aacpanel__notify"]}`, "relay,limits,tools,background,tailscale"},
		{`,"permissions":{"allow":["mcp__aacpanel__checklist","mcp__aacpanel__session_restart"]}`, "relay,limits,tools,restart,background,tailscale"},
	} {
		m := desktop()
		m.Files[DefaultStateDir+"/host.env"] = "AACP_REPO=" + clone + "\n"
		m.Files[clone+"/.env"] = "AACP_TAILSCALE=1\nAACP_DB_PASSWORD=x\n"
		m.Files[home+"/.claude/settings.json"] = `{` + hooks + c.allow + `}`
		s := survey(m, &Run{Yes: true})
		if q := find(t, s, BlockK, "kit"); q.Default != c.kit {
			t.Errorf("allow %s: the kit kept is %q, want %q", c.allow, q.Default, c.kit)
		}
	}
}

func TestCoreChoicesComeFromThisMachine(t *testing.T) {
	old := SysRoot
	t.Cleanup(func() { SysRoot = old })
	for _, c := range []struct {
		name, atom string
		exists     bool
	}{
		{"no efficiency cores", "", false},
		{"empty efficiency cores", " \n", true},
		{"efficiency cores", "4-7\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			SysRoot = filepath.Join(t.TempDir(), "sys")
			m := desktop()
			m.Disk = filepath.Dir(SysRoot)
			m.Acct.Home = filepath.Join(m.Disk, "home")
			m.Vars["HOME"] = m.Acct.Home
			present := filepath.Join(SysRoot, "devices/system/cpu/present")
			if err := os.MkdirAll(filepath.Dir(present), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(present, []byte("0-7\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if c.exists {
				path := filepath.Join(SysRoot, "devices/cpu_atom/cpus")
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(c.atom), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			s := survey(m, &Run{Yes: true, Answers: map[string]string{"--more": yes}})
			q := find(t, s, BlockF, "cores")
			wantOptions := 1
			if strings.TrimSpace(c.atom) != "" {
				wantOptions++
			}
			if q.Default != "" || len(q.Options) != wantOptions || q.Options[0].Value != "" {
				t.Fatalf("default %q, options %+v", q.Default, q.Options)
			}
			if wantOptions == 2 && (q.Options[1].Value != "4-7" || !strings.Contains(q.Options[1].Label, "(4-7)")) {
				t.Errorf("the efficiency option does not name the kernel's cores: %+v", q.Options[1])
			}
			for _, raw := range []string{"2-x", "7-4", "2,9"} {
				if err := q.Check(raw); err == nil {
					t.Errorf("own cores %q are accepted", raw)
				}
			}
			if err := q.Check("0,2-3 5"); err != nil {
				t.Fatal(err)
			}
			answerAll(t, s)
			if !slices.Contains(s.HostEnv(), Var{Key: hostcfg.CoresEnv, Value: ""}) {
				t.Errorf("--yes did not write no binding: %+v", s.HostEnv())
			}
		})
	}
}

func TestCurrentCoresAreOfferedWithoutBindingByDefault(t *testing.T) {
	for _, c := range []struct{ value, warning string }{
		{"2-3", ""}, {"", ""},
		{"4-11", "names cores 8-11 the machine does not have"},
		{"2-x", "not a list of cores systemd takes"},
	} {
		m := desktop()
		m.Files["/sys/devices/system/cpu/present"] = "0-7\n"
		m.Files[DefaultStateDir+"/host.env"] = hostcfg.CoresEnv + "=" + c.value + "\n"
		s := survey(m, &Run{Yes: true, Answers: map[string]string{"--more": yes}})
		q := find(t, s, BlockF, "cores")
		if q.Default != "" {
			t.Errorf("current %q binds by default: %q", c.value, q.Default)
		}
		offered := slices.ContainsFunc(q.Options, func(o Option) bool { return o.Value == c.value && o.Source == "current setting" })
		if c.warning == "" {
			if !offered || q.Note != "" {
				t.Errorf("current %q was not offered: %+v", c.value, q)
			}
		} else if offered || !strings.Contains(q.Note, c.warning) || strings.Contains(q.Note, "\n") {
			t.Errorf("current %q needs a one-line explanation: %+v", c.value, q)
		}
		answerAll(t, s)
		if c.warning != "" && !strings.Contains(strings.Join(s.Lines(BlockF), "\n"), c.warning) {
			t.Errorf("the plain feed loses the explanation for %q", c.value)
		}
		if !slices.Contains(s.HostEnv(), Var{Key: hostcfg.CoresEnv, Value: ""}) {
			t.Errorf("the default kept current cores %q", c.value)
		}
	}
}

func TestCoreFlagTunesAndWritesTheHostDescription(t *testing.T) {
	for _, value := range []string{"0,2-3", ""} {
		s := survey(desktop(), &Run{Yes: true, Answers: map[string]string{"--cores": value}})
		answerAll(t, s)
		if s.valueOr("tune", no) != yes || !slices.Contains(s.HostEnv(), Var{Key: hostcfg.CoresEnv, Value: value}) {
			t.Errorf("--cores %q was not written: %+v", value, s.HostEnv())
		}
		s.Clear(BlockF)
		if _, ok := s.Value("cores"); ok {
			t.Error("a core answer survives going back to its block")
		}
	}
	m := desktop()
	m.Files[DefaultStateDir+"/host.env"] = "AACP_CORES=2-3\n"
	s := survey(m, &Run{Yes: true})
	answerAll(t, s)
	if got := s.valueOr("cores", ""); got != "2-3" {
		t.Errorf("the plan shows untuned cores as %q, but the file keeps 2-3", got)
	}
	if slices.ContainsFunc(s.HostEnv(), func(v Var) bool { return v.Key == hostcfg.CoresEnv }) {
		t.Error("untuned cores overwrite the host description")
	}
}
