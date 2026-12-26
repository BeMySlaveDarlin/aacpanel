package hook

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/question"
)

func TestTurnReadsTheFinalTextAndBlocksQuestionsBeforeManualActions(t *testing.T) {
	dir, proc, config := inPlace(t)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": "conversation", "name": "work"})
	path := filepath.Join(dir, "transcript.jsonl")
	put := func(text string) {
		writeFile(t, path, `{"type":"user","message":{"content":"go"}}`+"\n"+
			`{"type":"assistant","uuid":"old","message":{"content":[{"type":"text","text":"Old?"}]}}`+"\n"+
			`{"type":"assistant","uuid":"side","isSidechain":true,"message":{"content":[{"type":"text","text":"Other agent?"}]}}`+"\n"+
			`{"type":"assistant","uuid":"last","message":{"content":[{"type":"text","text":`+string(mustJSON(t, text))+`}]}}`+"\n"+
			`{"type":"assistant","uuid":"tool","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`+"\n")
	}
	put("Please run this command")
	calls := 0
	mode := "block"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var got map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/api/turn" || json.NewDecoder(r.Body).Decode(&got) != nil || got["session"] != "work" || got["conversation"] != "conversation" || got["message"] != "last" || got["text"] != "Please run this command" {
			t.Errorf("turn payload: %+v", got)
		}
		switch mode {
		case "block":
			_, _ = w.Write([]byte(`{"action":" Run  the command ","block":true}`))
		case "empty":
			_, _ = w.Write([]byte(`{"action":"","block":true}`))
		case "question":
			_, _ = w.Write([]byte(`{"question":"  Publish  now? ","action":"","block":true}`))
		case "both":
			_, _ = w.Write([]byte(`{"question":"Publish now?","action":"Run the command","block":true}`))
		case "recorded":
			_, _ = w.Write([]byte(`{"action":"Run the command","block":false}`))
		case "error":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "malformed":
			_, _ = w.Write([]byte(`no verdict`))
		case "timeout":
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	t.Setenv("AACP_PANEL_URL", srv.URL)
	wasTimeout := turnTimeout
	turnTimeout = 50 * time.Millisecond
	t.Cleanup(func() { turnTimeout = wasTimeout })
	payload := map[string]any{"hook_event_name": "Stop", "session_id": "conversation", "transcript_path": path}
	for _, tc := range []struct {
		name        string
		over        map[string]any
		text        string
		mode        string
		reason      string
		call, block bool
	}{
		{name: "manual action", mode: "block", call: true, block: true, reason: "request"},
		{name: "question", mode: "question", call: true, block: true, reason: "AskUserQuestion"},
		{name: "question and action", mode: "both", call: true, block: true, reason: "AskUserQuestion"},
		{name: "recorded action", mode: "recorded", call: true},
		{name: "empty action", mode: "empty", call: true},
		{name: "error", mode: "error", call: true},
		{name: "invalid verdict", mode: "malformed", call: true},
		{name: "timeout", mode: "timeout", call: true},
		{name: "answering round", over: map[string]any{"stop_hook_active": true}},
		{name: "subagent", over: map[string]any{"agent_id": "agent"}},
		{name: "empty agent id", over: map[string]any{"agent_id": ""}},
		{name: "codex", over: map[string]any{"turn_id": "turn"}},
		{name: "outside panel", over: map[string]any{"session_id": "unmapped"}},
		{name: "other event", over: map[string]any{"hook_event_name": "SubagentStop"}},
		{name: "report", text: "The build passed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode = tc.mode
			text := tc.text
			if text == "" {
				text = "Please run this command"
			}
			put(text)
			before := calls
			r := turn("Stop", mustJSON(t, laid(payload, tc.over)), time.Now())
			if (calls > before) != tc.call || (r.Block != "") != tc.block || r.Context != "" {
				t.Fatalf("reply %+v, calls %d", r, calls-before)
			}
			if tc.block {
				summary := "“Run the command”"
				if tc.reason == "AskUserQuestion" {
					summary = "“Publish now?”"
				}
				if strings.Contains(r.Block, "\n") || !strings.Contains(r.Block, summary) || !strings.Contains(r.Block, tc.reason) {
					t.Fatalf("reason: %q", r.Block)
				}
				if tc.reason == "AskUserQuestion" && strings.Contains(r.Block, "secret_ask") {
					t.Fatalf("manual action won over the question: %q", r.Block)
				}
			}

		})
	}
	writeFile(t, path, `{"type":"assistant","uuid":"old","message":{"content":"Old?"}}`+"\n"+`{"type":"user","message":{"content":"new turn"}}`+"\n")
	if id, text := lastAgentText(path); id != "" || text != "" {
		t.Fatalf("the prior turn leaked into Stop: %q %q", id, text)
	}
}

func TestTurnUsesStopTextBeforeTheTranscriptCatchesUp(t *testing.T) {
	dir, proc, config := inPlace(t)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(HeldEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	const conversation = "11111111-1111-4111-8111-111111111111"
	const final = "Please run this command"
	const synthetic = "4643a2bc-221c-8022-a30f-98ac06f7f7e6"
	const recorded = "33333333-3333-4333-8333-333333333333"
	record := func(kind, id string, content any, extra map[string]any) string {
		return string(mustJSON(t, laid(map[string]any{"type": kind, "uuid": id, "message": map[string]any{"content": content}}, extra))) + "\n"
	}
	prompt := record("user", "", "!make test", nil)
	stale := record("assistant", "44444444-4444-4444-8444-444444444444", "Publish the old build?", nil)
	match := record("assistant", recorded, " \n"+final+"\t", nil)
	tool := record("assistant", "55555555-5555-4555-8555-555555555555", []any{map[string]any{"type": "tool_use", "name": "Bash"}}, nil)
	path := filepath.Join(dir, "transcript.jsonl")
	var received []map[string]string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/api/turn" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Errorf("unexpected turn request: %s %s %+v", r.Method, r.URL.Path, body)
		}
		received = append(received, body)
		_, _ = w.Write([]byte(`{"action":"Run the command","block":true}`))
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	for _, tc := range []struct {
		name, transcript, conversation, wantMessage, wantText string
		last                                                  any
		missing                                               bool
	}{
		{name: "final record missing", transcript: prompt, last: final, wantMessage: synthetic, wantText: final},
		{name: "stale text", transcript: prompt + stale, last: final, wantMessage: synthetic, wantText: final},
		{name: "prior turn matches", transcript: match + prompt, last: final, wantMessage: synthetic, wantText: final},
		{name: "unreadable transcript", missing: true, last: final, wantMessage: synthetic, wantText: final},
		{name: "matching text", transcript: prompt + match + tool, last: "\n " + final + " \n", wantMessage: recorded, wantText: final},
		{name: "match before another text", transcript: prompt + match + stale, last: final, wantMessage: recorded, wantText: final},
		{name: "matching text blocks", transcript: prompt + record("assistant", recorded, []any{
			map[string]any{"type": "text", "text": "Please run"}, map[string]any{"type": "text", "text": "this command"},
		}, nil), last: "Please run\n\nthis command", wantMessage: recorded, wantText: "Please run\n\nthis command"},
		{name: "agent and meta matches", transcript: prompt + record("assistant", recorded, final, map[string]any{"isSidechain": true}) +
			record("assistant", recorded, final, map[string]any{"isMeta": true}), last: final, wantMessage: synthetic, wantText: final},
		{name: "record without uuid", transcript: prompt + record("assistant", "", final, nil), last: final, wantMessage: synthetic, wantText: final},
		{name: "no stop text", transcript: prompt + match, wantMessage: recorded, wantText: final},
		{name: "empty stop text", transcript: prompt + match, last: "", wantMessage: recorded, wantText: final},
		{name: "blank stop text", transcript: prompt + match, last: " \n\t", wantMessage: recorded, wantText: final},
		{name: "stop report supersedes stale question", transcript: prompt + stale, last: "The build passed."},
		{name: "conversation scopes the key", transcript: prompt, conversation: "22222222-2222-4222-8222-222222222222",
			last: final, wantMessage: "7c304791-5934-8f95-9fad-3b12c9a0370a", wantText: final},
		{name: "text scopes the key", transcript: prompt, last: "Publish now?", wantMessage: "887f2917-4bdf-86bd-807a-fecbf2648d4f", wantText: "Publish now?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.conversation
			if id == "" {
				id = conversation
			}
			writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": id, "name": "work"})
			writeFile(t, path, tc.transcript)
			payload := map[string]any{"hook_event_name": "Stop", "session_id": id, "transcript_path": path}
			if tc.missing {
				payload["transcript_path"] = filepath.Join(dir, "missing.jsonl")
			}
			if tc.last != nil {
				payload["last_assistant_message"] = tc.last
			}
			for range 2 {
				before := len(received)
				code, out, errs := run(t, []string{"turn"}, string(mustJSON(t, payload)))
				if code != 0 || errs != "" {
					t.Fatalf("hook exit %d, stderr %q", code, errs)
				}
				if tc.wantMessage == "" {
					if len(received) != before || out != "" {
						t.Fatalf("a report triggered a review: %q, calls %d", out, len(received)-before)
					}
					continue
				}
				if len(received) != before+1 {
					t.Fatalf("the final text was not reviewed: calls %d, reply %q", len(received)-before, out)
				}
				got := received[before]
				if got["message"] != tc.wantMessage || got["text"] != tc.wantText || got["conversation"] != id || got["session"] != "work" {
					t.Fatalf("turn payload: %+v, want message %q and text %q", got, tc.wantMessage, tc.wantText)
				}
				var reply map[string]string
				if json.Unmarshal([]byte(out), &reply) != nil || reply["decision"] != "block" || !strings.Contains(reply["reason"], "request") {
					t.Fatalf("the manual action was not held: %q", out)
				}
			}
		})
	}
}

// A form and the prompt of the turn are found behind the tail a turn is read
// from: pictures fill a transcript by megabytes, and the form the person
// answered an hour ago still counts.
func TestTurnFindsFormsAndWordsBehindTheTailOfTheTurn(t *testing.T) {
	dir, proc, config := inPlace(t)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(HeldEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	wasTail := transcriptTail
	transcriptTail = 4 << 10
	t.Cleanup(func() { transcriptTail = wasTail })
	const conversation = "11111111-1111-4111-8111-111111111111"
	writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": conversation, "name": "work"})
	const final = "Moving the sessions waits for your word."
	record := func(v map[string]any) string { return string(mustJSON(t, v)) + "\n" }
	picture := strings.Repeat("A", 6<<10)
	filler := record(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "toolu_shot", "content": []any{map[string]any{"type": "image", "source": map[string]any{"data": picture}}}}}}})
	transcript := record(map[string]any{"type": "user", "message": map[string]any{"content": "Move the sessions of the account"}}) +
		record(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_move", "name": "AskUserQuestion", "input": map[string]any{"questions": []any{
				map[string]any{"question": "Move the working sessions now?", "header": "Move", "multiSelect": false, "options": []any{}}}}}}}}) +
		record(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "toolu_move", "content": "answered"}}},
			"toolUseResult": map[string]any{"answers": map[string]any{"Move the working sessions now?": "I will think it over"}}}) +
		filler + filler + filler +
		record(map[string]any{"type": "assistant", "uuid": "33333333-3333-4333-8333-333333333333", "message": map[string]any{"content": final}})
	if int64(len(transcript)) < 4*transcriptTail {
		t.Fatalf("the transcript of %d bytes does not reach behind the tail", len(transcript))
	}
	var received []turnBody
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body turnBody
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Errorf("turn payload unreadable")
		}
		received = append(received, body)
		_, _ = w.Write([]byte(`{"block":false}`))
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	path := filepath.Join(dir, "transcript.jsonl")
	writeFile(t, path, transcript)
	payload := map[string]any{"hook_event_name": "Stop", "session_id": conversation, "transcript_path": path, "last_assistant_message": final}
	if code, out, errs := run(t, []string{"turn"}, string(mustJSON(t, payload))); code != 0 || errs != "" || out != "" {
		t.Fatalf("hook exit %d, stdout %q, stderr %q", code, out, errs)
	}
	if len(received) != 1 {
		t.Fatalf("the turn was not reviewed: calls %d", len(received))
	}
	if want := []string{"[Move] Move the working sessions now? — answer: I will think it over"}; !slices.Equal(received[0].Asked, want) {
		t.Fatalf("asked %q, want %q", received[0].Asked, want)
	}
	if received[0].Human != "Move the sessions of the account" {
		t.Fatalf("human %q", received[0].Human)
	}
}

// What the person said in the turn travels with it: the prompt that began the
// turn and what was queued into it since, oldest first, and nothing of an
// earlier turn; so that the agent waiting for what the person said they would
// send is not taken for a question.
func TestTurnSendsWhatThePersonSaidInTheTurn(t *testing.T) {
	dir, proc, config := inPlace(t)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(HeldEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	const conversation = "11111111-1111-4111-8111-111111111111"
	writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": conversation, "name": "work"})
	const final = "Undid the invitation. Waiting for your scheme."
	record := func(v map[string]any) string { return string(mustJSON(t, v)) + "\n" }
	prompt := func(text string) string {
		return record(map[string]any{"type": "user", "message": map[string]any{"content": text}})
	}
	blocks := func(text string) string {
		return record(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}})
	}
	queued := func(text string) string {
		return record(map[string]any{"type": "attachment", "attachment": map[string]any{"type": "queued_command", "prompt": text}})
	}
	step := record(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_undo", "name": "Bash", "input": map[string]any{"command": "true"}}}}}) +
		record(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "toolu_undo", "content": "ok"}}}})
	last := record(map[string]any{"type": "assistant", "uuid": "33333333-3333-4333-8333-333333333333", "message": map[string]any{"content": final}})
	long := strings.Repeat("a long word ", question.HumanMax)
	var received []turnBody
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body turnBody
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Text != final {
			t.Errorf("turn payload: %+v", body)
		}
		received = append(received, body)
		_, _ = w.Write([]byte(`{"block":false}`))
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	path := filepath.Join(dir, "transcript.jsonl")
	for _, tc := range []struct{ name, transcript, want string }{
		{name: "the prompt and what was queued since", transcript: prompt("Invite Alex") + last + prompt("Cancel") + step +
			queued("I'll draw the scheme of the bus now") + step + last,
			want: "Cancel\n\nI'll draw the scheme of the bus now"},
		{name: "a prompt in blocks", transcript: blocks("Cancel") + step + last, want: "Cancel"},
		{name: "the newest of a long turn", transcript: prompt(long) + queued("I'll draw it") + last,
			want: question.Tail(long+"\n\nI'll draw it", question.HumanMax)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, path, tc.transcript)
			before := len(received)
			payload := map[string]any{"hook_event_name": "Stop", "session_id": conversation, "transcript_path": path, "last_assistant_message": final}
			if code, out, errs := run(t, []string{"turn"}, string(mustJSON(t, payload))); code != 0 || errs != "" || out != "" {
				t.Fatalf("hook exit %d, stdout %q, stderr %q", code, out, errs)
			}
			if len(received) != before+1 {
				t.Fatalf("the turn was not reviewed: calls %d", len(received)-before)
			}
			if got := received[before].Human; got != tc.want {
				t.Fatalf("human:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

// The forms the conversation already put to the person travel with the turn,
// newest first and with the answers they came back with, so that a report of
// them is not taken for a new question; a subagent's form is not the
// conversation's.
func TestTurnSendsTheQuestionsItsFormsAlreadyAsked(t *testing.T) {
	dir, proc, config := inPlace(t)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(HeldEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	const conversation = "11111111-1111-4111-8111-111111111111"
	writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": conversation, "name": "work"})
	const final = "Merging waits for your word. Shall I go on?"
	record := func(v map[string]any) string { return string(mustJSON(t, v)) + "\n" }
	prompt := func(text string) string {
		return record(map[string]any{"type": "user", "message": map[string]any{"content": text}})
	}
	form := func(id string, sidechain bool, questions ...string) string {
		var items []any
		for _, q := range questions {
			items = append(items, map[string]any{"question": q, "header": "Ask", "multiSelect": false, "options": []any{map[string]any{"label": "Yes", "description": ""}}})
		}
		return record(map[string]any{"type": "assistant", "uuid": id + "-call", "isSidechain": sidechain, "message": map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "Asking."},
			map[string]any{"type": "tool_use", "id": id, "name": "AskUserQuestion", "input": map[string]any{"questions": items}},
		}}})
	}
	answered := func(id string, answers map[string]any) string {
		return record(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "content": "Your questions have been answered."},
		}}, "toolUseResult": map[string]any{"questions": []any{}, "answers": answers}})
	}
	declined := func(id string) string {
		return record(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": true, "content": "The person put the question away."},
		}}, "toolUseResult": "Error: The person put the question away."})
	}
	last := record(map[string]any{"type": "assistant", "uuid": "33333333-3333-4333-8333-333333333333", "message": map[string]any{"content": final}})
	var many string
	var newest []string
	for i := range question.AskedMax + 2 {
		q := fmt.Sprintf("Question %d?", i+1)
		many += form(fmt.Sprintf("toolu_many%d", i), false, q) + answered(fmt.Sprintf("toolu_many%d", i), map[string]any{q: fmt.Sprintf("Answer %d", i+1)})
		newest = append([]string{"[Ask] " + q + " — answer: " + fmt.Sprintf("Answer %d", i+1)}, newest...)
	}
	// A long question sets the scene first and asks last: both ends travel.
	long, reply := strings.Repeat("The branch holds twenty commits of the epic. ", 6)+"When and how much of it should ship?", strings.Repeat("The second one ", 10)
	var received []turnBody
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body turnBody
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Text != final {
			t.Errorf("turn payload: %+v", body)
		}
		received = append(received, body)
		_, _ = w.Write([]byte(`{"block":false}`))
	}))
	defer service.Close()
	t.Setenv("AACP_PANEL_URL", service.URL)
	path := filepath.Join(dir, "transcript.jsonl")
	for _, tc := range []struct {
		name, transcript string
		want             []string
	}{
		{name: "no forms", transcript: prompt("go") + last},
		{name: "answered, open, declined and a subagent's", transcript: prompt("go") +
			form("toolu_merge", false, "Merge the branch  into main?") + answered("toolu_merge", map[string]any{"Merge the branch  into main?": "Later"}) +
			form("toolu_pair", false, "Which executor?", "Keep the old screen?") + answered("toolu_pair", map[string]any{"Which executor?": "Claude helper"}) +
			form("toolu_landing", false, "Publish the landing?") + declined("toolu_landing") +
			form("toolu_agent", true, "Agent question?") + answered("toolu_agent", map[string]any{"Agent question?": "Agent answer"}) +
			prompt("go on") + form("toolu_rename", false, "Rename the task?") + answered("toolu_rename", map[string]any{"Rename the task?": "Yes"}) + last,
			want: []string{
				"[Ask] Rename the task? — answer: Yes",
				"[Ask] Publish the landing?",
				"[Ask] Which executor? — answer: Claude helper",
				"[Ask] Keep the old screen?",
				"[Ask] Merge the branch into main? — answer: Later",
			}},
		{name: "the newest few", transcript: prompt("go") + many + last, want: newest[:question.AskedMax]},
		{name: "long lines", transcript: prompt("go") + form("toolu_long", false, long) + answered("toolu_long", map[string]any{long: reply}) + last,
			want: []string{"[Ask] " + long[:50] + " … " + long[len(long)-72:] + " — answer: " + question.Line(reply, 48)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, path, tc.transcript)
			before := len(received)
			payload := map[string]any{"hook_event_name": "Stop", "session_id": conversation, "transcript_path": path, "last_assistant_message": final}
			if code, out, errs := run(t, []string{"turn"}, string(mustJSON(t, payload))); code != 0 || errs != "" || out != "" {
				t.Fatalf("hook exit %d, stdout %q, stderr %q", code, out, errs)
			}
			if len(received) != before+1 {
				t.Fatalf("the turn was not reviewed: calls %d", len(received)-before)
			}
			got := received[before].Asked
			if !slices.Equal(got, tc.want) {
				t.Fatalf("asked:\n%q\nwant:\n%q", got, tc.want)
			}
			for _, line := range got {
				if n := len([]rune(line)); n > question.AskedLine {
					t.Fatalf("a line of %d characters: %q", n, line)
				}
			}
		})
	}
}

type turnBody struct {
	Conversation string   `json:"conversation"`
	Session      string   `json:"session"`
	Message      string   `json:"message"`
	Text         string   `json:"text"`
	Asked        []string `json:"asked"`
	Human        string   `json:"human"`
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCodexAndAgyTurnHooks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run"))
	t.Setenv("AACP_STATE_DIR", filepath.Join(dir, "state"))

	var received []turnBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body turnBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode turn body: %v", err)
		}
		received = append(received, body)
		_, _ = w.Write([]byte(`{"question":"Deploy now?","action":"Run make deploy","block":true}`))
	}))
	defer srv.Close()
	t.Setenv("AACP_PANEL_URL", srv.URL)

	// Codex turn hook reads Stop text, human prompt and verified_answer, and names the client's question tool.
	const thread = "01a12345-0000-7000-8000-00000000abcd"
	rollout := filepath.Join(dir, "rollout.jsonl")
	writeFile(t, rollout, strings.Join([]string{
		`{"timestamp":"2026-10-10T10:00:00Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `","item":{"type":"UserMessage","content":[{"type":"text","text":"Check release"}]}}}`,
		`{"timestamp":"2026-10-10T10:00:01Z","type":"retained_context","payload":{"type":"verified_answer","questions":[{"question":"Target env?","answer":"staging"}]}}`,
		`{"timestamp":"2026-10-10T10:00:02Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `","item":{"type":"AgentMessage","content":[{"type":"Text","text":"Deploy now?"}]}}}`,
	}, "\n")+"\n")
	t.Setenv(CodexHomeEnv, "/home/u/.codex")
	t.Setenv(AgyEnv, "")
	cxPayload := mustJSON(t, map[string]any{"hook_event_name": "Stop", "session_id": thread, "turn_id": "t1", "transcript_path": rollout})
	reply := turn("Stop", cxPayload, time.Now())
	if !strings.Contains(reply.Block, "client's question tool") || strings.Contains(reply.Block, "AskUserQuestion") {
		t.Fatalf("codex turn reply = %+v", reply)
	}
	if len(received) != 1 || received[0].Session != "codex-0000abcd" || received[0].Human != "Check release" ||
		!slices.Equal(received[0].Asked, []string{"Target env? — answer: staging"}) || received[0].Text != "Deploy now?" {
		t.Fatalf("codex turn body = %+v", received)
	}

	// Agy turn hook reads transcript_full.jsonl, unwraps USER_INPUT, skips error stops, and names ask_question.
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(AgyEnv, "1")
	t.Setenv("AACP_SESSION", "gem-work")
	const sid = "ec33ebf9-0cba-4100-8142-c61503f6c587"
	agyTx := filepath.Join(dir, "transcript_full.jsonl")
	writeFile(t, agyTx, strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-10-10T10:00:00Z","content":"<USER_REQUEST>\nVerify deploy\n</USER_REQUEST>\n<ADDITIONAL_METADATA>meta</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-10-10T10:00:01Z","tool_calls":[{"name":"ask_question","args":{"questions":[{"question":"Which region?","header":"Region"}]}}]}`,
		`{"step_index":2,"type":"GENERIC","created_at":"2026-10-10T10:00:02Z","content":"Created At: 2026-10-10T10:00:02Z\nA1: eu-central"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-10-10T10:00:03Z","content":"Deploy now?"}`,
	}, "\n")+"\n")
	agyErr := mustJSON(t, map[string]any{"hook_event_name": "Stop", "session_id": sid, "agy_transcript": agyTx, "agy_error": "cancelled"})
	if r := turn("Stop", agyErr, time.Now()); r.Block != "" || len(received) != 1 {
		t.Fatalf("agy error stop should skip: %+v calls=%d", r, len(received))
	}
	agyOK := mustJSON(t, map[string]any{"hook_event_name": "Stop", "session_id": sid, "agy_transcript": agyTx})
	r := turn("Stop", agyOK, time.Now())
	if !strings.Contains(r.Block, "ask_question") || len(received) != 2 {
		t.Fatalf("agy turn reply = %+v calls=%d", r, len(received))
	}
	if received[1].Session != "gem-work" || received[1].Human != "Verify deploy" ||
		!slices.Equal(received[1].Asked, []string{"[Region] Which region? — answer: eu-central"}) {
		t.Fatalf("agy turn body = %+v", received[1])
	}
}
