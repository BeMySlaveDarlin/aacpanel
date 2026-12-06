package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/accounttoken"
)

// fakeToken has the shape of what claude setup-token prints and is no token
// of anyone; otherToken is a second such.
const (
	fakeToken  = "fake-oat01-Tok_0123456789abcdefABCDEF-carried"
	otherToken = "fake-oat01-Tok_9876543210fedcbaFEDCBA-another"
)

// The forms a token file takes: plain, and the two of age.
const (
	ageBinaryFile  = "age-encryption.org/v1\n-> ssh-ed25519 Zm9v YmFy\nYmF6\n--- cXV4\n\x00\x9f\x01binary"
	ageArmoredFile = "\n-----BEGIN AGE ENCRYPTED FILE-----\nYWdlLWVuY3J5cHRpb24ub3JnL3YxCg==\n-----END AGE ENCRYPTED FILE-----\n"
)

// tokenRig is the rig's contour on a token: the wrapper's registry signs
// ~/.claude-work in — or, given config, another home — with the token file
// ~/.claude-profiles/work.token, which holds body.
type tokenRig struct {
	*contourRig
	file string
}

func newTokenRig(t *testing.T, config, body string) *tokenRig {
	t.Helper()
	g := &tokenRig{contourRig: newContourRig(t)}
	g.file = filepath.Join(g.home, ".claude-profiles", "work.token")
	g.write(g.file, body, 0o600)
	g.registryWas = "# profile|prefix|config|token\nwork|/home/u/work|" + config + "|~/.claude-profiles/work.token\n"
	g.write(g.registry, g.registryWas, 0o644)
	return g
}

// age puts age on PATH, and has it open the token file with each key the
// map names: a key with a token gives it, one with an empty token fails as
// age does for a key the file is not encrypted to — the token of another
// account on its standard output all the same, which is never to be shown.
func (g *tokenRig) age(opens map[string]string) {
	if g.m.Path == nil {
		g.m.Path = map[string]string{}
	}
	g.m.Path["age"] = "/usr/bin/age"
	for key, token := range opens {
		run := Command("/usr/bin/age", "-d", "-i", key, g.file)
		if token == "" {
			g.m.Cmds[run] = Reply{Out: otherToken + "\n", Code: 1,
				Fail: "age: error: no identity matched any of the recipients\nage: report unexpected or unhelpful errors"}
			continue
		}
		g.m.Cmds[run] = Says(token + "\n")
	}
}

// ranMachine is a machine that notes the programs the installer runs
// through it.
type ranMachine struct {
	Machine
	ran []string
}

func (m *ranMachine) Run(name string, args ...string) (string, error) {
	m.ran = append(m.ran, Command(name, args...))
	return m.Machine.Run(name, args...)
}

// ages are the runs of age the installer made.
func (m *ranMachine) ages() []string {
	return slices.DeleteFunc(slices.Clone(m.ran), func(c string) bool { return !strings.HasPrefix(c, "/usr/bin/age ") })
}

// key lays out an identity at the path under the home.
func (g *tokenRig) key(rel string) string {
	path := filepath.Join(g.home, rel)
	g.write(path, "an identity of the test", 0o600)
	return path
}

// puts are the puts of a token the panel was asked for.
func (g *tokenRig) puts() []string {
	var out []string
	for _, r := range g.panel.changes() {
		if strings.HasPrefix(r, "PUT /api/accounts/") && strings.Contains(r, "/token ") {
			out = append(out, r)
		}
	}
	return out
}

// account is the account of contour work on the map.
func (g *tokenRig) account(name string) *mapAccount {
	g.panel.mu.Lock()
	defer g.panel.mu.Unlock()
	if a := g.panel.view.named("work").account("claude", name); a != nil {
		out := *a
		return &out
	}
	return nil
}

func (g *tokenRig) apply(account string) []string {
	g.t.Helper()
	if g.r.Answers == nil {
		g.r.Answers = map[string]string{}
	}
	g.r.Answers["--account"] = account
	said, err := g.contour("apply", "~/.claude-work")
	if err != nil {
		g.t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	return said
}

func putOf(id, token string) string {
	return "PUT /api/accounts/" + id + "/token {\"token\":\"" + token + "\"}"
}

func has(lines []string, want string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) })
}

// A contour the registry signs in with a plain token file moves to an
// account on a token, and apply puts the token of the file on it the way
// the Accounts screen does, showing the print the panel answers with and
// never the token: the plan says it will, the end of the run asks the
// person for nothing, verify finds the token on the account and puts it
// again no more. The rollback takes the account off the map, as a deletion
// on the screen does, with no request of its own for the token.
func TestContourCarriesTheTokenOfAPlainFile(t *testing.T) {
	g := newTokenRig(t, "~/.claude-work", "\n  "+fakeToken+"\n")
	g.r.Answers = map[string]string{"--account": "main"}
	plan, err := g.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan, "· token of contour work from ~/.claude-profiles/work.token → account main (print shown after apply)") {
		t.Errorf("the plan does not say where the token goes:\n%s", strings.Join(plan, "\n"))
	}
	if got := g.panel.changes(); len(got) > 0 {
		t.Errorf("the plan asked the map %q", got)
	}

	said := g.apply("main")
	pr := accounttoken.Print(fakeToken)
	want := []string{`POST /api/profiles/2/accounts {"agent":"claude","auth":"token","name":"main"}`, putOf("101", fakeToken),
		`PUT /api/profiles/2/bindings/claude {"account":101}`}
	if got := g.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("the map was asked %q, want %q", got, want)
	}
	if !slices.Contains(said, "✓ token of contour work from ~/.claude-profiles/work.token → account main, print "+pr) {
		t.Errorf("apply does not show the print of the token:\n%s", strings.Join(said, "\n"))
	}
	if has(said, "Accounts screen") || has(g.r.Reminders(), "Accounts screen") {
		t.Errorf("a carried token is asked of the person:\n%s\n%q", strings.Join(said, "\n"), g.r.Reminders())
	}
	if a := g.account("main"); a == nil || a.Token == nil || a.Token.Print != pr {
		t.Errorf("the account on the map is %+v", a)
	}

	again, err := g.contour("verify", "~/.claude-work")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(again, "\n"))
	}
	for _, line := range []string{"✓ account main holds the token of ~/.claude-profiles/work.token already, print " + pr,
		"✓ account main holds its token, print " + pr} {
		if !slices.Contains(again, line) {
			t.Errorf("verify does not say %q:\n%s", line, strings.Join(again, "\n"))
		}
	}
	if got := g.puts(); len(got) != 1 {
		t.Errorf("the token was put %d times: %q", len(got), got)
	}

	before := len(g.panel.changes())
	if said, err := g.contour("rollback", "~/.claude-work"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if got := g.panel.changes()[before:]; !slices.Equal(got, []string{"DELETE /api/accounts/101 "}) {
		t.Errorf("the rollback asked the map %q", got)
	}
	if got := g.read(g.file); got != "\n  "+fakeToken+"\n" {
		t.Error("the rollback changed the token file of the registry")
	}
}

// A token file age encrypted, binary or armored, is opened by age with the
// first of the ssh keys that does, --yes taking it, and its token is put as a
// plain one is.
func TestContourCarriesTheTokenOfAnAgeFile(t *testing.T) {
	for name, body := range map[string]string{"binary": ageBinaryFile, "armored": ageArmoredFile} {
		t.Run(name, func(t *testing.T) {
			g := newTokenRig(t, "~/.claude-work", body)
			g.age(map[string]string{g.key(".ssh/id_ed25519"): fakeToken})
			g.r.Answers, g.r.Yes = map[string]string{}, true
			plan, err := g.contour("plan", "~/.claude-work")
			if err != nil {
				t.Fatal(err)
			}
			if !has(plan, "· ~/.claude-profiles/work.token is an age file: apply decrypts it with age -d -i") || has(plan, "no age program") {
				t.Errorf("the plan of an age file:\n%s", strings.Join(plan, "\n"))
			}
			said := g.apply("main")
			if got := g.puts(); !slices.Equal(got, []string{putOf("101", fakeToken)}) {
				t.Errorf("the token was put as %q", got)
			}
			if !has(said, "→ account main, print "+accounttoken.Print(fakeToken)) {
				t.Errorf("apply does not show the print:\n%s", strings.Join(said, "\n"))
			}
		})
	}
}

// age that opens the file with no key, or no age at all, leaves the account
// on a token without one, as the Accounts screen does until a token is put:
// the line says why and how the token gets there, the end of the run asks
// for it, the sign-in of the home is not taken in its place, and verify
// stops on the account until a --token-key that opens the file carries it.
func TestContourLeavesTheAccountWithoutATokenAgeDoesNotOpen(t *testing.T) {
	t.Run("no key opens it", func(t *testing.T) {
		g := newTokenRig(t, "~/.claude-work", ageBinaryFile)
		g.age(map[string]string{g.key(".ssh/id_ed25519"): "", g.key(".ssh/id_rsa"): ""})
		g.r.Yes = true
		said := g.apply("main")
		for _, want := range []string{
			"✗ the token of contour work is not carried to account main: no identity of age opens ~/.claude-profiles/work.token, " +
				"and no --token-key names one: age -d -i ~/.ssh/id_ed25519 does not open ~/.claude-profiles/work.token: " +
				"age: error: no identity matched any of the recipients; age -d -i ~/.ssh/id_rsa does not open",
			"· ./install.sh contour verify ~/.claude-work --token-key <identity of age> carries it from ~/.claude-profiles/work.token, " +
				"or put the token of account main on the Accounts screen",
			"⚠ the token of contour work is not carried: the sessions of account main do not start until its token is put on the Accounts screen",
		} {
			if !has(said, want) {
				t.Errorf("apply does not say %q:\n%s", want, strings.Join(said, "\n"))
			}
		}
		if !has(g.r.Reminders(), "Put the token of account main on the Accounts screen") {
			t.Errorf("the end of the run does not ask for the token: %q", g.r.Reminders())
		}
		if got := g.puts(); len(got) > 0 {
			t.Errorf("a token age did not open was put: %q", got)
		}
		if a := g.account("main"); a == nil || a.Auth != accounttoken.Token || a.Token != nil {
			t.Errorf("the account on the map is %+v, want one on a token without one", a)
		}
		if has(said, otherToken) || has(g.r.Reminders(), otherToken) {
			t.Error("what age gave on its standard output, failing, is shown")
		}
		verify, err := g.contour("verify", "~/.claude-work")
		var f *Failed
		if !errors.As(err, &f) || !slices.Contains(verify, "✗ account main runs on a token and holds none: ./install.sh contour verify "+
			"~/.claude-work --token-key <identity of age> carries it from ~/.claude-profiles/work.token, or put the token of account main on the Accounts screen") {
			t.Errorf("verify of an account without its token: %v\n%s", err, strings.Join(verify, "\n"))
		}

		g.age(map[string]string{g.key("keys/age.txt"): fakeToken})
		g.r.Answers[tokenKeyFlag] = "~/keys/age.txt"
		if said, err := g.contour("verify", "~/.claude-work"); err != nil {
			t.Fatalf("verify with a key that opens the file: %v\n%s", err, strings.Join(said, "\n"))
		}
		if got := g.puts(); !slices.Equal(got, []string{putOf("101", fakeToken)}) {
			t.Errorf("verify with the key put %q", got)
		}
	})
	t.Run("no age", func(t *testing.T) {
		g := newTokenRig(t, "~/.claude-work", ageArmoredFile)
		g.key(".ssh/id_ed25519")
		g.r.Yes = true
		plan, _ := g.contour("plan", "~/.claude-work")
		if !slices.Contains(plan, "⚠ no age program is on PATH: apply leaves account work on a token without one") {
			t.Errorf("the plan does not warn of age:\n%s", strings.Join(plan, "\n"))
		}
		said := g.apply("main")
		if !has(said, "✗ the token of contour work is not carried to account main: ~/.claude-profiles/work.token is an age file, "+
			"and no age program is on PATH to decrypt it") {
			t.Errorf("apply without age:\n%s", strings.Join(said, "\n"))
		}
		if got := g.puts(); len(got) > 0 {
			t.Errorf("a token was put without age: %q", got)
		}
	})
}

// The identity suggested is the first of ~/.ssh/id_ed25519 and
// ~/.ssh/id_rsa that is there and opens the file, Enter taking it; one that
// is not there is not tried. --token-key names another, and that one is
// taken without a question.
func TestContourAsksTheKeyThatOpensTheToken(t *testing.T) {
	g := newTokenRig(t, "~/.claude-work", ageBinaryFile)
	rsa := g.key(".ssh/id_rsa")
	g.age(map[string]string{filepath.Join(g.home, ".ssh", "id_ed25519"): otherToken, rsa: fakeToken})
	var asked []Question
	g.r.Ask = func(q Question) (string, error) {
		asked = append(asked, q)
		return q.Default, nil
	}
	ran := &ranMachine{Machine: g.in.M}
	g.in.M = ran
	g.apply("main")
	if got, want := ran.ages(), []string{Command("/usr/bin/age", "-d", "-i", rsa, g.file)}; !slices.Equal(got, want) {
		t.Errorf("age ran as %q, want %q: a key that is not there is not tried", got, want)
	}
	if len(asked) != 1 || asked[0].Flag != tokenKeyFlag || asked[0].Default != rsa || asked[0].Options[0].Label != "~/.ssh/id_rsa" {
		t.Errorf("asked %+v, want the question of --token-key with ~/.ssh/id_rsa under Enter", asked)
	}
	if got := g.puts(); !slices.Equal(got, []string{putOf("101", fakeToken)}) {
		t.Errorf("the token put is %q, want the one ~/.ssh/id_rsa opens", got)
	}

	named := newTokenRig(t, "~/.claude-work", ageBinaryFile)
	own := named.key("keys/age.txt")
	named.age(map[string]string{named.key(".ssh/id_ed25519"): otherToken, named.key(".ssh/id_rsa"): otherToken, own: fakeToken})
	asked = nil
	named.r.Ask = g.r.Ask
	named.r.Answers = map[string]string{tokenKeyFlag: "~/keys/age.txt"}
	ran = &ranMachine{Machine: named.in.M}
	named.in.M = ran
	named.apply("main")
	if len(asked) > 0 {
		t.Errorf("--token-key was asked again: %+v", asked)
	}
	if got, want := ran.ages(), []string{Command("/usr/bin/age", "-d", "-i", own, named.file)}; !slices.Equal(got, want) {
		t.Errorf("age ran as %q, want %q: the key --token-key names alone", got, want)
	}
	if got := named.puts(); !slices.Equal(got, []string{putOf("101", fakeToken)}) {
		t.Errorf("the token put is %q, want the one --token-key opens", got)
	}
}

// An account that holds a token keeps it: the same one is said and left, a
// different one — put on the Accounts screen since — stays, both prints
// named, and an account taken back to the sign-in of its home there stays
// on it.
func TestContourKeepsTheTokenTheAccountHolds(t *testing.T) {
	for name, held := range map[string]mapAccount{
		"the same":    {Auth: accounttoken.Token, Token: &mapToken{Print: accounttoken.Print(fakeToken)}},
		"another":     {Auth: accounttoken.Token, Token: &mapToken{Print: accounttoken.Print(otherToken)}},
		"on its home": {Auth: accounttoken.Home},
		"without one": {Auth: accounttoken.Token},
	} {
		t.Run(name, func(t *testing.T) {
			g := newTokenRig(t, "~/.claude-work", fakeToken+"\n")
			held.ID, held.Agent, held.Name = 7, "claude", "main"
			g.panel.view.Profiles[1].Accounts = []mapAccount{held}
			said := g.apply("main")
			var want, put []string
			switch name {
			case "the same":
				want = []string{"✓ account main holds the token of ~/.claude-profiles/work.token already, print " + accounttoken.Print(fakeToken)}
			case "another":
				want = []string{"⚠ account main holds the token of print " + accounttoken.Print(otherToken) + ", and ~/.claude-profiles/work.token gives print " +
					accounttoken.Print(fakeToken) + ": the account's stays"}
			case "on its home":
				want = []string{"· account main runs on the sign-in of its home: the token of ~/.claude-profiles/work.token is not put on it"}
			default:
				put = []string{putOf("7", fakeToken)}
			}
			for _, w := range want {
				if !has(said, w) {
					t.Errorf("apply does not say %q:\n%s", w, strings.Join(said, "\n"))
				}
			}
			if got := g.puts(); !slices.Equal(got, put) {
				t.Errorf("the token was put as %q, want %q", got, put)
			}
			if has(g.r.Reminders(), "Accounts screen") {
				t.Errorf("an account that keeps what it has is asked for a token: %q", g.r.Reminders())
			}
		})
	}
}

// A token file that holds no token by its shape — a line that names the
// variable, say — leaves the account without one and is never quoted, and
// verify stops on the account.
func TestContourVerifyStopsOnAnAccountWithoutItsToken(t *testing.T) {
	g := newTokenRig(t, "~/.claude-work", "CLAUDE_CODE_OAUTH_TOKEN="+fakeToken+"\n")
	g.r.Yes = true
	said := g.apply("main")
	if !has(said, "✗ the token of contour work is not carried to account main: ~/.claude-profiles/work.token holds no token of claude setup-token: "+
		"the token holds an equals sign at 24") {
		t.Errorf("apply on a file that is no token:\n%s", strings.Join(said, "\n"))
	}
	if has(said, fakeToken) {
		t.Error("the refusal quotes the file")
	}
	if got := g.puts(); len(got) > 0 {
		t.Errorf("a file that is no token was put: %q", got)
	}
	verify, err := g.contour("verify", "~/.claude-work")
	if err == nil || !slices.Contains(verify, "✗ account main runs on a token and holds none: ./install.sh contour verify ~/.claude-work "+
		"carries it from ~/.claude-profiles/work.token, or put the token of account main on the Accounts screen") {
		t.Errorf("verify of an account without its token: %v\n%s", err, strings.Join(verify, "\n"))
	}
}

// The registry may name the old place or, pointed there by its owner before
// a verify, the home of the account: a verify that puts the account on the
// map carries its token too. A contour the registry signs in by its home is
// told nothing of a token, and its account goes on the map on its home.
func TestContourCarriesTheTokenOnceThePanelAnswers(t *testing.T) {
	late := newTokenRig(t, "~/.claude-work", fakeToken)
	late.panel.down = true
	late.r.Yes = true
	late.apply("work")
	if !has(late.r.Reminders(), "puts account work on the map, with the token of contour work, once the panel is up") {
		t.Errorf("the end of the run: %q", late.r.Reminders())
	}
	late.write(late.registry, "work|/home/u/work|~/.aacpanel/contours/work/claude/accounts/work|~/.claude-profiles/work.token\n", 0o644)
	late.panel.down = false
	if said, err := late.contour("verify", late.claude); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	want := []string{`POST /api/profiles/2/accounts {"agent":"claude","auth":"token","name":"work"}`, putOf("101", fakeToken),
		`PUT /api/profiles/2/bindings/claude {"account":101}`}
	if got := late.panel.changes(); !slices.Equal(got, want) {
		t.Errorf("a verify after the registry was pointed at the home asked the map %q, want %q", got, want)
	}

	plain := newContourRig(t)
	plan, err := plain.contour("plan", "~/.claude-work")
	if err != nil {
		t.Fatal(err)
	}
	if has(plan, "token") {
		t.Errorf("a contour on its home is told of a token:\n%s", strings.Join(plan, "\n"))
	}
}

// Nothing an apply gives out holds the token: not a line under a step, the
// output of a command, a change, a stop or a reminder, nor the journal, the
// manifest or a file of the installer's, the argv or the environment of a
// command — for a plain file and for one age opens, on the way in and when
// verify stops on a token the account does not hold.
func TestContourGivesTheTokenToTheRequestAlone(t *testing.T) {
	for name, body := range map[string]string{"plain": fakeToken + "\n", "age": ageBinaryFile} {
		t.Run(name, func(t *testing.T) {
			g := newTokenRig(t, "~/.claude-work", body)
			g.age(map[string]string{g.key(".ssh/id_ed25519"): fakeToken})
			g.r.Yes = true
			var heard []string
			hear := func() {
				g.r.Sink = func(e Event) {
					heard = append(heard, e.Title, e.Text)
					var f *Failed
					if errors.As(e.Err, &f) {
						heard = append(heard, f.Fix...)
						heard = append(heard, f.Tail...)
					}
					if e.Err != nil {
						heard = append(heard, e.Err.Error())
					}
				}
			}
			for _, action := range []string{"plan", "apply", "verify"} {
				steps, err := g.in.ContourSteps(action, "~/.claude-work")
				if err != nil {
					t.Fatal(err)
				}
				hear()
				if err := Perform(g.r, steps); err != nil {
					t.Fatalf("%s: %v\n%s", action, err, strings.Join(heard, "\n"))
				}
			}
			// verify again, the account holding another token than the file.
			g.panel.mu.Lock()
			g.panel.view.Profiles[1].Accounts[0].Token = &mapToken{Print: accounttoken.Print(otherToken)}
			g.panel.mu.Unlock()
			steps, _ := g.in.ContourSteps("verify", "~/.claude-work")
			hear()
			_ = Perform(g.r, steps)

			if got := g.puts(); !slices.Equal(got, []string{putOf("101", fakeToken)}) {
				t.Fatalf("the token was put as %q: the guard looks at a run that carried nothing", got)
			}
			if !has(heard, "print "+accounttoken.Print(fakeToken)) {
				t.Fatalf("the run said no print:\n%s", strings.Join(heard, "\n"))
			}
			heard = append(heard, g.r.Reminders()...)
			heard = append(heard, g.r.Changes()...)
			for _, c := range g.m.Given {
				heard = append(heard, c.Argv...)
				heard = append(heard, c.Env...)
			}
			err := filepath.WalkDir(g.in.f().InstallDir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				raw, err := os.ReadFile(p)
				heard = append(heard, p, string(raw))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if !has(heard, "PUT http") {
				t.Fatalf("the journal holds no put: the guard does not read it")
			}
			for _, l := range heard {
				if strings.Contains(l, fakeToken) {
					t.Errorf("the token is given out in %q", l)
				}
			}
		})
	}
}
