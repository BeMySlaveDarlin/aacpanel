package executor

import (
	"context"
	"fmt"

	"aacpanel/internal/action"
)

func (e *Executor) Restart(ctx context.Context, req action.Request) (string, *action.OwnerTransfer, error) {
	if req.Kind == action.SessionReset {
		return e.reset(ctx, req)
	}
	if req.Kind == action.SessionCommand && req.Command != nil && req.Command.Name == "clear" {
		return e.clearCommand(ctx, req)
	}
	if req.Kind != action.SessionRestart {
		return "", nil, fmt.Errorf("only a session restart or reset passes its children's ownership")
	}
	thread, err := e.codexSession(req.Target)
	if err != nil {
		return "", nil, err
	}
	if thread != nil {
		return e.codexRestart(ctx, *thread, req)
	}
	if sum, err := e.agySession(req.Target); err != nil {
		return "", nil, err
	} else if sum != nil {
		return e.agyRestart(ctx, *sum, req)
	}
	if ts, err := e.agyTmuxSession(req.Target); err != nil {
		return "", nil, err
	} else if ts != nil {
		return e.agyTmuxRestart(ctx, *ts, req)
	}
	if !e.restarting.take(req.Target) {
		return "", nil, fmt.Errorf("session %s is being restarted already: a second restart would bring up a second session, so this one does nothing", req.Target)
	}
	defer e.restarting.give(req.Target)
	defer markRestarting(req.Target)()
	return e.sessionRestart(ctx, req)
}
