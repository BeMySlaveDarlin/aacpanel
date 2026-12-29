package executor

import (
	"errors"
	"fmt"
	"time"

	"aacpanel/internal/checklist"
	"aacpanel/internal/mcp"
)

func (e *Executor) sessionChecklist(target string, edit *checklist.Change) (string, error) {
	s, err := findOneLiveSession(target)
	if err != nil {
		return "", err
	}
	return editChecklist(mcp.Binding{Place: placeOf(s), Name: s.Name, SessionID: s.SessionID}, s.Name, edit)
}

// editChecklist writes a person's checklist edit without logging step texts.
func editChecklist(b mcp.Binding, name string, edit *checklist.Change) (string, error) {
	kept, err := checklist.Edit(checklist.Dir(), b, *edit, time.Now())
	if err != nil {
		if errors.Is(err, checklist.ErrChanged) {
			return "", err
		}
		var refused checklist.Refusal
		if errors.As(err, &refused) {
			return "", refused
		}
		return "", fmt.Errorf("the checklist of session %s was not changed: %w", name, err)
	}
	if kept == nil || len(kept.Items) == 0 {
		return fmt.Sprintf("session %s checklist cleared", name), nil
	}
	if edit.Op == checklist.OpMark {
		return fmt.Sprintf("session %s checklist step marked %s (%d steps)", name, edit.Status, len(kept.Items)), nil
	}
	return fmt.Sprintf("session %s checklist %s (%d steps)", name, edit.Op, len(kept.Items)), nil
}
