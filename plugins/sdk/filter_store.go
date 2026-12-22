package sdk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// FilterFileName is the store of view filters inside AACP_PLUGIN_STATE_DIR.
	FilterFileName = "filters.json"
	// FilterFileVersion is the layout FilterStore writes.
	FilterFileVersion = 2

	MaxSavedFilters    = 20
	MaxFilterNameRunes = 40
	MaxRecentFilters   = 10

	// SaveFilterToolName and DeleteFilterToolName are the actions the panel
	// calls from the saved filters row; a plugin with a filter block declares
	// both in its manifest.
	SaveFilterToolName   = "save_filter"
	DeleteFilterToolName = "delete_filter"
)

// FilterFile is filters.json: per view id, the active filter, saved filters,
// and recent searches. One file per instance, so the phone and the desk share
// what is active.
type FilterFile struct {
	Version int                         `json:"version"`
	Views   map[string]*FilterViewState `json:"views"`
}

// FilterViewState is the stored filter state of one view.
type FilterViewState struct {
	Active *ActiveFilter `json:"active,omitempty"`
	Saved  []SavedFilter `json:"saved"`
	Recent []FilterSet   `json:"recent"`
}

// ActiveFilter is either a saved filter id or a token set. A view with none
// stored opens with its default built-in filter.
type ActiveFilter struct {
	Saved  string        `json:"saved,omitempty"`
	Tokens []FilterToken `json:"tokens,omitempty"`
	Text   string        `json:"text,omitempty"`
}

// SavedFilter is a named filter set. Built-in ones are declared by the plugin
// and never stored; the rest are the user's.
type SavedFilter struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Tokens []FilterToken `json:"tokens"`
	Text   string        `json:"text"`
}

// Set returns the filter set of f.
func (f SavedFilter) Set() FilterSet {
	return FilterSet{Tokens: f.Tokens, Text: f.Text}
}

// FilterView declares the filter of one list or board view: its fields and
// its built-in filters, the first of which is the default.
type FilterView struct {
	ID       string
	Fields   []FilterField
	Builtins []SavedFilter
}

func (v FilterView) builtin(id string) (SavedFilter, bool) {
	i := slices.IndexFunc(v.Builtins, func(f SavedFilter) bool { return f.ID == id })
	if i < 0 {
		return SavedFilter{}, false
	}
	return v.Builtins[i], true
}

func (v FilterView) defaultFilter() SavedFilter {
	if len(v.Builtins) == 0 {
		return SavedFilter{}
	}
	return v.Builtins[0]
}

func (v FilterView) lenient(set FilterSet) FilterSet {
	out, _ := normalizeFilter(v.Fields, set, false)
	return out
}

// FilterStore keeps view filters of one plugin instance in filters.json.
// Without AACP_PLUGIN_STATE_DIR it keeps them in memory.
type FilterStore struct {
	mu        sync.Mutex
	migrateV1 func(raw []byte) (*FilterFile, error)
	mem       *FilterFile
}

// NewFilterStore returns a store. migrateV1, when not nil, converts a version 1
// file the plugin wrote before filters were shared; the converted file
// replaces it on first read.
func NewFilterStore(migrateV1 func(raw []byte) (*FilterFile, error)) *FilterStore {
	return &FilterStore{migrateV1: migrateV1}
}

func emptyFilterFile() *FilterFile {
	return &FilterFile{Version: FilterFileVersion, Views: map[string]*FilterViewState{}}
}

func (f *FilterFile) view(id string) *FilterViewState {
	st := f.Views[id]
	if st == nil {
		st = &FilterViewState{Saved: []SavedFilter{}, Recent: []FilterSet{}}
		f.Views[id] = st
	}
	return st
}

// sanitizeFilterFile keeps what a broken or hand-edited file still holds
// usable: saved filters need an id and a name, ids are unique, names fit the
// cap, and the caps on counts hold.
func sanitizeFilterFile(f *FilterFile) *FilterFile {
	out := emptyFilterFile()
	for id, st := range f.Views {
		if st == nil || id == "" {
			continue
		}
		clean := out.view(id)
		clean.Active = st.Active
		seen := make(map[string]bool, len(st.Saved))
		for _, sf := range st.Saved {
			if len(clean.Saved) >= MaxSavedFilters {
				break
			}
			sf.ID = strings.TrimSpace(sf.ID)
			sf.Name = truncateName(sf.Name)
			if sf.ID == "" || sf.Name == "" || seen[sf.ID] {
				continue
			}
			seen[sf.ID] = true
			if sf.Tokens == nil {
				sf.Tokens = []FilterToken{}
			}
			clean.Saved = append(clean.Saved, sf)
		}
		for _, r := range st.Recent {
			if len(clean.Recent) >= MaxRecentFilters {
				break
			}
			if r.Tokens == nil {
				r.Tokens = []FilterToken{}
			}
			clean.Recent = append(clean.Recent, r)
		}
	}
	return out
}

func truncateName(name string) string {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > MaxFilterNameRunes {
		name = strings.TrimSpace(string([]rune(name)[:MaxFilterNameRunes]))
	}
	return name
}

func cloneFilterFile(f *FilterFile) *FilterFile {
	out := emptyFilterFile()
	for id, st := range f.Views {
		clone := out.view(id)
		if st.Active != nil {
			active := *st.Active
			active.Tokens = slices.Clone(active.Tokens)
			clone.Active = &active
		}
		for _, sf := range st.Saved {
			sf.Tokens = slices.Clone(sf.Tokens)
			clone.Saved = append(clone.Saved, sf)
		}
		for _, r := range st.Recent {
			r.Tokens = slices.Clone(r.Tokens)
			clone.Recent = append(clone.Recent, r)
		}
	}
	return out
}

// loadLocked reads the file on every call, as the process may outlive an edit
// of it. A missing, broken, or unknown-version file is an empty store: the
// view opens with its default filter instead of failing.
func (s *FilterStore) loadLocked() *FilterFile {
	path := StateFilePath(FilterFileName)
	if path == "" {
		if s.mem == nil {
			return emptyFilterFile()
		}
		return cloneFilterFile(s.mem)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return emptyFilterFile()
	}
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return emptyFilterFile()
	}
	switch {
	case head.Version == FilterFileVersion:
		var f FilterFile
		if json.Unmarshal(raw, &f) != nil {
			return emptyFilterFile()
		}
		return sanitizeFilterFile(&f)
	case head.Version == 1 && s.migrateV1 != nil:
		migrated, err := s.migrateV1(raw)
		if err != nil || migrated == nil {
			// The version 1 file stays as it was, so nothing is lost to a
			// conversion that could not read it.
			return emptyFilterFile()
		}
		f := sanitizeFilterFile(migrated)
		// A failed write leaves the version 1 file in place and the next read
		// converts it again, so the error changes nothing the caller can act on.
		_ = s.writeLocked(f)
		return f
	default:
		return emptyFilterFile()
	}
}

func (s *FilterStore) writeLocked(f *FilterFile) error {
	f.Version = FilterFileVersion
	path := StateFilePath(FilterFileName)
	if path == "" {
		s.mem = cloneFilterFile(f)
		return nil
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := WriteFileAtomic(path, ".filters-*.tmp", raw); err != nil {
		return fmt.Errorf("save filters: %w", err)
	}
	return nil
}

// AppliedFilter is the filter a view call runs with and what its response
// block shows.
type AppliedFilter struct {
	// Set is the normalized filter, with @me kept: see FilterSet.ResolveMe.
	Set    FilterSet
	view   FilterView
	active string
	saved  []SavedFilter
	recent []FilterSet
}

// Resolve picks the filter of a view call. A token set in arg becomes active
// and joins the recent searches; a saved id in arg becomes active (an id that
// no longer exists falls back to the default built-in); without arg the stored
// active filter applies, and with nothing stored the default built-in.
func (s *FilterStore) Resolve(view FilterView, arg *FilterArg) (*AppliedFilter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.loadLocked()
	st := f.view(view.ID)

	var set FilterSet
	activeID := ""
	switch {
	case arg == nil:
		set, activeID = activeSet(view, st)
	case strings.TrimSpace(arg.Saved) != "":
		if len(arg.Tokens) > 0 || strings.TrimSpace(arg.Text) != "" {
			return nil, badFilter("filter takes either saved or tokens and text")
		}
		sf, ok := findSaved(view, st, strings.TrimSpace(arg.Saved))
		if !ok {
			sf = view.defaultFilter()
		}
		set, activeID = view.lenient(sf.Set()), sf.ID
		st.Active = &ActiveFilter{Saved: sf.ID}
		if err := s.writeLocked(f); err != nil {
			return nil, err
		}
	default:
		var err error
		set, err = NormalizeFilter(view.Fields, FilterSet{Tokens: arg.Tokens, Text: arg.Text})
		if err != nil {
			return nil, err
		}
		st.Active = &ActiveFilter{Tokens: set.Tokens, Text: set.Text}
		st.Recent = pushRecent(view, st, set)
		if err := s.writeLocked(f); err != nil {
			return nil, err
		}
	}
	if activeID == "" {
		activeID = exactMatch(view, st, set)
	}
	return &AppliedFilter{
		Set:    set,
		view:   view,
		active: activeID,
		saved:  slices.Clone(st.Saved),
		recent: slices.Clone(st.Recent),
	}, nil
}

func activeSet(view FilterView, st *FilterViewState) (FilterSet, string) {
	if st.Active == nil {
		def := view.defaultFilter()
		return view.lenient(def.Set()), def.ID
	}
	if st.Active.Saved != "" {
		sf, ok := findSaved(view, st, st.Active.Saved)
		if !ok {
			sf = view.defaultFilter()
		}
		return view.lenient(sf.Set()), sf.ID
	}
	return view.lenient(FilterSet{Tokens: st.Active.Tokens, Text: st.Active.Text}), ""
}

func findSaved(view FilterView, st *FilterViewState, id string) (SavedFilter, bool) {
	if sf, ok := view.builtin(id); ok {
		return sf, true
	}
	i := slices.IndexFunc(st.Saved, func(f SavedFilter) bool { return f.ID == id })
	if i < 0 {
		return SavedFilter{}, false
	}
	return st.Saved[i], true
}

// allSaved lists built-in filters first, then the user's, skipping a stored
// filter that took a built-in id.
func allSaved(view FilterView, saved []SavedFilter) []SavedFilter {
	out := slices.Clone(view.Builtins)
	for _, sf := range saved {
		if _, isBuiltin := view.builtin(sf.ID); !isBuiltin {
			out = append(out, sf)
		}
	}
	return out
}

// exactMatch names the saved filter whose normalized set equals set. A pill
// lights up only on an exact match: a changed token means the screen shows
// something no saved filter describes.
func exactMatch(view FilterView, st *FilterViewState, set FilterSet) string {
	for _, sf := range allSaved(view, st.Saved) {
		if view.lenient(sf.Set()).Equal(set) {
			return sf.ID
		}
	}
	return ""
}

func pushRecent(view FilterView, st *FilterViewState, set FilterSet) []FilterSet {
	if set.Empty() || exactMatch(view, st, set) != "" {
		return st.Recent
	}
	out := []FilterSet{set}
	for _, r := range st.Recent {
		if len(out) >= MaxRecentFilters {
			break
		}
		if !view.lenient(r).Equal(set) {
			out = append(out, r)
		}
	}
	return out
}

// Block builds the "filter" block of the view response. label names values of
// suggest fields; special values and enum options are named here.
func (a *AppliedFilter) Block(label FilterLabeler) FilterBlock {
	fields := a.view.Fields
	if fields == nil {
		fields = []FilterField{}
	}
	block := FilterBlock{
		Fields: fields,
		Tokens: labelTokens(fields, a.Set.Tokens, label),
		Text:   a.Set.Text,
		Saved:  []FilterBlockSaved{},
		Recent: []FilterBlockRecent{},
	}
	var savedSets []FilterSet
	for _, sf := range allSaved(a.view, a.saved) {
		_, builtin := a.view.builtin(sf.ID)
		set := a.view.lenient(sf.Set())
		savedSets = append(savedSets, set)
		block.Saved = append(block.Saved, FilterBlockSaved{
			ID:      sf.ID,
			Title:   sf.Name,
			Builtin: builtin,
			Active:  sf.ID == a.active,
			Tokens:  labelTokens(fields, set.Tokens, label),
			Text:    set.Text,
		})
	}
	var shown []FilterSet
	for _, r := range a.recent {
		if len(shown) >= MaxRecentFilters {
			break
		}
		set := a.view.lenient(r)
		same := func(other FilterSet) bool { return other.Equal(set) }
		if set.Empty() || slices.ContainsFunc(savedSets, same) || slices.ContainsFunc(shown, same) {
			continue
		}
		shown = append(shown, set)
		block.Recent = append(block.Recent, FilterBlockRecent{
			Tokens: labelTokens(fields, set.Tokens, label),
			Text:   set.Text,
		})
	}
	return block
}

// FilterViewFunc resolves a view id named in a save or delete call to its
// filter declaration; an id the plugin does not filter is an error.
type FilterViewFunc func(ctx context.Context, viewID string) (FilterView, error)

type filterActionResult struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
	FilterID string `json:"filterId"`
}

// SaveFilterTool is the save_filter action: it creates a saved filter, or
// renames and refills one given its id, and makes it active.
func (s *FilterStore) SaveFilterTool(resolve FilterViewFunc) Tool {
	return Tool{
		Name:        SaveFilterToolName,
		Title:       "Save view filter",
		Description: "Creates a saved filter of a view, or changes the saved filter given by id, and makes it active.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"view", "name"},
			"properties": map[string]any{
				"view":   map[string]any{"type": "string", "title": "View", "description": "Id of the view the filter belongs to"},
				"id":     map[string]any{"type": "string", "title": "Filter ID", "description": "Saved filter to change; omit to create one"},
				"name":   map[string]any{"type": "string", "title": "Name", "minLength": 1, "maxLength": MaxFilterNameRunes},
				"tokens": filterTokensSchema(),
				"text":   map[string]any{"type": "string", "title": "Text", "description": "Free text searched in titles and keys"},
			},
		},
		Call: func(ctx context.Context, raw json.RawMessage) (*CallResult, error) {
			var args struct {
				View   string        `json:"view"`
				ID     string        `json:"id"`
				Name   string        `json:"name"`
				Tokens []FilterToken `json:"tokens"`
				Text   string        `json:"text"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
			view, err := resolve(ctx, strings.TrimSpace(args.View))
			if err != nil {
				return nil, err
			}
			name := strings.TrimSpace(args.Name)
			if name == "" {
				return nil, errors.New("name is required")
			}
			if utf8.RuneCountInString(name) > MaxFilterNameRunes {
				return nil, fmt.Errorf("name must be at most %d characters", MaxFilterNameRunes)
			}
			set, err := NormalizeFilter(view.Fields, FilterSet{Tokens: args.Tokens, Text: args.Text})
			if err != nil {
				return nil, err
			}
			id := strings.TrimSpace(args.ID)
			if _, isBuiltin := view.builtin(id); isBuiltin {
				return nil, fmt.Errorf("built-in filter %q cannot be changed", id)
			}

			s.mu.Lock()
			defer s.mu.Unlock()
			f := s.loadLocked()
			st := f.view(view.ID)
			saved := SavedFilter{ID: id, Name: name, Tokens: set.Tokens, Text: set.Text}
			msg := fmt.Sprintf("updated filter %q", name)
			if id != "" {
				i := slices.IndexFunc(st.Saved, func(sf SavedFilter) bool { return sf.ID == id })
				if i < 0 {
					return nil, fmt.Errorf("filter %q not found", id)
				}
				st.Saved[i] = saved
			} else {
				if len(st.Saved) >= MaxSavedFilters {
					return nil, fmt.Errorf("maximum of %d saved filters reached", MaxSavedFilters)
				}
				if saved.ID, err = newFilterID(view, st); err != nil {
					return nil, err
				}
				st.Saved = append(st.Saved, saved)
				msg = fmt.Sprintf("saved filter %q", name)
			}
			st.Active = &ActiveFilter{Saved: saved.ID}
			if err := s.writeLocked(f); err != nil {
				return nil, err
			}
			return StructuredResult(msg, filterActionResult{OK: true, Message: msg, FilterID: saved.ID}), nil
		},
	}
}

// DeleteFilterTool is the delete_filter action. Deleting the active filter
// makes the default built-in active.
func (s *FilterStore) DeleteFilterTool(resolve FilterViewFunc) Tool {
	destructive := true
	return Tool{
		Name:        DeleteFilterToolName,
		Title:       "Delete view filter",
		Description: "Deletes a saved filter of a view; built-in filters cannot be deleted.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"view", "id"},
			"properties": map[string]any{
				"view": map[string]any{"type": "string", "title": "View", "description": "Id of the view the filter belongs to"},
				"id":   map[string]any{"type": "string", "title": "Filter ID", "description": "Saved filter to delete"},
			},
		},
		Destructive: &destructive,
		Call: func(ctx context.Context, raw json.RawMessage) (*CallResult, error) {
			var args struct {
				View string `json:"view"`
				ID   string `json:"id"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
			view, err := resolve(ctx, strings.TrimSpace(args.View))
			if err != nil {
				return nil, err
			}
			id := strings.TrimSpace(args.ID)
			if id == "" {
				return nil, errors.New("id is required")
			}
			if _, isBuiltin := view.builtin(id); isBuiltin {
				return nil, fmt.Errorf("built-in filter %q cannot be deleted", id)
			}

			s.mu.Lock()
			defer s.mu.Unlock()
			f := s.loadLocked()
			st := f.view(view.ID)
			i := slices.IndexFunc(st.Saved, func(sf SavedFilter) bool { return sf.ID == id })
			if i < 0 {
				return nil, fmt.Errorf("filter %q not found", id)
			}
			name := st.Saved[i].Name
			st.Saved = slices.Delete(st.Saved, i, i+1)
			if st.Active != nil && st.Active.Saved == id {
				st.Active = nil
			}
			if err := s.writeLocked(f); err != nil {
				return nil, err
			}
			msg := fmt.Sprintf("deleted filter %q", name)
			return StructuredResult(msg, filterActionResult{OK: true, Message: msg, FilterID: id}), nil
		},
	}
}

func newFilterID(view FilterView, st *FilterViewState) (string, error) {
	var buf [4]byte
	for range 32 {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("generate filter id: %w", err)
		}
		id := "f_" + hex.EncodeToString(buf[:])
		if _, taken := findSaved(view, st, id); !taken {
			return id, nil
		}
	}
	return "", errors.New("could not generate a unique filter id")
}
