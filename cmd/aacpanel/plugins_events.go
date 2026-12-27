package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/notify"
	"aacpanel/internal/plugin"
	"aacpanel/internal/store"
)

const (
	pluginPollTickInterval = 30 * time.Second
	pluginPollMinEvery     = 1 * time.Minute
	pluginPollConcurrency  = 4
)

type pluginEventPayload struct {
	Cursor string            `json:"cursor"`
	Events []pluginEventItem `json:"events"`
}

type pluginEventItem struct {
	Event     string                  `json:"event"`
	Key       string                  `json:"key"`
	Title     string                  `json:"title"`
	Body      string                  `json:"body"`
	URL       string                  `json:"url"`
	View      string                  `json:"view"`
	ViewArgs  map[string]any          `json:"viewArgs"`
	Relations *notify.PluginRelations `json:"relations"`
	At        string                  `json:"at"`
}

func (s *Server) runPluginPollLoop(ctx context.Context) {
	ticker := time.NewTicker(pluginPollTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollDuePluginEvents(ctx)
		}
	}
}

func (s *Server) pollDuePluginEvents(ctx context.Context) {
	if s.db == nil || s.exec == nil {
		return
	}
	instances, err := s.db.ListPluginInstances(ctx, 0)
	if err != nil || len(instances) == 0 {
		return
	}
	sem := make(chan struct{}, pluginPollConcurrency)
	var wg sync.WaitGroup
	for _, inst := range instances {
		m, err := parseStoredManifest(inst.Manifest)
		if err != nil || m.Poll == nil || len(m.Events) == 0 {
			continue
		}
		if !plugin.SupportsAPIVersion(inst.APIVersion, plugin.CurrentAPIVersion) {
			continue
		}
		every := time.Duration(m.Poll.EveryMin) * time.Minute
		if every < pluginPollMinEvery {
			every = pluginPollMinEvery
		}
		lastPoll := s.pluginRT().getPollAt(inst.ID)
		if lastPoll.IsZero() {
			if _, dbAt, ok, err := s.db.PluginPollCursor(ctx, inst.ID); err == nil && ok {
				lastPoll = dbAt
				s.pluginRT().setPollAt(inst.ID, dbAt)
			}
		}
		if !lastPoll.IsZero() && time.Since(lastPoll) < every {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(row store.PluginInstance, manifest *plugin.Manifest) {
			defer wg.Done()
			defer func() { <-sem }()
			callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if _, err := s.pollPluginEventsInstance(callCtx, row, manifest); err != nil {
				log.Printf("plugin poll %s: %v", row.ID, err)
			}
		}(inst, m)
	}
	wg.Wait()
}

func (s *Server) pollPluginEventsInstance(ctx context.Context, row store.PluginInstance, m *plugin.Manifest) (int, error) {
	if m.Poll == nil || len(m.Events) == 0 {
		return 0, nil
	}
	cursor, _, _, err := s.db.PluginPollCursor(ctx, row.ID)
	if err != nil {
		return 0, err
	}
	args := map[string]any{}
	if cursor != "" {
		args["cursor"] = cursor
	}
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpView,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Tool:       m.PollTool(),
		Args:       args,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		return 0, err
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(resp.ToolResult, &tr); err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		return 0, err
	}
	if err := plugin.ValidateEvents(tr.StructuredContent); err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		return 0, err
	}
	var payload pluginEventPayload
	if err := json.Unmarshal(tr.StructuredContent, &payload); err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		return 0, err
	}
	for i, ev := range payload.Events {
		if !m.HasEvent(ev.Event) {
			err := &plugin.ValidationError{
				Target: "events response",
				Fields: []plugin.FieldError{{
					Path:    fmt.Sprintf("events[%d].event", i),
					Message: fmt.Sprintf("unknown event id %q", ev.Event),
				}},
			}
			s.recordPluginErrorStatus(row.ID, err)
			return 0, err
		}
		if ev.View != "" {
			if _, ok := m.ViewByID(ev.View); !ok {
				err := &plugin.ValidationError{
					Target: "events response",
					Fields: []plugin.FieldError{{
						Path:    fmt.Sprintf("events[%d].view", i),
						Message: fmt.Sprintf("unknown view id %q", ev.View),
					}},
				}
				s.recordPluginErrorStatus(row.ID, err)
				return 0, err
			}
		}
	}

	now := time.Now().UTC()
	nextCursor := cursor
	if payload.Cursor != "" {
		nextCursor = payload.Cursor
	}

	records := make([]store.PluginEventRecord, len(payload.Events))
	sendPeer := make([]bool, len(payload.Events))
	if len(payload.Events) > 0 {
		savedPush := map[string]bool{}
		if len(row.PushPrefs) > 0 {
			_ = json.Unmarshal(row.PushPrefs, &savedPush)
		}
		pushMap := effectivePushPrefs(m, savedPush)

		hasPeerKey := false
		if k, kerr := s.db.HasActivePeerKey(ctx); kerr == nil {
			hasPeerKey = k
		}

		subPrefsRaw, subErr := s.db.SubscribedPushPrefs(ctx)
		var subPrefs []notify.Prefs
		if subErr != nil {
			log.Printf("plugin poll %s: reading subscribed device push prefs: %v", row.ID, subErr)
		} else {
			subPrefs = make([]notify.Prefs, 0, len(subPrefsRaw))
			for id, raw := range subPrefsRaw {
				subPrefs = append(subPrefs, parsePushPrefs(raw, fmt.Sprintf(" for device %d", id)))
			}
		}

		for i, ev := range payload.Events {
			defaultOff := !pushMap[ev.Event]
			wantPush := false
			if subErr != nil {
				wantPush = !defaultOff
			} else {
				probe := notify.Message{
					Kind:             notify.KindPlugin,
					Plugin:           &notify.PluginPush{Instance: row.ID, Event: ev.Event},
					PluginDefaultOff: defaultOff,
				}
				for _, p := range subPrefs {
					if p.Allows(probe) {
						wantPush = true
						break
					}
				}
			}
			// Records track local device delivery; default-on events still go to
			// Sender when an active peer key exists so a node with no subscriptions publishes them.
			sendPeer[i] = !defaultOff && hasPeerKey
			records[i] = store.PluginEventRecord{
				EventID:  ev.Event,
				EventKey: ev.Key,
				Title:    ev.Title,
				Pushed:   wantPush,
			}
		}
	}

	// Commit events and cursor together before publishing pushes: a failed write
	// rolls back both so the next poll retries instead of skipping unseen events.
	inserted, err := s.db.CommitPluginPoll(ctx, row.ID, nextCursor, now, records)
	if err != nil {
		return 0, err
	}
	s.pluginRT().setPollAt(row.ID, now)

	if s.push == nil {
		return 0, nil
	}
	hasPush := false
	for i, ok := range inserted {
		if ok && (records[i].Pushed || sendPeer[i]) {
			hasPush = true
			break
		}
	}
	if !hasPush {
		return 0, nil
	}
	contourKey := s.contourQuietKey(ctx, row.ProfileID)
	pushed := 0
	for i, ev := range payload.Events {
		if !inserted[i] || (!records[i].Pushed && !sendPeer[i]) {
			continue
		}
		msg := s.buildPluginEventMessage(ctx, row, m, contourKey, ev)
		s.push.Send(msg)
		if records[i].Pushed {
			pushed++
		}
	}
	return pushed, nil
}

func (s *Server) buildPluginEventMessage(ctx context.Context, row store.PluginInstance, m *plugin.Manifest, contourKey string, ev pluginEventItem) notify.Message {
	savedPush := map[string]bool{}
	if len(row.PushPrefs) > 0 {
		_ = json.Unmarshal(row.PushPrefs, &savedPush)
	}
	pushMap := effectivePushPrefs(m, savedPush)
	relSession, taskProject, taskNumber := s.resolvePluginEventRelations(ctx, row, ev.Relations)
	title := ev.Title
	if m.Name != "" && !strings.HasPrefix(title, m.Name) {
		title = m.Name + " · " + ev.Title
	}
	body := strings.TrimSpace(ev.Body)
	if body == "" {
		body = ev.Title
	}
	watch := []string{"plugin:" + row.ID}
	if relSession != "" {
		watch = append(watch, relSession)
	}
	return notify.Message{
		Title:            title,
		Body:             body,
		Tag:              fmt.Sprintf("plugin:%s:%s", row.ID, ev.Key),
		Severity:         notify.Warning,
		Kind:             notify.KindPlugin,
		Source:           notify.Source{Contour: contourKey, Name: m.Name},
		Screen:           pluginPushScreen(row.ID, row.ContourName, ev.View, ev.ViewArgs),
		Watch:            watch,
		PluginDefaultOff: !pushMap[ev.Event],
		Plugin: &notify.PluginPush{
			Instance:    row.ID,
			Plugin:      row.PluginID,
			Contour:     row.ContourName,
			Event:       ev.Event,
			Key:         ev.Key,
			View:        ev.View,
			ViewArgs:    ev.ViewArgs,
			URL:         ev.URL,
			Relations:   ev.Relations,
			Session:     relSession,
			TaskProject: taskProject,
			TaskNumber:  taskNumber,
		},
	}
}

func (s *Server) contourQuietKey(ctx context.Context, profileID int) string {
	if s.db == nil || profileID <= 0 {
		return ""
	}
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		return ""
	}
	for _, p := range profiles {
		if p.ID == profileID {
			return quietKey(p)
		}
	}
	return ""
}

func (s *Server) resolvePluginEventRelations(ctx context.Context, row store.PluginInstance, rel *notify.PluginRelations) (sessionName string, taskProject int, taskNumber int64) {
	if rel == nil {
		return "", 0, 0
	}
	if rel.Branch != "" && s.host != nil {
		pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
		for _, ls := range pctx.Sessions {
			if ls.Branch == rel.Branch {
				sessionName = ls.Name
				break
			}
		}
	}
	if rel.ExternalKey != "" && s.db != nil {
		page, err := s.db.Tasks(ctx, store.TaskFilter{
			ContourID: row.ProfileID,
			External:  rel.ExternalKey,
			Limit:     1,
		})
		if err == nil && len(page.Tasks) > 0 {
			task := page.Tasks[0]
			taskProject = task.ProjectID
			taskNumber = task.Number
			if sessionName == "" && task.Session != "" {
				sessionName = task.Session
			}
		}
	}
	return sessionName, taskProject, taskNumber
}

func pluginPushScreen(instanceID, contour, view string, viewArgs map[string]any) string {
	q := url.Values{}
	q.Set("instance", instanceID)
	if contour != "" {
		q.Set("contour", contour)
	}
	if view != "" {
		q.Set("view", view)
	}
	if len(viewArgs) > 0 {
		if raw, err := json.Marshal(viewArgs); err == nil {
			q.Set("viewArgs", string(raw))
		}
	}
	return "/app?" + q.Encode()
}
