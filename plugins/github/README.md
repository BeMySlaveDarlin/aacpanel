# GitHub Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk`: contour chip (`pr` and `ci` segments), pull requests and CI/CD runs lists, PR card with review threads and diff snippets, workflow run pipeline with `needs` dependencies, five mutating actions (`review_pr`, `comment_pr`, `reply_thread`, `rerun_ci`, `merge_pr`), keyed event polling (`poll_events`), and the sandboxed `ui://github/insights` summary page.

## Build

```sh
make plugins
```

The build uses `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags="-s -w"` so identical sources produce the same `plugins/github/bin/server` binary and directory hash.

## Runtime contract

The plugin reads contour context and secrets from files rather than command lines or raw secret environment variables:

- `AACP_PLUGIN_CONTEXT`: JSON file with `contour`, `instance`, optional `settings`, and `projects` (each with `name`, `path`, `remote`/`remotes`, and `branches`). When `settings.repos` is empty, `owner/repo` entries are discovered from `github.com` project git remotes.
- `AACP_PLUGIN_SETTINGS`: optional JSON file overriding `settings` from the context file.
- `AACP_PLUGIN_SECRETS_DIR`: directory containing secret file `token` (also checks `AACP_PLUGIN_SECRET_TOKEN_FILE`, then `CREDENTIALS_DIRECTORY/token`).
- `AACP_PLUGIN_STATE_DIR`: optional writable directory for plugin state.
- `AACP_GITHUB_API_URL`: test-only override for the GitHub API base URL (defaults to `https://api.github.com`).

## Check and test

```sh
go test ./plugins/...
aacpanel-exec plugin check plugins/github
```
