// Package hostproc reads what the kernel shows of a process only to a reader
// it would let trace it: the environment, the working directory and the
// files held open. Every such read in the panel goes through here.
//
// The executor cannot read them for itself. In the user manager of systemd,
// every setting of a unit that needs a mount namespace of its own —
// ProtectKernelTunables, ProtectControlGroups, InaccessiblePaths in the
// executor's — brings PrivateUsers along, and the executor runs in a user
// namespace of its own. The kernel lets a reader there trace no process of
// the namespace above, so /proc/<pid>/environ, cwd, exe and fd of every
// process it did not start are refused to it, while stat, comm and cmdline
// are not. Read there, every session would run on the first account of its
// contour and every daemon of codex would be gone. A reader in a namespace of
// its own asks the collector instead: a system unit of the same user in no
// namespace of its own, which reads the few variables named in agent/seen.py
// and the working directory, and nothing else.
//
// A collector that does not answer leaves the reading as it was, refused,
// and the journal says so once.
package hostproc

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aacpanel/internal/seen"
)

// askTimeout bounds one question to the collector; it answers in well under
// a millisecond.
const askTimeout = time.Second

// unanswered is whether the last question to the collector went unanswered,
// for the journal to say so once and not on every reading.
var unanswered atomic.Bool

// told keeps the variables the collector read, by the process, its start and
// the name, under the /proc the process was found in: the environment a process started with does not change, and the
// executor reads the account of every session in a shared directory on each
// send. Asked anew each time, a collector busy with a pass of its own would
// hold every send for as many answers as there are sessions.
var (
	told   = map[string]string{}
	toldMu sync.Mutex
)

// maxTold bounds told: past it, the processes of the past are forgotten.
const maxTold = 1024

// Getenv is a variable of the environment a process started with, read
// under root, empty when it has none or it cannot be read.
func Getenv(root string, pid int, name string) string {
	value, _ := LookupEnv(root, pid, name)
	return value
}

// LookupEnv is a variable of the environment a process started with, read
// under root, and whether the environment was read at all: a process that has
// no such variable is told from one nobody could read.
func LookupEnv(root string, pid int, name string) (string, bool) {
	if confined(root) {
		if value, read, answered := ask(root, pid, request{Ask: "environ", Name: name}); answered {
			return value, read
		}
	}
	env, err := environ(root, pid)
	if err != nil {
		return "", false
	}
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, name+"="); ok {
			return value, true
		}
	}
	return "", true
}

// Cwd is the working directory of a process, read under root, empty when it
// cannot be read.
func Cwd(root string, pid int) string {
	if confined(root) {
		if dir, _, answered := ask(root, pid, request{Ask: "cwd"}); answered {
			return dir
		}
	}
	dir, err := os.Readlink(filepath.Join(root, strconv.Itoa(pid), "cwd"))
	if err != nil {
		return ""
	}
	return dir
}

// Environ is the whole environment a process started with, for a reader
// outside the executor's namespace: an environment carries keys, and the
// collector hands out none of it whole.
func Environ(root string, pid int) []string {
	env, _ := environ(root, pid)
	return env
}

func environ(root string, pid int) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "environ"))
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(string(raw), "\x00")
	if trimmed == "" {
		return nil, nil
	}
	return strings.Split(trimmed, "\x00"), nil
}

// OpenFiles are the paths a process holds open, for a reader outside the
// executor's namespace.
func OpenFiles(root string, pid int) []string {
	fds := filepath.Join(root, strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fds)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if to, err := os.Readlink(filepath.Join(fds, e.Name())); err == nil {
			out = append(out, to)
		}
	}
	return out
}

// confined tells whether the reader runs in a user namespace below the first
// one, where the whole range of ids maps onto itself.
func confined(root string) bool {
	raw, err := os.ReadFile(filepath.Join(root, "self", "uid_map"))
	if err != nil {
		return false
	}
	return !slices.Equal(strings.Fields(string(raw)), []string{"0", "0", "4294967295"})
}

type request struct {
	Ask string `json:"ask"`
	PID int    `json:"pid"`
	// Start is the start of the process in ticks since boot, so that a pid
	// taken by another process meanwhile is not read for it.
	Start string `json:"start"`
	Name  string `json:"name,omitempty"`
}

type reply struct {
	OK    bool   `json:"ok"`
	Value string `json:"value"`
	Error string `json:"error"`
}

// ask puts a question about a process to the collector. answered is whether
// the collector answered at all, read whether the answer says what was asked:
// a process gone was not read, nor was a question the collector would not
// answer. The collector checks the start after it reads, and a process that
// took the pid since has nothing for it.
func ask(root string, pid int, req request) (value string, read, answered bool) {
	start, alive := procStart(root, pid)
	if !alive {
		return "", false, true
	}
	req.PID, req.Start = pid, start
	key := ""
	if req.Ask == "environ" {
		key = filepath.Join(root, strconv.Itoa(pid), start, req.Name)
		toldMu.Lock()
		value, ok := told[key]
		toldMu.Unlock()
		if ok {
			return value, true, true
		}
	}
	socket := seen.Socket()
	var got reply
	if err := seen.Ask(socket, askTimeout, req, &got); err != nil {
		if !unanswered.Swap(true) {
			log.Printf("the collector does not answer on %s (%v): the environment and the working directory "+
				"of processes outside this namespace go unread until it does", socket, err)
		}
		return "", false, false
	}
	if unanswered.Swap(false) {
		log.Printf("the collector answers on %s again", socket)
	}
	if !got.OK {
		log.Printf("the collector would not read %s %s of process %d: %s", req.Ask, req.Name, pid, got.Error)
		return "", false, true
	}
	if key != "" {
		toldMu.Lock()
		if len(told) >= maxTold {
			clear(told)
		}
		told[key] = got.Value
		toldMu.Unlock()
	}
	return got.Value, true, true
}

func procStart(root string, pid int) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", false
	}
	line := string(raw)
	i := strings.LastIndex(line, ")")
	if i < 0 {
		return "", false
	}
	fields := strings.Fields(line[i+1:])
	if len(fields) < 20 {
		return "", false
	}
	return fields[19], true
}
