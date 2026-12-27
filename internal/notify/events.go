package notify

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	agentSilence = 2 * time.Minute
	longTurn     = 10 * time.Minute
	limitLoud    = 80
)

// DomainSession, DomainContainer, DomainStore and DomainVision are the event classes.
const (
	DomainSession   = "session"
	DomainContainer = "container"
	DomainStore     = "store"
	DomainVision    = "vision"
	domainLimit     = "limit"
	domainCodex     = "codex"
	domainAgy       = "agy"
	domainRelease   = "release"
)

// Event is a reason to notify, with the wording for both raising and clearing it.
type Event struct {
	Key      string   `json:"key"`
	Domain   string   `json:"domain"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Severity Severity `json:"severity"`

	GoneTitle    string   `json:"goneTitle,omitempty"`
	GoneBody     string   `json:"goneBody,omitempty"`
	GoneSeverity Severity `json:"goneSeverity,omitempty"`

	Session string `json:"session,omitempty"`
	Source  Source `json:"source,omitempty"`
}

func (e Event) raised() Message {
	return Message{Title: e.Title, Body: e.Body, Tag: e.Key, Severity: e.Severity, Session: e.Session,
		Kind: kindOf(e.Key), Source: e.Source}
}

func (e Event) gone() Message {
	sev := e.GoneSeverity
	if sev == "" {
		sev = Info
	}
	return Message{Title: e.GoneTitle, Body: e.GoneBody, Tag: e.Key, Severity: sev, Session: e.Session,
		Kind: kindOf(e.Key), Source: e.Source, Back: true}
}

// World is what the panel sees about the host at one moment.
type World struct {
	Now time.Time

	Sessions   []Session
	AgentAge   time.Duration
	AgentErr   string
	Limits     []Limit
	LimitsSeen bool
	// Codex is the release the daemon of each codex home ran at its last
	// handshake, beside the release its protocol was checked against;
	// CodexSeen says the snapshot carried them.
	Codex     []Codex
	CodexSeen bool
	// Agy is the release each agy home's holder saw at its last ACP handshake,
	// beside the contract reference release; AgySeen says the snapshot carried them.
	Agy     []Agy
	AgySeen bool
	// Release is a release of the panel newer than the one the service was
	// built from; ReleaseSeen says GitHub answered since the start, so that
	// no release means none is out rather than nobody asked yet.
	Release     *PanelRelease
	ReleaseSeen bool

	Containers []Container
	Stacks     []Stack
	DockerErr  string

	Briefs     []Brief
	BriefsSeen bool

	Alerts []Alert
	Probes []Probe
	DBOff  bool
	DBErr  string

	PanelDid map[string]bool
}

// Session is a live claude session as the agent snapshot shows it.
type Session struct {
	ID   string
	Name string
	// Shown is the name the screens show the session by, where it is not
	// Name: a codex thread is named by the tail of its id and reads by the
	// name the panel gave it, else by the session of its project. A push is
	// titled by it, as the card the push opens is; the tap opens the session
	// by Name.
	Shown      string
	Profile    string
	ConfigDir  string
	CWD        string
	Status     string
	StatusAt   int64
	WaitingFor string
	// Transport is how the session is kept: "stream" is under a holder.
	Transport string
	// Agent names the runtime ("claude", "codex", "agy"); empty means claude.
	Agent string
	Ask   *Ask
}

// Note is a session calling for the person: a word it chose to send itself,
// with nothing to answer and nothing to permit.
type Note struct {
	// Session is the conversation that calls, the ID of its session.
	Session string
	Text    string
	At      string
}

// Brief is a document a session published for the person to walk through.
type Brief struct {
	ID        string
	Title     string
	Session   string
	At        string
	Questions int
	Decisions int
	Answered  int
	Sent      bool
}

// Ask is a question asked by a session.
type Ask struct {
	ID     string
	Header string
	Text   string
	Count  int
	At     string
}

// shown is the name a push titles the session by.
func (s Session) shown() string {
	if s.Shown != "" {
		return s.Shown
	}
	return s.Name
}

func (s Session) key() string {
	if s.ID != "" {
		return s.ID
	}
	return "name:" + s.Name
}

// source is where the news of a session comes from.
func (s Session) source() Source {
	return Source{Contour: s.ConfigDir, Place: s.CWD, Name: s.Name}
}

func (s Session) where() string {
	parts := make([]string, 0, 2)
	if s.Profile != "" {
		parts = append(parts, s.Profile)
	}
	if base := baseName(s.CWD); base != "" {
		parts = append(parts, base)
	}
	return strings.Join(parts, " · ")
}

// Container is a docker container as the panel sees it.
type Container struct {
	Name   string
	Stack  string
	State  string
	Status string
	Health string
}

func (c Container) running() bool { return c.State == "running" }

// Stack is a compose stack: how many of its containers run out of how many.
type Stack struct {
	Name    string
	Running int
	Total   int
}

// Alert is an open alert of the rules engine together with what opened it.
type Alert struct {
	ID        int64
	RuleID    int64
	RuleKey   string
	Rule      string
	Subject   string
	Severity  string
	Value     *float64
	Threshold float64
	Op        string
	Unit      string
	ForSec    int
}

// Probe is an availability check with its latest result.
type Probe struct {
	ID      int
	Name    string
	Target  string
	OK      bool
	Outcome string
	Error   string
	Streak  int
}

// Limit is the subscription window usage of one contour, or of one account
// of a working contour.
type Limit struct {
	// Agent names the runtime ("claude", "codex", "agy"); empty means claude.
	Agent   string
	Contour string
	// Account is the account of a working contour whose home the window is
	// of, empty for the contour's own.
	Account string
	// SignIn identifies the shared login behind a limit window so multiple
	// contours or accounts backed by one sign-in push once.
	SignIn string
	// ConfigDir is the contour's configuration directory, the key the
	// person's choice names a contour by — an account's too: a contour quieted
	// quiets its accounts.
	ConfigDir string
	Window    string
	Pct       int
	ResetsAt  int64
}

func (l Limit) agent() string {
	if l.Agent == "" {
		return "claude"
	}
	return l.Agent
}

func limitAgentLabel(agent string) string {
	switch agent {
	case "codex":
		return "Codex"
	case "agy":
		return "Gemini"
	default:
		return ""
	}
}

// name is how a push names the window's owner: the contour, and the account
// after it.
func (l Limit) name() string {
	if l.Account == "" {
		return l.Contour
	}
	return l.Contour + "/" + l.Account
}

// Codex is the release of codex the daemon of a contour's home runs, and the
// release the panel's protocol was last checked against.
type Codex struct {
	Contour   string
	Release   string
	Reference string
	Verdict   string
	Detail    string
}

// Agy is the release of agy a holder ran on a contour, beside the release the
// ACP contract was last checked against.
type Agy struct {
	Contour   string
	Release   string
	Reference string
}

// PanelRelease is a release of the panel out on GitHub, newer than the one
// the service runs.
type PanelRelease struct {
	Running string
	Latest  string
	// Update is the command that moves the install to it.
	Update string
}

// Report is what Look saw on this pass.
type Report struct {
	Raise []Event
	Hold  []string
	Drop  []string
	Seen  []string
}

// Look compares two neighbouring views of the host and reports what is worth saying.
func Look(prev, cur World) Report {
	var r Report

	agentBlind := cur.AgentErr != "" || cur.AgentAge > agentSilence
	dbBlind := !cur.DBOff && cur.DBErr != ""

	r.Seen = append(r.Seen, DomainVision)
	switch {
	case cur.AgentErr != "":
		r.raise(blindAgent("The host snapshot cannot be read: " + cur.AgentErr))
	case cur.AgentAge > agentSilence:
		r.raise(blindAgent("The host snapshot has not updated for " + dur(cur.AgentAge) +
			" — metrics, sessions and questions are frozen."))
	}
	if dbBlind {
		r.raise(blindDB(cur.DBErr))
	}

	if !agentBlind {
		r.Seen = append(r.Seen, DomainSession)
		sessions(&r, prev, cur)
	}
	if !agentBlind && cur.LimitsSeen {
		limits(&r, cur)
	}
	if !agentBlind && cur.CodexSeen {
		r.Seen = append(r.Seen, domainCodex)
		codexReleases(&r, cur)
	}
	if !agentBlind && cur.AgySeen {
		r.Seen = append(r.Seen, domainAgy)
		agyReleases(&r, cur)
	}
	if cur.ReleaseSeen {
		r.Seen = append(r.Seen, domainRelease)
		panelReleases(&r, cur)
	}
	if cur.BriefsSeen {
		briefs(&r, prev, cur)
	}
	if cur.DockerErr == "" {
		r.Seen = append(r.Seen, DomainContainer)
		containers(&r, prev, cur)
	}
	if !cur.DBOff && cur.DBErr == "" {
		r.Seen = append(r.Seen, DomainStore)
		alerts(&r, cur)
		probes(&r, cur)
	}
	return r
}

func (r *Report) raise(e Event) {
	r.Raise = append(r.Raise, e)
	r.Hold = append(r.Hold, e.Key)
}

func (r *Report) once(e Event) {
	r.Raise = append(r.Raise, e)
}

func sessions(r *Report, prev, cur World) {
	was := map[string]Session{}
	for _, s := range prev.Sessions {
		was[s.key()] = s
	}

	for _, s := range cur.Sessions {
		before, seen := was[s.key()]
		switch {
		case s.Ask != nil:
			r.raise(asked(s))
		case s.Status == "waiting" && seen && before.Status == "waiting" &&
			before.StatusAt == s.StatusAt && before.Ask == nil:
			r.raise(waiting(s))
		}

		if seen && before.Status == "busy" && s.Status == "idle" &&
			before.StatusAt > 0 && s.StatusAt > before.StatusAt {
			took := time.Duration(s.StatusAt-before.StatusAt) * time.Millisecond
			if took >= longTurn {
				r.once(freed(s, took))
			}
		}
		delete(was, s.key())
	}

	if prev.AgentErr != "" || prev.AgentAge > agentSilence || len(prev.Sessions) == 0 {
		return
	}
	for _, s := range was {
		if cur.PanelDid["session:"+s.Name] {
			continue
		}
		r.once(closed(s))
	}
}

// Called is the push of a call the session made.
func Called(s Session, n Note) Event {
	body := n.Text
	if where := s.where(); where != "" {
		body += " · " + where
	}
	return Event{
		Key:      "note:" + s.key() + ":" + n.At,
		Domain:   DomainSession,
		Session:  s.Name,
		Title:    s.shown() + " is calling",
		Body:     body,
		Severity: Critical,
	}
}

// Requested is the push of a task left for the person's hands. It carries
// the session so delivery skips devices already looking at that session, and
// the act so a tap opens the conversation on it.
func Requested(s Session, id, title string) Message {
	m := (Event{Key: "request:" + id, Domain: DomainSession, Session: s.Name,
		Title: title, Body: "A task from " + s.shown() + ". Open the session to answer Done or Can't.",
		Severity: Critical, Source: s.source()}).raised()
	m.Act = id
	return m
}

// CommandWindow is a push of a run window: five minutes before it opens and
// when it opens. opens is the moment as the person reads it. It shares the
// request's delivery preferences and its act anchor.
func CommandWindow(s Session, id, title string, step int, opens string, opened bool) Message {
	m := Requested(s, id, title)
	m.Tag += fmt.Sprintf(":%d:window", step)
	if opened {
		m.Tag += ":open"
		m.Body = fmt.Sprintf("Step %d is ready to Run. Open the session.", step)
	} else {
		m.Tag += ":soon"
		m.Body = fmt.Sprintf("Step %d opens at %s. Open the session to prepare.", step, opens)
	}
	return m
}

// callMemory is how long a carried call is remembered: longer than the
// collector keeps a call standing, so one it still lists is not carried twice.
const callMemory = 10 * time.Minute

// Calls tells the calls worth a push from the ones already carried. A call is
// news the moment it is made, not a state that stands: the collector lists it
// for minutes, and it is carried once.
type Calls struct {
	told map[string]time.Time
}

// Fresh returns the push of every call on the board not carried yet whose
// session the snapshot shows, and whether a call is left waiting for its
// session to reach the snapshot: its name is what the push is titled with and
// what a tap opens.
func (c *Calls) Fresh(now time.Time, board []Note, sessions []Session) (news []Event, waiting bool) {
	if c.told == nil {
		c.told = map[string]time.Time{}
	}
	for key, at := range c.told {
		if now.Sub(at) > callMemory {
			delete(c.told, key)
		}
	}
	live := make(map[string]Session, len(sessions))
	for _, s := range sessions {
		if s.ID != "" {
			live[s.ID] = s
		}
	}
	for _, n := range board {
		s, ok := live[n.Session]
		if !ok {
			waiting = true
			continue
		}
		e := Called(s, n)
		if _, told := c.told[e.Key]; told {
			continue
		}
		c.told[e.Key] = now
		news = append(news, e)
	}
	return news, waiting
}

// askPushRunes keeps the question in a push well inside its 4 KB record: the
// sheet carries the whole text, a notification only names it.
const askPushRunes = 300

func asked(s Session) Event {
	body := clipRunes(s.Ask.Text, askPushRunes)
	if s.Ask.Header != "" {
		body = s.Ask.Header + ": " + body
	}
	if s.Ask.Count > 1 {
		body += fmt.Sprintf(" · and %d more in this round", s.Ask.Count-1)
	}
	if where := s.where(); where != "" {
		body += " · " + where
	}
	return Event{
		Key:      "ask:" + s.key() + ":" + s.Ask.At,
		Domain:   DomainSession,
		Session:  s.Name,
		Title:    "Question · " + s.shown(),
		Body:     body,
		Severity: Critical,
	}
}

// briefs pushes once for a document that has just appeared on the shelf.
//
// Once and not held: a brief waits for hours by design, and a reason that
// stands raises again on every round until it is cleared. What is worth the
// person's phone is that a document arrived, not that it is still unanswered —
// the shelf says the latter whenever they care to look.
//
// A shelf that has never been read tells nothing about what is new, so the
// first round after the panel starts only remembers what is there. The price
// is a brief published while the panel was down: it waits on the shelf
// unannounced, which beats a handful of pushes about documents from last week
// every time the service restarts.
func briefs(r *Report, prev, cur World) {
	if !prev.BriefsSeen {
		return
	}
	was := map[string]string{}
	for _, b := range prev.Briefs {
		was[b.ID] = b.At
	}
	for _, b := range cur.Briefs {
		at, seen := was[b.ID]
		if seen && at == b.At {
			continue
		}
		r.once(published(b, seen))
	}
}

func published(b Brief, again bool) Event {
	title := "Brief · " + b.Title
	if again {
		title = "Brief again · " + b.Title
	}
	body := "nothing to answer — a piece to read"
	switch {
	case b.Decisions == 1:
		body = "one decision to make"
	case b.Decisions > 1:
		body = fmt.Sprintf("%d decisions to make", b.Decisions)
	case b.Questions == 1:
		body = "one question to answer"
	case b.Questions > 1:
		body = fmt.Sprintf("%d questions to answer", b.Questions)
	}
	if b.Session != "" {
		body += " · from " + b.Session
	}
	return Event{
		Key:      "brief:" + b.ID + ":" + b.At,
		Domain:   DomainSession,
		Session:  b.Session,
		Title:    title,
		Body:     body,
		Severity: Warning,
	}
}

func waitReason(reason string) string {
	switch reason {
	case "dialog open":
		return "a dialog is open"
	case "input needed":
		return "input needed"
	case "sandbox request":
		return "asking to leave the sandbox"
	case "goal proposal":
		return "proposing a goal"
	case "worker request":
		return "a subagent is asking"
	case "":
		return "reason not given"
	default:
		return reason
	}
}

func waiting(s Session) Event {
	body := upperFirst(waitReason(s.WaitingFor)) + " — the session is blocked until you answer"
	if where := s.where(); where != "" {
		body += " · " + where
	}
	return Event{
		Key:      "wait:" + s.key() + ":" + strconv.FormatInt(s.StatusAt, 10),
		Domain:   DomainSession,
		Session:  s.Name,
		Title:    "Waiting for permission · " + s.shown(),
		Body:     body,
		Severity: Critical,
	}
}

func freed(s Session, took time.Duration) Event {
	body := "The turn took " + dur(took)
	if where := s.where(); where != "" {
		body += " · " + where
	}
	return Event{
		Key:      "done:" + s.key() + ":" + strconv.FormatInt(s.StatusAt, 10),
		Domain:   DomainSession,
		Session:  s.Name,
		Title:    "Turn finished · " + s.shown(),
		Body:     body,
		Severity: Info,
		Source:   s.source(),
	}
}

func closed(s Session) Event {
	body := "Closed outside the panel: it crashed or was closed at the machine"
	// A session on the stream lives exactly as long as its holder or daemon:
	// nobody closes it at a terminal, so an end the panel did not ask for is a
	// crash. The conversation is whole on the disk.
	if s.Transport == "stream" {
		cause := "its holder or its claude died"
		switch s.Agent {
		case "codex":
			cause = "its daemon or codex died"
		case "agy":
			cause = "its holder or Gemini died"
		}
		body = "Ended outside the panel: " + cause + ". The conversation is whole — " +
			"resume it from the archive"
		if s.ID != "" {
			body += " · conversation " + shortID(s.ID)
		}
	}
	if where := s.where(); where != "" {
		body += " · " + where
	}
	return Event{
		Key:      "gone:" + s.key(),
		Domain:   DomainSession,
		Session:  s.Name,
		Title:    "Session closed · " + s.shown(),
		Body:     body,
		Severity: Warning,
		Source:   s.source(),
	}
}

func containers(r *Report, prev, cur World) {
	was := map[string]Container{}
	for _, c := range prev.Containers {
		was[c.Name] = c
	}
	// A stack that went down whole is one push, its own: the fall of each of
	// its containers is the same news said once a container.
	dark := map[string]bool{}
	for _, s := range cur.Stacks {
		dark[s.Name] = s.Total > 0 && s.Running == 0
	}

	for _, c := range cur.Containers {
		before, seen := was[c.Name]
		switch {
		case !c.running() && seen && before.running() && !cur.PanelDid["container:"+c.Name] &&
			!(c.Stack != "" && dark[c.Stack]):
			r.raise(fell(c))
		case !c.running():
			r.Hold = append(r.Hold, "container:"+c.Name)
		}
		switch {
		case c.Health == "unhealthy" && !cur.PanelDid["container:"+c.Name]:
			r.raise(sick(c))
		case c.Health == "unhealthy":
			r.Hold = append(r.Hold, "health:"+c.Name)
		}
		delete(was, c.Name)
	}
	for name := range was {
		r.Drop = append(r.Drop, "container:"+name, "health:"+name)
	}

	stacks(r, prev, cur)
}

func stacks(r *Report, prev, cur World) {
	was := map[string]Stack{}
	for _, s := range prev.Stacks {
		was[s.Name] = s
	}
	for _, s := range cur.Stacks {
		before, seen := was[s.Name]
		switch {
		case s.Total > 0 && s.Running == 0 && seen && before.Running > 0 && !cur.PanelDid["stack:"+s.Name]:
			r.raise(wentDark(s))
		case s.Total > 0 && s.Running == 0:
			r.Hold = append(r.Hold, "stack:"+s.Name)
		}
		delete(was, s.Name)
	}
	for name := range was {
		r.Drop = append(r.Drop, "stack:"+name)
	}
}

func fell(c Container) Event {
	body := c.Status
	if body == "" {
		body = "state: " + c.State
	}
	body += stackTail(c.Stack)
	return Event{
		Key:          "container:" + c.Name,
		Domain:       DomainContainer,
		Title:        "Container down · " + c.Name,
		Body:         body,
		Severity:     Critical,
		GoneTitle:    "Container up · " + c.Name,
		GoneBody:     "Running again" + stackTail(c.Stack),
		GoneSeverity: Info,
		Source:       Source{Stack: c.Stack},
	}
}

func sick(c Container) Event {
	return Event{
		Key:          "health:" + c.Name,
		Domain:       DomainContainer,
		Title:        "Container unhealthy · " + c.Name,
		Body:         "healthcheck failing" + stackTail(c.Stack) + " · " + c.Status,
		Severity:     Warning,
		GoneTitle:    "Container healthy · " + c.Name,
		GoneBody:     "healthcheck passing again" + stackTail(c.Stack),
		GoneSeverity: Info,
		Source:       Source{Stack: c.Stack},
	}
}

func wentDark(s Stack) Event {
	return Event{
		Key:          "stack:" + s.Name,
		Domain:       DomainContainer,
		Title:        "Stack down · " + s.Name,
		Body:         fmt.Sprintf("None of its %d containers is running, and the panel did not stop it.", s.Total),
		Severity:     Critical,
		GoneTitle:    "Stack up · " + s.Name,
		GoneBody:     fmt.Sprintf("%d of %d running.", s.Running, s.Total),
		GoneSeverity: Info,
		Source:       Source{Stack: s.Name},
	}
}

func stackTail(stack string) string {
	if stack == "" {
		return ""
	}
	return " · stack " + stack
}

// ruleStackDown is the rule that a whole stack is down: the stack itself
// pushes that the moment it happens, and the rule would say it again minutes
// later.
const ruleStackDown = "stack.down"

func alerts(r *Report, cur World) {
	for _, a := range cur.Alerts {
		if a.RuleKey == ruleStackDown {
			// Forgotten without a word: one already told is not cleared later.
			r.Drop = append(r.Drop, "alert:"+strconv.FormatInt(a.ID, 10))
			continue
		}
		r.raise(tripped(a))
	}
}

func tripped(a Alert) Event {
	body := "the rule tripped"
	switch {
	case a.Unit == unitFlag, a.Unit == unitFlagWas:
		body = "the flag is raised"
	case a.Value != nil:
		body = fmt.Sprintf("now %s, threshold %s %s",
			amount(*a.Value, a.Unit), a.Op, amount(a.Threshold, a.Unit))
	}
	if a.ForSec > 0 {
		body += " · lasting " + dur(time.Duration(a.ForSec)*time.Second)
	}
	return Event{
		Key:          "alert:" + strconv.FormatInt(a.ID, 10),
		Domain:       DomainStore,
		Title:        a.Rule + " · " + a.Subject,
		Body:         upperFirst(body),
		Severity:     severityOf(a.Severity),
		GoneTitle:    "Alert cleared · " + a.Subject,
		GoneBody:     a.Rule + " — back to normal.",
		GoneSeverity: Info,
		Source:       Source{Rule: a.RuleID, Name: a.Rule},
	}
}

func severityOf(s string) Severity {
	switch Severity(s) {
	case Info:
		return Info
	case Critical:
		return Critical
	default:
		return Warning
	}
}

func probes(r *Report, cur World) {
	for _, p := range cur.Probes {
		if p.OK {
			continue
		}
		r.raise(broken(p))
	}
}

func broken(p Probe) Event {
	title := "Not answering · " + p.Name
	if p.Outcome == "degraded" {
		title = "Works worse · " + p.Name
	}
	body := outcomeText(p.Outcome)
	if p.Error != "" {
		body += ": " + p.Error
	}
	if p.Streak > 1 {
		body += fmt.Sprintf(" · %d failures in a row", p.Streak)
	}
	if p.Target != "" {
		body += " · " + p.Target
	}
	return Event{
		Key:          "probe:" + strconv.Itoa(p.ID),
		Domain:       DomainStore,
		Title:        title,
		Body:         upperFirst(body),
		Severity:     Warning,
		GoneTitle:    "Answers again · " + p.Name,
		GoneBody:     "The probe passes again.",
		GoneSeverity: Info,
	}
}

func outcomeText(outcome string) string {
	switch outcome {
	case "network":
		return "the network did not get through"
	case "timeout":
		return "did not answer in time"
	case "status":
		return "answered with an error"
	case "degraded":
		return "works worse than usual"
	case "config":
		return "the probe is set up wrong"
	default:
		return "failed"
	}
}

func blindAgent(body string) Event {
	return Event{
		Key:          "blind:agent",
		Domain:       DomainVision,
		Title:        "Panel is blind · agent",
		Body:         body,
		Severity:     Warning,
		GoneTitle:    "Panel sees again · agent",
		GoneBody:     "The host snapshot is updating.",
		GoneSeverity: Info,
	}
}

func blindDB(reason string) Event {
	body := "History, alerts and the action log are unavailable."
	if reason != "" {
		body = "History, alerts and the action log are unavailable: " + reason
	}
	return Event{
		Key:          "blind:db",
		Domain:       DomainVision,
		Title:        "Panel is blind · database",
		Body:         body,
		Severity:     Warning,
		GoneTitle:    "Panel sees again · database",
		GoneBody:     "History and the action log are back.",
		GoneSeverity: Info,
	}
}

type mergedLimit struct {
	agent    string
	signIn   string
	window   string
	pct      int
	resetsAt int64
	label    string
	source   Source
	entries  int
	contours []string
	keys     []string
}

func roundHour(sec int64) int64 {
	if sec <= 0 {
		return 0
	}
	const hour = 3600
	return ((sec + hour/2) / hour) * hour
}

func mergeLimits(list []Limit) []mergedLimit {
	var out []mergedLimit
	bySignIn := map[string]int{}
	for _, l := range list {
		if l.Window == "" || l.Contour == "" {
			continue
		}
		agent := l.agent()
		if l.SignIn == "" {
			out = append(out, mergedLimit{
				agent: agent, window: l.Window, pct: l.Pct, resetsAt: l.ResetsAt,
				label: l.name(), source: Source{Contour: l.ConfigDir, Name: l.Contour}, entries: 1,
			})
			continue
		}
		groupKey := agent + "\x00" + l.SignIn + "\x00" + l.Window
		if idx, ok := bySignIn[groupKey]; ok {
			m := &out[idx]
			m.entries++
			newWin, curWin := l.ResetsAt, m.resetsAt
			if agent != "claude" {
				newWin, curWin = roundHour(l.ResetsAt), roundHour(m.resetsAt)
			}
			if newWin > curWin || (newWin == curWin && l.Pct > m.pct) {
				m.resetsAt, m.pct = l.ResetsAt, l.Pct
			}
			if !slices.Contains(m.contours, l.Contour) {
				m.contours = append(m.contours, l.Contour)
			}
			if !slices.Contains(m.keys, l.ConfigDir) {
				m.keys = append(m.keys, l.ConfigDir)
			}
			continue
		}
		bySignIn[groupKey] = len(out)
		out = append(out, mergedLimit{
			agent: agent, signIn: l.SignIn, window: l.Window, pct: l.Pct, resetsAt: l.ResetsAt,
			label: l.name(), entries: 1, contours: []string{l.Contour}, keys: []string{l.ConfigDir},
		})
	}
	for i := range out {
		m := &out[i]
		if m.signIn == "" {
			continue
		}
		if m.entries > 1 {
			m.label = strings.Join(m.contours, ", ")
		}
		if len(m.contours) == 1 {
			m.source = Source{Contour: m.keys[0], Name: m.contours[0]}
			continue
		}
		if slices.ContainsFunc(m.keys, func(k string) bool { return k != "" }) {
			slices.Sort(m.keys)
			m.source = Source{Contours: m.keys}
		}
	}
	return out
}

func limits(r *Report, cur World) {
	for _, m := range mergeLimits(cur.Limits) {
		watch := domainLimit + ":" + m.window + ":" + m.label
		keyAt := m.resetsAt
		if m.agent != "claude" {
			id := m.signIn
			if id == "" {
				id = m.label
			}
			watch = domainLimit + ":" + m.agent + ":" + m.window + ":" + id
			// Codex's reported reset time can drift by a second between polls;
			// windows span at least five hours, so rounding the key to the
			// nearest hour avoids false reset/re-raise pairs without merging windows.
			keyAt = roundHour(m.resetsAt)
		}
		r.Seen = append(r.Seen, watch)

		key := watch + ":" + strconv.FormatInt(keyAt, 10)
		switch {
		case m.resetsAt > 0 && !cur.Now.Before(time.Unix(m.resetsAt, 0)):
		case m.pct >= limitLoud:
			r.raise(burning(cur.Now, m, watch, key))
		default:
			r.Hold = append(r.Hold, key)
		}
	}
}

func burning(now time.Time, m mergedLimit, watch, key string) Event {
	body := fmt.Sprintf("%d%% used", m.pct)
	if left := time.Unix(m.resetsAt, 0).Sub(now); m.resetsAt > 0 && left > 0 {
		body += " · the window resets in " + dur(left)
	}
	win := windowText(m.window)
	title := upperFirst(win) + " limit · " + m.label
	goneTitle := "Limit reset · " + m.label
	goneBody := "The " + win + " window has started over."
	if who := limitAgentLabel(m.agent); who != "" {
		title = who + " " + win + " limit · " + m.label
		goneTitle = who + " limit reset · " + m.label
		goneBody = "The " + who + " " + win + " window has started over."
	}
	return Event{
		Key:          key,
		Domain:       watch,
		Title:        title,
		Body:         body + ".",
		Severity:     Warning,
		GoneTitle:    goneTitle,
		GoneBody:     goneBody,
		GoneSeverity: Info,
		Source:       m.source,
	}
}

// codexReleases says once a release that the daemon of a codex home runs
// another release than the one the protocol was checked against: the daemon
// updates itself, and a release past the reference may have moved what the
// panel decodes without a word. The reason is held while the daemon runs that
// release, so the next look says nothing; a daemon that moved on again is a
// reason of its own, and one brought level — the reference written again, or
// codex back on it — is forgotten without a word.
func codexReleases(r *Report, cur World) {
	for _, c := range cur.Codex {
		if c.Contour == "" || c.Release == "" || (c.Verdict == "" && (c.Reference == "" || c.Release == c.Reference)) {
			continue
		}
		r.raise(updated(c))
	}
}

func updated(c Codex) Event {
	if c.Verdict != "" {
		severity := Info
		if c.Verdict != "passed" {
			severity = Warning
		}
		return Event{Key: domainCodex + ":" + c.Contour + ":" + c.Release + ":" + c.Verdict, Domain: domainCodex,
			Title: "Codex contract " + c.Verdict + " · " + c.Contour,
			Body:  "Codex " + c.Release + ": " + c.Detail, Severity: severity}
	}
	return Event{
		Key:    domainCodex + ":" + c.Contour + ":" + c.Release,
		Domain: domainCodex,
		Title:  "Codex updated · " + c.Contour,
		Body: "Codex moved to " + c.Release + ", and the protocol was checked against " + c.Reference +
			" — run make codex-contract.",
		Severity: Warning,
	}
}

// agyReleases warns once per agy release that differs from the ACP contract
// reference this binary was built with, prompting a make agy-contract check.
func agyReleases(r *Report, cur World) {
	for _, a := range cur.Agy {
		if a.Contour == "" || a.Release == "" || a.Reference == "" || a.Release == a.Reference {
			continue
		}
		r.raise(Event{
			Key:    domainAgy + ":" + a.Contour + ":" + a.Release,
			Domain: domainAgy,
			Title:  "Gemini (agy) updated · " + a.Contour,
			Body: "agy moved to " + a.Release + ", and the protocol was checked against " + a.Reference +
				" — run make agy-contract.",
			Severity: Warning,
		})
	}
}

// panelReleases says once a release of the panel newer than the one it runs.
// The reason is held while that release is the latest and the panel is not
// on it, so the looks after it and a restart of the service say nothing; a
// release further on is a reason of its own, and an update onto it is
// forgotten without a word.
func panelReleases(r *Report, cur World) {
	p := cur.Release
	if p == nil || p.Latest == "" {
		return
	}
	r.raise(Event{
		Key:      domainRelease + ":" + p.Latest,
		Domain:   domainRelease,
		Title:    "aacpanel " + p.Latest + " is out",
		Body:     "This panel runs " + p.Running + ": " + p.Update + " in its clone takes it there.",
		Severity: Info,
	})
}

func windowText(window string) string {
	switch window {
	case "5h":
		return "5-hour"
	case "7d":
		return "weekly"
	default:
		return window
	}
}

// Duration formats a span the way pushes show it ("3 min", "1 h 5 m").
func Duration(d time.Duration) string { return dur(d) }

func dur(d time.Duration) string {
	sec := int(d.Round(time.Second).Seconds())
	switch {
	case sec < 60:
		return strconv.Itoa(sec) + " s"
	case sec < 3600:
		return strconv.Itoa(sec/60) + " min"
	case sec < 24*3600:
		return fmt.Sprintf("%d h %d m", sec/3600, (sec%3600)/60)
	default:
		return fmt.Sprintf("%d d %d h", sec/(24*3600), (sec%(24*3600))/3600)
	}
}

func amount(v float64, unit string) string {
	switch unit {
	case "%":
		return trimZero(v) + "%"
	case "days":
		return trimZero(v) + " days"
	case unitBytes, unitBytesWas:
		return bytesText(v)
	default:
		return trimZero(v)
	}
}

const (
	unitBytes    = "bytes"
	unitBytesWas = "байты"
	unitFlag     = "flag"
	unitFlagWas  = "флаг"
)

func trimZero(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

var byteUnits = []string{"B", "KB", "MB", "GB", "TB"}

func bytesText(v float64) string {
	unit := 0
	for v >= 1024 && unit < len(byteUnits)-1 {
		v /= 1024
		unit++
	}
	if unit > 0 && v < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64) + " " + byteUnits[unit]
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + byteUnits[unit]
}

func baseName(path string) string {
	path = strings.TrimRight(path, "/")
	if path == "" {
		return ""
	}
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func upperFirst(s string) string {
	for i, r := range s {
		return strings.ToUpper(string(r)) + s[i+len(string(r)):]
	}
	return s
}

func clipRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimRightFunc(string(runes[:limit-1]), unicode.IsSpace) + "…"
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
