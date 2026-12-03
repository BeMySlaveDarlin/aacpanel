package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// A contour may have no configuration directory of its own — one of accounts
// alone, a codex or agy contour of the installer — and keeps ” for it: it is
// made, listed and journaled with none, takes a directory and gives it up
// again, while a relative path stays refused by the service and by the
// database alike.
func TestAContourWithoutConfigDirPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := t.Context()

	p, err := s.CreateProfile(ctx, edit("work", ""))
	if err != nil {
		t.Fatalf("a contour with no config directory was not made: %v", err)
	}
	if p.ConfigDir != "" {
		t.Errorf("the contour was made with %q", p.ConfigDir)
	}
	if tree := mustTree(t, s); len(tree) != 1 || tree[0].Name != "work" || tree[0].ConfigDir != "" {
		t.Errorf("the map lists %+v", tree)
	}

	dir := filepath.Join(root, ".claude-work")
	if p, err = s.UpdateProfile(ctx, p.ID, ProfileEdit{ConfigDir: &dir}); err != nil || p.ConfigDir != dir {
		t.Fatalf("the contour took %q, %v; meant %q", p.ConfigDir, err, dir)
	}
	none := ""
	if p, err = s.UpdateProfile(ctx, p.ID, ProfileEdit{ConfigDir: &none}); err != nil || p.ConfigDir != "" {
		t.Fatalf("the contour gave up its directory as %q, %v", p.ConfigDir, err)
	}
	name := "job"
	if p, err = s.UpdateProfile(ctx, p.ID, ProfileEdit{Name: &name}); err != nil || p.ConfigDir != "" {
		t.Errorf("a rename left the directory %q, %v", p.ConfigDir, err)
	}

	journal, err := s.Journal(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var gaveUp bool
	for _, e := range journal {
		for _, c := range e.Changes {
			if e.Entity == journalContour && c.Key == "configDir" && c.From == dir && c.To == nil {
				gaveUp = true
			}
		}
	}
	if !gaveUp {
		t.Errorf("the journal does not say the directory was given up: %+v", journal)
	}

	relative := "work/.claude"
	if _, err := s.CreateProfile(ctx, edit("relative", relative)); !errors.As(err, new(ErrBadRequest)) {
		t.Errorf("a relative directory gave %v, meant a refusal of the request", err)
	}
	_, err = mustPool(t, s).Exec(ctx, `INSERT INTO profiles (name, config_dir) VALUES ('relative', $1)`, relative)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23514" || !strings.Contains(pg.ConstraintName, "config_dir") {
		t.Errorf("the database took a relative directory: %v", err)
	}
}

// A project moves to another contour with its Claude history, and a contour
// with no directory of its own has none to move it from or into: its history
// lies with its accounts. The move is refused before anything is asked of the
// host, and two such contours are two contours, not one.
func TestATransferNeedsTheDirectoriesOfBothContoursPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := t.Context()
	with := mustProfile(t, s, "with", filepath.Join(root, ".claude-with"), 0)
	work := mustProfile(t, s, "work", "", 1)
	job := mustProfile(t, s, "job", "", 2)
	groups := map[string]ProfileGroup{}
	for _, p := range []Profile{with, work, job} {
		groups[p.Name] = mustGroup(t, s, p.ID, p.Name, 0)
	}
	shop := mustProject(t, s, groups["work"].ID, "shop", filepath.Join(root, "aacpanel"), 0)
	labs := mustProject(t, s, groups["with"].ID, "labs", filepath.Join(root, "Labs"), 0)

	for _, c := range []struct {
		project  ProfileProject
		from, to string
		without  string
	}{{shop, "work", "job", "work"}, {shop, "work", "with", "work"}, {labs, "with", "work", "work"}} {
		asked := false
		_, err := s.TransferProject(ctx, c.project.ID, groups[c.to].ID, func(ProfileProject, string, string) (func() error, error) {
			asked = true
			return func() error { return nil }, nil
		})
		if asked || !errors.As(err, new(ErrBadRequest)) ||
			!strings.Contains(err.Error(), `contour "`+c.without+`" has no configuration directory`) {
			t.Errorf("a move from %s to %s asked the host %v and gave %v", c.from, c.to, asked, err)
		}
		if tree := mustTree(t, s); groupOf(tree, c.project.ID) != groups[c.from].ID {
			t.Errorf("a refused move from %s left the project in group %d", c.from, groupOf(tree, c.project.ID))
		}
	}
}

func groupOf(tree []Profile, project int) int {
	for _, p := range tree {
		for _, g := range p.Groups {
			for _, pr := range g.Projects {
				if pr.ID == project {
					return g.ID
				}
			}
		}
	}
	return 0
}
