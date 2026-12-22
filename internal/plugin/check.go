package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// CheckStatus reports the outcome of one plugin check step.
type CheckStatus string

const (
	CheckOK   CheckStatus = "ok"
	CheckSkip CheckStatus = "skip"
	CheckFail CheckStatus = "fail"
)

// CheckStep records one line of a plugin check report.
type CheckStep struct {
	Name   string
	Status CheckStatus
	Detail string
}

// CheckReport aggregates every step executed by Check.
type CheckReport struct {
	Dir    string
	ID     string
	Hash   string
	Steps  []CheckStep
	Passed bool
}

// CheckOptions configures Check.
type CheckOptions struct {
	Timeout time.Duration
}

func (r *CheckReport) add(name string, status CheckStatus, detail string) {
	r.Steps = append(r.Steps, CheckStep{Name: name, Status: status, Detail: detail})
}

func (r *CheckReport) finalize() *CheckReport {
	r.Passed = true
	for _, s := range r.Steps {
		if s.Status == CheckFail {
			r.Passed = false
			break
		}
	}
	return r
}

// WriteText prints a human-readable line-by-line summary of the check report.
func (r *CheckReport) WriteText(w io.Writer) {
	var okCount, skipCount, failCount int
	for _, s := range r.Steps {
		label := "OK  "
		switch s.Status {
		case CheckSkip:
			label = "SKIP"
			skipCount++
		case CheckFail:
			label = "FAIL"
			failCount++
		default:
			okCount++
		}
		if s.Detail != "" {
			fmt.Fprintf(w, "%s  %-16s %s\n", label, s.Name, s.Detail)
		} else {
			fmt.Fprintf(w, "%s  %s\n", label, s.Name)
		}
	}
	verdict := "PASS"
	if !r.Passed {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "%s (%d ok, %d skipped, %d failed)\n", verdict, okCount, skipCount, failCount)
}

// Check validates a plugin directory's manifest, computes its content hash,
// starts its stdio MCP server, reconciles tools/list against the manifest,
// invokes every view (and chip/events) tool without required arguments, and
// checks pages declared in the manifest.
func Check(ctx context.Context, dir string, opts CheckOptions) *CheckReport {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	report := &CheckReport{Dir: dir}

	m, err := LoadManifest(dir)
	if err != nil {
		report.add("manifest", CheckFail, err.Error())
		return report.finalize()
	}
	report.ID = m.ID
	report.add("manifest", CheckOK, fmt.Sprintf("%s %s (apiVersion %d)", m.ID, m.Version, m.APIVersion))

	hash, err := HashDir(dir)
	if err != nil {
		report.add("hash", CheckFail, err.Error())
		return report.finalize()
	}
	report.Hash = hash
	report.add("hash", CheckOK, hash)

	client, err := Start(ctx, ClientOptions{
		Dir:            dir,
		Command:        m.Server.Command,
		RequestTimeout: timeout,
	})
	if err != nil {
		report.add("server", CheckFail, err.Error())
		return report.finalize()
	}
	defer client.Close()

	initRes, err := client.Initialize(ctx)
	if err != nil {
		report.add("server", CheckFail, err.Error())
		return report.finalize()
	}
	report.add("server", CheckOK, fmt.Sprintf("protocol %s", initRes.ProtocolVersion))

	tools, err := client.ListTools(ctx)
	if err != nil {
		report.add("tools", CheckFail, err.Error())
		return report.finalize()
	}
	toolByName := make(map[string]MCPTool, len(tools))
	for _, t := range tools {
		if _, exists := toolByName[t.Name]; !exists {
			toolByName[t.Name] = t
		}
	}
	if err := ReconcileTools(m, tools); err != nil {
		report.add("tools", CheckFail, err.Error())
	} else {
		report.add("tools", CheckOK, fmt.Sprintf("%d tools match manifest", len(tools)))
	}

	if m.Chip != nil {
		checkViewCall(ctx, client, report, m, "chip", m.Chip.Tool, KindChip, toolByName)
	}
	for _, v := range m.Views {
		checkViewCall(ctx, client, report, m, "view:"+v.ID, v.Tool, v.Kind, toolByName)
	}
	for _, p := range m.Pages {
		stepName := "page:" + p.ID
		res, err := client.ReadResource(ctx, p.Resource)
		if err != nil {
			report.add(stepName, CheckFail, err.Error())
			continue
		}
		hasBody := false
		for _, c := range res.Contents {
			if c.Text != "" || c.Blob != "" {
				hasBody = true
				break
			}
		}
		if !hasBody {
			report.add(stepName, CheckFail, fmt.Sprintf("resource %q returned empty contents", p.Resource))
			continue
		}
		report.add(stepName, CheckOK, p.Resource)
	}
	if m.Poll != nil {
		checkEventsCall(ctx, client, report, m, toolByName)
	}

	return report.finalize()
}

func checkViewCall(ctx context.Context, client *Client, report *CheckReport, m *Manifest, stepName, toolName, kindName string, tools map[string]MCPTool) {
	tool, ok := tools[toolName]
	if !ok {
		report.add(stepName, CheckSkip, fmt.Sprintf("tool %q not advertised", toolName))
		return
	}
	if req := ToolRequiredArgs(tool); len(req) > 0 {
		report.add(stepName, CheckSkip, fmt.Sprintf("requires arguments: %s", strings.Join(req, ", ")))
		return
	}
	res, err := client.CallTool(ctx, toolName, nil)
	if err != nil {
		report.add(stepName, CheckFail, err.Error())
		return
	}
	if res.IsError {
		report.add(stepName, CheckFail, fmt.Sprintf("tool %q returned isError: true: %s", toolName, firstContentText(res)))
		return
	}
	if len(res.StructuredContent) == 0 {
		report.add(stepName, CheckFail, fmt.Sprintf("tool %q returned no structuredContent", toolName))
		return
	}
	if err := ValidateView(kindName, res.StructuredContent); err != nil {
		report.add(stepName, CheckFail, err.Error())
		return
	}
	if err := checkViewCrossRefs(m, kindName, res.StructuredContent); err != nil {
		report.add(stepName, CheckFail, err.Error())
		return
	}
	report.add(stepName, CheckOK, kindName)
}

func checkEventsCall(ctx context.Context, client *Client, report *CheckReport, m *Manifest, tools map[string]MCPTool) {
	toolName := m.PollTool()
	tool, ok := tools[toolName]
	if !ok {
		report.add("events", CheckSkip, fmt.Sprintf("tool %q not advertised", toolName))
		return
	}
	if req := ToolRequiredArgs(tool); len(req) > 0 {
		report.add("events", CheckSkip, fmt.Sprintf("requires arguments: %s", strings.Join(req, ", ")))
		return
	}
	res, err := client.CallTool(ctx, toolName, nil)
	if err != nil {
		report.add("events", CheckFail, err.Error())
		return
	}
	if res.IsError {
		report.add("events", CheckFail, fmt.Sprintf("tool %q returned isError: true: %s", toolName, firstContentText(res)))
		return
	}
	if len(res.StructuredContent) == 0 {
		report.add("events", CheckFail, fmt.Sprintf("tool %q returned no structuredContent", toolName))
		return
	}
	if err := ValidateEvents(res.StructuredContent); err != nil {
		report.add("events", CheckFail, err.Error())
		return
	}
	var payload struct {
		Events []struct {
			Event string `json:"event"`
		} `json:"events"`
	}
	if err := json.Unmarshal(res.StructuredContent, &payload); err != nil {
		report.add("events", CheckFail, err.Error())
		return
	}
	for i, ev := range payload.Events {
		if !m.HasEvent(ev.Event) {
			report.add("events", CheckFail, fmt.Sprintf("events[%d].event: unknown event %q not declared in manifest", i, ev.Event))
			return
		}
	}
	report.add("events", CheckOK, fmt.Sprintf("%d events", len(payload.Events)))
}

// ValidateViewForManifest validates a view or chip structuredContent payload
// against the view kind schema and verifies all icon, view and action
// references exist in m.
func ValidateViewForManifest(m *Manifest, kindName string, raw json.RawMessage) error {
	if err := ValidateView(kindName, raw); err != nil {
		return err
	}
	if m == nil {
		return nil
	}
	return checkViewCrossRefs(m, kindName, raw)
}

func checkViewCrossRefs(m *Manifest, kindName string, raw json.RawMessage) error {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	var errs []FieldError
	checkAction := func(path string, v any) {
		obj, ok := v.(map[string]any)
		if !ok {
			return
		}
		tool, _ := obj["tool"].(string)
		if tool != "" && !m.HasAction(tool) {
			errs = append(errs, FieldError{Path: path + ".tool", Message: fmt.Sprintf("references undeclared action %q", tool)})
		}
	}
	checkActions := func(path string, v any) {
		list, ok := v.([]any)
		if !ok {
			return
		}
		for i, item := range list {
			checkAction(fmt.Sprintf("%s[%d]", path, i), item)
		}
	}
	// The panel saves and deletes filters of a filter block through these two
	// actions by name, so a block without them offers buttons that fail.
	checkFilterActions := func() {
		if _, ok := body["filter"]; !ok {
			return
		}
		for _, tool := range []string{FilterSaveTool, FilterDeleteTool} {
			if !m.HasAction(tool) {
				errs = append(errs, FieldError{Path: "filter", Message: fmt.Sprintf("a filter block needs action %q declared", tool)})
			}
		}
	}
	switch kindName {
	case KindChip:
		if segs, ok := body["segments"].([]any); ok {
			for i, item := range segs {
				seg, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if icon, _ := seg["icon"].(string); icon != "" {
					if _, exists := m.Icons[icon]; !exists {
						errs = append(errs, FieldError{Path: fmt.Sprintf("segments[%d].icon", i), Message: fmt.Sprintf("icon %q is not declared in manifest icons", icon)})
					}
				}
				if viewID, _ := seg["view"].(string); viewID != "" {
					if _, exists := m.ViewByID(viewID); !exists {
						errs = append(errs, FieldError{Path: fmt.Sprintf("segments[%d].view", i), Message: fmt.Sprintf("view %q is not declared in manifest views", viewID)})
					}
				}
			}
		}
	case KindList:
		checkFilterActions()
		if items, ok := body["items"].([]any); ok {
			for i, item := range items {
				if row, ok := item.(map[string]any); ok {
					checkActions(fmt.Sprintf("items[%d].actions", i), row["actions"])
				}
			}
		}
	case KindCard:
		checkActions("actions", body["actions"])
		if threads, ok := body["threads"].([]any); ok {
			for i, item := range threads {
				if th, ok := item.(map[string]any); ok {
					checkAction(fmt.Sprintf("threads[%d].replyAction", i), th["replyAction"])
					checkAction(fmt.Sprintf("threads[%d].resolveAction", i), th["resolveAction"])
				}
			}
		}
	case KindBoard:
		checkAction("move", body["move"])
		checkFilterActions()
		if cols, ok := body["columns"].([]any); ok {
			for i, c := range cols {
				col, ok := c.(map[string]any)
				if !ok {
					continue
				}
				if cards, ok := col["cards"].([]any); ok {
					for j, item := range cards {
						if card, ok := item.(map[string]any); ok {
							checkActions(fmt.Sprintf("columns[%d].cards[%d].actions", i, j), card["actions"])
						}
					}
				}
			}
		}
	case KindPipeline:
		checkActions("actions", body["actions"])
		if jobs, ok := body["jobs"].([]any); ok {
			for i, item := range jobs {
				if job, ok := item.(map[string]any); ok {
					checkActions(fmt.Sprintf("jobs[%d].actions", i), job["actions"])
				}
			}
		}
	case KindTiles:
		if tiles, ok := body["tiles"].([]any); ok {
			for i, item := range tiles {
				if tile, ok := item.(map[string]any); ok {
					checkActions(fmt.Sprintf("tiles[%d].actions", i), tile["actions"])
				}
			}
		}
	case KindToggle:
		if items, ok := body["items"].([]any); ok {
			for i, item := range items {
				if row, ok := item.(map[string]any); ok {
					checkAction(fmt.Sprintf("items[%d].on", i), row["on"])
					checkAction(fmt.Sprintf("items[%d].off", i), row["off"])
					checkActions(fmt.Sprintf("items[%d].actions", i), row["actions"])
				}
			}
		}
	}
	if len(errs) > 0 {
		return &ValidationError{Target: kindName + " view", Fields: errs}
	}
	return nil
}

func firstContentText(res *ToolCallResult) string {
	for _, c := range res.Content {
		if c.Text != "" {
			return c.Text
		}
	}
	return ""
}
