package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

const (
	mrsViewID       = "mrs"
	pipelinesViewID = "pipelines"

	fieldInvolves     = "involves"
	fieldAuthor       = "author"
	fieldReviewer     = "reviewer"
	fieldAssignee     = "assignee"
	fieldApprovedBy   = "approved_by"
	fieldLabel        = "label"
	fieldMilestone    = "milestone"
	fieldProject      = "project"
	fieldSourceBranch = "source_branch"
	fieldTargetBranch = "target_branch"
	fieldDraft        = "draft"
	fieldBranch       = "branch"
	fieldStatus       = "status"
	fieldUser         = "user"
	fieldSource       = "source"

	builtinMine     = "mine"
	builtinAuthored = "authored"
	builtinReview   = "review"

	groupMine     = "Mine"
	groupApproved = "Approved by you"
	groupReview   = "Review requested"
	groupOther    = "Other"
)

var (
	opsBoth = []string{sdk.FilterOpIs, sdk.FilterOpIsNot}
	opsIs   = []string{sdk.FilterOpIs}
	people  = []string{sdk.FilterMe, sdk.FilterNone, sdk.FilterAny}

	involvesMe = sdk.FilterToken{Field: fieldInvolves, Op: sdk.FilterOpIs, Value: sdk.FilterMe}

	// mineMRSet is the filter of the chip and the Mine built-in: merge
	// requests the viewer wrote or is asked to review.
	mineMRSet = sdk.FilterSet{Tokens: []sdk.FilterToken{involvesMe}}
)

func suggestField(id, title, icon string, ops []string, repeat string, special []string) sdk.FilterField {
	return sdk.FilterField{ID: id, Title: title, Icon: icon, Ops: ops, Repeat: repeat, Values: sdk.FilterValuesSuggest, Special: special}
}

var mrFilterView = sdk.FilterView{
	ID: mrsViewID,
	Fields: []sdk.FilterField{
		suggestField(fieldInvolves, "Involves", "person", opsIs, sdk.FilterRepeatOr, []string{sdk.FilterMe}),
		suggestField(fieldAuthor, "Author", "person", opsBoth, sdk.FilterRepeatOr, []string{sdk.FilterMe}),
		suggestField(fieldReviewer, "Reviewer", "eye", opsBoth, sdk.FilterRepeatOr, people),
		suggestField(fieldAssignee, "Assignee", "person", opsBoth, sdk.FilterRepeatOr, people),
		suggestField(fieldApprovedBy, "Approved by", "check", opsBoth, sdk.FilterRepeatAnd, people),
		suggestField(fieldLabel, "Label", "tag", opsBoth, sdk.FilterRepeatAnd, []string{sdk.FilterNone, sdk.FilterAny}),
		suggestField(fieldMilestone, "Milestone", "pin", opsBoth, sdk.FilterRepeatOr, []string{sdk.FilterNone, sdk.FilterAny}),
		suggestField(fieldProject, "Project", "gitlab", opsBoth, sdk.FilterRepeatOr, nil),
		suggestField(fieldSourceBranch, "Source branch", "branch", opsBoth, sdk.FilterRepeatOr, nil),
		suggestField(fieldTargetBranch, "Target branch", "branch", opsBoth, sdk.FilterRepeatOr, nil),
		{ID: fieldDraft, Title: "Draft", Icon: "pencil", Ops: opsIs, Repeat: sdk.FilterRepeatNo, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}},
	},
	Builtins: []sdk.SavedFilter{
		{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{involvesMe}},
		{ID: builtinAuthored, Name: "Authored", Tokens: []sdk.FilterToken{{Field: fieldAuthor, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
		{ID: builtinReview, Name: "Review requested", Tokens: []sdk.FilterToken{{Field: fieldReviewer, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
	},
}

var pipelineFilterView = sdk.FilterView{
	ID: pipelinesViewID,
	Fields: []sdk.FilterField{
		suggestField(fieldInvolves, "Involves", "person", opsIs, sdk.FilterRepeatOr, []string{sdk.FilterMe}),
		suggestField(fieldBranch, "Branch", "branch", opsBoth, sdk.FilterRepeatOr, nil),
		{ID: fieldStatus, Title: "Status", Icon: "check", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{
				{Value: "success", Label: "Success"}, {Value: "failed", Label: "Failed"}, {Value: "running", Label: "Running"},
				{Value: "pending", Label: "Pending"}, {Value: "canceled", Label: "Canceled"}, {Value: "skipped", Label: "Skipped"},
				{Value: "manual", Label: "Manual"}, {Value: "created", Label: "Created"}, {Value: "scheduled", Label: "Scheduled"},
				{Value: "waiting_for_resource", Label: "Waiting for resource"}, {Value: "preparing", Label: "Preparing"},
			}},
		// The pipelines list does not say who ran a pipeline, so User is a
		// request parameter only: "=" with one list per person.
		suggestField(fieldUser, "User", "person", opsIs, sdk.FilterRepeatOr, []string{sdk.FilterMe}),
		{ID: fieldSource, Title: "Source", Icon: "bolt", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{
				{Value: "push", Label: "push"}, {Value: "merge_request_event", Label: "merge_request_event"},
				{Value: "web", Label: "web"}, {Value: "schedule", Label: "schedule"}, {Value: "api", Label: "api"},
				{Value: "trigger", Label: "trigger"}, {Value: "pipeline", Label: "pipeline"},
				{Value: "parent_pipeline", Label: "parent_pipeline"}, {Value: "external", Label: "external"},
				{Value: "external_pull_request_event", Label: "external_pull_request_event"},
				{Value: "chat", Label: "chat"}, {Value: "webide", Label: "webide"},
			}},
	},
	Builtins: []sdk.SavedFilter{
		{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{involvesMe}},
	},
}

// filterViewFor answers save_filter, delete_filter, and filter_values: both
// list views declare fixed fields.
func (p *gitlabPlugin) filterViewFor(_ context.Context, viewID string) (sdk.FilterView, error) {
	switch viewID {
	case mrsViewID:
		return mrFilterView, nil
	case pipelinesViewID:
		return pipelineFilterView, nil
	}
	return sdk.FilterView{}, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, viewID)
}

// filterKey names a normalized filter in cache keys.
func filterKey(set sdk.FilterSet) string {
	raw, _ := json.Marshal(set)
	return string(raw)
}

func isSpecial(v string) bool {
	return v == sdk.FilterMe || v == sdk.FilterNone || v == sdk.FilterAny
}

func usesMe(set sdk.FilterSet) bool {
	return slices.ContainsFunc(set.Tokens, func(t sdk.FilterToken) bool { return t.Value == sdk.FilterMe })
}

// soleValue returns the value of field's only "=" token, for arguments that
// take one value.
func soleValue(set sdk.FilterSet, field string) (string, bool) {
	vals := set.Values(field, sdk.FilterOpIs)
	if len(vals) != 1 {
		return "", false
	}
	return vals[0], true
}

func onlyField(set sdk.FilterSet, field string) sdk.FilterSet {
	return sdk.FilterSet{Tokens: slices.DeleteFunc(slices.Clone(set.Tokens), func(t sdk.FilterToken) bool { return t.Field != field })}
}

// mrArgs turns tokens into mergeRequests arguments where GitLab filters the
// same way; set has @me resolved. A single-value argument (author, reviewer,
// assignee, milestone) takes one "=" value, @none and @any going as the
// wildcard where GitLab has one, and one "!=" value under not; a list
// argument (approvers, labels, branches) takes every value. Labels go as
// labelName, the argument current GitLab documents. The rest is checked on
// the merge requests.
func mrArgs(set sdk.FilterSet) []mrArg {
	var args []mrArg
	not := map[string]any{}
	add := func(name, varType string, value any) {
		args = append(args, mrArg{name: name, varType: varType, value: value})
	}
	plain := func(vals []string) []string { return slices.DeleteFunc(slices.Clone(vals), isSpecial) }

	for _, s := range []struct{ field, arg, wildcard, wildcardType, notArg string }{
		{fieldAuthor, "authorUsername", "", "", "authorUsername"},
		{fieldReviewer, "reviewerUsername", "reviewerWildcardId", "ReviewerWildcardId", "reviewerUsername"},
		{fieldAssignee, "assigneeUsername", "assigneeWildcardId", "AssigneeWildcardId", ""},
		{fieldMilestone, "milestoneTitle", "milestoneWildcardId", "MilestoneWildcardId", "milestoneTitle"},
	} {
		if v, ok := soleValue(set, s.field); ok {
			switch {
			case v == sdk.FilterNone && s.wildcard != "":
				add(s.wildcard, s.wildcardType, "NONE")
			case v == sdk.FilterAny && s.wildcard != "":
				add(s.wildcard, s.wildcardType, "ANY")
			case !isSpecial(v):
				add(s.arg, "String", v)
			}
		}
		if vals := plain(set.Values(s.field, sdk.FilterOpIsNot)); s.notArg != "" && len(vals) == 1 {
			not[s.notArg] = vals[0]
		}
	}
	if vals := plain(set.Values(fieldAssignee, sdk.FilterOpIsNot)); len(vals) > 0 {
		not["assigneeUsernames"] = vals
	}
	for _, l := range []struct{ field, arg, varType string }{
		{fieldApprovedBy, "approvedBy", "[String!]"},
		{fieldLabel, "labelName", "[String]"},
		{fieldSourceBranch, "sourceBranches", "[String!]"},
		{fieldTargetBranch, "targetBranches", "[String!]"},
	} {
		if is := set.Values(l.field, sdk.FilterOpIs); len(is) > 0 && !slices.ContainsFunc(is, isSpecial) {
			add(l.arg, l.varType, is)
		}
		if vals := plain(set.Values(l.field, sdk.FilterOpIsNot)); len(vals) > 0 {
			not[l.arg] = vals
		}
	}
	if v, ok := soleValue(set, fieldDraft); ok {
		add("draft", "Boolean", v == "yes")
	}
	if text := strings.Join(strings.Fields(set.Text), " "); text != "" {
		add("search", "String", text)
		add("in", "[IssuableSearchableField!]", []string{"TITLE"})
	}
	if len(not) > 0 {
		add("not", "MergeRequestsResolverNegatedParams", not)
	}
	return args
}

// listHolds tells whether a list field holds v, with @none and @any meaning
// an empty and a filled list.
func listHolds(list []string, v string) bool {
	switch v {
	case sdk.FilterNone:
		return len(list) == 0
	case sdk.FilterAny:
		return len(list) > 0
	}
	return slices.ContainsFunc(list, func(item string) bool { return strings.EqualFold(item, v) })
}

// titleHasWords is the text check on rows: every word somewhere in the title.
func titleHasWords(title, text string) bool {
	title = strings.ToLower(title)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if !strings.Contains(title, w) {
			return false
		}
	}
	return true
}

func usernames(users []glUser) []string {
	out := make([]string, 0, len(users))
	for _, u := range users {
		out = append(out, u.Username)
	}
	return out
}

func mrHolds(mr glMR, project, field, v string) bool {
	switch field {
	case fieldInvolves:
		return strings.EqualFold(mr.Author.Username, v) || listHolds(usernames(mr.Reviewers), v)
	case fieldAuthor:
		return strings.EqualFold(mr.Author.Username, v)
	case fieldReviewer:
		return listHolds(usernames(mr.Reviewers), v)
	case fieldAssignee:
		return listHolds(usernames(mr.Assignees), v)
	case fieldApprovedBy:
		approvers := make([]string, 0, len(mr.ApprovedBy))
		for _, a := range mr.ApprovedBy {
			approvers = append(approvers, a.User.Username)
		}
		return listHolds(approvers, v)
	case fieldLabel:
		return listHolds(mr.Labels, v)
	case fieldMilestone:
		var titles []string
		if mr.Milestone != nil && mr.Milestone.Title != "" {
			titles = []string{mr.Milestone.Title}
		}
		return listHolds(titles, v)
	case fieldProject:
		return strings.EqualFold(project, v)
	case fieldSourceBranch:
		return mr.SourceBranch == v
	case fieldTargetBranch:
		return mr.TargetBranch == v
	case fieldDraft:
		return isDraftMR(mr) == (v == "yes")
	}
	return false
}

// mrMatches checks a merge request against every token and the text, set
// with @me resolved: the arguments narrow what GitLab can, and the check
// keeps the rows exact where it cannot.
func mrMatches(mr glMR, project string, set sdk.FilterSet) bool {
	for _, f := range mrFilterView.Fields {
		if !set.Matches(f, func(v string) bool { return mrHolds(mr, project, f.ID, v) }) {
			return false
		}
	}
	return titleHasWords(mr.Title, set.Text)
}

// narrowProjects keeps the projects the Project tokens leave.
func narrowProjects(projects []string, set sdk.FilterSet) []string {
	field, _ := sdk.FindFilterField(mrFilterView.Fields, fieldProject)
	return slices.DeleteFunc(slices.Clone(projects), func(proj string) bool {
		return !set.Matches(field, func(v string) bool { return strings.EqualFold(proj, v) })
	})
}

// pipelineQueryFor puts into the pipelines request one value each of the
// ref, status, and source; the view's branch argument comes before Branch
// tokens, and the tokens are checked on the pipelines either way.
func pipelineQueryFor(set sdk.FilterSet, branch string) pipelineQuery {
	q := pipelineQuery{Ref: strings.TrimSpace(branch)}
	if q.Ref == "" {
		q.Ref, _ = soleValue(set, fieldBranch)
	}
	q.Status, _ = soleValue(set, fieldStatus)
	q.Source, _ = soleValue(set, fieldSource)
	return q
}

// branchAuthors maps project and source branch to the authors of the open
// merge requests from it, for Involves on pipelines.
func branchAuthors(mrs []glMR) map[string]map[string][]string {
	out := make(map[string]map[string][]string)
	for _, mr := range mrs {
		pk := strings.ToLower(mrProjectPath(mr))
		if mr.SourceBranch == "" || pk == "" {
			continue
		}
		if out[pk] == nil {
			out[pk] = make(map[string][]string)
		}
		out[pk][mr.SourceBranch] = append(out[pk][mr.SourceBranch], mr.Author.Username)
	}
	return out
}

func pipelineHolds(project string, pl glPipeline, authors map[string]map[string][]string, field, v string) bool {
	switch field {
	case fieldInvolves:
		branches := make(map[string]bool)
		for branch, who := range authors[strings.ToLower(project)] {
			if slices.ContainsFunc(who, func(a string) bool { return strings.EqualFold(a, v) }) {
				branches[branch] = true
			}
		}
		return isMyPipeline(pl, v, branches)
	case fieldBranch:
		return pl.Ref == v
	case fieldStatus:
		return pl.Status == v
	case fieldSource:
		return pl.Source == v
	case fieldUser:
		return pl.User == nil || strings.EqualFold(pl.User.Username, v)
	}
	return false
}

func pipelineMatches(project string, pl glPipeline, set sdk.FilterSet, authors map[string]map[string][]string) bool {
	for _, f := range pipelineFilterView.Fields {
		if !set.Matches(f, func(v string) bool { return pipelineHolds(project, pl, authors, f.ID, v) }) {
			return false
		}
	}
	return true
}

// filterValues suggests values for a field of the merge request or pipeline
// filter: members, labels, active milestones, and branches of the configured
// projects, merged across them, and the projects themselves. Each list is
// kept 10 minutes, so typing costs no request.
func (p *gitlabPlugin) filterValues(ctx context.Context, raw json.RawMessage) (*sdk.CallResult, error) {
	args, err := sdk.ParseFilterValuesArgs(raw)
	if err != nil {
		return nil, err
	}
	view, err := p.filterViewFor(ctx, args.View)
	if err != nil {
		return nil, err
	}
	field, err := sdk.FindFilterField(view.Fields, args.Field)
	if err != nil {
		return nil, err
	}
	options := field.Options
	if field.Values == sdk.FilterValuesSuggest {
		if options, err = p.suggestions(ctx, field.ID); err != nil {
			return nil, err
		}
	}
	return sdk.FilterValuesResult(field, options, args.Query), nil
}

func (p *gitlabPlugin) suggestions(ctx context.Context, fieldID string) ([]sdk.Option, error) {
	baseURL, projectList, err := p.resolveTarget("")
	if err != nil && !errors.Is(err, errNoProjects) {
		return nil, err
	}
	kind := "members"
	switch fieldID {
	case fieldProject:
		out := make([]sdk.Option, len(projectList))
		for i, proj := range projectList {
			out[i] = sdk.Option{Value: proj, Label: proj}
		}
		return out, nil
	case fieldLabel:
		kind = "labels"
	case fieldMilestone:
		kind = "milestones"
	case fieldSourceBranch, fieldTargetBranch, fieldBranch:
		kind = "branches"
	}
	return p.values.Options(ctx, kind+":"+baseURL+":"+strings.Join(projectList, ","), func(ctx context.Context) ([]sdk.Option, error) {
		return p.projectRefOptions(ctx, baseURL, kind, projectList)
	})
}

// projectRefOptions merges one reference list across projects. A project
// that fails is left out; all of them failing is an error.
func (p *gitlabPlugin) projectRefOptions(ctx context.Context, baseURL, kind string, projectList []string) ([]sdk.Option, error) {
	if len(projectList) == 0 {
		return []sdk.Option{}, nil
	}
	outcomes, err := sdk.FetchIsolated(projectList, maxProjectConcurrency, func(proj string) ([]sdk.Option, error) {
		return p.gl.ListProjectRefs(ctx, baseURL, proj, kind)
	}, func(proj string) string { return proj })
	if err != nil {
		return nil, err
	}
	var out []sdk.Option
	projectsOf := make(map[string][]string)
	for i, o := range outcomes {
		for _, opt := range o.Value {
			if _, seen := projectsOf[opt.Value]; !seen {
				out = append(out, opt)
			}
			projectsOf[opt.Value] = append(projectsOf[opt.Value], projectList[i])
		}
	}
	slices.SortFunc(out, func(a, b sdk.Option) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), strings.Compare(a.Value, b.Value))
	})
	// A label or a branch says which projects have it; a member keeps their
	// username as the hint.
	if kind != "members" && len(projectList) > 1 {
		for i := range out {
			out[i].Hint = sdk.TruncateRunes(strings.Join(projectsOf[out[i].Value], ", "), 120)
		}
	}
	return out, nil
}
