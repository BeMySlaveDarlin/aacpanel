# Jira Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for Jira Cloud REST API v3 (Basic authentication with `email` and Atlassian API `token`): contour chip (single `task` counter turning `bad` on overdue issues), workflow board view (`board`) with deduplicated status columns and Done columns as drop targets, issue card view (`issue`) with ADF-to-Markdown description and comments thread, two mutating actions (`move_issue` with dynamic `needs` field requests and `comment_issue` posting ADF paragraphs), dynamic settings option tools (`list_projects`, `list_statuses`), and event polling (`poll_events` for newly assigned and externally transitioned issues).

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/jira/bin/server` binary and directory hash.

## Request budget

- Search uses `POST /rest/api/3/search/jql` with `nextPageToken` pagination and a 500-issue ceiling (never the legacy `/rest/api/3/search` endpoint).
- Cold `view_board` issues 1 paginated search request plus workflow status lookups (`/rest/api/3/project/{key}/statuses`, cached for 10 min in memory and on disk in `state.json`).
- Warm `view_board` and `view_chip` right after `view_board` issue 0 requests within the 60 s issue cache TTL.
- `tools/list` never makes network calls.
- `poll_events` issues 1 search/jql request.
- `GET /rest/api/3/issue/{key}/transitions?expand=transitions.fields` runs on demand without caching so required fields stay accurate.
- On HTTP `429`, the plugin honors `Retry-After` (defaulting to 30 s, clamped to 5 min), suppresses network calls until the cooldown expires, and serves the previous snapshot marked stale when available.

## Runtime contract

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name.
- `AACP_PLUGIN_STATE_DIR`: writable state directory storing `state.json` (cached `myself`, projects, statuses, poll snapshot, and self-move markers; no raw secrets).
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `token` (Atlassian API token).
- `AACP_PLUGIN_CONTEXT_FILE`: path to JSON holding contour metadata and `settings`:
  - `baseUrl`: Jira Cloud base URL (`x-network`).
  - `email`: Atlassian account email for Basic auth.
  - `projects`: optional array of project keys (chosen via `list_projects`; empty includes all visible projects).
  - `chipStatuses`: optional array of status IDs counted on the contour chip (chosen via `list_statuses`; empty counts all statuses outside the Done category).
- `AACP_JIRA_API_URL`: test-only override for the Jira API base URL.
- `AACP_JIRA_ISSUE_TTL`: test-only duration override for the search cache TTL (defaults to `60s`).

## Check and test

```sh
go test ./plugins/jira/...
```
