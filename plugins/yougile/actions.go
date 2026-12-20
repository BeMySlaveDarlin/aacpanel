package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"aacpanel/plugins/sdk"
)

func moveTaskBaseSchema(enum []string) map[string]any {
	colProp := map[string]any{
		"type":        "string",
		"title":       "Target column",
		"description": "Target board column name or ID",
	}
	if len(enum) > 0 {
		colProp["enum"] = enum
	}
	return map[string]any{
		"type":     "object",
		"required": []string{"taskId", "columnId"},
		"properties": map[string]any{
			"taskId": map[string]any{
				"type":        "string",
				"title":       "Task ID",
				"description": "YouGile task ID",
			},
			"columnId": colProp,
		},
	}
}

func columnEnumLabels(cols []ygColumn) []string {
	counts := make(map[string]int, len(cols))
	for _, col := range cols {
		counts[columnTitle(col)]++
	}
	out := make([]string, 0, len(cols))
	for _, col := range cols {
		title := columnTitle(col)
		if counts[title] > 1 {
			out = append(out, fmt.Sprintf("%s [%s]", title, col.ID))
		} else {
			out = append(out, title)
		}
	}
	return out
}

func (p *yougilePlugin) moveTaskSchema(ctx context.Context) map[string]any {
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	if boardID == "" {
		return moveTaskBaseSchema(nil)
	}
	// Check the secret locally so manifest checks with no credentials make zero network calls.
	if _, err := readAPIKey(); err != nil {
		return moveTaskBaseSchema(nil)
	}
	cols, _, err := p.loadColumns(ctx, boardID, false)
	if err != nil || len(cols) == 0 {
		return moveTaskBaseSchema(nil)
	}
	return moveTaskBaseSchema(columnEnumLabels(cols))
}

func matchColumn(cols []ygColumn, raw string) (ygColumn, bool) {
	needle := strings.TrimSpace(raw)
	if needle == "" {
		return ygColumn{}, false
	}
	for _, col := range cols {
		if col.ID == needle {
			return col, true
		}
	}
	for _, col := range cols {
		disamb := fmt.Sprintf("%s [%s]", columnTitle(col), col.ID)
		if disamb == needle {
			return col, true
		}
	}
	for _, col := range cols {
		if columnTitle(col) == needle {
			return col, true
		}
	}
	for _, col := range cols {
		if strings.EqualFold(columnTitle(col), needle) {
			return col, true
		}
	}
	return ygColumn{}, false
}

func (p *yougilePlugin) resolveMoveColumn(ctx context.Context, rawCol string) (id, title string, err error) {
	rawCol = strings.TrimSpace(rawCol)
	if rawCol == "" {
		return "", "", fmt.Errorf("columnId is required")
	}
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	if boardID == "" {
		clean, err := validateID("columnId", rawCol)
		if err != nil {
			return "", "", err
		}
		return clean, clean, nil
	}
	cols, stale, loadErr := p.loadColumns(ctx, boardID, false)
	if loadErr != nil {
		return "", "", loadErr
	}
	if col, ok := matchColumn(cols, rawCol); ok {
		return col.ID, columnTitle(col), nil
	}
	if !stale {
		if freshCols, _, ferr := p.loadColumns(ctx, boardID, true); ferr == nil {
			cols = freshCols
			if col, ok := matchColumn(cols, rawCol); ok {
				return col.ID, columnTitle(col), nil
			}
		}
	}
	names := make([]string, 0, len(cols))
	for _, col := range cols {
		names = append(names, columnTitle(col))
	}
	return "", "", fmt.Errorf("unknown column %q (available: %s)", rawCol, strings.Join(names, ", "))
}

func (p *yougilePlugin) actionMoveTask(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		TaskID   string `json:"taskId"`
		ColumnID string `json:"columnId"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	taskID, err := validateID("taskId", args.TaskID)
	if err != nil {
		return nil, err
	}
	targetID, targetTitle, err := p.resolveMoveColumn(ctx, args.ColumnID)
	if err != nil {
		return nil, err
	}
	if err := p.yg.UpdateTask(ctx, taskID, map[string]any{"columnId": targetID}); err != nil {
		return nil, err
	}
	p.recordSelfMove(taskID, targetID)
	p.invalidateTaskCache()
	return sdk.TextResult(fmt.Sprintf("moved task %s to %s", taskID, targetTitle)), nil
}

func (p *yougilePlugin) actionCompleteTask(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		TaskID    string `json:"taskId"`
		Completed *bool  `json:"completed"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	taskID, err := validateID("taskId", args.TaskID)
	if err != nil {
		return nil, err
	}
	completed := true
	if args.Completed != nil {
		completed = *args.Completed
	}
	if err := p.yg.UpdateTask(ctx, taskID, map[string]any{"completed": completed}); err != nil {
		return nil, err
	}
	p.invalidateTaskCache()
	if completed {
		return sdk.TextResult(fmt.Sprintf("completed task %s", taskID)), nil
	}
	return sdk.TextResult(fmt.Sprintf("reopened task %s", taskID)), nil
}

func (p *yougilePlugin) actionCommentTask(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		TaskID string `json:"taskId"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	taskID, err := validateID("taskId", args.TaskID)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	if err := p.yg.SendChatMessage(ctx, taskID, body); err != nil {
		return nil, err
	}
	p.invalidateTaskCache()
	return sdk.TextResult(fmt.Sprintf("posted comment on task %s", taskID)), nil
}
