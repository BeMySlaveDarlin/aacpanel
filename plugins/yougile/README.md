# YouGile Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for cloud YouGile REST API v2 (`https://ru.yougile.com/api-v2`): contour chip (single `task` counter turning `bad` on overdue items), task board view (`board`) with saved filters and drag-and-drop moves, task card view (`task`) with HTML-to-Markdown description, checklists, stickers, and chat thread, five mutating actions (`move_task`, `complete_task`, `comment_task`, `save_filter`, `delete_filter`), dynamic settings option tools (`list_boards`, `list_columns`), and event polling (`poll_events` for newly assigned and externally moved tasks).

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/yougile/bin/server` binary and directory hash.

## Rate-limit budget

YouGile enforces a shared limit of 50 requests per minute per company:

- Cold `view_board` issues at most 6 requests on the first call (`GET /users/me`, `GET /columns?boardId=...&limit=1000`, `GET /task-list?assignedTo=...&limit=1000`, `GET /string-stickers?boardId=...&limit=1000`, `GET /sprint-stickers?boardId=...&limit=1000`, `GET /users?limit=1000`). The built-in `all` filter never loops over columns.
- Filtered sources use one paginated `/task-list?assignedTo=<id>` per assignee (deduplicated) or one paginated `/task-list?columnId=<id>` per visible column when assignees is empty. Columns, stickers, completion, deadline, and text criteria run in memory.
- Warm `view_board`, switching between filters with the same task source within the TTL, and a `view_chip` call right after `view_board` issue 0 requests.
- `tools/list` never makes network calls; dynamic schemas for `move_task` and `save_filter` read only cached metadata.
- `poll_events` issues 1 request (`GET /task-list?assignedTo=...&limit=1000`) when viewer metadata is cached.
- `users/me` (24 h) and board columns, stickers, and company users (10 min) are cached in memory and in `AACP_PLUGIN_STATE_DIR/state.json`; task sources use a 60 s TTL and are invalidated immediately after `move_task`, `complete_task`, or `comment_task`.
- On HTTP `429`, the plugin honors `Retry-After` (defaulting to 30 s, clamped to 5 min), suppresses network calls until the cooldown expires, and returns the previous snapshot marked stale instead of failing when one is available.

## Runtime contract

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name.
- `AACP_PLUGIN_STATE_DIR`: writable state directory storing `state.json` (viewer, company users, board columns, stickers, poll snapshot, self-move markers; no raw secrets) and `filters.json` (versioned saved board filters and active filter ID, written atomically).
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `api_key` (YouGile REST API v2 Bearer token).
- `AACP_PLUGIN_CONTEXT_FILE`: path to JSON holding contour metadata and `settings`:
  - `board`: YouGile board ID (chosen via `list_boards`).
  - `chipColumns`: optional array of column IDs counted on the contour chip (chosen via `list_columns`; empty counts all board columns except tasks marked completed).
  - `team`: optional workspace slug from `https://yougile.com/team/<team>/` for `Open in YouGile` links (omitted when empty, because REST API v2 does not expose the team slug).
- `AACP_YOUGILE_API_URL`: test-only override for the YouGile API base URL.
- `AACP_YOUGILE_TASK_TTL`: test-only duration override for the task-list cache TTL (defaults to `60s`).

## Check and test

```sh
go test ./plugins/yougile/...
```
