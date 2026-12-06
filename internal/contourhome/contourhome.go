// Package contourhome lays out the homes of an agent in a working contour:
// several accounts of one provider sharing everything but their sign-in. The
// agent's directory of the contour holds shared/, what all its accounts
// share — projects, sessions, plugins, settings, history — and
// accounts/<account>/, each account's home: the entries the agent keeps for
// an account of its own, and a link to every other entry of shared/. An
// account's home is a shadow of shared/ (package shadow).
//
// claude and codex write some files through a temporary one and a rename, and
// a link written over that way turns into a file of the account's: the
// account drifts apart from the rest without a word. The guard finds such
// entries and brings them back into shared/, the newer copy winning and the
// other kept in detached/<account>/, so nothing an agent wrote is lost.
package contourhome

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"aacpanel/internal/shadow"
)

// Dir is the directory of the working contours in the panel's root.
const Dir = "contours"

// own is what an agent keeps for each account of its own, by the agent: its
// sign-in, and the files it writes about the account. A file written through
// a temporary and a rename is a pattern taking the temporary too, else a
// guard in the middle of the write would carry the temporary into shared/.
var own = map[string][]string{
	// The policies of the account claude fetches (remote settings, policy
	// limits, each with its signature and stamp) and the limits the status
	// line writes are the account's; .claude.json is rewritten by rename.
	// The daemon of claude --bg keeps its key and its roster of sessions in
	// daemon/, its log, its lock and the status its supervisor writes beside
	// it, and in jobs/ the background sessions it starts again after a
	// restart: a daemon of another account on them would take this one's
	// sessions for its own, and one lock would hold one daemon of the two.
	// daemon.json names the workers it runs — scheduled tasks, remote
	// control of a directory — and every account's daemon would run each one
	// shared there.
	"claude": {".credentials.json*", ".claude.json*", "remote-settings.json*", "policy-limits.json*", "rate-limits.json*", "backups",
		"daemon", "daemon.json*", "daemon.lock*", "daemon.log*", "daemon.status.json*", "jobs"},
	// Two daemons on one control socket would take each other's clients.
	"codex": {"auth.json*", "auth.lock", "app-server-*", "ipc"},
	// agy's home is the whole of its data directory, and none of it is
	// shared: its conversations are SQLite databases, whose journals lie
	// beside the path a database is opened by, so two homes opening one
	// through links would write two journals of it. Its sign-in is the
	// host's, in the Secret Service, and not in the home at all.
	"agy": {"*"},
}

// companions are the files SQLite keeps beside a database: the write-ahead
// log, its index and the rollback journal. SQLite names them by the real path
// of the database, not by the link a home opens it through, so a database of
// shared/ has them in shared/ and no home reads them by its own path. A home
// does not link them: the link would lead nowhere once SQLite drops the file,
// and a home between two guards would look out of line with shared/.
var companions = []string{"*-wal", "*-shm", "*-journal"}

// journals are the files of an agent, by their name in a home, that the
// daemon of every account appends lines of its own to and holds open while it
// runs. shared/ has each before a daemon starts, empty if need be, so every
// home links it: a daemon that finds no link starts a copy of the account's,
// and the other accounts see none of its lines.
var journals = map[string][]string{
	// What was typed into the sessions.
	"claude": {"history.jsonl"},
	// The names of threads, and what was typed into them.
	"codex": {"session_index.jsonl", "history.jsonl"},
}

// startDirs are the directories an agent makes in its configuration
// directory at the start of every run of it — a session, and the probe of
// the limits the executor starts on an account — and shares between the
// accounts. shared/ has each before, empty if need be, so every home links
// it: a run on a home without the link makes a directory of the account's
// own, and the home is out of line with shared/ until a guard brings it
// back. claude keeps there the keys its sessions message each other by.
var startDirs = map[string][]string{
	"claude": {"sessions"},
}

// merged are the journals two copies of which are two halves, not two
// versions of a file: the guard merges them line by line, where keeping one
// would lose what the other account wrote. codex trims history.jsonl to its
// history.max_bytes from the oldest line, and claude prunes its own past
// the days it keeps; a merge would bring back what they dropped: of two
// copies of either the newer wins, as of any file.
var merged = map[string][]string{
	"codex": {"session_index.jsonl"},
}

// Agent is the directory of one agent in a working contour.
type Agent struct {
	Dir, Name string
}

// Of is the directory of the agent in the contour of the panel's root.
func Of(root, contour, agent string) (Agent, error) {
	if !Known(agent) {
		return Agent{}, fmt.Errorf("no layout of a working contour for the agent %q", agent)
	}
	if err := Name(contour); err != nil {
		return Agent{}, err
	}
	if !filepath.IsAbs(root) {
		return Agent{}, fmt.Errorf("the panel's root is an absolute path: %s", root)
	}
	return Agent{Dir: filepath.Join(root, Dir, contour, agent), Name: agent}, nil
}

// Parse reads the contour, the agent and the account off the path of a home
// alone. The service sees the paths of the host without its root, and tells
// a session on an account by them; the host builds a path from the names
// under its own root and never takes one read this way.
func Parse(dir string) (contour, agent, account string, ok bool) {
	if !filepath.IsAbs(dir) {
		return "", "", "", false
	}
	dir = filepath.Clean(dir)
	accounts := filepath.Dir(dir)
	of := filepath.Dir(accounts)
	in := filepath.Dir(of)
	contour, agent, account = filepath.Base(in), filepath.Base(of), filepath.Base(dir)
	if filepath.Base(accounts) != "accounts" || filepath.Base(filepath.Dir(in)) != Dir || !Known(agent) ||
		Name(contour) != nil || Name(account) != nil {
		return "", "", "", false
	}
	return contour, agent, account, true
}

// HomeOf is the home of an account dir is: dir itself, or, for the old place
// of a home moved into a working contour, the home of the contour's first
// account, which the link the move leaves there leads to. The link is read,
// not resolved: it names the home by the path the move built it by, under
// the root as the panel names it, where a path with every link resolved need
// not be. A dir that is neither is no home of an account.
func HomeOf(dir string) (string, bool) {
	if !filepath.IsAbs(dir) {
		return "", false
	}
	home := filepath.Clean(dir)
	if _, _, _, ok := Parse(home); ok {
		return home, true
	}
	to, err := os.Readlink(home)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(home), to)
	}
	home = filepath.Clean(to)
	_, _, _, ok := Parse(home)
	return home, ok
}

// SharedOf is shared/ of the agent whose home of an account dir is, by
// HomeOf.
func SharedOf(dir string) (string, bool) {
	home, ok := HomeOf(dir)
	if !ok {
		return "", false
	}
	return filepath.Join(filepath.Dir(filepath.Dir(home)), "shared"), true
}

// Shared is what the accounts of the agent share.
func (a Agent) Shared() string { return filepath.Join(a.Dir, "shared") }

// Account is the home of the account.
func (a Agent) Account(name string) string { return filepath.Join(a.Dir, "accounts", name) }

// Detached keeps the copies the guard took out of the way for the account.
func (a Agent) Detached(name string) string { return filepath.Join(a.Dir, "detached", name) }

// Result is what a guard did, or would do. Linked are the names given a link
// to shared/, a missing one or one the agent wrote over; Unlinked are links
// taken out because their entry left shared/, or because the agent keeps the
// name for each account now (see unshare). Returned are the paths, in the
// account's home, whose copy became the shared one — new to shared/ or newer
// than its copy; Detached are the paths one copy of which went to the
// backup: the shared one when the path is Returned too, else the account's.
// Merged are the journals whose account's copy differed from the shared one
// and gave it the lines it lacked; the account's copy is gone, not detached.
// Mended are the links, by their path in shared/ or in the account's home,
// pointed from an account's home back into shared/ (see Mend). Foreign are
// entries the guard leaves alone: a link leading anywhere but shared/<name>.
// Held are journals of the account's own its daemon holds open: they wait
// for the daemon to stop, as a copy taken aside would take what it writes
// next along.
type Result struct {
	Linked, Unlinked, Returned, Detached, Merged, Mended, Foreign, Held []string
}

// Clean tells whether a guard has nothing to do.
func (r Result) Clean() bool {
	return len(r.Linked) == 0 && len(r.Unlinked) == 0 && len(r.Returned) == 0 && len(r.Detached) == 0 &&
		len(r.Merged) == 0 && len(r.Mended) == 0
}

// Make makes the home of the account, and shared/ when the agent has none
// yet, for the user alone: a link to every entry of shared/ but those the
// agent keeps for the account, which the agent itself makes. An account
// already there is guarded.
func (a Agent) Make(account string) (Result, error) {
	if err := Name(account); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(a.Shared(), 0o700); err != nil {
		return Result{}, err
	}
	return a.guard(account, true, true)
}

// Owns tells whether the agent keeps an entry of the name for each account of
// its own, apart from shared/.
func (a Agent) Owns(name string) bool {
	return slices.ContainsFunc(own[a.Name], func(p string) bool {
		ok, _ := filepath.Match(p, name)
		return ok
	})
}

// Adopt makes the home of the first account over a shared/ that was the
// agent's one home until now, renamed into place whole: what the agent keeps
// for an account — its sign-in among it — moves out of shared/ into the
// account's home, and the rest is linked as Make links it. Moved are the
// names that went; an adoption that stopped halfway goes on, as what moved
// is no longer in shared/.
func (a Agent) Adopt(account string) (moved []string, r Result, err error) {
	if err := Name(account); err != nil {
		return nil, r, err
	}
	home := a.Account(account)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, r, err
	}
	entries, err := os.ReadDir(a.Shared())
	if err != nil {
		return nil, r, err
	}
	for _, e := range entries {
		if !a.Owns(e.Name()) {
			continue
		}
		if err := move(filepath.Join(a.Shared(), e.Name()), filepath.Join(home, e.Name())); err != nil {
			return moved, r, err
		}
		moved = append(moved, e.Name())
	}
	r, err = a.Make(account)
	return moved, r, err
}

// Release is Adopt the other way: what the agent wrote over a link of the
// home is guarded back into shared/, what the home keeps of its own goes back
// there too, and the home with its links is gone — shared/ is the agent's one
// home again. The agent has no other account: their sign-ins would be lost
// with their homes. An entry of the home that is neither the account's own
// nor a link to shared/ stops the release, and the home stays. A journal
// shared/ holds empty goes with the home, and so does an empty start
// directory: the guard seeded them for the links, and they hold nothing of
// anybody's.
func (a Agent) Release(account string) (returned []string, err error) {
	if err := Name(account); err != nil {
		return nil, err
	}
	accounts, err := os.ReadDir(filepath.Join(a.Dir, "accounts"))
	if err != nil {
		return nil, err
	}
	for _, e := range accounts {
		if e.Name() != account {
			return nil, fmt.Errorf("the agent %s has the account %q besides %q: its sign-in would be lost", a.Name, e.Name(), account)
		}
	}
	if _, err := a.Guard(account); err != nil {
		return nil, err
	}
	unlock, err := a.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	home := a.Account(account)
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		at := filepath.Join(home, e.Name())
		if a.Owns(e.Name()) {
			if err := move(at, filepath.Join(a.Shared(), e.Name())); err != nil {
				return returned, err
			}
			returned = append(returned, e.Name())
			continue
		}
		if to, err := os.Readlink(at); err != nil || to != filepath.Join(a.Shared(), e.Name()) {
			return returned, fmt.Errorf("%s is neither the account's own nor a link to shared/: it stays, and so does the home", at)
		}
		if err := os.Remove(at); err != nil {
			return returned, err
		}
	}
	if err := os.Remove(home); err != nil {
		return returned, err
	}
	for _, name := range journals[a.Name] {
		at := filepath.Join(a.Shared(), name)
		if info, err := os.Lstat(at); err == nil && info.Mode().IsRegular() && info.Size() == 0 {
			if err := os.Remove(at); err != nil {
				return returned, err
			}
		}
	}
	for _, name := range startDirs[a.Name] {
		at := filepath.Join(a.Shared(), name)
		if info, err := os.Lstat(at); err == nil && info.IsDir() {
			if err := os.Remove(at); err != nil && !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
				return returned, err
			}
		}
	}
	return returned, nil
}

// Guard brings the home of the account in line with shared/: a link to
// every entry of shared/ but the account's own, and to every journal; a link
// whose entry left shared/ goes, and so does a link to an entry the agent
// keeps for each account now; a file or a directory the agent wrote over a
// link comes back into shared/. A copy equal to the shared one is dropped;
// of two that differ the newer one is shared and the other goes to Detached,
// a directory merged entry by entry the same way; two copies of a journal
// that merges are merged line by line, once the account's daemon no longer
// holds its copy open. A link the agent wrote by the path of the home is
// mended as it comes into shared/, and so is every link of shared/ (Mend). A
// name the agent writes again while the guard works keeps the write, for the
// next guard to settle. A link leading elsewhere stays. The guard writes in
// the agent's directory of the contour alone, and a guard run again does
// nothing. A home that is not there is an error of fs.ErrNotExist.
func (a Agent) Guard(account string) (Result, error) { return a.guard(account, true, false) }

// Look is what Guard would do, changing nothing.
func (a Agent) Look(account string) (Result, error) { return a.guard(account, false, false) }

func (a Agent) guard(account string, apply, create bool) (Result, error) {
	var r Result
	if err := Name(account); err != nil {
		return r, err
	}
	dir := a.Account(account)
	if !create {
		if _, err := os.Lstat(dir); err != nil {
			return r, err
		}
	}
	if apply {
		// Accounts of the agent share shared/: two guards settling one
		// entry at once could each back up a copy the other replaces.
		unlock, err := a.lock()
		if err != nil {
			return r, err
		}
		defer unlock()
	}
	seeded, err := a.seed(dir, apply)
	if err != nil {
		return r, err
	}
	keep := own[a.Name]
	tidy := shadow.Look
	if apply {
		tidy = shadow.Tidy
	}
	sr, err := tidy(a.Shared(), dir, append(slices.Clone(keep), companions...)...)
	if err != nil {
		return r, err
	}
	r.Linked, r.Unlinked = sr.Linked, sr.Unlinked
	left, err := a.unlinkCompanions(dir, apply)
	if err != nil {
		return r, err
	}
	r.Unlinked = append(r.Unlinked, left...)
	if !apply {
		// A look seeds nothing, so the shadow saw no journal to link.
		for _, name := range seeded {
			if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
				r.Linked = append(r.Linked, name)
			}
			r.Unlinked = slices.DeleteFunc(r.Unlinked, func(n string) bool { return n == name })
		}
	}
	unshared, err := a.unshare(dir, apply)
	if err != nil {
		return r, err
	}
	r.Unlinked = append(r.Unlinked, unshared...)
	// Ahead of the settling: a settling that stops halfway would otherwise
	// leave the links of shared/ broken until a guard gets through.
	if r.Mended, err = a.mend(a.Shared(), "", apply); err != nil {
		return r, err
	}
	s := settler{
		a: a, detached: a.Detached(account),
		stamp: time.Now().UTC().Format("20060102T150405.000000000Z"), apply: apply, r: &r,
	}
	for _, name := range sr.Apart {
		at := filepath.Join(dir, name)
		info, err := os.Lstat(at)
		if err != nil {
			return r, err
		}
		// A link of the shadow's leads to shared/<name>; shadow named
		// every other one apart.
		if info.Mode()&fs.ModeSymlink != 0 {
			r.Foreign = append(r.Foreign, name)
			continue
		}
		if a.journal(name) && a.daemonRuns(dir) {
			r.Held = append(r.Held, name)
			continue
		}
		mine := at
		if apply {
			// The agent may write the name again while the guard compares:
			// the copy compared leaves the name first, so a write meanwhile
			// lands on a free name and stays. Taken aside into detached/,
			// a copy a guard stopped on is kept, not mistaken for a new
			// entry of the agent's.
			mine = filepath.Join(s.detached, name) + "." + s.stamp + ".settling"
			if err := os.MkdirAll(s.detached, 0o700); err != nil {
				return r, err
			}
			if err := move(at, mine); err != nil {
				return r, err
			}
		}
		if err := s.settle(mine, name); err != nil {
			return r, err
		}
		if apply {
			// A name the agent wrote again is the next guard's to settle.
			if err := os.Symlink(filepath.Join(a.Shared(), name), at); errors.Is(err, fs.ErrExist) {
				continue
			} else if err != nil {
				return r, err
			}
		}
		r.Linked = append(r.Linked, name)
	}
	slices.Sort(r.Linked)
	return r, nil
}

// unlinkCompanions takes out of the home the links to companions of shared/
// a guard made before it left them alone; a file of the name, or a link
// leading elsewhere, stays.
func (a Agent) unlinkCompanions(dir string, apply bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.Type()&fs.ModeSymlink == 0 || !slices.ContainsFunc(companions, func(p string) bool {
			ok, _ := filepath.Match(p, name)
			return ok
		}) {
			continue
		}
		at := filepath.Join(dir, name)
		if to, err := os.Readlink(at); err != nil || to != filepath.Join(a.Shared(), name) {
			continue
		}
		if apply {
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return out, err
			}
		}
		out = append(out, name)
	}
	return out, nil
}

// Mend points every link of shared/ that leads into an account's home, by an
// absolute path, at the same place in shared/ instead. An agent writes a
// link by the path of the home it runs in — codex's daemon a link to its
// current release — and a link into one account's home breaks for every
// account once that home is gone. The path of the home is its own or its old
// place: the link the move into the contour left where the home was, which a
// session started by the old path writes by. A link into what the account
// keeps of its own, or leading anywhere else, stays; so does a link through
// an entry of the home that leads elsewhere — the user's — when shared/ has
// nothing in its place. The new link is relative: a home moved back out of
// the panel's root takes shared/ along under another name. The paths are
// read, never resolved: the home may be gone already. Mended are the links'
// paths in shared/.
func (a Agent) Mend() (mended []string, err error) {
	unlock, err := a.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return a.mend(a.Shared(), "", true)
}

// Unmended are the links Mend would mend, changing nothing.
func (a Agent) Unmended() ([]string, error) { return a.mend(a.Shared(), "", false) }

// readlink reads a link to mend; a test puts a write of the agent's after it.
var readlink = os.Readlink

// mend mends the links under root, the path rel of shared/ (see Mend), and
// tells their paths in shared/. The walk reads the type of an entry off its
// directory and opens nothing but links: shared/ of claude holds tens of
// thousands of files.
func (a Agent) mend(root, rel string, apply bool) ([]string, error) {
	var mended []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// The agents take files out of shared/ while the walk lists it.
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		within, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		at := filepath.Join(rel, within)
		was, err := readlink(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		to, ok := a.mended(at, was)
		if !ok {
			return nil
		}
		if apply {
			if done, err := a.relink(path, was, to); err != nil || !done {
				return err
			}
		}
		mended = append(mended, at)
		return nil
	})
	return mended, err
}

// mended is where a link at the path rel of shared/ leads once mended, if it
// leads into an account's home at all.
func (a Agent) mended(rel, to string) (string, bool) {
	within, ok := a.inHome(to)
	if !ok {
		return "", false
	}
	// The account, the entry of its home, and the path within the entry.
	parts := strings.SplitN(within, string(filepath.Separator), 3)
	if len(parts) < 2 || a.Owns(parts[1]) {
		return "", false
	}
	there := filepath.Join(append([]string{a.Shared()}, parts[1:]...)...)
	if _, err := os.Lstat(there); errors.Is(err, fs.ErrNotExist) && a.elsewhere(parts[0], parts[1]) {
		return "", false
	}
	out, err := filepath.Rel(filepath.Dir(filepath.Join(a.Shared(), rel)), there)
	return out, err == nil
}

// inHome is the path a link leads to within the homes of the accounts —
// the account first — if it lies in one: under accounts/, or under the old
// place of a home, a link to the home the move into the contour left. Each
// directory up the path is read for such a link, not resolved: the path
// passes the links of the home to shared/ on the way.
func (a Agent) inHome(to string) (string, bool) {
	accounts := filepath.Join(a.Dir, "accounts") + string(filepath.Separator)
	to = filepath.Clean(to)
	if within, ok := strings.CutPrefix(to, accounts); ok {
		return within, true
	}
	if !filepath.IsAbs(to) {
		return "", false
	}
	for up := filepath.Dir(to); up != filepath.Dir(up); up = filepath.Dir(up) {
		was, err := os.Readlink(up)
		if err != nil {
			continue
		}
		account, ok := strings.CutPrefix(filepath.Clean(was), accounts)
		if !ok || Name(account) != nil {
			continue
		}
		rest, err := filepath.Rel(up, to)
		return filepath.Join(account, rest), err == nil
	}
	return "", false
}

// elsewhere tells whether the entry of the account's home is a link leading
// anywhere but shared/: the user's, as the guard leaves it.
func (a Agent) elsewhere(account, entry string) bool {
	to, err := os.Readlink(filepath.Join(a.Account(account), entry))
	return err == nil && to != filepath.Join(a.Shared(), entry)
}

// relink points the link at path, read as leading to was, to instead. The
// new link takes the old one's place in one exchange, so no reader finds the
// name missing; what the exchange took out is checked, and a write of the
// agent's meanwhile — another link, or none at all — gets its place back.
// Done tells whether the new link stayed.
func (a Agent) relink(path, was, to string) (done bool, err error) {
	// Beside the lock, out of every home: a guard that dies here leaves it
	// where no agent reads, and the next one takes it out.
	spare := filepath.Join(a.Dir, ".mending")
	if err := os.Remove(spare); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.Symlink(to, spare); err != nil {
		return false, err
	}
	if err := exchange(spare, path); errors.Is(err, fs.ErrNotExist) {
		return false, os.Remove(spare)
	} else if err != nil {
		return false, err
	}
	done = true
	if now, err := os.Readlink(spare); err != nil || now != was {
		if err := exchange(spare, path); err != nil {
			return false, err
		}
		done = false
	}
	return done, os.Remove(spare)
}

// exchange swaps two entries in one step.
func exchange(a, b string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE); err != nil {
		return &os.LinkError{Op: "exchange", Old: a, New: b, Err: err}
	}
	return nil
}

// journal tells whether the path of a home is a journal of the agent's.
func (a Agent) journal(rel string) bool { return slices.Contains(journals[a.Name], rel) }

// merges tells whether two copies of the path of a home merge line by line.
func (a Agent) merges(rel string) bool { return slices.Contains(merged[a.Name], rel) }

// seed gives shared/ the journals and the start directories of the agent it
// lacks, empty, for the shadow to link them (see journals and startDirs). A
// home that holds a copy of its own brings it into shared/ instead, as the
// guard brings any. Seeded are the names shared/ gets, or would get.
func (a Agent) seed(home string, apply bool) (seeded []string, err error) {
	for _, name := range slices.Concat(journals[a.Name], startDirs[a.Name]) {
		common := filepath.Join(a.Shared(), name)
		if _, err := os.Lstat(common); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return seeded, err
		}
		if info, err := os.Lstat(filepath.Join(home, name)); err == nil && info.Mode()&fs.ModeSymlink == 0 {
			continue
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return seeded, err
		}
		seeded = append(seeded, name)
		if !apply {
			continue
		}
		if slices.Contains(startDirs[a.Name], name) {
			if err := os.Mkdir(common, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return seeded, err
			}
			continue
		}
		f, err := os.OpenFile(common, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		} else if err != nil {
			return seeded, err
		}
		if err := f.Close(); err != nil {
			return seeded, err
		}
	}
	return seeded, nil
}

// unshare takes out of the home its links to shared/ of the names the agent
// keeps for each account, left from a layout that shared them. The entry such
// a link leads to becomes the home's own, in one exchange with the link, so
// a daemon running on it finds its files where they were; in the other homes
// the link then leads nowhere and goes, and their agents start entries of
// their own. Unshared are the names whose link went.
func (a Agent) unshare(home string, apply bool) (unshared []string, err error) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Type()&fs.ModeSymlink == 0 || !a.Owns(e.Name()) {
			continue
		}
		at, common := filepath.Join(home, e.Name()), filepath.Join(a.Shared(), e.Name())
		if to, err := os.Readlink(at); err != nil || to != common {
			continue
		}
		unshared = append(unshared, e.Name())
		if !apply {
			continue
		}
		if _, err := os.Lstat(common); err == nil {
			// The link lands in shared/, where it goes next.
			if err := exchange(at, common); err != nil {
				return unshared, err
			}
			at = common
		} else if !errors.Is(err, fs.ErrNotExist) {
			return unshared, err
		}
		if err := os.Remove(at); err != nil {
			return unshared, err
		}
	}
	return unshared, nil
}

// daemonRuns tells whether a daemon of the agent runs on the home.
func (a Agent) daemonRuns(home string) bool { return a.Name == "codex" && CodexRunning(home) }

// CodexSocket is the control socket of the codex daemon of a home: a link to
// where the daemon really listens.
func CodexSocket(home string) string {
	return filepath.Join(home, "app-server-control", "app-server-control.sock")
}

// codexWait bounds the dial that asks whether a codex daemon runs.
const codexWait = time.Second

// CodexRunning says whether a codex daemon of the home takes a connection on
// its control socket. The socket itself says nothing: a daemon that went down
// with its host leaves it behind wherever the restart does not clear /tmp,
// and the connection is refused there until codex starts a daemon on the
// same path. The socket is dialled where it really lies.
func CodexRunning(home string) bool {
	socket, err := filepath.EvalSymlinks(CodexSocket(home))
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("unix", socket, codexWait)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// lock holds the agent's directory of the contour for one guard at a time.
func (a Agent) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(a.Dir, ".guard.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// settler moves what an account holds at a path into shared/, losing
// nothing: it removes only a copy equal to the shared one, and moves never
// replace anything but a shared copy kept in the backup a moment before.
type settler struct {
	a               Agent
	detached, stamp string
	apply           bool
	r               *Result
}

// settle settles the copy at mine of the path rel of the account's home.
func (s settler) settle(mine, rel string) error {
	common := filepath.Join(s.a.Shared(), rel)
	mi, err := os.Lstat(mine)
	if err != nil {
		return err
	}
	ci, err := os.Lstat(common)
	if errors.Is(err, fs.ErrNotExist) {
		s.r.Returned = append(s.r.Returned, rel)
		if err := s.mend(mine, rel); err != nil {
			return err
		}
		return s.do(func() error { return move(mine, common) })
	} else if err != nil {
		return err
	}
	if mi.IsDir() && ci.IsDir() {
		es, err := os.ReadDir(mine)
		if err != nil {
			return err
		}
		for _, e := range es {
			if err := s.settle(filepath.Join(mine, e.Name()), filepath.Join(rel, e.Name())); err != nil {
				return err
			}
		}
		return s.do(func() error { return os.Remove(mine) })
	}
	if same, err := s.same(mine, mi, common, ci, rel); err != nil {
		return err
	} else if same {
		return s.do(func() error { return os.Remove(mine) })
	}
	if s.a.merges(rel) && mi.Mode().IsRegular() && ci.Mode().IsRegular() {
		s.r.Merged = append(s.r.Merged, rel)
		return s.do(func() error { return merge(mine, common) })
	}
	backup := filepath.Join(s.detached, rel) + "." + s.stamp
	s.r.Detached = append(s.r.Detached, rel)
	if !mi.IsDir() && !ci.IsDir() && mi.ModTime().After(ci.ModTime()) {
		s.r.Returned = append(s.r.Returned, rel)
		if err := s.mend(mine, rel); err != nil {
			return err
		}
		// The shared copy stays in place under a second name until the
		// account's replaces it: the other accounts never find it missing.
		return s.do(func() error {
			if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
				return err
			}
			if err := os.Link(common, backup); err != nil {
				return err
			}
			return os.Rename(mine, common)
		})
	}
	return s.do(func() error {
		if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
			return err
		}
		return move(mine, backup)
	})
}

func (s settler) do(f func() error) error {
	if !s.apply {
		return nil
	}
	return f()
}

// mend mends the links of the copy at mine before it goes to shared/rel.
// Aside in detached/, the copy is the guard's alone until then.
func (s settler) mend(mine, rel string) error {
	mended, err := s.a.mend(mine, rel, s.apply)
	s.r.Mended = append(s.r.Mended, mended...)
	return err
}

// same tells whether the account's copy is the shared one. Links compare by
// where they lead once mended: the account's, written by the path of its
// home, is not mended yet, and a look mends neither.
func (s settler) same(mine string, mi fs.FileInfo, common string, ci fs.FileInfo, rel string) (bool, error) {
	if mi.Mode()&fs.ModeSymlink == 0 || ci.Mode()&fs.ModeSymlink == 0 {
		return compare(mine, mi, common, ci)
	}
	var to [2]string
	for i, path := range []string{mine, common} {
		was, err := os.Readlink(path)
		if err != nil {
			return false, err
		}
		to[i] = was
		if m, ok := s.a.mended(rel, was); ok {
			to[i] = m
		}
	}
	return to[0] == to[1], nil
}

// readAll reads a copy of a journal; a test puts a write of the agent's
// after it.
var readAll = os.ReadFile

// merge appends to the shared copy of a journal the lines of the account's
// it lacks, in their order, and takes the account's copy out. The lines go
// in one write at the end of the file, so a line the agent appends to the
// shared copy meanwhile lands before or after them, never under them.
func merge(mine, common string) error {
	have, err := readAll(common)
	if err != nil {
		return err
	}
	theirs, err := readAll(mine)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, line := range lines(have) {
		seen[line] = true
	}
	var add []byte
	for _, line := range lines(theirs) {
		if seen[line] {
			continue
		}
		seen[line] = true
		add = append(append(add, line...), '\n')
	}
	if len(add) > 0 {
		if err := appendLines(common, add); err != nil {
			return err
		}
	}
	return os.Remove(mine)
}

// lines are the lines of a journal, the last one without its end among them.
func lines(raw []byte) []string {
	return slices.DeleteFunc(strings.Split(string(raw), "\n"), func(l string) bool { return l == "" })
}

// appendLines writes the lines at the end of the file in one write.
func appendLines(path string, add []byte) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && st.Size() > 0 {
		// A last line left without its end would take the first line added
		// as its tail.
		last := make([]byte, 1)
		if _, err = f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			add = append([]byte{'\n'}, add...)
		}
	}
	if err == nil {
		_, err = f.Write(add)
	}
	return errors.Join(err, f.Close())
}

// move renames, refusing to replace what is there.
func move(from, to string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "move", Old: from, New: to, Err: err}
	}
	return nil
}

// compare is equal; a test puts a write of the agent's in its middle.
var compare = equal

// equal tells whether two entries are files of the same bytes; two links
// the settler compares itself. Nothing else is opened — a pipe would block.
func equal(a string, ai fs.FileInfo, b string, bi fs.FileInfo) (bool, error) {
	if !ai.Mode().IsRegular() || !bi.Mode().IsRegular() || ai.Size() != bi.Size() {
		return false, nil
	}
	return sameBytes(a, b)
}

func sameBytes(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	ba, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		for _, err := range []error{ea, eb} {
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return false, err
			}
		}
		// Equal reads end together: a short read ends both files.
		if ea != nil {
			return true, nil
		}
	}
}

// nameMax is the longest name of a file most file systems take, in bytes.
const nameMax = 255

// Name refuses a name of a contour or an account that is not a plain entry
// of a directory: letters, digits, spaces, dashes, underscores and dots, no
// dot first — no hidden entry, no way up — and no space at either end.
func Name(name string) error {
	switch {
	case name == "":
		return errors.New("a name of a contour or an account is empty")
	case len(name) > nameMax:
		return fmt.Errorf("the name %q is longer than %d bytes a directory takes", name, nameMax)
	case strings.HasPrefix(name, ".") || strings.Contains(name, ".."):
		return fmt.Errorf("the name %q starts with a dot or holds two: a hidden entry or a way up, not a directory", name)
	case strings.TrimSpace(name) != name:
		return fmt.Errorf("the name %q starts or ends with a space", name)
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -_.", r) {
			return fmt.Errorf("the name %q holds %q: a directory of a contour or an account takes letters, digits, "+
				"spaces, dashes, underscores and dots", name, r)
		}
	}
	return nil
}

// Known tells whether the table knows the agent: only its accounts have homes.
func Known(agent string) bool {
	_, ok := own[agent]
	return ok
}
