# GitLab Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk` for self-hosted GitLab instances: contour chip (`mr` and `ci` segments), merge request and CI/CD pipeline lists, MR card with Overview, Threads (discussions with code snippets), and Diff tabs, pipeline view with stages and `needs` dependencies, seven mutating actions (`approve_mr`, `unapprove_mr`, `comment_mr`, `reply_thread`, `retry_pipeline`, `merge_mr`, `close_mr`), and keyed event polling (`poll_events`).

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
