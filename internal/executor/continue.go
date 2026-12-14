package executor

import (
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	"aacpanel/internal/mcp"
	"aacpanel/internal/stream"
)

func firstActiveStep(list *checklist.Checklist) string {
	if list == nil {
		return ""
	}
	for _, it := range list.Items {
		if it.Status == checklist.Active {
			if text := strings.TrimSpace(it.Text); text != "" {
				return text
			}
		}
	}
	return ""
}

func activeChecklistStep(place mcp.Place, name string) string {
	return firstActiveStep(checklist.Read(checklist.Dir(), place, name))
}

func activeThreadChecklistStep(thread string) string {
	return firstActiveStep(checklist.ReadThread(checklist.Dir(), thread))
}

func appendUniqueWork(out []string, seen map[string]bool, items ...string) []string {
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func streamWorkNames(st stream.State) []string {
	seen := map[string]bool{}
	var out []string
	for _, task := range st.Tasks {
		label := strings.TrimSpace(task.Description)
		if label == "" {
			label = strings.TrimSpace(task.Type)
		}
		if label == "" {
			label = strings.TrimSpace(task.ID)
		}
		out = appendUniqueWork(out, seen, label)
	}
	for _, sh := range st.Shells {
		out = appendUniqueWork(out, seen, sh.Command)
	}
	return out
}

func agyWorkNames(sessionID string, pid int) []string {
	if sessionID == "" {
		return nil
	}
	reply, err := askSeen(seenSocket(), seenReq{Session: sessionID, Ask: seenAskAgyWork, PID: pid})
	if err != nil || !reply.OK || !reply.Found {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	out = appendUniqueWork(out, seen, reply.Tasks...)
	out = appendUniqueWork(out, seen, reply.Agents...)
	return out
}

func restartContinuation(step string, work []string) string {
	return action.ContinuationMessage(action.Interruption{
		Cause:      action.InterruptRestart,
		At:         time.Now(),
		Busy:       true,
		ActiveStep: step,
		Work:       work,
	})
}
