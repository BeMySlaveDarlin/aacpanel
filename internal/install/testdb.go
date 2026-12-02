package install

import (
	"fmt"
	"time"

	"aacpanel/internal/hostcfg"
)

// ---- S10a: the test database, a part of the kit ----

// TestDB is the line of the container of the test database.
const TestDB Kind = "testdb"

const (
	testDBName  = "aacpanel-test-db"
	testDBPort  = 55432
	testDBImage = "postgres:18-alpine"
)

// testdbPart is the database the tests of make check make theirs in: a
// container beside the stack, its address in .env.
type testdbPart struct{}

func (testdbPart) kit() Part {
	return Part{"testdb", "Test database", "for make check: forty tests skip without it", GroupDev, ""}
}

func (testdbPart) wired(_ Machine, _ Facts, e earlier) bool { return e.env["AACP_TEST_DSN"] != "" }

func (testdbPart) asks() []string                          { return nil }
func (testdbPart) questions(*Survey) []Question            { return nil }
func (testdbPart) values(*Survey) [][]string               { return nil }
func (testdbPart) mind(*Survey) []string                   { return nil }
func (testdbPart) warnings(*Survey) []string               { return nil }
func (testdbPart) dotEnv(*Survey) ([]Var, []string)        { return nil, nil }
func (testdbPart) envKeys(*Survey) []string                { return nil }
func (testdbPart) packages(*Survey) []string               { return nil }
func (testdbPart) services(*Survey) []string               { return nil }
func (testdbPart) containers(map[string]string) []string   { return nil }
func (testdbPart) passkeys(*Survey) (string, string, bool) { return "", "", false }
func (testdbPart) beyond(*Removal) []string                { return nil }

func (testdbPart) links(*Install, *Run, map[string]string) []chainLink { return nil }

func (testdbPart) steps(in *Install, at stage) []*Step {
	if at != stageStack || !in.S.Has("testdb") {
		return nil
	}
	return []*Step{in.testDBStep()}
}

func (testdbPart) plan(s *Survey) []PlanRow {
	if !s.Has("testdb") {
		return nil
	}
	return []PlanRow{planLine("a test database for make check", TagNew)}
}

// traces are a container of the name, beside the stack's volumes.
func (testdbPart) traces(in *Install, r *Run, at stage) []trace {
	if at != stageStack {
		return nil
	}
	if _, err := r.Exec(Cmd{Argv: in.docker("inspect", testDBName), Quiet: true, Limit: time.Minute}); err != nil {
		return nil
	}
	return []trace{{TestDB, testDBName, ""}}
}

func (testdbPart) undos() map[Kind]func(*Run, Entry) error {
	return map[Kind]func(*Run, Entry) error{TestDB: undoTestDB}
}

// removal is the container the install made; one made by hand stays.
func (testdbPart) removal(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(TestDB) {
		if !metaHas(e.Meta, Adopted) {
			out = append(out, "the test database "+e.Target)
		}
	}
	return out
}

func (testdbPart) remove(rm *Removal, r *Run) error {
	for _, e := range rm.of(TestDB) {
		if err := undoTestDB(r, e); err != nil {
			return fail("the test database was not removed", err)
		}
	}
	return nil
}

func (testdbPart) left(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(TestDB) {
		if metaHas(e.Meta, Adopted) {
			out = append(out, "the test database "+e.Target+": docker rm -f -v "+e.Target)
		}
	}
	return out
}

func (in *Install) testDBUp(r *Run) bool {
	return in.ask(r, in.docker("inspect", "-f", "{{.State.Running}}", testDBName)...) == "true" && in.pgReady(r)
}

func (in *Install) pgReady(r *Run) bool {
	_, err := r.Exec(Cmd{Argv: in.docker("exec", testDBName, "pg_isready", "-q"), Limit: 30 * time.Second})
	return err == nil
}

func (in *Install) testDBStep() *Step {
	return &Step{ID: "testdb", Title: "Test database",
		Done: func(r *Run) (bool, error) {
			_, env, err := in.readEnv(r)
			return err == nil && env["AACP_TEST_DSN"] != "" && in.testDBUp(r), nil
		},
		Apply: func(r *Run) error {
			raw, _, err := in.readEnv(r)
			if err != nil {
				return err
			}
			user, db, pw := "aacpanel", "aacpanel", ""
			if _, err := r.Exec(Cmd{Argv: in.docker("inspect", testDBName), Quiet: true, Limit: time.Minute}); err == nil {
				// A test database made by hand: its password is in its
				// environment, and the DSN is written from it.
				out, err := r.Exec(Cmd{Argv: in.docker("inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", testDBName), Quiet: true, Limit: time.Minute})
				if err != nil {
					return fail("the environment of "+testDBName+" did not read", err)
				}
				cenv := hostcfg.Parse([]byte(out))
				user, db, pw = orDefault(cenv, "POSTGRES_USER", "postgres"), orDefault(cenv, "POSTGRES_DB", "postgres"), cenv["POSTGRES_PASSWORD"]
				r.Hide(pw)
				if in.ask(r, in.docker("inspect", "-f", "{{.State.Running}}", testDBName)...) != "true" {
					if _, err := r.Exec(Cmd{Argv: in.docker("start", testDBName), Limit: time.Minute}); err != nil {
						return fail(testDBName+" did not start", err)
					}
				}
			} else {
				if holder, taken := in.listening(testDBPort); taken {
					return &Failed{Diagnosis: fmt.Sprintf("127.0.0.1:%d is taken by %s: the test database publishes there", testDBPort, holder)}
				}
				if pw, err = NewSecret(24); err != nil {
					return err
				}
				r.Hide(pw)
				if err := in.recordPull(r, testDBImage); err != nil {
					return err
				}
				if err := r.Record(TestDB, testDBName, "created"); err != nil {
					return err
				}
				// Restarts with docker: a test database that is gone after a
				// reboot turns make check green without its forty tests.
				_, err := r.Exec(Cmd{Argv: in.docker("run", "-d", "--restart", "unless-stopped", "--name", testDBName,
					"-p", fmt.Sprintf("127.0.0.1:%d:5432", testDBPort),
					"-e", "POSTGRES_USER="+user, "-e", "POSTGRES_PASSWORD", "-e", "POSTGRES_DB="+db, testDBImage),
					Env: []string{"POSTGRES_PASSWORD=" + pw}})
				if err != nil {
					return fail(testDBName+" did not start", err)
				}
			}
			ready, err := r.Until(60*time.Second, time.Second, func() (bool, error) { return in.pgReady(r), nil })
			if err != nil {
				return err
			}
			if !ready {
				return &Failed{Diagnosis: testDBName + " does not take connections after 60 s: docker logs " + testDBName}
			}
			dsn := fmt.Sprintf("postgres://%s:%s@127.0.0.1:%d/%s?sslmode=disable", user, pw, testDBPort, db)
			if err := r.Once(EnvKey, "AACP_TEST_DSN", "generated"); err != nil {
				return err
			}
			out := Edit(raw, []Var{{Key: "AACP_TEST_DSN", Value: dsn,
				Comment: "Where the tests with a database make theirs (internal/testdb): make check reads it from here.\n" +
					"Without it forty tests are skipped, silently."}}, nil, nil)
			return writeFile(in.dotEnvPath(), out, 0o600)
		},
		Verify: func(r *Run) error {
			if !in.pgReady(r) {
				return &Failed{Diagnosis: testDBName + " does not take connections: docker logs " + testDBName}
			}
			r.Say(Pass, fmt.Sprintf("%s on 127.0.0.1:%d · make check finds it in .env", testDBName, testDBPort))
			return nil
		},
		Undo: UndoKind,
	}
}

func undoTestDB(r *Run, e Entry) error {
	if metaHas(e.Meta, Adopted) {
		r.Say(Note, "the test database "+e.Target+" is left: it was made by hand; docker rm -f -v "+e.Target+" deletes it")
		return nil
	}
	_, err := r.Exec(Cmd{Argv: []string{"docker", "rm", "-f", "-v", e.Target}})
	if err != nil && gone(err, "no such container") {
		return nil
	}
	return err
}
