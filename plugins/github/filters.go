package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"aacpanel/plugins/sdk"
)

const (
	prsViewID  = "prs"
	runsViewID = "runs"

	fieldInvolves  = "involves"
	fieldAuthor    = "author"
	fieldReviewer  = "reviewer"
	fieldAssignee  = "assignee"
	fieldLabel     = "label"
	fieldMilestone = "milestone"
	fieldRepo      = "repo"
	fieldBranch    = "branch"
	fieldTarget    = "target"
	fieldDraft     = "draft"
	fieldCI        = "ci"
	fieldActor     = "actor"
	fieldStatus    = "status"
	fieldEvent     = "event"

	builtinMine     = "mine"
	builtinAuthored = "authored"
	builtinReview   = "review"

	groupMine   = "Mine"
	groupReview = "Review requested"
	groupOther  = "Other"
)

var (
	opsBoth = []string{sdk.FilterOpIs, sdk.FilterOpIsNot}
	opsIs   = []string{sdk.FilterOpIs}

	involvesMe = sdk.FilterToken{Field: fieldInvolves, Op: sdk.FilterOpIs, Value: sdk.FilterMe}

	// minePRSet is the filter of the chip, the events, and the Mine built-in:
	// pull requests the viewer wrote or is asked to review.
	minePRSet = sdk.FilterSet{Tokens: []sdk.FilterToken{involvesMe}}
)

func personField(id, title, icon string, ops, special []string) sdk.FilterField {
	return sdk.FilterField{ID: id, Title: title, Icon: icon, Ops: ops, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest, Special: special}
}

var prFilterView = sdk.FilterView{
	ID: prsViewID,
	Fields: []sdk.FilterField{
		personField(fieldInvolves, "Involves", "person", opsIs, []string{sdk.FilterMe}),
		personField(fieldAuthor, "Author", "person", opsBoth, []string{sdk.FilterMe}),
		personField(fieldReviewer, "Reviewer", "eye", opsBoth, []string{sdk.FilterMe, sdk.FilterNone, sdk.FilterAny}),
		personField(fieldAssignee, "Assignee", "person", opsBoth, []string{sdk.FilterMe, sdk.FilterNone, sdk.FilterAny}),
		{ID: fieldLabel, Title: "Label", Icon: "tag", Ops: opsBoth, Repeat: sdk.FilterRepeatAnd, Values: sdk.FilterValuesSuggest, Special: []string{sdk.FilterNone, sdk.FilterAny}},
		{ID: fieldMilestone, Title: "Milestone", Icon: "pin", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest, Special: []string{sdk.FilterNone, sdk.FilterAny}},
		{ID: fieldRepo, Title: "Repo", Icon: "github", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest},
		{ID: fieldBranch, Title: "Branch", Icon: "branch", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest},
		{ID: fieldTarget, Title: "Target", Icon: "branch", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest},
		{ID: fieldDraft, Title: "Draft", Icon: "pencil", Ops: opsIs, Repeat: sdk.FilterRepeatNo, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}},
		{ID: fieldCI, Title: "CI", Icon: "ci", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: "success", Label: "Passing"}, {Value: "failure", Label: "Failing"}, {Value: "pending", Label: "Pending"}}},
	},
	Builtins: []sdk.SavedFilter{
		{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{involvesMe}},
		{ID: builtinAuthored, Name: "Authored", Tokens: []sdk.FilterToken{{Field: fieldAuthor, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
		{ID: builtinReview, Name: "Review requested", Tokens: []sdk.FilterToken{{Field: fieldReviewer, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
	},
}

var runFilterView = sdk.FilterView{
	ID: runsViewID,
	Fields: []sdk.FilterField{
		personField(fieldInvolves, "Involves", "person", opsIs, []string{sdk.FilterMe}),
		{ID: fieldBranch, Title: "Branch", Icon: "branch", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest},
		personField(fieldActor, "Actor", "person", opsBoth, []string{sdk.FilterMe}),
		{ID: fieldStatus, Title: "Status", Icon: "check", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{
				{Value: "success", Label: "Success"}, {Value: "failure", Label: "Failure"},
				{Value: "in_progress", Label: "In progress"}, {Value: "queued", Label: "Queued"},
				{Value: "waiting", Label: "Waiting"}, {Value: "cancelled", Label: "Cancelled"},
				{Value: "skipped", Label: "Skipped"}, {Value: "timed_out", Label: "Timed out"},
				{Value: "action_required", Label: "Action required"},
			}},
		{ID: fieldEvent, Title: "Event", Icon: "bolt", Ops: opsBoth, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{
				{Value: "push", Label: "push"}, {Value: "pull_request", Label: "pull_request"},
				{Value: "pull_request_target", Label: "pull_request_target"}, {Value: "merge_group", Label: "merge_group"},
				{Value: "workflow_dispatch", Label: "workflow_dispatch"}, {Value: "schedule", Label: "schedule"},
				{Value: "release", Label: "release"}, {Value: "workflow_run", Label: "workflow_run"},
				{Value: "repository_dispatch", Label: "repository_dispatch"},
			}},
	},
	Builtins: []sdk.SavedFilter{
		{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{involvesMe}},
	},
}

// filterViewFor answers save_filter, delete_filter, and filter_values: both
// list views declare fixed fields.
func (p *githubPlugin) filterViewFor(_ context.Context, viewID string) (sdk.FilterView, error) {
	switch viewID {
	case prsViewID:
		return prFilterView, nil
	case runsViewID:
		return runFilterView, nil
	}
	return sdk.FilterView{}, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, viewID)
}

func filterField(view sdk.FilterView, id string) sdk.FilterField {
	f, _ := sdk.FindFilterField(view.Fields, id)
	return f
}

// filterKey names a normalized filter in cache keys.
func filterKey(set sdk.FilterSet) string {
	raw, _ := json.Marshal(set)
	return string(raw)
}

func usesMe(set sdk.FilterSet) bool {
	return slices.ContainsFunc(set.Tokens, func(t sdk.FilterToken) bool { return t.Value == sdk.FilterMe })
}

// soleValue returns the value of field's only "=" token: GitHub filters on one
// value of a field, and several are checked on the results.
func soleValue(set sdk.FilterSet, field string) (string, bool) {
	vals := set.Values(field, sdk.FilterOpIs)
	if len(vals) != 1 {
		return "", false
	}
	return vals[0], true
}

func isSpecial(v string) bool {
	return v == sdk.FilterMe || v == sdk.FilterNone || v == sdk.FilterAny
}

// qualifierValue writes a value into a search qualifier: quotes cannot be
// escaped there and go, and a value with spaces is quoted whole.
func qualifierValue(v string) string {
	v = strings.ReplaceAll(v, `"`, "")
	if strings.ContainsAny(v, " \t") {
		return `"` + v + `"`
	}
	return v
}

// prQualifier says how one field reads as a search qualifier.
type prQualifier struct {
	field string
	name  string
	// none is the qualifier for @none, empty where search has none.
	none string
	// exclude is whether "-name:" is the field's "!=". head: and base: match
	// a branch prefix, so excluding one would hide branches that only start
	// with it.
	exclude bool
}

var prQualifiers = []prQualifier{
	{field: fieldAuthor, name: "author", exclude: true},
	{field: fieldReviewer, name: "review-requested", exclude: true},
	{field: fieldAssignee, name: "assignee", none: "no:assignee", exclude: true},
	{field: fieldLabel, name: "label", none: "no:label", exclude: true},
	{field: fieldMilestone, name: "milestone", none: "no:milestone", exclude: true},
	{field: fieldBranch, name: "head"},
	{field: fieldTarget, name: "base"},
	{field: fieldCI, name: "status", exclude: true},
}

// searchQualifiers turns tokens into qualifiers where GitHub's search says
// the same thing, with @me left for GitHub to resolve. What is left out is
// checked on the nodes: several values of a field repeating with OR, as
// GitHub does not document how repeated author: or head: combine; @any,
// which search cannot ask; and "!=" of a special value, since no: cannot be
// negated. Labels repeat with AND, as repeated label: qualifiers do.
func searchQualifiers(set sdk.FilterSet) []string {
	var out []string
	for _, q := range prQualifiers {
		is := set.Values(q.field, sdk.FilterOpIs)
		if filterField(prFilterView, q.field).Repeat != sdk.FilterRepeatAnd && len(is) != 1 {
			is = nil
		}
		for _, v := range is {
			switch {
			case v == sdk.FilterNone && q.none != "":
				out = append(out, q.none)
			case v != sdk.FilterNone && v != sdk.FilterAny:
				out = append(out, q.name+":"+qualifierValue(v))
			}
		}
		if !q.exclude {
			continue
		}
		for _, v := range set.Values(q.field, sdk.FilterOpIsNot) {
			if v == sdk.FilterMe || !isSpecial(v) {
				out = append(out, "-"+q.name+":"+qualifierValue(v))
			}
		}
	}
	if v, ok := soleValue(set, fieldDraft); ok {
		out = append(out, "draft:"+strconv.FormatBool(v == "yes"))
	}
	return out
}

// searchText quotes every word of the text, so a word reads as a word and
// never as a qualifier, and limits it to titles.
func searchText(text string) string {
	words := strings.Fields(strings.ReplaceAll(text, `"`, ""))
	if len(words) == 0 {
		return ""
	}
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	return strings.Join(words, " ") + " in:title"
}

// prPlan is the searches of one pull request filter and what they leave to
// the plugin.
type prPlan struct {
	searches []prSearch
	// filterFields asks for assignees, labels, and milestones, which only
	// tokens of those fields read.
	filterFields bool
	// textInMemory is set when the text did not fit a search.
	textInMemory bool
	// cut is set when a token or the text did not fit a search, so the rows
	// are checked on the first results of a broader one.
	cut bool
}

func (pl prPlan) key() string {
	parts := make([]string, 0, len(pl.searches)+1)
	for _, s := range pl.searches {
		parts = append(parts, s.alias+"="+s.query)
	}
	if pl.filterFields {
		parts = append(parts, "fields")
	}
	return strings.Join(parts, "|")
}

// planPRSearches builds the searches of a filter. Involves is two searches
// per person, authored and review-requested; the first pair keeps the
// aliases of the snapshot the chip reads, so Mine and the chip share one
// request. Without Involves one search reads the open pull requests of the
// repositories; with no repositories at all the base is the viewer's own
// pull requests and reviews, since all of GitHub is no base.
func planPRSearches(set sdk.FilterSet, repoList []string) prPlan {
	quals := searchQualifiers(set)
	text := searchText(set.Text)
	who := set.Values(fieldInvolves, sdk.FilterOpIs)
	if len(who) == 0 && len(repoList) == 0 {
		who = []string{sdk.FilterMe}
	}
	pl := prPlan{filterFields: slices.ContainsFunc(set.Tokens, func(t sdk.FilterToken) bool {
		return t.Field == fieldAssignee || t.Field == fieldLabel || t.Field == fieldMilestone
	})}
	add := func(alias, variable, lead string) {
		q, qualCut, textCut := buildPRSearchQuery(lead, quals, repoList, text)
		pl.searches = append(pl.searches, prSearch{alias: alias, variable: variable, query: q})
		pl.cut = pl.cut || qualCut || textCut
		pl.textInMemory = pl.textInMemory || textCut
	}
	if len(who) == 0 {
		add("search", "q", "")
	}
	for i, w := range who {
		suffix := ""
		if i > 0 {
			suffix = strconv.Itoa(i)
		}
		add("mine"+suffix, "qMine"+suffix, "author:"+qualifierValue(w))
		add("review"+suffix, "qReview"+suffix, "review-requested:"+qualifierValue(w))
	}
	return pl
}

// narrowRepos keeps the repositories the Repo tokens leave.
func narrowRepos(repoList []string, set sdk.FilterSet) []string {
	field := filterField(prFilterView, fieldRepo)
	return slices.DeleteFunc(slices.Clone(repoList), func(repo string) bool {
		return !set.Matches(field, func(v string) bool { return strings.EqualFold(repo, v) })
	})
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

func valueHolds(value, v string) bool {
	return listHolds(slices.DeleteFunc([]string{value}, func(s string) bool { return s == "" }), v)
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

func prCIState(rollup string) string {
	switch strings.ToUpper(rollup) {
	case "SUCCESS":
		return "success"
	case "FAILURE", "ERROR":
		return "failure"
	case "PENDING", "EXPECTED":
		return "pending"
	}
	return ""
}

func prHolds(pr ghSearchPR, field, v string) bool {
	switch field {
	case fieldInvolves:
		return strings.EqualFold(pr.Author, v) || listHolds(pr.Reviewers, v)
	case fieldAuthor:
		return strings.EqualFold(pr.Author, v)
	case fieldReviewer:
		return listHolds(pr.Reviewers, v)
	case fieldAssignee:
		return listHolds(pr.Assignees, v)
	case fieldLabel:
		return listHolds(pr.Labels, v)
	case fieldMilestone:
		return valueHolds(pr.Milestone, v)
	case fieldRepo:
		return strings.EqualFold(pr.Repo, v)
	case fieldBranch:
		return pr.HeadRef == v
	case fieldTarget:
		return pr.BaseRef == v
	case fieldDraft:
		return pr.Draft == (v == "yes")
	case fieldCI:
		return prCIState(pr.RollupState) == v
	}
	return false
}

// prMatches checks a pull request against every token, set with @me
// resolved: search narrows what it can, and the check keeps the rows exact
// where it cannot (several values, @any, a prefix match of head:).
func prMatches(pr ghSearchPR, set sdk.FilterSet, textInMemory bool) bool {
	for _, f := range prFilterView.Fields {
		if !set.Matches(f, func(v string) bool { return prHolds(pr, f.ID, v) }) {
			return false
		}
	}
	return !textInMemory || titleHasWords(pr.Title, set.Text)
}

// runQueryFor puts into the runs request one value of each field GitHub
// filters runs on. The view's branch argument comes first; the tokens are
// checked on the runs either way. set has @me resolved.
func runQueryFor(set sdk.FilterSet, branch string) runQuery {
	q := runQuery{Branch: strings.TrimSpace(branch)}
	if q.Branch == "" {
		q.Branch, _ = soleValue(set, fieldBranch)
	}
	q.Actor, _ = soleValue(set, fieldActor)
	q.Status, _ = soleValue(set, fieldStatus)
	q.Event, _ = soleValue(set, fieldEvent)
	return q
}

func (q runQuery) key() string {
	return strings.Join([]string{q.Branch, q.Actor, q.Status, q.Event}, "|")
}

// involvedBranches maps repository and branch to the authors of the open
// pull requests from it, for Involves on runs.
type involvedBranches map[string]map[string][]string

func branchAuthors(prs []ghSearchPR) involvedBranches {
	out := make(involvedBranches)
	for _, pr := range prs {
		if pr.HeadRef == "" {
			continue
		}
		rk := strings.ToLower(pr.Repo)
		if out[rk] == nil {
			out[rk] = make(map[string][]string)
		}
		out[rk][pr.HeadRef] = append(out[rk][pr.HeadRef], pr.Author)
	}
	return out
}

func runHolds(repo string, run ghWorkflowRun, branches involvedBranches, field, v string) bool {
	switch field {
	case fieldInvolves:
		authors := branches[strings.ToLower(repo)][run.HeadBranch]
		return strings.EqualFold(run.Actor.Login, v) || slices.ContainsFunc(authors, func(a string) bool { return strings.EqualFold(a, v) })
	case fieldBranch:
		return run.HeadBranch == v
	case fieldActor:
		return strings.EqualFold(run.Actor.Login, v)
	case fieldStatus:
		return run.Status == v || run.Conclusion == v
	case fieldEvent:
		return run.Event == v
	}
	return false
}

func runMatches(repo string, run ghWorkflowRun, set sdk.FilterSet, branches involvedBranches) bool {
	for _, f := range runFilterView.Fields {
		if !set.Matches(f, func(v string) bool { return runHolds(repo, run, branches, f.ID, v) }) {
			return false
		}
	}
	return true
}

// filterValues suggests values for a field of the pull requests or runs
// filter: people who can be assigned, labels, open milestones, and branches
// of the configured repositories, merged across them, and the repositories
// themselves. Each list is kept 10 minutes, so typing costs no request.
func (p *githubPlugin) filterValues(ctx context.Context, raw json.RawMessage) (*sdk.CallResult, error) {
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

func (p *githubPlugin) suggestions(ctx context.Context, fieldID string) ([]sdk.Option, error) {
	repoList, err := p.repos("")
	if err != nil && !errors.Is(err, errNoRepos) {
		return nil, err
	}
	kind := "assignees"
	switch fieldID {
	case fieldRepo:
		out := make([]sdk.Option, len(repoList))
		for i, r := range repoList {
			out[i] = sdk.Option{Value: r, Label: r}
		}
		return out, nil
	case fieldLabel:
		kind = "labels"
	case fieldMilestone:
		kind = "milestones"
	case fieldBranch, fieldTarget:
		kind = "branches"
	}
	return p.values.Options(ctx, kind+":"+strings.Join(repoList, ","), func(ctx context.Context) ([]sdk.Option, error) {
		return p.repoNameOptions(ctx, kind, repoList)
	})
}

// repoNameOptions merges one reference list across repositories. A
// repository that fails is left out; all of them failing is an error.
func (p *githubPlugin) repoNameOptions(ctx context.Context, kind string, repoList []string) ([]sdk.Option, error) {
	if len(repoList) == 0 {
		return []sdk.Option{}, nil
	}
	outcomes, err := sdk.FetchIsolated(repoList, maxRepoConcurrency, func(full string) ([]string, error) {
		owner, name, err := splitRepo(full)
		if err != nil {
			return nil, err
		}
		return p.gh.ListRepoNames(ctx, owner, name, kind)
	}, func(full string) string { return full })
	if err != nil {
		return nil, err
	}
	var order []string
	reposOf := make(map[string][]string)
	for i, o := range outcomes {
		for _, name := range o.Value {
			if _, seen := reposOf[name]; !seen {
				order = append(order, name)
			}
			reposOf[name] = append(reposOf[name], repoList[i])
		}
	}
	slices.SortFunc(order, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	out := make([]sdk.Option, len(order))
	for i, name := range order {
		out[i] = sdk.Option{Value: name, Label: name}
		// A label or a branch says which repositories have it; people would
		// match a typed repository name instead of their own.
		if len(repoList) > 1 && kind != "assignees" {
			out[i].Hint = sdk.TruncateRunes(strings.Join(reposOf[name], ", "), 120)
		}
	}
	return out, nil
}
