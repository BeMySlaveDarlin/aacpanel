package codex

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"aacpanel/internal/contours"
	"aacpanel/internal/stream"
)

// keptDirs are the directories the executor keeps by the name of a home,
// a file a thread in each: the marks of the threads it holds, the messages
// on their way to them, the threads to close after their turn.
var keptDirs = []func(home string) string{heldDir, outboxDir, closingDir}

// keptRecords are the files the executor keeps by the name of a home, each
// naming the home it was written for: the limits of its account and the
// release its daemon ran. The release outlives a restart of the machine.
var keptRecords = []func(home string) string{LimitsPath, stream.CodexReleasePath}

// adoptRenamed takes what an executor kept under a name no home of the host
// goes by now over to the home it was kept for. The name of a home changes
// while its daemon and threads go on: a move of the claude home its contour
// pairs with names the contour after the map rather than after the host's
// registry, and a move of the codex home makes it the home of an account.
// Left under the old name, the held threads would not be taken back with
// their settings, the queued words would not go, and the limits and the
// release would stand for a contour that is gone. The home it was kept for is
// the one the records name, or the one they lead to once the move left a link
// in their place; a name that leads to two homes is left as it is.
//
// A name whose home is gone loses its records: a rollback of the codex move
// takes the home of the account away, and its limits and its release would
// stand for an account the host has no more. Its threads ended before the
// move went back, and what is kept of them, if anything, stays.
func adoptRenamed(homes []contours.CodexHome) {
	named := map[string]bool{}
	reals := make([]string, len(homes))
	for i, h := range homes {
		named[h.Name()] = true
		reals[i], _ = filepath.EvalSymlinks(h.Dir)
	}
	for _, old := range recordedNames() {
		recorded := recordedHome(old)
		if named[old] || recorded == "" {
			continue
		}
		dir, err := filepath.EvalSymlinks(recorded)
		if errors.Is(err, fs.ErrNotExist) {
			dropRecords(old, recorded)
			continue
		}
		if err != nil {
			continue
		}
		at := -1
		for i, real := range reals {
			if real == "" || real != dir {
				continue
			}
			if at >= 0 {
				at = -1
				break
			}
			at = i
		}
		if at >= 0 {
			adopt(old, homes[at])
		}
	}
}

// dropRecords removes the records kept under the name of a home that is gone.
func dropRecords(name, home string) {
	for _, record := range keptRecords {
		_ = os.Remove(record(name))
	}
	log.Printf("codex %s: the home is gone, and the limits and the release kept under %s with it", home, name)
}

// recordedNames are the names of homes the records are kept under.
func recordedNames() []string {
	var out []string
	seen := map[string]bool{}
	for _, record := range keptRecords {
		base := filepath.Dir(record("x"))
		_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(base, path)
			if name, ok := strings.CutSuffix(filepath.ToSlash(rel), ".json"); ok && !strings.HasPrefix(d.Name(), ".") && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
			return nil
		})
	}
	return out
}

// recordedHome is the home a record kept under the name names.
func recordedHome(name string) string {
	for _, record := range keptRecords {
		raw, err := os.ReadFile(record(name))
		if err != nil {
			continue
		}
		var r struct {
			CodexHome string `json:"codexHome"`
		}
		if json.Unmarshal(raw, &r) == nil && filepath.IsAbs(r.CodexHome) {
			return r.CodexHome
		}
	}
	return ""
}

// adopt moves what is kept under the old name to the name of the home. What
// the home has under its own name already is newer and stays; the records go
// last, since they tell whose the rest is.
func adopt(old string, h contours.CodexHome) {
	for _, dir := range keptDirs {
		from, to := dir(old), dir(h.Name())
		entries, err := os.ReadDir(from)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
			if _, err := os.Lstat(dst); err == nil {
				_ = os.Remove(src)
				continue
			}
			if err := os.MkdirAll(to, 0o700); err != nil {
				log.Printf("codex %s: what was kept under %s was not taken over: %v", h.Dir, old, err)
				return
			}
			if err := os.Rename(src, dst); err != nil {
				log.Printf("codex %s: what was kept under %s was not taken over: %v", h.Dir, old, err)
				return
			}
		}
		// The directory of a name holds the directories of the accounts of
		// its contour, if any: it goes only once it is empty.
		_ = os.Remove(from)
	}
	for _, record := range keptRecords {
		from, to := record(old), record(h.Name())
		raw, err := os.ReadFile(from)
		if err != nil {
			continue
		}
		if _, err := os.Lstat(to); err != nil {
			if err := write(to, recordOf(raw, h)); err != nil {
				log.Printf("codex %s: what was kept under %s was not taken over: %v", h.Dir, old, err)
				return
			}
		}
		_ = os.Remove(from)
	}
	log.Printf("codex %s: took over what was kept under %s, the name the home went by", h.Dir, old)
}

// recordOf is a record kept for another name, naming the home and its contour
// as the link of the home writes them.
func recordOf(raw []byte, h contours.CodexHome) []byte {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	fields["contour"], _ = json.Marshal(h.Contour)
	fields["codexHome"], _ = json.Marshal(h.Dir)
	body, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return body
}
