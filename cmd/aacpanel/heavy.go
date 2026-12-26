package main

import (
	"context"
	"encoding/json"
	"time"
)

// heavySnapshot travels with each host poll, so Machine and session marks
// agree without a second browser poll or another host socket mount.
func (s *Server) heavySnapshot(ctx context.Context, payload []byte) []byte {
	if s.exec == nil {
		return payload
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	view, err := s.exec.Heavy(ctx)
	if err != nil {
		out, spliceErr := spliceField(payload, "heavyError", err.Error())
		if spliceErr == nil {
			return out
		}
		return payload
	}
	places := map[string]int{}
	for _, w := range view.Waiting {
		if w.Session != "" && w.Place > 0 && (places[w.Session] == 0 || w.Place < places[w.Session]) {
			places[w.Session] = w.Place
		}
	}
	var snapshot map[string]json.RawMessage
	if json.Unmarshal(payload, &snapshot) != nil {
		return payload
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(snapshot["sessions"], &rows) != nil {
		return payload
	}
	titles := map[string]string{}
	for _, row := range rows {
		name := textField(row, "session")
		if title := textField(row, "title"); name != "" && title != "" {
			titles[name] = title
		}
		if place := places[name]; place > 0 {
			row["heavyPlace"], _ = json.Marshal(place)
		}
	}
	for i := range view.Running {
		if title := titles[view.Running[i].Session]; title != "" {
			view.Running[i].Session = title
		}
	}
	for i := range view.Waiting {
		if title := titles[view.Waiting[i].Session]; title != "" {
			view.Waiting[i].Session = title
		}
	}
	snapshot["heavy"], err = json.Marshal(view)
	if err != nil {
		return payload
	}
	snapshot["sessions"], err = json.Marshal(rows)
	if err != nil {
		return payload
	}
	marked, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return marked
}
