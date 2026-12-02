package install

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The kinds the steps of the machine record. Data — the database volume,
// the .env with the password that opens it, the state directory — is not
// taken back by its undo: it names what is left and how to delete it, and
// deleting it is the person's choice at uninstall.
const (
	File     Kind = "file"     // a file; meta: created, orig=<backup>, replaced, data, sha=
	Pkg      Kind = "pkg"      // an apt package, or an agent by its vendor's installer (meta native); never removed, only named
	Group    Kind = "group"    // "docker <user>"; never taken back, only named
	Linger   Kind = "linger"   // linger of the user, turned on by the installer
	SysUnit  Kind = "sysunit"  // the collector's unit in /etc/systemd/system
	UserUnit Kind = "userunit" // a unit in ~/.config/systemd/user
	Enabled  Kind = "enabled"  // "system <unit>" or "user <unit>"
	Compose  Kind = "compose"  // the compose project of the panel
	Volume   Kind = "volume"   // a docker volume of data
	Image    Kind = "image"    // an image built on this machine
	EnvKey   Kind = "envkey"   // a key of the .env the installer set; it goes with the .env
	DBRole   Kind = "dbrole"   // a role in the database; it goes with the volume
	Rev      Kind = "rev"      // the commit a run installed
	Profile  Kind = "profile"  // an entry of the map; it lives in the database and goes with its volume

	Relocated Kind = "moved"     // a piece of the configuration migrate moved: its new place; meta: from=<old place>, which holds a link until finish
	Rewrote   Kind = "rewrote"   // a file migrate pointed at a moved piece; meta: orig=<copy kept aside>
	Migration Kind = "migration" // "finished": migrate finish took the links away, and rollback is closed

	// The old place of a home contour moved into the panel's root, a link to
	// the home of its first account since; meta: agent=, contour=, account=,
	// the names escaped. The contour is the person's data, left by its own
	// question at uninstall: contour rollback is what moves it back.
	ContourMoved Kind = "contour"
)

// The undos join the map in init: an undo that runs root.sh records what
// root.sh prints, Record looks the kind up in undos, and a map literal
// that led back to itself would not compile. Each agent brings the undos of
// the kinds its wiring records, and each part of the kit those of its own.
func init() {
	for k, undo := range map[Kind]func(*Run, Entry) error{
		File: undoFile, Pkg: undoPkg, Group: undoGroup, Linger: undoRoot, SysUnit: undoRoot,
		UserUnit: undoUserUnit, Enabled: undoEnabled, Compose: undoCompose, Volume: undoVolume,
		Image: undoImage, EnvKey: undoNothing, DBRole: undoNothing, Rev: undoNothing, Profile: undoNothing,
		Relocated: undoMoved, Rewrote: undoRewrote, Migration: undoNothing, ContourMoved: undoNothing,
	} {
		undos[k] = undo
	}
	for _, a := range agents {
		maps.Copy(undos, a.undos())
	}
	for _, p := range parts {
		maps.Copy(undos, p.undos())
	}
}

// undoNothing is the undo of a line that stands for a part of something
// else: a key of the .env goes with the .env, a role with its volume.
func undoNothing(*Run, Entry) error { return nil }

func undoFile(r *Run, e Entry) error {
	switch {
	case metaHas(e.Meta, "data"):
		r.Say(Note, e.Target+" is left: it holds what the panel's data needs; delete it by hand if the data goes")
		return nil
	case metaHas(e.Meta, "replaced"):
		r.Say(Note, e.Target+" is left: it was there before the installer, which kept no copy")
		return nil
	}
	if orig := metaValue(e.Meta, "orig"); orig != "" && orig != "absent" {
		raw, err := os.ReadFile(orig)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		st, err := os.Stat(orig)
		if err != nil {
			return err
		}
		return writeFile(e.Target, raw, st.Mode().Perm())
	}
	return removeIfThere(e.Target)
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func undoPkg(r *Run, e Entry) error {
	r.Say(Note, e.Target+" was installed "+pkgHow(e)+" and stays: "+pkgRemove(e))
	return nil
}

// pkgHow is how the installer put a program on the machine, and pkgRemove
// the command that takes it away: apt's, or the vendor's installer of an
// agent, as the agent knows it.
func pkgHow(e Entry) string {
	if a, ok := agentNamed(e.Target); ok && metaHas(e.Meta, "native") {
		how, _ := a.native()
		return how
	}
	return "with apt"
}

func pkgRemove(e Entry) string {
	if a, ok := agentNamed(e.Target); ok && metaHas(e.Meta, "native") {
		_, remove := a.native()
		return remove
	}
	return "sudo apt remove " + e.Target
}

// pkgName is the program as uninstall names it among what it leaves.
func pkgName(e Entry) string {
	if metaHas(e.Meta, "native") {
		return e.Target + ", installed " + pkgHow(e)
	}
	return "the apt package " + e.Target
}

func undoGroup(r *Run, e Entry) error {
	group, user, _ := strings.Cut(e.Target, " ")
	r.Say(Note, user+" stays in the group "+group+": sudo gpasswd -d "+user+" "+group)
	return nil
}

// undoRoot takes back what root.sh made: the collector's unit, and linger
// when the installer turned it on.
func undoRoot(r *Run, e Entry) error {
	if r.Place == nil {
		return errors.New("this run does not know whose " + e.Kind + " " + e.Target + " it is")
	}
	args := []string{"remove", "--user", r.Place.User}
	if e.Kind == string(Linger) {
		if !metaHas(e.Meta, "by-installer") {
			return nil
		}
		args = append(args, "--linger")
	}
	return r.AsRoot("Root command", "Disables the collector and removes its unit.", args...)
}

func undoEnabled(r *Run, e Entry) error {
	scope, unit, _ := strings.Cut(e.Target, " ")
	if scope == "system" {
		return undoRoot(r, e)
	}
	return userctl(r, "disable", "--now", unit)
}

// userctl runs systemctl --user for an undo: a unit that is gone already
// is what the undo wanted.
func userctl(r *Run, args ...string) error {
	_, err := r.Exec(Cmd{Argv: append([]string{"systemctl", "--user"}, args...), Limit: time.Minute})
	if err != nil && gone(err, "does not exist", "not loaded", "not found") {
		return nil
	}
	return err
}

func undoUserUnit(r *Run, e Entry) error {
	if err := userctl(r, "disable", "--now", filepath.Base(e.Target)); err != nil {
		return err
	}
	if err := undoFile(r, e); err != nil {
		return err
	}
	return userctl(r, "daemon-reload")
}

func undoCompose(r *Run, e Entry) error {
	if r.Place == nil {
		return errors.New("this run does not know the clone of the compose project " + e.Target)
	}
	_, err := r.Exec(Cmd{Argv: []string{"docker", "compose", "down", "--rmi", "local"}, Dir: r.Place.Clone})
	return err
}

func undoVolume(r *Run, e Entry) error {
	r.Say(Note, "the volume "+e.Target+" is left with its data: docker volume rm "+e.Target+" deletes it")
	return nil
}

// undoImage removes an image the install built or pulled. One a container
// of something else runs from stays: it is not the panel's alone any more.
func undoImage(r *Run, e Entry) error {
	_, err := r.Exec(Cmd{Argv: []string{"docker", "image", "rm", e.Target}, Limit: time.Minute})
	switch {
	case err == nil, gone(err, "no such image"):
		return nil
	case gone(err, "conflict", "being used", "is using"):
		r.Say(Note, "the image "+e.Target+" is left: a container of something else uses it")
		return nil
	}
	return err
}

// gone tells whether a command failed only because what it was to remove is
// not there: the undo of a change that never happened.
func gone(err error, says ...string) bool {
	var fl *Failure
	if !errors.As(err, &fl) {
		return false
	}
	low := strings.ToLower(fl.Stderr)
	for _, s := range says {
		if strings.Contains(low, strings.ToLower(s)) {
			return true
		}
	}
	return false
}
