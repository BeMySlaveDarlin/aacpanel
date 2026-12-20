package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/plugins/sdk"
)

const (
	filtersFileName    = "filters.json"
	filtersFileVersion = 1
	filterIDAll        = "all"
	maxSavedFilters    = 20
	maxFilterNameRunes = 40
	deadlineAny        = "any"
	deadlineOverdue    = "overdue"
	deadlineWeek       = "week"
	deadlineNone       = "none"
	weekDuration       = 7 * 24 * time.Hour
)

type boardFilter struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Columns       []string `json:"columns"`
	Assignees     []string `json:"assignees"`
	Stickers      []string `json:"stickers"`
	HideCompleted bool     `json:"hideCompleted"`
	Deadline      string   `json:"deadline"`
	Text          string   `json:"text"`
}

type filterStore struct {
	Version int           `json:"version"`
	Active  string        `json:"active"`
	Filters []boardFilter `json:"filters"`
}

func defaultFilterStore() filterStore {
	return filterStore{
		Version: filtersFileVersion,
		Active:  filterIDAll,
		Filters: []boardFilter{},
	}
}

func allBoardFilter() boardFilter {
	return boardFilter{
		ID:            filterIDAll,
		Name:          "All",
		Columns:       []string{},
		Assignees:     []string{"me"},
		Stickers:      []string{},
		HideCompleted: false,
		Deadline:      deadlineAny,
		Text:          "",
	}
}

func normalizeStringList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func isValidDeadline(v string) bool {
	switch v {
	case deadlineAny, deadlineOverdue, deadlineWeek, deadlineNone:
		return true
	default:
		return false
	}
}

func normalizedDeadline(v string) string {
	v = strings.TrimSpace(v)
	if isValidDeadline(v) {
		return v
	}
	return deadlineAny
}

func cloneFilter(f boardFilter) boardFilter {
	return boardFilter{
		ID:            f.ID,
		Name:          f.Name,
		Columns:       normalizeStringList(f.Columns),
		Assignees:     normalizeStringList(f.Assignees),
		Stickers:      normalizeStringList(f.Stickers),
		HideCompleted: f.HideCompleted,
		Deadline:      normalizedDeadline(f.Deadline),
		Text:          f.Text,
	}
}

func cloneFilterStore(st filterStore) filterStore {
	filters := make([]boardFilter, len(st.Filters))
	for i, f := range st.Filters {
		filters[i] = cloneFilter(f)
	}
	active := st.Active
	if active == "" {
		active = filterIDAll
	}
	return filterStore{
		Version: filtersFileVersion,
		Active:  active,
		Filters: filters,
	}
}

func filtersFilePath() string {
	dir := strings.TrimSpace(os.Getenv(sdk.EnvStateDir))
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, filtersFileName)
}

func sanitizeLoadedFilterStore(raw filterStore) filterStore {
	if raw.Version != filtersFileVersion {
		return defaultFilterStore()
	}
	out := defaultFilterStore()
	seen := make(map[string]bool, len(raw.Filters))
	for _, f := range raw.Filters {
		if len(out.Filters) >= maxSavedFilters {
			break
		}
		id := strings.TrimSpace(f.ID)
		name := strings.TrimSpace(f.Name)
		if id == "" || id == filterIDAll || seen[id] || name == "" {
			continue
		}
		if utf8.RuneCountInString(name) > maxFilterNameRunes {
			runes := []rune(name)
			name = strings.TrimSpace(string(runes[:maxFilterNameRunes]))
			if name == "" {
				continue
			}
		}
		seen[id] = true
		clean := cloneFilter(f)
		clean.ID = id
		clean.Name = name
		out.Filters = append(out.Filters, clean)
	}
	active := strings.TrimSpace(raw.Active)
	if active != "" && active != filterIDAll && seen[active] {
		out.Active = active
	} else {
		out.Active = filterIDAll
	}
	return out
}

func (p *yougilePlugin) loadFilterStoreLocked() filterStore {
	path := filtersFilePath()
	if path == "" {
		if p.memFilters != nil {
			return cloneFilterStore(*p.memFilters)
		}
		return defaultFilterStore()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return defaultFilterStore()
	}
	var parsed filterStore
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return defaultFilterStore()
	}
	return sanitizeLoadedFilterStore(parsed)
}

func (p *yougilePlugin) saveFilterStoreLocked(st filterStore) error {
	clean := cloneFilterStore(st)
	path := filtersFilePath()
	if path == "" {
		cp := cloneFilterStore(clean)
		p.memFilters = &cp
		return nil
	}
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, ".filters-*.tmp", raw); err != nil {
		return err
	}
	cp := cloneFilterStore(clean)
	p.memFilters = &cp
	return nil
}

func (p *yougilePlugin) loadFilterStore() filterStore {
	p.filterMu.Lock()
	defer p.filterMu.Unlock()
	return p.loadFilterStoreLocked()
}

func findFilterByID(store filterStore, id string) (boardFilter, bool) {
	if id == filterIDAll {
		return allBoardFilter(), true
	}
	for _, f := range store.Filters {
		if f.ID == id {
			return cloneFilter(f), true
		}
	}
	return boardFilter{}, false
}

func (p *yougilePlugin) resolveActiveFilter(requestedID string) (boardFilter, filterStore) {
	p.filterMu.Lock()
	defer p.filterMu.Unlock()
	store := p.loadFilterStoreLocked()

	req := strings.TrimSpace(requestedID)
	if req != "" {
		resolved, ok := findFilterByID(store, req)
		if !ok {
			resolved = allBoardFilter()
		}
		store.Active = resolved.ID
		_ = p.saveFilterStoreLocked(store)
		return resolved, store
	}
	resolved, ok := findFilterByID(store, store.Active)
	if !ok {
		resolved = allBoardFilter()
		store.Active = filterIDAll
	}
	return resolved, store
}

func generateFilterID(existing []boardFilter) (string, error) {
	used := make(map[string]bool, len(existing)+1)
	used[filterIDAll] = true
	for _, f := range existing {
		used[f.ID] = true
	}
	var buf [4]byte
	for range 32 {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("generate filter id: %w", err)
		}
		candidate := "f_" + hex.EncodeToString(buf[:])
		if !used[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not generate a unique filter id")
}

func resolveVisibleColumns(allCols []ygColumn, selected []string) []ygColumn {
	if len(selected) == 0 {
		return allCols
	}
	want := make(map[string]bool, len(selected))
	for _, id := range selected {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	if len(want) == 0 {
		return allCols
	}
	out := make([]ygColumn, 0, len(allCols))
	for _, col := range allCols {
		if want[col.ID] {
			out = append(out, col)
		}
	}
	// If every selected column disappeared from the board, show all columns.
	if len(out) == 0 {
		return allCols
	}
	return out
}

func resolveAssignees(raw []string, viewerID string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		id := strings.TrimSpace(entry)
		if id == "" {
			continue
		}
		if id == "me" {
			id = strings.TrimSpace(viewerID)
			if id == "" {
				continue
			}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

type stickerMatchGroup struct {
	stickerID string
	states    map[string]bool
}

func isEmptyStickerValue(val string) bool {
	val = strings.TrimSpace(val)
	return val == "" || val == "-" || val == "empty"
}

func compileStickerGroups(selectedStates []string, catalog map[string]stickerMeta, tasks []ygTask) []stickerMatchGroup {
	if len(selectedStates) == 0 {
		return nil
	}
	stateToSticker := make(map[string]string)
	stickerKeys := make([]string, 0, len(catalog))
	for id := range catalog {
		stickerKeys = append(stickerKeys, id)
	}
	slices.Sort(stickerKeys)
	for _, stickerID := range stickerKeys {
		meta := catalog[stickerID]
		for stateID := range meta.States {
			if _, exists := stateToSticker[stateID]; !exists {
				stateToSticker[stateID] = stickerID
			}
		}
	}
	for _, t := range tasks {
		for stickerID, val := range t.Stickers {
			val = strings.TrimSpace(val)
			if isEmptyStickerValue(val) {
				continue
			}
			if _, exists := stateToSticker[val]; !exists {
				stateToSticker[val] = stickerID
			}
		}
	}

	bySticker := make(map[string]int)
	var groups []stickerMatchGroup
	for _, raw := range selectedStates {
		stateID := strings.TrimSpace(raw)
		if stateID == "" {
			continue
		}
		stickerID := stateToSticker[stateID]
		if stickerID == "" {
			groups = append(groups, stickerMatchGroup{
				states: map[string]bool{stateID: true},
			})
			continue
		}
		if idx, ok := bySticker[stickerID]; ok {
			groups[idx].states[stateID] = true
			continue
		}
		bySticker[stickerID] = len(groups)
		groups = append(groups, stickerMatchGroup{
			stickerID: stickerID,
			states:    map[string]bool{stateID: true},
		})
	}
	return groups
}

func matchesStickers(t ygTask, groups []stickerMatchGroup) bool {
	if len(groups) == 0 {
		return true
	}
	// OR within a single sticker group, AND across different stickers.
	for _, g := range groups {
		if g.stickerID != "" {
			val := strings.TrimSpace(t.Stickers[g.stickerID])
			if isEmptyStickerValue(val) || !g.states[val] {
				return false
			}
			continue
		}
		matched := false
		for _, raw := range t.Stickers {
			val := strings.TrimSpace(raw)
			if !isEmptyStickerValue(val) && g.states[val] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func matchesDeadline(t ygTask, mode string, now time.Time) bool {
	switch normalizedDeadline(mode) {
	case deadlineAny:
		return true
	case deadlineNone:
		if t.Deadline == nil || t.Deadline.Deadline <= 0 {
			return true
		}
		return ygTimestamp(t.Deadline.Deadline).IsZero()
	case deadlineOverdue:
		return isTaskOverdue(t, now)
	case deadlineWeek:
		if t.Deadline == nil || t.Deadline.Deadline <= 0 {
			return false
		}
		due := ygTimestamp(t.Deadline.Deadline)
		if due.IsZero() {
			return false
		}
		// Includes overdue tasks and tasks due exactly 7 days from now.
		return !due.After(now.Add(weekDuration))
	default:
		return true
	}
}

func matchesText(t ygTask, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	if strings.Contains(strings.ToLower(t.Title), needleLower) {
		return true
	}
	if strings.Contains(strings.ToLower(t.IDTaskProject), needleLower) {
		return true
	}
	if strings.Contains(strings.ToLower(t.IDTaskCommon), needleLower) {
		return true
	}
	return false
}

func matchesAssignees(t ygTask, resolvedAssignees []string) bool {
	if len(resolvedAssignees) == 0 {
		return true
	}
	for _, want := range resolvedAssignees {
		if slices.Contains(t.Assigned, want) {
			return true
		}
	}
	return false
}

func matchesBoardFilter(t ygTask, f boardFilter, resolvedAssignees []string, stickerGroups []stickerMatchGroup, now time.Time) bool {
	if t.Deleted || t.Archived {
		return false
	}
	if f.HideCompleted && t.Completed {
		return false
	}
	if !matchesAssignees(t, resolvedAssignees) {
		return false
	}
	if !matchesStickers(t, stickerGroups) {
		return false
	}
	if !matchesDeadline(t, f.Deadline, now) {
		return false
	}
	if !matchesText(t, strings.ToLower(strings.TrimSpace(f.Text))) {
		return false
	}
	return true
}

func filterArgsMap(f boardFilter, includeIdentity bool) map[string]any {
	args := map[string]any{
		"columns":       normalizeStringList(f.Columns),
		"assignees":     normalizeStringList(f.Assignees),
		"stickers":      normalizeStringList(f.Stickers),
		"hideCompleted": f.HideCompleted,
		"deadline":      normalizedDeadline(f.Deadline),
		"text":          f.Text,
	}
	if includeIdentity {
		args["id"] = f.ID
		args["name"] = f.Name
	}
	return args
}

func buildBoardFiltersPayload(active boardFilter, store filterStore) map[string]any {
	items := make([]map[string]any, 0, len(store.Filters)+1)
	items = append(items, map[string]any{
		"id":     filterIDAll,
		"title":  "All",
		"active": active.ID == filterIDAll,
		"args":   map[string]any{"filter": filterIDAll},
	})
	for _, f := range store.Filters {
		items = append(items, map[string]any{
			"id":     f.ID,
			"title":  f.Name,
			"active": active.ID == f.ID,
			"args":   map[string]any{"filter": f.ID},
			"edit": map[string]any{
				"tool":  "save_filter",
				"group": "lifecycle",
				"args":  filterArgsMap(f, true),
			},
			"delete": map[string]any{
				"tool":  "delete_filter",
				"group": "lifecycle",
				"args":  map[string]any{"id": f.ID},
			},
		})
	}
	return map[string]any{
		"items": items,
		"save": map[string]any{
			"tool":  "save_filter",
			"group": "lifecycle",
			"args":  filterArgsMap(active, false),
		},
	}
}

func oneOfOption(val, title string) map[string]any {
	if strings.TrimSpace(title) == "" {
		title = val
	}
	return map[string]any{"const": val, "title": title}
}

func arrayOfOneOfProp(title, desc string, opts []map[string]any) map[string]any {
	items := map[string]any{"type": "string"}
	if len(opts) > 0 {
		items["oneOf"] = opts
	}
	return map[string]any{
		"type":        "array",
		"title":       title,
		"description": desc,
		"items":       items,
	}
}

func saveFilterSchemaWithOptions(colOpts, assigneeOpts, stickerOpts []map[string]any) map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"name"},
		"properties": map[string]any{
			"id": map[string]any{
				"type":        "string",
				"title":       "Filter ID",
				"description": "Existing filter ID to update; omit to create a new filter",
				"readOnly":    true,
			},
			"name": map[string]any{
				"type":        "string",
				"title":       "Name",
				"description": "Filter name shown in the board pill bar (up to 40 characters)",
				"minLength":   1,
				"maxLength":   maxFilterNameRunes,
			},
			"columns":       arrayOfOneOfProp("Columns", "Board columns to show; leave empty for all columns", colOpts),
			"assignees":     arrayOfOneOfProp("Assignees", "Task assignees; leave empty for any assignee", assigneeOpts),
			"stickers":      arrayOfOneOfProp("Stickers", "Sticker states (OR within one sticker, AND across different stickers)", stickerOpts),
			"hideCompleted": map[string]any{"type": "boolean", "title": "Hide completed", "description": "Hide tasks marked completed"},
			"deadline": map[string]any{
				"type":        "string",
				"title":       "Deadline",
				"description": "Filter tasks by deadline",
				"oneOf": []map[string]any{
					{"const": deadlineAny, "title": "Any"},
					{"const": deadlineOverdue, "title": "Overdue"},
					{"const": deadlineWeek, "title": "Next 7 days"},
					{"const": deadlineNone, "title": "No deadline"},
				},
			},
			"text": map[string]any{
				"type":        "string",
				"title":       "Text",
				"description": "Case-insensitive substring in task title or key",
			},
		},
	}
}

func saveFilterBaseSchema() map[string]any {
	return saveFilterSchemaWithOptions(
		nil,
		[]map[string]any{oneOfOption("me", "Me")},
		nil,
	)
}

func (p *yougilePlugin) saveFilterSchema(_ context.Context) map[string]any {
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	cols := p.cachedColumnsOnly(boardID)
	users := p.cachedUsersOnly()
	viewer := p.cachedViewerOnly()
	stickers := p.cachedStickersOnly(boardID)
	store := p.loadFilterStore()

	colOpts := make([]map[string]any, 0, len(cols))
	colSeen := make(map[string]bool, len(cols))
	colTitleCounts := make(map[string]int, len(cols))
	for _, col := range cols {
		colTitleCounts[columnTitle(col)]++
	}
	for _, col := range cols {
		title := columnTitle(col)
		if colTitleCounts[title] > 1 {
			title = fmt.Sprintf("%s [%s]", title, col.ID)
		}
		colOpts = append(colOpts, oneOfOption(col.ID, title))
		colSeen[col.ID] = true
	}
	for _, f := range store.Filters {
		for _, id := range f.Columns {
			if id != "" && !colSeen[id] {
				colOpts = append(colOpts, oneOfOption(id, id))
				colSeen[id] = true
			}
		}
	}

	assigneeOpts := []map[string]any{oneOfOption("me", "Me")}
	assigneeSeen := map[string]bool{"me": true}
	viewerID := ""
	if viewer != nil {
		viewerID = strings.TrimSpace(viewer.ID)
	}
	type userEntry struct {
		id    string
		title string
	}
	userEntries := make([]userEntry, 0, len(users))
	for id, u := range users {
		if id == "" || (viewerID != "" && id == viewerID) {
			continue
		}
		title := strings.TrimSpace(u.RealName)
		if title == "" {
			if email := strings.TrimSpace(u.Email); email != "" {
				if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
					title = local
				} else {
					title = email
				}
			} else {
				title = id
			}
		}
		userEntries = append(userEntries, userEntry{id: id, title: title})
	}
	slices.SortFunc(userEntries, func(a, b userEntry) int {
		if c := strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title)); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	for _, ue := range userEntries {
		assigneeOpts = append(assigneeOpts, oneOfOption(ue.id, ue.title))
		assigneeSeen[ue.id] = true
	}
	for _, f := range store.Filters {
		for _, id := range f.Assignees {
			if id == "" || assigneeSeen[id] || (viewerID != "" && id == viewerID) {
				continue
			}
			title := id
			if u, ok := users[id]; ok {
				if name := strings.TrimSpace(u.RealName); name != "" {
					title = name
				} else if email := strings.TrimSpace(u.Email); email != "" {
					if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
						title = local
					} else {
						title = email
					}
				}
			}
			assigneeOpts = append(assigneeOpts, oneOfOption(id, title))
			assigneeSeen[id] = true
		}
	}

	type stickerEntry struct {
		id     string
		name   string
		states []struct {
			id   string
			name string
		}
	}
	stickerEntries := make([]stickerEntry, 0, len(stickers))
	for sid, meta := range stickers {
		entry := stickerEntry{id: sid, name: strings.TrimSpace(meta.Name)}
		for stateID, sm := range meta.States {
			if stateID == "" {
				continue
			}
			entry.states = append(entry.states, struct {
				id   string
				name string
			}{id: stateID, name: strings.TrimSpace(sm.Name)})
		}
		slices.SortFunc(entry.states, func(a, b struct {
			id   string
			name string
		}) int {
			if c := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)); c != 0 {
				return c
			}
			return strings.Compare(a.id, b.id)
		})
		stickerEntries = append(stickerEntries, entry)
	}
	slices.SortFunc(stickerEntries, func(a, b stickerEntry) int {
		if c := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	var stickerOpts []map[string]any
	stickerSeen := make(map[string]bool)
	for _, se := range stickerEntries {
		for _, st := range se.states {
			if stickerSeen[st.id] {
				continue
			}
			title := st.name
			if title == "" {
				title = st.id
			}
			if se.name != "" {
				title = se.name + ": " + title
			}
			stickerOpts = append(stickerOpts, oneOfOption(st.id, title))
			stickerSeen[st.id] = true
		}
	}
	for _, f := range store.Filters {
		for _, id := range f.Stickers {
			if id != "" && !stickerSeen[id] {
				stickerOpts = append(stickerOpts, oneOfOption(id, id))
				stickerSeen[id] = true
			}
		}
	}

	return saveFilterSchemaWithOptions(colOpts, assigneeOpts, stickerOpts)
}

func (p *yougilePlugin) actionSaveFilter(_ context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		ID            string    `json:"id"`
		Name          string    `json:"name"`
		Columns       []string  `json:"columns"`
		Assignees     *[]string `json:"assignees"`
		Stickers      []string  `json:"stickers"`
		HideCompleted bool      `json:"hideCompleted"`
		Deadline      string    `json:"deadline"`
		Text          string    `json:"text"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if utf8.RuneCountInString(name) > maxFilterNameRunes {
		return nil, fmt.Errorf("name must be at most %d characters", maxFilterNameRunes)
	}
	deadline := strings.TrimSpace(args.Deadline)
	if deadline == "" {
		deadline = deadlineAny
	}
	if !isValidDeadline(deadline) {
		return nil, fmt.Errorf("invalid deadline %q (expected any, overdue, week, or none)", deadline)
	}
	assignees := []string{"me"}
	if args.Assignees != nil {
		assignees = normalizeStringList(*args.Assignees)
	}

	idRaw := strings.TrimSpace(args.ID)
	if idRaw == filterIDAll {
		return nil, fmt.Errorf("built-in filter %q cannot be modified", filterIDAll)
	}

	p.filterMu.Lock()
	defer p.filterMu.Unlock()
	store := p.loadFilterStoreLocked()

	var saved boardFilter
	created := false
	if idRaw != "" {
		id, err := validateID("id", idRaw)
		if err != nil {
			return nil, err
		}
		idx := slices.IndexFunc(store.Filters, func(f boardFilter) bool { return f.ID == id })
		if idx < 0 {
			return nil, fmt.Errorf("filter %q not found", id)
		}
		saved = boardFilter{
			ID:            id,
			Name:          name,
			Columns:       normalizeStringList(args.Columns),
			Assignees:     assignees,
			Stickers:      normalizeStringList(args.Stickers),
			HideCompleted: args.HideCompleted,
			Deadline:      deadline,
			Text:          args.Text,
		}
		store.Filters[idx] = saved
	} else {
		if len(store.Filters) >= maxSavedFilters {
			return nil, fmt.Errorf("maximum of %d saved filters reached", maxSavedFilters)
		}
		id, err := generateFilterID(store.Filters)
		if err != nil {
			return nil, err
		}
		saved = boardFilter{
			ID:            id,
			Name:          name,
			Columns:       normalizeStringList(args.Columns),
			Assignees:     assignees,
			Stickers:      normalizeStringList(args.Stickers),
			HideCompleted: args.HideCompleted,
			Deadline:      deadline,
			Text:          args.Text,
		}
		store.Filters = append(store.Filters, saved)
		created = true
	}
	store.Active = saved.ID
	if err := p.saveFilterStoreLocked(store); err != nil {
		return nil, fmt.Errorf("save filters: %w", err)
	}

	msg := fmt.Sprintf("updated filter %q", saved.Name)
	if created {
		msg = fmt.Sprintf("saved filter %q", saved.Name)
	}
	return sdk.StructuredResult(msg, map[string]any{
		"ok":       true,
		"message":  msg,
		"filterId": saved.ID,
	}), nil
}

func (p *yougilePlugin) actionDeleteFilter(_ context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	idRaw := strings.TrimSpace(args.ID)
	if idRaw == "" {
		return nil, fmt.Errorf("id is required")
	}
	if idRaw == filterIDAll {
		return nil, fmt.Errorf("built-in filter %q cannot be deleted", filterIDAll)
	}
	id, err := validateID("id", idRaw)
	if err != nil {
		return nil, err
	}

	p.filterMu.Lock()
	defer p.filterMu.Unlock()
	store := p.loadFilterStoreLocked()

	idx := slices.IndexFunc(store.Filters, func(f boardFilter) bool { return f.ID == id })
	if idx < 0 {
		return nil, fmt.Errorf("filter %q not found", id)
	}
	deletedName := store.Filters[idx].Name
	store.Filters = slices.Delete(store.Filters, idx, idx+1)
	if store.Active == id {
		store.Active = filterIDAll
	}
	if err := p.saveFilterStoreLocked(store); err != nil {
		return nil, fmt.Errorf("save filters: %w", err)
	}

	msg := fmt.Sprintf("deleted filter %q", deletedName)
	return sdk.StructuredResult(msg, map[string]any{
		"ok":       true,
		"message":  msg,
		"filterId": id,
	}), nil
}
