package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"aacpanel/plugins/sdk"
)

func configuredIssueTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(envIssueTTL))
	if raw == "" {
		return issueCacheTTL
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return issueCacheTTL
	}
	return d
}

func newServer(app *jiraPlugin) *sdk.Server {
	return &sdk.Server{
		Name:    "jira",
		Title:   "Jira",
		Version: pluginVersion,
		Tools: []sdk.Tool{
			{
				Name:        "view_chip",
				Title:       "Contour chip",
				Description: "Returns the count of your issues in selected chip statuses (bad tone when any is overdue).",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.viewChip,
			},
			{
				Name:        "view_board",
				Title:       "Issue board",
				Description: "Displays workflow status columns with the open issues the active filter selects and Done columns as drop targets.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"filter": sdk.FilterArgSchema(),
					},
				},
				ReadOnly: true,
				Call:     app.viewBoard,
			},
			{
				Name:        "filter_values",
				Title:       "Board filter values",
				Description: "Suggests values for a board filter field: assignable people, statuses, issue types, priorities, labels, projects.",
				InputSchema: sdk.FilterValuesSchema(),
				ReadOnly:    true,
				Call:        app.filterValues,
			},
			{
				Name:        "view_issue",
				Title:       "Issue detail",
				Description: "Shows one Jira issue card with metadata, ADF description, comments thread, and available transitions.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey"},
					"properties": map[string]any{
						"issueKey": map[string]any{"type": "string", "description": "Jira issue key (for example LMS-1234)"},
					},
				},
				ReadOnly: true,
				Call:     app.viewIssue,
			},
			{
				Name:        "poll_events",
				Title:       "Poll Jira events",
				Description: "Checks newly assigned issues and issues whose status changed externally.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.pollEvents,
			},
			{
				Name:        "list_projects",
				Title:       "List Jira projects",
				Description: "Lists Jira projects visible to the authenticated user.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listProjects,
			},
			{
				Name:        "list_boards",
				Title:       "List Jira boards",
				Description: "Lists Jira Software boards of the selected projects (or all visible boards when empty).",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listBoards,
			},
			{
				Name:        "list_statuses",
				Title:       "List workflow statuses",
				Description: "Lists deduplicated statuses for the selected projects (or all statuses when empty).",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listStatuses,
			},
			{
				Name:        "move_issue",
				Title:       "Transition issue",
				Description: "Transitions a Jira issue to another status or transition ID; returns structuredContent.needs when required transition fields are missing.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey"},
					"properties": map[string]any{
						"issueKey":     map[string]any{"type": "string", "title": "Issue key", "description": "Jira issue key"},
						"statusId":     map[string]any{"type": "string", "title": "Target status ID", "description": "Target Jira status ID or name"},
						"transitionId": map[string]any{"type": "string", "title": "Transition ID", "description": "Jira transition ID"},
						"fields":       map[string]any{"type": "object", "title": "Transition fields", "description": "Optional or requested fields for the transition"},
					},
				},
				ReadOnly: false,
				Call:     app.actionMoveIssue,
			},
			{
				Name:        "comment_issue",
				Title:       "Comment on issue",
				Description: "Posts a plain-text comment converted to ADF paragraphs on a Jira issue.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey", "body"},
					"properties": map[string]any{
						"issueKey": map[string]any{"type": "string", "title": "Issue key", "description": "Jira issue key"},
						"body":     map[string]any{"type": "string", "title": "Comment", "description": "Comment text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionCommentIssue,
			},
			app.saveFilterTool(),
			app.filters.DeleteFilterTool(app.filterViewFor),
		},
	}
}

func main() {
	contourCtx, err := sdk.LoadContext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "jira plugin: %v\n", err)
		os.Exit(1)
	}
	app := newJiraPlugin(contourCtx, newJiraClient(), configuredIssueTTL())
	if err := newServer(app).ServeStdio(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "jira plugin: %v\n", err)
		os.Exit(1)
	}
}
