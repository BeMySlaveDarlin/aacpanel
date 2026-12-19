package sdk

import "slices"

// MaxOptions matches the host options.schema.json array ceiling.
const MaxOptions = 1000

// Option describes one dynamic setting option returned by an x-options tool.
type Option struct {
	Value       string
	Label       string
	Group       string
	Hint        string
	Suggested   bool
	Unavailable bool
}

// Map converts an Option to the options.schema.json object shape, clamping
// every string field to the host schema limits.
func (o Option) Map() map[string]any {
	label := o.Label
	if label == "" {
		label = o.Value
	}
	return map[string]any{
		"value":       TruncateRunes(o.Value, 512),
		"label":       TruncateRunes(label, 200),
		"group":       TruncateRunes(o.Group, 120),
		"hint":        TruncateRunes(o.Hint, 300),
		"suggested":   o.Suggested,
		"unavailable": o.Unavailable,
	}
}

// BuildOptionsResult concatenates suggested, unavailable, and remaining options
// with unique values up to MaxOptions, returning an options.schema.json CallResult.
func BuildOptionsResult(suggested, unavailable, other []Option, note string) *CallResult {
	seen := make(map[string]bool)
	options := make([]map[string]any, 0, min(MaxOptions, len(suggested)+len(unavailable)+len(other)))
	appendGroup := func(list []Option) {
		for _, opt := range list {
			if len(options) >= MaxOptions {
				return
			}
			if opt.Value == "" || seen[opt.Value] {
				continue
			}
			seen[opt.Value] = true
			options = append(options, opt.Map())
		}
	}
	appendGroup(suggested)
	appendGroup(unavailable)
	appendGroup(other)
	note = TruncateRunes(note, 500)
	return StructuredResult(note, map[string]any{
		"options": options,
		"note":    note,
	})
}

// AppendUniqueSorted appends non-empty unique strings to dst and sorts it.
func AppendUniqueSorted(dst []string, items ...string) []string {
	for _, it := range items {
		if it != "" && !slices.Contains(dst, it) {
			dst = append(dst, it)
		}
	}
	slices.Sort(dst)
	return dst
}
