package main

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/guards"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

// guardsEvery is how often the guards are handed again with no change of the
// map: an executor that was down when a change came keeps the old places
// until then.
const guardsEvery = 5 * time.Minute

// guardsRetry is how soon a handing that failed is tried again: at start the
// database is still migrating, and a map that waited guardsEvery for it would
// leave the host unguarded for minutes after every deploy.
const guardsRetry = 15 * time.Second

const guardsTimeout = 10 * time.Second

// guardsChanged tells the publisher the map changed. A change that finds one
// already waiting joins it: the publisher reads the map when it runs, not
// when it was told.
func (s *Server) guardsChanged() {
	if s.guards == nil {
		return
	}
	select {
	case s.guards <- struct{}{}:
	default:
	}
}

// runGuards hands the executor the context guard of every place the map
// knows: at start, after every change of the map, and every guardsEvery —
// every guardsRetry while it fails.
func (s *Server) runGuards(ctx context.Context) {
	failed := ""
	for {
		failed = s.handGuards(ctx, failed)
		wait := guardsEvery
		if failed != "" {
			wait = guardsRetry
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.guards:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// handGuards reads the map and hands its guards on. A failure is said once
// and again only when it changes: an executor down for an hour is one line
// of the log, not twelve.
func (s *Server) handGuards(ctx context.Context, failed string) string {
	if s.db == nil || s.exec == nil {
		return failed
	}
	list, err := s.db.Profiles(ctx)
	if err == nil {
		hctx, cancel := context.WithTimeout(ctx, guardsTimeout)
		err = s.exec.KeepGuards(hctx, guardsOf(list))
		cancel()
	}
	switch {
	case err != nil && err.Error() != failed:
		log.Printf("the context guards did not reach the host: %v", err)
		return err.Error()
	case err == nil && failed != "":
		log.Print("the context guards reach the host again")
	}
	if err != nil {
		return failed
	}
	return ""
}

// sessionsGuarded uses the host's choice of the nearest place, so the card
// and the prompt stamp name the same cap. Codex in tmux cannot be restarted
// by the panel.
func sessionsGuarded(payload []byte, list []store.Profile) []byte {
	body := guards.Lines(guardsOf(list))
	if body == "" {
		return payload
	}
	var snapshot struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return payload
	}
	marked := false
	for _, row := range snapshot.Sessions {
		agent := textField(row, "agent")
		if (agent == schema.AgentCodex || agent == schema.AgentAgy) && textField(row, "transport") == schema.TransportTmux {
			continue
		}
		guard, ok := guards.Closest(body, textField(row, "cwd"))
		if !ok {
			continue
		}
		row["cap"] = json.RawMessage(strconv.Itoa(guard.Cap))
		row["autoRestart"] = json.RawMessage(strconv.FormatBool(guard.Restart))
		marked = true
	}
	if !marked {
		return payload
	}
	out, err := spliceField(payload, "sessions", snapshot.Sessions)
	if err != nil {
		return payload
	}
	return out
}

// guardsOf returns the guard of every place the map knows: every project's
// directory with what it starts with, and every contour's directories with
// its defaults, for the sessions under them no project lies closer to.
func guardsOf(list []store.Profile) []action.Guard {
	byPath := map[string]action.Guard{}
	var order []string
	put := func(path string, values []schema.Value) {
		if path == "" {
			return
		}
		if _, ok := byPath[path]; !ok {
			order = append(order, path)
		}
		byPath[path] = guardOf(path, values)
	}
	for _, p := range list {
		contour, ok := launchOf(p.Launch)
		if !ok {
			continue
		}
		put(p.Prefix, schema.Effective(nil, contour, nil, nil))
	}
	for _, p := range list {
		contour, ok := launchOf(p.Launch)
		if !ok {
			continue
		}
		for _, g := range p.Groups {
			grp, ok := launchOf(g.Launch)
			if !ok {
				continue
			}
			for _, project := range g.Projects {
				if own, ok := launchOf(project.Launch); ok {
					put(project.Path, schema.Effective(nil, contour, grp, own))
				}
			}
		}
	}
	out := make([]action.Guard, 0, len(order))
	for _, path := range order {
		out = append(out, byPath[path])
	}
	return out
}

func guardOf(path string, values []schema.Value) action.Guard {
	g := action.Guard{Path: path, Cap: schema.CapDefault}
	for _, v := range values {
		switch v.Key {
		case "contextCap":
			if n, ok := v.Value.(float64); ok {
				g.Cap = int(n)
			}
		case "autoRestart":
			g.Restart, _ = v.Value.(bool)
		}
	}
	return g
}

func launchOf(raw json.RawMessage) (map[string]any, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	return out, true
}
