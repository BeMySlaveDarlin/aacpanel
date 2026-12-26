package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/hostcfg"
	"aacpanel/internal/question"
)

const turnWait = 15 * time.Second

var turnTimeout = turnWait

func turn(_ string, payload []byte, _ time.Time) Reply {
	p, ok := loadNumbers(payload).(map[string]any)
	if !ok || truthy(p["stop_hook_active"]) {
		return Reply{}
	}
	if _, agent := p["agent_id"]; agent {
		return Reply{}
	}
	if event, ok := p["hook_event_name"]; ok && event != "Stop" {
		return Reply{}
	}
	if _, codex := codexHome(nil, p); codex {
		return Reply{}
	}
	id, _ := p["session_id"].(string)
	message, text := stopAgentText(p)
	if id == "" || message == "" || !question.Candidate(text) {
		return Reply{}
	}
	pid, session := claudeOf(id)
	if session == nil {
		return Reply{}
	}
	name := sessionName(pid, session)
	if name == "" {
		return Reply{}
	}
	path, _ := p["transcript_path"].(string)
	body, err := json.Marshal(struct {
		Conversation string   `json:"conversation"`
		Session      string   `json:"session"`
		Message      string   `json:"message"`
		Text         string   `json:"text"`
		Asked        []string `json:"asked,omitempty"`
		Human        string   `json:"human,omitempty"`
	}{id, name, message, text, askedBefore(path), humanSaid(path)})
	if err != nil {
		return Reply{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(hostcfg.PanelURL(), "/")+"/api/turn", bytes.NewReader(body))
	if err != nil {
		return Reply{}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Reply{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Reply{}
	}
	var verdict struct {
		Question string `json:"question"`
		Action   string `json:"action"`
		Block    bool   `json:"block"`
		Card     struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"card"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&verdict) != nil {
		return Reply{}
	}
	if verdict.Card.ID != "" {
		leaveCard(hostcfg.Load().StateDir, id, verdict.Card.ID, verdict.Card.Title)
	}
	if !verdict.Block {
		return Reply{}
	}
	if what := question.Line(verdict.Question, 140); what != "" {
		return Reply{Block: "This turn asks the person a question in prose: “" + what + "”. A prose question does not reach the person. Ask it through AskUserQuestion. If it is not a question for the person, end the turn."}
	}
	action := question.Line(verdict.Action, 140)
	if action == "" {
		return Reply{}
	}
	return Reply{Block: "This turn asks the person to do something by hand: “" + action + "”. Hand it over as an act so the panel shows it as their move — request with steps (a command goes into its step), or secret_ask for a credential. If it already is an act or is not for the person, end the turn."}
}

// Stream callbacks can precede the transcript write, so Stop's text is
// authoritative and a missing record must not postpone the check.
func stopAgentText(p map[string]any) (string, string) {
	path, _ := p["transcript_path"].(string)
	text, _ := p["last_assistant_message"].(string)
	text = strings.TrimSpace(text)
	if text == "" {
		return lastAgentText(path)
	}
	for record := range newestFirst(path) {
		if isPrompt(record) {
			break
		}
		if agentText(record) == text {
			if id, _ := record["uuid"].(string); id != "" {
				return id, text
			}
		}
	}
	id, _ := p["session_id"].(string)
	sum := sha256.Sum256([]byte(id + "\x00" + text))
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]), text
}

// askedBefore are the questions this conversation's agent already put to the
// person through AskUserQuestion, newest first, each with the person's answer
// when the form came back with one: without them the classifier takes a
// retelling of a form, a report of its answer or waiting on it for a new
// question. The answers lie in the result record, which follows its call and
// so is read first from the end.
func askedBefore(path string) []string {
	answers := map[string]map[string]any{}
	var asked []string
	for record := range newestWithin(path, formsTail, mentionsForm) {
		blocks, _ := contentOf(record).([]any)
		if record["type"] == "user" {
			result, _ := record["toolUseResult"].(map[string]any)
			given, _ := result["answers"].(map[string]any)
			for _, b := range blocks {
				block, _ := b.(map[string]any)
				if id, _ := block["tool_use_id"].(string); block["type"] == "tool_result" && id != "" && given != nil {
					answers[id] = given
				}
			}
			continue
		}
		if record["type"] != "assistant" {
			continue
		}
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if block["type"] != "tool_use" || block["name"] != "AskUserQuestion" {
				continue
			}
			id, _ := block["id"].(string)
			input, _ := block["input"].(map[string]any)
			questions, _ := input["questions"].([]any)
			for _, q := range questions {
				item, _ := q.(map[string]any)
				text, _ := item["question"].(string)
				header, _ := item["header"].(string)
				line := askedLine(header, text)
				if line == "" {
					continue
				}
				answer, _ := answers[id][text].(string)
				if answer = question.Line(answer, 48); answer != "" {
					line += " — answer: " + answer
				}
				if asked = append(asked, line); len(asked) == question.AskedMax {
					return asked
				}
			}
		}
	}
	return asked
}

// humanSaid is what the person said in this turn: the prompt that began it and
// the messages queued into it since, oldest first, its newest part kept when it
// runs long. Without it the classifier takes the agent waiting for what the
// person said they would send for a question.
func humanSaid(path string) string {
	var said []string
	for record := range newestWithin(path, formsTail, spokenIn) {
		if record["type"] == "attachment" {
			queued, _ := record["attachment"].(map[string]any)
			if text, _ := queued["prompt"].(string); queued["type"] == "queued_command" && strings.TrimSpace(text) != "" {
				said = append(said, text)
			}
			continue
		}
		if !isPrompt(record) {
			continue
		}
		switch content := contentOf(record).(type) {
		case string:
			said = append(said, content)
		case []any:
			var text []string
			for _, item := range content {
				if b, ok := item.(map[string]any); ok && b["type"] == "text" {
					if s, ok := b["text"].(string); ok {
						text = append(text, s)
					}
				}
			}
			said = append(said, strings.Join(text, "\n\n"))
		}
		break
	}
	slices.Reverse(said)
	return question.Tail(strings.Join(said, "\n\n"), question.HumanMax)
}

// formsTail is how far back a transcript is searched for forms and for what the
// person said in the turn. Pictures and long reports fill a transcript by
// megabytes, so the tail a turn is read from would lose a form the person
// answered an hour ago, or the prompt of a long turn; the search reads further
// and decodes only the lines that can hold what it looks for.
var formsTail int64 = 32 << 20

// spokenIn takes the lines that can hold what the person said: a prompt and a
// message queued into the turn.
func spokenIn(raw []byte) bool {
	return bytes.Contains(raw, []byte(`"type":"user"`)) || bytes.Contains(raw, []byte(`"queued_command"`))
}

func mentionsForm(raw []byte) bool {
	return bytes.Contains(raw, []byte(`"AskUserQuestion"`)) || bytes.Contains(raw, []byte(`"answers"`))
}

// askedHead and askedTail are how much of a long question of a form travels
// from each end. A form often sets the scene first and asks last, so a cut
// from the start alone keeps the scene and loses the question; with the
// header, the cut ends and the answer the line stays within question.AskedLine.
const (
	askedHead = 50
	askedTail = 72
)

// askedLine names a question of a form by its header, the topic the agent
// gave it, and both ends of its text.
func askedLine(header, text string) string {
	words := []rune(strings.Join(strings.Fields(text), " "))
	if len(words) > askedHead+askedTail+3 {
		words = slices.Concat(words[:askedHead], []rune(" … "), words[len(words)-askedTail:])
	}
	line := strings.TrimSpace(string(words))
	if topic := question.Line(header, 12); topic != "" && line != "" {
		line = "[" + topic + "] " + line
	}
	return line
}

func lastAgentText(path string) (string, string) {
	for record := range newestFirst(path) {
		if isPrompt(record) {
			return "", ""
		}
		if text := agentText(record); text != "" {
			id, _ := record["uuid"].(string)
			return id, text
		}
	}
	return "", ""
}

func agentText(record map[string]any) string {
	if record["type"] != "assistant" || truthy(record["isMeta"]) {
		return ""
	}
	var text []string
	switch content := contentOf(record).(type) {
	case string:
		text = append(text, content)
	case []any:
		for _, item := range content {
			if b, ok := item.(map[string]any); ok && b["type"] == "text" {
				if s, ok := b["text"].(string); ok {
					text = append(text, s)
				}
			}
		}
	}
	return strings.TrimSpace(strings.Join(text, "\n\n"))
}
