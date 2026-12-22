package main

import (
	"context"
	"fmt"
	"os"

	"aacpanel/plugins/sdk"
)

func newServer(app *gitlabPlugin) *sdk.Server {
	destructive := true
	return &sdk.Server{
		Name:    "gitlab",
		Title:   "GitLab",
		Version: pluginVersion,
		Tools: []sdk.Tool{
			{
				Name:        "view_chip",
				Title:       "Contour chip",
				Description: "Returns MR and CI/CD segment counters for the contour chip.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.viewChip,
			},
			{
				Name:        "view_mrs",
				Title:       "Merge requests",
				Description: "Lists open merge requests of the configured projects that the active filter selects; Mine, the default, is yours and those awaiting your review.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Optional group/[sub/]project filter"},
						"filter":  sdk.FilterArgSchema(),
					},
				},
				ReadOnly: true,
				Call:     app.viewMRs,
			},
			{
				Name:        "view_pipelines",
				Title:       "CI/CD pipelines",
				Description: "Lists recent GitLab CI/CD pipelines that the active filter selects; Mine, the default, is pipelines you ran or on branches of your open merge requests.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Optional group/[sub/]project filter"},
						"branch":  map[string]any{"type": "string", "description": "Optional branch/ref filter"},
						"filter":  sdk.FilterArgSchema(),
					},
				},
				ReadOnly: true,
				Call:     app.viewPipelines,
			},
			{
				Name:        "filter_values",
				Title:       "Filter values",
				Description: "Suggests values for a merge request or pipeline filter field: members, labels, milestones, branches, and projects.",
				InputSchema: sdk.FilterValuesSchema(),
				ReadOnly:    true,
				Call:        app.filterValues,
			},
			{
				Name:        "view_mr",
				Title:       "Merge request detail",
				Description: "Shows one merge request card with overview, discussion threads, and diffs.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid"},
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":     map[string]any{"type": "integer", "description": "Merge request IID"},
					},
				},
				ReadOnly: true,
				Call:     app.viewMR,
			},
			{
				Name:        "view_pipeline",
				Title:       "Pipeline stages and jobs",
				Description: "Shows jobs grouped by stage, needs graph edges, and log links for one pipeline.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "pipeline_id"},
					"properties": map[string]any{
						"project":     map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"pipeline_id": map[string]any{"type": "integer", "description": "Pipeline ID"},
					},
				},
				ReadOnly: true,
				Call:     app.viewPipeline,
			},
			{
				Name:        "poll_events",
				Title:       "Poll GitLab events",
				Description: "Checks failed pipelines, review requests, and merged merge requests.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.pollEvents,
			},
			{
				Name:        "list_hosts",
				Title:       "List GitLab hosts",
				Description: "Lists GitLab hosts discovered from contour project git remotes without requiring a token.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listHosts,
			},
			{
				Name:        "list_projects",
				Title:       "List GitLab projects",
				Description: "Lists projects visible to the token plus contour remotes on the selected host.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				ReadOnly:    true,
				Call:        app.listProjects,
			},
			{
				Name:        "approve_mr",
				Title:       "Approve MR",
				Description: "Approves an open merge request.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid"},
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":     map[string]any{"type": "integer", "description": "Merge request IID"},
					},
				},
				ReadOnly: false,
				Call:     app.actionApproveMR,
			},
			{
				Name:        "unapprove_mr",
				Title:       "Unapprove MR",
				Description: "Removes your approval from a merge request.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid"},
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":     map[string]any{"type": "integer", "description": "Merge request IID"},
					},
				},
				ReadOnly: false,
				Call:     app.actionUnapproveMR,
			},
			{
				Name:        "comment_mr",
				Title:       "Comment on MR",
				Description: "Posts a general note on a merge request.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid", "body"},
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":     map[string]any{"type": "integer", "description": "Merge request IID"},
						"body":    map[string]any{"type": "string", "description": "Comment markdown text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionCommentMR,
			},
			{
				Name:        "reply_thread",
				Title:       "Reply to discussion thread",
				Description: "Posts a reply note to an existing merge request discussion thread.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid", "discussion_id", "body"},
					"properties": map[string]any{
						"project":       map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":           map[string]any{"type": "integer", "description": "Merge request IID"},
						"discussion_id": map[string]any{"type": "string", "description": "GitLab discussion ID"},
						"body":          map[string]any{"type": "string", "description": "Reply markdown text"},
					},
				},
				ReadOnly: false,
				Call:     app.actionReplyThread,
			},
			{
				Name:        "retry_pipeline",
				Title:       "Retry failed pipeline jobs",
				Description: "Retries failed or cancelled jobs in a GitLab CI/CD pipeline.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "pipeline_id"},
					"properties": map[string]any{
						"project":     map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"pipeline_id": map[string]any{"type": "integer", "description": "Pipeline ID"},
					},
				},
				ReadOnly: false,
				Call:     app.actionRetryPipeline,
			},
			{
				Name:        "merge_mr",
				Title:       "Merge MR",
				Description: "Merges an open merge request.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid"},
					"properties": map[string]any{
						"project":              map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":                  map[string]any{"type": "integer", "description": "Merge request IID"},
						"squash":               map[string]any{"type": "boolean", "description": "Squash commits on merge"},
						"delete_source_branch": map[string]any{"type": "boolean", "description": "Remove source branch after merge"},
						"commit_message":       map[string]any{"type": "string", "description": "Optional merge commit message"},
					},
				},
				ReadOnly:    false,
				Destructive: &destructive,
				Call:        app.actionMergeMR,
			},
			{
				Name:        "close_mr",
				Title:       "Close MR",
				Description: "Closes an open merge request without merging.",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"project", "iid"},
					"properties": map[string]any{
						"project": map[string]any{"type": "string", "description": "Project path (supports subgroups)"},
						"iid":     map[string]any{"type": "integer", "description": "Merge request IID"},
					},
				},
				ReadOnly:    false,
				Destructive: &destructive,
				Call:        app.actionCloseMR,
			},
			app.filters.SaveFilterTool(app.filterViewFor),
			app.filters.DeleteFilterTool(app.filterViewFor),
		},
	}
}

func main() {
	contourCtx, err := sdk.LoadContext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gitlab plugin: %v\n", err)
		os.Exit(1)
	}
	app := newGitLabPlugin(contourCtx, newGLClient())
	if err := newServer(app).ServeStdio(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "gitlab plugin: %v\n", err)
		os.Exit(1)
	}
}
