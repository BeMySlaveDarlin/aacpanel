package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"slices"

	"aacpanel/internal/auth"
	"aacpanel/internal/notify"
	"aacpanel/internal/question"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

func (s *Server) apiPushKey(w http.ResponseWriter, r *http.Request) {
	key := s.push.PublicKey()
	if key == "" {
		http.Error(w, "push notifications are not ready yet", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]string{"key": key})
}

func (s *Server) apiPushTest(w http.ResponseWriter, r *http.Request) {
	if !s.push.Ready() {
		http.Error(w, "push notifications are not ready yet", http.StatusServiceUnavailable)
		return
	}
	s.push.Send(notify.Message{
		Title:    "aacpanel is on the line",
		Body:     "Test notification: delivery works",
		Tag:      "test",
		Severity: notify.Info,
	})
	log.Printf("%s: test notification sent", auth.ClientIP(r))
	w.WriteHeader(http.StatusAccepted)
}

// parsePushPrefs unmarshals and cleans a stored choice. A choice that failed
// to parse must not silence the panel.
func parsePushPrefs(raw json.RawMessage, who string) notify.Prefs {
	var p notify.Prefs
	if err := json.Unmarshal(raw, &p); err != nil {
		log.Printf("notify: the choice of pushes%s does not parse, every push goes: %v", who, err)
		return notify.Prefs{}
	}
	return p.Clean()
}

// pushPrefs is the panel-wide default choice of pushes (also holding
// checkQuestions for turn classification). Where it cannot be read every push
// goes: a choice that failed to load must not silence the panel.
func (s *Server) pushPrefs(ctx context.Context) notify.Prefs {
	if s.db == nil {
		return notify.Prefs{}
	}
	raw, err := s.db.PushPrefs(ctx)
	if err != nil {
		log.Printf("notify: the choice of pushes is not readable, every push goes: %v", err)
		return notify.Prefs{}
	}
	return parsePushPrefs(raw, "")
}

func (s *Server) savePushPrefs(ctx context.Context, p notify.Prefs) (notify.Prefs, error) {
	p = p.Clean()
	raw, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	return p, s.db.SavePushPrefs(ctx, raw)
}

func (s *Server) requestDevice(r *http.Request) int64 {
	if s.auth == nil {
		return 0
	}
	return s.auth.CurrentDevice(r)
}

func (s *Server) requestDeviceName(ctx context.Context, device int64) string {
	if device <= 0 {
		return ""
	}
	if s.passkey != nil && s.passkey.Enabled() {
		if name := s.passkey.DeviceName(ctx, device); name != "" {
			return name
		}
	}
	if s.db == nil {
		return ""
	}
	name, err := s.db.DeviceName(ctx, device)
	if err != nil {
		log.Printf("notify: reading name of device %d: %v", device, err)
		return ""
	}
	return name
}

func (s *Server) devicePushPrefs(ctx context.Context, device int64) notify.Prefs {
	if s.db == nil {
		return notify.Prefs{}
	}
	if device <= 0 {
		return s.pushPrefs(ctx)
	}
	raw, err := s.db.DevicePushPrefs(ctx, device)
	if err != nil {
		log.Printf("notify: the choice of pushes for device %d is not readable, every push goes: %v", device, err)
		return notify.Prefs{}
	}
	return parsePushPrefs(raw, " for the device")
}

func (s *Server) saveDevicePushPrefs(ctx context.Context, device int64, p notify.Prefs) (notify.Prefs, error) {
	p = p.Clean()
	raw, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	if device <= 0 {
		return p, s.db.SavePushPrefs(ctx, raw)
	}
	return p, s.db.SaveDevicePushPrefs(ctx, device, raw)
}

// pushSources are what the choice of pushes can name: the contours with their
// projects, the stacks the panel sees, the rules, the probes, and the agents
// with their active turn-ending checks.
type pushSources struct {
	Contours   []pushContour    `json:"contours"`
	Stacks     []string         `json:"stacks"`
	Rules      []store.PushRule `json:"rules"`
	Probes     []pushProbe      `json:"probes"`
	Agents     []string         `json:"agents,omitempty"`
	TurnChecks []pushTurnCheck  `json:"turnChecks"`
}

type pushTurnCheck struct {
	Agent          string `json:"agent"`
	Model          string `json:"model"`
	Effort         string `json:"effort,omitempty"`
	Questions      bool   `json:"questions,omitempty"`
	Manual         bool   `json:"manual,omitempty"`
	Checklist      bool   `json:"checklist,omitempty"`
	ChecklistModel string `json:"checklistModel,omitempty"`
}

func (s *Server) pushTurnChecks() (enabled []string, checks []pushTurnCheck) {
	all := []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy}
	enabled = all
	if s.host != nil {
		if named, ok := s.host.Agents(); ok {
			enabled = make([]string, 0, len(all))
			for _, a := range all {
				if slices.Contains(named, a) {
					enabled = append(enabled, a)
				}
			}
		}
	}
	checks = make([]pushTurnCheck, 0, len(enabled))
	for _, a := range enabled {
		qOn := question.QuestionCheckEnabled(a)
		cOn := question.ChecklistCheckEnabled(a)
		if !qOn && !cOn {
			continue
		}
		qModel, qEffort := question.CheckModel(a, false)
		cModel, cEffort := question.CheckModel(a, true)
		model, effort := qModel, qEffort
		if !qOn {
			model, effort = cModel, cEffort
		}
		checkModel := ""
		if cOn && cModel != model {
			checkModel = cModel
		}
		checks = append(checks, pushTurnCheck{
			Agent:          a,
			Model:          model,
			Effort:         effort,
			Questions:      qOn,
			Manual:         qOn && a == schema.AgentClaude,
			Checklist:      cOn,
			ChecklistModel: checkModel,
		})
	}
	return enabled, checks
}

// pushContour is a contour the choice can name, by Key: the key its pushes
// carry (quietKey).
type pushContour struct {
	Name      string        `json:"name"`
	Key       string        `json:"key"`
	ConfigDir string        `json:"configDir"`
	Projects  []pushProject `json:"projects"`
}

type pushProject struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type pushProbe struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func (s *Server) apiPushPrefs(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "the choice of pushes needs the database", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	agents, turnChecks := s.pushTurnChecks()
	src := pushSources{
		Contours:   []pushContour{},
		Stacks:     []string{},
		Probes:     []pushProbe{},
		Agents:     agents,
		TurnChecks: turnChecks,
	}
	if profiles, err := s.db.Profiles(ctx); err == nil {
		for _, p := range profiles {
			c := pushContour{Name: p.Name, Key: quietKey(p), ConfigDir: p.ConfigDir, Projects: []pushProject{}}
			for _, g := range p.Groups {
				for _, pr := range g.Projects {
					c.Projects = append(c.Projects, pushProject{Name: pr.Name, Path: pr.Path})
				}
			}
			src.Contours = append(src.Contours, c)
		}
	}
	if s.watch != nil {
		src.Stacks = s.watch.Stacks()
		slices.Sort(src.Stacks)
	}
	rules, err := s.db.PushRules(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	src.Rules = rules
	if probes, err := s.db.Probes(ctx); err == nil {
		for _, p := range probes {
			if p.Enabled {
				src.Probes = append(src.Probes, pushProbe{ID: p.ID, Name: p.Name})
			}
		}
	}
	device := s.requestDevice(r)
	prefs := s.devicePushPrefs(ctx, device)
	if device > 0 {
		prefs.CheckQuestions = s.pushPrefs(ctx).CheckQuestions
	}
	resp := map[string]any{"prefs": prefs, "sources": src}
	if device > 0 {
		info := map[string]any{"id": device}
		if name := s.requestDeviceName(ctx, device); name != "" {
			info["name"] = name
		}
		resp["device"] = info
	}
	writeJSON(w, resp)
}

func (s *Server) apiPushPrefsSave(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "the choice of pushes needs the database", http.StatusServiceUnavailable)
		return
	}
	var p notify.Prefs
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
		http.Error(w, "the choice does not parse: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	device := s.requestDevice(r)
	if p.Plugins == nil {
		p.Plugins = s.devicePushPrefs(ctx, device).Plugins
	}
	if device > 0 && p.CheckQuestions != nil {
		if err := s.db.SaveCheckQuestions(ctx, *p.CheckQuestions); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	saved, err := s.saveDevicePushPrefs(ctx, device, p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if device > 0 {
		log.Printf("%s: the choice of pushes for device %d changed", auth.ClientIP(r), device)
	} else {
		log.Printf("%s: the choice of pushes changed", auth.ClientIP(r))
	}
	writeJSON(w, map[string]any{"prefs": saved})
}

// apiPushQuiet takes the button of a push: its source is turned off for the
// requesting device, and the push says so. The worker of the phone presses it,
// with the session of the panel it lives in.
func (s *Server) apiPushQuiet(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "the choice of pushes needs the database", http.StatusServiceUnavailable)
		return
	}
	device := s.requestDevice(r)
	if device < 0 {
		http.Error(w, "this session was opened with a token, and pushes hang on a device — sign in with a passkey", http.StatusForbidden)
		return
	}
	var q notify.Quiet
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&q); err != nil {
		http.Error(w, "the button does not parse: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	muted, ok := s.devicePushPrefs(ctx, device).Mute(q)
	if !ok {
		http.Error(w, "the button names nothing the choice knows", http.StatusBadRequest)
		return
	}
	saved, err := s.saveDevicePushPrefs(ctx, device, muted)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if device > 0 {
		log.Printf("%s: quieted from a push on device %d: %s %s", auth.ClientIP(r), device, q.What, q.Key)
	} else {
		log.Printf("%s: quieted from a push: %s %s", auth.ClientIP(r), q.What, q.Key)
	}
	writeJSON(w, map[string]any{"prefs": saved})
}
