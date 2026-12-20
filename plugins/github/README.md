# GitHub Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk`: contour chip (`pr` and `ci` segments), pull requests and CI/CD runs lists, PR card with review threads and diff snippets, workflow run pipeline with `needs` dependencies, six mutating actions (`review_pr`, `comment_pr`, `reply_thread`, `rerun_ci`, `merge_pr`, `close_pr`), keyed event polling (`poll_events`), and the sandboxed `ui://github/insights` summary page.

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/github/bin/server` binary and directory hash.

## Runtime contract

The host executor passes plugin identity, contour context, and secret files through these environment variables:

- `AACP_PLUGIN_ID`: plugin identifier.
- `AACP_PLUGIN_INSTANCE`: contour instance identifier.
- `AACP_PLUGIN_CONTOUR`: contour name (used if `contourName` in the context file is empty).
- `AACP_PLUGIN_STATE_DIR`: writable state directory for the instance.
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `token`.
- `AACP_PLUGIN_CONTEXT_FILE`: path to JSON holding `contourId`, `contourName`, `projects` (`[{id, name, path, remotes}]` where `remotes` maps remote name to URL), `sessions` (`[{name, cwd, branch, agent}]`), and `settings`. When `settings.repos` is empty, `owner/repo` entries are discovered from `github.com` project git remotes.
- `AACP_GITHUB_API_URL`: test-only override for the GitHub API base URL (defaults to `https://api.github.com`).

## Check and test

```sh
go test ./plugins/...
aacpanel-exec plugin check plugins/github
```
