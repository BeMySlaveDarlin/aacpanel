package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/hostcfg"
)

// stampCases holds the fixture of stamp output. The numbers of the
// snapshots keep the form they are written in: python says 41 and 41.0
// apart, and so must the snapshot the test writes.
type stampCases struct {
	Now       int64                      `json:"now"`
	Offset    int                        `json:"offset"`
	Snapshots map[string]json.RawMessage `json:"snapshots"`
	Cases     []struct {
		What   string            `json:"what"`
		Guards *string           `json:"guards"`
		Env    map[string]string `json:"env"`
		Files  map[string]struct {
			Text string `json:"text"`
			Age  int64  `json:"age"`
		} `json:"files"`
		Steps []stampStep `json:"steps"`
	} `json:"cases"`
}

type stampStep struct {
	At      int64                      `json:"at"`
	Event   string                     `json:"event"`
	State   json.RawMessage            `json:"state"`
	Set     map[string]json.RawMessage `json:"set"`
	Raw     *string                    `json:"raw"`
	Input   *string                    `json:"input"`
	Payload json.RawMessage            `json:"payload"`
	Says    []string                   `json:"says"`
	// Mark is the mark of the role of the conversation after the step: a
	// string, or null for no mark; left out, it is not looked at.
	Mark    json.RawMessage `json:"mark"`
	Listing []string        `json:"listing"`
}

func readStampCases(t *testing.T) stampCases {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "claude", "testdata", "prompt-stamp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c stampCases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Cases) == 0 {
		t.Fatal("the shared cases are empty: the test checks nothing")
	}
	return c
}

// decodeKeeping reads JSON with its numbers as they are written.
func decodeKeeping(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// layOver sets values at dotted paths of a snapshot, a list index as a number.
func layOver(t *testing.T, snapshot any, set map[string]json.RawMessage) any {
	t.Helper()
	for path, value := range set {
		parts := strings.Split(path, ".")
		node := snapshot
		for i, part := range parts {
			last := i == len(parts)-1
			switch n := node.(type) {
			case map[string]any:
				if last {
					n[part] = decodeKeeping(t, value)
				}
				node = n[part]
			case []any:
				idx, err := strconv.Atoi(part)
				if err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				if last {
					n[idx] = decodeKeeping(t, value)
				}
				node = n[idx]
			default:
				t.Fatalf("%s: no %s in the snapshot", path, part)
			}
		}
	}
	return snapshot
}

func TestTheSharedCasesOfTheStamp(t *testing.T) {
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"automatic":true}`))
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)
	c := readStampCases(t)
	zone := time.FixedZone("", c.Offset)
	for _, cs := range c.Cases {
		t.Run(cs.What, func(t *testing.T) {
			xdg, state := t.TempDir(), t.TempDir()
			t.Setenv("XDG_STATE_HOME", xdg)
			t.Setenv("AACP_STATE_DIR", state)
			t.Setenv("CLAUDE_PROJECT_DIR", "")
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			for k, v := range cs.Env {
				t.Setenv(k, v)
			}
			if cs.Guards != nil {
				writeFile(t, filepath.Join(xdg, "aacpanel", "guards.tsv"), *cs.Guards)
			}
			for name, f := range cs.Files {
				path := filepath.Join(state, name)
				writeFile(t, path, f.Text)
				then := time.Unix(c.Now-f.Age, 0)
				if err := os.Chtimes(path, then, then); err != nil {
					t.Fatal(err)
				}
			}
			snapshot := filepath.Join(state, "state.json")
			for i, st := range cs.Steps {
				switch {
				case st.Raw != nil:
					writeFile(t, snapshot, *st.Raw)
				case st.State != nil:
					body := []byte(st.State)
					var name string
					if st.State[0] == '"' && json.Unmarshal(st.State, &name) == nil {
						data := layOver(t, decodeKeeping(t, c.Snapshots[name]), st.Set)
						var err error
						if body, err = json.Marshal(data); err != nil {
							t.Fatal(err)
						}
					}
					writeFile(t, snapshot, string(body))
				}
				event := st.Event
				if event == "" {
					event = "UserPromptSubmit"
				}
				input := string(st.Payload)
				if st.Input != nil {
					input = *st.Input
				}
				now := time.Unix(c.Now+st.At, 0).In(zone)
				said := stampPrompt(event, []byte(input), now).Context
				if want := strings.Join(st.Says, "\n"); said != want {
					t.Errorf("step %d said:\n%s\nwant:\n%s", i, said, want)
				}
				var p struct {
					Session string `json:"session_id"`
				}
				_ = json.Unmarshal(st.Payload, &p)
				if st.Mark != nil {
					var want *string
					if err := json.Unmarshal(st.Mark, &want); err != nil {
						t.Fatal(err)
					}
					got, err := os.ReadFile(filepath.Join(state, "role-"+p.Session+".state"))
					switch {
					case want == nil && err == nil:
						t.Errorf("step %d: a mark of the role is left: %q", i, got)
					case want != nil && (err != nil || string(got) != *want):
						t.Errorf("step %d: the mark of the role reads %q (%v), want %q", i, got, err, *want)
					}
				}
				if st.Listing != nil {
					if got := names(t, state); !slices.Equal(got, st.Listing) {
						t.Errorf("step %d: the state directory holds %v, want %v", i, got, st.Listing)
					}
				}
			}
		})
	}
}

func TestCodexStampUsesTheThreadsAccount(t *testing.T) {
	for _, tc := range []struct {
		name, row, installed, env, turn, want string
	}{
		{"thread beats the hook environment", `{"agent":"codex","codexHome":"/home/u/.codex-work"}`, "/home/u/.codex", "/home/u/.codex", "", "Limits:   week 32%"},
		{"new thread uses the installed home", "", "/home/u/.codex-work", "", "t", "Limits:   week 32%"},
		{"old hook inherits a custom home", "", "", "/home/u/.codex-work", "t", "Limits:   week 32%"},
		{"old default hook needs no home variable", "", "", "", "t", "Limits:   week 45%"},
		{"unknown home borrows no limits", "", "/home/u/.missing", "", "t", ""},
		{"claude keeps its contour despite inherited codex home", `{"agent":"claude"}`, "", "/home/u/.codex-work", "", "Limits:   5h 12% · week 10%"},
		{"thread on the home of an account", `{"agent":"codex","codexHome":"/home/u/.aacpanel/contours/work/codex/accounts/cx"}`, "", "/home/u/.codex", "", "Limits:   week 55%"},
		{"hook of an account's home", "", "/home/u/.aacpanel/contours/work/codex/accounts/cx", "", "t", "Limits:   week 55%"},
		{"hook shared by the accounts of a contour", "", "/home/u/.aacpanel/contours/work/codex/shared",
			"/home/u/.aacpanel/contours/work/codex/accounts/cx", "t", "Limits:   week 55%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("AACP_STATE_DIR", state)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("HOME", "/home/u")
			t.Setenv(CodexHomeEnv, tc.installed)
			t.Setenv("CODEX_HOME", tc.env)
			t.Setenv("CLAUDE_CONFIG_DIR", "/home/u/.claude-work")
			rows := []any{}
			if tc.row != "" {
				row := decodeKeeping(t, []byte(tc.row)).(map[string]any)
				row["sessionId"] = "thread"
				rows = append(rows, row)
			}
			limits := decodeKeeping(t, []byte(`{"contours":[
				{"profile":"personal","configDir":"/home/u/.claude","fiveHour":{"pct":2},"sevenDay":{"pct":93},"codex":{"codexHome":"/home/u/.codex","windows":[{"pct":45,"windowMins":10080}]}},
				{"profile":"work","configDir":"/home/u/.claude-work","fiveHour":{"pct":12},"sevenDay":{"pct":10},"codex":{"codexHome":"/home/u/.codex-work","windows":[{"pct":32,"windowMins":10080}]}}
			],"accounts":[
				{"profile":"work","agent":"codex","account":"cx","configDir":"/home/u/.aacpanel/contours/work/codex/accounts/cx",
				 "codexHome":"/home/u/.aacpanel/contours/work/codex/accounts/cx","windows":[{"pct":55,"windowMins":10080}]}
			]}`))
			now := time.Unix(1700000000, 0)
			writeJSON(t, filepath.Join(state, "state.json"), map[string]any{"at": now.Unix(), "sessions": rows, "limits": limits})
			payload, _ := json.Marshal(map[string]any{"session_id": "thread", "turn_id": tc.turn})
			got := ""
			for _, line := range strings.Split(stampPrompt("UserPromptSubmit", payload, now).Context, "\n") {
				if strings.HasPrefix(line, "Limits:") {
					got = line
				}
			}
			if got != tc.want {
				t.Fatalf("limits %q, want %q", got, tc.want)
			}
		})
	}
}

// A codex started by hand at the old place of a moved home runs with a link
// to the home of its account for CODEX_HOME: the stamp finds the account's
// row by where the link leads.
func TestCodexStampFollowsTheOldPlaceOfAMovedHome(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "contours", "work", "codex", "accounts", "cx")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, ".codex-work")
	if err := os.Symlink(home, old); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv(CodexHomeEnv, filepath.Join(dir, "contours", "work", "codex", "shared"))
	t.Setenv("CODEX_HOME", old)
	limits := decodeKeeping(t, []byte(`{"contours":[],"accounts":[
		{"profile":"work","agent":"codex","account":"cx","configDir":"`+home+`","codexHome":"`+home+`",
		 "windows":[{"pct":55,"windowMins":10080}]}]}`))
	now := time.Unix(1700000000, 0)
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{"at": now.Unix(), "sessions": []any{}, "limits": limits})
	payload, _ := json.Marshal(map[string]any{"session_id": "thread", "turn_id": "t"})
	said := stampPrompt("UserPromptSubmit", payload, now).Context
	if !strings.Contains(said, "Limits:   week 55%") {
		t.Errorf("codex at the old place of its home is told:\n%s", said)
	}
}

func TestContextLineLeavesTheAutomaticRestartThresholdOut(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restart bool
		unsure  bool
		known   bool
		want    string
	}{
		{"automatic restart", true, false, true, "Context:  688k/1M (69%)"},
		{"manual finalization", false, false, true, "Context:  688k/1M (69%) · finalize from 700k"},
		{"the panel could not say", false, true, true, "Context:  688k/1M (69%)"},
		{"automatic restart with an approximate window", true, false, false, "Context:  688k/1M (69%) · the model window is not exact"},
		{"manual finalization with an approximate window", false, false, false, "Context:  688k/1M (69%) · finalize from 700k · the model window is not exact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := decodeKeeping(t, []byte(`{"sessions":[{"sessionId":"mine","tokens":688000,"limit":1000000,"pct":68.8}]}`)).(map[string]any)
			sessionOf(state, "mine")["limitKnown"] = tc.known
			if got := lineContext(state, "mine", action.Guard{Cap: 70, Restart: tc.restart}, tc.unsure); got != tc.want {
				t.Fatalf("context line %q, want %q", got, tc.want)
			}
		})
	}
}

// The stamp promises a restart only once the panel confirms it, tells the
// session to finalize only once the panel says no, and names neither when the
// panel could not say: a slow or unready service is no reason for a session
// the panel manages to wind its work down.
func TestStampPromisesARestartOnlyAfterThePanelConfirmsIt(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       bool
		finalize   bool
		past       bool
	}{
		{"confirmed", `{"automatic":true,"cap":80}`, http.StatusOK, true, false, true},
		{"changed cap", `{"automatic":true,"cap":90}`, http.StatusOK, true, false, false},
		{"excluded", `{"automatic":false}`, http.StatusOK, false, true, true},
		{"old service", `{}`, http.StatusOK, false, false, true},
		{"unavailable", `{"automatic":true}`, http.StatusServiceUnavailable, false, false, true},
		{"malformed", `{`, http.StatusOK, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/session/restart-policy" || r.URL.Query().Get("conversation") != "thread" {
					t.Errorf("unexpected policy request: %s %s", r.Method, r.URL)
				}
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			t.Cleanup(panel.Close)
			t.Setenv(hostcfg.PanelEnv, panel.URL)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("CLAUDE_PROJECT_DIR", "")
			state := t.TempDir()
			t.Setenv(hostcfg.StateDirEnv, state)
			writeFile(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "aacpanel", "guards.tsv"), "/srv/proj\t80\t1\n")
			writeFile(t, filepath.Join(state, "state.json"), `{"sessions":[{"sessionId":"thread","tokens":850000,"limit":1000000,"pct":85}]}`)
			stamp := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"thread","cwd":"/srv/proj"}`), time.Now()).Context
			contextLine := "Context:  850k/1M (85%)"
			if tc.finalize {
				contextLine += " · finalize from 800k"
			}
			lines := strings.Split(stamp, "\n")
			if len(lines) < 2 || lines[1] != contextLine || strings.Contains(stamp, "CONTEXT past the cap") != tc.past ||
				strings.Contains(stamp, "start no new work") != (tc.want && tc.past) || strings.Contains(stamp, "the panel asks") != (tc.want && tc.past) {
				t.Fatalf("the stamp promised an unconfirmed restart:\n%s", stamp)
			}
		})
	}
}

// A linked worktree kept outside its project, under the contour's own tree,
// takes the guard of its main checkout: the restart cycle of the service
// resolves it the same way, and the contour's guard would tell the session to
// finalize for a restart the panel will make. A worktree the map names keeps
// its own guard.
func TestAWorktreeOutsideItsProjectTakesTheGuardOfItsMainCheckout(t *testing.T) {
	for _, tc := range []struct {
		name, guards, want string
		asked              bool
	}{
		{"unnamed", "%[1]s/contour\t50\t0\n%[1]s/contour/proj\t70\t1\n", "Context:  600k/1M (60%)", true},
		{"named", "%[1]s/contour\t50\t0\n%[1]s/contour/proj\t70\t1\n%[1]s/contour/worktrees/proj-w\t40\t0\n", "Context:  600k/1M (60%) · finalize from 400k", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			main := filepath.Join(root, "contour", "proj")
			top := filepath.Join(root, "contour", "worktrees", "proj-w")
			writeFile(t, filepath.Join(main, ".git", "HEAD"), "ref: refs/heads/main\n")
			writeFile(t, filepath.Join(main, ".git", "worktrees", "proj-w", "commondir"), "../..\n")
			writeFile(t, filepath.Join(top, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "proj-w")+"\n")
			if err := os.MkdirAll(filepath.Join(top, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			asked := false
			panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = true
				w.Write([]byte(`{"automatic":true,"cap":70}`))
			}))
			t.Cleanup(panel.Close)
			t.Setenv(hostcfg.PanelEnv, panel.URL)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("CLAUDE_PROJECT_DIR", "")
			state := t.TempDir()
			t.Setenv(hostcfg.StateDirEnv, state)
			writeFile(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "aacpanel", "guards.tsv"), fmt.Sprintf(tc.guards, root))
			writeFile(t, filepath.Join(state, "state.json"), `{"sessions":[{"sessionId":"thread","tokens":600000,"limit":1000000,"pct":60}]}`)
			payload, _ := json.Marshal(map[string]any{"session_id": "thread", "cwd": filepath.Join(top, "sub")})
			stamp := stampPrompt("UserPromptSubmit", payload, time.Now()).Context
			if lines := strings.Split(stamp, "\n"); len(lines) < 2 || lines[1] != tc.want || asked != tc.asked {
				t.Fatalf("the worktree's stamp asked the panel %v, want %v:\n%s", asked, tc.asked, stamp)
			}
		})
	}
}

func TestClaudeStampNamesOnlyKnownWindows(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`"fiveHour":{"pct":12},"sevenDay":{"pct":10}`, "Limits:   5h 12% · week 10%"},
		{`"sevenDay":{"pct":10},"ageSec":1200`, "Limits:   week 10% (the snapshot is 20 min old)"},
		{`"ageSec":180`, ""},
	} {
		state := decodeKeeping(t, []byte(`{"limits":{"contours":[{"profile":"personal","configDir":"/home/u/.claude",`+tc.body+`}]}}`)).(map[string]any)
		if got := lineLimits(state, "/home/u/.claude"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestCodexStampNamesOnlyKnownWindows(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`"windows":[{"pct":0,"windowMins":300},{"pct":45,"windowMins":10080}],"ageSec":180`, "Limits:   5h 0% · week 45% (the snapshot is 3 min old)"},
		{`"windows":[{"pct":14,"windowMins":90},{"pct":2,"windowMins":null}]`, "Limits:   90m 14% · window 2%"},
		{`"sevenDay":{"pct":45}`, "Limits:   week 45%"},
		{`"fiveHour":{"pct":8}`, "Limits:   5h 8%"},
		{`"windows":[],"ageSec":180`, ""},
	} {
		state := decodeKeeping(t, []byte(`{"limits":{"ageSec":9999,"codex":{"codexHome":"/home/u/.codex",`+tc.body+`}}}`)).(map[string]any)
		if got := lineCodexLimits(state, "/home/u/.codex"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.body, got, tc.want)
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The stamp answers the event its command names after its name, and the
// prompt before every one when none is named; an event it does not answer is
// said on stderr and answered with nothing, exit 0 all the same.
func TestTheStampAnswersTheEventItsCommandNames(t *testing.T) {
	t.Setenv("AACP_STATE_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, c := range []struct {
		args  []string
		event string
		errs  string
	}{
		{[]string{"prompt-stamp"}, "UserPromptSubmit", ""},
		{[]string{"prompt-stamp", "UserPromptSubmit"}, "UserPromptSubmit", ""},
		{[]string{"prompt-stamp", "Stop"}, "", "does not answer Stop"},
	} {
		code, out, errs := run(t, c.args, `{"session_id": "s1"}`)
		if code != 0 || !strings.Contains(errs, c.errs) || (c.errs == "" && errs != "") {
			t.Errorf("%v: exit %d, stderr %q", c.args, code, errs)
		}
		if c.event == "" {
			if out != "" {
				t.Errorf("%v said %q", c.args, out)
			}
			continue
		}
		var reply struct {
			Out struct {
				Event   string `json:"hookEventName"`
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || reply.Out.Event != c.event ||
			!strings.Contains(reply.Out.Context, "The host snapshot is unavailable") {
			t.Errorf("%v answered %q (%v)", c.args, out, err)
		}
	}
}

func TestTheStampRejectsToolBatches(t *testing.T) {
	t.Setenv("AACP_STATE_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	code, out, errs := run(t, []string{"prompt-stamp", "PostToolBatch"}, `{}`)
	if code != 0 || out != "" || !strings.Contains(errs, "does not answer PostToolBatch") {
		t.Errorf("a tool batch: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

// python's str of a number of the JSON: an int whole, a float with its point
// or its exponent.
func TestNumbersAreSaidAsPythonSaysThem(t *testing.T) {
	for in, want := range map[string]string{
		"41": "41", "-0": "0", "41.0": "41.0", "41.5": "41.5", "1e3": "1000.0", "1E3": "1000.0",
		"0.0001": "0.0001", "0.00001": "1e-05", "1e16": "1e+16", "1e15": "1000000000000000.0",
		"1.5e300": "1.5e+300", "-0.0": "-0.0", "1e400": "inf", "123456789012345678.0": "1.2345678901234568e+17",
	} {
		if got := pyStr(json.Number(in)); got != want {
			t.Errorf("%s is said %q, python says %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{0.5: "0", 1.5: "2", 2.5: "2", -0.4: "0", 79.5: "80", 1e20: "100000000000000000000"} {
		if got := whole(in); got != want {
			t.Errorf("round(%v) is %q, python's is %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{0.5: "0", 2.5: "2", 3.5: "4", -0.4: "-0", 43.6: "44"} {
		if got := fixed(in); got != want {
			t.Errorf("%v:.0f is %q, python's is %q", in, got, want)
		}
	}
}

func TestCodexRoleStampFindsTheThreadAndKeepsItsToldMark(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const id = "019a1f00-0000-7000-8000-00000000abcd"
	row := map[string]any{"agent": "codex", "sessionId": id, "codexHome": "/srv/codex", "role": "the db split"}
	now := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		text, agent, want string
		compacts          int
		mark              bool
	}{
		{"the db split", "worker", "", 0, false},
		{"the db split", "", "Role:     the db split", 0, true},
		{"the db split", "", "", 0, true},
		{"the db split", "", "Role:     the db split", 1, true},
		{"the schema review", "", "Role:     the schema review", 1, true},
		{"", "", "Role:     none now: the role this session was told is cleared", 1, false},
	} {
		row["role"], row["compacts"] = tc.text, tc.compacts
		writeJSON(t, filepath.Join(state, "state.json"), map[string]any{"at": now.Unix(), "sessions": []any{row}})
		payload, _ := json.Marshal(map[string]any{"session_id": id, "turn_id": "turn", "agent_id": tc.agent})
		got := ""
		for _, line := range strings.Split(stampPrompt("UserPromptSubmit", payload, now).Context, "\n") {
			if strings.HasPrefix(line, "Role:") {
				got = line
			}
		}
		if got != tc.want {
			t.Fatalf("role %q at compaction %d: %q, want %q", tc.text, tc.compacts, got, tc.want)
		}
		_, err := os.Stat(filepath.Join(state, "role-"+id+".state"))
		if (err == nil) != tc.mark {
			t.Fatalf("the thread's told mark: %v, want present %v", err, tc.mark)
		}
	}
}

func TestChecklistEditedStampLine(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	now := time.Unix(1700000000, 0)
	const want = "Checklist: the person changed it; read it with the checklist tool before going on"

	for _, tc := range []struct {
		name   string
		row    map[string]any
		agent  string
		want   bool
		envKey string
	}{
		{"claude edited", map[string]any{"sessionId": "c1", "checklist": map[string]any{"at": "2026-12-29T10:00:00Z", "edited": "2026-12-29T10:01:00Z"}}, "", true, ""},
		{"claude cleared", map[string]any{"sessionId": "c1", "checklist": map[string]any{"at": "2026-12-29T10:00:00Z"}}, "", false, ""},
		{"claude subagent", map[string]any{"sessionId": "c1", "checklist": map[string]any{"at": "2026-12-29T10:00:00Z", "edited": "2026-12-29T10:01:00Z"}}, "sub1", false, ""},
		{"codex edited", map[string]any{"agent": "codex", "sessionId": "c1", "codexHome": "/srv/codex", "checklist": map[string]any{"edited": "2026-12-29T10:01:00Z"}}, "", true, ""},
		{"agy edited", map[string]any{"agent": "agy", "sessionId": "c1", "checklist": map[string]any{"edited": "2026-12-29T10:01:00Z"}}, "", true, AgyEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envKey != "" {
				t.Setenv(tc.envKey, "1")
			}
			writeJSON(t, filepath.Join(state, "state.json"), map[string]any{"at": now.Unix(), "sessions": []any{tc.row}})
			payload, _ := json.Marshal(map[string]any{"session_id": "c1", "agent_id": tc.agent})
			got := strings.Contains(stampPrompt("UserPromptSubmit", payload, now).Context, want)
			if got != tc.want {
				t.Fatalf("checklist line present=%v, want %v", got, tc.want)
			}
		})
	}
}
