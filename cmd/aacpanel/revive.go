package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/heavy"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/notify"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type reviveConfig struct {
	Reserve, Session         uint64
	SlicePercent             uint64
	PSI                      float64
	Wait, Alive, Poll, Delay time.Duration
}

func readReviveConfig() (reviveConfig, error) {
	c := reviveConfig{SlicePercent: 90, PSI: 5, Wait: 5 * time.Minute, Alive: 2 * time.Minute, Poll: 2 * time.Second, Delay: 10 * time.Minute}
	for _, s := range []struct {
		key, def string
		to       *uint64
	}{
		{"AACP_REVIVE_RESERVE", "2G", &c.Reserve}, {"AACP_REVIVE_SESSION_MEMORY", "768M", &c.Session},
	} {
		v, ok := hostcfg.SizeBytes(env(s.key, s.def))
		if !ok || v == 0 {
			return c, fmt.Errorf("%s must be a positive memory size", s.key)
		}
		*s.to = v
	}
	var err error
	if c.SlicePercent, err = strconv.ParseUint(env("AACP_REVIVE_SLICE_PERCENT", "90"), 10, 64); err != nil || c.SlicePercent == 0 || c.SlicePercent > 100 {
		return c, fmt.Errorf("AACP_REVIVE_SLICE_PERCENT must be between 1 and 100")
	}
	if c.PSI, err = strconv.ParseFloat(env("AACP_REVIVE_MEMORY_PSI", "5"), 64); err != nil || math.IsNaN(c.PSI) || c.PSI <= 0 || c.PSI > 100 {
		return c, fmt.Errorf("AACP_REVIVE_MEMORY_PSI must be above zero and at most 100")
	}
	for _, s := range []struct {
		key string
		to  *time.Duration
	}{
		{"AACP_REVIVE_WAIT", &c.Wait}, {"AACP_REVIVE_ALIVE_WAIT", &c.Alive}, {"AACP_REVIVE_POLL", &c.Poll},
	} {
		if *s.to, err = envDuration(s.key, *s.to); err != nil {
			return c, err
		}
		if *s.to <= 0 {
			return c, fmt.Errorf("%s must be positive", s.key)
		}
	}
	if c.Delay, err = envDuration("AACP_REVIVE_DELAY", c.Delay); err != nil {
		return c, err
	}
	if c.Delay < 0 {
		return c, fmt.Errorf("AACP_REVIVE_DELAY must not be negative")
	}
	return c, nil
}

type reviver struct {
	srv          *Server
	config       reviveConfig
	read         func(time.Time) (livingSnapshot, error)
	measure      func(context.Context) (*action.Headroom, error)
	beforeResume func(context.Context, store.LivingSession) (bool, error)
	boot         string
	sleep        bool
}

func (r *reviver) wait(ctx context.Context) error {
	t := time.NewTimer(r.config.Poll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Server) runRevival(ctx context.Context, c reviveConfig) {
	if s.exec == nil {
		return
	}
	s.runRevivalWith(ctx, &reviver{srv: s, config: c, read: s.livingSnapshot, measure: s.exec.Headroom})
}

func (s *Server) runRevivalWith(ctx context.Context, r *reviver) {
	lastErr := ""
	for ctx.Err() == nil {
		snap, err := r.read(time.Now())
		var room *action.Headroom
		if err == nil {
			room, err = r.measure(ctx)
		}
		if err == nil && (room.BootID == "" || room.BootID != snap.BootID) {
			err = fmt.Errorf("the executor and the census do not name the same host boot")
		}
		if err == nil {
			err = s.keepLiving(ctx, time.Now())
		}
		if err != nil {
			if err.Error() != lastErr {
				log.Printf("reboot recovery waits: %v", err)
				lastErr = err.Error()
			}
			if r.wait(ctx) != nil {
				return
			}
			continue
		}
		hostID, err := s.db.HostID(ctx, s.hostName)
		if err != nil {
			if r.wait(ctx) != nil {
				return
			}
			continue
		}
		previous, rows, claimed, err := s.db.ClaimRevival(ctx, hostID, snap.BootID)
		if err != nil {
			log.Printf("reboot recovery claim: %v", err)
			if r.wait(ctx) != nil {
				return
			}
			continue
		}
		if claimed && previous == "" {
			return
		}
		if !claimed {
			var pending bool
			rows, pending, err = s.db.PendingRevival(ctx, hostID, snap.BootID)
			if err != nil {
				log.Printf("reboot recovery pending: %v", err)
				if r.wait(ctx) != nil {
					return
				}
				continue
			}
			if !pending {
				return
			}
		}
		if local, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
			log.Printf("reboot recovery: container boot identity matches the host: %t", strings.TrimSpace(string(local)) == snap.BootID)
		}
		r.boot = snap.BootID
		r.beforeResume = func(ctx context.Context, row store.LivingSession) (bool, error) {
			return s.db.MarkRevivalAttempted(ctx, hostID, snap.BootID, row.Conversation)
		}
		total, raised, failed, completed := r.recoverPhased(ctx, rows)
		if !completed || ctx.Err() != nil {
			return
		}
		if err := s.db.FinishRevival(ctx, hostID, snap.BootID); err != nil {
			log.Printf("reboot recovery finish: %v", err)
		}
		message := notify.RevivalMessage(snap.BootID, total, raised, failed)
		log.Printf("reboot recovery: %s", message.Body)
		if s.pushPrefs(ctx).Allows(message) {
			s.push.Send(message)
		}
		return
	}
}

func liveConversation(s livingSnapshot, id string) (livingRow, bool) {
	for _, row := range s.Sessions {
		if row.SessionID == id {
			return row, true
		}
	}
	return livingRow{}, false
}

func (r *reviver) census() (livingSnapshot, error) {
	snap, err := r.read(time.Now())
	if err == nil && snap.BootID != r.boot {
		err = fmt.Errorf("the host boot changed during recovery")
	}
	return snap, err
}

func revivePolicy(list []store.Profile, row store.LivingSession) (enabled, atOnce bool, err error) {
	var contour, group, project map[string]any
	for _, profile := range list {
		if ofContour(profile, row.ConfigDir) || ((row.ConfigDir == "" || row.Agent == schema.AgentAgy) && row.Contour != "" && row.Contour == profile.Name) {
			if err := json.Unmarshal(profile.Launch, &contour); err != nil {
				return false, false, err
			}
			break
		}
	}
	if found, ok := projectByID(list, row.ProjectID); ok {
		if err := json.Unmarshal(found.profile.Launch, &contour); err != nil {
			return false, false, err
		}
		if raw := found.groupLaunch(); len(raw) > 0 {
			if err := json.Unmarshal(raw, &group); err != nil {
				return false, false, err
			}
		}
		if err := json.Unmarshal(found.project.Launch, &project); err != nil {
			return false, false, err
		}
	}
	enabled = true
	for _, v := range schema.Effective(nil, contour, group, project) {
		switch v.Key {
		case "reviveAfterReboot":
			enabled, _ = v.Value.(bool)
		case "reviveAtOnce":
			atOnce, _ = v.Value.(bool)
		}
	}
	return enabled, atOnce, nil
}

func (r *reviver) planPhases(ctx context.Context, rows []store.LivingSession) (immediate, delayed []store.LivingSession, err error) {
	list, err := r.srv.db.Profiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	snap, err := r.census()
	if err != nil {
		return nil, nil, err
	}
	immediate = []store.LivingSession{}
	delayed = []store.LivingSession{}
	pauses, err := r.srv.sessionPauses(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if p, ok := pauseConversation(pauses, row.Conversation); ok && p.Sleeping {
			continue
		}
		if row.Outside {
			continue
		}
		if _, alive := liveConversation(snap, row.Conversation); alive {
			continue
		}
		enabled, atOnce, err := revivePolicy(list, row)
		if err != nil {
			return nil, nil, err
		}
		if !enabled {
			continue
		}
		if atOnce && row.Parent == "" && row.ParentConversation == "" {
			immediate = append(immediate, row)
		} else {
			delayed = append(delayed, row)
		}
	}
	return immediate, delayed, nil
}

func (r *reviver) candidates(ctx context.Context, rows []store.LivingSession) ([]store.LivingSession, error) {
	immediate, delayed, err := r.planPhases(ctx, rows)
	if err != nil {
		return nil, err
	}
	return append(immediate, delayed...), nil
}

// Capacity uses exactly the queue's admission calculation, including growth
// reserved for heavy runs. A newly resumed batch reserves one session's
// allowance per member until the next complete census sees all of them.
func (r *reviver) capacity(ctx context.Context, n int) (int, error) {
	wait, cancel := context.WithTimeout(ctx, r.config.Wait)
	defer cancel()
	why := "host headroom is not available"
	for {
		room, err := r.measure(wait)
		if err == nil && room.BootID != r.boot {
			return 0, fmt.Errorf("the host boot changed during recovery")
		}
		if err == nil {
			limits := heavy.Limits{Reserve: r.config.Reserve, Budget: room.High / 100 * r.config.SlicePercent, MemoryPressure: r.config.PSI}
			asks := make([]uint64, min(n, 5))
			for i := range asks {
				asks[i] = r.config.Session
			}
			goes, blocked := heavy.Admit(limits, room.Measure, asks)
			if len(goes) > 0 {
				return len(goes), nil
			}
			why = blocked
		} else {
			why = err.Error()
		}
		if r.wait(wait) != nil {
			return 0, fmt.Errorf("headroom did not recover: %s", why)
		}
	}
}

func (r *reviver) waitAlive(ctx context.Context, batch []store.LivingSession) (map[string]livingRow, error) {
	wait, cancel := context.WithTimeout(ctx, r.config.Alive)
	defer cancel()
	live := map[string]livingRow{}
	for {
		snap, err := r.census()
		if err == nil {
			live = map[string]livingRow{}
			for _, row := range batch {
				if found, ok := liveConversation(snap, row.Conversation); ok {
					live[row.Conversation] = found
				}
			}
			if len(live) == len(batch) {
				return live, nil
			}
		}
		if r.wait(wait) != nil {
			return live, fmt.Errorf("the previous batch did not appear in a fresh census")
		}
	}
}

func (r *reviver) waitDelay(ctx context.Context) error {
	if r.config.Delay <= 0 {
		return nil
	}
	waiting := false
	lastErr := ""
	for {
		room, err := r.measure(ctx)
		if err == nil {
			if room.BootID != r.boot {
				return fmt.Errorf("the host boot changed during recovery")
			}
			if room.Uptime >= r.config.Delay {
				return nil
			}
			lastErr = ""
			if !waiting {
				log.Printf("reboot recovery waits until host uptime reaches %s (now %s)", r.config.Delay, room.Uptime.Truncate(time.Second))
				waiting = true
			}
		} else if ctx.Err() == nil && err.Error() != lastErr {
			log.Printf("reboot recovery waits: %v", err)
			lastErr = err.Error()
		}
		if err := r.wait(ctx); err != nil {
			return err
		}
	}
}

func (r *reviver) recoverPhased(ctx context.Context, rows []store.LivingSession) (total, raised int, failed []string, completed bool) {
	r.srv.pauseMu.Lock()
	immediate, delayed, err := r.planPhases(ctx, rows)
	if err != nil {
		r.srv.pauseMu.Unlock()
		if ctx.Err() != nil {
			return 0, 0, nil, false
		}
		return len(rows), 0, []string{err.Error()}, true
	}
	if len(immediate) > 0 {
		t1, r1, f1 := r.raise(ctx, immediate, len(immediate), r.afterRevive)
		total += t1
		raised += r1
		failed = append(failed, f1...)
	}
	// Release pauseMu before waiting on host uptime so live pauses and cap
	// restarts keep running while reboot recovery waits for the threshold.
	r.srv.pauseMu.Unlock()
	if ctx.Err() != nil {
		return total, raised, failed, false
	}
	if len(delayed) > 0 {
		if err := r.waitDelay(ctx); err != nil {
			if ctx.Err() == nil {
				log.Printf("reboot recovery waits: %v", err)
			}
			return total, raised, failed, false
		}
		r.srv.pauseMu.Lock()
		t2, r2, f2 := r.recover(ctx, delayed)
		r.srv.pauseMu.Unlock()
		if ctx.Err() != nil {
			return total, raised, failed, false
		}
		total += t2
		raised += r2
		failed = append(failed, f2...)
	}
	return total, raised, failed, true
}

func (r *reviver) recover(ctx context.Context, rows []store.LivingSession) (total, raised int, failed []string) {
	pending, err := r.candidates(ctx, rows)
	if err != nil {
		return len(rows), 0, []string{err.Error()}
	}
	total, raised, more := r.raise(ctx, pending, len(pending), r.afterRevive)
	return total, raised, append(failed, more...)
}

// resumeParams resumes a conversation of claude by its id and name, a thread
// of codex through the daemon of its home named by its contour, and a Gemini
// conversation by its id, contour, name and working-contour account (if any).
func resumeParams(row store.LivingSession) map[string]any {
	switch row.Agent {
	case schema.AgentCodex:
		return map[string]any{"session": row.Conversation, "agent": action.ResumeCodex, "contour": row.Contour}
	case schema.AgentAgy:
		out := map[string]any{"session": row.Conversation, "agent": action.ResumeAgy, "contour": row.Contour, "name": row.Session}
		if _, agent, name, ok := contourhome.Parse(row.ConfigDir); ok && agent == schema.AgentAgy {
			out["account"] = name
		}
		return out
	default:
		return map[string]any{"session": row.Conversation, "name": row.Session}
	}
}

// Sleep and reboot recovery share admission and census confirmation. A group
// wakes parents first; a child waking alone can leave its parent asleep.
func (r *reviver) raise(ctx context.Context, pending []store.LivingSession, total int, after func(context.Context, store.LivingSession, livingRow) error) (int, int, []string) {
	r.srv.raiseMu.Lock()
	defer r.srv.raiseMu.Unlock()
	raised := 0
	var failed []string
	for len(pending) > 0 {
		n, err := r.capacity(ctx, len(pending))
		if err != nil {
			for _, row := range pending {
				failed = append(failed, row.Session+": "+err.Error())
			}
			break
		}
		batch := []store.LivingSession{}
		next := []store.LivingSession{}
		for _, row := range pending {
			snap, err := r.census()
			if err == nil && row.ParentConversation != "" {
				if _, alive := liveConversation(snap, row.ParentConversation); !alive {
					waiting := false
					for _, parent := range pending {
						if parent.Conversation == row.ParentConversation {
							waiting = true
							break
						}
					}
					if waiting {
						next = append(next, row)
						continue
					}
				}
			}
			if len(batch) >= n {
				next = append(next, row)
				continue
			}
			if err == nil {
				if current, alive := liveConversation(snap, row.Conversation); alive {
					// A process that appears while admission waits may still be
					// frozen. Census presence alone does not prove it is awake.
					err = r.srv.thawPause(ctx, current.LiveSession)
					if err == nil {
						err = after(ctx, row, current)
					}
					if err != nil {
						failed = append(failed, row.Session+": "+err.Error())
					} else {
						raised++
					}
					continue
				}
			}
			if err == nil && r.beforeResume != nil {
				var ok bool
				ok, err = r.beforeResume(ctx, row)
				if err == nil && !ok {
					total--
					continue
				}
			}
			if err == nil {
				resumeCtx := ctx
				if r.sleep {
					resumeCtx = context.WithValue(ctx, sleepResumeKey{}, row)
					resumeCtx = context.WithValue(resumeCtx, automaticActionKey{}, "session wake")
				}
				err = r.srv.automaticAction(resumeCtx, string(action.SessionResume), row.Session, resumeParams(row))
			}
			if err != nil {
				failed = append(failed, row.Session+": "+err.Error())
				continue
			}
			batch = append(batch, row)
		}
		if len(next) == len(pending) {
			for _, row := range next {
				failed = append(failed, row.Session+": parent did not become live")
			}
			break
		}
		pending = next
		live, aliveErr := r.waitAlive(ctx, batch)
		for _, row := range batch {
			current, ok := live[row.Conversation]
			if !ok {
				failed = append(failed, row.Session+": did not become live")
				continue
			}
			if err := after(ctx, row, current); err != nil {
				failed = append(failed, row.Session+": "+err.Error())
				continue
			}
			raised++
		}
		if aliveErr != nil {
			for _, row := range pending {
				failed = append(failed, row.Session+": "+aliveErr.Error())
			}
			break
		}
	}
	return total, raised, failed
}

func (r *reviver) restorePause(ctx context.Context, row store.LivingSession, current livingRow) (bool, error) {
	if pauses, err := r.srv.sessionPauses(ctx); err != nil {
		return false, err
	} else if p, ok := pauseConversation(pauses, row.Conversation); ok {
		if p.Until == nil || p.Until.After(time.Now()) {
			return true, nil
		}
		result, err := r.srv.applyPause(automaticRequest(ctx), action.Pause{Project: row.ProjectID, Resume: true}, []pauseSession{{LiveSession: current.LiveSession}}, row.Session, map[string]any{"resume": true}, time.Time{})
		if err != nil {
			return false, err
		}
		if len(result.Failed) > 0 {
			return false, fmt.Errorf("%s", result.Failed[0]["error"])
		}
		return true, nil
	}
	if len(row.Pause) == 0 || string(row.Pause) == "null" {
		return false, nil
	}
	var alarm pauseAlarm
	if err := json.Unmarshal(row.Pause, &alarm); err != nil {
		return false, err
	}
	p := action.Pause{Project: row.ProjectID, Session: current.Name}
	var until time.Time
	if alarm.Name == action.PauseNoEndAlarm {
		p.NoEnd = true
	} else {
		var err error
		until, err = time.Parse(time.RFC3339, alarm.Next)
		if err != nil {
			return false, err
		}
		if !until.After(time.Now()) {
			p.Resume = true
			until = time.Time{}
		} else {
			p.Until = alarm.Next
		}
	}
	params := map[string]any{"project": p.Project, "session": p.Session, "resume": p.Resume, "noEnd": p.NoEnd, "until": p.Until}
	// Resolve the live scope as for a pause. Continue after a reboot has no
	// alarm yet, so it sends the same continuation without cancelling one.
	selecting := p
	selecting.Resume = false
	targets, label, err := r.srv.pauseTargets(ctx, selecting)
	if err != nil {
		return false, err
	}
	if len(targets) == 0 {
		return false, fmt.Errorf("the restored session is no longer in its project")
	}
	result, err := r.srv.applyPause(automaticRequest(ctx), p, targets, label, params, until)
	if err != nil {
		return false, err
	}
	if len(result.Failed) > 0 {
		return false, fmt.Errorf("%s", result.Failed[0]["error"])
	}
	return true, nil
}

func (r *reviver) afterRevive(ctx context.Context, row store.LivingSession, current livingRow) error {
	paused, err := r.restorePause(ctx, row, current)
	if err != nil {
		return fmt.Errorf("pause: %w", err)
	}
	if paused || row.Waiting {
		return nil
	}
	if !row.Busy && len(row.Work) == 0 && row.ShutdownSaved == nil {
		return nil
	}
	text := action.ContinuationMessage(action.Interruption{
		Cause:         action.InterruptReboot,
		At:            row.SeenAt,
		Busy:          row.Busy,
		ActiveStep:    row.ActiveStep,
		Work:          row.Work,
		ShutdownSaved: row.ShutdownSaved,
	})
	target := current.Name
	if target == "" {
		target = row.Session
	}
	// runRevival holds pauseMu, so bypass pausedAction to avoid deadlocking if
	// another session is asleep; a paused session already returned above.
	sendCtx := context.WithValue(ctx, sleepActionKey{}, true)
	sendCtx = context.WithValue(sendCtx, automaticActionKey{}, "reboot recovery")
	if err := r.srv.automaticAction(sendCtx, string(action.SessionSend), target, map[string]any{"text": text}); err != nil {
		return fmt.Errorf("continue: %w", err)
	}
	return nil
}
