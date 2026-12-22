# Jira Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for Jira Cloud REST API v3 (Basic authentication with `email` and Atlassian API `token`): contour chip (single `task` counter turning `bad` on overdue issues), workflow board view (`board`) with deduplicated status columns in the order of the project's Jira Software board, Done columns as drop targets, token filters, saved filters, and recent searches, issue card view (`issue`) with ADF-to-Markdown description and comments thread, four mutating actions (`move_issue` with dynamic `needs` field requests, `comment_issue` posting ADF paragraphs, and the shared `save_filter` and `delete_filter` from `plugins/sdk`), value suggestions for the board filter (`filter_values`), dynamic settings option tools (`list_projects`, `list_boards`, `list_statuses`), and event polling (`poll_events` for newly assigned and externally transitioned issues).

## Board filters

The board filters by tokens `field op value` (see the plugins part of `ARCHITECTURE.md`); the plugin keeps and applies them, the panel draws them. Every token goes into the JQL of the search, so nothing is filtered in memory and the 500-issue ceiling applies to the filtered result.

| Field | Operators | Several tokens | Values | Special | JQL |
|---|---|---|---|---|---|
| Assignee (`assignee`) | `=`, `!=` | OR | account ids, from `filter_values` | `@me`, `@none`, `@any` | `assignee` |
| Reporter (`reporter`) | `=`, `!=` | OR | account ids | `@me`, `@none`, `@any` | `reporter` |
| Status (`status`) | `=`, `!=` | OR | status names | | `status` |
| Type (`type`) | `=`, `!=` | OR | issue type names | | `issuetype` |
| Priority (`priority`) | `=`, `!=` | OR | priority names | | `priority` |
| Label (`label`) | `=`, `!=` | AND | labels | `@none`, `@any` | `labels` |
| Project (`project`) | `=`, `!=` | OR | project keys | | `project` |
| Due (`due`) | `=` | one | `overdue`, `week` (next 7 days, overdue included) | `@none`, `@any` | `duedate` |

- The base without tokens is `statusCategory != Done AND project in (<projects>)`, every open issue of the configured projects, or of every visible project when none are configured. The built-in Mine (`Assignee = @me`) is what an empty store opens with; its JQL is the one the chip and `poll_events` run.
- `@me` is `currentUser()`, which JQL takes only with `=` and `!=`, so it is a clause of its own beside an `in (...)` list. `@none` is `is EMPTY`, `@any` is `is not EMPTY`.
- `!=` is `!=` or `not in`. JQL leaves out issues where the field is empty, so on a field that takes `@none` the clause adds `OR <field> is EMPTY`: an unassigned issue is not assigned to Alex.
- Values and the text are JQL strings in double quotes with `\` and `"` escaped, so a quote in a value cannot close the string and add clauses. Text is `text ~ "<text>"`.
- Due dates compare with today and today + 7 days in UTC, the day the Overdue badge counts from. A Due value other than `overdue`, `week`, `@none`, and `@any` is a `bad_filter` before anything is stored, on the board and in `save_filter`.
- A search that reaches 500 issues adds `(first 500 shown)` to the board title.

## Column order

The board has a column for every workflow status of the configured projects and for every status an issue on it is in. The columns follow the project's Jira Software (agile) board:

- The agile board is the one the `board` setting names, or, when the setting is empty, the first board the agile API returns for the first configured project. With no projects configured and no board chosen there is none.
- Open statuses the agile board maps to a column come first, column by column, and within one column in the order the board configuration lists them.
- Open statuses the agile board does not show follow in workflow order: the order `/rest/api/3/project/{key}/statuses` returns them, projects in the configured order.
- Done-category statuses come last in workflow order, wherever the agile board puts them; they stay empty as drop targets.
- Without an agile board order (no Jira Software, no board, no permission, or any other failure of the agile API) the columns keep the workflow order, open statuses first and Done last, and the board shows no error.

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/jira/bin/server` binary and directory hash.

## Request budget

- Search uses `POST /rest/api/3/search/jql` with `nextPageToken` pagination and a 500-issue ceiling (never the legacy `/rest/api/3/search` endpoint).
- Cold `view_board` issues 1 paginated search request plus workflow status lookups (`/rest/api/3/project/{key}/statuses`, cached for 10 min in memory and on disk in `state.json`).
- Cold `view_board` also reads the column order of the agile board: `GET /rest/agile/1.0/board?projectKeyOrId=<first project>&maxResults=1` when the `board` setting is empty, then `GET /rest/agile/1.0/board/{id}/configuration`. Every outcome is kept for 10 min, a found order or a failure in memory and in `state.json`, a 429's fallback in memory, so the board asks at most once for the board list and once for the configuration in 10 min. `view_chip`, `poll_events`, and `filter_values` never ask for it. A 429 on the agile API starts the same cooldown as any other and serves the last column order kept for that board, or the workflow order.
- `list_boards` reads `GET /rest/agile/1.0/board?projectKeyOrId=<key>` once per configured project (pages of 50, at most 200 boards each), or every visible board when no projects are configured, on every call.
- Searches are cached by their JQL for the 60 s issue cache TTL. Warm `view_board`, `view_chip` right after `view_board` on Mine (the same JQL), and switching between filters already searched within the TTL issue 0 requests; a filter not searched yet issues 1 paginated search.
- `filter_values` reads each list once per 10 min: statuses as `list_statuses` does, projects as `list_projects` does (both share their caches), `GET /rest/api/3/issuetype`, `GET /rest/api/3/priority/search`, and `GET /rest/api/3/label` (paginated). People are searched by Jira: `GET /rest/api/3/user/assignable/multiProjectSearch` with the typed `query` and the configured projects (or the first 50 visible ones), one request per new query, each kept 10 min. Enum values (Due) and repeats cost nothing.
- `save_filter` and `delete_filter` check tokens against fields that do not depend on the site and issue 0 requests.
- `tools/list` never makes network calls.
- `poll_events` issues 1 search/jql request, with the JQL of Mine whatever filter the board shows.
- `GET /rest/api/3/issue/{key}/transitions?expand=transitions.fields` runs on demand without caching so required fields stay accurate.
- On HTTP `429`, the plugin honors `Retry-After` (defaulting to 30 s, clamped to 5 min), suppresses network calls until the cooldown expires, and serves the previous snapshot of the same JQL marked stale when available. The snapshots of Mine and of the board's latest filter are kept, so a rate-limited board never shows another filter's issues.

## Runtime contract

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name.
- `AACP_PLUGIN_STATE_DIR`: writable state directory storing `state.json` (cached `myself`, projects, statuses, the agile board's column order, names of people found by `filter_values`, poll snapshot, and self-move markers; no raw secrets) and `filters.json` (the board's active filter, saved filters, and recent searches in the shared version 2 layout of `plugins/sdk`, written atomically).
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `token` (Atlassian API token).
- `AACP_PLUGIN_CONTEXT_FILE`: path to JSON holding contour metadata and `settings`:
  - `baseUrl`: Jira Cloud base URL (`x-network`).
  - `email`: Atlassian account email for Basic auth.
  - `projects`: optional array of project keys (chosen via `list_projects`; empty includes all visible projects).
  - `board`: optional Jira Software board id whose columns order the board's status columns (chosen via `list_boards`, which lists the boards of the configured projects grouped by project, in the agile API's order; empty uses the first board of the first configured project).
  - `chipStatuses`: optional array of status IDs counted on the contour chip (chosen via `list_statuses`; empty counts all statuses outside the Done category).
- `AACP_JIRA_API_URL`: test-only override for the Jira API base URL.
- `AACP_JIRA_ISSUE_TTL`: test-only duration override for the search cache TTL (defaults to `60s`).

## Check and test

```sh
go test ./plugins/jira/...
```
