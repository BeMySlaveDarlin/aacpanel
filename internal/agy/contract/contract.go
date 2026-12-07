// Package contract checks the ACP protocol of an installed agy release against
// what the panel reads and sends of it.
//
// What the panel uses is written in uses.txt, a place a line: the methods it
// calls, answers, hears or tells, the fields it reads or sends in them, and the
// values it compares or maps. The reference it checks against is reference.json,
// a sanitized snapshot of initialize and session/new from the release that last
// passed, with no session identifiers, account tiers or host paths.
//
// Check compares a current snapshot against the reference and the contract:
//   - a required field, type or value gone or changed is red;
//   - a removed non-required value (such as a retired Gemini model) is a warning;
//   - a newly advertised value (such as a new Gemini model or mode) is a warning.
package contract

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// ReferencePath is where the checked-in reference snapshot sits in the tree.
const ReferencePath = "internal/agy/contract/reference.json"

//go:embed uses.txt
var usesText string

//go:embed reference.json
var referenceJSON []byte

// Kind is what the panel does with an ACP JSON-RPC method.
type Kind int

const (
	ClientRequest Kind = iota + 1
	ClientNotification
	ServerNotification
	ServerRequest
)

// MessageKey names one ACP method in one direction.
type MessageKey struct {
	Kind   Kind
	Method string
}

// Place is one field path the panel reads or sends under a message.
type Place struct {
	Send   bool
	Path   string
	Steps  []step
	Values []string
}

// Message is one method in uses.txt and all of its declared places.
type Message struct {
	Key    MessageKey
	Places []Place
}

// Contract is the parsed uses.txt describing everything the panel relies on.
type Contract struct {
	Messages map[MessageKey]*Message
	Order    []MessageKey
}

// Panel returns the contract declared by the embedded uses.txt.
func Panel() (*Contract, error) {
	return Parse(usesText)
}

// Methods returns the sorted list of methods of one direction declared by uses.txt.
func (c *Contract) Methods(kind Kind) []string {
	var out []string
	for _, k := range c.Order {
		if k.Kind == kind {
			out = append(out, k.Method)
		}
	}
	slices.Sort(out)
	return out
}

type step struct {
	op   byte // '.', '[', '<'
	name string
}

// Parse reads the uses.txt DSL and rejects malformed lines with line numbers.
func Parse(text string) (*Contract, error) {
	c := &Contract{Messages: map[MessageKey]*Message{}}
	var cur *Message
	lines := strings.Split(text, "\n")
	for n, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		fail := func(format string, args ...any) error {
			return fmt.Errorf("uses.txt:%d: %s", n+1, fmt.Sprintf(format, args...))
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		fields := strings.Fields(line)
		if !indented {
			if len(fields) != 2 {
				return nil, fail("%q is no message", strings.TrimSpace(line))
			}
			var kind Kind
			switch fields[0] {
			case "call":
				kind = ClientRequest
			case "tell":
				kind = ClientNotification
			case "hear":
				kind = ServerNotification
			case "answer":
				kind = ServerRequest
			default:
				return nil, fail("%q is no message", fields[0])
			}
			key := MessageKey{Kind: kind, Method: fields[1]}
			if c.Messages[key] != nil {
				return nil, fail("%s %s is written twice", fields[0], fields[1])
			}
			cur = &Message{Key: key}
			c.Messages[key] = cur
			c.Order = append(c.Order, key)
			continue
		}
		if cur == nil {
			return nil, fail("a place under no message")
		}
		verb := fields[0]
		if verb != "read" && verb != "send" {
			return nil, fail("%q is no place", verb)
		}
		if cur.Key.Kind == ServerNotification && verb == "send" {
			return nil, fail("a server notification is only read")
		}
		if cur.Key.Kind == ClientNotification && verb == "read" {
			return nil, fail("a client notification is only sent")
		}
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), verb))
		pathText, valText, hasColon := strings.Cut(rest, ":")
		pathText = strings.TrimSpace(pathText)
		steps, err := parsePath(pathText)
		if err != nil {
			return nil, fail("%v", err)
		}
		var vals []string
		if hasColon {
			vals = strings.Fields(valText)
			if len(vals) == 0 {
				return nil, fail("colon names no values")
			}
		}
		cur.Places = append(cur.Places, Place{
			Send:   verb == "send",
			Path:   stepText(steps),
			Steps:  steps,
			Values: vals,
		})
	}
	return c, nil
}

func parsePath(s string) ([]step, error) {
	if s == "" {
		return nil, fmt.Errorf("empty path")
	}
	var out []step
	i := 0
	for i < len(s) {
		switch s[i] {
		case '.':
			if i == 0 || i+1 >= len(s) || s[i+1] == '.' || s[i+1] == '[' || s[i+1] == '<' {
				return nil, fmt.Errorf("%q names no field", s)
			}
			i++
		case '[':
			if i+1 >= len(s) || s[i+1] != ']' {
				return nil, fmt.Errorf("%q is no step", s[i:])
			}
			out = append(out, step{op: '['})
			i += 2
			continue
		case '<':
			end := strings.IndexByte(s[i:], '>')
			if end <= 1 {
				return nil, fmt.Errorf("%q is no step", s[i:])
			}
			out = append(out, step{op: '<', name: s[i+1 : i+end]})
			i += end + 1
			continue
		}
		start := i
		for i < len(s) && s[i] != '.' && s[i] != '[' && s[i] != '<' {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("%q names no field", s)
		}
		out = append(out, step{op: '.', name: s[start:i]})
	}
	return out, nil
}

func stepText(steps []step) string {
	var b strings.Builder
	for i, st := range steps {
		switch st.op {
		case '.':
			if i > 0 {
				b.WriteByte('.')
			}
			b.WriteString(st.name)
		case '[':
			b.WriteString("[]")
		case '<':
			b.WriteByte('<')
			b.WriteString(st.name)
			b.WriteByte('>')
		}
	}
	return b.String()
}

// Snapshot is the sanitized initialize + session/new result of one agy release.
type Snapshot struct {
	Version    string         `json:"version"`
	Initialize map[string]any `json:"initialize"`
	SessionNew map[string]any `json:"sessionNew"`
}

// Reference loads the checked-in reference.json snapshot.
func Reference() (*Snapshot, error) {
	return Load(referenceJSON)
}

// Load parses a Snapshot JSON document preserving exact JSON number text.
func Load(data []byte) (*Snapshot, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var s Snapshot
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("agy contract snapshot did not parse: %w", err)
	}
	if s.Initialize == nil || s.SessionNew == nil {
		return nil, fmt.Errorf("agy contract snapshot lacks initialize or sessionNew")
	}
	return &s, nil
}

// Release returns the agy release version recorded in the snapshot.
func (s *Snapshot) Release() string {
	if s == nil {
		return ""
	}
	if v := strings.TrimSpace(s.Version); v != "" {
		return v
	}
	if info, ok := s.Initialize["agentInfo"].(map[string]any); ok {
		if v, ok := info["version"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// isGeminiModel mirrors agy.IsGeminiModel without importing package agy (which
// imports this package for its reference release).
func isGeminiModel(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), "gemini-")
}

// Prune reduces a live snapshot to the deterministic, sanitized shape kept in
// reference.json: no sessionId, no account tier/meta, no non-Gemini models.
func Prune(cur *Snapshot, panel *Contract, version string) ([]byte, error) {
	if cur == nil {
		return nil, fmt.Errorf("no snapshot to prune")
	}
	if version == "" {
		version = cur.Release()
	}
	if version == "" {
		return nil, fmt.Errorf("the snapshot names no agy version")
	}
	out := Snapshot{
		Version:    version,
		Initialize: pruneInitialize(cur.Initialize),
		SessionNew: pruneSessionNew(cur.SessionNew),
	}
	if panel != nil {
		check := Check(&out, &out, panel)
		if check.Red() {
			return nil, fmt.Errorf("pruned snapshot fails its own contract:\n%s", check.Text())
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pruneInitialize(in map[string]any) map[string]any {
	out := map[string]any{}
	if v, ok := in["protocolVersion"]; ok {
		out["protocolVersion"] = v
	}
	if info, ok := in["agentInfo"].(map[string]any); ok {
		ai := map[string]any{}
		if name, ok := info["name"]; ok {
			ai["name"] = name
		}
		if ver, ok := info["version"]; ok {
			ai["version"] = ver
		}
		out["agentInfo"] = ai
	}
	if caps, ok := in["agentCapabilities"].(map[string]any); ok {
		ac := map[string]any{}
		if ls, ok := caps["loadSession"]; ok {
			ac["loadSession"] = ls
		}
		if pc, ok := caps["promptCapabilities"].(map[string]any); ok {
			p := map[string]any{}
			if img, ok := pc["image"]; ok {
				p["image"] = img
			}
			ac["promptCapabilities"] = p
		}
		if sc, ok := caps["sessionCapabilities"].(map[string]any); ok {
			s := map[string]any{}
			for _, key := range []string{"close", "list", "load", "resume"} {
				if v, ok := sc[key]; ok {
					s[key] = v
				}
			}
			ac["sessionCapabilities"] = s
		}
		out["agentCapabilities"] = ac
	}
	return out
}

func pruneSessionNew(in map[string]any) map[string]any {
	out := map[string]any{}
	if models, ok := in["models"].(map[string]any); ok {
		m := map[string]any{}
		if cur, ok := models["currentModelId"]; ok {
			m["currentModelId"] = cur
		}
		if raw, ok := models["availableModels"].([]any); ok {
			avail := make([]any, 0, len(raw))
			for _, item := range raw {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				id, _ := obj["modelId"].(string)
				if !isGeminiModel(id) {
					continue
				}
				entry := map[string]any{"modelId": id}
				if name, ok := obj["name"]; ok {
					entry["name"] = name
				}
				avail = append(avail, entry)
			}
			m["availableModels"] = avail
		}
		out["models"] = m
	}
	if modes, ok := in["modes"].(map[string]any); ok {
		m := map[string]any{}
		if cur, ok := modes["currentModeId"]; ok {
			m["currentModeId"] = cur
		}
		if raw, ok := modes["availableModes"].([]any); ok {
			avail := make([]any, 0, len(raw))
			for _, item := range raw {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				entry := map[string]any{}
				if id, ok := obj["id"]; ok {
					entry["id"] = id
				}
				if name, ok := obj["name"]; ok {
					entry["name"] = name
				}
				avail = append(avail, entry)
			}
			m["availableModes"] = avail
		}
		out["modes"] = m
	}
	if opts, ok := in["configOptions"].([]any); ok {
		kept := make([]any, 0, len(opts))
		for _, item := range opts {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := obj["id"].(string)
			entry := map[string]any{}
			for _, k := range []string{"id", "type", "currentValue"} {
				if v, ok := obj[k]; ok {
					entry[k] = v
				}
			}
			if rawOpts, ok := obj["options"].([]any); ok {
				choices := make([]any, 0, len(rawOpts))
				for _, c := range rawOpts {
					co, ok := c.(map[string]any)
					if !ok {
						continue
					}
					val, _ := co["value"].(string)
					if id == "model" && !isGeminiModel(val) {
						continue
					}
					choice := map[string]any{}
					if v, ok := co["value"]; ok {
						choice["value"] = v
					}
					if n, ok := co["name"]; ok {
						choice["name"] = n
					}
					choices = append(choices, choice)
				}
				entry["options"] = choices
			}
			kept = append(kept, entry)
		}
		out["configOptions"] = kept
	}
	return out
}

// Finding is one discrepancy or check result in a contract report.
type Finding struct {
	Place  string `json:"place"`
	Detail string `json:"detail"`
	Red    bool   `json:"red,omitempty"`
}

// Report is the result of checking one agy release against reference.json and uses.txt.
type Report struct {
	Agy       string    `json:"agy"`
	Reference string    `json:"reference"`
	Gone      []Finding `json:"gone"`
	Changed   []Finding `json:"changed"`
	New       []Finding `json:"new"`
	Live      []Finding `json:"live"`
}

// Red reports whether any finding breaks something the panel depends on.
func (r Report) Red() bool {
	for _, list := range [][]Finding{r.Gone, r.Changed, r.New, r.Live} {
		for _, f := range list {
			if f.Red {
				return true
			}
		}
	}
	return false
}

// Text formats the report for terminal output in the same layout as codex-contract.
func (r Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "agy %s against reference %s\n", r.Agy, r.Reference)
	writeSection := func(name string, list []Finding) {
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s:\n", name)
		for _, f := range list {
			mark := "   "
			if f.Red {
				mark = "!! "
			}
			fmt.Fprintf(&b, "%s%s — %s\n", mark, f.Place, f.Detail)
		}
	}
	writeSection("gone", r.Gone)
	writeSection("changed", r.Changed)
	writeSection("new", r.New)
	writeSection("live", r.Live)
	if len(r.Gone)+len(r.Changed)+len(r.New) == 0 && !r.Red() {
		b.WriteString("\nnothing the panel reads or sends is gone or changed.\n")
	}
	return b.String()
}

// Check compares cur against ref on every read place of initialize and
// session/new declared in panel.
func Check(cur, ref *Snapshot, panel *Contract) Report {
	rep := Report{
		Agy:       cur.Release(),
		Reference: ref.Release(),
		Gone:      []Finding{},
		Changed:   []Finding{},
		New:       []Finding{},
		Live:      []Finding{},
	}
	roots := []struct {
		method string
		cur    map[string]any
		ref    map[string]any
	}{
		{"initialize", cur.Initialize, ref.Initialize},
		{"session/new", cur.SessionNew, ref.SessionNew},
	}
	for _, rt := range roots {
		msg := panel.Messages[MessageKey{Kind: ClientRequest, Method: rt.method}]
		if msg == nil {
			continue
		}
		for _, pl := range msg.Places {
			if pl.Send {
				continue
			}
			placeName := rt.method + " result " + pl.Path
			curFact := inspect(rt.cur, pl.Steps, geminiPath(rt.method, pl.Path))
			refFact := inspect(rt.ref, pl.Steps, geminiPath(rt.method, pl.Path))
			if !curFact.present {
				rep.Gone = append(rep.Gone, Finding{Place: placeName, Detail: "the panel reads it", Red: true})
				continue
			}
			if refFact.present && curFact.kind != refFact.kind {
				rep.Changed = append(rep.Changed, Finding{
					Place:  placeName,
					Detail: fmt.Sprintf("%s, was %s; the panel reads it", curFact.kind, refFact.kind),
					Red:    true,
				})
				continue
			}
			if geminiPath(rt.method, pl.Path) && len(curFact.values) == 0 {
				rep.Gone = append(rep.Gone, Finding{
					Place:  placeName,
					Detail: "no Gemini models listed; the panel filters out non-Gemini models",
					Red:    true,
				})
				continue
			}
			for _, want := range pl.Values {
				if !slices.Contains(curFact.values, want) {
					rep.Gone = append(rep.Gone, Finding{
						Place:  placeName,
						Detail: fmt.Sprintf("%q, which the panel reads", want),
						Red:    true,
					})
				}
			}
			if trackSetChanges(rt.method, pl.Path) {
				for _, oldVal := range refFact.values {
					if slices.Contains(pl.Values, oldVal) {
						continue
					}
					if !slices.Contains(curFact.values, oldVal) {
						rep.Gone = append(rep.Gone, Finding{
							Place:  placeName,
							Detail: fmt.Sprintf("%q", oldVal),
						})
					}
				}
				for _, newVal := range curFact.values {
					if !slices.Contains(refFact.values, newVal) {
						rep.New = append(rep.New, Finding{
							Place:  placeName,
							Detail: fmt.Sprintf("%q", newVal),
						})
					}
				}
			}
		}
	}
	return rep
}

func geminiPath(method, path string) bool {
	if method != "session/new" {
		return false
	}
	return path == "models.availableModels[].modelId"
}

// trackSetChanges reports whether differences between ref and cur enum/set
// values at this path should be reported as informational warnings (new/retired
// models, modes, configOptions, or thought levels).
func trackSetChanges(method, path string) bool {
	if method != "session/new" {
		return false
	}
	switch path {
	case "models.availableModels[].modelId",
		"modes.availableModes[].id",
		"configOptions[].id",
		"configOptions<thought_level>.options[].value",
		"configOptions<mode>.options[].value":
		return true
	}
	return false
}

type fact struct {
	present bool
	kind    string
	values  []string
}

func inspect(root map[string]any, steps []step, onlyGemini bool) fact {
	nodes := []any{root}
	for _, st := range steps {
		var next []any
		for _, n := range nodes {
			switch st.op {
			case '.':
				m, ok := n.(map[string]any)
				if !ok {
					continue
				}
				if v, exists := m[st.name]; exists && v != nil {
					next = append(next, v)
				}
			case '[':
				arr, ok := n.([]any)
				if !ok {
					continue
				}
				next = append(next, arr...)
			case '<':
				arr, ok := n.([]any)
				if !ok {
					continue
				}
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						if id, _ := m["id"].(string); id == st.name {
							next = append(next, m)
						}
					}
				}
			}
		}
		if len(next) == 0 {
			return fact{}
		}
		nodes = next
	}
	f := fact{present: true}
	var kinds []string
	for _, n := range nodes {
		k := jsonKind(n)
		if !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
		if v, ok := scalarString(n); ok {
			if onlyGemini && !isGeminiModel(v) {
				continue
			}
			if !slices.Contains(f.values, v) {
				f.values = append(f.values, v)
			}
		}
	}
	slices.Sort(kinds)
	f.kind = strings.Join(kinds, "|")
	return f
}

func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number, float64, int, int64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return "unknown"
	}
}

func scalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		if x {
			return "true", true
		}
		return "false", true
	case json.Number:
		return x.String(), true
	case float64:
		return fmt.Sprintf("%g", x), true
	default:
		return "", false
	}
}
