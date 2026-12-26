package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/usage"
)

var codexInternalNameRe = regexp.MustCompile(`^codex-[0-9a-fA-F]{8}$`)
var agyInternalNameRe = regexp.MustCompile(`^agy-[0-9a-fA-F]{8}$`)

var usageAll = time.Unix(0, 0)

func (s *Server) apiUsageScan(w http.ResponseWriter, r *http.Request) {
	if s.usage == nil || !s.usage.Available() {
		writeJSON(w, map[string]any{"available": false,
			"reason": "usage collection is not configured: the agent does not answer or the database is down"})
		return
	}
	out := map[string]any{"available": true, "state": s.usage.State()}
	if pong, err := s.usage.Ping(r.Context()); err != nil {
		out["agentError"] = err.Error()
	} else {
		out["workers"] = pong.Workers
	}
	if at, files, err := s.db.UsageScanAt(r.Context()); err == nil {
		out["files"] = files
		if !at.IsZero() {
			out["scannedAt"] = at.Unix()
		}
	}
	if !s.usage.State().Running && r.URL.Query().Get("estimate") != "0" {
		est, err := s.usage.Estimate(r.Context())
		if err != nil {
			out["estimateError"] = err.Error()
		} else {
			out["estimate"] = est
		}
	}
	writeJSON(w, out)
}

func (s *Server) apiUsageScanStart(w http.ResponseWriter, r *http.Request) {
	if s.usage == nil || !s.usage.Available() {
		http.Error(w, "usage collection is not configured", http.StatusServiceUnavailable)
		return
	}
	if s.usage.State().Running {
		writeStatusJSON(w, http.StatusConflict, map[string]any{"error": usage.ErrBusy.Error()})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), usageScanTimeout)
		defer cancel()
		if err := s.usage.Run(ctx); err != nil && !errors.Is(err, usage.ErrBusy) {
			log.Printf("usage collection failed: %v", err)
		}
	}()
	writeStatusJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

const usageScanTimeout = time.Hour

func (s *Server) apiUsageSummary(w http.ResponseWriter, r *http.Request) {
	f, err := usageFilter(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sum, err := s.db.UsageSummaryFor(r.Context(), f)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, usageSummaryBody(sum, f))
}

func usageSummaryBody(sum store.UsageSummary, f store.UsageFilter) map[string]any {
	return map[string]any{
		"summary":     sum,
		"hit":         sum.Hit,
		"inbound":     sum.Inbound,
		"subShareIn":  sum.SubShareIn(),
		"subShareOut": sum.SubShareOut(),
		"from":        f.From.Unix(),
		"to":          f.To.Unix(),
	}
}

func (s *Server) apiUsageSeries(w http.ResponseWriter, r *http.Request) {
	f, err := usageFilter(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	step := r.URL.Query().Get("step")
	points, err := s.db.UsageSeriesFor(r.Context(), f, step)
	if err != nil {
		historyError(w, err)
		return
	}
	if step == "" {
		step = "hour"
	}
	writeJSON(w, map[string]any{"step": step, "points": points})
}

func (s *Server) apiUsageBreakdown(w http.ResponseWriter, r *http.Request) {
	f, err := usageFilter(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	by := r.URL.Query().Get("by")
	if by == "" {
		by = store.UsageByProject
	}
	rows, err := s.db.UsageBreakdownFor(r.Context(), f, by, intParam(r, "limit", 0))
	if err == nil && by == store.UsageBySession {
		if f.Account != 0 {
			err = s.nameAccountRows(r.Context(), f.Account, rows)
		} else {
			err = s.nameAgentRows(r.Context(), rows)
		}
	}
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"by": by, "rows": rows})
}

// nameAccountRows puts on the conversations of an account's breakdown the
// session each ran under on the account, and where that session went since:
// the card of the account lists sessions by their names, and one that left
// the account still shows what it spent there.
func (s *Server) nameAccountRows(ctx context.Context, account int, rows []store.UsageSlice) error {
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, row.Key)
	}
	named, err := s.db.AccountSessions(ctx, account, keys)
	if err != nil {
		return err
	}
	for i := range rows {
		got := named[rows[i].Key]
		rows[i].Name, rows[i].MovedTo = got.Name, got.MovedTo
		if !got.MovedAt.IsZero() {
			rows[i].MovedAt = got.MovedAt.Unix()
		}
		if rows[i].Agent == schema.AgentCodex || rows[i].Agent == schema.AgentAgy {
			s.upgradeAgentName(&rows[i])
		}
	}
	return nil
}

// nameAgentRows resolves shown names for codex and agy sessions on unfiltered
// session breakdowns: live title (or non-internal live name for agy), else
// latest span session name, else project session.
func (s *Server) nameAgentRows(ctx context.Context, rows []store.UsageSlice) error {
	var keys []string
	for _, row := range rows {
		if row.Agent == schema.AgentCodex || row.Agent == schema.AgentAgy {
			keys = append(keys, row.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	spans, err := s.db.LatestConversationSessions(ctx, keys)
	if err != nil {
		return err
	}
	for i := range rows {
		if rows[i].Agent != schema.AgentCodex && rows[i].Agent != schema.AgentAgy {
			continue
		}
		if s.host != nil {
			if live, ok := s.host.LiveSessionOf(rows[i].Key); ok {
				if live.Title != "" {
					rows[i].Name = live.Title
					continue
				}
				if rows[i].Agent == schema.AgentAgy && live.Name != "" && !agyInternalNameRe.MatchString(live.Name) {
					rows[i].Name = live.Name
					continue
				}
			}
		}
		if span := spans[rows[i].Key]; span != "" && !isInternalAgentName(rows[i].Agent, span) {
			rows[i].Name = span
			continue
		}
		if rows[i].ProjectSession != "" {
			rows[i].Name = rows[i].ProjectSession
		}
	}
	return nil
}

// upgradeAgentName keeps codex and agy account rows showing their panel title
// (or non-internal name) or project session instead of generated codex-/agy-
// ids, leaving empty run rows empty so they stay grouped under runs.
func (s *Server) upgradeAgentName(row *store.UsageSlice) {
	if s.host != nil {
		if live, ok := s.host.LiveSessionOf(row.Key); ok {
			if live.Title != "" {
				row.Name = live.Title
				return
			}
			if row.Agent == schema.AgentAgy && live.Name != "" && !agyInternalNameRe.MatchString(live.Name) {
				row.Name = live.Name
				return
			}
		}
	}
	if isInternalAgentName(row.Agent, row.Name) && row.ProjectSession != "" {
		row.Name = row.ProjectSession
	}
}

func isInternalAgentName(agent, name string) bool {
	if agent == schema.AgentCodex {
		return codexInternalNameRe.MatchString(name)
	}
	if agent == schema.AgentAgy {
		return agyInternalNameRe.MatchString(name)
	}
	return false
}

func (s *Server) apiUsageModels(w http.ResponseWriter, r *http.Request) {
	f, err := usageFilter(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	models, err := s.db.UsageModelsFor(r.Context(), f)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"models": models})
}

func (s *Server) apiUsageTools(w http.ResponseWriter, r *http.Request) {
	f, err := usageFilter(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tools, err := s.db.UsageToolsFor(r.Context(), f, intParam(r, "limit", 0))
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, tools)
}

func (s *Server) apiUsageContours(w http.ResponseWriter, r *http.Request) {
	list, err := s.db.UsageContours(r.Context())
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"contours": list})
}

func usageFilter(r *http.Request) (store.UsageFilter, error) {
	q := r.URL.Query()
	f := store.UsageFilter{
		To:      time.Now(),
		Group:   q.Get("group"),
		Project: q.Get("project"),
		Session: q.Get("session"),
		Zone:    q.Get("tz"),
	}
	if v := q.Get("to"); v != "" {
		sec, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, errors.New("to: a unix timestamp is required")
		}
		f.To = time.Unix(sec, 0)
	}
	switch v := q.Get("from"); {
	case v != "":
		sec, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, errors.New("from: a unix timestamp is required")
		}
		f.From = time.Unix(sec, 0)
	case q.Get("period") == "all":
		f.From = usageAll
	default:
		d, err := parseSpan(orDefault(q.Get("period"), "30d"))
		if err != nil {
			return f, err
		}
		f.From = f.To.Add(-d)
	}
	if !f.From.Before(f.To) {
		return f, errors.New("the period is empty: from is not earlier than to")
	}
	if c := q["contour"]; len(c) > 0 {
		f.Contours = splitContours(c)
	}
	f.Outside = q.Get("outside") == "1"
	if v := q.Get("account"); v != "" {
		id, err := strconv.Atoi(v)
		if err != nil || id <= 0 {
			return f, errors.New("account: the id of an account of the map is required")
		}
		f.Account = id
	}
	return f, nil
}

func splitContours(values []string) []string {
	out := []string{}
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
