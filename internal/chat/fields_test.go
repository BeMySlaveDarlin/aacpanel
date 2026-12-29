package chat

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The collector writes the state of a session, the panel reads it into typed
// structures, and a field the structure does not declare is dropped on the way
// without a word. The screen then shows the old behaviour and nobody can tell
// why: the collector is right, the feed is right, and the value is gone in
// between. This walks the keys the collector puts into a task and demands that
// each of them has a place to land. A shell and a watch are built in tasks.py,
// an alarm in wake.py.
func TestEveryTaskFieldTheCollectorSendsHasAPlace(t *testing.T) {
	root := filepath.Join("..", "..")
	var sent []string
	for _, name := range []string{"tasks.py", "wake.py"} {
		raw, err := os.ReadFile(filepath.Join(root, "agent", "sesstate", name))
		if err != nil {
			t.Fatalf("the collector source is out of reach: %v", err)
		}
		sent = append(sent, collectorKeys(t, name, string(raw))...)
	}
	if len(sent) < 4 {
		t.Fatalf("only %d keys found in the collector: the test reads the wrong place", len(sent))
	}

	known := map[string]bool{}
	typ := reflect.TypeOf(WorkTask{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			known[name] = true
		}
	}

	for _, key := range sent {
		if !known[key] {
			t.Errorf("the collector sends the field %q of a task and WorkTask has nowhere to put it: "+
				"the value is dropped between the two, silently", key)
		}
	}
}

// taskLiteral is where a literal a task is built from begins: state.tasks[<id>] = { ... }
var taskLiteral = regexp.MustCompile(`state\.tasks\[\w+\] = \{`)

// collectorKeys returns the names of the fields the collector assigns to a task.
func collectorKeys(t *testing.T, name, src string) []string {
	t.Helper()
	var out []string
	seen := map[string]bool{}

	starts := taskLiteral.FindAllStringIndex(src, -1)
	if len(starts) == 0 {
		t.Fatalf("no literal of a task in %s where the test looks for one", name)
	}
	var body string
	for _, at := range starts {
		end := strings.Index(src[at[0]:], "\n    }")
		if end < 0 {
			t.Fatalf("a literal of a task in %s has no end where the test expects one", name)
		}
		body += src[at[0] : at[0]+end]
	}

	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`"([a-zA-Z]+)":`),            // inside the literal
		regexp.MustCompile(`task\["([a-zA-Z]+)"\]\s*=`), // assigned to it later
	} {
		text := body
		if strings.Contains(re.String(), "task") {
			text = src
		}
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// A finished shell has to survive the trip from the collector to the feed.
func TestAFinishedShellKeepsItsMarkThroughTheAPI(t *testing.T) {
	raw := []byte(`{"id":"b1","text":"build","kind":"bash","done":true,"doneAt":"2026-09-12T00:00:00Z"}`)
	var task WorkTask
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	if !task.Done {
		t.Error("the mark of a finished shell is lost on the way in")
	}
	out, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"done":true`) {
		t.Errorf("the mark is lost on the way out: %s", out)
	}
}

// The bytes of a file cross the socket by ranges, and the offsets of the next
// one come back in the same reply. A key the collector puts there and Reply does
// not declare is dropped between the two without a word — and a download that
// loses its "next" ends silently at the first range, with half a file saved as
// the whole of it.
func TestEveryRawFieldTheCollectorSendsHasAPlace(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "agent", "chat", "disk.py"))
	if err != nil {
		t.Fatalf("the collector source is out of reach: %v", err)
	}
	src := string(raw)

	start := strings.Index(src, "def read_raw(")
	if start < 0 {
		t.Fatal("the collector has no read_raw where the test looks for it")
	}
	body := src[start:]
	if end := strings.Index(body, "\ndef "); end > 0 {
		body = body[:end]
	}

	var sent []string
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`"([a-zA-Z]+)":`),           // inside the literal
		regexp.MustCompile(`out\["([a-zA-Z]+)"\]\s*=`), // added to it afterwards
	} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			sent = append(sent, m[1])
		}
	}
	if len(sent) < 5 {
		t.Fatalf("only %d keys found in read_raw: the test reads the wrong place", len(sent))
	}

	known := map[string]bool{}
	typ := reflect.TypeOf(Reply{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Anonymous {
			for k := 0; k < field.Type.NumField(); k++ {
				if name := strings.Split(field.Type.Field(k).Tag.Get("json"), ",")[0]; name != "" {
					known[name] = true
				}
			}
			continue
		}
		if name := strings.Split(field.Tag.Get("json"), ",")[0]; name != "" && name != "-" {
			known[name] = true
		}
	}

	for _, key := range sent {
		if !known[key] {
			t.Errorf("the collector sends the field %q of a range and Reply has nowhere to put it: "+
				"the value is dropped between the two, silently", key)
		}
	}
}

// A file the session sent to the human is described by the collector: its
// path, name, size, type. A key the collector puts into that row and Sent does
// not declare is dropped between the two without a word — and the list under
// the artifact chip shows a file with no size, or a card that cannot say what
// kind of file it is.
func TestEverySentFieldTheCollectorSendsHasAPlace(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "agent", "sesstate", "artifacts.py"))
	if err != nil {
		t.Fatalf("the collector source is out of reach: %v", err)
	}
	src := string(raw)

	start := strings.Index(src, "def sent_files(")
	if start < 0 {
		t.Fatal("the collector has no sent_files where the test looks for it")
	}
	body := src[start:]

	var sent []string
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`"([a-zA-Z]+)":`),             // inside a literal
		regexp.MustCompile(`entry\["([a-zA-Z]+)"\]\s*=`), // added to the row afterwards
	} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			sent = append(sent, m[1])
		}
	}
	if len(sent) < 5 {
		t.Fatalf("only %d keys found in the collector: the test reads the wrong place", len(sent))
	}

	known := map[string]bool{}
	typ := reflect.TypeOf(Sent{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			known[name] = true
		}
	}

	for _, key := range sent {
		if !known[key] {
			t.Errorf("the collector sends the field %q of a sent file and Sent has nowhere to put it: "+
				"the value is dropped between the two, silently", key)
		}
	}
}

// The checklist of a session is read by the collector into the shape the
// screens take. A key it puts into the checklist or into a step that Checklist
// or ChecklistItem does not declare is dropped between the two without a word,
// and the sheet of the checklist loses its times or its note with nobody able
// to say where.
func TestEveryChecklistFieldTheCollectorSendsHasAPlace(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "agent", "checklists.py"))
	if err != nil {
		t.Fatalf("the collector source is out of reach: %v", err)
	}
	src := string(raw)
	start := strings.Index(src, "def of(")
	if start < 0 {
		t.Fatal("the collector has no of() where the test looks for it")
	}
	body := src[start:]

	var sent []string
	keyRe := regexp.MustCompile(`"([a-zA-Z]+)":`)
	assignRe := regexp.MustCompile(`(?:step|checklist)\["([a-zA-Z]+)"\]\s*=`)
	for _, re := range []*regexp.Regexp{keyRe, assignRe} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			sent = append(sent, m[1])
		}
	}

	agyRaw, err := os.ReadFile(filepath.Join("..", "..", "agent", "agy_state.py"))
	if err != nil {
		t.Fatalf("agy_state.py is out of reach: %v", err)
	}
	agySrc := string(agyRaw)
	for _, fn := range []string{"def _update_checklist(", "def _copy_raw("} {
		at := strings.Index(agySrc, fn)
		if at < 0 {
			t.Fatalf("agy_state.py has no %s", fn)
		}
		sec := agySrc[at:]
		for _, stop := range []string{"\ndef ", "\nclass "} {
			if end := strings.Index(sec[1:], stop); end > 0 {
				sec = sec[:end+1]
			}
		}
		for _, m := range regexp.MustCompile(`checklist\s*=\s*\{([^}]*)\}`).FindAllStringSubmatch(sec, -1) {
			for _, km := range keyRe.FindAllStringSubmatch(m[1], -1) {
				sent = append(sent, km[1])
			}
		}
		for _, m := range regexp.MustCompile(`checklist\["([a-zA-Z]+)"\]\s*=`).FindAllStringSubmatch(sec, -1) {
			sent = append(sent, m[1])
		}
	}

	if len(sent) < 7 {
		t.Fatalf("only %d keys found in checklist sources: the test reads the wrong place", len(sent))
	}
	seen := map[string]bool{}
	for _, k := range sent {
		seen[k] = true
	}
	for _, req := range []string{"edited", "native"} {
		if !seen[req] {
			t.Errorf("guard missed %q in extracted checklist fields: %v", req, sent)
		}
	}

	known := map[string]bool{}
	for _, typ := range []reflect.Type{reflect.TypeOf(Checklist{}), reflect.TypeOf(ChecklistItem{})} {
		for i := 0; i < typ.NumField(); i++ {
			if name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]; name != "" && name != "-" {
				known[name] = true
			}
		}
	}
	for _, key := range sent {
		if !known[key] {
			t.Errorf("the collector sends the field %q of a checklist and Checklist has nowhere to put it: "+
				"the value is dropped between the two, silently", key)
		}
	}
}

// An observer and an alarm are read by the collector into the shape the rows
// of the background work take. A key it puts into one that WorkObserver,
// ObserverEnding or WorkAlarm does not declare is dropped between the two
// without a word, and the row loses when it last woke the session or how its
// command ended.
func TestEveryObserverAndAlarmFieldTheCollectorSendsHasAPlace(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "agent", "observers.py"))
	if err != nil {
		t.Fatalf("the collector source is out of reach: %v", err)
	}
	src := string(raw)
	for _, c := range []struct {
		fn    string
		types []reflect.Type
	}{
		{"def _view(", []reflect.Type{reflect.TypeOf(WorkObserver{})}},
		{"def _ending(", []reflect.Type{reflect.TypeOf(ObserverEnding{})}},
		{"def _alarm(", []reflect.Type{reflect.TypeOf(WorkAlarm{})}},
	} {
		start := strings.Index(src, c.fn)
		if start < 0 {
			t.Fatalf("the collector has no %s where the test looks for it", c.fn)
		}
		body := src[start:]
		if end := strings.Index(body[1:], "\ndef "); end > 0 {
			body = body[:end+1]
		}
		var sent []string
		for _, re := range []*regexp.Regexp{
			regexp.MustCompile(`"([a-zA-Z]+)": `),                       // inside a literal
			regexp.MustCompile(`(?:view|out)\["([a-zA-Z]+)"\]\s*=[^=]`), // added afterwards
		} {
			for _, m := range re.FindAllStringSubmatch(body, -1) {
				sent = append(sent, m[1])
			}
		}
		if len(sent) < 2 {
			t.Fatalf("only %d keys found in %s: the test reads the wrong place", len(sent), c.fn)
		}
		known := map[string]bool{}
		for _, typ := range c.types {
			for i := 0; i < typ.NumField(); i++ {
				if name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]; name != "" && name != "-" {
					known[name] = true
				}
			}
		}
		for _, key := range sent {
			if !known[key] {
				t.Errorf("the collector sends the field %q from %s and %v has nowhere to put it: "+
					"the value is dropped between the two, silently", key, c.fn, c.types)
			}
		}
	}
}

// Session links rely on ToolCall.Session, Item.Session and SessionNames
// surviving the collector-to-Go wire format without silently dropping fields.
func TestSessionLinkFieldsSurviveCollectorRoundTrip(t *testing.T) {
	itemRaw := []byte(`{"role":"mail","from":"question","source":"panel","session":"gem-1222","text":"Child gem-1222 asks","pos":1}`)
	var item Item
	if err := json.Unmarshal(itemRaw, &item); err != nil {
		t.Fatal(err)
	}
	if item.Session != "gem-1222" {
		t.Fatalf("Item.Session dropped: %+v", item)
	}
	callRaw := []byte(`{"name":"aacpanel: session_open","arg":"gem-2","session":"gem-2","seq":0,"pos":1,"index":0}`)
	var call ToolCall
	if err := json.Unmarshal(callRaw, &call); err != nil {
		t.Fatal(err)
	}
	if call.Session != "gem-2" || call.Arg != "gem-2" {
		t.Fatalf("ToolCall.Session dropped: %+v", call)
	}
	replyRaw := []byte(`{"ok":true,"sessionNames":[{"name":"worker","id":"11111111-1111-4111-8111-111111111111","lastAt":"2026-12-29T10:00:00Z","profile":"personal","alias":"codex-11111111"}]}`)
	var reply Reply
	if err := json.Unmarshal(replyRaw, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Names) != 1 || reply.Names[0].Name != "worker" || reply.Names[0].Alias != "codex-11111111" {
		t.Fatalf("Reply.Names dropped: %+v", reply.Names)
	}
}

// TestSessionLinkFieldsThroughRealCollector runs the Python collector directly
// against a transcript with session_open and a panel child question and parses
// its raw JSON output into chat.Reply, catching dropped fields across Python->Go.
func TestSessionLinkFieldsThroughRealCollector(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	transcript := filepath.Join(dir, "11111111-1111-4111-8111-111111111111.jsonl")
	lines := strings.Join([]string{
		`{"type":"assistant","timestamp":"2026-12-29T10:00:00Z","message":{"content":[{"type":"tool_use","id":"tu1","name":"mcp__aacpanel__session_open","input":{"dir":"/srv/proj","name":"gem"}}]}}`,
		`{"type":"user","timestamp":"2026-12-29T10:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"The panel opened a session in /srv/proj, account personal: session gem-2 started."}]}}`,
		`{"type":"user","timestamp":"2026-12-29T10:00:02Z","message":{"content":"<cross-session-message from-name=\"panel question\">Child gem-2 (personal) asks a question.\nAsk id: a1</cross-session-message>"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	agentDir := filepath.Join("..", "..", "agent")
	script := `import json, sys; sys.path.insert(0, sys.argv[1]); from chat.window import feed; print(json.dumps({"ok": True, **feed(sys.argv[2], 20)}))`
	cmd := exec.Command(py, "-c", script, agentDir, transcript)
	cmd.Env = append(os.Environ(), "AACP_STATE_DIR="+dir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("collector script failed: %v", err)
	}
	var reply Reply
	if err := json.Unmarshal(out, &reply); err != nil {
		t.Fatalf("unmarshal collector reply: %v (%s)", err, out)
	}
	if len(reply.Items) < 2 {
		t.Fatalf("expected tools + mail items, got %+v", reply.Items)
	}
	var gotCall *ToolCall
	var gotMail *Item
	for i := range reply.Items {
		it := &reply.Items[i]
		if it.Role == "tools" && len(it.Calls) == 1 {
			gotCall = &it.Calls[0]
		}
		if it.Role == "mail" && it.Source == "panel" && it.From == "question" {
			gotMail = it
		}
	}
	if gotCall == nil || gotCall.Arg != "gem-2" || gotCall.Session != "gem-2" {
		t.Fatalf("session_open call lost granted name across Python->Go: %+v (raw: %s)", gotCall, out)
	}
	if gotMail == nil || gotMail.Session != "gem-2" {
		t.Fatalf("panel question mail lost session across Python->Go: %+v (raw: %s)", gotMail, out)
	}
}

// topKeys returns the keys of the Python dict literal the text begins with,
// its own and not those of the dicts inside it.
func topKeys(src string) []string {
	var keys []string
	depth := 0
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			depth--
			if depth == 0 {
				return keys
			}
		case '"', '\'':
			end := i + 1
			for end < len(src) && src[end] != c {
				if src[end] == '\\' {
					end++
				}
				end++
			}
			if depth == 1 && strings.HasPrefix(strings.TrimLeft(src[end+1:], " "), ":") {
				keys = append(keys, src[i+1:end])
			}
			i = end
		}
	}
	return keys
}
