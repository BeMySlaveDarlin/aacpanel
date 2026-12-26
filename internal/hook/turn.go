package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/hostcfg"
	"aacpanel/internal/question"
)

const turnWait = 15 * time.Second

var turnTimeout = turnWait

var turnUUIDRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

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
		return codexTurn(p)
	}
	if fromAgy() {
		return agyTurn(p)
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
	return postTurnCheck(id, name, message, text, askedBefore(path), humanSaid(path), "AskUserQuestion", true)
}

func postTurnCheck(id, name, message, text string, asked []string, human, questionTool string, allowAction bool) Reply {
	body, err := json.Marshal(struct {
		Conversation string   `json:"conversation"`
		Session      string   `json:"session"`
		Message      string   `json:"message"`
		Text         string   `json:"text"`
		Asked        []string `json:"asked,omitempty"`
		Human        string   `json:"human,omitempty"`
	}{id, name, message, text, asked, human})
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
		return Reply{Block: "This turn asks the person a question in prose: “" + what + "”. A prose question does not reach the person. Ask it through " + questionTool + ". If it is not a question for the person, end the turn."}
	}
	if !allowAction {
		return Reply{}
	}
	action := question.Line(verdict.Action, 140)
	if action == "" {
		return Reply{}
	}
	return Reply{Block: "This turn asks the person to do something by hand: “" + action + "”. Hand it over as an act so the panel shows it as their move — request with steps (a command goes into its step), or secret_ask for a credential. If it already is an act or is not for the person, end the turn."}
}

func codexTurn(p map[string]any) Reply {
	id, _ := p["session_id"].(string)
	if len(id) < 8 || !turnUUIDRE.MatchString(id) {
		return Reply{}
	}
	name := "codex-" + id[len(id)-8:]
	path, _ := p["transcript_path"].(string)
	text, _ := p["last_assistant_message"].(string)
	text = strings.TrimSpace(text)
	if text == "" {
		text = codexLastAgentText(path, id)
	}
	if text == "" || !question.Candidate(text) {
		return Reply{}
	}
	return postTurnCheck(id, name, syntheticUUID(id, text), text, codexAskedBefore(path, id), codexHumanSaid(path, id), "the client's question tool", false)
}

func codexContentText(parts any, kind string) string {
	items, _ := parts.([]any)
	var out []string
	for _, raw := range items {
		part := object(raw)
		if part["type"] == kind {
			if s, ok := part["text"].(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func codexItem(record map[string]any, thread string) (map[string]any, bool) {
	if record["type"] != "event_msg" {
		return nil, false
	}
	payload := object(record["payload"])
	if payload["type"] != "item_completed" {
		return nil, false
	}
	if tid, _ := payload["thread_id"].(string); tid != "" && thread != "" && tid != thread {
		return nil, false
	}
	item, ok := payload["item"].(map[string]any)
	return item, ok
}

func codexLastAgentText(path, thread string) string {
	for record := range newestFirst(path) {
		if item, ok := codexItem(record, thread); ok {
			switch item["type"] {
			case "UserMessage":
				return ""
			case "AgentMessage":
				if item["delivery"] == "async" {
					continue
				}
				if text := codexContentText(item["content"], "Text"); text != "" {
					return text
				}
			}
			continue
		}
		if record["type"] == "event_msg" && object(record["payload"])["type"] == "task_started" {
			return ""
		}
		if record["type"] == "response_item" {
			payload := object(record["payload"])
			if payload["type"] == "message" && payload["role"] == "assistant" {
				if text := codexContentText(payload["content"], "output_text"); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func codexHumanSaid(path, thread string) string {
	var said []string
	for record := range newestWithin(path, formsTail, func(raw []byte) bool {
		return bytes.Contains(raw, []byte(`"UserMessage"`))
	}) {
		item, ok := codexItem(record, thread)
		if !ok || item["type"] != "UserMessage" {
			continue
		}
		if text := codexContentText(item["content"], "text"); text != "" {
			said = append(said, text)
			break
		}
	}
	slices.Reverse(said)
	return question.Tail(strings.Join(said, "\n\n"), question.HumanMax)
}

const codexDismissed = "The person put the question away and will answer in the conversation."

func codexAskedBefore(path, thread string) []string {
	var asked []string
	for record := range newestWithin(path, formsTail, func(raw []byte) bool {
		return bytes.Contains(raw, []byte(`"verified_answer"`)) || bytes.Contains(raw, []byte(`"async"`))
	}) {
		if record["type"] == "retained_context" {
			payload := object(record["payload"])
			if payload["type"] != "verified_answer" {
				continue
			}
			qs, _ := payload["questions"].([]any)
			for _, raw := range qs {
				q := object(raw)
				text, _ := q["question"].(string)
				line := askedLine("", text)
				if line == "" {
					continue
				}
				ansRaw, _ := q["answer"].(string)
				var answers []string
				for _, l := range strings.Split(ansRaw, "\n") {
					l = strings.TrimSpace(l)
					if l == "" || l == "user_note: "+codexDismissed || l == codexDismissed {
						continue
					}
					answers = append(answers, strings.TrimPrefix(l, "user_note: "))
				}
				if answer := question.Line(strings.Join(answers, "; "), 48); answer != "" {
					line += " — answer: " + answer
				}
				if asked = append(asked, line); len(asked) == question.AskedMax {
					return asked
				}
			}
			continue
		}
		if item, ok := codexItem(record, thread); ok && item["type"] == "AgentMessage" && item["delivery"] == "async" {
			qs, _ := item["questions"].([]any)
			for _, raw := range qs {
				q := object(raw)
				title, _ := q["title"].(string)
				if line := askedLine("", title); line != "" {
					if asked = append(asked, line); len(asked) == question.AskedMax {
						return asked
					}
				}
			}
		}
	}
	return asked
}

var (
	agyUserReq = regexp.MustCompile(`(?s)<USER_REQUEST>\r?\n?(.*?)\r?\n?</USER_REQUEST>`)
	agyMetaTag = regexp.MustCompile(`(?s)<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>`)
	agyAskSlot = regexp.MustCompile(`(?m)^A(\d+):\s*`)
)

func unwrapAgyUser(content string) string {
	if content == "" {
		return ""
	}
	if m := agyUserReq.FindStringSubmatch(content); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return strings.TrimSpace(agyMetaTag.ReplaceAllString(content, ""))
}

func agyTurn(p map[string]any) Reply {
	if errText, _ := p["agy_error"].(string); errText != "" {
		return Reply{}
	}
	id, _ := p["session_id"].(string)
	if id == "" || notSession.MatchString(id) || !turnUUIDRE.MatchString(id) {
		return Reply{}
	}
	_, _, name, transcript, _ := agyHookSession(p, id)
	if name == "" && len(id) >= 8 {
		name = "agy-" + id[len(id)-8:]
	}
	if name == "" {
		return Reply{}
	}
	text, _ := p["last_assistant_message"].(string)
	text = strings.TrimSpace(text)
	message := ""
	if text != "" {
		message = syntheticUUID(id, text)
	} else {
		message, text = agyLastAgentText(id, transcript)
	}
	if text == "" || message == "" || !question.Candidate(text) {
		return Reply{}
	}
	return postTurnCheck(id, name, message, text, agyAskedBefore(transcript), agyHumanSaid(transcript, p), "ask_question", false)
}

func agyLastAgentText(conversation, path string) (string, string) {
	for record := range checklistRecords(path) {
		switch record["type"] {
		case "USER_INPUT", "CHECKPOINT":
			return "", ""
		case "PLANNER_RESPONSE":
			if text, _ := record["content"].(string); strings.TrimSpace(text) != "" {
				tipKey := pyStr(record["step_index"]) + ":" + pyStr(record["created_at"])
				return agyMessageUUID(conversation, tipKey), strings.TrimSpace(text)
			}
		}
	}
	return "", ""
}

func agyHumanSaid(path string, p map[string]any) string {
	for record := range newestWithin(path, formsTail, func(raw []byte) bool {
		return bytes.Contains(raw, []byte(`"USER_INPUT"`))
	}) {
		if record["type"] != "USER_INPUT" {
			continue
		}
		if content, _ := record["content"].(string); content != "" {
			if text := unwrapAgyUser(content); text != "" {
				return question.Tail(text, question.HumanMax)
			}
		}
		break
	}
	prompt, _ := p["prompt"].(string)
	return question.Tail(unwrapAgyUser(prompt), question.HumanMax)
}

func agyAskedAnswers(content string) map[int]string {
	out := map[int]string{}
	matches := agyAskSlot.FindAllStringSubmatchIndex(content, -1)
	for i, m := range matches {
		idx := 0
		fmt.Sscanf(content[m[2]:m[3]], "%d", &idx)
		end := len(content)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		val := strings.TrimSpace(content[m[1]:end])
		if val == "" || val == codexDismissed || val == "User Skipped" {
			continue
		}
		out[idx] = val
	}
	return out
}

func agyAskedBefore(path string) []string {
	var asked []string
	var pending map[int]string
	for record := range newestWithin(path, formsTail, func(raw []byte) bool {
		return bytes.Contains(raw, []byte(`"ask_question"`)) || bytes.Contains(raw, []byte(`"GENERIC"`))
	}) {
		switch record["type"] {
		case "GENERIC":
			content, _ := record["content"].(string)
			if agyAskSlot.MatchString(content) {
				pending = agyAskedAnswers(content)
			}
		case "PLANNER_RESPONSE":
			calls, _ := record["tool_calls"].([]any)
			for _, raw := range calls {
				call := object(raw)
				if call["name"] != "ask_question" {
					continue
				}
				args := object(call["args"])
				qs, _ := args["questions"].([]any)
				for idx, rawQ := range qs {
					q := object(rawQ)
					text, _ := q["question"].(string)
					header, _ := q["header"].(string)
					line := askedLine(header, text)
					if line == "" {
						continue
					}
					if ans := question.Line(pending[idx+1], 48); ans != "" {
						line += " — answer: " + ans
					}
					if asked = append(asked, line); len(asked) == question.AskedMax {
						return asked
					}
				}
				pending = nil
			}
		}
	}
	return asked
}

// syntheticUUID derives a deterministic version-8 UUID from a conversation id
// and key so repeated Stop hooks deduplicate on the service.
func syntheticUUID(id, key string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + key))
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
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
	return syntheticUUID(id, text), text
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
