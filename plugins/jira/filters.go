package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"aacpanel/plugins/sdk"
)

const (
	boardViewID = "board"

	fieldAssignee = "assignee"
	fieldReporter = "reporter"
	fieldStatus   = "status"
	fieldType     = "type"
	fieldPriority = "priority"
	fieldLabel    = "label"
	fieldProject  = "project"
	fieldDue      = "due"

	dueOverdue  = "overdue"
	dueWeek     = "week"
	dueWeekDays = 7
	jqlDate     = "2006-01-02"

	builtinMine = "mine"

	// peopleProjectsMax caps the project keys of a people search when no
	// projects are configured, so the request line stays short on a site with
	// hundreds of projects.
	peopleProjectsMax = 50
)

// boardBuiltins are the built-in filters of the board; the first is what an
// empty store opens with. Mine is the viewer's open issues, the query the chip
// and poll_events run, so the board on Mine and the chip share one search.
var boardBuiltins = []sdk.SavedFilter{
	{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{{Field: fieldAssignee, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
}

// jqlFields names the JQL field behind each filter field.
var jqlFields = map[string]string{
	fieldAssignee: "assignee",
	fieldReporter: "reporter",
	fieldStatus:   "status",
	fieldType:     "issuetype",
	fieldPriority: "priority",
	fieldLabel:    "labels",
	fieldProject:  "project",
	fieldDue:      "duedate",
}

// boardFilterFields declares the board's filter fields. Values are what JQL
// takes: account ids for people, names for statuses, types, and priorities,
// keys for projects. A field that can be empty takes @none and @any.
func boardFilterFields() []sdk.FilterField {
	both := []string{sdk.FilterOpIs, sdk.FilterOpIsNot}
	people := []string{sdk.FilterMe, sdk.FilterNone, sdk.FilterAny}
	emptiness := []string{sdk.FilterNone, sdk.FilterAny}
	suggest := func(id, title, icon, repeat string, special []string) sdk.FilterField {
		return sdk.FilterField{ID: id, Title: title, Icon: icon, Ops: both, Repeat: repeat, Values: sdk.FilterValuesSuggest, Special: special}
	}
	return []sdk.FilterField{
		suggest(fieldAssignee, "Assignee", "person", sdk.FilterRepeatOr, people),
		suggest(fieldReporter, "Reporter", "person", sdk.FilterRepeatOr, people),
		suggest(fieldStatus, "Status", "list", sdk.FilterRepeatOr, nil),
		suggest(fieldType, "Type", "badge", sdk.FilterRepeatOr, nil),
		suggest(fieldPriority, "Priority", "bolt", sdk.FilterRepeatOr, nil),
		suggest(fieldLabel, "Label", "tag", sdk.FilterRepeatAnd, emptiness),
		suggest(fieldProject, "Project", "cube", sdk.FilterRepeatOr, nil),
		{
			ID: fieldDue, Title: "Due", Icon: "clock", Ops: []string{sdk.FilterOpIs}, Repeat: sdk.FilterRepeatNo, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: dueOverdue, Label: "Overdue"}, {Value: dueWeek, Label: "Next 7 days"}},
			Special: emptiness,
		},
	}
}

func boardFilterView() sdk.FilterView {
	return sdk.FilterView{ID: boardViewID, Fields: boardFilterFields(), Builtins: boardBuiltins}
}

// filterViewFor answers save_filter and delete_filter. The fields do not
// depend on the site, so an action costs no request.
func (p *jiraPlugin) filterViewFor(_ context.Context, viewID string) (sdk.FilterView, error) {
	if viewID != boardViewID {
		return sdk.FilterView{}, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, viewID)
	}
	return boardFilterView(), nil
}

// checkEnumValues refuses a token of an enum field whose value is neither an
// option nor a special value of the field: JQL has no clause for it, and
// dropping the token would show more than the filter asks for. It runs before
// a set is stored, so the board never opens on a filter it cannot query.
func checkEnumValues(fields []sdk.FilterField, tokens []sdk.FilterToken) error {
	for _, t := range tokens {
		id := strings.TrimSpace(t.Field)
		i := slices.IndexFunc(fields, func(f sdk.FilterField) bool { return f.ID == id })
		if i < 0 || fields[i].Values != sdk.FilterValuesEnum {
			continue
		}
		f, v := fields[i], strings.TrimSpace(t.Value)
		if v == "" || slices.Contains(f.Special, v) || slices.ContainsFunc(f.Options, func(o sdk.Option) bool { return o.Value == v }) {
			continue
		}
		return fmt.Errorf("%w: field %q does not take %q", sdk.ErrBadFilter, f.ID, v)
	}
	return nil
}

// saveFilterTool is the shared save_filter with enum values checked first.
func (p *jiraPlugin) saveFilterTool() sdk.Tool {
	tool := p.filters.SaveFilterTool(p.filterViewFor)
	save := tool.Call
	tool.Call = func(ctx context.Context, raw json.RawMessage) (*sdk.CallResult, error) {
		var args struct {
			Tokens []sdk.FilterToken `json:"tokens"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		if err := checkEnumValues(boardFilterFields(), args.Tokens); err != nil {
			return nil, err
		}
		return save(ctx, raw)
	}
	return tool
}

var jqlEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)

// jqlString quotes a value for JQL. Every value of a token and the text go
// through here, so a quote inside stays part of the value instead of closing
// the string and adding clauses of its own.
func jqlString(v string) string {
	return `"` + jqlEscaper.Replace(v) + `"`
}

func jqlList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = jqlString(v)
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// buildIssueJQL turns a board filter into the search: token clauses in field
// order, the text, open issues only, and the configured projects. set keeps
// @me: JQL has currentUser() for it, so no request asks who the viewer is.
func buildIssueJQL(projects []string, set sdk.FilterSet, now time.Time) string {
	var clauses []string
	for _, f := range boardFilterFields() {
		if f.ID == fieldDue {
			clauses = append(clauses, dueClauses(set.Values(fieldDue, sdk.FilterOpIs), now)...)
			continue
		}
		clauses = append(clauses, fieldClauses(f, set)...)
	}
	if set.Text != "" {
		clauses = append(clauses, "text ~ "+jqlString(set.Text))
	}
	clauses = append(clauses, "statusCategory != Done")
	var keys []string
	for _, p := range projects {
		if pk, err := validateProjectKey(p); err == nil {
			keys = append(keys, pk)
		}
	}
	if len(keys) > 0 {
		clauses = append(clauses, "project in "+jqlList(keys))
	}
	return strings.Join(clauses, " AND ") + " ORDER BY updated DESC"
}

// buildAssignedJQL is the viewer's open issues: Mine, the chip, poll_events.
func buildAssignedJQL(projects []string) string {
	return buildIssueJQL(projects, boardBuiltins[0].Set(), time.Time{})
}

func fieldClauses(f sdk.FilterField, set sdk.FilterSet) []string {
	name := jqlFields[f.ID]
	var out []string
	if is := set.Values(f.ID, sdk.FilterOpIs); len(is) > 0 {
		if f.Repeat == sdk.FilterRepeatAnd {
			for _, v := range is {
				out = append(out, isClause(name, []string{v}))
			}
		} else {
			out = append(out, isClause(name, is))
		}
	}
	if not := set.Values(f.ID, sdk.FilterOpIsNot); len(not) > 0 {
		out = append(out, notClauses(name, not, slices.Contains(f.Special, sdk.FilterNone))...)
	}
	return out
}

// isClause holds when the field takes any of values. currentUser() takes only
// = and !=, so @me is a clause of its own rather than an entry of an IN list.
func isClause(name string, values []string) string {
	var parts, plain []string
	for _, v := range values {
		switch v {
		case sdk.FilterMe:
			parts = append(parts, name+" = currentUser()")
		case sdk.FilterNone:
			parts = append(parts, name+" is EMPTY")
		case sdk.FilterAny:
			parts = append(parts, name+" is not EMPTY")
		default:
			plain = append(plain, v)
		}
	}
	switch len(plain) {
	case 0:
	case 1:
		parts = append(parts, name+" = "+jqlString(plain[0]))
	default:
		parts = append(parts, name+" in "+jqlList(plain))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// notClauses hold when the field takes none of values. JQL's != and NOT IN
// skip an empty field, so on a field that can be empty "not X" also keeps the
// issues where it is empty: an unassigned issue is not assigned to X.
func notClauses(name string, values []string, nullable bool) []string {
	var out, negs, plain []string
	for _, v := range values {
		switch v {
		case sdk.FilterMe:
			negs = append(negs, name+" != currentUser()")
		case sdk.FilterNone:
			out = append(out, name+" is not EMPTY")
		case sdk.FilterAny:
			out = append(out, name+" is EMPTY")
		default:
			plain = append(plain, v)
		}
	}
	switch len(plain) {
	case 0:
	case 1:
		negs = append(negs, name+" != "+jqlString(plain[0]))
	default:
		negs = append(negs, name+" not in "+jqlList(plain))
	}
	if len(negs) == 0 {
		return out
	}
	neg := strings.Join(negs, " AND ")
	if nullable {
		if len(negs) > 1 {
			neg = "(" + neg + ")"
		}
		neg = "(" + neg + " OR " + name + " is EMPTY)"
	}
	return append([]string{neg}, out...)
}

// dueClauses compare the due date with days of the plugin's clock in UTC, the
// day the Overdue badge counts from, rather than JQL's startOfDay() in the
// viewer's Jira time zone, so the filter and the badge agree. Next 7 days
// holds overdue issues too.
func dueClauses(values []string, now time.Time) []string {
	utc := now.UTC()
	today := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	var out []string
	for _, v := range values {
		switch v {
		case dueOverdue:
			out = append(out, `duedate < "`+today.Format(jqlDate)+`"`)
		case dueWeek:
			out = append(out, `duedate <= "`+today.AddDate(0, 0, dueWeekDays).Format(jqlDate)+`"`)
		case sdk.FilterNone:
			out = append(out, "duedate is EMPTY")
		case sdk.FilterAny:
			out = append(out, "duedate is not EMPTY")
		}
	}
	return out
}

// peopleLabel names people on chips from the assignees on the board and the
// people filter_values found; the other fields' values are names already.
func (p *jiraPlugin) peopleLabel(issues []jiraIssue) sdk.FilterLabeler {
	p.mu.Lock()
	p.ensureStateLocked()
	names := maps.Clone(p.state.People)
	p.mu.Unlock()
	if names == nil {
		names = make(map[string]string)
	}
	for _, issue := range issues {
		if u := issue.Fields.Assignee; u != nil && u.AccountID != "" {
			names[u.AccountID] = userDisplay(u)
		}
	}
	return func(field, value string) string {
		if field != fieldAssignee && field != fieldReporter {
			return ""
		}
		return names[value]
	}
}

func (p *jiraPlugin) rememberPeople(users []jiraUser) {
	p.mu.Lock()
	p.ensureStateLocked()
	changed := false
	for _, u := range users {
		name := userDisplay(&u)
		if u.AccountID == "" || name == "" || p.state.People[u.AccountID] == name {
			continue
		}
		if p.state.People == nil {
			p.state.People = make(map[string]string)
		}
		p.state.People[u.AccountID] = name
		changed = true
	}
	st := p.state
	p.mu.Unlock()
	if changed {
		savePersistedState(st)
	}
}

// filterValues suggests values for a board filter field. People are searched
// by Jira with the typed query; every other list is read once and kept for
// sdk.FilterValuesTTL, so typing filters it in memory.
func (p *jiraPlugin) filterValues(ctx context.Context, raw json.RawMessage) (*sdk.CallResult, error) {
	args, err := sdk.ParseFilterValuesArgs(raw)
	if err != nil {
		return nil, err
	}
	if args.View != boardViewID {
		return nil, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, args.View)
	}
	field, err := sdk.FindFilterField(boardFilterFields(), args.Field)
	if err != nil {
		return nil, err
	}
	if field.Values == sdk.FilterValuesEnum {
		return sdk.FilterValuesResult(field, field.Options, args.Query), nil
	}
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	var options []sdk.Option
	if field.ID == fieldAssignee || field.ID == fieldReporter {
		options, err = p.peopleValues(ctx, baseURL, email, args.Query)
	} else {
		key := p.currentCredHash(baseURL, email) + ":" + field.ID
		options, err = p.values.Options(ctx, key, func(ctx context.Context) ([]sdk.Option, error) {
			return p.loadFieldValues(ctx, baseURL, email, field.ID)
		})
	}
	if err != nil {
		return nil, err
	}
	return sdk.FilterValuesResult(field, options, args.Query), nil
}

func (p *jiraPlugin) loadFieldValues(ctx context.Context, baseURL, email, fieldID string) ([]sdk.Option, error) {
	switch fieldID {
	case fieldStatus:
		statuses, _, err := p.loadWorkflowStatuses(ctx, baseURL, email, p.configuredProjects(), false)
		if err != nil {
			return nil, err
		}
		return statusValues(statuses), nil
	case fieldType:
		types, err := p.jira.ListIssueTypes(ctx, baseURL, email)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(types))
		for i, t := range types {
			names[i] = t.Name
		}
		return nameValues(names, true), nil
	case fieldPriority:
		prios, err := p.jira.ListPriorities(ctx, baseURL, email)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(prios))
		for i, pr := range prios {
			names[i] = pr.Name
		}
		// Jira lists priorities from the highest down; that order stays.
		return nameValues(names, false), nil
	case fieldLabel:
		labels, err := p.jira.ListLabels(ctx, baseURL, email)
		if err != nil {
			return nil, err
		}
		return nameValues(labels, true), nil
	case fieldProject:
		projects, _, err := p.loadProjects(ctx, baseURL, email, false)
		if err != nil {
			return nil, err
		}
		return projectValues(projects, p.configuredProjects()), nil
	}
	return nil, fmt.Errorf("%w: field %q has no values", sdk.ErrBadFilter, fieldID)
}

// statusValues names the open statuses: the board holds no Done issue, so a
// Done status would only ever filter it empty. Statuses of several workflows
// that share a name are one value, as JQL matches them all by that name.
func statusValues(statuses []jiraStatus) []sdk.Option {
	var out []sdk.Option
	seen := make(map[string]bool)
	for _, st := range statuses {
		name := strings.TrimSpace(st.Name)
		if name == "" || isDoneStatus(&st) || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		out = append(out, sdk.Option{Value: name, Label: name, Group: strings.TrimSpace(st.StatusCategory.Name)})
	}
	return out
}

// nameValues turns names into options without blanks and repeats (every
// team-managed project has a Task of its own, and JQL matches them all by the
// name), sorted when the provider's order means nothing.
func nameValues(names []string, sorted bool) []sdk.Option {
	var out []sdk.Option
	seen := make(map[string]bool)
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		out = append(out, sdk.Option{Value: name, Label: name})
	}
	if sorted {
		slices.SortFunc(out, func(a, b sdk.Option) int {
			return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
		})
	}
	return out
}

// projectValues lists the configured projects, or every visible one when none
// are: a project outside the configured ones has no issue on the board.
func projectValues(projects []jiraProject, configured []string) []sdk.Option {
	var out []sdk.Option
	for _, proj := range projects {
		if len(configured) > 0 && !slices.ContainsFunc(configured, func(k string) bool { return strings.EqualFold(k, proj.Key) }) {
			continue
		}
		label := proj.Key
		if name := strings.TrimSpace(proj.Name); name != "" && !strings.EqualFold(name, proj.Key) {
			label = proj.Key + " · " + name
		}
		out = append(out, sdk.Option{Value: proj.Key, Label: label})
	}
	slices.SortFunc(out, func(a, b sdk.Option) int {
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	return out
}

// peopleValues asks Jira for assignable people of the configured projects, or
// of the first visible ones when none are configured; each query is kept for
// sdk.FilterValuesTTL.
func (p *jiraPlugin) peopleValues(ctx context.Context, baseURL, email, query string) ([]sdk.Option, error) {
	keys := p.configuredProjects()
	if len(keys) == 0 {
		projects, _, err := p.loadProjects(ctx, baseURL, email, false)
		if err != nil {
			return nil, err
		}
		for _, proj := range projects[:min(len(projects), peopleProjectsMax)] {
			keys = append(keys, proj.Key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	key := p.currentCredHash(baseURL, email) + ":people:" + statusScopeKey(keys) + ":" + strings.ToLower(query)
	return p.values.Options(ctx, key, func(ctx context.Context) ([]sdk.Option, error) {
		users, err := p.jira.SearchAssignableUsers(ctx, baseURL, email, keys, query)
		if err != nil {
			return nil, err
		}
		p.rememberPeople(users)
		out := make([]sdk.Option, 0, len(users))
		for _, u := range users {
			if u.AccountID == "" {
				continue
			}
			out = append(out, sdk.Option{Value: u.AccountID, Label: userDisplay(&u), Hint: strings.TrimSpace(u.Email)})
		}
		return out, nil
	})
}
