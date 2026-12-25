package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"aacpanel/plugins/sdk"
)

func (p *yougilePlugin) recordSelfMove(taskID, columnID string) {
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.SelfMoves == nil {
		p.state.SelfMoves = make(map[string]selfMoveSnap)
	}
	// PollTasks keeps the column poll_events last saw. Moving it here would
	// leave the recorded move unconsumed, so it would later swallow someone
	// else's move into the same column, and a task list that still shows the
	// old column would be announced as a move back.
	p.state.SelfMoves[taskID] = selfMoveSnap{
		ColumnID: columnID,
		At:       p.now(),
	}
	p.saveStateLocked()
	p.mu.Unlock()
}

func (p *yougilePlugin) pollEvents(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	boardID, err := p.requireBoardID()
	if err != nil {
		return nil, err
	}
	viewer, err := p.loadViewer(ctx)
	if err != nil {
		return nil, err
	}
	// Read columns strictly from cache/state so poll_events stays at a single task-list request.
	cols := p.cachedColumnsOnly(boardID)
	colTitles := make(map[string]string, len(cols))
	for _, col := range cols {
		colTitles[col.ID] = columnTitle(col)
	}
	tasks, fetchedAt, stale, err := p.loadMyTasks(ctx, viewer.ID, true)
	if err != nil {
		return nil, err
	}
	if stale {
		return sdk.StructuredResult("0 events (stale; rate limited)", map[string]any{"events": []map[string]any{}}), nil
	}

	now := p.now()
	team := sdk.StringSetting(p.ctx.Settings, "team")
	atStr := fetchedAt.UTC().Format(time.RFC3339)

	current := make(map[string]pollTaskSnap)
	currentTasks := make(map[string]ygTask)
	for _, t := range tasks {
		if t.Deleted || t.Archived || t.ColumnID == "" {
			continue
		}
		if len(colTitles) > 0 {
			if _, onBoard := colTitles[t.ColumnID]; !onBoard {
				continue
			}
		}
		current[t.ID] = pollTaskSnap{
			ColumnID: t.ColumnID,
			Key:      taskKey(t),
			Title:    taskTitle(t),
		}
		currentTasks[t.ID] = t
	}

	p.mu.Lock()
	p.ensureStateLocked()
	initialized := p.state.PollInit
	prevTasks := p.state.PollTasks
	selfMoves := p.state.SelfMoves
	if prevTasks == nil {
		prevTasks = make(map[string]pollTaskSnap)
	}
	nextSelfMoves := make(map[string]selfMoveSnap)
	for id, sm := range selfMoves {
		if now.Sub(sm.At) <= selfMoveMaxAge {
			nextSelfMoves[id] = sm
		}
	}

	var rows []sdk.EventRow

	if initialized {
		for id, cur := range current {
			t := currentTasks[id]
			key := cur.Key
			title := cur.Title
			label := title
			if key != "" {
				label = key + " " + title
			}
			prev, existed := prevTasks[id]
			if !existed {
				evKey := "task_assigned:" + id
				ev := map[string]any{
					"event":     "task_assigned",
					"key":       evKey,
					"title":     sdk.TruncateRunes("Assigned: "+label, 200),
					"view":      "task",
					"viewArgs":  map[string]any{"taskId": id},
					"relations": taskRelations(p.ctx, t),
					"at":        atStr,
				}
				if colName := colTitles[cur.ColumnID]; colName != "" {
					ev["body"] = colName
				}
				if u := buildTaskURL(team, key); u != "" {
					ev["url"] = u
				}
				rows = append(rows, sdk.EventRow{At: atStr, Key: evKey, Item: ev})
				continue
			}
			if cur.ColumnID == prev.ColumnID {
				continue
			}
			if sm, ok := nextSelfMoves[id]; ok && sm.ColumnID == cur.ColumnID {
				delete(nextSelfMoves, id)
				continue
			}
			fromName := colTitles[prev.ColumnID]
			if fromName == "" {
				fromName = prev.ColumnID
			}
			toName := colTitles[cur.ColumnID]
			if toName == "" {
				toName = cur.ColumnID
			}
			evKey := fmt.Sprintf("task_moved:%s:%s->%s", id, prev.ColumnID, cur.ColumnID)
			ev := map[string]any{
				"event":     "task_moved",
				"key":       evKey,
				"title":     sdk.TruncateRunes("Moved: "+label, 200),
				"body":      fmt.Sprintf("%s -> %s", fromName, toName),
				"view":      "task",
				"viewArgs":  map[string]any{"taskId": id},
				"relations": taskRelations(p.ctx, t),
				"at":        atStr,
			}
			if u := buildTaskURL(team, key); u != "" {
				ev["url"] = u
			}
			rows = append(rows, sdk.EventRow{At: atStr, Key: evKey, Item: ev})
		}
	}

	p.state.PollInit = true
	p.state.PollTasks = current
	p.state.SelfMoves = nextSelfMoves
	p.saveStateLocked()
	p.mu.Unlock()

	return sdk.BuildEventsResult(rows), nil
}
