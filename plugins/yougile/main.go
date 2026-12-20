package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"aacpanel/plugins/sdk"
)

func configuredTaskTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(envTaskTTL))
	if raw == "" {
		return taskListCacheTTL
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return taskListCacheTTL
	}
	return d
}

func newServer(app *yougilePlugin) *sdk.Server {
	destructive := true
	return &sdk.Server{
		Name:    "yougile",
		Title:   "YouGile",
		Version: pluginVersion,
		Tools: []sdk.Tool{
			{
				Name:        "view_chip",
				Title:       "Contour chip",
				Description: "Returns the count of your tasks in selected chip columns (bad tone when any is overdue).",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.viewChip,
			},
			{
				Name:        "view_board",
				Title:       "Task board",
				Description: "Displays board columns in YouGile order with optional saved filter selection.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"filter": map[string]any{"type": "string", "description": "Filter ID to activate and apply (defaults to the last active filter or \"all\")"},
					},
				},
				ReadOnly: true,
				Call:     app.viewBoard,
			},
			{
				Name:        "view_task",
				Title:       "Task detail",
				Description: "Shows one task card with metadata, description, checklists, chat comments, and actions.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"taskId"},
					"properties": map[string]any{
						"taskId": map[string]any{"type": "string", "description": "YouGile task ID"},
					},
				},
				ReadOnly: true,
				Call:     app.viewTask,
			},
			{
				Name:        "poll_events",
				Title:       "Poll YouGile events",
				Description: "Checks newly assigned tasks and tasks moved externally to another column.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.pollEvents,
			},
			{
				Name:        "list_boards",
				Title:       "List YouGile boards",
				Description: "Lists accessible YouGile boards grouped by project.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listBoards,
			},
			{
				Name:        "list_columns",
				Title:       "List board columns",
				Description: "Lists columns of the configured YouGile board in board order.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listColumns,
			},
			{
				Name:            "move_task",
				Title:           "Move task to column",
				Description:     "Moves a YouGile task to another column on the board.",
				InputSchema:     moveTaskBaseSchema(nil),
				InputSchemaFunc: app.moveTaskSchema,
				ReadOnly:        false,
				Call:            app.actionMoveTask,
			},
			{
				Name:        "complete_task",
				Title:       "Complete or reopen task",
				Description: "Marks a YouGile task as completed or reopens it.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"taskId"},
					"properties": map[string]any{
						"taskId":    map[string]any{"type": "string", "title": "Task ID", "description": "YouGile task ID"},
						"completed": map[string]any{"type": "boolean", "title": "Completed", "description": "True to complete, false to reopen (defaults to true)"},
					},
				},
				ReadOnly: false,
				Call:     app.actionCompleteTask,
			},
			{
				Name:        "comment_task",
				Title:       "Comment on task",
				Description: "Posts a message to the YouGile task chat.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"taskId", "body"},
					"properties": map[string]any{
						"taskId": map[string]any{"type": "string", "title": "Task ID", "description": "YouGile task ID"},
						"body":   map[string]any{"type": "string", "title": "Comment", "description": "Comment text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionCommentTask,
			},
			{
				Name:            "save_filter",
				Title:           "Save board filter",
				Description:     "Creates or updates a saved board filter and makes it active.",
				InputSchema:     saveFilterBaseSchema(),
				InputSchemaFunc: app.saveFilterSchema,
				ReadOnly:        false,
				Call:            app.actionSaveFilter,
			},
			{
				Name:        "delete_filter",
				Title:       "Delete board filter",
				Description: "Deletes a saved board filter (the built-in \"all\" filter cannot be deleted).",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"id"},
					"properties": map[string]any{
						"id": map[string]any{"type": "string", "title": "Filter ID", "description": "Saved filter ID to delete"},
					},
				},
				ReadOnly:    false,
				Destructive: &destructive,
				Call:        app.actionDeleteFilter,
			},
		},
	}
}

func main() {
	contourCtx, err := sdk.LoadContext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "yougile plugin: %v\n", err)
		os.Exit(1)
	}
	app := newYouGilePlugin(contourCtx, newYGClient(), configuredTaskTTL())
	if err := newServer(app).ServeStdio(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "yougile plugin: %v\n", err)
		os.Exit(1)
	}
}
