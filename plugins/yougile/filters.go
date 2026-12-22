package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"aacpanel/plugins/sdk"
)

const (
	boardViewID = "board"

	fieldAssignee      = "assignee"
	fieldColumn        = "column"
	fieldDue           = "due"
	fieldCompleted     = "completed"
	stickerFieldPrefix = "sticker:"

	dueOverdue   = "overdue"
	dueWeek      = "week"
	weekDuration = 7 * 24 * time.Hour

	builtinMine = "mine"
)

// boardBuiltins are the built-in filters of the board; the first is what an
// empty store opens with.
var boardBuiltins = []sdk.SavedFilter{
	{ID: builtinMine, Name: "Mine", Tokens: []sdk.FilterToken{{Field: fieldAssignee, Op: sdk.FilterOpIs, Value: sdk.FilterMe}}},
}

func stickerFieldID(stickerID string) string {
	return stickerFieldPrefix + stickerID
}

func normalizeStringList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if s := strings.TrimSpace(raw); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// boardFilterFields declares the board's filter fields: people, columns, a
// field per sticker of the board, the due date, and completion. Columns and
// sticker states are few and already loaded with the board, so they travel as
// enum options; people come from the filter_values tool.
func boardFilterFields(cols []ygColumn, stickers map[string]stickerMeta) []sdk.FilterField {
	both := []string{sdk.FilterOpIs, sdk.FilterOpIsNot}
	fields := []sdk.FilterField{
		{ID: fieldAssignee, Title: "Assignee", Icon: "person", Ops: both, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesSuggest, Special: []string{sdk.FilterMe, sdk.FilterNone, sdk.FilterAny}},
		{ID: fieldColumn, Title: "Column", Icon: "list", Ops: both, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum, Options: columnOptions(cols)},
	}
	ids := make([]string, 0, len(stickers))
	for id := range stickers {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(stickerTitle(a, stickers[a])), strings.ToLower(stickerTitle(b, stickers[b]))); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		fields = append(fields, sdk.FilterField{
			ID: stickerFieldID(id), Title: stickerTitle(id, stickers[id]), Icon: "tag",
			Ops: both, Repeat: sdk.FilterRepeatOr, Values: sdk.FilterValuesEnum,
			Options: stickerStateOptions(stickers[id]), Special: []string{sdk.FilterNone, sdk.FilterAny},
		})
	}
	return append(fields,
		sdk.FilterField{
			ID: fieldDue, Title: "Due", Icon: "clock", Ops: []string{sdk.FilterOpIs}, Repeat: sdk.FilterRepeatNo, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: dueOverdue, Label: "Overdue"}, {Value: dueWeek, Label: "Next 7 days"}},
			Special: []string{sdk.FilterNone, sdk.FilterAny},
		},
		sdk.FilterField{
			ID: fieldCompleted, Title: "Completed", Icon: "check", Ops: []string{sdk.FilterOpIs}, Repeat: sdk.FilterRepeatNo, Values: sdk.FilterValuesEnum,
			Options: []sdk.Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}},
		},
	)
}

func stickerTitle(id string, meta stickerMeta) string {
	if name := strings.TrimSpace(meta.Name); name != "" {
		return name
	}
	return id
}

// columnOptions names columns by title; two columns with one title get their
// id beside it, or the value step would offer two indistinguishable rows.
func columnOptions(cols []ygColumn) []sdk.Option {
	titles := make(map[string]int, len(cols))
	for _, col := range cols {
		titles[columnTitle(col)]++
	}
	out := make([]sdk.Option, 0, len(cols))
	for _, col := range cols {
		label := columnTitle(col)
		if titles[label] > 1 {
			label = fmt.Sprintf("%s [%s]", label, col.ID)
		}
		out = append(out, sdk.Option{Value: col.ID, Label: label})
	}
	return out
}

func stickerStateOptions(meta stickerMeta) []sdk.Option {
	out := make([]sdk.Option, 0, len(meta.States))
	for id, state := range meta.States {
		label := strings.TrimSpace(state.Name)
		if label == "" {
			label = id
		}
		out = append(out, sdk.Option{Value: id, Label: label})
	}
	slices.SortFunc(out, func(a, b sdk.Option) int {
		if c := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	return out
}

func boardFilterView(cols []ygColumn, stickers map[string]stickerMeta) sdk.FilterView {
	return sdk.FilterView{ID: boardViewID, Fields: boardFilterFields(cols, stickers), Builtins: boardBuiltins}
}

// filterViewFor answers save_filter and delete_filter from cached columns and
// stickers only: an action does not spend the company's request budget, and the
// fields it checks tokens against are the ones the last board showed.
func (p *yougilePlugin) filterViewFor(_ context.Context, viewID string) (sdk.FilterView, error) {
	if viewID != boardViewID {
		return sdk.FilterView{}, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, viewID)
	}
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	return boardFilterView(p.cachedColumnsOnly(boardID), p.cachedStickersOnly(boardID)), nil
}

// visibleColumns keeps the columns the column tokens ask for. When every
// asked column has left the board, all columns show: a saved filter outliving
// its columns should not turn into an empty board.
func visibleColumns(cols []ygColumn, set sdk.FilterSet) []ygColumn {
	out := cols
	if want := set.Values(fieldColumn, sdk.FilterOpIs); len(want) > 0 {
		picked := slices.DeleteFunc(slices.Clone(cols), func(c ygColumn) bool { return !slices.Contains(want, c.ID) })
		if len(picked) > 0 {
			out = picked
		}
	}
	if hide := set.Values(fieldColumn, sdk.FilterOpIsNot); len(hide) > 0 {
		out = slices.DeleteFunc(slices.Clone(out), func(c ygColumn) bool { return slices.Contains(hide, c.ID) })
	}
	return out
}

// assigneeSource returns the people whose task lists answer the filter, or
// nil when only the columns' lists can: YouGile filters a task list by one
// assignee or one column, so "nobody" and "anybody" read the columns.
func assigneeSource(set sdk.FilterSet) []string {
	people := set.Values(fieldAssignee, sdk.FilterOpIs)
	if slices.Contains(people, sdk.FilterNone) || slices.Contains(people, sdk.FilterAny) {
		return nil
	}
	return normalizeStringList(people)
}

// taskMatches applies in memory every token YouGile's query cannot express.
// set has @me resolved. Columns are not checked here: the board shows only
// visible columns, and a task of a hidden one has nowhere to go.
func taskMatches(t ygTask, set sdk.FilterSet, fields []sdk.FilterField, now time.Time) bool {
	if t.Deleted || t.Archived {
		return false
	}
	for _, f := range fields {
		if f.ID == fieldColumn {
			continue
		}
		if !set.Matches(f, func(value string) bool { return taskHolds(t, f.ID, value, now) }) {
			return false
		}
	}
	return matchesText(t, strings.ToLower(set.Text))
}

func taskHolds(t ygTask, field, value string, now time.Time) bool {
	switch {
	case field == fieldAssignee:
		switch value {
		case sdk.FilterNone:
			return len(normalizeStringList(t.Assigned)) == 0
		case sdk.FilterAny:
			return len(normalizeStringList(t.Assigned)) > 0
		}
		return slices.Contains(t.Assigned, value)
	case field == fieldDue:
		return dueHolds(t, value, now)
	case field == fieldCompleted:
		return t.Completed == (value == "yes")
	case strings.HasPrefix(field, stickerFieldPrefix):
		state := strings.TrimSpace(t.Stickers[strings.TrimPrefix(field, stickerFieldPrefix)])
		empty := isEmptyStickerValue(state)
		switch value {
		case sdk.FilterNone:
			return empty
		case sdk.FilterAny:
			return !empty
		}
		return !empty && state == value
	}
	return false
}

func dueHolds(t ygTask, value string, now time.Time) bool {
	var due time.Time
	if t.Deadline != nil && t.Deadline.Deadline > 0 {
		due = ygTimestamp(t.Deadline.Deadline)
	}
	switch value {
	case sdk.FilterNone:
		return due.IsZero()
	case sdk.FilterAny:
		return !due.IsZero()
	case dueOverdue:
		return isTaskOverdue(t, now)
	case dueWeek:
		// Overdue tasks count, and so does one due exactly seven days ahead.
		return !due.IsZero() && !due.After(now.Add(weekDuration))
	}
	return false
}

func isEmptyStickerValue(val string) bool {
	val = strings.TrimSpace(val)
	return val == "" || val == "-" || val == "empty"
}

func matchesText(t ygTask, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	return strings.Contains(strings.ToLower(t.Title), needleLower) ||
		strings.Contains(strings.ToLower(t.IDTaskProject), needleLower) ||
		strings.Contains(strings.ToLower(t.IDTaskCommon), needleLower)
}

// assigneeLabel names people on chips; the other fields are enums and name
// their values themselves.
func assigneeLabel(users map[string]ygUser) sdk.FilterLabeler {
	return func(field, value string) string {
		if field != fieldAssignee {
			return ""
		}
		if u, ok := users[value]; ok {
			return userDisplayName(u)
		}
		return ""
	}
}

func peopleOptions(users map[string]ygUser) []sdk.Option {
	out := make([]sdk.Option, 0, len(users))
	for id, u := range users {
		if id == "" {
			continue
		}
		out = append(out, sdk.Option{Value: id, Label: userDisplayName(u), Hint: strings.TrimSpace(u.Email)})
	}
	slices.SortFunc(out, func(a, b sdk.Option) int {
		if c := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	return out
}

// filterValues suggests values for a board filter field: people of the
// company, columns of the board, states of a sticker. Each list comes from the
// plugin's own 10-minute caches of users, columns, and stickers, so typing
// costs no request once they are warm.
func (p *yougilePlugin) filterValues(ctx context.Context, raw json.RawMessage) (*sdk.CallResult, error) {
	args, err := sdk.ParseFilterValuesArgs(raw)
	if err != nil {
		return nil, err
	}
	if args.View != boardViewID {
		return nil, fmt.Errorf("%w: view %q has no filter", sdk.ErrBadFilter, args.View)
	}
	boardID, err := p.requireBoardID()
	if err != nil {
		return nil, err
	}
	cols, _, err := p.loadColumns(ctx, boardID, false)
	if err != nil {
		return nil, err
	}
	field, err := sdk.FindFilterField(boardFilterFields(cols, p.ensureBoardStickers(ctx, boardID)), args.Field)
	if err != nil {
		return nil, err
	}
	options := field.Options
	if field.ID == fieldAssignee {
		viewer, err := p.loadViewer(ctx)
		if err != nil {
			return nil, err
		}
		options = peopleOptions(p.ensureCompanyUsers(ctx, viewer))
	}
	return sdk.FilterValuesResult(field, options, args.Query), nil
}

// filtersV1 is the layout of filters.json before filters were shared between
// plugins: one list of board filters with fixed criteria.
type filtersV1 struct {
	Active  string `json:"active"`
	Filters []struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Columns       []string `json:"columns"`
		Assignees     []string `json:"assignees"`
		Stickers      []string `json:"stickers"`
		HideCompleted bool     `json:"hideCompleted"`
		Deadline      string   `json:"deadline"`
		Text          string   `json:"text"`
	} `json:"filters"`
}

// migrateFiltersV1 turns each version 1 filter into a saved board filter of
// tokens: columns, assignees ("me" becomes @me), sticker states, hidden
// completed tasks as Completed = no, the deadline as Due, the text as is. The
// built-in "all" showed the viewer's tasks, which is what Mine shows. A sticker
// state is placed under its sticker by the cached catalog; one the catalog does
// not know has no field to go to and is left out.
func (p *yougilePlugin) migrateFiltersV1(raw []byte) (*sdk.FilterFile, error) {
	var v1 filtersV1
	if err := json.Unmarshal(raw, &v1); err != nil {
		return nil, err
	}
	stickerOf := make(map[string]string)
	for stickerID, meta := range p.cachedStickersOnly(sdk.StringSetting(p.ctx.Settings, "board")) {
		for stateID := range meta.States {
			stickerOf[stateID] = stickerID
		}
	}
	is := func(field, value string) sdk.FilterToken {
		return sdk.FilterToken{Field: field, Op: sdk.FilterOpIs, Value: value}
	}
	st := &sdk.FilterViewState{Saved: []sdk.SavedFilter{}, Recent: []sdk.FilterSet{}}
	for _, f := range v1.Filters {
		tokens := []sdk.FilterToken{}
		for _, a := range normalizeStringList(f.Assignees) {
			if a == "me" {
				a = sdk.FilterMe
			}
			tokens = append(tokens, is(fieldAssignee, a))
		}
		for _, c := range normalizeStringList(f.Columns) {
			tokens = append(tokens, is(fieldColumn, c))
		}
		for _, s := range normalizeStringList(f.Stickers) {
			if stickerID, ok := stickerOf[s]; ok {
				tokens = append(tokens, is(stickerFieldID(stickerID), s))
			}
		}
		switch strings.TrimSpace(f.Deadline) {
		case dueOverdue, dueWeek:
			tokens = append(tokens, is(fieldDue, strings.TrimSpace(f.Deadline)))
		case "none":
			tokens = append(tokens, is(fieldDue, sdk.FilterNone))
		}
		if f.HideCompleted {
			tokens = append(tokens, is(fieldCompleted, "no"))
		}
		st.Saved = append(st.Saved, sdk.SavedFilter{ID: f.ID, Name: f.Name, Tokens: tokens, Text: strings.TrimSpace(f.Text)})
	}
	if active := strings.TrimSpace(v1.Active); active != "" && active != "all" {
		st.Active = &sdk.ActiveFilter{Saved: active}
	}
	return &sdk.FilterFile{Views: map[string]*sdk.FilterViewState{boardViewID: st}}, nil
}
