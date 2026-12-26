package main

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/notify"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

const (
	watchEvery   = 20 * time.Second
	panelDidFor  = 5 * time.Minute
	watchTimeout = 15 * time.Second

	// callWait is how long a request for the calls of the sessions waits at
	// the collector for the next one before it is asked again.
	callWait = chat.MaxNoteWait
)

// callRetry is the pause after the collector did not answer, and the wait
// while a call waits for its session to reach the snapshot; a variable for tests.
var callRetry = 2 * time.Second

type watcher struct {
	srv *Server

	// saying guards the tracker: the looks of the host and the calls of the
	// sessions reach it from two goroutines.
	saying  sync.Mutex
	tracker *notify.Tracker

	prev  notify.World
	calls notify.Calls

	mu      sync.Mutex
	did     map[string]time.Time
	stackOf map[string]string
	// stacks are the stacks of the last look, for the choice of pushes.
	stacks []string
}

func newWatcher(s *Server, j notify.Journal) *watcher {
	return &watcher{
		srv:     s,
		tracker: notify.NewTracker(j),
		did:     map[string]time.Time{},
		stackOf: map[string]string{},
	}
}

// Run collects the host view on a schedule, and carries the calls of the
// sessions as they are made.
func (w *watcher) Run(ctx context.Context) {
	go w.carryCalls(ctx)

	t := time.NewTicker(watchEvery)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.once(ctx)
	}
}

func (w *watcher) once(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()

	cur := w.look(ctx)
	report := notify.Look(w.prev, cur)
	w.srv.deferAskQuestions(ctx, cur, &report)
	w.say(ctx, report)
	w.prev = cur

	stacks := make([]string, 0, len(cur.Stacks))
	for _, s := range cur.Stacks {
		stacks = append(stacks, s.Name)
	}
	w.mu.Lock()
	w.stacks = stacks
	w.mu.Unlock()
}

// say hands every message from the report to the sender, which checks each
// device's own choice before delivery.
func (w *watcher) say(ctx context.Context, r notify.Report) {
	w.saying.Lock()
	defer w.saying.Unlock()

	for _, m := range w.tracker.Step(ctx, r) {
		log.Printf("notify: %s — %s", m.Title, m.Body)
		w.srv.push.Send(m)
	}
}

// carryCalls pushes the calls of the sessions as the collector takes them. A
// request waits at the collector until a call comes, so a call reaches the
// phone the moment it is made rather than at the next look of the host, which
// comes on a tick and reads a snapshot that lags behind it.
func (w *watcher) carryCalls(ctx context.Context) {
	if !w.srv.chat.Available() {
		return
	}
	var seq *int64
	wait := callWait
	down := false
	for ctx.Err() == nil {
		board, err := w.srv.chat.Notes(ctx, seq, wait)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if !down {
				log.Printf("notify: the calls of the sessions do not come: %v", err)
				down = true
			}
			seq = nil
			select {
			case <-ctx.Done():
				return
			case <-time.After(callRetry):
			}
			continue
		}
		if down {
			log.Print("notify: the calls of the sessions come again")
			down = false
		}
		seq = &board.Seq
		wait = callWait
		if w.carry(ctx, board.Notes) {
			wait = callRetry
		}
	}
}

// carry pushes the calls of the board not carried yet, marks their sessions
// in the lists and says whether one waits for its session to reach the
// snapshot.
func (w *watcher) carry(ctx context.Context, board []chat.SessionNote) bool {
	if len(board) == 0 {
		return false
	}
	notes := make([]notify.Note, 0, len(board))
	for _, n := range board {
		notes = append(notes, notify.Note{Session: n.SessionID, Text: n.Text, At: n.At})
	}
	var cur notify.World
	w.readSnapshot(ctx, &cur)
	w.markCalls(ctx, board, cur.Sessions)
	news, waiting := w.calls.Fresh(time.Now(), notes, cur.Sessions)
	if len(news) > 0 {
		w.say(ctx, notify.Report{Raise: news})
	}
	return waiting
}

// markCalls records every call of the board for the mark on its session in
// the lists, which stands until the person opens that session. The push goes
// stale in minutes; the mark does not, so a call missed on the phone is still
// found on the list. A call made while some device has the session on screen
// is seen as it comes. A call whose session the snapshot does not show yet
// waits for it, as its push does: a screen names the session it shows by its
// name, and the name comes from the snapshot.
func (w *watcher) markCalls(ctx context.Context, board []chat.SessionNote, sessions []notify.Session) {
	if w.srv.db == nil {
		return
	}
	names := make(map[string]string, len(sessions))
	for _, s := range sessions {
		if s.ID != "" {
			names[s.ID] = s.Name
		}
	}
	views := w.srv.db.SessionViews()
	for _, n := range board {
		name, ok := names[n.SessionID]
		if !ok || name == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, n.At)
		if err != nil {
			log.Printf("notify: the call of %s has no time it was made (%q): %v", name, n.At, err)
			continue
		}
		watching, err := views.Watching(ctx, name, notify.ViewFresh)
		if err != nil {
			log.Printf("notify: who is looking at %s is unknown, its call is marked: %v", name, err)
		}
		if err := w.srv.db.CallAct(ctx, n.SessionID, name, at, len(watching) > 0); err != nil {
			log.Printf("notify: the call of %s is not marked in the lists: %v", name, err)
		}
	}
}

// Stacks returns the stacks the last look saw.
func (w *watcher) Stacks() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.stacks...)
}

// Expect records that the panel itself changed the state of the target.
func (w *watcher) Expect(kind action.Kind, target string) {
	if target == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	now := time.Now()
	switch kind {
	case action.ContainerStart, action.ContainerStop, action.ContainerRestart:
		w.did["container:"+target] = now
	case action.StackUp, action.StackDown:
		w.did["stack:"+target] = now
		for name, stack := range w.stackOf {
			if stack == target {
				w.did["container:"+name] = now
			}
		}
	case action.SessionClose, action.SessionKill, action.SessionRestart, action.SessionReset, action.SessionConvert, action.SessionMove, action.SessionSwitch, action.SessionBGStop, action.SessionBGAdopt:
		w.did["session:"+target] = now
	}
}

func (w *watcher) panelDid(now time.Time) map[string]bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	out := make(map[string]bool, len(w.did))
	for key, at := range w.did {
		if now.Sub(at) > panelDidFor {
			delete(w.did, key)
			continue
		}
		out[key] = true
	}
	return out
}

func (w *watcher) look(ctx context.Context) notify.World {
	now := time.Now()
	cur := notify.World{Now: now, DBOff: w.srv.db == nil}

	w.readSnapshot(ctx, &cur)
	w.readDocker(ctx, &cur)
	w.readBriefs(ctx, &cur)
	w.readStore(ctx, &cur)
	w.readRelease(&cur)
	cur.PanelDid = w.panelDid(now)
	return cur
}

type snapshot struct {
	AgeSec         int64 `json:"ageSec"`
	SessionsAgeSec int64 `json:"sessionsAgeSec"`
	Sessions       []struct {
		Name    string `json:"session"`
		ID      string `json:"sessionId"`
		CWD     string `json:"cwd"`
		Profile string `json:"profile"`
		// ConfigDir is the account's configuration directory: the key a
		// contour is named by in the person's choice of pushes.
		ConfigDir string `json:"configDir"`
		Status    string `json:"status"`
		StatusAt  int64  `json:"statusUpdatedAt"`
		Waiting   string `json:"waitingFor"`
		// Agent is codex for a codex thread, and Title the name the panel
		// gave the thread while codex calls it by it.
		Agent string `json:"agent"`
		Title string `json:"title"`
		// How the session is kept: in tmux, or on the stream under a holder.
		Transport string `json:"transport"`
		Ask       *struct {
			ID     string `json:"toolUseId"`
			Header string `json:"header"`
			Text   string `json:"text"`
			Count  int    `json:"count"`
			At     string `json:"at"`
		} `json:"ask"`
	} `json:"sessions"`
	Limits   *limitsBlock `json:"limits"`
	Programs struct {
		Codex struct {
			CheckedVersion string `json:"checkedVersion"`
			Verdict        string `json:"verdict"`
			Detail         string `json:"detail"`
		} `json:"codex"`
	} `json:"programs"`
	// CodexReleases are the releases the daemons of the codex homes ran at
	// their last handshake, each beside the release the protocol was checked
	// against; absent from a collector that does not carry them.
	CodexReleases []struct {
		Contour   string `json:"contour"`
		Release   string `json:"release"`
		Reference string `json:"reference"`
	} `json:"codexReleases"`
	AgyReleases []struct {
		Contour   string `json:"contour"`
		Release   string `json:"release"`
		Reference string `json:"reference"`
	} `json:"agyReleases"`
}

type limitsBlock struct {
	limitRow
	Contours []limitRow `json:"contours"`
	// Accounts are the rows of the homes of accounts: ConfigDir is the home,
	// Profile its contour.
	Accounts []struct {
		Profile   string `json:"profile"`
		ConfigDir string `json:"configDir"`
		Agent     string `json:"agent"`
		Account   string `json:"account"`
		providerLimits
	} `json:"accounts"`
}

type providerLimits struct {
	SignIn   string        `json:"signIn"`
	Windows  []codexWindow `json:"windows"`
	FiveHour *limitWindow  `json:"fiveHour"`
	SevenDay *limitWindow  `json:"sevenDay"`
}

type codexWindow struct {
	Pct        float64 `json:"pct"`
	ResetsAt   int64   `json:"resetsAt"`
	WindowMins int     `json:"windowMins"`
}

type limitRow struct {
	Profile   string `json:"profile"`
	ConfigDir string `json:"configDir"`
	providerLimits
	Codex  *providerLimits `json:"codex"`
	Gemini *providerLimits `json:"gemini"`
}

type limitWindow struct {
	Pct      float64 `json:"pct"`
	ResetsAt int64   `json:"resetsAt"`
}

func (w *watcher) readSnapshot(ctx context.Context, cur *notify.World) {
	payload, err := w.srv.host.JSON()
	if err != nil {
		cur.AgentErr = shortReason(err.Error())
		return
	}
	var snap snapshot
	if err := json.Unmarshal(payload, &snap); err != nil {
		cur.AgentErr = "the snapshot cannot be parsed"
		return
	}

	cur.AgentAge = time.Duration(max(snap.AgeSec, snap.SessionsAgeSec)) * time.Second

	var places *mapPlaces
	for _, s := range snap.Sessions {
		item := notify.Session{
			ID: s.ID, Name: s.Name, Profile: s.Profile, ConfigDir: s.ConfigDir, CWD: s.CWD,
			Status: s.Status, StatusAt: s.StatusAt, WaitingFor: s.Waiting, Transport: s.Transport, Agent: s.Agent,
		}
		// Quiet a session by its contour's key: an account home maps back to
		// its contour, and a Codex or Gemini session in a contour without a
		// Claude config directory resolves by contour name to contour:<id>.
		if w.srv.db != nil {
			if places == nil {
				places = w.mapPlaces(ctx)
			}
			item.ConfigDir = places.contourKeyFor(s.Profile, s.ConfigDir)
		}
		if s.Agent == schema.AgentCodex {
			item.Shown = s.Title
			if item.Shown == "" {
				if places == nil {
					places = w.mapPlaces(ctx)
				}
				item.Shown = places.session(s.CWD, s.Name)
			}
		} else if s.Agent == schema.AgentAgy {
			if s.Title != "" {
				item.Shown = s.Title
			} else if strings.HasPrefix(s.Name, "agy-") {
				if places == nil {
					places = w.mapPlaces(ctx)
				}
				item.Shown = places.session(s.CWD, s.Name)
			}
		}
		if s.Ask != nil {
			item.Ask = &notify.Ask{ID: s.Ask.ID, Header: s.Ask.Header, Text: s.Ask.Text, Count: s.Ask.Count, At: s.Ask.At}
		}
		cur.Sessions = append(cur.Sessions, item)
	}

	if snap.CodexReleases != nil {
		cur.CodexSeen = true
		for _, c := range snap.CodexReleases {
			row := notify.Codex{Contour: c.Contour, Release: c.Release, Reference: c.Reference}
			if c.Release == snap.Programs.Codex.CheckedVersion {
				row.Verdict, row.Detail = snap.Programs.Codex.Verdict, snap.Programs.Codex.Detail
			}
			cur.Codex = append(cur.Codex, row)
		}
	}

	if p := snap.Programs.Codex; p.Verdict == "failed" && !slices.ContainsFunc(cur.Codex, func(c notify.Codex) bool { return c.Release == p.CheckedVersion }) {
		cur.CodexSeen = true
		cur.Codex = append(cur.Codex, notify.Codex{Contour: "host", Release: p.CheckedVersion, Verdict: p.Verdict, Detail: p.Detail})
	}
	if snap.AgyReleases != nil {
		cur.AgySeen = true
		for _, a := range snap.AgyReleases {
			cur.Agy = append(cur.Agy, notify.Agy{Contour: a.Contour, Release: a.Release, Reference: a.Reference})
		}
	}
	if snap.Limits == nil {
		return
	}
	cur.LimitsSeen = true
	rows := snap.Limits.Contours
	if len(rows) == 0 && snap.Limits.Profile != "" {
		rows = append(rows, snap.Limits.limitRow)
	}
	for _, row := range rows {
		key := row.ConfigDir
		if w.srv.db != nil {
			if places == nil {
				places = w.mapPlaces(ctx)
			}
			key = places.contourKeyFor(row.Profile, row.ConfigDir)
		}
		cur.Limits = append(cur.Limits, row.providerLimits.windows(notify.Limit{Contour: row.Profile, ConfigDir: key})...)
		if row.Codex != nil {
			cur.Limits = append(cur.Limits, row.Codex.windows(notify.Limit{
				Agent: schema.AgentCodex, Contour: row.Profile, ConfigDir: key, SignIn: row.Codex.SignIn,
			})...)
		}
		if row.Gemini != nil {
			signIn := row.Gemini.SignIn
			if signIn == "" {
				signIn = "host"
			}
			cur.Limits = append(cur.Limits, row.Gemini.windows(notify.Limit{
				Agent: schema.AgentAgy, Contour: row.Profile, ConfigDir: key, SignIn: signIn,
			})...)
		}
	}
	// The windows of accounts push as their contours' do; the choice of
	// pushes knows an account by its contour's key, and the contour quieted
	// quiets them.
	for _, row := range snap.Limits.Accounts {
		if row.Account == "" {
			continue
		}
		if places == nil {
			places = w.mapPlaces(ctx)
		}
		key := places.contourKeyFor(row.Profile, row.ConfigDir)
		var of notify.Limit
		switch row.Agent {
		case schema.AgentClaude:
			of = notify.Limit{Contour: row.Profile, Account: row.Account, ConfigDir: key}
		case schema.AgentCodex:
			of = notify.Limit{Agent: schema.AgentCodex, Contour: row.Profile, Account: row.Account, ConfigDir: key, SignIn: row.SignIn}
		case schema.AgentAgy:
			signIn := row.SignIn
			if signIn == "" {
				signIn = "host"
			}
			of = notify.Limit{Agent: schema.AgentAgy, Contour: row.Profile, Account: row.Account, ConfigDir: key, SignIn: signIn}
		default:
			continue
		}
		cur.Limits = append(cur.Limits, row.windows(of)...)
	}
}

func codexWindowName(mins int) string {
	switch {
	case mins <= 0:
		return ""
	case mins == 300:
		return "5h"
	case mins == 10080:
		return "7d"
	case mins%1440 == 0:
		return strconv.Itoa(mins/1440) + "d"
	case mins%60 == 0:
		return strconv.Itoa(mins/60) + "h"
	default:
		return strconv.Itoa(mins) + "m"
	}
}

// windows are the limits a provider block tells, each of them of the owner given.
func (p providerLimits) windows(of notify.Limit) []notify.Limit {
	var out []notify.Limit
	var seen []string
	for _, w := range p.Windows {
		name := codexWindowName(w.WindowMins)
		if name == "" {
			continue
		}
		l := of
		l.Window, l.Pct, l.ResetsAt = name, pctInt(w.Pct), w.ResetsAt
		out = append(out, l)
		seen = append(seen, name)
	}
	for _, w := range []struct {
		name string
		at   *limitWindow
	}{{"5h", p.FiveHour}, {"7d", p.SevenDay}} {
		if w.at != nil && !slices.Contains(seen, w.name) {
			l := of
			l.Window, l.Pct, l.ResetsAt = w.name, pctInt(w.at.Pct), w.at.ResetsAt
			out = append(out, l)
		}
	}
	return out
}

func pctInt(v float64) int { return int(math.Round(v)) }

// mapPlaces is what a session is placed on the map by: the projects, the
// worktrees the collector saw and the roots of the projects.
type mapPlaces struct {
	list       []store.Profile
	worktreeOf map[string]string
	roots      []string
}

// mapPlaces reads the map once for a look; without a database there is no
// map, and no session is placed on it.
func (w *watcher) mapPlaces(ctx context.Context) *mapPlaces {
	if w.srv.db == nil {
		return &mapPlaces{}
	}
	list, err := w.srv.db.Profiles(ctx)
	if err != nil {
		return &mapPlaces{}
	}
	return &mapPlaces{list: list, worktreeOf: w.srv.worktrees(), roots: w.srv.db.ProjectRoots()}
}

// contourKey is the key the person's choice of pushes names the contour of a
// session by, for a session on the home of one of its accounts too.
func (p *mapPlaces) contourKey(ranOn string) string {
	for _, profile := range p.list {
		if ofContour(profile, ranOn) {
			return quietKey(profile)
		}
	}
	return ranOn
}

// contourKeyFor resolves the quiet key from a configDir when present, else by
// contour name so contours without a Claude configDir still resolve to contour:<id>.
func (p *mapPlaces) contourKeyFor(name, ranOn string) string {
	if ranOn != "" {
		return p.contourKey(ranOn)
	}
	for _, profile := range p.list {
		if profile.Name == name {
			return quietKey(profile)
		}
	}
	return ""
}

// quietKey is the key the person's choice of pushes names a contour by: its
// configuration directory, as every choice made so far names it, and for a
// contour with none — one of accounts alone — its id on the map, which no
// rename changes and no path of the host can be: the key of a contour is also
// a prefix of the places the choice quiets.
func quietKey(p store.Profile) string {
	if p.ConfigDir != "" {
		return p.ConfigDir
	}
	return "contour:" + strconv.Itoa(p.ID)
}

// session is the session name of the project a session runs in, found as
// the screens find it, or empty for a session no project holds: a codex
// thread with no name of the panel's reads by it on its card.
func (p *mapPlaces) session(cwd, name string) string {
	found, err := locateProject(p.list, 0, cwd, name, p.worktreeOf, p.roots)
	if err != nil || found == nil {
		return ""
	}
	return found.ref().Session
}

func (w *watcher) readDocker(ctx context.Context, cur *notify.World) {
	tree, err := w.srv.docker.Tree(ctx, nil)
	if err != nil {
		cur.DockerErr = shortReason(err.Error())
		return
	}
	stackOf := make(map[string]string, tree.Total)
	for _, stack := range tree.Stacks {
		cur.Stacks = append(cur.Stacks, notify.Stack{
			Name: stack.Name, Running: stack.Running, Total: stack.Total,
		})
		for _, c := range stack.Containers {
			cur.Containers = append(cur.Containers, notify.Container{
				Name: c.Name, Stack: stack.Name, State: c.State, Status: c.Status, Health: c.Health,
			})
			stackOf[c.Name] = stack.Name
		}
	}
	w.mu.Lock()
	w.stackOf = stackOf
	w.mu.Unlock()
}

// readBriefs reads the shelf of the host. A collector that does not know
// briefs, or one that cannot be reached, leaves the shelf unseen rather than
// empty: an empty shelf and an unreadable one look the same from here, and one
// of them would announce every standing document as new the moment it answers.
func (w *watcher) readBriefs(ctx context.Context, cur *notify.World) {
	cards, err := w.srv.chat.Briefs(ctx, "")
	if err != nil {
		return
	}
	cur.BriefsSeen = true
	live := w.sessionNames()
	for _, card := range cards {
		cur.Briefs = append(cur.Briefs, notify.Brief{
			ID: card.ID, Title: card.Title, At: card.At,
			Decisions: card.Decisions, Session: live[card.SessionID],
		})
	}
}

// sessionNames maps a session by its id to the name it goes by right now.
func (w *watcher) sessionNames() map[string]string {
	out := map[string]string{}
	payload, err := w.srv.host.JSON()
	if err != nil {
		return out
	}
	var snap struct {
		Sessions []struct {
			Name string `json:"session"`
			ID   string `json:"sessionId"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(payload, &snap); err != nil {
		return out
	}
	for _, s := range snap.Sessions {
		out[s.ID] = s.Name
	}
	return out
}

func (w *watcher) readStore(ctx context.Context, cur *notify.World) {
	if w.srv.db == nil {
		return
	}

	list, err := w.srv.db.OpenAlerts(ctx)
	if err != nil {
		cur.DBErr = shortReason(err.Error())
		return
	}
	for _, a := range list {
		cur.Alerts = append(cur.Alerts, alertEvent(a))
	}

	probes, err := w.srv.db.Probes(ctx)
	if err != nil {
		cur.DBErr = shortReason(err.Error())
		cur.Alerts = nil
		return
	}
	for _, p := range probes {
		if !p.Enabled || p.Last == nil {
			continue
		}
		row := notify.Probe{
			ID: p.ID, Name: p.Name, Target: p.Target,
			OK: p.Last.OK, Outcome: p.Last.Outcome, Streak: p.FailStreak,
		}
		if p.Last.Error != nil {
			row.Error = shortReason(*p.Last.Error)
		}
		cur.Probes = append(cur.Probes, row)
	}
}

func alertEvent(a store.Alert) notify.Alert {
	out := notify.Alert{
		ID: a.ID, RuleID: a.RuleID, RuleKey: a.RuleKey, Rule: a.Rule, Subject: a.Subject, Severity: a.Severity,
		Value: a.Value,
	}
	var payload struct {
		Threshold float64 `json:"threshold"`
		Op        string  `json:"op"`
		Unit      string  `json:"unit"`
		ForSec    int     `json:"forSec"`
	}
	if len(a.Payload) > 0 {
		if err := json.Unmarshal(a.Payload, &payload); err == nil {
			out.Threshold, out.Op, out.Unit, out.ForSec = payload.Threshold, payload.Op, payload.Unit, payload.ForSec
		}
	}
	return out
}

func shortReason(reason string) string {
	reason = strings.TrimSpace(strings.ReplaceAll(reason, "\n", " "))
	const max = 160
	if len([]rune(reason)) <= max {
		return reason
	}
	return string([]rune(reason)[:max-1]) + "…"
}
