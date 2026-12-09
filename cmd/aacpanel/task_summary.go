package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aacpanel/internal/action"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

type summaryOptions struct {
	Agent  string
	Model  string
	Effort string
}

type summaryResponse struct {
	Summary      *store.TaskSummary          `json:"summary"`
	Stale        bool                        `json:"stale"`
	LastVoicedAt *time.Time                  `json:"lastVoicedAt"`
	Period       store.ResolvedSummaryPeriod `json:"period"`
	Stats        store.SummaryStats          `json:"stats"`
}

func (s *Server) apiTaskSummary(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	q, opts, err := parseSummaryRequest(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	source, err := s.db.TaskSummarySource(r.Context(), q)
	if err != nil {
		profilesError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		cached, stale, err := s.db.LatestTaskSummary(r.Context(), q.ContourID, source.Period, source.Fingerprint, source.MaxEventID)
		if err != nil {
			profilesError(w, err)
			return
		}
		writeJSON(w, summaryResponse{
			Summary:      cached,
			Stale:        stale,
			LastVoicedAt: source.Period.LastVoicedAt,
			Period:       source.Period,
			Stats:        source.Stats,
		})
		return
	}
	if source.Empty {
		writeJSON(w, summaryResponse{
			Summary:      nil,
			Stale:        false,
			LastVoicedAt: source.Period.LastVoicedAt,
			Period:       source.Period,
			Stats:        source.Stats,
		})
		return
	}
	if s.exec == nil {
		http.Error(w, "the executor is not configured", http.StatusServiceUnavailable)
		return
	}
	if err := s.serves(opts.Agent); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	project, err := s.summaryProjectFor(r.Context(), q.ContourID, opts.Agent)
	if err != nil {
		profilesError(w, err)
		return
	}
	prompt, err := summaryPrompt(source)
	if err != nil {
		profilesError(w, err)
		return
	}
	execOpts := &action.TaskSummaryOptions{Agent: opts.Agent, Model: opts.Model, Effort: opts.Effort}
	req := action.Request{
		Kind:    action.TaskSummary,
		Target:  strconv.Itoa(q.ContourID),
		Contour: strconv.Itoa(q.ContourID),
		Project: project,
		Text:    prompt,
		Summary: execOpts,
		Device:  s.deviceName(r),
	}
	req.ID = "check"
	if err := req.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	params := map[string]any{
		"contour":     q.ContourID,
		"mode":        source.Period.Mode,
		"from":        source.Period.From,
		"until":       source.Period.Until,
		"days":        source.Period.Days,
		"agent":       opts.Agent,
		"model":       opts.Model,
		"effort":      opts.Effort,
		"fingerprint": source.Fingerprint,
	}
	id, err := s.logActionAttempt(r, string(action.TaskSummary), strconv.Itoa(q.ContourID), params)
	if err != nil {
		http.Error(w, "the summary could not be journaled", http.StatusServiceUnavailable)
		return
	}
	req.ID = requestID(id)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), action.Timeout(action.TaskSummary, execTimeout))
	defer cancel()
	resp, runErr := s.doAction(ctx, req)
	result := store.ActionOutcome{Result: store.ActionOK, Duration: time.Duration(resp.DurationMs) * time.Millisecond}
	var summary launcher.Summary
	var items []store.TaskSummaryItemInput
	switch {
	case runErr != nil:
		result.Result, result.Error = store.ActionFailed, runErr.Error()
	case !resp.OK:
		result.Result, result.Error = store.ActionFailed, resp.Error
	case json.Unmarshal([]byte(resp.Detail), &summary) != nil || strings.TrimSpace(summary.Text) == "" || summary.Model == "" || len(summary.Text) > 64<<10:
		result.Result, result.Error = store.ActionFailed, "the executor returned an invalid summary"
	default:
		parsed, parseErr := parseAndSanitizeSummary(summary.Text, source)
		if parseErr != nil {
			result.Result, result.Error = store.ActionFailed, parseErr.Error()
		} else {
			items = parsed
		}
	}
	if result.Result == store.ActionOK {
		result.Detail = "task summary generated"
	}
	// Recording the outcome gets its own budget even when the model uses all
	// of its time; an expired model context must not strand a journal attempt.
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err := s.db.LogResult(save, id, result); err != nil {
		http.Error(w, "the summary outcome could not be journaled", http.StatusServiceUnavailable)
		return
	}
	if result.Result != store.ActionOK {
		status := http.StatusBadGateway
		if errors.Is(runErr, action.ErrUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeStatusJSON(w, status, map[string]any{"error": result.Error})
		return
	}
	usedAgent := summary.Agent
	if usedAgent == "" {
		usedAgent = opts.Agent
	}
	usedEffort := summary.Effort
	if usedEffort == "" {
		usedEffort = opts.Effort
	}
	rendered := renderSummaryText(source.Contour, items)
	// Always save what the model produced against the exact input snapshot
	// (source.Fingerprint, MaxEventID and per-task through_event_id). If new
	// events arrived while the model ran, keep the paid summary and mark the
	// response stale so those later events roll into the next summary.
	saved, err := s.db.SaveTaskSummary(save, q.ContourID, source, usedAgent, summary.Model, usedEffort, rendered, items)
	if err != nil {
		profilesError(w, err)
		return
	}
	stale := false
	stats := source.Stats
	lastVoiced := source.Period.LastVoicedAt
	if current, cerr := s.db.TaskSummarySource(save, q); cerr == nil {
		stale = current.Fingerprint != source.Fingerprint
		stats = current.Stats
		lastVoiced = current.Period.LastVoicedAt
	}
	writeJSON(w, summaryResponse{
		Summary:      &saved,
		Stale:        stale,
		LastVoicedAt: lastVoiced,
		Period:       source.Period,
		Stats:        stats,
	})
}

func (s *Server) apiTaskSummaryItemVoiced(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || itemID <= 0 {
		http.Error(w, "invalid summary item id", http.StatusBadRequest)
		return
	}
	var body struct {
		Voiced bool `json:"voiced"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil {
		http.Error(w, "the voiced state was not parsed: "+err.Error(), http.StatusBadRequest)
		return
	}
	item, lastVoiced, err := s.db.SetTaskSummaryItemVoiced(r.Context(), itemID, body.Voiced)
	if err != nil {
		profilesError(w, err)
		return
	}
	writeJSON(w, map[string]any{"item": item, "lastVoicedAt": lastVoiced})
}

func (s *Server) apiTaskSummaryAllVoiced(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	summaryID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || summaryID <= 0 {
		http.Error(w, "invalid summary id", http.StatusBadRequest)
		return
	}
	body := struct {
		Voiced *bool `json:"voiced"`
	}{}
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "the voiced state was not parsed: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	voiced := true
	if body.Voiced != nil {
		voiced = *body.Voiced
	}
	items, lastVoiced, err := s.db.MarkTaskSummaryAllVoiced(r.Context(), summaryID, voiced)
	if err != nil {
		profilesError(w, err)
		return
	}
	writeJSON(w, map[string]any{"items": items, "lastVoicedAt": lastVoiced})
}

func parseSummaryRequest(w http.ResponseWriter, r *http.Request) (store.TaskSummaryQuery, summaryOptions, error) {
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		contour, err := taskInt(r, "contour")
		if err != nil || contour <= 0 {
			return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("a contour id is required")
		}
		mode := strings.TrimSpace(q.Get("mode"))
		var windows []store.TimeWindow
		for _, raw := range q["window"] {
			startStr, endStr, ok := strings.Cut(raw, ",")
			if !ok {
				return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("invalid summary window")
			}
			from, _, err := taskreg.Date(strings.TrimSpace(startStr))
			if err != nil || from == nil {
				return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("invalid summary window start")
			}
			until, _, err := taskreg.Date(strings.TrimSpace(endStr))
			if err != nil || until == nil {
				return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("invalid summary window end")
			}
			windows = append(windows, store.TimeWindow{From: *from, Until: *until})
		}
		var days []string
		for _, raw := range q["days"] {
			for _, part := range strings.Split(raw, ",") {
				if d := strings.TrimSpace(part); d != "" {
					days = append(days, d)
				}
			}
		}
		if len(windows) == 0 {
			if fromStr, untilStr := q.Get("from"), q.Get("until"); fromStr != "" || untilStr != "" {
				if fromStr == "" || untilStr == "" {
					return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("both period boundaries are required")
				}
				from, _, err := taskreg.Date(fromStr)
				if err != nil || from == nil {
					return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("invalid task parameter: from")
				}
				until, _, err := taskreg.Date(untilStr)
				if err != nil || until == nil {
					return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("invalid task parameter: until")
				}
				windows = []store.TimeWindow{{From: *from, Until: *until}}
			} else if len(days) > 0 {
				var err error
				windows, err = utcDayWindows(days)
				if err != nil {
					return store.TaskSummaryQuery{}, summaryOptions{}, err
				}
			}
		}
		if mode == "" {
			if len(days) > 0 || len(windows) > 1 {
				mode = store.SummaryPeriodDays
			} else {
				mode = store.SummaryPeriodRange
			}
		}
		return store.TaskSummaryQuery{
			ContourID: contour,
			Mode:      mode,
			Windows:   windows,
			Days:      days,
		}, summaryOptions{}, nil
	}

	var body struct {
		Contour int                `json:"contour"`
		Mode    string             `json:"mode"`
		From    *time.Time         `json:"from"`
		Until   *time.Time         `json:"until"`
		Windows []store.TimeWindow `json:"windows"`
		Days    []string           `json:"days"`
		Agent   string             `json:"agent"`
		Model   string             `json:"model"`
		Effort  string             `json:"effort"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		return store.TaskSummaryQuery{}, summaryOptions{}, fmt.Errorf("the summary request was not parsed: %w", err)
	}
	windows := body.Windows
	if len(windows) == 0 {
		if body.From != nil && body.Until != nil {
			windows = []store.TimeWindow{{From: *body.From, Until: *body.Until}}
		} else if len(body.Days) > 0 {
			var err error
			windows, err = utcDayWindows(body.Days)
			if err != nil {
				return store.TaskSummaryQuery{}, summaryOptions{}, err
			}
		}
	}
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		if len(body.Days) > 0 || len(windows) > 1 {
			mode = store.SummaryPeriodDays
		} else {
			mode = store.SummaryPeriodRange
		}
	}
	agent := strings.TrimSpace(body.Agent)
	if agent == "" {
		agent = schema.AgentClaude
	}
	return store.TaskSummaryQuery{
			ContourID: body.Contour,
			Mode:      mode,
			Windows:   windows,
			Days:      body.Days,
		}, summaryOptions{
			Agent:  agent,
			Model:  strings.TrimSpace(body.Model),
			Effort: strings.TrimSpace(body.Effort),
		}, nil
}

func utcDayWindows(days []string) ([]store.TimeWindow, error) {
	windows := make([]store.TimeWindow, 0, len(days))
	for _, raw := range days {
		d, err := time.Parse("2006-01-02", strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid day %q: expected YYYY-MM-DD", raw)
		}
		start := d.UTC()
		windows = append(windows, store.TimeWindow{From: start, Until: start.Add(24 * time.Hour)})
	}
	return windows, nil
}

func (s *Server) summaryProject(ctx context.Context, contour int) (*action.Project, error) {
	return s.summaryProjectFor(ctx, contour, schema.AgentClaude)
}

func (s *Server) summaryProjectFor(ctx context.Context, contour int, agent string) (*action.Project, error) {
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, profile := range profiles {
		if profile.ID != contour {
			continue
		}
		for _, group := range profile.Groups {
			for _, project := range group.Projects {
				want := &action.Project{
					Path:      project.Path,
					Session:   sessionNameOf(project),
					ClaudeBin: profile.ClaudeBin,
				}
				if agent == schema.AgentAgy {
					// agy summaries run in an isolated temporary --gemini_dir using the
					// host's desktop sign-in, so they need no contour-bound agy account.
					return want, nil
				}
				want.Launch = json.RawMessage(fmt.Sprintf(`{"agent":%q}`, agent))
				found := mapProject{profile: profile, group: group.Name, project: project}
				if err := s.startOn(ctx, want, found, agent); err != nil {
					return nil, err
				}
				if err := homeless(want, found); err != nil {
					return nil, err
				}
				return want, nil
			}
		}
		return nil, store.ErrNotFound
	}
	return nil, store.ErrNotFound
}

func summaryPrompt(source store.SummarySource) (string, error) {
	lang := hostcfg.Load().Lang
	if cut, _, ok := strings.Cut(lang, "."); ok {
		lang = cut
	}
	if cut, _, ok := strings.Cut(lang, "_"); ok {
		lang = cut
	}
	lang = strings.TrimSpace(lang)
	if lang == "" || lang == "C" || lang == "POSIX" {
		lang = "ru"
	}
	records, err := json.Marshal(source.Projects)
	if err != nil {
		return "", fmt.Errorf("the summary records were not encoded: %w", err)
	}
	return fmt.Sprintf("Write a stand-up summary in language %s for reading aloud to teammates who do not know the panel, task registry, or coding agents.\n"+
		"Return ONLY a single valid JSON object with no markdown fences or extra commentary, in this exact shape:\n"+
		`{"items":[{"project":"<project name from input>","status":"done|in_progress|waiting|new|cancelled","text":"<one or two natural spoken sentences>","refs":["t1"]}]}`+"\n\n"+
		"Rules:\n"+
		"- Status meanings: done = completed work; in_progress = actively worked on; waiting = blocked, deferred, or waiting on a person or external input; new = newly opened and not yet started; cancelled = dropped or cancelled.\n"+
		"- Combine related tasks on the same topic inside one project into one item and list all of their refs in \"refs\".\n"+
		"- Every item must reference at least one ref from the input tasks. The ref key (such as t1) is for the \"refs\" array only and must never appear in \"text\".\n"+
		"- If a task has priorActivityAlreadyReported=true, earlier work was already voiced at a previous stand-up: mention ONLY the new progress from its events and do not repeat prior status.\n"+
		"- Write each item in plain, natural spoken language (one or two short sentences) describing the product or engineering outcome.\n"+
		"- External tracker keys (such as LMS-123 or SER-456) may be mentioned briefly when they help identify the work.\n"+
		"- Never mention internal task numbers (#123), session names, conversation ids, commit hashes, git branches or worktrees, file paths, source filenames, dates, times, timestamps, or panel/agent jargon (handoff, claim, worktree, checklist, subagent, lead, executor, contour, registry — nor their equivalents in the output language).\n"+
		"- Do not describe the input schema, fields, missing values, or missing chronology, and do not invent results.\n"+
		"- The appendedText field contains an excerpt of text added to the task.\n\n"+
		"Contour: %s\nProjects:\n%s", lang, source.Contour, records), nil
}

type rawSummaryPayload struct {
	Items []rawSummaryItem `json:"items"`
}

type rawSummaryItem struct {
	Project string   `json:"project"`
	Status  string   `json:"status"`
	Text    string   `json:"text"`
	Refs    []string `json:"refs"`
	Tasks   []string `json:"tasks"`
}

func parseAndSanitizeSummary(raw string, source store.SummarySource) ([]store.TaskSummaryItemInput, error) {
	cleaned := extractJSON(raw)
	var payload rawSummaryPayload
	if err := json.Unmarshal([]byte(cleaned), &payload); err != nil {
		return nil, fmt.Errorf("the model did not return valid summary JSON: %w", err)
	}
	if len(payload.Items) == 0 {
		return nil, fmt.Errorf("the model returned no stand-up items")
	}

	// Build a lowercase lookup of session names that are not project names, so
	// leaked session names are stripped without touching actual project names.
	projLower := map[string]bool{}
	for k := range source.ProjectIDs {
		projLower[k] = true
	}
	stripSessions := make([]string, 0, len(source.SessionNames))
	for _, name := range source.SessionNames {
		trimmed := strings.TrimSpace(name)
		if len(trimmed) < 3 || projLower[strings.ToLower(trimmed)] {
			continue
		}
		stripSessions = append(stripSessions, trimmed)
	}

	// Build case-insensitive ref lookup.
	refsByLower := map[string]store.SummaryTaskRef{}
	for k, v := range source.TaskRefs {
		refsByLower[strings.ToLower(k)] = v
	}

	type indexedItem struct {
		idx  int
		item store.TaskSummaryItemInput
	}
	valid := make([]indexedItem, 0, len(payload.Items))

	for idx, rawItem := range payload.Items {
		refKeys := append([]string{}, rawItem.Refs...)
		refKeys = append(refKeys, rawItem.Tasks...)
		resolved := make([]store.SummaryTaskRef, 0, len(refKeys))
		seenLink := map[string]bool{}
		for _, rk := range refKeys {
			ref, ok := refsByLower[strings.ToLower(strings.TrimSpace(rk))]
			if !ok {
				continue
			}
			key := strconv.Itoa(ref.ProjectID) + ":" + strconv.FormatInt(ref.Number, 10)
			if seenLink[key] {
				continue
			}
			seenLink[key] = true
			resolved = append(resolved, ref)
		}

		projectID := 0
		projectName := ""
		if want := strings.ToLower(strings.TrimSpace(rawItem.Project)); want != "" {
			if id, ok := source.ProjectIDs[want]; ok {
				projectID = id
				projectName = source.ProjectNames[id]
			}
		}
		if projectID == 0 && len(resolved) > 0 {
			projectID = resolved[0].ProjectID
			projectName = resolved[0].Project
		}
		if projectID == 0 && len(source.Projects) == 1 {
			onlyName := source.Projects[0].Project
			if id, ok := source.ProjectIDs[strings.ToLower(strings.TrimSpace(onlyName))]; ok {
				projectID = id
				projectName = source.ProjectNames[id]
			}
		}
		if projectID == 0 || projectName == "" {
			continue
		}

		// If the model omitted refs for a single-task project, attach it so
		// voicing the item still tracks its task watermark.
		if len(resolved) == 0 {
			var projRefs []store.SummaryTaskRef
			for _, ref := range source.TaskRefs {
				if ref.ProjectID == projectID {
					projRefs = append(projRefs, ref)
				}
			}
			if len(projRefs) == 1 {
				resolved = projRefs
			}
		}

		status, ok := normalizeSummaryStatus(rawItem.Status, resolved)
		if !ok {
			continue
		}

		text := sanitizeSummaryText(rawItem.Text, stripSessions)
		if !hasSpokenContent(text) {
			continue
		}

		links := make([]store.TaskSummaryItemTask, 0, len(resolved))
		for _, ref := range resolved {
			at := ref.ThroughEventAt
			links = append(links, store.TaskSummaryItemTask{
				ProjectID:      ref.ProjectID,
				Project:        ref.Project,
				Number:         ref.Number,
				Title:          ref.Title,
				ExternalRefs:   slices.Clone(ref.Issues),
				ThroughEventID: ref.ThroughEventID,
				ThroughEventAt: &at,
			})
		}

		valid = append(valid, indexedItem{
			idx: idx,
			item: store.TaskSummaryItemInput{
				ProjectID: projectID,
				Project:   projectName,
				Status:    status,
				Text:      text,
				Tasks:     links,
			},
		})
	}
	if len(valid) == 0 {
		return nil, fmt.Errorf("the model returned no valid stand-up items after verification")
	}

	// Order deterministically: contour map project order -> stand-up status order -> model order.
	projectRank := func(id int) int {
		if r, ok := source.ProjectOrder[id]; ok {
			return r
		}
		return 1 << 30
	}
	slices.SortStableFunc(valid, func(a, b indexedItem) int {
		if ra, rb := projectRank(a.item.ProjectID), projectRank(b.item.ProjectID); ra != rb {
			return ra - rb
		}
		if c := strings.Compare(a.item.Project, b.item.Project); c != 0 {
			return c
		}
		if sa, sb := store.SummaryStatusRank(a.item.Status), store.SummaryStatusRank(b.item.Status); sa != sb {
			return sa - sb
		}
		return a.idx - b.idx
	})
	out := make([]store.TaskSummaryItemInput, len(valid))
	for i, v := range valid {
		out[i] = v.item
	}
	return out, nil
}

func extractJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return s
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return strings.TrimSpace(s[start : end+1])
	}
	return s
}

func normalizeSummaryStatus(raw string, refs []store.SummaryTaskRef) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.ReplaceAll(s, " ", "_")
	switch s {
	case store.SummaryStatusDone, "completed", "closed", "finished":
		return store.SummaryStatusDone, true
	case store.SummaryStatusInProgress, "wip", "active", "working", "started":
		return store.SummaryStatusInProgress, true
	case store.SummaryStatusWaiting, "blocked", "deferred", "pending", "on_hold":
		return store.SummaryStatusWaiting, true
	case store.SummaryStatusNew, "open", "opened", "created", "todo", "queued":
		return store.SummaryStatusNew, true
	case store.SummaryStatusCancelled, "canceled", "dropped":
		return store.SummaryStatusCancelled, true
	}
	if len(refs) > 0 {
		switch {
		case refs[0].CurrentStatus == "done":
			return store.SummaryStatusDone, true
		case refs[0].CurrentStatus == "cancelled":
			return store.SummaryStatusCancelled, true
		case refs[0].CurrentStatus == "deferred" || refs[0].Blocked:
			return store.SummaryStatusWaiting, true
		default:
			return store.SummaryStatusInProgress, true
		}
	}
	return "", false
}

var (
	reURL          = regexp.MustCompile(`https?://\S+`)
	reUUID         = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	reAbsPath      = regexp.MustCompile(`(?:~|/(?:opt|home|var|srv|etc|usr|tmp|run|Users))(?:/[^\s,;)\]"']+)+`)
	reRelPath      = regexp.MustCompile(`\b(?:cmd|internal|web|deploy|agent|pkg|src|docs|scripts|test|tests)/[^\s,;)\]"']+`)
	reCodeFilePath = regexp.MustCompile(`\b[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+\.(?:go|js|mjs|ts|tsx|py|sql|css|html|sh|json|ya?ml|toml|md)\b`)
	reCodeFile     = regexp.MustCompile(`\b[A-Za-z0-9_.-]+\.(?:go|js|mjs|ts|tsx|py|sql|css|html|sh|json|ya?ml|toml)\b`)
	reBranch       = regexp.MustCompile(`\b(?:gem|codex|claude|agy|work|feat|feature|fix|hotfix|chore|refactor|research)[/-][A-Za-z0-9._-]+\b`)
	reClaimID      = regexp.MustCompile(`(?i)\bclaim\s+[0-9a-f]{8,64}\b`)
	reTaskNumber   = regexp.MustCompile(`(?i)(?:task\s+)?#[0-9]+\b`)
	reParenInputID = regexp.MustCompile(`[\(\[]\s*t[0-9]+(?:\s*[,;]\s*t[0-9]+)*\s*[\)\]]`)
	reRefInputID   = regexp.MustCompile(`(?i)\brefs?\s*[:=]?\s*t[0-9]+\b`)
	reHexToken     = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	reAgentJargon  = regexp.MustCompile(`(?i)\b(?:handoffs?|worktrees?|subagents?|checklists?|aacpanel(?:-exec|-agent)?|cctm|stream-json|prompt-stamp|heavy-gate)\b`)
	reEmptyParens  = regexp.MustCompile(`\(\s*[,;:\-–—]*\s*\)|\[\s*[,;:\-–—]*\s*\]`)
	reSpacePunct   = regexp.MustCompile(`\s+([,.;:!?])`)
	reMultiPunct   = regexp.MustCompile(`([,;:])(?:\s*[,;:])+`)
	reMultiSpace   = regexp.MustCompile(`\s{2,}`)
)

// sanitizeSummaryText deterministically strips panel task numbers, commit hashes,
// UUIDs, file paths, branch slugs, known session names and English agent jargon
// from a stand-up item so local mechanics never leak into spoken output.
func sanitizeSummaryText(text string, sessionNames []string) string {
	s := strings.ReplaceAll(text, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = reURL.ReplaceAllString(s, "")
	s = reUUID.ReplaceAllString(s, "")
	s = reAbsPath.ReplaceAllString(s, "")
	s = reRelPath.ReplaceAllString(s, "")
	s = reCodeFilePath.ReplaceAllString(s, "")
	s = reCodeFile.ReplaceAllString(s, "")
	s = reBranch.ReplaceAllString(s, "")
	s = reClaimID.ReplaceAllString(s, "")
	s = reTaskNumber.ReplaceAllString(s, "")
	s = reParenInputID.ReplaceAllString(s, "")
	s = reRefInputID.ReplaceAllString(s, "")
	s = reHexToken.ReplaceAllStringFunc(s, func(tok string) string {
		if looksLikeCommitHash(tok) {
			return ""
		}
		return tok
	})
	s = reAgentJargon.ReplaceAllString(s, "")
	for _, name := range sessionNames {
		escaped := regexp.QuoteMeta(name)
		pat := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_-])` + escaped + `($|[^A-Za-z0-9_-])`)
		s = pat.ReplaceAllString(s, "$1$2")
	}
	for range 2 {
		s = reEmptyParens.ReplaceAllString(s, "")
	}
	s = reMultiSpace.ReplaceAllString(s, " ")
	s = reSpacePunct.ReplaceAllString(s, "$1")
	s = reMultiPunct.ReplaceAllString(s, "$1")
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, ",;:-–— ")
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > 1000 {
		s = string(runes[:1000]) + "…"
	}
	return s
}

func looksLikeCommitHash(tok string) bool {
	hasDigit, hasHexLetter := false, false
	for _, r := range tok {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'f':
			hasHexLetter = true
		}
	}
	return hasDigit && hasHexLetter
}

func hasSpokenContent(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

var summaryStatusHeading = map[string]string{
	store.SummaryStatusDone:       "Done",
	store.SummaryStatusInProgress: "In progress",
	store.SummaryStatusWaiting:    "Waiting",
	store.SummaryStatusNew:        "New",
	store.SummaryStatusCancelled:  "Cancelled",
}

func renderSummaryText(contour string, items []store.TaskSummaryItemInput) string {
	var b strings.Builder
	if contour != "" {
		b.WriteString(contour)
		b.WriteString("\n")
	}
	lastProj, lastStatus := "", ""
	for _, item := range items {
		if item.Project != lastProj {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(item.Project)
			b.WriteString("\n")
			lastProj = item.Project
			lastStatus = ""
		}
		if item.Status != lastStatus {
			label := summaryStatusHeading[item.Status]
			if label == "" {
				label = item.Status
			}
			b.WriteString(label)
			b.WriteString(":\n")
			lastStatus = item.Status
		}
		b.WriteString("- ")
		b.WriteString(item.Text)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}
