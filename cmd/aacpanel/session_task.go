package main

import (
	"net/http"
	"regexp"
	"strconv"
	"time"

	"aacpanel/internal/checklist"
)

const sessionTaskWindow = 72 * time.Hour

var stepTaskRefRE = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_])#([1-9][0-9]*)(?:[^\p{L}\p{N}_]|$)`)

func (s *Server) apiSessionTask(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said which session to ask", http.StatusBadRequest)
		return
	}
	if s.db == nil || s.host == nil {
		writeJSON(w, map[string]any{"task": nil})
		return
	}
	live, ok := s.host.LiveSession(name)
	if !ok {
		writeJSON(w, map[string]any{"task": nil})
		return
	}
	profiles, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	worktrees := s.worktreesFor(r.Context(), profiles, live.CWD, s.worktrees())
	found, ok := projectAt(profiles, live.CWD, worktrees, s.db.ProjectRoots())
	if !ok {
		writeJSON(w, map[string]any{"task": nil})
		return
	}
	if live.Checklist != nil {
		for _, step := range live.Checklist.Items {
			if step.Status != checklist.Active {
				continue
			}
			if m := stepTaskRefRE.FindStringSubmatch(step.Text); len(m) == 2 {
				if num, err := strconv.ParseInt(m[1], 10, 64); err == nil && num > 0 {
					task, err := s.db.TaskBrief(r.Context(), found.project.ID, num)
					if err != nil {
						profilesError(w, err)
						return
					}
					if task != nil {
						task.Via = "step"
						task.At = step.Since
						writeJSON(w, map[string]any{"task": task})
						return
					}
				}
			}
			break
		}
	}
	task, err := s.db.LastTouchedOpenTask(r.Context(), found.project.ID, live.SessionID, live.Name, time.Now().Add(-sessionTaskWindow))
	if err != nil {
		profilesError(w, err)
		return
	}
	writeJSON(w, map[string]any{"task": task})
}
