package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"

	"aacpanel/plugins/sdk"
)

//go:embed ui/insights.html
var insightsHTML string

func newServer(app *githubPlugin) *sdk.Server {
	destructive := true
	return &sdk.Server{
		Name:    "github",
		Title:   "GitHub",
		Version: pluginVersion,
		Tools: []sdk.Tool{
			{
				Name:        "view_chip",
				Title:       "Contour chip",
				Description: "Returns PR and CI/CD segment counters for the contour chip.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.viewChip,
			},
			{
				Name:        "view_prs",
				Title:       "Pull requests",
				Description: "Lists open pull requests of the configured repositories that the active filter selects; Mine, the default, is yours and those awaiting your review.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Optional owner/repo filter"},
						"filter": sdk.FilterArgSchema(),
					},
				},
				ReadOnly: true,
				Call:     app.viewPRs,
			},
			{
				Name:        "view_runs",
				Title:       "CI/CD runs",
				Description: "Lists recent GitHub Actions workflow runs that the active filter selects; Mine, the default, is runs you started or on branches of your open pull requests.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Optional owner/repo filter"},
						"branch": map[string]any{"type": "string", "description": "Optional branch filter"},
						"filter": sdk.FilterArgSchema(),
					},
				},
				ReadOnly: true,
				Call:     app.viewRuns,
			},
			{
				Name:        "filter_values",
				Title:       "Filter values",
				Description: "Suggests values for a pull request or run filter field: people, labels, milestones, branches, and repositories.",
				InputSchema: sdk.FilterValuesSchema(),
				ReadOnly:    true,
				Call:        app.filterValues,
			},
			{
				Name:        "view_pr",
				Title:       "Pull request detail",
				Description: "Shows one pull request card with CI links, metadata, and review threads.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number"},
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number": map[string]any{"type": "integer", "description": "Pull request number"},
					},
				},
				ReadOnly: true,
				Call:     app.viewPR,
			},
			{
				Name:        "view_run",
				Title:       "Workflow run pipeline",
				Description: "Shows jobs, steps, logs, and needs dependencies for one Actions workflow run.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "run_id"},
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"run_id": map[string]any{"type": "integer", "description": "Workflow run ID"},
					},
				},
				ReadOnly: true,
				Call:     app.viewRun,
			},
			{
				Name:        "poll_events",
				Title:       "Poll GitHub events",
				Description: "Checks CI failures, review requests, and merged pull requests.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.pollEvents,
			},
			{
				Name:        "list_repos",
				Title:       "List repositories",
				Description: "Lists repositories accessible to the token plus inaccessible contour remotes.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listRepos,
			},
			{
				Name:        "review_pr",
				Title:       "Review PR",
				Description: "Submits an APPROVE, REQUEST_CHANGES, or COMMENT review on a pull request.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number", "event"},
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number": map[string]any{"type": "integer", "description": "Pull request number"},
						"event":  map[string]any{"type": "string", "enum": []string{"APPROVE", "REQUEST_CHANGES", "COMMENT"}},
						"body":   map[string]any{"type": "string", "description": "Required for REQUEST_CHANGES and COMMENT"},
					},
				},
				ReadOnly: false,
				Call:     app.actionReviewPR,
			},
			{
				Name:        "comment_pr",
				Title:       "Comment on PR",
				Description: "Posts a general comment on a pull request conversation.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number", "body"},
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number": map[string]any{"type": "integer", "description": "Pull request number"},
						"body":   map[string]any{"type": "string", "description": "Comment markdown text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionCommentPR,
			},
			{
				Name:        "reply_thread",
				Title:       "Reply to review thread",
				Description: "Posts a reply to an existing pull request review comment thread.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number", "comment_id", "body"},
					"properties": map[string]any{
						"repo":       map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number":     map[string]any{"type": "integer", "description": "Pull request number"},
						"comment_id": map[string]any{"type": "integer", "description": "Root review comment ID"},
						"body":       map[string]any{"type": "string", "description": "Reply markdown text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionReplyThread,
			},
			{
				Name:        "rerun_ci",
				Title:       "Rerun CI workflow",
				Description: "Reruns all jobs or only failed jobs for a GitHub Actions workflow run.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "run_id"},
					"properties": map[string]any{
						"repo":        map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"run_id":      map[string]any{"type": "integer", "description": "Workflow run ID"},
						"failed_only": map[string]any{"type": "boolean", "description": "Rerun only failed jobs"},
					},
				},
				ReadOnly: false,
				Call:     app.actionRerunCI,
			},
			{
				Name:        "merge_pr",
				Title:       "Merge PR",
				Description: "Merges an open pull request using merge, squash, or rebase.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number"},
					"properties": map[string]any{
						"repo":         map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number":       map[string]any{"type": "integer", "description": "Pull request number"},
						"method":       map[string]any{"type": "string", "enum": []string{"merge", "squash", "rebase"}},
						"commit_title": map[string]any{"type": "string", "description": "Optional merge commit title"},
					},
				},
				ReadOnly:    false,
				Destructive: &destructive,
				Call:        app.actionMergePR,
			},
			{
				Name:        "close_pr",
				Title:       "Close PR",
				Description: "Closes an open pull request without merging.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"repo", "number"},
					"properties": map[string]any{
						"repo":   map[string]any{"type": "string", "description": "Repository in owner/repo form"},
						"number": map[string]any{"type": "integer", "description": "Pull request number"},
					},
				},
				ReadOnly:    false,
				Destructive: &destructive,
				Call:        app.actionClosePR,
			},
			app.filters.SaveFilterTool(app.filterViewFor),
			app.filters.DeleteFilterTool(app.filterViewFor),
		},
		Resources: []sdk.Resource{
			{
				URI:      "ui://github/insights",
				Name:     "insights",
				Title:    "GitHub Insights",
				MIMEType: "text/html;profile=mcp-app",
				Text:     insightsHTML,
			},
		},
	}
}

func main() {
	contourCtx, err := sdk.LoadContext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "github plugin: %v\n", err)
		os.Exit(1)
	}
	app := newGitHubPlugin(contourCtx, newGHClient())
	if err := newServer(app).ServeStdio(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "github plugin: %v\n", err)
		os.Exit(1)
	}
}
