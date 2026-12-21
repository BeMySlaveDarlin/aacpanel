package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"aacpanel/plugins/sdk"
)

type transitionFieldKind int

const (
	fieldUnsupported transitionFieldKind = iota
	fieldComment
	fieldChoice
	fieldString
	fieldMultiline
	fieldNumber
	fieldInteger
)

func classifyTransitionField(key string, f jiraTransitionField) transitionFieldKind {
	if key == "comment" || strings.EqualFold(f.Schema.System, "comment") {
		return fieldComment
	}
	typ := strings.ToLower(strings.TrimSpace(f.Schema.Type))
	custom := strings.ToLower(strings.TrimSpace(f.Schema.Custom))
	if typ == "array" || typ == "user" || typ == "date" || typ == "datetime" || typ == "timetracking" ||
		typ == "issuelink" || strings.Contains(custom, "cascadingselect") || strings.Contains(custom, "multiselect") {
		return fieldUnsupported
	}
	if len(f.AllowedValues) > 0 {
		if typ == "option-with-child" {
			return fieldUnsupported
		}
		return fieldChoice
	}
	switch typ {
	case "string":
		if strings.Contains(custom, "textarea") || key == "description" || key == "environment" ||
			f.Schema.System == "description" || f.Schema.System == "environment" {
			return fieldMultiline
		}
		return fieldString
	case "number":
		return fieldNumber
	case "integer":
		return fieldInteger
	default:
		return fieldUnsupported
	}
}

func allowedValueOption(av jiraAllowedValue) (constVal, title string) {
	label := strings.TrimSpace(av.Name)
	if label == "" {
		label = strings.TrimSpace(av.Value)
	}
	id := strings.TrimSpace(av.ID)
	if id != "" {
		if label == "" {
			label = id
		}
		return id, label
	}
	if label != "" {
		return label, label
	}
	return "", ""
}

func orderedTransitionFieldKeys(fields map[string]jiraTransitionField) []string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		rank := func(k string) int {
			if k == "resolution" {
				return 0
			}
			if k == "comment" || strings.EqualFold(fields[k].Schema.System, "comment") {
				return 2
			}
			return 1
		}
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return keys
}

func fieldTitle(key string, f jiraTransitionField) string {
	if t := strings.TrimSpace(f.Name); t != "" {
		return t
	}
	return key
}

func buildTransitionFieldSchema(key string, f jiraTransitionField, kind transitionFieldKind) map[string]any {
	title := fieldTitle(key, f)
	switch kind {
	case fieldChoice:
		opts := make([]map[string]any, 0, len(f.AllowedValues))
		for _, av := range f.AllowedValues {
			c, label := allowedValueOption(av)
			if c == "" {
				continue
			}
			opts = append(opts, map[string]any{"const": c, "title": label})
		}
		return map[string]any{
			"type":  "string",
			"title": title,
			"oneOf": opts,
		}
	case fieldComment, fieldMultiline:
		return map[string]any{
			"type":   "string",
			"title":  title,
			"format": "multiline",
		}
	case fieldNumber:
		return map[string]any{
			"type":  "number",
			"title": title,
		}
	case fieldInteger:
		return map[string]any{
			"type":  "integer",
			"title": title,
		}
	default:
		return map[string]any{
			"type":  "string",
			"title": title,
		}
	}
}

func isProvidedValueEmpty(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

func findTargetTransition(transitions []jiraTransition, transitionID, statusID string) (jiraTransition, error) {
	if transitionID != "" {
		for _, tr := range transitions {
			if tr.ID == transitionID {
				return tr, nil
			}
		}
		return jiraTransition{}, fmt.Errorf("transition %q is not available for this issue", transitionID)
	}
	for _, tr := range transitions {
		if tr.To.ID == statusID {
			return tr, nil
		}
	}
	for _, tr := range transitions {
		if strings.EqualFold(strings.TrimSpace(tr.To.Name), statusID) {
			return tr, nil
		}
	}
	var names []string
	for _, tr := range transitions {
		name := strings.TrimSpace(tr.To.Name)
		if name == "" {
			name = tr.Name
		}
		if name != "" {
			names = append(names, fmt.Sprintf("%s (%s)", name, tr.To.ID))
		}
	}
	if len(names) == 0 {
		return jiraTransition{}, fmt.Errorf("no transitions available to status %q", statusID)
	}
	return jiraTransition{}, fmt.Errorf("cannot transition to status %q (available: %s)", statusID, strings.Join(names, ", "))
}

func formatTransitionFieldValue(key string, f jiraTransitionField, kind transitionFieldKind, raw any) (any, bool, error) {
	switch kind {
	case fieldComment:
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, false, fmt.Errorf("field %q must be a non-empty string", fieldTitle(key, f))
		}
		return textToADF(s), true, nil
	case fieldChoice:
		s, ok := raw.(string)
		if !ok {
			if m, isMap := raw.(map[string]any); isMap {
				if id, ok := m["id"].(string); ok {
					s = id
				}
			}
		}
		needle := strings.TrimSpace(s)
		for _, av := range f.AllowedValues {
			id := strings.TrimSpace(av.ID)
			name := strings.TrimSpace(av.Name)
			val := strings.TrimSpace(av.Value)
			if needle != "" && (needle == id || strings.EqualFold(needle, name) || strings.EqualFold(needle, val)) {
				if id != "" {
					return map[string]any{"id": id}, false, nil
				}
				if name != "" {
					return name, false, nil
				}
				return val, false, nil
			}
		}
		return nil, false, fmt.Errorf("invalid value %q for field %q", needle, fieldTitle(key, f))
	case fieldMultiline:
		s, ok := raw.(string)
		if !ok {
			return nil, false, fmt.Errorf("field %q must be a string", fieldTitle(key, f))
		}
		if key == "description" || key == "environment" || f.Schema.System == "description" || f.Schema.System == "environment" {
			return textToADF(s), false, nil
		}
		return s, false, nil
	case fieldString:
		s, ok := raw.(string)
		if !ok {
			return nil, false, fmt.Errorf("field %q must be a string", fieldTitle(key, f))
		}
		return s, false, nil
	case fieldNumber, fieldInteger:
		var num float64
		switch v := raw.(type) {
		case float64:
			num = v
		case json.Number:
			n, err := v.Float64()
			if err != nil {
				return nil, false, fmt.Errorf("field %q must be a number", fieldTitle(key, f))
			}
			num = n
		case string:
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, false, fmt.Errorf("field %q must be a number", fieldTitle(key, f))
			}
			num = n
		default:
			return nil, false, fmt.Errorf("field %q must be a number", fieldTitle(key, f))
		}
		if math.IsNaN(num) || math.IsInf(num, 0) {
			return nil, false, fmt.Errorf("field %q must be a finite number", fieldTitle(key, f))
		}
		if kind == fieldInteger {
			return int64(math.Trunc(num)), false, nil
		}
		return num, false, nil
	default:
		return nil, false, fmt.Errorf("unsupported field %q", fieldTitle(key, f))
	}
}

func (p *jiraPlugin) actionMoveIssue(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		IssueKey     string         `json:"issueKey"`
		StatusID     string         `json:"statusId"`
		TransitionID string         `json:"transitionId"`
		Fields       map[string]any `json:"fields"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	issueKey, err := validateIssueKey(args.IssueKey)
	if err != nil {
		return nil, err
	}
	transitionID := strings.TrimSpace(args.TransitionID)
	statusID := strings.TrimSpace(args.StatusID)
	if transitionID == "" && statusID == "" {
		return nil, errors.New("either transitionId or statusId is required")
	}
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}

	transitions, err := p.jira.GetTransitions(ctx, baseURL, email, issueKey, true)
	if err != nil {
		return nil, err
	}
	tr, err := findTargetTransition(transitions, transitionID, statusID)
	if err != nil {
		return nil, err
	}

	issueURL := buildIssueURL(baseURL, issueKey)
	missingProps := make(map[string]any)
	var missingRequired []string

	for _, key := range orderedTransitionFieldKeys(tr.Fields) {
		f := tr.Fields[key]
		if !f.Required || f.HasDefaultValue {
			continue
		}
		kind := classifyTransitionField(key, f)
		if kind == fieldUnsupported {
			typeDesc := strings.TrimSpace(f.Schema.Type)
			if typeDesc == "" {
				typeDesc = "unknown"
			}
			return nil, fmt.Errorf("transition %q requires unsupported field %q (type %s); transition this issue in Jira: %s", tr.Name, fieldTitle(key, f), typeDesc, issueURL)
		}
		if args.Fields == nil || isProvidedValueEmpty(args.Fields[key]) {
			missingProps[key] = buildTransitionFieldSchema(key, f, kind)
			missingRequired = append(missingRequired, key)
		}
	}

	if len(missingRequired) > 0 {
		schema := map[string]any{
			"type":       "object",
			"required":   missingRequired,
			"properties": missingProps,
		}
		trTitle := strings.TrimSpace(tr.Name)
		if trTitle == "" {
			trTitle = tr.To.Name
		}
		if trTitle == "" {
			trTitle = "Transition " + issueKey
		}
		summary := fmt.Sprintf("Transition %q requires %s", trTitle, strings.Join(missingRequired, ", "))
		return sdk.NeedsResult(summary, trTitle, "Fill the required transition fields to continue.", schema), nil
	}

	reqFields := make(map[string]any)
	reqUpdate := make(map[string]any)
	for key, rawVal := range args.Fields {
		if isProvidedValueEmpty(rawVal) {
			continue
		}
		f, known := tr.Fields[key]
		if !known {
			return nil, fmt.Errorf("field %q is not accepted by transition %q", key, tr.Name)
		}
		kind := classifyTransitionField(key, f)
		if kind == fieldUnsupported {
			typeDesc := strings.TrimSpace(f.Schema.Type)
			if typeDesc == "" {
				typeDesc = "unknown"
			}
			return nil, fmt.Errorf("field %q (type %s) is not supported for transition %q; open in Jira: %s", fieldTitle(key, f), typeDesc, tr.Name, issueURL)
		}
		formatted, isComment, err := formatTransitionFieldValue(key, f, kind, rawVal)
		if err != nil {
			return nil, err
		}
		if isComment {
			reqUpdate["comment"] = []map[string]any{{"add": map[string]any{"body": formatted}}}
		} else {
			reqFields[key] = formatted
		}
	}

	payload := map[string]any{
		"transition": map[string]any{"id": tr.ID},
	}
	if len(reqFields) > 0 {
		payload["fields"] = reqFields
	}
	if len(reqUpdate) > 0 {
		payload["update"] = reqUpdate
	}
	if err := p.jira.DoTransition(ctx, baseURL, email, issueKey, payload); err != nil {
		return nil, err
	}
	p.recordSelfMove(issueKey, tr.To.ID)
	p.invalidateIssueCache()

	target := strings.TrimSpace(tr.To.Name)
	if target == "" {
		target = tr.Name
	}
	return sdk.TextResult(fmt.Sprintf("moved %s to %s", issueKey, target)), nil
}

func (p *jiraPlugin) actionCommentIssue(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		IssueKey string `json:"issueKey"`
		Body     string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	issueKey, err := validateIssueKey(args.IssueKey)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, errors.New("body is required")
	}
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	if err := p.jira.AddComment(ctx, baseURL, email, issueKey, body); err != nil {
		return nil, err
	}
	p.invalidateIssueCache()
	return sdk.TextResult(fmt.Sprintf("posted comment on %s", issueKey)), nil
}
