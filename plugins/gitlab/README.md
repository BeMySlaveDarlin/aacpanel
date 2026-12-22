# GitLab Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for self-hosted GitLab instances: contour chip (`mr` and `ci` segments), merge request and CI/CD pipeline lists, MR card with Overview, Threads (discussions with code snippets), and Diff tabs, pipeline view with stages and `needs` dependencies, seven mutating actions (`approve_mr`, `unapprove_mr`, `comment_mr`, `reply_thread`, `retry_pipeline`, `merge_mr`, `close_mr`), and keyed event polling (`poll_events`).

## Filters

The `mrs` and `pipelines` lists carry a token filter (`field = value`, `field != value`), saved filters, and recent searches, kept per instance in `$AACP_PLUGIN_STATE_DIR/filters.json` by `plugins/sdk`; `save_filter` and `delete_filter` change the saved ones, and `filter_values` suggests values.

- `mrs` fields: Involves (author or reviewer), Author, Reviewer, Assignee, Approved by, Label, Milestone, Project, Source branch, Target branch, Draft. Built-ins: Mine (`Involves = @me`, the default), Authored (`Author = @me`), Review requested (`Reviewer = @me`). Without tokens the list is every open merge request of the configured projects; with no projects configured or discovered, the viewer's own merge requests and reviews across the host.
- Mine is the chip's query: the viewer's authored and review-requested merge requests in one GraphQL call. Involves of anyone else, or Involves with other tokens, reads `user(username:)` (or `currentUser`) `authoredMergeRequests` and `reviewRequestedMergeRequests` with the filter arguments, one call per person, merged without duplicates. Without Involves the query is `project(fullPath:).mergeRequests(state: opened)` per project, three projects per call: GitLab caps a query's complexity at 250, and one project's merge requests with these fields score about 75.
- Tokens become `mergeRequests` arguments: `authorUsername`, `reviewerUsername`, `assigneeUsername`, `milestoneTitle` (one value each), `approvedBy`, `labelName`, `sourceBranches`, `targetBranches` (every value), `draft`, `search` with `in: [TITLE]`, the wildcards `reviewerWildcardId`, `assigneeWildcardId`, `milestoneWildcardId` for `@none` and `@any`, and `not` for `!=`. `labelName` needs GitLab 17.1 or later. Every token is also checked on the returned merge requests, which covers what the arguments cannot say: several values of a single-value field, `@any` of labels and approvers, several `!=` of one person.
- `pipelines` fields: Involves (ran the pipeline, or opened the merge request of its branch), Branch, Status, User, Source. Built-in: Mine (`Involves = @me`). One value each of Branch, Status, and Source goes into the REST query (`ref`, `status`, `source`). The view's `branch` argument, the link from a merge request card, comes before Branch tokens and sets Involves aside for that call, so the branch lists its pipelines whoever ran them; the other tokens still apply, and the filter block still shows the stored filter. User is `username` in the query, one list per person, since the list does not say who ran a pipeline.
- `filter_values`: members from `GET /projects/:id/members/all`, labels, active milestones, and branches, each merged across the configured projects; projects from the instance; enum fields from their options. Lists are kept 10 minutes per instance, and `query` filters them in memory.

Request budget: the view filter never reaches the chip or `poll_events`, which keep their own requests. Mine sends exactly the chip's GraphQL query and shares its snapshot, and the Mine pipelines read the chip's pipeline lists, so the chip after Mine, or Mine after the chip, costs nothing. Another merge request filter costs one GraphQL call per person of Involves, or one per three projects, plus `GET /api/v4/user` once per process when the chip has not named the viewer yet; it is kept 30 seconds by filter, so switching back and forth costs nothing. Pipeline tokens cost one REST list per project and person of User. `filter_values` costs one request per project for each kind of list, once per 10 minutes.

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/gitlab/bin/server` binary and directory hash.

## Runtime contract

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name (used if `contourName` in the context file is empty).
- `AACP_PLUGIN_STATE_DIR`: writable state directory for the instance.
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `token` (personal access token with the `api` scope). Not required for `list_hosts`.
- `AACP_PLUGIN_CONTEXT_FILE`: path to JSON holding `contourId`, `contourName`, `projects`, `sessions`, and `settings` (`baseUrl` and `projects`). When `baseUrl` is empty, a single GitLab host discovered from contour project git remotes is selected automatically; multiple candidates fail with a prompt to pick `baseUrl` in settings. Project paths support nested subgroups (`group/sub/project`).
- `AACP_GITLAB_API_URL`: test-only transport override for the GitLab API base URL (applied after `baseUrl` resolution succeeds).

## Check and test

```sh
go test ./plugins/gitlab/...
```
