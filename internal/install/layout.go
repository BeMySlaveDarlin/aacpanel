package install

import (
	"fmt"
	"os"
	"path/filepath"
)

func (in *Install) layoutDirs() []string {
	p := in.paths()
	dirs := []string{filepath.Dir(p.Executor()), filepath.Join(p.Root(), "host"), p.State(), p.Stream(), p.Files(), p.Config(), p.Cache(), p.Install()}
	if in.userState() {
		dirs = append(dirs, in.state())
	}
	return dirs
}

// The marker redirects every process, so publish it only after all of its
// directories exist and before the root step starts the collector.
func (in *Install) layoutStep() *Step {
	marker := filepath.Join(in.paths().Root(), "layout")
	return &Step{ID: "layout", Title: "Panel directories",
		Done: func(*Run) (bool, error) {
			if st, err := in.M.Stat(in.paths().Root()); err != nil || st.Mode.Perm() != 0o700 {
				return false, nil
			}
			if pathsFor(in.M.Env, in.home()).Layout() != 1 {
				return false, nil
			}
			for _, dir := range in.layoutDirs() {
				if st, err := in.M.Stat(dir); err != nil || !st.Mode.IsDir() {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			root := in.paths().Root()
			if err := in.makeDirs(r, root); err != nil {
				return err
			}
			// The bootstrap may have made the root before this run; its mode
			// must protect every private file regardless of the home's mode.
			if err := os.Chmod(root, 0o700); err != nil {
				return err
			}
			for _, dir := range in.layoutDirs() {
				if err := in.makeDirs(r, dir); err != nil {
					return err
				}
				if st, err := os.Stat(dir); err != nil || !st.IsDir() {
					return fmt.Errorf("%s is not a directory", dir)
				}
			}
			if err := in.touch(r, File, marker, ""); err != nil {
				return err
			}
			return writeFile(marker, []byte("1\n"), 0o600)
		},
		Verify: func(*Run) error {
			if st, err := in.M.Stat(in.paths().Root()); err != nil || st.Mode.Perm() != 0o700 {
				return fmt.Errorf("%s is not private to the installing user", in.paths().Root())
			}
			if pathsFor(in.M.Env, in.home()).Layout() != 1 {
				return fmt.Errorf("%s does not select the installed layout", marker)
			}
			return nil
		},
		Undo: UndoKind,
	}
}
