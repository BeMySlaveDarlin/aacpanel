package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/deploy/migrations"
)

// accountMap is a working contour with a group and two projects in it, and a
// second contour beside it.
type accountMap struct {
	s                 *Store
	work, other       Profile
	group, otherGroup ProfileGroup
	app, lib, foreign ProfileProject
}

func newAccountMap(t *testing.T) accountMap {
	t.Helper()
	s, root := profileStore(t)
	m := accountMap{s: s}
	m.work = mustProfile(t, s, "work", filepath.Join(root, "Labs"), 0)
	m.other = mustProfile(t, s, "acme", filepath.Join(root, "gatekeeper"), 1)
	m.group = mustGroup(t, s, m.work.ID, "services", 0)
	m.otherGroup = mustGroup(t, s, m.other.ID, "clients", 0)
	m.app = mustProject(t, s, m.group.ID, "app", filepath.Join(root, "aacpanel"), 0)
	m.lib = mustProject(t, s, m.group.ID, "lib", filepath.Join(root, "Labs"), 1)
	m.foreign = mustProject(t, s, m.otherGroup.ID, "client", filepath.Join(root, "gatekeeper"), 0)
	return m
}

func (m accountMap) account(t *testing.T, contour int, agent, name string) Account {
	t.Helper()
	a, _, err := m.s.CreateAccount(t.Context(), contour, AccountEdit{Agent: strp(agent), Name: strp(name)})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (m accountMap) bind(t *testing.T, level string, id int, agent string, account int) {
	t.Helper()
	if _, err := m.s.Bind(t.Context(), level, id, agent, account); err != nil {
		t.Fatal(err)
	}
}

// accountOf is the name of the account the project's sessions of the agent
// start on, empty for none.
func (m accountMap) accountOf(t *testing.T, project int, agent string) string {
	t.Helper()
	a, ok, err := m.s.AccountFor(t.Context(), project, agent)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return a.Name
}

func badRequestSaying(t *testing.T, err error, says string) {
	t.Helper()
	var bad ErrBadRequest
	if !errors.As(err, &bad) {
		t.Fatalf("gave %v instead of a bad request", err)
	}
	if !strings.Contains(err.Error(), says) {
		t.Errorf("the refusal %q never says %q", err, says)
	}
}

// An account is made in its contour with a name its home can lie under, gets
// the next place among the accounts of its agent, changes its pool and place
// but not its name, and every change is in the journal.
func TestAccountsLiveInTheirContourPG(t *testing.T) {
	m := newAccountMap(t)
	ctx := t.Context()

	one, contour, err := m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: strp("claude"), Name: strp("one"), Pool: strp(" office ")})
	if err != nil {
		t.Fatal(err)
	}
	if contour != "work" || one.Pool != "office" || one.Sort != 0 || one.ProfileID != m.work.ID {
		t.Errorf("the account came as %+v in %q", one, contour)
	}
	two := m.account(t, m.work.ID, "claude", "two")
	codex := m.account(t, m.work.ID, "codex", "one")
	if two.Sort != 1 || codex.Sort != 0 {
		t.Errorf("the places are %d and %d: the accounts of an agent are counted apart", two.Sort, codex.Sort)
	}

	for _, c := range []struct{ agent, name, says string }{
		{"claude", "../up", "dot"}, {"claude", "a/b", "holds"}, {"claude", ".hidden", "dot"},
		{"claude", " one", "space"}, {"gemini", "one", "agent"},
	} {
		_, _, err := m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: strp(c.agent), Name: strp(c.name)})
		badRequestSaying(t, err, c.says)
	}
	if _, _, err := m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: strp("claude"), Name: strp("one")}); !errors.Is(err, ErrConflict) {
		t.Errorf("a second account one of claude gave %v", err)
	}
	personal := mustProfile(t, m.s, "personal", filepath.Join(t.TempDir(), ".claude"), 2)
	_, _, err = m.s.CreateAccount(ctx, personal.ID, AccountEdit{Agent: strp("claude"), Name: strp("one")})
	badRequestSaying(t, err, "personal")

	moved, err := m.s.UpdateAccount(ctx, one.ID, AccountEdit{Pool: strp(""), Sort: intp(5)})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Pool != "" || moved.Sort != 5 || moved.Name != "one" {
		t.Errorf("the account became %+v", moved)
	}
	_, err = m.s.UpdateAccount(ctx, one.ID, AccountEdit{Name: strp("uno")})
	badRequestSaying(t, err, "not changed")

	list, err := m.s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range list[0].Accounts {
		names = append(names, a.Agent+"/"+a.Name)
	}
	if strings.Join(names, " ") != "claude/two claude/one codex/one" {
		t.Errorf("the map holds the accounts %q", names)
	}
	if len(list[1].Accounts) != 0 || list[1].Bindings == nil || list[0].Groups[0].Bindings == nil {
		t.Errorf("a contour without accounts reads %+v, bindings %v", list[1].Accounts, list[1].Bindings)
	}

	journal, err := m.s.Journal(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range journal {
		if e.Entity == journalAccount {
			said = append(said, e.Op+" "+e.Name)
		}
	}
	if strings.Join(said, ", ") != "update one, create one, create two, create one" {
		t.Errorf("the journal says %q", said)
	}
}

// A project's sessions start on its own account, else on its group's, else
// on its contour's, else on none; each agent apart.
func TestAnAccountIsTheNearestBindingPG(t *testing.T) {
	m := newAccountMap(t)
	contour := m.account(t, m.work.ID, "claude", "contour")
	group := m.account(t, m.work.ID, "claude", "group")
	project := m.account(t, m.work.ID, "claude", "project")
	codex := m.account(t, m.work.ID, "codex", "codex")

	if got := m.accountOf(t, m.app.ID, "claude"); got != "" {
		t.Errorf("with no binding the project starts on %q", got)
	}
	m.bind(t, BindContour, m.work.ID, "claude", contour.ID)
	if got := m.accountOf(t, m.app.ID, "claude"); got != "contour" {
		t.Errorf("bound on the contour the project starts on %q", got)
	}
	m.bind(t, BindGroup, m.group.ID, "claude", group.ID)
	if got := m.accountOf(t, m.app.ID, "claude"); got != "group" {
		t.Errorf("bound on the group the project starts on %q", got)
	}
	m.bind(t, BindProject, m.app.ID, "claude", project.ID)
	if got, sibling := m.accountOf(t, m.app.ID, "claude"), m.accountOf(t, m.lib.ID, "claude"); got != "project" || sibling != "group" {
		t.Errorf("bound on the project it starts on %q, its sibling on %q", got, sibling)
	}
	if got := m.accountOf(t, m.app.ID, "codex"); got != "" {
		t.Errorf("codex of the project starts on %q with no binding of its own", got)
	}
	m.bind(t, BindContour, m.work.ID, "codex", codex.ID)
	if got := m.accountOf(t, m.app.ID, "codex"); got != "codex" {
		t.Errorf("codex starts on %q", got)
	}

	if err := m.s.Unbind(t.Context(), BindProject, m.app.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	if got := m.accountOf(t, m.app.ID, "claude"); got != "group" {
		t.Errorf("unbound from the project it starts on %q", got)
	}
	m.bind(t, BindGroup, m.group.ID, "claude", contour.ID)
	if got := m.accountOf(t, m.app.ID, "claude"); got != "contour" {
		t.Errorf("rebound the group starts it on %q", got)
	}
	if err := m.s.Unbind(t.Context(), BindProject, m.app.ID, "claude"); !errors.Is(err, ErrNotFound) {
		t.Errorf("taking off a binding that is not there gave %v", err)
	}

	list, err := m.s.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := list[0].Bindings; got["claude"] != contour.ID || got["codex"] != codex.ID {
		t.Errorf("the contour reads bindings %v", got)
	}
	if got := list[0].Groups[0].Bindings; len(got) != 1 || got["claude"] != contour.ID {
		t.Errorf("the group reads bindings %v", got)
	}
	if _, _, err := m.s.AccountFor(t.Context(), m.app.ID+1000, "claude"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a project that is not there gave %v", err)
	}
}

// An account of agy lives in its contour as those of claude and codex do,
// and the binding of agy's sessions names it.
func TestAnAccountOfAgyIsBoundAsAnyPG(t *testing.T) {
	m := newAccountMap(t)
	agy := m.account(t, m.work.ID, "agy", "one")
	m.bind(t, BindContour, m.work.ID, "agy", agy.ID)
	if got := m.accountOf(t, m.app.ID, "agy"); got != "one" {
		t.Errorf("agy of the project starts on %q", got)
	}
}

// A binding names an account of its own agent and contour; a project or a
// group in another contour cannot be bound to it.
func TestABindingStaysInItsContourPG(t *testing.T) {
	m := newAccountMap(t)
	claude := m.account(t, m.work.ID, "claude", "one")
	codex := m.account(t, m.work.ID, "codex", "one")
	theirs := m.account(t, m.other.ID, "claude", "theirs")

	for _, c := range []struct {
		level string
		id    int
	}{{BindContour, m.other.ID}, {BindGroup, m.otherGroup.ID}, {BindProject, m.foreign.ID}} {
		_, err := m.s.Bind(t.Context(), c.level, c.id, "claude", claude.ID)
		badRequestSaying(t, err, "another contour")
	}
	for _, c := range []struct {
		level string
		id    int
	}{{BindContour, m.work.ID}, {BindGroup, m.group.ID}, {BindProject, m.app.ID}} {
		_, err := m.s.Bind(t.Context(), c.level, c.id, "claude", theirs.ID)
		badRequestSaying(t, err, "another contour")
	}
	_, err := m.s.Bind(t.Context(), BindProject, m.app.ID, "claude", codex.ID)
	badRequestSaying(t, err, "codex")
	if _, err := m.s.Bind(t.Context(), "shelf", m.app.ID, "claude", claude.ID); err == nil {
		t.Error("a binding to a level the map has none of went in")
	}
	if got := m.accountOf(t, m.foreign.ID, "claude"); got != "" {
		t.Errorf("the foreign project starts on %q", got)
	}
}

// Deleting a project, a group or an account takes the bindings that name it,
// and the contour stays; a group or a project moved to another contour leaves
// the accounts of the old one, and a contour holding accounts keeps its name.
func TestBindingsGoWithWhatTheyNamePG(t *testing.T) {
	m := newAccountMap(t)
	ctx := t.Context()
	one := m.account(t, m.work.ID, "claude", "one")
	two := m.account(t, m.work.ID, "claude", "two")
	m.bind(t, BindContour, m.work.ID, "claude", one.ID)
	m.bind(t, BindProject, m.app.ID, "claude", two.ID)
	m.bind(t, BindProject, m.lib.ID, "claude", two.ID)

	if _, err := m.s.DeleteProject(ctx, m.lib.ID); err != nil {
		t.Fatal(err)
	}
	if _, contour, err := m.s.DeleteAccount(ctx, two.ID); err != nil || contour != "work" {
		t.Fatalf("deleting the account: %q, %v", contour, err)
	}
	if got := m.accountOf(t, m.app.ID, "claude"); got != "one" {
		t.Errorf("with its account deleted the project starts on %q", got)
	}
	bindings := func() int {
		var n int
		pool, _ := m.s.Pool()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_bindings`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := bindings(); n != 1 {
		t.Errorf("%d bindings are left, want the contour's alone", n)
	}

	if _, err := m.s.UpdateProfile(ctx, m.work.ID, ProfileEdit{Name: strp("job")}); !errors.Is(err, ErrConflict) {
		t.Errorf("renaming a contour that holds accounts gave %v", err)
	}
	if _, err := m.s.UpdateProfile(ctx, m.other.ID, ProfileEdit{Name: strp("client")}); err != nil {
		t.Errorf("renaming a contour without accounts: %v", err)
	}

	m.bind(t, BindGroup, m.group.ID, "claude", one.ID)
	m.bind(t, BindProject, m.app.ID, "claude", one.ID)
	stay := func(ProfileProject, string, string) (func() error, error) { return func() error { return nil }, nil }
	if _, err := m.s.TransferProject(ctx, m.app.ID, m.otherGroup.ID, stay); err != nil {
		t.Fatal(err)
	}
	if got := m.accountOf(t, m.app.ID, "claude"); got != "" {
		t.Errorf("moved to another contour the project starts on %q", got)
	}
	if n := bindings(); n != 2 {
		t.Errorf("%d bindings are left after the project moved, want the contour's and the group's", n)
	}
	if _, err := m.s.UpdateGroup(ctx, m.group.ID, GroupEdit{ProfileID: intp(m.other.ID), MoveContour: true}); err != nil {
		t.Fatal(err)
	}
	if n := bindings(); n != 1 {
		t.Errorf("%d bindings are left after the moves, want the contour's alone", n)
	}

	if err := m.s.DeleteProfile(ctx, m.work.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := bindings(); n != 0 {
		t.Errorf("%d bindings outlive their contour", n)
	}
}

// Migration 080 goes onto a database of the schema before it: the map stays
// as it was, and the journal takes the new entities beside the old ones.
func TestAccountsMigrationKeepsTheMapPG(t *testing.T) {
	s, root := profileStore(t)
	pool, _ := s.Pool()
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		DROP TABLE account_spans, account_bindings, accounts;
		DROP FUNCTION account_bindings_follow_group, account_bindings_follow_project CASCADE;
		ALTER TABLE profile_journal DROP CONSTRAINT profile_journal_entity_check;
		ALTER TABLE profile_journal ADD CONSTRAINT profile_journal_entity_check CHECK (entity IN ('contour', 'group', 'project'));
		INSERT INTO profiles (id, name, config_dir) VALUES (9001, 'work', '`+root+`');
		INSERT INTO profile_groups (id, profile_id, name) VALUES (9001, 9001, 'services');
		INSERT INTO profile_projects (id, group_id, name, path) VALUES (9001, 9001, 'app', '`+filepath.Join(root, "aacpanel")+`');
		INSERT INTO profile_journal (entity, entity_id, name, op) VALUES ('project', 9001, 'app', 'create')`); err != nil {
		t.Fatal(err)
	}
	body, err := migrations.FS.ReadFile("080_accounts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(body)); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM profiles p JOIN profile_groups g ON g.profile_id = p.id
		JOIN profile_projects pr ON pr.group_id = g.id JOIN profile_journal j ON j.entity_id = pr.id
		WHERE p.id = 9001`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("the map after the migration: %d rows, %v", kept, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO accounts (id, profile_id, agent, name) VALUES (9001, 9001, 'claude', 'one');
		INSERT INTO account_bindings (agent, account_id, project_id) VALUES ('claude', 9001, 9001);
		INSERT INTO profile_journal (entity, entity_id, name, op) VALUES ('account', 9001, 'one', 'create'), ('binding', 1, 'one', 'create')`); err != nil {
		t.Fatalf("the new tables or the journal refuse: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO account_bindings (agent, account_id, project_id) VALUES ('codex', 9001, 9001)`); err == nil {
		t.Error("a binding of codex to an account of claude went in")
	}
}
