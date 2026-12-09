package executor

import (
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/seen"
)

const (
	seenSocketName = seen.Name
	seenDirEnv     = seen.DirEnv
)

// transcriptLookup is a variable for the tests alone, as the waits of
// waits.go are.
var transcriptLookup = 450 * time.Millisecond

// What else the collector is asked about a conversation, instead of whether a
// prompt landed: whether the session's own turn is over, the permission mode
// it was last in, and live in-process background work of an agy session.
const (
	seenAskTurn    = "turn"
	seenAskMode    = "mode"
	seenAskAgyWork = "agy_work"
)

type seenReq struct {
	Session string `json:"session,omitempty"`
	Wake    string `json:"wake,omitempty"`
	Pos     *int64 `json:"pos,omitempty"`
	Mark    string `json:"mark,omitempty"`
	Ask     string `json:"ask,omitempty"`
	PID     int    `json:"pid,omitempty"`
	// Since is when the console started, in epoch milliseconds.
	Since int64 `json:"since,omitempty"`
}

type seenReply struct {
	OK         bool     `json:"ok"`
	Found      bool     `json:"found"`
	Pos        int64    `json:"pos"`
	Seen       bool     `json:"seen"`
	Ended      bool     `json:"ended"`
	Mode       string   `json:"mode,omitempty"`
	Tasks      []string `json:"tasks,omitempty"`
	TaskCount  int      `json:"taskCount,omitempty"`
	Agents     []string `json:"agents,omitempty"`
	AgentCount int      `json:"agentCount,omitempty"`
}

type transcriptTail struct {
	id     string
	sock   string
	found  bool
	pos    int64
	looked time.Time
}

func watchTranscript(s liveSession) *transcriptTail {
	if s.SessionID == "" {
		return nil
	}
	w := &transcriptTail{id: s.SessionID, sock: seenSocket(), pos: -1}
	w.ask("")
	// Without a position from before typing, a later lookup would put the
	// message behind the starting point. Only the screen can confirm this send;
	// reading from zero instead could count an older reply or attachment.
	if w.pos < 0 {
		return nil
	}
	return w
}

func seenSocket() string {
	return seen.Socket()
}

// WakeSessions asks for a fresh snapshot after an action the screen waits for.
// The result of the action must not wait for the collector to be available.
func WakeSessions(kind action.Kind) {
	switch kind {
	case action.SessionPin, action.SessionClose, action.SessionKill, action.SessionRestart, action.SessionReset, action.SessionConvert, action.SessionMove,
		action.SessionSwitch, action.SessionOpen, action.SessionResume, action.SessionBGStop, action.SessionBGAdopt:
		socket := seenSocket()
		go func() { _, _ = askSeen(socket, seenReq{Wake: "sessions"}) }()
	}
}

func (w *transcriptTail) watching() bool {
	return w != nil && w.found
}

func (w *transcriptTail) saw(mark string) bool {
	if w == nil {
		return false
	}
	if !w.found && time.Since(w.looked) < transcriptLookup {
		return false
	}
	return w.ask(mark)
}

func (w *transcriptTail) ask(mark string) bool {
	w.looked = time.Now()

	req := seenReq{Session: w.id}
	if w.pos >= 0 {
		pos := w.pos
		req.Pos = &pos
		req.Mark = mark
	}
	reply, err := askSeen(w.sock, req)
	if err != nil || !reply.OK {
		w.found = false
		return false
	}

	w.found = reply.Found
	if !reply.Found {
		w.pos = 0
		return false
	}
	w.pos = reply.Pos
	return reply.Seen
}

func askSeen(socket string, req seenReq) (seenReply, error) {
	var reply seenReply
	if err := seen.Ask(socket, seenTimeout, req, &reply); err != nil {
		return seenReply{}, err
	}
	return reply, nil
}
