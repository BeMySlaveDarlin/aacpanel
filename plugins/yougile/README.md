# YouGile Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for cloud YouGile REST API v2 (`https://ru.yougile.com/api-v2`): contour chip (single `task` counter turning `bad` on overdue items), task board view (`board`) with token filters, saved filters, recent searches, and drag-and-drop moves, task card view (`task`) with HTML-to-Markdown description, checklists, stickers, and chat thread, five mutating actions (`move_task`, `complete_task`, `comment_task`, and the shared `save_filter` and `delete_filter` from `plugins/sdk`), value suggestions for the board filter (`filter_values`), dynamic settings option tools (`list_boards`, `list_columns`), and event polling (`poll_events` for newly assigned and externally moved tasks).

## Board filters

The board filters by tokens `field op value` (see the plugins part of `ARCHITECTURE.md`); the plugin keeps and applies them, the panel draws them.

| Field | Operators | Several tokens | Values | Special |
|---|---|---|---|---|
| Assignee (`assignee`) | `=`, `!=` | OR | people, from `filter_values` | `@me`, `@none`, `@any` |
| Column (`column`) | `=`, `!=` | OR | board columns | |
| one per sticker of the board (`sticker:<id>`) | `=`, `!=` | OR | the sticker's states | `@none`, `@any` |
| Due (`due`) | `=` | one | `overdue`, `week` (next 7 days, overdue included) | `@none`, `@any` |
| Completed (`completed`) | `=` | one | `yes`, `no` | |

Text matches the title and the task keys (`SER-1088`). Without tokens the board shows every task of every column; the built-in Mine (`Assignee = @me`) is what an empty store opens with. Deleted and archived tasks never show. A board whose column tokens name only columns that left it shows all columns. `filters.json` of version 1, with fixed criteria per filter, turns into saved filters of tokens on first read: columns, assignees (`me` becomes `@me`), sticker states (placed under their sticker by the cached catalog), hidden completed tasks as `Completed = no`, the deadline as `Due`, and the built-in `all` as Mine.

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/yougile/bin/server` binary and directory hash.

## Rate-limit budget

YouGile enforces a shared limit of 50 requests per minute per company:

- Cold `view_board` issues at most 6 requests on the first call (`GET /users/me`, `GET /columns?boardId=...&limit=1000`, `GET /string-stickers?boardId=...&limit=1000`, `GET /sprint-stickers?boardId=...&limit=1000`, `GET /task-list?assignedTo=...&limit=1000`, `GET /users?limit=1000`). The built-in Mine filter never loops over columns.
- A filter reads one paginated `/task-list?assignedTo=<id>` per person of its `Assignee =` tokens (`@me` is the key's owner), or one paginated `/task-list?columnId=<id>` per visible column when it does not narrow the assignees (no such token, or `@none`/`@any` among them). Column tokens narrow the board itself; stickers, due date, completion, text, and `!=` tokens run in memory.
- Warm `view_board`, switching between filters with the same task source within the TTL, and a `view_chip` call right after `view_board` issue 0 requests.
- `filter_values` reads people, columns, and stickers from the same caches as the board: 0 requests when warm, at most 5 cold (`users/me`, columns, both sticker lists, users).
- `tools/list` never makes network calls; the dynamic schema of `move_task` reads only cached metadata, and `save_filter` checks tokens against the cached columns and stickers.
- `poll_events` issues 1 request (`GET /task-list?assignedTo=...&limit=1000`) when viewer metadata is cached.
- `users/me` (24 h) and board columns, stickers, and company users (10 min) are cached in memory and in `AACP_PLUGIN_STATE_DIR/state.json`; task sources use a 60 s TTL and are invalidated immediately after `move_task`, `complete_task`, or `comment_task`.
- On HTTP `429`, the plugin honors `Retry-After` (defaulting to 30 s, clamped to 5 min), suppresses network calls until the cooldown expires, and returns the previous snapshot marked stale instead of failing when one is available.

## Runtime contract

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name.
- `AACP_PLUGIN_STATE_DIR`: writable state directory storing `state.json` (viewer, company users, board columns, stickers, poll snapshot, self-move markers; no raw secrets) and `filters.json` (the board's active filter, saved filters, and recent searches in the shared version 2 layout of `plugins/sdk`, written atomically).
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
