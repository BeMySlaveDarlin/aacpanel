package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// FilterValuesTTL is how long a reference list behind value suggestions
	// (people, labels, branches, columns) is kept: typing in the value step
	// asks on every pause, and only the list itself costs a provider request.
	FilterValuesTTL = 10 * time.Minute
	// MaxFilterValues caps one suggestions answer.
	MaxFilterValues = 50
)

// FilterValuesArgs are the arguments the panel passes to a view's filter
// values tool.
type FilterValuesArgs struct {
	View  string `json:"view"`
	Field string `json:"field"`
	Query string `json:"query"`
}

// FilterValuesSchema is the inputSchema of a filter values tool.
func FilterValuesSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"view", "field"},
		"properties": map[string]any{
			"view":  map[string]any{"type": "string", "description": "Id of the view being filtered"},
			"field": map[string]any{"type": "string", "description": "Id of the filter field"},
			"query": map[string]any{"type": "string", "description": "Typed text; empty lists the first values"},
		},
	}
}

// ParseFilterValuesArgs decodes and trims the arguments of a filter values tool.
func ParseFilterValuesArgs(raw json.RawMessage) (FilterValuesArgs, error) {
	var args FilterValuesArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return FilterValuesArgs{}, fmt.Errorf("invalid arguments: %w", err)
	}
	args.View = strings.TrimSpace(args.View)
	args.Field = strings.TrimSpace(args.Field)
	args.Query = strings.TrimSpace(args.Query)
	return args, nil
}

// FindFilterField returns the field with id among fields, or ErrBadFilter.
func FindFilterField(fields []FilterField, id string) (FilterField, error) {
	i := slices.IndexFunc(fields, func(f FilterField) bool { return f.ID == id })
	if i < 0 {
		return FilterField{}, badFilter("unknown field %q", id)
	}
	return fields[i], nil
}

// FilterValueCache keeps the reference lists behind value suggestions for
// FilterValuesTTL, one per key, so a query filters a list in memory and the
// provider is asked only for the list.
type FilterValueCache struct {
	cache *Cache
}

// NewFilterValueCache returns an empty cache.
func NewFilterValueCache() *FilterValueCache {
	return &FilterValueCache{cache: NewCache(FilterValuesTTL)}
}

// Options returns the list under key, calling load when it is missing or
// expired. A failed load is not kept, so the next pause asks again.
func (c *FilterValueCache) Options(ctx context.Context, key string, load func(context.Context) ([]Option, error)) ([]Option, error) {
	if cached, ok := c.cache.Get(key); ok {
		return cached.([]Option), nil
	}
	opts, err := load(ctx)
	if err != nil {
		return nil, err
	}
	c.cache.Set(key, opts)
	return opts, nil
}

// FilterValuesResult answers a filter values tool: @me first where the field
// takes it, then the options whose label, value, or hint contains query,
// ignoring case, up to MaxFilterValues.
func FilterValuesResult(field FilterField, options []Option, query string) *CallResult {
	q := strings.ToLower(strings.TrimSpace(query))
	picked := make([]Option, 0, min(MaxFilterValues, len(options)+1))
	if slices.Contains(field.Special, FilterMe) && strings.Contains("me", q) {
		picked = append(picked, Option{Value: FilterMe, Label: "me"})
	}
	for _, o := range options {
		if len(picked) >= MaxFilterValues {
			break
		}
		if q == "" || strings.Contains(strings.ToLower(o.Label), q) ||
			strings.Contains(strings.ToLower(o.Value), q) || strings.Contains(strings.ToLower(o.Hint), q) {
			picked = append(picked, o)
		}
	}
	return BuildOptionsResult(nil, nil, picked, "")
}
