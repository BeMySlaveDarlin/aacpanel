package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

const (
	shutdownStateIdle      = "idle"
	shutdownStateRunning   = "running"
	shutdownStateDone      = "done"
	shutdownStateCancelled = "cancelled"

	shutdownWorkers     = 5
	shutdownCallTimeout = 30 * time.Second
	shutdownCensusWait  = 15 * time.Second
)

type shutdownConfig struct {
	unit       time.Duration
	warnBefore time.Duration
	pollEvery  time.Duration
	stopGrace  time.Duration
	now        func() time.Time
}

type shutdownFailure struct {
	Session string `json:"session"`
	Phase   string `json:"phase"`
	Error   string `json:"error"`
}

type shutdownSession struct {
	Conversation string
	Session      string
	Ready        bool
	ReadyAt      time.Time
	Warned       bool
	SendError    string
	WarnError    string
}

type shutdownSnapshot struct {
	State       string            `json:"state"`
	Minutes     int               `json:"minutes,omitempty"`
	StartedAt   *time.Time        `json:"startedAt,omitempty"`
	Deadline    *time.Time        `json:"deadline,omitempty"`
	WarnAt      *time.Time        `json:"warnAt,omitempty"`
	FinishedAt  *time.Time        `json:"finishedAt,omitempty"`
	AllReady    bool              `json:"allReady"`
	Ready       []string          `json:"ready"`
	Waiting     []string          `json:"waiting"`
	Unfinished  []string          `json:"unfinished"`
	Failed      []shutdownFailure `json:"failed,omitempty"`
	CensusSaved bool              `json:"censusSaved"`
	CensusError string            `json:"censusError,omitempty"`
	Detail      string            `json:"detail,omitempty"`
}

type shutdownRun struct {
	ID          int64
	State       string
	Minutes     int
	StartedAt   time.Time
	Deadline    time.Time
	WarnAt      time.Time
	FinishedAt  time.Time
	BootID      string
	Device      string
	CensusSaved bool
	CensusError string
	Detail      string
	Order       []string
	Targets     map[string]*shutdownSession
	warnDone    bool
	callSeq     atomic.Int64
	cancel      context.CancelFunc
	done        chan struct{}
	doneOnce    sync.Once
	readyCh     chan struct{}
}

func (s *Server) shutdownUnit() time.Duration {
	if s.shutdownConfig.unit > 0 {
		return s.shutdownConfig.unit
	}
	return time.Minute
}

func (s *Server) shutdownWarnBefore() time.Duration {
	if s.shutdownConfig.warnBefore > 0 {
		return s.shutdownConfig.warnBefore
	}
	return time.Minute
}

func (s *Server) shutdownPollEvery() time.Duration {
	if s.shutdownConfig.pollEvery > 0 {
		return s.shutdownConfig.pollEvery
	}
	return 2 * time.Second
}

func (s *Server) shutdownStopGrace() time.Duration {
	if s.shutdownConfig.stopGrace > 0 {
		return s.shutdownConfig.stopGrace
	}
	return time.Second
}

func (s *Server) shutdownNow() time.Time {
	if s.shutdownConfig.now != nil {
		return s.shutdownConfig.now()
	}
	return time.Now()
}

func (r *shutdownRun) closeDone() {
	r.doneOnce.Do(func() {
		close(r.done)
	})
}

func (r *shutdownRun) notifyReady() {
	select {
	case r.readyCh <- struct{}{}:
	default:
	}
}

func (r *shutdownRun) allReadyLocked() bool {
	for _, conv := range r.Order {
		if t := r.Targets[conv]; t != nil && !t.Ready {
			return false
		}
	}
	return true
}

func (r *shutdownRun) detailLocked() string {
	readyCount := 0
	var waiting []string
	for _, conv := range r.Order {
		t := r.Targets[conv]
		if t == nil {
			continue
		}
		if t.Ready {
			readyCount++
		} else {
			waiting = append(waiting, t.Session)
		}
	}
	total := len(r.Order)
	switch r.State {
	case shutdownStateCancelled:
		return fmt.Sprintf("cancelled — %d of %d saved", readyCount, total)
	case shutdownStateDone:
		if len(waiting) == 0 {
			if total == 0 {
				return "ready — no live sessions"
			}
			return fmt.Sprintf("ready — all %d sessions saved", total)
		}
		return fmt.Sprintf("finished — %d saved, unfinished: %s", readyCount, strings.Join(waiting, ", "))
	default:
		if total == 0 {
			return "ready — no live sessions"
		}
		return fmt.Sprintf("notified %d session(s); %d ready, waiting on: %s", total, readyCount, strings.Join(waiting, ", "))
	}
}

func (r *shutdownRun) snapshotLocked() shutdownSnapshot {
	started := r.StartedAt
	deadline := r.Deadline
	warnAt := r.WarnAt
	snap := shutdownSnapshot{
		State:       r.State,
		Minutes:     r.Minutes,
		StartedAt:   &started,
		Deadline:    &deadline,
		WarnAt:      &warnAt,
		Ready:       []string{},
		Waiting:     []string{},
		Unfinished:  []string{},
		CensusSaved: r.CensusSaved,
		CensusError: r.CensusError,
		Detail:      r.detailLocked(),
	}
	if !r.FinishedAt.IsZero() {
		finished := r.FinishedAt
		snap.FinishedAt = &finished
	}
	for _, conv := range r.Order {
		t := r.Targets[conv]
		if t == nil {
			continue
		}
		if t.Ready {
			snap.Ready = append(snap.Ready, t.Session)
		} else if r.State == shutdownStateDone {
			snap.Unfinished = append(snap.Unfinished, t.Session)
		} else {
			snap.Waiting = append(snap.Waiting, t.Session)
		}
		if t.SendError != "" {
			snap.Failed = append(snap.Failed, shutdownFailure{Session: t.Session, Phase: "notify", Error: t.SendError})
		}
		if t.WarnError != "" {
			snap.Failed = append(snap.Failed, shutdownFailure{Session: t.Session, Phase: "warn", Error: t.WarnError})
		}
	}
	snap.AllReady = r.State == shutdownStateDone && len(snap.Unfinished) == 0
	return snap
}

func (s *Server) shutdownSnapshot() *shutdownSnapshot {
	if s == nil {
		return nil
	}
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	if s.shutdown == nil {
		return nil
	}
	snap := s.shutdown.snapshotLocked()
	return &snap
}

func (s *Server) apiShutdown(w http.ResponseWriter, r *http.Request) {
	if snap := s.shutdownSnapshot(); snap != nil {
		writeJSON(w, snap)
		return
	}
	writeJSON(w, shutdownSnapshot{
		State:      shutdownStateIdle,
		Ready:      []string{},
		Waiting:    []string{},
		Unfinished: []string{},
		Detail:     "no shutdown in progress",
	})
}

func (s *Server) shutdownTargets(ctx context.Context) (string, []livingRow, error) {
	raw, err := s.host.Raw()
	if err != nil {
		return "", nil, err
	}
	var snap livingSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return "", nil, err
	}
	pauses, err := s.sessionPauses(ctx)
	if err != nil {
		return "", nil, err
	}
	sleeping := make(map[string]bool, len(pauses))
	for _, p := range pauses {
		if p.Sleeping && p.Conversation != "" {
			sleeping[p.Conversation] = true
		}
	}
	seen := make(map[string]bool, len(snap.Sessions))
	targets := make([]livingRow, 0, len(snap.Sessions))
	for _, row := range snap.Sessions {
		if row.SessionID == "" || row.Name == "" || row.Outside || row.Transport == "bg" || sleeping[row.SessionID] {
			continue
		}
		if seen[row.SessionID] {
			continue
		}
		seen[row.SessionID] = true
		targets = append(targets, row)
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Name != targets[j].Name {
			return targets[i].Name < targets[j].Name
		}
		return targets[i].SessionID < targets[j].SessionID
	})
	return snap.BootID, targets, nil
}

func (s *Server) hostShutdown(w http.ResponseWriter, r *http.Request, params map[string]any) {
	if s.db == nil || s.exec == nil || s.host == nil {
		http.Error(w, "the host shutdown needs the database, executor and connected host", http.StatusServiceUnavailable)
		return
	}
	var req action.Shutdown
	if len(params) > 0 {
		raw, err := json.Marshal(params)
		if err == nil {
			err = json.Unmarshal(raw, &req)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if _, err := req.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Cancel {
		s.cancelShutdown(w, r)
		return
	}

	minutes := req.Minutes
	if minutes == 0 {
		minutes = action.DefaultShutdownMinutes
	}
	unit := s.shutdownUnit()
	dur := time.Duration(minutes) * unit
	warnBefore := s.shutdownWarnBefore()

	s.shutdownMu.Lock()
	if s.shutdown != nil && s.shutdown.State == shutdownStateRunning {
		s.shutdownMu.Unlock()
		http.Error(w, "a host shutdown is already running", http.StatusConflict)
		return
	}
	s.shutdownMu.Unlock()

	bootID, rows, err := s.shutdownTargets(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}

	id, err := s.logActionAttempt(r, string(action.HostShutdown), "host", params)
	if err != nil {
		historyError(w, err)
		return
	}

	started := s.shutdownNow()
	deadline := started.Add(dur)
	warnAt := started.Add(dur / 2)
	if dur > warnBefore {
		warnAt = deadline.Add(-warnBefore)
	}

	bgCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	run := &shutdownRun{
		ID:        id,
		State:     shutdownStateRunning,
		Minutes:   minutes,
		StartedAt: started,
		Deadline:  deadline,
		WarnAt:    warnAt,
		BootID:    bootID,
		Device:    s.deviceName(r),
		Order:     make([]string, 0, len(rows)),
		Targets:   make(map[string]*shutdownSession, len(rows)),
		cancel:    cancel,
		done:      make(chan struct{}),
		readyCh:   make(chan struct{}, 1),
	}
	for _, row := range rows {
		run.Order = append(run.Order, row.SessionID)
		run.Targets[row.SessionID] = &shutdownSession{
			Conversation: row.SessionID,
			Session:      row.Name,
		}
	}

	s.shutdownMu.Lock()
	if s.shutdown != nil && s.shutdown.State == shutdownStateRunning {
		s.shutdownMu.Unlock()
		cancel()
		const msg = "a host shutdown is already running"
		_ = s.db.LogResult(context.WithoutCancel(r.Context()), id, store.ActionOutcome{Result: store.ActionRejected, Error: msg})
		http.Error(w, msg, http.StatusConflict)
		return
	}
	s.shutdown = run
	s.shutdownMu.Unlock()

	if len(rows) == 0 {
		s.finishShutdown(bgCtx, run)
		cancel()
		s.shutdownMu.Lock()
		snap := run.snapshotLocked()
		s.shutdownMu.Unlock()
		writeJSON(w, shutdownReply(snap))
		return
	}

	s.sendInitialShutdownNotices(bgCtx, run, action.ShutdownMessage(deadline, minutes))

	go s.monitorShutdown(bgCtx, run)

	if !req.Wait {
		s.shutdownMu.Lock()
		snap := run.snapshotLocked()
		s.shutdownMu.Unlock()
		writeJSON(w, map[string]any{
			"ok":       true,
			"logged":   true,
			"detail":   snap.Detail,
			"shutdown": snap,
		})
		return
	}

	select {
	case <-run.done:
	case <-r.Context().Done():
		return
	}
	s.shutdownMu.Lock()
	snap := run.snapshotLocked()
	s.shutdownMu.Unlock()
	writeJSON(w, shutdownReply(snap))
}

func shutdownReply(snap shutdownSnapshot) map[string]any {
	return map[string]any{
		"ok":          true,
		"logged":      true,
		"state":       snap.State,
		"allReady":    snap.AllReady,
		"ready":       snap.Ready,
		"unfinished":  snap.Unfinished,
		"failed":      snap.Failed,
		"censusSaved": snap.CensusSaved,
		"censusError": snap.CensusError,
		"detail":      snap.Detail,
		"shutdown":    snap,
	}
}

func (s *Server) cancelShutdown(w http.ResponseWriter, r *http.Request) {
	s.shutdownMu.Lock()
	run := s.shutdown
	if run == nil || run.State != shutdownStateRunning {
		s.shutdownMu.Unlock()
		http.Error(w, "there is no running host shutdown to cancel", http.StatusConflict)
		return
	}
	cancel := run.cancel
	run.State = shutdownStateCancelled
	run.FinishedAt = s.shutdownNow()
	run.Detail = run.detailLocked()
	snap := run.snapshotLocked()
	runID := run.ID
	started := run.StartedAt
	finished := run.FinishedAt
	s.shutdownMu.Unlock()

	if cancel != nil {
		cancel()
	}
	run.closeDone()

	if err := s.db.LogResult(context.WithoutCancel(r.Context()), runID, store.ActionOutcome{
		Result:   store.ActionFailed,
		Error:    "cancelled",
		Detail:   snap.Detail,
		Duration: max(time.Duration(0), finished.Sub(started)),
	}); err != nil {
		log.Printf("host shutdown cancel journal: %v", err)
	}

	id, logErr := s.logActionAttempt(r, string(action.HostShutdown), "host", map[string]any{"cancel": true})
	if logErr == nil {
		if err := s.db.LogResult(context.WithoutCancel(r.Context()), id, store.ActionOutcome{Result: store.ActionOK, Detail: snap.Detail}); err != nil {
			log.Printf("host shutdown cancel entry journal: %v", err)
		}
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"logged":   logErr == nil,
		"detail":   snap.Detail,
		"shutdown": snap,
	})
}

func (s *Server) doShutdownCall(ctx context.Context, run *shutdownRun, req action.Request) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, shutdownCallTimeout)
	defer cancel()
	req.ID = fmt.Sprintf("%s-%d", requestID(run.ID), run.callSeq.Add(1))
	req.Device = run.Device
	if err := req.Validate(); err != nil {
		return "", err
	}
	resp, err := s.exec.Do(callCtx, req)
	if err != nil {
		return "", err
	}
	if !resp.OK {
		return "", fmt.Errorf("%s", resp.Error)
	}
	return resp.Detail, nil
}

func runParallel[T any](items []T, limit int, fn func(T)) {
	if len(items) == 0 {
		return
	}
	if limit <= 1 || len(items) == 1 {
		for _, item := range items {
			fn(item)
		}
		return
	}
	ch := make(chan T, len(items))
	for _, item := range items {
		ch <- item
	}
	close(ch)
	var wg sync.WaitGroup
	workers := min(limit, len(items))
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for item := range ch {
				fn(item)
			}
		}()
	}
	wg.Wait()
}

func (s *Server) sendInitialShutdownNotices(ctx context.Context, run *shutdownRun, text string) {
	s.shutdownMu.Lock()
	convs := append([]string(nil), run.Order...)
	s.shutdownMu.Unlock()

	runParallel(convs, shutdownWorkers, func(conv string) {
		target := s.liveSessionName(conv, run)
		if target == "" {
			return
		}
		if _, err := s.doShutdownCall(ctx, run, action.Request{
			Kind:   action.SessionSend,
			Target: target,
			Text:   text,
		}); err != nil {
			s.shutdownMu.Lock()
			if t := run.Targets[conv]; t != nil {
				t.SendError = err.Error()
			}
			s.shutdownMu.Unlock()
		}
	})
}

func (s *Server) liveSessionName(conv string, run *shutdownRun) string {
	if s.host != nil {
		if live, ok := s.host.LiveSessionOf(conv); ok && live.Name != "" {
			return live.Name
		}
	}
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	if t := run.Targets[conv]; t != nil {
		return t.Session
	}
	return ""
}

func (s *Server) monitorShutdown(ctx context.Context, run *shutdownRun) {
	defer run.cancel()

	now := s.shutdownNow()
	warnDelay := max(time.Duration(0), run.WarnAt.Sub(now))
	deadlineDelay := max(time.Duration(0), run.Deadline.Sub(now))

	warnTimer := time.NewTimer(warnDelay)
	defer warnTimer.Stop()
	deadlineTimer := time.NewTimer(deadlineDelay)
	defer deadlineTimer.Stop()
	pollTicker := time.NewTicker(s.shutdownPollEvery())
	defer pollTicker.Stop()

	for {
		s.shutdownMu.Lock()
		allReady := run.State != shutdownStateRunning || run.allReadyLocked()
		alreadyDone := run.State != shutdownStateRunning
		s.shutdownMu.Unlock()
		if alreadyDone {
			return
		}
		if allReady {
			s.finishShutdown(ctx, run)
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-run.readyCh:
		case <-warnTimer.C:
			s.shutdownMu.Lock()
			shouldWarn := run.State == shutdownStateRunning && !run.warnDone
			if shouldWarn {
				run.warnDone = true
			}
			s.shutdownMu.Unlock()
			if shouldWarn {
				s.warnUnreadySessions(ctx, run)
			}
		case <-deadlineTimer.C:
			s.finishShutdown(ctx, run)
			return
		case <-pollTicker.C:
			if !s.shutdownNow().Before(run.Deadline) {
				s.finishShutdown(ctx, run)
				return
			}
		}
	}
}

func (s *Server) warnUnreadySessions(ctx context.Context, run *shutdownRun) {
	s.shutdownMu.Lock()
	var todo []string
	for _, conv := range run.Order {
		t := run.Targets[conv]
		if t != nil && !t.Ready && !t.Warned {
			t.Warned = true
			todo = append(todo, conv)
		}
	}
	s.shutdownMu.Unlock()

	if len(todo) == 0 {
		return
	}
	warning := action.ShutdownFinalWarningMessage(run.Deadline)
	grace := s.shutdownStopGrace()

	runParallel(todo, shutdownWorkers, func(conv string) {
		live, ok := s.host.LiveSessionOf(conv)
		if !ok || live.Name == "" {
			return
		}
		stopDetail, stopErr := s.doShutdownCall(ctx, run, action.Request{
			Kind:   action.SessionStop,
			Target: live.Name,
		})
		if stopErr != nil {
			s.shutdownMu.Lock()
			if t := run.Targets[conv]; t != nil {
				t.WarnError = fmt.Sprintf("stop: %v", stopErr)
			}
			s.shutdownMu.Unlock()
		}
		if stopErr == nil && !strings.Contains(stopDetail, "nothing to interrupt") && grace > 0 {
			wait := grace
			if rem := run.Deadline.Sub(s.shutdownNow()); rem > 0 && rem < wait {
				wait = rem
			}
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return
			}
		}

		s.shutdownMu.Lock()
		skip := run.State != shutdownStateRunning
		if t := run.Targets[conv]; t == nil || t.Ready {
			skip = true
		}
		s.shutdownMu.Unlock()
		if skip {
			return
		}

		liveAfter, ok := s.host.LiveSessionOf(conv)
		if !ok || liveAfter.Name == "" {
			return
		}
		if _, err := s.doShutdownCall(ctx, run, action.Request{
			Kind:   action.SessionSend,
			Target: liveAfter.Name,
			Text:   warning,
		}); err != nil {
			s.shutdownMu.Lock()
			if t := run.Targets[conv]; t != nil {
				if t.WarnError != "" {
					t.WarnError += "; send: " + err.Error()
				} else {
					t.WarnError = "send: " + err.Error()
				}
			}
			s.shutdownMu.Unlock()
		}
	})
}

func (s *Server) finishShutdown(ctx context.Context, run *shutdownRun) {
	s.shutdownMu.Lock()
	if run.State != shutdownStateRunning {
		s.shutdownMu.Unlock()
		return
	}
	finishedAt := s.shutdownNow()
	run.State = shutdownStateDone
	run.FinishedAt = finishedAt
	bootID := run.BootID
	savedMap := make(map[string]bool, len(run.Targets))
	for conv, t := range run.Targets {
		if t != nil {
			savedMap[conv] = t.Ready
		}
	}
	run.Detail = run.detailLocked()
	s.shutdownMu.Unlock()

	censusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownCensusWait)
	defer cancel()

	if err := s.keepLiving(censusCtx, finishedAt); err != nil {
		log.Printf("host shutdown final census: %v", err)
	}
	var censusErr string
	if hostID, err := s.db.HostID(censusCtx, s.hostName); err != nil {
		censusErr = err.Error()
	} else if err := s.db.MarkShutdownSaved(censusCtx, hostID, bootID, savedMap); err != nil {
		censusErr = err.Error()
	}

	s.shutdownMu.Lock()
	run.CensusSaved = censusErr == ""
	run.CensusError = censusErr
	run.Detail = run.detailLocked()
	snap := run.snapshotLocked()
	runID := run.ID
	started := run.StartedAt
	s.shutdownMu.Unlock()

	outcome := store.ActionOutcome{
		Result:   store.ActionOK,
		Detail:   snap.Detail,
		Duration: max(time.Duration(0), finishedAt.Sub(started)),
	}
	if censusErr != "" {
		outcome.Error = "final census: " + censusErr
	}
	if err := s.db.LogResult(context.WithoutCancel(ctx), runID, outcome); err != nil {
		log.Printf("host shutdown journal: %v", err)
	}
	run.closeDone()
}

func (s *Server) readyForShutdown(conversation string) bool {
	if s == nil || conversation == "" {
		return false
	}
	s.shutdownMu.Lock()
	run := s.shutdown
	if run == nil {
		s.shutdownMu.Unlock()
		return false
	}
	switch run.State {
	case shutdownStateRunning:
		t, ok := run.Targets[conversation]
		if !ok {
			s.shutdownMu.Unlock()
			return false
		}
		if !t.Ready {
			t.Ready = true
			t.ReadyAt = s.shutdownNow()
			run.Detail = run.detailLocked()
			run.notifyReady()
		}
		s.shutdownMu.Unlock()
		return true
	case shutdownStateDone:
		t, ok := run.Targets[conversation]
		if !ok || t.Ready {
			s.shutdownMu.Unlock()
			return false
		}
		t.Ready = true
		t.ReadyAt = s.shutdownNow()
		run.Detail = run.detailLocked()
		bootID := run.BootID
		s.shutdownMu.Unlock()

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			hostID, err := s.db.HostID(ctx, s.hostName)
			if err != nil {
				log.Printf("late shutdown readiness host lookup: %v", err)
				return
			}
			if err := s.db.MarkShutdownSaved(ctx, hostID, bootID, map[string]bool{conversation: true}); err != nil {
				log.Printf("late shutdown readiness census update: %v", err)
			}
		}()
		return true
	default:
		s.shutdownMu.Unlock()
		return false
	}
}

func (s *Server) shutdownSavedFor(bootID, conversation string) *bool {
	if s == nil || conversation == "" {
		return nil
	}
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	run := s.shutdown
	if run == nil || (run.State != shutdownStateRunning && run.State != shutdownStateDone) {
		return nil
	}
	if bootID != "" && run.BootID != "" && bootID != run.BootID {
		return nil
	}
	t, ok := run.Targets[conversation]
	if !ok || t == nil {
		return nil
	}
	if t.Ready {
		v := true
		return &v
	}
	if run.State == shutdownStateDone {
		v := false
		return &v
	}
	return nil
}
