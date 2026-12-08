package executor

import (
	"context"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/stream"
)

func (e *Executor) openingSession(conversation string) (stream.SessionOwner, error) {
	if conversation == "" {
		return stream.SessionOwner{}, nil
	}
	if th, ok := e.codex.Thread(conversation); ok {
		return stream.SessionOwner{Name: th.Name, Conversation: th.ID}, nil
	}
	if sum, ok := agy.ByConversation(conversation); ok {
		return stream.SessionOwner{Name: sum.Name, Conversation: sum.SessionID}, nil
	}
	if ts, ok := agyTmuxByConversation(conversation); ok {
		return stream.SessionOwner{Name: ts.Name, Conversation: ts.SessionID}, nil
	}
	s, err := liveSessionOf(conversation)
	if err != nil {
		return stream.SessionOwner{}, fmt.Errorf("the session opening a helper is not live: %w", err)
	}
	return stream.SessionOwner{Name: s.Name, Conversation: conversation}, nil
}

// A sleeping opener has no process. Only the same child conversation can
// inherit its archived opening; a reused session name grants no ownership.
func (e *Executor) resumedOpening(child, opener string) (stream.SessionOwner, error) {
	owner, err := e.openingSession(opener)
	if err == nil {
		return owner, nil
	}
	rows, readErr := stream.OpenedSessions()
	if readErr != nil {
		return stream.SessionOwner{}, readErr
	}
	for _, row := range rows {
		if row.SessionID == child && row.Conversation == opener {
			return row.SessionOwner, nil
		}
	}
	return stream.SessionOwner{}, fmt.Errorf("the resumed conversation has no opening record for this parent: %w", err)
}

// Recovery replaces an absent conversation, not a name: a live conversation
// must not give another process its opening record or its children.
func (e *Executor) conversationLive(conversation string) (bool, error) {
	if conversation == "" {
		return false, nil
	}
	if e.codex != nil {
		if _, live := e.codex.Thread(conversation); live {
			return true, nil
		}
	}
	if _, live := agy.ByConversation(conversation); live {
		return true, nil
	}
	if _, live := agyTmuxByConversation(conversation); live {
		return true, nil
	}
	live, err := allLiveSessions()
	if err != nil {
		return false, err
	}
	for _, s := range live {
		if s.SessionID == conversation {
			return true, nil
		}
	}
	return false, nil
}

func (e *Executor) recoveredOpeningFromAbsent(conversation string) (stream.SessionOwner, error) {
	rows, err := stream.OpenedSessions()
	if err != nil {
		return stream.SessionOwner{}, err
	}
	for _, row := range rows {
		if row.SessionID == conversation {
			return row.SessionOwner, nil
		}
	}
	return stream.SessionOwner{}, nil
}

func (e *Executor) openOwner(openedBy, replaceConv string) (stream.SessionOwner, string, error) {
	if openedBy != "" {
		owner, err := e.openingSession(openedBy)
		return owner, "", err
	}
	if replaceConv == "" {
		return stream.SessionOwner{}, "", nil
	}
	live, err := e.conversationLive(replaceConv)
	if err != nil || live {
		return stream.SessionOwner{}, "", err
	}
	owner, err := e.recoveredOpeningFromAbsent(replaceConv)
	if err != nil {
		return stream.SessionOwner{}, "", err
	}
	return owner, replaceConv, nil
}

func processOwnerKey(pid int) (string, error) {
	start, ok := procStart(pid)
	if !ok {
		return "", fmt.Errorf("session process %d is gone", pid)
	}
	return fmt.Sprintf("process-%d-%s", pid, start), nil
}

func (e *Executor) checkChild(target, caller string) (string, error) {
	if _, err := e.openingSession(caller); err != nil {
		return "", err
	}
	conversation, owner, err := e.openingRecord(target)
	if err != nil {
		return "", err
	}
	if owner.Conversation == "" || owner.Conversation != caller {
		return "", notYours(target, owner)
	}
	if conversation == "" {
		return "", fmt.Errorf("child %s has no known conversation yet; wait for it to start", target)
	}
	if conversation == caller {
		return "", fmt.Errorf("session %s is the calling session itself, not its child", target)
	}
	return conversation, nil
}

// notYours refuses a session the caller did not open and says whose it is: a
// refusal that names nobody leaves the caller to guess, and a guess sent on to
// the person sends them to close by hand what the session that opened it
// could close itself.
func notYours(target string, owner stream.SessionOwner) error {
	const only = "only its own child can be closed, answered, converted or moved"
	switch {
	case owner.Conversation == "":
		return fmt.Errorf("session %s was not opened by the calling session, nor by any session through session_open: %s; the person closes it from the panel", target, only)
	case owner.Name == "":
		return fmt.Errorf("session %s was not opened by the calling session but by another one: %s", target, only)
	default:
		return fmt.Errorf("session %s was not opened by the calling session but by session %s: %s; ask %s with send_to_session, or the person", target, owner.Name, only, owner.Name)
	}
}

// CheckChild verifies against the host's opening record that caller opened
// target through session_open and returns target's live conversation id.
func (e *Executor) CheckChild(_ context.Context, target, caller string) (string, error) {
	return e.checkChild(target, caller)
}

func (e *Executor) openingRecord(target string) (string, stream.SessionOwner, error) {
	th, err := e.codexSession(target)
	if err != nil {
		return "", stream.SessionOwner{}, err
	}
	var key, conversation string
	if th != nil {
		key, conversation = th.ID, th.ID
	} else if sum, err := e.agySession(target); err != nil {
		return "", stream.SessionOwner{}, err
	} else if sum != nil {
		key, conversation = sum.SessionID, sum.SessionID
	} else if ts, err := e.agyTmuxSession(target); err != nil {
		return "", stream.SessionOwner{}, err
	} else if ts != nil {
		key, conversation = ts.SessionID, ts.SessionID
		if key == "" {
			key = fmt.Sprintf("process-%d-%s", ts.PID, ts.ProcStart)
		}
	} else {
		s, err := findOneLiveSession(target)
		if err != nil {
			return "", stream.SessionOwner{}, err
		}
		key, err = processOwnerKey(s.PID)
		if err != nil {
			return "", stream.SessionOwner{}, err
		}
		conversation = s.SessionID
	}
	return conversation, stream.OwnerOf(key), nil
}

func (e *Executor) Opening(ctx context.Context, target, conversation string) (*action.Opening, error) {
	current, owner, err := e.openingRecord(target)
	if err != nil {
		return nil, err
	}
	if current != conversation {
		return nil, fmt.Errorf("session %s runs a different conversation now", target)
	}
	if owner.Conversation == "" {
		return nil, nil
	}
	opening := &action.Opening{Name: owner.Name, Conversation: owner.Conversation}
	if th, ok := e.codex.Thread(owner.Conversation); ok {
		opening.Name, opening.Letters = th.Name, true
		return opening, nil
	}
	if sum, ok := agy.ByConversation(owner.Conversation); ok {
		opening.Name, opening.Letters = sum.Name, true
		return opening, nil
	}
	s, err := liveSessionOf(owner.Conversation)
	if err == nil {
		opening.Name = s.Name
		opening.Letters = s.Socket != ""
		if onStream(s) {
			st, err := streamState(ctx, s)
			opening.Letters = err == nil && st.Protocol >= stream.LettersSince
		}
	}
	return opening, nil
}
