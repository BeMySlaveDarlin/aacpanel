package hook

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/checklist"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
)

// checklistCases holds the fixture of checklist reminders.
type checklistCases struct {
	Session string `json:"session"`
	Place   string `json:"place"`
	Name    string `json:"name"`
	Claude  struct {
		PID   int    `json:"pid"`
		Start string `json:"start"`
	} `json:"claude"`
	Shell struct {
		PID   int      `json:"pid"`
		Start string   `json:"start"`
		Args  []string `json:"args"`
	} `json:"shell"`
	Began       float64             `json:"began"`
	Args        map[string][]string `json:"args"`
	Reason      string              `json:"reason"`
	Transcripts map[string][]string `json:"transcripts"`
	Cases       []struct {
		What   string          `json:"what"`
		Claude map[string]any  `json:"claude"`
		Stops  []checklistStop `json:"stops"`
	} `json:"cases"`
	Names        [][4]*string `json:"names"`
	SessionNames []struct {
		Args []string `json:"args"`
		File *string  `json:"file"`
		Name *string  `json:"name"`
	} `json:"sessionNames"`
	Stamps [][2]any `json:"stamps"`
}

type checklistStop struct {
	Checklists []map[string]any `json:"checklists"`
	// Transcript names a transcript of the cases; null is a path to nothing,
	// and a stop that names none reads the transcript of a turn that worked.
	Transcript json.RawMessage `json:"transcript"`
	Payload    map[string]any  `json:"payload"`
	Drop       []string        `json:"drop"`
	Input      *string         `json:"input"`
	Tail       int64           `json:"tail"`
	Service    string          `json:"service"`
	Holds      bool            `json:"holds"`
}

func readChecklistCases(t *testing.T) checklistCases {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "claude", "testdata", "checklist-reminder.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Numbers stay as the cases write them: a file of the case holds 5555.0
	// where python writes 5555.0.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var c checklistCases
	if err := dec.Decode(&c); err != nil {
		t.Fatal(err)
	}
	if len(c.Cases) == 0 || len(c.Names) == 0 || len(c.SessionNames) == 0 || len(c.Stamps) == 0 {
		t.Fatal("the shared cases are empty: the test checks nothing")
	}
	return c
}

// fakeProcess puts a process into the /proc of a test: its parent, when it
// started and its arguments.
func fakeProcess(t *testing.T, proc string, pid, parent int, start string, args []string) {
	t.Helper()
	root := filepath.Join(proc, strconv.Itoa(pid))
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fields := append([]string{"S", strconv.Itoa(parent)}, slices.Repeat([]string{"0"}, 17)...)
	stat := strconv.Itoa(pid) + " (claude) " + strings.Join(append(fields, start), " ") + "\n"
	if err := os.WriteFile(filepath.Join(root, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmdline"), []byte(strings.Join(args, "\x00")+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// inPlace gives a test a /proc, a state and a config directory of its own.
func inPlace(t *testing.T) (dir, proc, config string) {
	t.Helper()
	dir = t.TempDir()
	proc, config = filepath.Join(dir, "proc"), filepath.Join(dir, "claude")
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	wasProc, wasParent, wasTail := procDir, parentPID, transcriptTail
	t.Cleanup(func() { procDir, parentPID, transcriptTail = wasProc, wasParent, wasTail })
	procDir = proc
	return dir, proc, config
}

// laid is a JSON object with the fields of over laid over it.
func laid(base map[string]any, over any) map[string]any {
	out := maps.Clone(base)
	if o, ok := over.(map[string]any); ok {
		maps.Copy(out, o)
	}
	return out
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexChecklistWindow(t *testing.T) {
	const thread = "01a12345-0000-7000-8000-00000000abcd"
	for _, tc := range []struct {
		name, tool, status, owner, turn          string
		updated, active, noStart, older, missing bool
		tail                                     int64
		want                                     bool
	}{
		{name: "function call", tool: "function_call", want: true},
		{name: "custom tool call", tool: "custom_tool_call", want: true},
		{name: "shell call", tool: "local_shell_call", want: true},
		{name: "web call", tool: "web_search_call", want: true},
		{name: "image call", tool: "image_generation_call", want: true},
		{name: "pending step", tool: "function_call", status: checklist.Pending, want: true},
		{name: "answer only"},
		{name: "previous turn worked", older: true, want: true},
		{name: "checklist updated", tool: "function_call", updated: true},
		{name: "finished checklist", tool: "function_call", status: checklist.Done},
		{name: "dropped checklist", tool: "function_call", status: checklist.Dropped},
		{name: "answer to the reminder", tool: "function_call", active: true},
		{name: "another thread", tool: "function_call", owner: "01a12345-0000-7000-8000-000000000002"},
		{name: "another turn", tool: "function_call", turn: "other", want: true},
		{name: "unknown beginning", tool: "function_call", noStart: true, want: true},
		{name: "call before the ordinary tail", tool: "function_call", tail: 160, want: true},
		{name: "no checklist", tool: "function_call", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, _ := inPlace(t)
			t.Setenv(CodexHomeEnv, "/home/u/.codex")
			began := time.Unix(1700000000, 0).UTC()
			path := filepath.Join(checklist.Dir(), checklist.ThreadFile(thread))
			owner := tc.owner
			if owner == "" {
				owner = thread
			}
			status := tc.status
			if status == "" {
				status = checklist.Active
			}
			if !tc.missing {
				writeJSON(t, path, map[string]any{"sessionId": owner, "items": []any{map[string]any{"text": "Fix the hook", "status": status}}})
				written := began.Add(-time.Minute)
				if tc.updated {
					written = began.Add(time.Second)
				}
				if err := os.Chtimes(path, written, written); err != nil {
					t.Fatal(err)
				}
			}
			var records []string
			add := func(kind string, p map[string]any) {
				raw, _ := json.Marshal(map[string]any{"timestamp": began.Format(time.RFC3339Nano), "type": kind, "payload": p})
				records = append(records, string(raw))
			}
			if tc.older {
				add("response_item", map[string]any{"type": "function_call", "name": "exec"})
			}
			add("turn_context", map[string]any{"turn_id": "turn"})
			if !tc.noStart {
				add("event_msg", map[string]any{"type": "task_started", "turn_id": "turn"})
			}
			if tc.tool != "" {
				add("response_item", map[string]any{"type": tc.tool, "name": "exec", "call_id": "call1"})
			}
			add("response_item", map[string]any{"type": "message", "role": "assistant"})
			rollout := filepath.Join(dir, "rollout.jsonl")
			writeFile(t, rollout, strings.Join(records, "\n")+"\n")
			if tc.tail > 0 {
				transcriptTail = tc.tail
			}
			turn := tc.turn
			if turn == "" {
				turn = "turn"
			}
			payload, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": thread,
				"turn_id": turn, "transcript_path": rollout, "stop_hook_active": tc.active})
			reply := remindChecklist("Stop", payload, began.Add(time.Minute))
			if (reply.Block != "") != tc.want || reply.Context != "" {
				t.Fatalf("reply %+v, want hold %v", reply, tc.want)
			}
		})
	}
}

func TestCodexChecklistSendsCondensedLogAndSteps(t *testing.T) {
	dir, _, _ := inPlace(t)
	t.Setenv(CodexHomeEnv, "/home/u/.codex")
	const thread = "01a12345-0000-7000-8000-00000000abcd"
	began := time.Unix(1700000000, 0).UTC()
	path := filepath.Join(checklist.Dir(), checklist.ThreadFile(thread))
	writeJSON(t, path, map[string]any{"sessionId": thread, "items": []any{
		map[string]any{"text": "Fix parser", "status": checklist.Active},
		map[string]any{"text": "Report", "status": checklist.Pending},
	}})
	written := began.Add(-time.Minute)
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(dir, "rollout.jsonl")
	writeFile(t, rollout, strings.Join([]string{
		`{"timestamp":"` + began.Format(time.RFC3339Nano) + `","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `","item":{"type":"UserMessage","content":[{"type":"text","text":"Fix it"}]}}}`,
		`{"timestamp":"` + began.Add(time.Second).Format(time.RFC3339Nano) + `","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"go test ./..."}}`,
		`{"timestamp":"` + began.Add(2*time.Second).Format(time.RFC3339Nano) + `","type":"response_item","payload":{"type":"function_call_output","output":"PASS"}}`,
		`{"timestamp":"` + began.Add(3*time.Second).Format(time.RFC3339Nano) + `","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"All tests pass."}]}}`,
	}, "\n")+"\n")
	var got idleChecklistRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode checklist request: %v", err)
		}
		_, _ = w.Write([]byte(`{"block":false}`))
	}))
	defer srv.Close()
	t.Setenv("AACP_PANEL_URL", srv.URL)
	payload := mustJSON(t, map[string]any{"hook_event_name": "Stop", "session_id": thread, "turn_id": "turn-1", "transcript_path": rollout})
	if r := remindChecklist("Stop", payload, began.Add(time.Minute)); r.Block != "" {
		t.Fatalf("unexpected hold: %+v", r)
	}
	if !got.Codex || len(got.Checklist) != 2 || !turnUUIDRE.MatchString(got.Message) ||
		!strings.Contains(got.Span, "USER: Fix it") ||
		!strings.Contains(got.Span, "CALL shell: go test ./...") ||
		!strings.Contains(got.Span, "-> PASS") ||
		!strings.Contains(got.Span, "ASSISTANT: All tests pass.") {
		t.Fatalf("unexpected codex checklist payload: %+v", got)
	}
}

func TestTheSharedCasesOfTheChecklistReminder(t *testing.T) {
	c := readChecklistCases(t)
	for _, cs := range c.Cases {
		t.Run(cs.What, func(t *testing.T) {
			dir, proc, config := inPlace(t)
			mode := "block"
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "current":
					w.Write([]byte(`{"block":false}`))
				case "error":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				default:
					w.Write([]byte(`{"block":true}`))
				}
			}))
			defer service.Close()
			t.Setenv("AACP_PANEL_URL", service.URL)
			// A shell stands between claude and the hook, and has no file of a session.
			fakeProcess(t, proc, c.Shell.PID, c.Claude.PID, c.Shell.Start, c.Shell.Args)
			parentPID = func() int { return c.Shell.PID }
			placeClaude(t, c, proc, config, cs.Claude)

			for i, st := range cs.Stops {
				mode = st.Service
				at := "stop " + strconv.Itoa(i)
				for _, cl := range st.Checklists {
					writeChecklist(t, c, config, cl)
				}
				path := filepath.Join(dir, "none.jsonl")
				if string(st.Transcript) != "null" {
					name := "worked"
					if st.Transcript != nil {
						_ = json.Unmarshal(st.Transcript, &name)
					}
					path = filepath.Join(dir, "transcript.jsonl")
					if err := os.WriteFile(path, []byte(strings.Join(c.Transcripts[name], "\n")+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				transcriptTail = 4 << 20
				if st.Tail > 0 {
					transcriptTail = st.Tail
				}
				payload := laid(map[string]any{"hook_event_name": "Stop", "session_id": c.Session,
					"transcript_path": path, "stop_hook_active": false}, st.Payload)
				for _, k := range st.Drop {
					delete(payload, k)
				}
				input, _ := json.Marshal(payload)
				if st.Input != nil {
					input = []byte(*st.Input)
				}
				var out, errs bytes.Buffer
				if code := Run([]string{"checklist-reminder"}, bytes.NewReader(input), &out, &errs); code != 0 || errs.Len() > 0 {
					t.Fatalf("%s: exit %d, stderr %q", at, code, errs.String())
				}
				switch {
				case !st.Holds && out.Len() > 0:
					t.Errorf("%s was held: %s", at, out.String())
				case st.Holds:
					var reply map[string]string
					if err := json.Unmarshal(out.Bytes(), &reply); err != nil || !maps.Equal(reply, map[string]string{
						"decision": "block", "reason": c.Reason}) {
						t.Errorf("%s was not held with the reason: %q (%v)", at, out.String(), err)
					}
				}
			}
		})
	}
}

// The reminder reads the checklist the executor keeps under the repository: a
// session in a directory of a checkout is asked about the checklist sent from
// the top of it, and about the one a server keying checklists by the
// directory left for its own directory while none is kept under the
// repository; the one under the repository is read first, and one another
// directory keeps by the directory is not the session's.
func TestTheReminderReadsTheChecklistOfTheRepository(t *testing.T) {
	c := readChecklistCases(t)
	root := t.TempDir()
	top, deep := filepath.Join(root, "lab"), filepath.Join(root, "lab", "src")
	for _, d := range []string{filepath.Join(top, ".git"), deep} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(top, ".git", "HEAD"), "ref: refs/heads/main\n")
	active, done := []any{checklist.Active}, []any{checklist.Done}
	for _, cs := range []struct {
		what  string
		lists []map[string]any
		holds bool
	}{
		{"sent from the top of the checkout", []map[string]any{{"cwd": top, "statuses": active}}, true},
		{"kept by the directory of the session", []map[string]any{{"cwd": deep, "statuses": active, "byDir": true}}, true},
		{"kept by another directory of the checkout", []map[string]any{{"cwd": top, "statuses": active, "byDir": true}}, false},
		{"under the repository and by the directory", []map[string]any{{"cwd": deep, "statuses": active, "byDir": true},
			{"cwd": top, "statuses": done}}, false},
	} {
		t.Run(cs.what, func(t *testing.T) {
			dir, proc, config := inPlace(t)
			fakeProcess(t, proc, c.Shell.PID, c.Claude.PID, c.Shell.Start, c.Shell.Args)
			parentPID = func() int { return c.Shell.PID }
			placeClaude(t, c, proc, config, map[string]any{"over": map[string]any{"cwd": deep}})
			for _, cl := range cs.lists {
				writeChecklist(t, c, config, cl)
			}
			transcript := filepath.Join(dir, "transcript.jsonl")
			writeFile(t, transcript, strings.Join(c.Transcripts["worked"], "\n")+"\n")
			payload, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": c.Session,
				"transcript_path": transcript, "stop_hook_active": false})
			if reply := remindChecklist("Stop", payload, time.Now()); (reply.Block != "") != cs.holds {
				t.Errorf("held %v, meant %v", reply.Block != "", cs.holds)
			}
		})
	}
}

// placeClaude puts the claude running the hook in place: its process and the
// file it keeps of itself, the case's fields laid over both.
func placeClaude(t *testing.T, c checklistCases, proc, config string, over map[string]any) {
	t.Helper()
	args := c.Args["withTool"]
	switch a := over["args"].(type) {
	case string:
		args = c.Args[a]
	case []any:
		args = nil
		for _, w := range a {
			args = append(args, w.(string))
		}
	}
	fakeProcess(t, proc, c.Claude.PID, 1, c.Claude.Start, args)
	file := map[string]any{"pid": c.Claude.PID, "sessionId": c.Session, "cwd": c.Place,
		"procStart": c.Claude.Start, "kind": "interactive", "name": c.Name}
	for k, field := range map[string]string{"session": "sessionId", "start": "procStart", "name": "name"} {
		if v, ok := over[k]; ok {
			file[field] = v
		}
	}
	if file["name"] == nil {
		delete(file, "name")
	}
	writeJSON(t, filepath.Join(config, "sessions", strconv.Itoa(c.Claude.PID)+".json"), laid(file, over["over"]))
}

// writeChecklist writes the checklist of a session of the place as the
// executor keeps it, under its repository, or with byDir as a server keying
// checklists by the directory does, with no repository in it; without a name,
// the one kept without a name.
func writeChecklist(t *testing.T, c checklistCases, config string, cl map[string]any) {
	t.Helper()
	cwd, name := c.Place, any(c.Name)
	if v, ok := cl["cwd"]; ok {
		cwd = v.(string)
	}
	if v, ok := cl["name"]; ok {
		name = v
	}
	own, _ := name.(string)
	place := mcp.Place{ConfigDir: config, Dir: cwd}
	path := filepath.Join(checklist.Dir(), checklist.File(place, own))
	var items []any
	for i, s := range cl["statuses"].([]any) {
		items = append(items, map[string]any{"text": "step " + strconv.Itoa(i), "status": s})
	}
	file := map[string]any{"configDir": config, "repo": role.Repo(cwd), "dir": cwd, "sessionId": c.Session,
		"pid": c.Claude.PID, "at": "2026-09-28T09:59:00Z", "items": items}
	if truthy(cl["byDir"]) {
		path = filepath.Join(checklist.Dir(), checklist.Keys(place, own)[1].File)
		delete(file, "repo")
	}
	if v, ok := cl["session"]; ok {
		file["sessionId"] = v
	}
	if v, ok := cl["pid"]; ok {
		file["pid"] = v
	}
	if name != nil {
		file["name"] = name
	}
	writeJSON(t, path, laid(file, cl["over"]))
	written := -60.0
	if v, ok := cl["written"]; ok {
		written, _ = number(v)
	}
	then := time.Unix(0, int64((c.Began+written)*1e9))
	if _, overridden := object(cl["over"])["at"]; !overridden {
		file["at"] = then.UTC().Format(time.RFC3339Nano)
		writeJSON(t, path, laid(file, cl["over"]))
	}
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
}

func TestThePartsOfTheChecklistReminder(t *testing.T) {
	c := readChecklistCases(t)
	_, proc, _ := inPlace(t)
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	// The name of the checklist is the one the executor computes, pinned
	// beside the executor's own test of the same session.
	for _, n := range c.Names {
		if got := checklist.File(mcp.Place{ConfigDir: *n[0], Dir: *n[1]}, str(n[2])); got != str(n[3]) {
			t.Errorf("%s %s %s: the checklist %q, want %q", *n[0], *n[1], str(n[2]), got, str(n[3]))
		}
	}
	// The name of the session is taken in either form claude takes.
	for _, s := range c.SessionNames {
		fakeProcess(t, proc, 7, 1, "1", s.Args)
		file := map[string]any{}
		if s.File != nil {
			file["name"] = *s.File
		}
		if got := sessionName(7, file); got != str(s.Name) {
			t.Errorf("%q with the file %v: the name %q, want %q", s.Args, file, got, str(s.Name))
		}
	}
	// The time of a record is read as python reads it.
	for _, s := range c.Stamps {
		got, ok := stampOf(map[string]any{"timestamp": s[0]})
		want, known := number(s[1])
		if ok != known || got != want {
			t.Errorf("%v: %v %v, want %v", s[0], got, ok, s[1])
		}
	}
}

// The ancestors are read up the chain of parents, the name of a process with
// a parenthesis of its own in it.
func TestTheAncestorsAreReadUpTheChainOfParents(t *testing.T) {
	_, proc, _ := inPlace(t)
	for pid, parent := range map[int]int{4300: 777, 777: 1} {
		if err := os.MkdirAll(filepath.Join(proc, strconv.Itoa(pid)), 0o700); err != nil {
			t.Fatal(err)
		}
		stat := strconv.Itoa(pid) + " (a (b) c) S " + strconv.Itoa(parent) + " 0 0\n"
		if err := os.WriteFile(filepath.Join(proc, strconv.Itoa(pid), "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	parentPID = func() int { return 4300 }
	if got := ancestors(); !slices.Equal(got, []int{4300, 777}) {
		t.Errorf("the ancestors %v", got)
	}
}

func TestTheHolderNamesOnlyALiveClaudeOfTheSameConversation(t *testing.T) {
	c := readChecklistCases(t)
	_, proc, config := inPlace(t)
	placeClaude(t, c, proc, config, nil)
	// A matching ancestor must not rescue an invalid explicitly named pid.
	parentPID = func() int { return c.Claude.PID }
	const sibling = 98765
	fakeProcess(t, proc, sibling, 1, "123", []string{"claude"})
	path := filepath.Join(config, "sessions", strconv.Itoa(sibling)+".json")
	for _, cs := range []struct {
		name, pid, session, start string
		want                      int
	}{
		{"sibling", strconv.Itoa(sibling), c.Session, "123", sibling},
		{"foreign conversation", strconv.Itoa(sibling), "foreign", "123", 0},
		{"dead process", "98766", c.Session, "123", 0},
		{"reused pid", strconv.Itoa(sibling), c.Session, "122", 0},
		{"invalid pid", "invalid", c.Session, "123", 0},
		{"negative pid", "-1", c.Session, "123", 0},
		{"settings ancestor", "", c.Session, "123", c.Claude.PID},
	} {
		t.Run(cs.name, func(t *testing.T) {
			writeJSON(t, path, map[string]any{"pid": sibling, "sessionId": cs.session, "procStart": cs.start, "kind": "interactive"})
			if cs.pid == "98766" {
				writeJSON(t, filepath.Join(config, "sessions", cs.pid+".json"), map[string]any{"pid": 98766, "sessionId": c.Session, "procStart": "123"})
			}
			t.Setenv(PIDEnv, cs.pid)
			pid, data := claudeOf(c.Session)
			if pid != cs.want || (data == nil) != (cs.want == 0) {
				t.Errorf("claudeOf found pid %d, file %v; want pid %d", pid, data, cs.want)
			}
		})
	}
}

func TestChecklistReview(t *testing.T) {
	var received idleChecklistRequest
	mode := "block"
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/checklist/idle" || json.NewDecoder(r.Body).Decode(&received) != nil {
			t.Error("the hook sent an invalid review request")
		}
		switch mode {
		case "block":
			w.Write([]byte(`{"block":true}`))
		case "current":
			w.Write([]byte(`{"block":false}`))
		case "missing":
			w.Write([]byte(`{}`))
		case "malformed":
			w.Write([]byte(`no verdict`))
		case "error":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "timeout":
			<-r.Context().Done()
		}
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	previous := checklistTimeout
	checklistTimeout = 25 * time.Millisecond
	t.Cleanup(func() { checklistTimeout = previous })
	body := idleChecklistRequest{Conversation: "conversation", Session: "work", Message: "last", Span: "CALL Edit: main.go",
		Checklist: []checklist.Item{{Text: "Fix the hook", Status: checklist.Active}}}
	for _, tc := range []struct {
		mode  string
		block bool
	}{{"block", true}, {"current", false}, {"missing", true}, {"malformed", true}, {"error", true}, {"timeout", true}} {
		mode = tc.mode
		if reply := reviewIdleChecklist(body); (reply.Block != "") != tc.block {
			t.Fatalf("%s: %+v", mode, reply)
		}
		if !reflect.DeepEqual(received, body) {
			t.Fatalf("review request: %+v", received)
		}
	}
}

func TestChecklistFileInRequest(t *testing.T) {
	c := readChecklistCases(t)
	dir, proc, config := inPlace(t)
	fakeProcess(t, proc, c.Shell.PID, c.Claude.PID, c.Shell.Start, c.Shell.Args)
	parentPID = func() int { return c.Shell.PID }
	placeClaude(t, c, proc, config, nil)
	writeChecklist(t, c, config, map[string]any{"statuses": []any{checklist.Active}, "over": map[string]any{"items": []any{
		map[string]any{"text": "Fix the hook", "status": checklist.Done, "since": "2026-09-28T09:59:00Z"},
		map[string]any{"text": "Verify the change", "status": checklist.Active},
	}}})
	transcript := filepath.Join(dir, "transcript.jsonl")
	var received *idleChecklistRequest
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		w.Write([]byte(`{"block":false}`))
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	const final = "The edits are ready."
	const message = "33333333-3333-4333-8333-333333333333"
	for _, tc := range []struct {
		name, transcript string
		final, recorded  bool
		called           bool
	}{
		{name: "transcript fallback", transcript: "worked", called: true},
		{name: "final record missing", transcript: "worked", final: true, called: true},
		{name: "final record present", transcript: "worked", final: true, recorded: true, called: true},
		{name: "no new work", transcript: "talked", final: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received = nil
			log := strings.Join(c.Transcripts[tc.transcript], "\n") + "\n"
			if tc.recorded {
				log += string(mustJSON(t, map[string]any{"type": "assistant", "uuid": message, "timestamp": "2026-09-28T10:00:41Z",
					"message": map[string]any{"content": final}})) + "\n"
			}
			writeFile(t, transcript, log)
			payload := map[string]any{"hook_event_name": "Stop", "session_id": c.Session, "transcript_path": transcript}
			if tc.final {
				payload["last_assistant_message"] = " \n" + final + "\n"
			}
			if reply := remindChecklist("Stop", mustJSON(t, payload), time.Now()); reply.Block != "" {
				t.Fatalf("an approved checklist was held: %+v", reply)
			}
			if (received != nil) != tc.called {
				t.Fatalf("review request: %+v, want called %v", received, tc.called)
			}
			if !tc.called {
				return
			}
			want := []checklist.Item{{Text: "Fix the hook", Status: checklist.Done}, {Text: "Verify the change", Status: checklist.Active}}
			if !reflect.DeepEqual(received.Checklist, want) {
				t.Fatalf("the checklist file's steps: %+v, want %+v", received.Checklist, want)
			}
			if tc.final && (received.Message == "" || strings.Count(received.Span, final) != 1 || !strings.HasSuffix(received.Span, "ASSISTANT: "+final)) {
				t.Fatalf("the final text and key did not reach the review once: %+v", received)
			}
			if tc.recorded && received.Message != message {
				t.Fatalf("message: %q, want %q", received.Message, message)
			}
		})
	}
}

func TestChecklistSpan(t *testing.T) {
	dir, _, _ := inPlace(t)
	path := filepath.Join(dir, "transcript.jsonl")
	var records []string
	add := func(kind, at, id string, content any, extra map[string]any) {
		raw := mustJSON(t, laid(map[string]any{"type": kind, "timestamp": at, "uuid": id, "message": map[string]any{"content": content}}, extra))
		records = append(records, string(raw))
	}
	add("assistant", "2026-01-01T11:59:00Z", "old", []any{map[string]any{"type": "tool_use", "name": "Old"}}, nil)
	add("assistant", "2026-01-01T12:00:01Z", "call", []any{map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "make test"}}}, nil)
	add("user", "2026-01-01T12:00:02Z", "result", []any{map[string]any{"type": "tool_result", "is_error": true, "content": "failed\n" + strings.Repeat("padding", 700000)}}, nil)
	add("user", "2026-01-01T12:00:03Z", "prompt", "What changed?", nil)
	add("assistant", "2026-01-01T12:00:04Z", "last", "The hook is fixed.", nil)
	add("assistant", "2026-01-01T12:00:05Z", "side", "Wrong session", map[string]any{"isSidechain": true})
	writeFile(t, path, strings.Join(records, "\n"))
	payload := map[string]any{"transcript_path": path}
	message, span, called := checklistSpan(payload, float64(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Unix()))
	if message != "last" || !called || span != "CALL Bash: make test\n  ERR failed\nUSER: What changed?\nASSISTANT: The hook is fixed." {
		t.Fatalf("span: %q %v %q", message, called, span)
	}
	for i := range 15 {
		add("assistant", "2026-01-01T12:00:06Z", strconv.Itoa(i), strings.Repeat("é", 2000), nil)
	}
	writeFile(t, path, strings.Join(records, "\n")+"\n")
	_, span, called = checklistSpan(payload, float64(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Unix()))
	if !called || len([]rune(span)) > 10000 || !strings.HasPrefix(span, "[earlier part cut]\n") {
		t.Fatalf("unbounded span: %d characters, called %v", len([]rune(span)), called)
	}
	payload["last_assistant_message"] = "Final report: " + strings.Repeat("é", 4000)
	_, span, called = checklistSpan(payload, float64(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Unix()))
	if !called || len([]rune(span)) > 10000 || !strings.HasSuffix(span, "ASSISTANT: "+checklistExcerpt(payload["last_assistant_message"].(string), 3000)) {
		t.Fatalf("the pending final report did not fit the span: %d characters, called %v", len([]rune(span)), called)
	}
	records = nil
	add("assistant", "2026-01-01T12:00:01Z", "prior", "The hook is fixed.", nil)
	add("user", "2026-01-01T12:00:02Z", "prompt", "Verify again.", nil)
	add("assistant", "2026-01-01T12:00:03Z", "call", []any{map[string]any{"type": "tool_use", "name": "Bash"}}, nil)
	writeFile(t, path, strings.Join(records, "\n"))
	payload["last_assistant_message"] = "The hook is fixed."
	message, span, called = checklistSpan(payload, float64(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Unix()))
	if !called || message == "prior" || !strings.HasSuffix(span, "ASSISTANT: The hook is fixed.") || strings.Count(span, "The hook is fixed.") != 2 {
		t.Fatalf("an earlier turn hid the pending final report: %q %v %q", message, called, span)
	}
}

func TestPersonEditKeepsAtSoStopHookSeesEarlierCalls(t *testing.T) {
	dir, _, _ := inPlace(t)
	place := mcp.Place{ConfigDir: "/srv/claude", Dir: dir}
	b := mcp.Binding{Place: place, Name: "lab", SessionID: "11111111-1111-4111-8111-111111111111", PID: 9}
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if _, err := checklist.Keep(checklist.Dir(), b, []checklist.Item{
		{Text: "work", Status: checklist.Active},
		{Text: "next", Status: checklist.Pending},
	}, "", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Edit(checklist.Dir(), b, checklist.Change{Op: checklist.OpAdd, Text: "person added"}, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	found, written, ok := readPlaced("/srv/claude", dir, "lab")
	if !ok || found["edited"] == "" || written != float64(t0.Unix()) {
		t.Fatalf("readPlaced got ok=%v written=%v want=%v list=%+v", ok, written, float64(t0.Unix()), found)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	writeFile(t, path, strings.Join([]string{
		`{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T12:02:00Z","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"type":"user","uuid":"u1","timestamp":"2026-01-01T12:02:01Z","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-01-01T12:03:00Z","message":{"content":[{"type":"text","text":"done"}]}}`,
	}, "\n"))
	_, span, called := checklistSpan(map[string]any{"transcript_path": path}, written)
	if !called || !strings.Contains(span, "CALL Bash: go test") {
		t.Fatalf("stop hook missed tool call before person edit: called=%v span=%q", called, span)
	}
}
