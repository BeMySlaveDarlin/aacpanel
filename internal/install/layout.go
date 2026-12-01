package install

import (
	"fmt"
	"os"
	"path/filepath"
)

// layoutDirs are the directories of the configuration, one a consumer: the
// container mounts the host description's alone, and the TLS answers and
// the ACME account never reach it. Everything else of the panel stays where
// every installation keeps it.
func (in *Install) layoutDirs() []string {
	return []string{filepath.Dir(in.hostEnvPath()), filepath.Dir(in.tlsConfigPath()), in.paths().Lego()}
}

// The marker redirects every process, so publish it only after all of its
// directories exist and before the root step starts the collector.
func (in *Install) layoutStep() *Step {
	marker := filepath.Join(in.paths().Root(), "layout")
	return &Step{ID: "layout", Title: "Panel configuration",
		Done: func(*Run) (bool, error) {
			if in.f().rootUnfit(in.M) != "" {
				return false, nil
			}
			if st, err := in.M.Stat(in.paths().Root()); err != nil || st.Mode.Perm() != 0o700 {
				return false, nil
			}
			if pathsFor(in.M.Env, in.home()).Layout() != 1 {
				return false, nil
			}
			for _, dir := range in.layoutDirs() {
				if st, err := in.M.Stat(dir); err != nil || !st.Mode.IsDir() || st.Mode.Perm() != 0o700 {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			root := in.paths().Root()
			// Refused before anything is made: the home is not the panel's.
			if why := in.f().rootUnfit(in.M); why != "" {
				return &Failed{Diagnosis: root + " cannot hold the panel's configuration: " + why, Fix: []string{rootFix}}
			}
			if err := in.makeDirs(r, root); err != nil {
				return err
			}
			// A root made before this run may be open to others; its mode must
			// protect the configuration regardless of the home's mode.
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
				if err := os.Chmod(dir, 0o700); err != nil {
					return err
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
