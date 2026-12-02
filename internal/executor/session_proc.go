package executor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"aacpanel/internal/stream"
)

// ownPID is the process the executor is, as it finds itself among the
// processes. A test that makes up its /proc gives the executor a place in it
// of its own: its real pid is not in that /proc, and may be one a made-up
// process has.
var ownPID = os.Getpid

func isAncestor(pid int) bool {
	cur := ownPID()
	for range 32 {
		if cur == pid {
			return true
		}
		ppid, ok := parentFrom(procDir(), cur)
		if !ok || ppid <= 1 || ppid == cur {
			return false
		}
		cur = ppid
	}
	return false
}

func claudePIDs() ([]int, error) {
	entries, err := os.ReadDir(procDir())
	if err != nil {
		return nil, fmt.Errorf("reading /proc: %w", err)
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(procDir(), e.Name(), "comm"))
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(comm)) != "claude" {
			continue
		}
		out = append(out, pid)
	}
	for _, pid := range sessionFilePIDs() {
		if !slices.Contains(out, pid) {
			out = append(out, pid)
		}
	}
	slices.Sort(out)
	return out, nil
}

func sessionFilePIDs() []int {
	var out []int
	for _, dir := range sessionsDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".json")
			if !ok {
				continue
			}
			pid, err := strconv.Atoi(name)
			if err != nil {
				continue
			}
			if _, ok := nameFromSessionFile(pid); !ok {
				continue
			}
			if !slices.Contains(out, pid) {
				out = append(out, pid)
			}
		}
	}
	return out
}

func sessionName(pid int) (string, bool) {
	args, err := procArgs(pid)
	if err != nil {
		return "", false
	}
	if stream.OneShot(pid, args) {
		return "", false
	}

	if name, ok := nameFromSessionFile(pid); ok {
		return name, true
	}

	for i, a := range args {
		if a == "-n" && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func nameFromSessionFile(pid int) (string, bool) {
	var raw []byte
	var err error
	for _, dir := range sessionsDirs() {
		raw, err = os.ReadFile(filepath.Join(dir, strconv.Itoa(pid)+".json"))
		if err == nil {
			break
		}
	}
	if err != nil || raw == nil {
		return "", false
	}
	var file struct {
		PID       int    `json:"pid"`
		Name      string `json:"name"`
		Kind      string `json:"kind"`
		ProcStart string `json:"procStart"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", false
	}
	if file.PID != pid || file.Name == "" || (!consoleKind(file.Kind) && file.Kind != "bg") {
		return "", false
	}
	start, ok := procStart(pid)
	if !ok || file.ProcStart == "" || file.ProcStart != start {
		return "", false
	}
	return file.Name, true
}

func consoleKind(kind string) bool {
	return kind == "" || kind == "interactive"
}

func procStart(pid int) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(pid), "stat"))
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

func konsoleOf(pid int) int {
	for range 5 {
		ppid, ok := procParent(pid)
		if !ok || ppid <= 1 {
			return 0
		}
		comm, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(ppid), "comm"))
		if err != nil {
			return 0
		}
		if strings.TrimSpace(string(comm)) == "konsole" {
			return ppid
		}
		pid = ppid
	}
	return 0
}

func procArgs(pid int) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	return parts, nil
}

func procParent(pid int) (int, bool) {
	return parentFrom(procDir(), pid)
}

func parentFrom(root string, pid int) (int, bool) {
	raw, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	line := string(raw)
	i := strings.LastIndex(line, ")")
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(line[i+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

func procCwd(pid int) string {
	dir, err := os.Readlink(filepath.Join(procDir(), strconv.Itoa(pid), "cwd"))
	if err != nil {
		return ""
	}
	return strings.TrimRight(dir, "/")
}

// exited reports that a process has ended and waits only to be collected by
// its parent: a zombie, or one on its way out of the table.
func exited(pid int) bool {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	line := string(raw)
	i := strings.LastIndex(line, ")")
	if i < 0 {
		return false
	}
	fields := strings.Fields(line[i+1:])
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

// environOf is a variable of the environment a process started with, empty
// when it has none or the environment cannot be read.
func environOf(pid int, key string) string {
	raw, err := os.ReadFile(filepath.Join(procDir(), strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	for _, kv := range strings.Split(string(raw), "\x00") {
		if value, ok := strings.CutPrefix(kv, key+"="); ok {
			return value
		}
	}
	return ""
}

func procDir() string {
	if p := os.Getenv(procEnv); p != "" {
		return p
	}
	return "/proc"
}

const procEnv = "AACP_PROC"
