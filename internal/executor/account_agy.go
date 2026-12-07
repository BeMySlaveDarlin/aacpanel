package executor

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"aacpanel/internal/action"
)

// The flag that hands agy its data directory: --gemini_dir of agy itself,
// --gemini-dir of agy acp, either with = or as the next argument.
var agyDirFlags = []string{"--gemini_dir", "--gemini-dir"}

// stopAgyHome lets the home of an agy account go: not while an agy runs on
// it. agy keeps no daemon of a home, so there is nothing to stop; a process
// of it is told by the data directory its command line hands it, which the
// kernel shows the executor's namespace too.
func stopAgyHome(_ context.Context, home string) error {
	pids := agyOn(home)
	if len(pids) == 0 {
		return nil
	}
	return action.HomeBusyError("the account stays: agy runs on its home, processes " + strings.Join(pids, ", ") +
		" — close them, then delete the account again")
}

// agyOn are the processes of agy whose data directory is the home, by its
// path or by a link that leads to it — the old place a move into the contour
// left behind. A directory handed by a relative path never reads as the
// home: it is relative to agy's own directory, which the executor cannot
// read, and resolving it against the executor's would name another.
func agyOn(home string) []string {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		real = filepath.Clean(home)
	}
	entries, err := os.ReadDir(procDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		args, err := procArgs(pid)
		if err != nil || len(args) == 0 || filepath.Base(args[0]) != "agy" {
			continue
		}
		dir := agyDir(args[1:])
		at, err := filepath.EvalSymlinks(dir)
		if err != nil {
			at = filepath.Clean(dir)
		}
		if at == real {
			out = append(out, strconv.Itoa(pid))
		}
	}
	return out
}

// agyFlagValue returns the value of the first matching CLI flag (--flag=val or
// --flag val) in args.
func agyFlagValue(args []string, flags ...string) (string, bool) {
	for i, arg := range args {
		for _, flag := range flags {
			if v, ok := strings.CutPrefix(arg, flag+"="); ok {
				return v, true
			}
			if arg == flag && i+1 < len(args) {
				return args[i+1], true
			}
		}
	}
	return "", false
}

// agyDir is the data directory the arguments of agy hand it, empty when they
// hand none.
func agyDir(args []string) string {
	v, _ := agyFlagValue(args, agyDirFlags...)
	return v
}
