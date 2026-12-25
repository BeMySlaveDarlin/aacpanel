# GitHub Plugin

Stdio MCP plugin for aacpanel built on `plugins/sdk`: contour chip (`pr` and `ci` segments), pull requests and CI/CD runs lists, PR card with review threads and diff snippets, workflow run pipeline with `needs` dependencies, six mutating actions (`review_pr`, `comment_pr`, `reply_thread`, `rerun_ci`, `merge_pr`, `close_pr`), keyed event polling (`poll_events`), and the sandboxed `ui://github/insights` summary page.

## Filters

The `prs` and `runs` lists carry a token filter (`field = value`, `field != value`), saved filters, and recent searches, kept per instance in `$AACP_PLUGIN_STATE_DIR/filters.json` by `plugins/sdk`; `save_filter` and `delete_filter` change the saved ones, and `filter_values` suggests values.

- `prs` fields: Involves (author or requested reviewer), Author, Reviewer, Assignee, Label, Milestone, Repo, Branch (head), Target (base), Draft, CI. Built-ins: Mine (`Involves = @me`, the default), Authored (`Author = @me`), Review requested (`Reviewer = @me`). Without tokens the list is every open pull request of the configured repositories; with no repositories configured or discovered, the viewer's own pull requests and reviews across GitHub.
- Tokens go into the GraphQL `search` as qualifiers: `author:`, `review-requested:`, `assignee:`, `label:`, `milestone:`, `head:`, `base:`, `draft:`, `status:`, `-` for `!=`, `no:` for `@none`, `@me` as is, text as quoted words with `in:title`. Involves is two searches per person, authored and review-requested, merged without duplicates. Every token is also checked on the returned pull requests, which covers what search cannot say: several values of one field, `@any`, `!=` of a branch (`head:` matches a prefix). A search is at most 256 characters; a qualifier or the text that does not fit is checked on the first 50 results, and the list title says so.
- `runs` fields: Involves (started the run, or opened the pull request of its branch), Branch, Actor, Status, Event. Built-in: Mine (`Involves = @me`). One value each of Branch, Actor, Status, Event goes into the REST query (`branch`, `actor`, `status`, `event`); everything is checked on the runs. The view's `branch` argument, the link from a pull request card, comes before Branch tokens and sets Involves aside for that call, so the branch lists its runs whoever started them; the other tokens still apply, and the filter block still shows the stored filter.
- `filter_values`: people from `GET /repos/{owner}/{repo}/assignees`, labels, open milestones, and branches, each merged across the configured repositories; repositories from the instance; enum fields from their options. Lists are kept 10 minutes per instance, and `query` filters them in memory.

Request budget: the view filter never reaches the chip or `poll_events`, which keep their own requests. Snapshot scope is ordered (`branches < prs < chip`) under one cache key per repository set and search plan, so `chip -> prs -> runs` shares a single GraphQL request: cold `prs` omits default branch rollups and check contexts (keeping `statusCheckRollup.state`), cold `runs` queries only author pull request branches and overlaps the REST run lists whenever the REST query does not need `viewer` (such as `actor = @me`), while keeping combined upstream concurrency capped at 4. Another PR filter costs one GraphQL request, kept 30 seconds by filter, so switching back and forth costs nothing. Runs cost one REST list per repository; Involves of someone other than the viewer adds one GraphQL request for their authored pull requests. `filter_values` costs one request per repository for each kind of list, once per 10 minutes.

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
