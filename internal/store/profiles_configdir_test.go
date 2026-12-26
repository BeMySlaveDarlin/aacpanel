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

// A project moves between any two contours, including contours without a
// Claude config directory (the service decides whether Claude history moves).
// Same contour and shared non-empty config directory are still refused.
func TestATransferWorksAcrossContoursWithoutConfigDirPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := t.Context()
	with := mustProfile(t, s, "with", filepath.Join(root, ".claude-with"), 0)
	work := mustProfile(t, s, "work", "", 1)
	job := mustProfile(t, s, "job", "", 2)
	groups := map[string]ProfileGroup{}
	for _, p := range []Profile{with, work, job} {
		groups[p.Name] = mustGroup(t, s, p.ID, p.Name, 0)
	}
	sameGroup := mustGroup(t, s, work.ID, "work-2", 1)
	shop := mustProject(t, s, groups["work"].ID, "shop", filepath.Join(root, "aacpanel"), 0)

	// Same contour stays refused.
	if _, err := s.TransferProject(ctx, shop.ID, sameGroup.ID, func(ProfileProject, string, string) (func() error, error) {
		t.Fatal("same-contour transfer must not call move callback")
		return nil, nil
	}); !errors.As(err, new(ErrBadRequest)) {
		t.Errorf("same-contour transfer gave %v, want bad request", err)
	}

	// empty -> empty, empty -> with, with -> empty all succeed and invoke callback.
	for _, c := range []struct {
		from, to, wantFrom, wantTo string
	}{
		{"work", "job", "", ""},
		{"job", "with", "", filepath.Join(root, ".claude-with")},
		{"with", "work", filepath.Join(root, ".claude-with"), ""},
	} {
		asked := false
		_, err := s.TransferProject(ctx, shop.ID, groups[c.to].ID, func(_ ProfileProject, from, to string) (func() error, error) {
			asked = true
			if from != c.wantFrom || to != c.wantTo {
				t.Errorf("move %s->%s got (%q, %q), want (%q, %q)", c.from, c.to, from, to, c.wantFrom, c.wantTo)
			}
			return func() error { return nil }, nil
		})
		if err != nil || !asked {
			t.Errorf("move %s->%s asked=%v err=%v", c.from, c.to, asked, err)
		}
		if tree := mustTree(t, s); groupOf(tree, shop.ID) != groups[c.to].ID {
			t.Errorf("move %s->%s left project in group %d, want %d", c.from, c.to, groupOf(tree, shop.ID), groups[c.to].ID)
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
