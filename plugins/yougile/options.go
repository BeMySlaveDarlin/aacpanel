package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

func (p *yougilePlugin) listBoards(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	projects, err := p.yg.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	boards, err := p.yg.ListBoards(ctx)
	if err != nil {
		return nil, err
	}

	projTitles := make(map[string]string, len(projects))
	for _, proj := range projects {
		title := strings.TrimSpace(proj.Title)
		if title == "" {
			title = proj.ID
		}
		projTitles[proj.ID] = title
	}

	boardTitles := make(map[string]string, len(boards))
	opts := make([]sdk.Option, 0, len(boards))
	for _, b := range boards {
		title := strings.TrimSpace(b.Title)
		if title == "" {
			title = b.ID
		}
		boardTitles[b.ID] = title
		group := projTitles[b.ProjectID]
		hint := ""
		if group != "" {
			hint = "Project: " + group
		}
		opts = append(opts, sdk.Option{
			Value: b.ID,
			Label: title,
			Group: group,
			Hint:  hint,
		})
	}
	p.metaCache.Set("board_titles", boardTitles, "meta")
	if selected := sdk.StringSetting(p.ctx.Settings, "board"); selected != "" {
		if title := boardTitles[selected]; title != "" {
			p.saveBoardTitle(selected, title)
		}
	}

	slices.SortFunc(opts, func(a, b sdk.Option) int {
		if c := strings.Compare(strings.ToLower(a.Group), strings.ToLower(b.Group)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})

	note := fmt.Sprintf("%d boards available", len(opts))
	if len(opts) == 1 {
		note = "1 board available"
	}
	return sdk.BuildOptionsResult(nil, nil, opts, note), nil
}

func (p *yougilePlugin) listColumns(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	boardID := sdk.StringSetting(p.ctx.Settings, "board")
	if boardID == "" {
		return sdk.BuildOptionsResult(nil, nil, nil, "Select a board first, save settings, then refresh columns"), nil
	}
	cols, stale, err := p.loadColumns(ctx, boardID, true)
	if err != nil {
		return nil, err
	}
	opts := make([]sdk.Option, 0, len(cols))
	for _, col := range cols {
		opts = append(opts, sdk.Option{
			Value: col.ID,
			Label: columnTitle(col),
		})
	}
	note := fmt.Sprintf("%d columns on board", len(opts))
	if len(opts) == 1 {
		note = "1 column on board"
	}
	if stale {
		note += " (stale; rate limited)"
	}
	return sdk.BuildOptionsResult(nil, nil, opts, note), nil
}
