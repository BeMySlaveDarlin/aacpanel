// Schema-conforming mock manifests, tool input schemas, chips, views, and host
// API envelopes used by fixtures and schema validation tests.

const MOCK_AT = "2026-12-19T11:00:00Z";

const GITHUB_MANIFEST = {
    apiVersion: 1,
    id: "github",
    name: "GitHub",
    version: "1.0.0",
    description: "Pull requests, review threads, and workflow runs.",
    icon: "icons/github.svg",
    server: { command: ["./bin/github-plugin"] },
    secrets: [
        { id: "token", title: "GitHub token", hint: "Fine-grained PAT with pull requests and Actions read/write permissions", required: true },
    ],
    settings: {
        type: "object",
        properties: {
            repos: {
                type: "array",
                items: { type: "string" },
                title: "Repositories",
                description: "Leave empty to use git remotes from contour projects.",
                "x-options": { tool: "list_repos" },
            },
            defaultRepo: {
                type: "string",
                title: "Default repository",
                description: "Repository preselected for quick actions.",
                "x-options": { tool: "list_repos" },
            },
            labelFilter: {
                type: "string",
                title: "Label filter",
                description: "Filter PRs by label name.",
            },
        },
    },
    chip: { tool: "get_chip", refresh: { onOpen: true, everyMin: 5 } },
    views: [
        { id: "prs", title: "PR", kind: "list", tool: "list_prs", tab: true, open: "pr_detail" },
        { id: "pr_detail", title: "PR detail", kind: "card", tool: "get_pr", tab: false },
        { id: "runs", title: "CI/CD", kind: "list", tool: "list_runs", tab: true, open: "run_detail" },
        { id: "run_detail", title: "Run detail", kind: "pipeline", tool: "get_run", tab: false },
    ],
    actions: [
        { tool: "review_pr", title: "Review PR", changes: true },
        { tool: "comment_pr", title: "Comment on PR", changes: true },
        { tool: "reply_thread", title: "Reply in thread", changes: true },
        { tool: "resolve_thread", title: "Resolve thread", changes: true },
        { tool: "merge_pr", title: "Merge PR", changes: true, danger: true },
        { tool: "assign_reviewer", title: "Request review", changes: true },
        { tool: "rerun_ci", title: "Rerun CI", changes: true },
    ],
};

const GITHUB_TOOLS = {
    review_pr: {
        type: "object",
        required: ["repo", "number", "event"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            event: { type: "string", title: "Verdict", enum: ["APPROVE", "REQUEST_CHANGES", "COMMENT"] },
            body: { type: "string", title: "Review summary", format: "multiline" },
        },
    },
    comment_pr: {
        type: "object",
        required: ["repo", "number", "body"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            body: { type: "string", title: "Comment", format: "multiline" },
        },
    },
    reply_thread: {
        type: "object",
        required: ["repo", "number", "threadId", "body"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            threadId: { type: "string", title: "Thread ID" },
            body: { type: "string", title: "Reply", format: "multiline" },
        },
    },
    resolve_thread: {
        type: "object",
        required: ["repo", "number", "threadId"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            threadId: { type: "string", title: "Thread ID" },
        },
    },
    merge_pr: {
        type: "object",
        required: ["repo", "number", "method"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            method: { type: "string", title: "Merge method", enum: ["squash", "merge", "rebase"] },
            commitTitle: { type: "string", title: "Commit title" },
        },
    },
    assign_reviewer: {
        type: "object",
        required: ["repo", "number", "reviewer"],
        properties: {
            repo: { type: "string", title: "Repository" },
            number: { type: "integer", title: "PR number" },
            reviewer: { type: "string", title: "Reviewer login" },
            note: { type: "string", title: "Note" },
        },
    },
    rerun_ci: {
        type: "object",
        required: ["repo", "runId"],
        properties: {
            repo: { type: "string", title: "Repository" },
            runId: { type: "integer", title: "Run ID" },
            jobId: { type: "string", title: "Job ID" },
            failedOnly: { type: "boolean", title: "Failed jobs only" },
        },
    },
};

const GITHUB_CHIP = {
    tone: "bad",
    segments: [
        { icon: "pr", value: "5", tone: "idle", view: "prs" },
        { icon: "ci", value: "2", tone: "bad", view: "runs" },
    ],
};

const GITHUB_PRS = {
    title: "Pull requests",
    updatedAt: "18s ago",
    emptyText: "No open pull requests.",
    items: [
        {
            id: "acme/shop#418",
            title: "OAuth PKCE token refresh and rotation family",
            subtitle: "acme/shop #418 · Changes requested · 3 open",
            group: "My PRs",
            badges: [
                { label: "Failed · 3/5", tone: "bad", icon: "ci" },
                { label: "Changes requested", tone: "warn" },
            ],
            url: "https://github.com/acme/shop/pull/418",
            openArgs: { repo: "acme/shop", number: 418 },
            relations: { repo: "acme/shop", branch: "feat/oauth-refresh", externalKey: "#418" },
            actions: [
                { tool: "rerun_ci", title: "Rerun CI", group: "ci", args: { repo: "acme/shop", runId: 9821 }, primary: true, tone: "warn" },
            ],
            updatedAt: "12m",
        },
        {
            id: "acme/api#421",
            title: "Fix queue race on rapid retry backoff",
            subtitle: "acme/api #421 · Approved (2)",
            group: "My PRs",
            badges: [
                { label: "Running · 3/5", tone: "warn", icon: "ci" },
                { label: "Approved", tone: "ok" },
            ],
            url: "https://github.com/acme/api/pull/421",
            openArgs: { repo: "acme/api", number: 421 },
            relations: { repo: "acme/api", branch: "fix/queue-race", externalKey: "#421" },
            updatedAt: "4m",
        },
        {
            id: "acme/worker#87",
            title: "Plugin manifest schema validator",
            subtitle: "acme/worker #87 · Awaiting review",
            group: "My PRs",
            badges: [
                { label: "Passed · 4/4", tone: "ok", icon: "ci" },
                { label: "Awaiting review", tone: "idle" },
            ],
            url: "https://github.com/acme/worker/pull/87",
            openArgs: { repo: "acme/worker", number: 87 },
            relations: { repo: "acme/worker", branch: "feat/plugin-manifest", externalKey: "#87" },
            updatedAt: "2h",
        },
        {
            id: "acme/shop#423",
            title: "Rate limit webhook retries per tenant",
            subtitle: "acme/shop #423 · Review requested · 1 open",
            group: "Review requested on me",
            badges: [
                { label: "Passed · 5/5", tone: "ok", icon: "ci" },
                { label: "Review requested", tone: "warn" },
            ],
            url: "https://github.com/acme/shop/pull/423",
            openArgs: { repo: "acme/shop", number: 423 },
            relations: { repo: "acme/shop", branch: "feat/webhook-limit", externalKey: "#423" },
            actions: [
                { tool: "assign_reviewer", title: "Assign", group: "lifecycle", args: { repo: "acme/shop", number: 423 }, tone: "idle" },
            ],
            updatedAt: "38m",
        },
        {
            id: "acme/api#425",
            title: "SSR hydration mismatch on promo banner",
            subtitle: "acme/api #425 · Review requested · 3 open",
            group: "Review requested on me",
            badges: [
                { label: "Failed · 2/4", tone: "bad", icon: "ci" },
                { label: "Review requested", tone: "warn" },
            ],
            url: "https://github.com/acme/api/pull/425",
            openArgs: { repo: "acme/api", number: 425 },
            relations: { repo: "acme/api", branch: "fix/ssr-banner", externalKey: "#425" },
            updatedAt: "1h",
        },
    ],
};

const PR_418_MARKDOWN = [
    "Validates the PKCE `code_verifier` against the monotonic clock window and revokes the full refresh family whenever an already-rotated token is presented twice.",
    "",
    "- Keeps the grace window monotonic so wall-clock jumps in CI cannot turn 401 into 200.",
    "- Preserves active browser tabs on the first rotation of a token family.",
    "- Adds regression tests covering 100ms inside the grace window and 900ms past expiry.",
    "",
    "```diff",
    "--- a/internal/auth/pkce.go",
    "+++ b/internal/auth/pkce.go",
    "@@ -116,7 +116,8 @@ func (s *Service) ExchangeRefresh(ctx context.Context, tok Token) error {",
    " delta := clock.Since(tok.RotatedAt)",
    "-if clockSkew < time.Second { return nil }",
    "+if reused && delta > graceWindow { return ErrTokenReused }",
    "+tok.LastNonce = req.CodeVerifier[:12]",
    " if err := s.store.SaveFamily(ctx, tok); err != nil {",
    "+    return fmt.Errorf(\"save family: %w\", err)",
    " }",
    "```",
    "",
    "```diff",
    "--- a/internal/auth/pkce_test.go",
    "+++ b/internal/auth/pkce_test.go",
    "@@ -114,5 +114,7 @@ func TestRefreshFamilyClockSkew(t *testing.T) {",
    " clock.Advance(900 * time.Millisecond)",
    "+if rec.Code != http.StatusUnauthorized {",
    "+    t.Fatalf(\"expected 401, got %d\", rec.Code)",
    "+}",
    "```",
    "",
    "```diff",
    "--- a/internal/auth/refresh.go",
    "+++ b/internal/auth/refresh.go",
    "@@ -40,4 +40,4 @@ func verifyDigest(want, got []byte) bool {",
    "-return bytes.Equal(want, got)",
    "+return subtle.ConstantTimeCompare(want, got) == 1",
    "```",
].join("\n");

const GITHUB_PR_418 = {
    id: "418",
    title: "OAuth PKCE token refresh and rotation family",
    subtitle: "acme/shop #418 · feat/oauth-refresh → main · +248 −74 · 9 files · 12m ago",
    tone: "bad",
    badges: [
        { label: "@alex · Changes requested", tone: "warn" },
        { label: "@maria · Approved", tone: "ok" },
    ],
    fields: [
        { label: "Repository", value: "acme/shop", url: "https://github.com/acme/shop/pull/418" },
        { label: "Branch", value: "feat/oauth-refresh → main" },
        { label: "Diff", value: "+248 −74 · 9 files" },
        { label: "Checks", value: "Failed · 3/5 jobs", tone: "bad" },
        { label: "Updated", value: "12m ago" },
    ],
    markdown: PR_418_MARKDOWN,
    links: [
        {
            title: "CI/CD Run #9821 · Failed · 3/5 jobs",
            view: "run_detail",
            args: { repo: "acme/shop", runId: 9821 },
            tone: "bad",
        },
        {
            title: "Branch CI/CD runs (feat/oauth-refresh)",
            view: "runs",
            args: { branch: "feat/oauth-refresh" },
            tone: "warn",
        },
        {
            title: "Open on GitHub",
            url: "https://github.com/acme/shop/pull/418",
        },
    ],
    relations: {
        repo: "acme/shop",
        branch: "feat/oauth-refresh",
        externalKey: "#418",
    },
    actions: [
        { tool: "review_pr", title: "Approve", group: "review", args: { repo: "acme/shop", number: 418, event: "APPROVE" }, primary: true, tone: "ok" },
        { tool: "review_pr", title: "Request changes", group: "review", args: { repo: "acme/shop", number: 418, event: "REQUEST_CHANGES" }, tone: "warn" },
        { tool: "merge_pr", title: "Merge", group: "lifecycle", args: { repo: "acme/shop", number: 418 }, primary: true },
        { tool: "comment_pr", title: "Comment PR", group: "conversation", args: { repo: "acme/shop", number: 418 } },
    ],
    threads: [
        {
            id: "t1",
            author: "alex",
            at: "18m ago",
            body: "Use monotonic delta consistently in tests too; wall-clock jumps in CI make TestRefreshFamilyClockSkew return 200 instead of 401.",
            file: "internal/auth/pkce.go",
            line: 118,
            snippet: [
                { line: 116, kind: "ctx", text: "delta := clock.Since(tok.RotatedAt)" },
                { line: 117, kind: "del", text: "if clockSkew < time.Second { return nil }" },
                { line: 118, kind: "add", text: "if reused && delta > graceWindow { return ErrTokenReused }" },
                { line: 119, kind: "ctx", text: "return s.store.MarkRotated(ctx, tok.FamilyID)" },
            ],
            resolved: false,
            replies: [
                {
                    id: "t1-r1",
                    author: "sam",
                    at: "6m ago",
                    body: "Pinned test clock to monotonic delta in pkce_test.go; waiting to re-run test-auth.",
                },
            ],
            replyAction: { tool: "reply_thread", title: "Reply", args: { repo: "acme/shop", number: 418, threadId: "t1" } },
            resolveAction: { tool: "resolve_thread", title: "Resolve", args: { repo: "acme/shop", number: 418, threadId: "t1" } },
        },
        {
            id: "t2",
            author: "alex",
            at: "14m ago",
            body: "Keep a table test for 100ms inside graceWindow vs 900ms past expiry so regressions fail loudly.",
            file: "internal/auth/pkce_test.go",
            line: 118,
            snippet: [
                { line: 117, kind: "ctx", text: "clock.Advance(900 * time.Millisecond)" },
                { line: 118, kind: "add", text: "if rec.Code != http.StatusUnauthorized {" },
                { line: 119, kind: "ctx", text: "    t.Fatalf(\"expected 401, got %d\", rec.Code)" },
            ],
            resolved: false,
            replies: [],
            replyAction: { tool: "reply_thread", title: "Reply", args: { repo: "acme/shop", number: 418, threadId: "t2" } },
            resolveAction: { tool: "resolve_thread", title: "Resolve", args: { repo: "acme/shop", number: 418, threadId: "t2" } },
        },
        {
            id: "t3",
            author: "maria",
            at: "41m ago",
            body: "Should active mobile tabs keep their session when a first rotation happens?",
            resolved: false,
            replies: [
                {
                    id: "t3-r1",
                    author: "sam",
                    at: "29m ago",
                    body: "Yes — family revocation triggers only when an already-rotated token is reused twice.",
                },
            ],
            replyAction: { tool: "reply_thread", title: "Reply", args: { repo: "acme/shop", number: 418, threadId: "t3" } },
            resolveAction: { tool: "resolve_thread", title: "Resolve", args: { repo: "acme/shop", number: 418, threadId: "t3" } },
        },
        {
            id: "t4",
            author: "alex",
            at: "2h ago",
            body: "Use subtle.ConstantTimeCompare for PKCE verifier digest check.",
            file: "internal/auth/refresh.go",
            line: 42,
            snippet: [
                { line: 41, kind: "del", text: "return bytes.Equal(want, got)" },
                { line: 42, kind: "add", text: "return subtle.ConstantTimeCompare(want, got) == 1" },
            ],
            resolved: true,
            replies: [
                {
                    id: "t4-r1",
                    author: "sam",
                    at: "1h ago",
                    body: "Switched verifyDigest to subtle.ConstantTimeCompare.",
                },
            ],
        },
    ],
};

const GITHUB_RUNS = {
    title: "Workflow runs",
    updatedAt: "18s ago",
    emptyText: "No workflow runs found.",
    items: [
        {
            id: "9821",
            title: "CI · Go + Postgres",
            subtitle: "acme/shop #9821 · feat/oauth-refresh · 4m 11s · test-auth failed",
            group: "My runs",
            badges: [
                { label: "Failed", tone: "bad", icon: "ci" },
                { label: "PR #418", tone: "bad" },
            ],
            url: "https://github.com/acme/shop/actions/runs/9821",
            openArgs: { repo: "acme/shop", runId: 9821 },
            relations: { repo: "acme/shop", branch: "feat/oauth-refresh", externalKey: "#9821" },
            actions: [
                { tool: "rerun_ci", title: "Rerun", group: "ci", args: { repo: "acme/shop", runId: 9821 }, primary: true, tone: "warn" },
            ],
            updatedAt: "12m",
        },
        {
            id: "9822",
            title: "E2E · Bundle + Flow",
            subtitle: "acme/api #9822 · fix/queue-race · 2m 08s · 3/5 done",
            group: "My runs",
            badges: [
                { label: "Running", tone: "warn", icon: "ci" },
                { label: "PR #421", tone: "warn" },
            ],
            url: "https://github.com/acme/api/actions/runs/9822",
            openArgs: { repo: "acme/api", runId: 9822 },
            relations: { repo: "acme/api", branch: "fix/queue-race", externalKey: "#9822" },
            updatedAt: "3m",
        },
        {
            id: "9819",
            title: "CI · Go + Postgres",
            subtitle: "acme/shop #9819 · main · 5m 02s · 6/6 jobs",
            group: "Recent runs",
            badges: [
                { label: "Passed", tone: "ok", icon: "ci" },
            ],
            url: "https://github.com/acme/shop/actions/runs/9819",
            openArgs: { repo: "acme/shop", runId: 9819 },
            relations: { repo: "acme/shop", branch: "main", externalKey: "#9819" },
            updatedAt: "1h",
        },
        {
            id: "9818",
            title: "Schema & Lint Check",
            subtitle: "acme/worker #9818 · feat/plugin-manifest · 1m 46s · 4/4 jobs",
            group: "My runs",
            badges: [
                { label: "Passed", tone: "ok", icon: "ci" },
                { label: "PR #87", tone: "ok" },
            ],
            url: "https://github.com/acme/worker/actions/runs/9818",
            openArgs: { repo: "acme/worker", runId: 9818 },
            relations: { repo: "acme/worker", branch: "feat/plugin-manifest", externalKey: "#9818" },
            updatedAt: "2h",
        },
    ],
};

const GITHUB_RUN_9821 = {
    id: "9821",
    title: "Run #9821 · CI · Go + Postgres",
    subtitle: "acme/shop · feat/oauth-refresh@8f3c21a · 12m ago",
    status: "bad",
    startedAt: "12m ago",
    duration: "4m 11s",
    url: "https://github.com/acme/shop/actions/runs/9821",
    links: [
        { title: "PR #418", view: "pr_detail", args: { repo: "acme/shop", number: 418 } },
    ],
    relations: { repo: "acme/shop", branch: "feat/oauth-refresh", externalKey: "#9821" },
    actions: [
        { tool: "rerun_ci", title: "Rerun failed", group: "ci", args: { repo: "acme/shop", runId: 9821, failedOnly: true }, primary: true, tone: "warn" },
    ],
    jobs: [
        {
            id: "checkout",
            name: "checkout",
            status: "ok",
            duration: "8s",
            needs: [],
            logUrl: "https://github.com/acme/shop/actions/runs/9821/job/checkout",
            steps: [
                { name: "Clone acme/shop@8f3c21a", status: "ok", duration: "4s" },
                { name: "Restore Go module cache", status: "ok", duration: "4s" },
            ],
        },
        {
            id: "lint",
            name: "lint",
            status: "ok",
            duration: "31s",
            needs: ["checkout"],
            logUrl: "https://github.com/acme/shop/actions/runs/9821/job/lint",
            steps: [
                { name: "go vet ./...", status: "ok", duration: "11s" },
                { name: "golangci-lint run", status: "ok", duration: "20s" },
            ],
        },
        {
            id: "unit",
            name: "unit",
            status: "ok",
            duration: "1m 04s",
            needs: ["checkout"],
            logUrl: "https://github.com/acme/shop/actions/runs/9821/job/unit",
            steps: [
                { name: "go test ./pkg/... -race", status: "ok", duration: "1m 04s" },
            ],
        },
        {
            id: "test-auth",
            name: "test-auth",
            status: "bad",
            duration: "2m 14s",
            needs: ["checkout"],
            logUrl: "https://github.com/acme/shop/actions/runs/9821/job/test-auth",
            errorLog: "--- FAIL: TestRefreshFamilyClockSkew (0.41s)\n    pkce_test.go:118: expected 401 on reused refresh_token, got 200",
            actions: [
                { tool: "rerun_ci", title: "Rerun test-auth", group: "ci", args: { repo: "acme/shop", runId: 9821, jobId: "test-auth" }, primary: true, tone: "warn" },
            ],
            steps: [
                { name: "Setup Go 1.24 + build tags", status: "ok", duration: "9s" },
                { name: "Start ephemeral Postgres 18", status: "ok", duration: "14s" },
                { name: "go test ./internal/auth/... -count=1", status: "bad", duration: "1m 51s", logUrl: "https://github.com/acme/shop/actions/runs/9821/job/test-auth#step3" },
            ],
        },
        {
            id: "build-image",
            name: "build-image",
            status: "ok",
            duration: "48s",
            needs: ["lint", "unit"],
            logUrl: "https://github.com/acme/shop/actions/runs/9821/job/build-image",
            steps: [
                { name: "Build linux/amd64 container image", status: "ok", duration: "48s" },
            ],
        },
        {
            id: "deploy-stg",
            name: "deploy-stg",
            status: "skipped",
            duration: "blocked",
            needs: ["test-auth", "build-image"],
            note: "Skipped because needs [test-auth] failed",
            steps: [],
        },
    ],
};

const GITLAB_MANIFEST = {
    apiVersion: 1,
    id: "gitlab",
    name: "GitLab",
    version: "1.0.0",
    description: "Merge requests and staged CI pipelines.",
    icon: "icons/gitlab.svg",
    server: { command: ["./bin/gitlab-plugin"] },
    secrets: [
        { id: "token", title: "GitLab token", hint: "Personal access token with read_api and api scopes", required: true },
    ],
    settings: {
        type: "object",
        properties: {
            projects: {
                type: "array",
                items: { type: "string" },
                title: "Projects",
                description: "Leave empty to use git remotes from contour projects.",
                "x-options": { tool: "list_projects" },
            },
            baseUrl: {
                type: "string",
                title: "GitLab URL",
                "x-network": true,
                "x-options": { tool: "list_hosts", secrets: false },
            },
        },
    },
    chip: { tool: "get_chip", refresh: { onOpen: true, everyMin: 5 } },
    views: [
        { id: "mrs", title: "MR", kind: "list", tool: "list_mrs", tab: true, open: "mr_detail" },
        { id: "mr_detail", title: "MR detail", kind: "card", tool: "get_mr", tab: false },
        { id: "pipelines", title: "Pipelines", kind: "list", tool: "list_pipelines", tab: true, open: "pipeline_detail" },
        { id: "pipeline_detail", title: "Pipeline detail", kind: "pipeline", tool: "get_pipeline", tab: false },
    ],
    actions: [
        { tool: "approve_mr", title: "Approve MR", changes: true },
        { tool: "comment_mr", title: "Comment on MR", changes: true },
        { tool: "retry_job", title: "Retry job", changes: true },
    ],
};

const GITLAB_TOOLS = {
    approve_mr: {
        type: "object",
        required: ["project", "iid"],
        properties: {
            project: { type: "string", title: "Project" },
            iid: { type: "integer", title: "MR number" },
        },
    },
    comment_mr: {
        type: "object",
        required: ["project", "iid", "body"],
        properties: {
            project: { type: "string", title: "Project" },
            iid: { type: "integer", title: "MR number" },
            body: { type: "string", title: "Comment", format: "multiline" },
        },
    },
    retry_job: {
        type: "object",
        required: ["project", "pipelineId"],
        properties: {
            project: { type: "string", title: "Project" },
            pipelineId: { type: "integer", title: "Pipeline ID" },
            jobId: { type: "string", title: "Job ID" },
        },
    },
};

const GITLAB_CHIP = {
    tone: "bad",
    segments: [
        { icon: "pr", value: "3", tone: "idle", view: "mrs" },
        { icon: "ci", value: "1", tone: "bad", view: "pipelines" },
    ],
};

const GITLAB_MRS = {
    title: "Merge requests",
    updatedAt: "32s ago",
    emptyText: "No open merge requests.",
    items: [
        {
            id: "north/lms-core!142",
            title: "Rotate OAuth refresh token families",
            subtitle: "north/lms-core !142 · feat/lms-oauth",
            group: "My MRs",
            badges: [
                { label: "Failed", tone: "bad", icon: "ci" },
                { label: "Review", tone: "warn" },
            ],
            url: "https://gitlab.example.com/north/lms-core/-/merge_requests/142",
            openArgs: { project: "north/lms-core", iid: 142 },
            relations: { repo: "north/lms-core", branch: "feat/lms-oauth", externalKey: "!142" },
            updatedAt: "7m",
        },
    ],
};

const GITLAB_MR_142 = {
    id: "142",
    title: "Rotate OAuth refresh token families",
    subtitle: "north/lms-core !142 · feat/lms-oauth → main",
    tone: "bad",
    badges: [{ label: "@maria · Approved", tone: "ok" }],
    fields: [
        { label: "Project", value: "north/lms-core", url: "https://gitlab.example.com/north/lms-core/-/merge_requests/142" },
        { label: "Pipeline", value: "Failed · #48219", tone: "bad" },
    ],
    markdown: "Aligns refresh family rotation with the monotonic grace window check.",
    links: [
        { title: "Pipeline #48219 · Failed", view: "pipeline_detail", args: { project: "north/lms-core", pipelineId: 48219 }, tone: "bad" },
        { title: "Open on GitLab", url: "https://gitlab.example.com/north/lms-core/-/merge_requests/142" },
    ],
    relations: { repo: "north/lms-core", branch: "feat/lms-oauth", externalKey: "!142" },
    actions: [
        { tool: "approve_mr", title: "Approve", group: "review", args: { project: "north/lms-core", iid: 142 }, primary: true, tone: "ok" },
        { tool: "comment_mr", title: "Comment MR", group: "conversation", args: { project: "north/lms-core", iid: 142 } },
    ],
    threads: [],
};

const GITLAB_PIPELINES = {
    title: "Pipelines",
    updatedAt: "32s ago",
    emptyText: "No pipelines found.",
    items: [
        {
            id: "48219",
            title: "Pipeline #48219",
            subtitle: "north/lms-core · feat/lms-oauth · 3m 42s",
            badges: [
                { label: "Failed", tone: "bad", icon: "ci" },
                { label: "MR !142", tone: "bad" },
            ],
            url: "https://gitlab.example.com/north/lms-core/-/pipelines/48219",
            openArgs: { project: "north/lms-core", pipelineId: 48219 },
            relations: { repo: "north/lms-core", branch: "feat/lms-oauth", externalKey: "#48219" },
            actions: [
                { tool: "retry_job", title: "Retry failed", group: "ci", args: { project: "north/lms-core", pipelineId: 48219 }, primary: true, tone: "warn" },
            ],
            updatedAt: "7m",
        },
    ],
};

const GITLAB_PIPELINE_48219 = {
    id: "48219",
    title: "Pipeline #48219",
    subtitle: "north/lms-core · feat/lms-oauth@d91c4e · 7m ago",
    status: "bad",
    startedAt: "7m ago",
    duration: "3m 42s",
    url: "https://gitlab.example.com/north/lms-core/-/pipelines/48219",
    stages: ["build", "test", "deploy"],
    links: [
        { title: "MR !142", view: "mr_detail", args: { project: "north/lms-core", iid: 142 } },
    ],
    relations: { repo: "north/lms-core", branch: "feat/lms-oauth", externalKey: "#48219" },
    actions: [
        { tool: "retry_job", title: "Retry failed", group: "ci", args: { project: "north/lms-core", pipelineId: 48219 }, primary: true, tone: "warn" },
    ],
    jobs: [
        {
            id: "build:api",
            name: "build:api",
            stage: "build",
            status: "ok",
            duration: "34s",
            needs: [],
            logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/101",
            steps: [{ name: "go build ./cmd/lms-api", status: "ok", duration: "34s" }],
        },
        {
            id: "build:web",
            name: "build:web",
            stage: "build",
            status: "ok",
            duration: "48s",
            needs: [],
            logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/102",
            steps: [{ name: "pnpm build --filter lms-web", status: "ok", duration: "48s" }],
        },
        {
            id: "test:auth",
            name: "test:auth",
            stage: "test",
            status: "bad",
            duration: "1m 54s",
            needs: ["build:api"],
            logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/201",
            errorLog: "--- FAIL: TestTokenRotation (0.38s)\n    oauth_test.go:94: expected 401 on revoked family, got 200",
            actions: [
                { tool: "retry_job", title: "Retry test:auth", group: "ci", args: { project: "north/lms-core", pipelineId: 48219, jobId: "test:auth" }, primary: true, tone: "warn" },
            ],
            steps: [
                { name: "Pull Go module cache", status: "ok", duration: "11s" },
                { name: "Run migrations on postgres", status: "ok", duration: "16s" },
                { name: "go test ./internal/auth/... -count=1", status: "bad", duration: "1m 27s", logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/201#step3" },
            ],
        },
        {
            id: "test:web",
            name: "test:web",
            stage: "test",
            status: "ok",
            duration: "46s",
            needs: ["build:web"],
            logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/202",
            steps: [{ name: "vitest run auth-flow", status: "ok", duration: "46s" }],
        },
        {
            id: "deploy:stg",
            name: "deploy:stg",
            stage: "deploy",
            status: "skipped",
            duration: "blocked",
            needs: ["build:api", "test:auth"],
            note: "Blocked because needs [test:auth] failed",
            steps: [],
        },
        {
            id: "preview:web",
            name: "preview:web",
            stage: "deploy",
            status: "ok",
            duration: "29s",
            needs: ["build:web", "test:web"],
            note: "Completed via needs without waiting for stage test",
            logUrl: "https://gitlab.example.com/north/lms-core/-/jobs/302",
            steps: [{ name: "Publish preview bundle", status: "ok", duration: "29s" }],
        },
    ],
};

function clone(value) {
    return JSON.parse(JSON.stringify(value));
}

function prCardForArgs(args) {
    const num = Number(args && args.number);
    if (!num || num === 418) return clone(GITHUB_PR_418);
    const row = GITHUB_PRS.items.find((it) => it.openArgs && Number(it.openArgs.number) === num);
    if (!row) return clone(GITHUB_PR_418);
    const repo = row.openArgs.repo || "acme/shop";
    return {
        id: String(num),
        title: row.title,
        subtitle: `${repo} #${num} · ${row.relations.branch} → main · ${row.updatedAt} ago`,
        tone: row.badges && row.badges[0] ? row.badges[0].tone : "idle",
        badges: clone(row.badges || []),
        fields: [
            { label: "Repository", value: repo, url: row.url },
            { label: "Branch", value: `${row.relations.branch} → main` },
            { label: "Updated", value: `${row.updatedAt} ago` },
        ],
        markdown: `Review summary for **${repo} #${num}**.\n\n${row.title}.`,
        links: [
            { title: `Branch CI/CD runs (${row.relations.branch})`, view: "runs", args: { branch: row.relations.branch } },
            { title: "Open on GitHub", url: row.url },
        ],
        relations: clone(row.relations),
        actions: [
            { tool: "review_pr", title: "Approve", group: "review", args: { repo, number: num, event: "APPROVE" }, primary: true, tone: "ok" },
            { tool: "review_pr", title: "Request changes", group: "review", args: { repo, number: num, event: "REQUEST_CHANGES" }, tone: "warn" },
            { tool: "merge_pr", title: "Merge", group: "lifecycle", args: { repo, number: num }, primary: true },
            { tool: "comment_pr", title: "Comment PR", group: "conversation", args: { repo, number: num } },
        ],
        threads: [],
    };
}

function runForArgs(args) {
    const runId = Number(args && args.runId);
    if (!runId || runId === 9821) return clone(GITHUB_RUN_9821);
    const row = GITHUB_RUNS.items.find((it) => it.openArgs && Number(it.openArgs.runId) === runId);
    if (!row) return clone(GITHUB_RUN_9821);
    const repo = row.openArgs.repo || "acme/shop";
    const status = row.badges && row.badges[0] ? row.badges[0].tone : "ok";
    const runStatus = status === "warn" ? "running" : status;
    return {
        id: String(runId),
        title: `Run #${runId} · ${row.title}`,
        subtitle: `${repo} · ${row.relations.branch} · ${row.updatedAt} ago`,
        status: runStatus,
        startedAt: `${row.updatedAt} ago`,
        url: row.url,
        relations: clone(row.relations),
        jobs: [
            { id: "build", name: "build", status: "ok", duration: "42s", needs: [], steps: [{ name: "Compile", status: "ok", duration: "42s" }] },
            { id: "test", name: "test", status: runStatus, duration: "1m 04s", needs: ["build"], steps: [{ name: "Run test suite", status: runStatus, duration: "1m 04s" }] },
        ],
    };
}

function filterByBranch(listPayload, args) {
    const branch = args && typeof args.branch === "string" ? args.branch.trim() : "";
    const out = clone(listPayload);
    if (!branch) return out;
    out.items = out.items.filter((it) => it.relations && it.relations.branch === branch);
    return out;
}

function okStatus() {
    return { state: "ok", code: "", message: "", missingSecrets: [], checkedAt: MOCK_AT };
}

const JIRA_MANIFEST = {
    apiVersion: 1,
    id: "jira",
    name: "Jira",
    version: "1.0.0",
    description: "Sprint board and issue cards.",
    icon: "icons/jira.svg",
    server: { command: ["./bin/jira-plugin"] },
    network: ["jira.acme.example"],
    secrets: [
        { id: "api_token", title: "API token", hint: "Personal access token with read and write issues scope", required: true },
    ],
    settings: {
        type: "object",
        properties: {
            projectKey: { type: "string", title: "Project key", description: "Jira project key such as ACME" },
            boardId: { type: "integer", title: "Board ID" },
            includeSubtasks: { type: "boolean", title: "Include subtasks" },
            statuses: { type: "array", items: { type: "string" }, title: "Chip statuses" },
        },
    },
    chip: { tool: "get_chip", refresh: { onOpen: true, everyMin: 5 } },
    views: [
        { id: "board", title: "Board", kind: "board", tool: "get_board", tab: true, open: "task_detail" },
        { id: "mine", title: "Mine", kind: "list", tool: "list_my_tasks", tab: true, open: "task_detail" },
        { id: "task_detail", title: "Issue detail", kind: "card", tool: "get_task", tab: false },
    ],
    actions: [
        { tool: "move_card", title: "Move issue", changes: true },
        { tool: "comment_task", title: "Comment issue", changes: true },
    ],
    events: [
        { id: "assigned", title: "Issue assigned to me", push: true },
        { id: "mentioned", title: "Mentioned in a comment", push: false },
    ],
    poll: { everyMin: 5 },
};

const JIRA_TOOLS = {
    move_card: {
        type: "object",
        required: ["cardId", "columnId"],
        properties: {
            cardId: { type: "string", title: "Issue key" },
            columnId: { type: "string", title: "Target status" },
            resolution: { type: "string", title: "Resolution", enum: ["Fixed", "Done", "Won't Do", "Duplicate"] },
            comment: { type: "string", title: "Comment", format: "multiline" },
            fixVersion: { type: "string", title: "Fix version" },
        },
        allOf: [
            {
                if: { properties: { columnId: { const: "done" } } },
                then: { required: ["resolution", "comment"] },
            },
        ],
    },
    comment_task: {
        type: "object",
        required: ["cardId", "body"],
        properties: {
            cardId: { type: "string", title: "Issue key" },
            body: { type: "string", title: "Comment", format: "multiline" },
        },
    },
};

const JIRA_CHIP = {
    tone: "idle",
    segments: [
        { icon: "jira", value: "7", tone: "idle", view: "board" },
    ],
};

const JIRA_BOARD = {
    title: "Sprint 42",
    updatedAt: "24s ago",
    move: {
        tool: "move_card",
        cardArg: "cardId",
        columnArg: "columnId",
    },
    columns: [
        {
            id: "todo",
            title: "To Do",
            tone: "idle",
            cards: [
                {
                    id: "ACME-1248",
                    key: "ACME-1248",
                    title: "Retry webhook on 502 from gateway",
                    subtitle: "acme-api",
                    assignee: "alex",
                    badges: [{ label: "backend", tone: "idle" }, { label: "p2", tone: "warn" }],
                    url: "https://jira.acme.example/browse/ACME-1248",
                    openArgs: { key: "ACME-1248" },
                    relations: { externalKey: "ACME-1248", repo: "acme/api" },
                },
                {
                    id: "ACME-1251",
                    key: "ACME-1251",
                    title: "Audit role scopes for parent portal",
                    subtitle: "acme-web",
                    assignee: "maria",
                    badges: [{ label: "security", tone: "idle" }],
                    openArgs: { key: "ACME-1251" },
                    relations: { externalKey: "ACME-1251", repo: "acme/web" },
                },
            ],
        },
        {
            id: "in_progress",
            title: "In Progress",
            tone: "ok",
            cards: [
                {
                    id: "ACME-1234",
                    key: "ACME-1234",
                    title: "Gradebook bulk export and CSV stream",
                    subtitle: "acme-api · MR !142 · CI fail",
                    assignee: "sam",
                    badges: [{ label: "P1", tone: "bad" }, { label: "backend", tone: "idle" }],
                    url: "https://jira.acme.example/browse/ACME-1234",
                    openArgs: { key: "ACME-1234" },
                    relations: { externalKey: "ACME-1234", repo: "acme/api", branch: "feat/oauth-refresh" },
                },
                {
                    id: "ACME-1241",
                    key: "ACME-1241",
                    title: "Roster pagination glitch on mobile",
                    subtitle: "acme-web",
                    assignee: "sam",
                    badges: [{ label: "web", tone: "idle" }],
                    openArgs: { key: "ACME-1241" },
                    relations: { externalKey: "ACME-1241", repo: "acme/web", branch: "fix/roster-page" },
                },
            ],
        },
        {
            id: "review",
            title: "Review",
            tone: "warn",
            cards: [
                {
                    id: "ACME-1229",
                    key: "ACME-1229",
                    title: "OAuth PKCE refresh token rotation",
                    subtitle: "acme-api · MR !142",
                    assignee: "sam",
                    badges: [{ label: "P1", tone: "bad" }, { label: "auth", tone: "idle" }],
                    openArgs: { key: "ACME-1229" },
                    relations: { externalKey: "ACME-1229", repo: "acme/api", branch: "feat/oauth-refresh" },
                },
            ],
        },
        {
            id: "done",
            title: "Done",
            tone: "ok",
            cards: [
                {
                    id: "ACME-1219",
                    key: "ACME-1219",
                    title: "Migrate primary Postgres cluster to 18",
                    subtitle: "acme-infra",
                    assignee: "sam",
                    badges: [{ label: "infra", tone: "ok" }],
                    openArgs: { key: "ACME-1219" },
                    relations: { externalKey: "ACME-1219", repo: "acme/infra" },
                },
            ],
        },
    ],
};

const JIRA_MINE = {
    title: "My issues",
    updatedAt: "24s ago",
    emptyText: "No issues assigned to you.",
    items: [
        {
            id: "ACME-1234",
            title: "Gradebook bulk export and CSV stream",
            subtitle: "In Progress · acme-api",
            badges: [{ label: "P1", tone: "bad" }],
            openArgs: { key: "ACME-1234" },
            relations: { externalKey: "ACME-1234", repo: "acme/api", branch: "feat/oauth-refresh" },
            updatedAt: "24m",
        },
    ],
};

const JIRA_TASK_1234 = {
    id: "ACME-1234",
    title: "Gradebook bulk export and CSV stream",
    subtitle: "In Progress · Sprint 42 · @sam",
    tone: "bad",
    badges: [{ label: "P1", tone: "bad" }, { label: "backend", tone: "idle" }],
    fields: [
        { label: "Status", value: "In Progress", tone: "ok" },
        { label: "Assignee", value: "@sam" },
        { label: "Repo", value: "acme/api" },
        { label: "Branch", value: "feat/oauth-refresh" },
    ],
    markdown: "Stream CSV exports row by row so large cohorts never exceed the API memory cap.",
    links: [
        { title: "Back to Board", view: "board" },
        { title: "Open in Jira", url: "https://jira.acme.example/browse/ACME-1234" },
    ],
    relations: { externalKey: "ACME-1234", repo: "acme/api", branch: "feat/oauth-refresh" },
    actions: [
        { tool: "comment_task", title: "Comment", args: { cardId: "ACME-1234" } },
    ],
    threads: [],
};

const SERVERS_MANIFEST = {
    apiVersion: 1,
    id: "servers",
    name: "Servers",
    version: "1.0.0",
    description: "Host health tiles and service recovery actions.",
    icon: "icons/servers.svg",
    server: { command: ["./bin/servers-plugin"] },
    network: ["metrics.acme.internal"],
    chip: { tool: "get_chip", refresh: { onOpen: true, everyMin: 1 } },
    views: [
        { id: "tiles", title: "Health", kind: "tiles", tool: "get_tiles", tab: true },
    ],
    actions: [
        { tool: "vacuum_stats", title: "Vacuum stats", changes: true },
        { tool: "restart_unit", title: "Restart unit", changes: true },
    ],
    events: [
        { id: "node_down", title: "Server node went down", push: true },
    ],
    poll: { everyMin: 1 },
};

const SERVERS_TOOLS = {
    vacuum_stats: {
        type: "object",
        required: ["node"],
        properties: { node: { type: "string", title: "Node" } },
    },
    restart_unit: {
        type: "object",
        required: ["node", "unit"],
        properties: {
            node: { type: "string", title: "Node" },
            unit: { type: "string", title: "Unit" },
        },
    },
};

const SERVERS_CHIP = {
    tone: "warn",
    segments: [
        { icon: "servers", value: "3/4", tone: "warn", view: "tiles" },
    ],
};

const SERVERS_TILES = {
    title: "Production nodes",
    updatedAt: "18s ago",
    tiles: [
        { id: "acme-prod-1", label: "acme-prod-1", value: "24% CPU", tone: "ok", hint: "RAM 61% · disk 44% · up 42d" },
        { id: "acme-prod-2", label: "acme-prod-2", value: "19% CPU", tone: "ok", hint: "RAM 58% · disk 39% · up 42d" },
        {
            id: "pg-primary",
            label: "pg-primary",
            value: "86% Disk",
            tone: "warn",
            hint: "142/200 conn · repl lag 12 ms",
            actions: [
                { tool: "vacuum_stats", title: "Vacuum stats", args: { node: "pg-primary" } },
            ],
        },
        {
            id: "worker-01",
            label: "worker-01",
            value: "Down",
            tone: "bad",
            hint: "exit 137 · OOM killed 6m ago",
            url: "https://metrics.acme.internal/nodes/worker-01",
            actions: [
                { tool: "restart_unit", title: "Restart unit", args: { node: "worker-01", unit: "acme-worker.service" }, primary: true, tone: "warn" },
            ],
        },
    ],
};

const NETWORK_MANIFEST = {
    apiVersion: 1,
    id: "network",
    name: "Network",
    version: "1.0.0",
    description: "VPN and tunnel switches.",
    icon: "icons/vpn.svg",
    server: { command: ["./bin/network-plugin"] },
    network: ["vpn.acme.internal"],
    chip: { tool: "get_chip", refresh: { onOpen: true, everyMin: 2 } },
    views: [
        { id: "status", title: "Tunnels", kind: "toggle", tool: "get_tunnels", tab: true },
    ],
    actions: [
        { tool: "vpn_connect", title: "Connect VPN", changes: true },
        { tool: "vpn_disconnect", title: "Disconnect VPN", changes: true },
        { tool: "vpn_reconnect", title: "Reconnect VPN", changes: true },
        { tool: "teleport_connect", title: "Connect Teleport", changes: true },
        { tool: "teleport_disconnect", title: "Disconnect Teleport", changes: true },
    ],
};

const NETWORK_TOOLS = {
    vpn_connect: { type: "object", required: ["iface"], properties: { iface: { type: "string", title: "Interface" } } },
    vpn_disconnect: { type: "object", required: ["iface"], properties: { iface: { type: "string", title: "Interface" } } },
    vpn_reconnect: { type: "object", required: ["iface"], properties: { iface: { type: "string", title: "Interface" } } },
    teleport_connect: { type: "object", required: ["cluster"], properties: { cluster: { type: "string", title: "Cluster" } } },
    teleport_disconnect: { type: "object", required: ["cluster"], properties: { cluster: { type: "string", title: "Cluster" } } },
};

const NETWORK_CHIP = {
    tone: "ok",
    segments: [
        { icon: "vpn", value: "1", tone: "ok", view: "status" },
    ],
};

const NETWORK_TOGGLES = {
    title: "Tunnels",
    updatedAt: "9s ago",
    items: [
        {
            id: "wg0",
            label: "VPN · acme-wg0",
            state: "on",
            hint: "Connected · 10.42.0.14 · 28 ms",
            tone: "ok",
            on: { tool: "vpn_connect", title: "Connect", args: { iface: "wg0" } },
            off: { tool: "vpn_disconnect", title: "Disconnect", args: { iface: "wg0" } },
            actions: [
                { tool: "vpn_reconnect", title: "Reconnect", args: { iface: "wg0" } },
            ],
        },
        {
            id: "teleport",
            label: "Teleport · prod-k8s",
            state: "off",
            hint: "Disconnected · cert expired 2h ago",
            tone: "warn",
            on: { tool: "teleport_connect", title: "Connect", args: { cluster: "prod-k8s" } },
            off: { tool: "teleport_disconnect", title: "Disconnect", args: { cluster: "prod-k8s" } },
        },
    ],
};

const INSIGHTS_MANIFEST = {
    apiVersion: 1,
    id: "insights",
    name: "Insights",
    version: "1.0.0",
    description: "CI waterfall summary and sandboxed custom page.",
    icon: "icons/ci.svg",
    server: { command: ["./bin/insights-plugin"] },
    network: ["api.acme.example"],
    views: [
        { id: "summary", title: "Summary", kind: "tiles", tool: "view_summary", tab: true },
    ],
    pages: [
        { id: "insights", title: "Waterfall", resource: "ui://insights/waterfall" },
    ],
    actions: [
        { tool: "rerun_job", title: "Retry job", changes: true },
        { tool: "purge_cache", title: "Purge cache", changes: true, danger: true },
    ],
};

const INSIGHTS_TOOLS = {
    rerun_job: {
        type: "object",
        required: ["jobId"],
        properties: { jobId: { type: "string", title: "Job ID" } },
    },
    purge_cache: {
        type: "object",
        required: ["scope"],
        properties: { scope: { type: "string", title: "Cache scope" } },
    },
};

const INSIGHTS_SUMMARY = {
    title: "Build summary",
    updatedAt: "5s ago",
    tiles: [
        { id: "pass", label: "Pass rate", value: "94%", tone: "ok", hint: "Last 50 runs" },
        { id: "p95", label: "p95 duration", value: "4m 18s", tone: "warn", hint: "Up 22s vs baseline" },
    ],
};

const GITHUB_V2_MANIFEST = {
    apiVersion: 1,
    id: "github",
    name: "GitHub",
    version: "0.2.0",
    description: "Pull requests, review threads, workflow runs, and CI timeline.",
    icon: "icons/github.svg",
    server: { command: ["./bin/github-plugin"] },
    network: ["api.github.com", "uploads.github.com"],
    secrets: [
        { id: "token", title: "GitHub token", hint: "Fine-grained, read PR and actions", required: true },
    ],
    views: GITHUB_MANIFEST.views,
    pages: [
        { id: "ci_timeline", title: "CI Timeline", resource: "ui://github/ci-timeline" },
    ],
    actions: GITHUB_MANIFEST.actions,
    events: [
        { id: "ci_failed", title: "CI failed on my PR", push: true },
        { id: "review_requested", title: "Review requested on me", push: true },
        { id: "deploy_failed", title: "Production deploy failed", push: true },
    ],
    poll: { everyMin: 5 },
};

const REGISTRY = {
    "inst-github-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: GITHUB_MANIFEST,
        tools: GITHUB_TOOLS,
        chip: GITHUB_CHIP,
        secrets: [
            { id: "token", title: "GitHub token", hint: "Fine-grained PAT with pull requests and Actions read/write permissions", required: true, set: false },
        ],
        settings: { repos: ["acme/shop"], defaultRepo: "", labelFilter: "" },
        exposeToAgents: true,
        toolPolicy: { get_chip: "allow", list_prs: "allow", get_pr: "allow", list_runs: "allow", get_run: "allow", review_pr: "ask", comment_pr: "ask", merge_pr: "off" },
        pushPrefs: {},
        getView(viewId, args) {
            if (viewId === "prs") return filterByBranch(GITHUB_PRS, args);
            if (viewId === "pr_detail") return prCardForArgs(args);
            if (viewId === "runs") return filterByBranch(GITHUB_RUNS, args);
            if (viewId === "run_detail") return runForArgs(args);
            return null;
        },
    },
    "inst-gitlab-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: GITLAB_MANIFEST,
        tools: GITLAB_TOOLS,
        chip: GITLAB_CHIP,
        secrets: [
            { id: "token", title: "GitLab token", hint: "Personal access token with read_api and api scopes", required: true, set: true, updatedAt: MOCK_AT },
        ],
        settings: { baseUrl: "https://gitlab.acme.internal", projects: [] },
        networkHosts: [{ field: "baseUrl", host: "gitlab.acme.internal" }],
        getView(viewId, args) {
            if (viewId === "mrs") return filterByBranch(GITLAB_MRS, args);
            if (viewId === "mr_detail") return clone(GITLAB_MR_142);
            if (viewId === "pipelines") return filterByBranch(GITLAB_PIPELINES, args);
            if (viewId === "pipeline_detail") return clone(GITLAB_PIPELINE_48219);
            return null;
        },
    },
    "inst-jira-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: JIRA_MANIFEST,
        tools: JIRA_TOOLS,
        chip: JIRA_CHIP,
        secrets: [{ id: "api_token", title: "API token", hint: "Personal access token", required: true, set: true, updatedAt: MOCK_AT }],
        settings: { projectKey: "ACME", boardId: 42, includeSubtasks: false, statuses: ["In Progress", "Review"] },
        exposeToAgents: true,
        toolPolicy: { get_chip: "allow", get_board: "allow", list_my_tasks: "allow", get_task: "allow", move_card: "ask", comment_task: "ask" },
        pushPrefs: { assigned: true, mentioned: false },
        getView(viewId) {
            if (viewId === "board") return clone(JIRA_BOARD);
            if (viewId === "mine") return clone(JIRA_MINE);
            if (viewId === "task_detail") return clone(JIRA_TASK_1234);
            return null;
        },
    },
    "inst-servers-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: SERVERS_MANIFEST,
        tools: SERVERS_TOOLS,
        chip: SERVERS_CHIP,
        getView(viewId) {
            if (viewId === "tiles") return clone(SERVERS_TILES);
            return null;
        },
    },
    "inst-network-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: NETWORK_MANIFEST,
        tools: NETWORK_TOOLS,
        chip: NETWORK_CHIP,
        getView(viewId) {
            if (viewId === "status") return clone(NETWORK_TOGGLES);
            return null;
        },
    },
    "inst-insights-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: INSIGHTS_MANIFEST,
        tools: INSIGHTS_TOOLS,
        chip: null,
        getView(viewId) {
            if (viewId === "summary") return clone(INSIGHTS_SUMMARY);
            return null;
        },
    },
};

function buildInstance(instanceId, entry) {
    const m = entry.manifest;
    return {
        id: instanceId,
        pluginId: m.id,
        pluginName: m.name,
        description: m.description || "",
        versionId: 1,
        version: m.version,
        hash: "mock-hash-0001",
        apiVersion: m.apiVersion,
        profileId: entry.profileId,
        contourName: entry.contourName,
        hasIcon: true,
        iconUrl: `/api/plugins/icons/${m.id}`,
        icons: {
            pr: `/api/plugins/icons/${m.id}/pr`,
            ci: `/api/plugins/icons/${m.id}/ci`,
        },
        hasChip: Boolean(m.chip),
        chipRefreshMin: (m.chip && m.chip.refresh && m.chip.refresh.everyMin) || 5,
        views: clone(m.views || []),
        pages: clone(m.pages || []),
        actions: clone(m.actions || []),
        events: clone(m.events || []),
        secrets: clone(entry.secrets || []),
        settingsSchema: clone(m.settings || {}),
        settings: clone(entry.settings || {}),
        networkHosts: clone(entry.networkHosts || []),
        exposeToAgents: Boolean(entry.exposeToAgents),
        toolPolicy: clone(entry.toolPolicy || {}),
        pushPrefs: clone(entry.pushPrefs || {}),
        status: clone(entry.status || okStatus()),
        chip: entry.chip ? {
            tone: entry.chip.tone,
            segments: clone(entry.chip.segments),
            updatedAt: new Date().toISOString(),
        } : null,
        pendingUpdate: entry.pendingUpdate ? clone(entry.pendingUpdate) : null,
        createdAt: MOCK_AT,
        updatedAt: MOCK_AT,
    };
}

export function mockInstances(profileId) {
    const target = Number(profileId);
    const instances = Object.entries(REGISTRY)
        .filter(([, entry]) => !target || entry.profileId === target)
        .map(([id, entry]) => buildInstance(id, entry));
    return { instances };
}

export function mockFaultInstances(profileId = 4) {
    const pid = Number(profileId) || 4;
    return [
        {
            ...buildInstance("inst-deploy-err", {
                profileId: pid,
                contourName: "Acme",
                manifest: {
                    apiVersion: 1,
                    id: "deploy",
                    name: "Deploy",
                    version: "1.0.0",
                    server: { command: ["./bin/deploy-plugin"] },
                    views: [{ id: "status", title: "Status", kind: "tiles", tool: "view_status", tab: true }],
                },
                tools: {},
                chip: null,
                status: {
                    state: "error",
                    code: "crashed",
                    message: "exit 137: process exceeded memory limit",
                    missingSecrets: [],
                    checkedAt: MOCK_AT,
                },
            }),
        },
        {
            ...buildInstance("inst-yougile-sec", {
                profileId: pid,
                contourName: "Acme",
                manifest: {
                    apiVersion: 1,
                    id: "yougile",
                    name: "YouGile",
                    version: "1.0.0",
                    server: { command: ["./bin/yougile-plugin"] },
                    secrets: [{ id: "api_token", title: "API token", hint: "Workspace token", required: true }],
                    views: [{ id: "board", title: "Board", kind: "board", tool: "get_board", tab: true }],
                },
                tools: {},
                chip: null,
                secrets: [{ id: "api_token", title: "API token", hint: "Workspace token", required: true, set: false }],
                status: {
                    state: "needs_secret",
                    code: "needs_secret",
                    message: "required secret(s) not set: api_token",
                    missingSecrets: ["api_token"],
                    checkedAt: MOCK_AT,
                },
            }),
        },
        {
            ...buildInstance("inst-legacy-upd", {
                profileId: pid,
                contourName: "Acme",
                manifest: {
                    apiVersion: 0,
                    id: "github",
                    name: "Legacy GitHub",
                    version: "0.0.9",
                    server: { command: ["./bin/github-plugin"] },
                    views: [{ id: "prs", title: "PR", kind: "list", tool: "list_prs", tab: true }],
                },
                tools: {},
                chip: null,
                status: {
                    state: "needs_update",
                    code: "needs_update",
                    message: "plugin requires apiVersion 0, panel supports 1",
                    missingSecrets: [],
                    checkedAt: MOCK_AT,
                },
                pendingUpdate: {
                    id: 12,
                    pluginId: "github",
                    version: "0.2.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "c71d4e890abc",
                    sourcePath: "/srv/plugins/github-plugin",
                    status: "pending",
                    createdAt: MOCK_AT,
                },
            }),
        },
    ];
}

export function mockInstallReview() {
    return {
        version: {
            id: 11,
            pluginId: "gitlab",
            version: "0.1.0",
            apiVersion: 1,
            apiSupported: true,
            hash: "4b8e9a1c02ff",
            sourcePath: "/srv/plugins/gitlab-plugin",
            status: "pending",
            createdAt: MOCK_AT,
            iconUrl: "/api/plugins/icons/gitlab?version=11",
            icons: {},
            manifest: clone(GITLAB_MANIFEST),
        },
        review: {
            views: clone(GITLAB_MANIFEST.views),
            pages: [{ id: "pipeline", title: "Pipeline graph", resource: "ui://gitlab/pipeline" }],
            actions: [
                { tool: "approve_mr", title: "Approve MR", changes: true, danger: false, defaultAgentPolicy: "ask" },
                { tool: "retry_job", title: "Retry job", changes: true, danger: false, defaultAgentPolicy: "ask" },
                { tool: "merge_mr", title: "Merge MR", changes: true, danger: true, defaultAgentPolicy: "off" },
            ],
            events: [
                { id: "pipeline_failed", title: "Pipeline failed", push: true },
                { id: "review_requested", title: "Review requested", push: true },
                { id: "mr_merged", title: "MR merged", push: false },
            ],
            network: ["gitlab.acme.internal:443"],
            networkFromSettings: [{ field: "baseUrl", title: "GitLab URL" }],
            secrets: [
                { id: "token", title: "GitLab token", hint: "read_api + api", required: true },
            ],
            agentTools: [
                { tool: "list_mrs", kind: "view", title: "MR", changes: false, danger: false, defaultPolicy: "allow" },
                { tool: "get_mr", kind: "view", title: "MR detail", changes: false, danger: false, defaultPolicy: "allow" },
                { tool: "retry_job", kind: "action", title: "Retry job", changes: true, danger: false, defaultPolicy: "ask" },
                { tool: "merge_mr", kind: "action", title: "Merge MR", changes: true, danger: true, defaultPolicy: "off" },
            ],
            isUpdate: false,
            approvedVersion: null,
            diff: null,
        },
    };
}

export function mockUpdateReview() {
    return {
        version: {
            id: 12,
            pluginId: "github",
            version: "0.2.0",
            apiVersion: 1,
            apiSupported: true,
            hash: "c71d4e890abc",
            sourcePath: "/srv/plugins/github-plugin",
            status: "pending",
            createdAt: MOCK_AT,
            iconUrl: "/api/plugins/icons/github?version=12",
            icons: {},
            manifest: clone(GITHUB_V2_MANIFEST),
        },
        review: {
            views: clone(GITHUB_V2_MANIFEST.views),
            pages: clone(GITHUB_V2_MANIFEST.pages),
            actions: GITHUB_V2_MANIFEST.actions.map((a) => ({
                tool: a.tool,
                title: a.title,
                changes: Boolean(a.changes),
                danger: Boolean(a.danger),
                defaultAgentPolicy: a.danger ? "off" : (a.changes ? "ask" : "allow"),
            })),
            events: clone(GITHUB_V2_MANIFEST.events),
            network: clone(GITHUB_V2_MANIFEST.network),
            secrets: clone(GITHUB_V2_MANIFEST.secrets),
            agentTools: [
                { tool: "list_prs", kind: "view", title: "PR", changes: false, danger: false, defaultPolicy: "allow" },
                { tool: "merge_pr", kind: "action", title: "Merge PR", changes: true, danger: true, defaultPolicy: "off" },
            ],
            isUpdate: true,
            approvedVersion: {
                id: 1,
                pluginId: "github",
                version: "0.1.0",
                apiVersion: 1,
                apiSupported: true,
                hash: "9f3a1c2001aa",
                sourcePath: "/srv/plugins/github-plugin",
                status: "approved",
                createdAt: MOCK_AT,
            },
            diff: {
                versionFrom: "0.1.0",
                versionTo: "0.2.0",
                hashFrom: "9f3a1c2001aa",
                hashTo: "c71d4e890abc",
                apiVersionFrom: 1,
                apiVersionTo: 1,
                views: { added: [], removed: [], changed: [] },
                pages: {
                    added: [{ key: "ci_timeline", summary: "CI Timeline (ui://github/ci-timeline)" }],
                    removed: [],
                    changed: [],
                },
                actions: {
                    added: [{ key: "merge_pr", summary: "Merge PR (changes, danger)" }],
                    removed: [],
                    changed: [],
                },
                events: {
                    added: [{ key: "deploy_failed", summary: "Production deploy failed" }],
                    removed: [],
                    changed: [],
                },
                secrets: { added: [], removed: [], changed: [] },
                agentTools: {
                    added: [{ key: "merge_pr", summary: "Merge PR (action, default off)" }],
                    removed: [],
                    changed: [],
                },
                network: { added: ["uploads.github.com"], removed: [] },
                settingsChanged: false,
                serverCommandChanged: false,
                codeChangedOnly: false,
            },
        },
    };
}

export function mockPluginList() {
    return {
        plugins: [
            {
                id: "github",
                name: "GitHub",
                sourcePath: "/srv/plugins/github-plugin",
                approvedVersion: {
                    id: 1,
                    pluginId: "github",
                    version: "0.1.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "9f3a1c2001aa",
                    sourcePath: "/srv/plugins/github-plugin",
                    status: "approved",
                    createdAt: MOCK_AT,
                },
                pendingVersion: {
                    id: 12,
                    pluginId: "github",
                    version: "0.2.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "c71d4e890abc",
                    sourcePath: "/srv/plugins/github-plugin",
                    status: "pending",
                    createdAt: MOCK_AT,
                },
                versions: [],
                instanceCount: 1,
                createdAt: MOCK_AT,
                updatedAt: MOCK_AT,
            },
            {
                id: "servers",
                name: "Servers",
                sourcePath: "/srv/plugins/servers-plugin",
                approvedVersion: {
                    id: 2,
                    pluginId: "servers",
                    version: "1.0.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "ab12cd34ef56",
                    sourcePath: "/srv/plugins/servers-plugin",
                    status: "approved",
                    createdAt: MOCK_AT,
                },
                pendingVersion: null,
                versions: [],
                instanceCount: 0,
                createdAt: MOCK_AT,
                updatedAt: MOCK_AT,
            },
            {
                id: "sentry",
                name: "Sentry",
                sourcePath: "/srv/plugins/sentry-plugin",
                approvedVersion: {
                    id: 3,
                    pluginId: "sentry",
                    version: "1.2.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "de34fa56bc78",
                    sourcePath: "/srv/plugins/sentry-plugin",
                    status: "approved",
                    createdAt: MOCK_AT,
                },
                pendingVersion: null,
                versions: [],
                instanceCount: 0,
                createdAt: MOCK_AT,
                updatedAt: MOCK_AT,
            },
            {
                id: "staging",
                name: "Staging",
                sourcePath: "/srv/plugins/staging-plugin",
                approvedVersion: {
                    id: 4,
                    pluginId: "staging",
                    version: "0.4.0",
                    apiVersion: 1,
                    apiSupported: true,
                    hash: "ef56ab78cd90",
                    sourcePath: "/srv/plugins/staging-plugin",
                    status: "approved",
                    createdAt: MOCK_AT,
                },
                pendingVersion: null,
                versions: [],
                instanceCount: 0,
                createdAt: MOCK_AT,
                updatedAt: MOCK_AT,
            },
        ],
    };
}

export function mockInstanceById(instanceId) {
    const entry = REGISTRY[instanceId];
    if (!entry) return null;
    return { instance: buildInstance(instanceId, entry) };
}

export function mockChipResponse(instanceId) {
    const entry = REGISTRY[instanceId];
    if (!entry) return null;
    return {
        chip: {
            tone: entry.chip.tone,
            segments: clone(entry.chip.segments),
            updatedAt: new Date().toISOString(),
        },
        status: okStatus(),
    };
}

export function mockViewResponse(instanceId, viewId, args) {
    const entry = REGISTRY[instanceId];
    if (!entry) return null;
    const viewDef = entry.manifest.views.find((v) => v.id === viewId) || null;
    if (!viewDef) return null;
    const data = entry.getView(viewId, args || {});
    if (!data) return null;
    return {
        viewId: viewDef.id,
        kind: viewDef.kind,
        data,
        actionSchemas: clone(entry.tools),
        status: okStatus(),
        fetchedAt: MOCK_AT,
    };
}

export function mockSettingOptions(instanceId, fieldName) {
    if (instanceId === "inst-github-4" && (fieldName === "repos" || fieldName === "defaultRepo")) {
        return {
            note: "Showing repositories accessible to your token",
            options: [
                { value: "acme/shop", label: "acme/shop", group: "acme", hint: "Main storefront", suggested: true },
                { value: "acme/api", label: "acme/api", group: "acme", hint: "Core API gateway", suggested: true },
                { value: "acme/billing", label: "acme/billing", group: "acme", hint: "Payments and invoices service" },
                { value: "acme/web-portal", label: "acme/web-portal", group: "acme" },
                { value: "acme/archived-legacy", label: "acme/archived-legacy", group: "acme", hint: "Archived repository", unavailable: true },
                { value: "partner/sdk-go", label: "partner/sdk-go", group: "partner", hint: "Shared Go client" },
            ],
        };
    }
    if (instanceId === "inst-gitlab-4" && fieldName === "baseUrl") {
        return {
            note: "Detected from contour git remotes",
            options: [
                { value: "https://gitlab.acme.internal", label: "gitlab.acme.internal", suggested: true },
                { value: "https://gitlab.partner.internal", label: "gitlab.partner.internal" },
            ],
        };
    }
    if (instanceId === "inst-gitlab-4" && fieldName === "projects") {
        return {
            note: "Accessible projects",
            options: [
                { value: "north/lms-core", label: "north/lms-core", group: "north", suggested: true },
            ],
        };
    }
    return null;
}

export function mockPluginPayloads() {
    return {
        manifests: [
            { instance: "github", data: clone(GITHUB_MANIFEST) },
            { instance: "github_v2", data: clone(GITHUB_V2_MANIFEST) },
            { instance: "gitlab", data: clone(GITLAB_MANIFEST) },
            { instance: "jira", data: clone(JIRA_MANIFEST) },
            { instance: "servers", data: clone(SERVERS_MANIFEST) },
            { instance: "network", data: clone(NETWORK_MANIFEST) },
            { instance: "insights", data: clone(INSIGHTS_MANIFEST) },
        ],
        chips: [
            { instance: "github", data: clone(GITHUB_CHIP) },
            { instance: "gitlab", data: clone(GITLAB_CHIP) },
            { instance: "jira", data: clone(JIRA_CHIP) },
            { instance: "servers", data: clone(SERVERS_CHIP) },
            { instance: "network", data: clone(NETWORK_CHIP) },
        ],
        views: [
            { instance: "github", view: "prs", kind: "list", data: clone(GITHUB_PRS) },
            { instance: "github", view: "pr_detail", kind: "card", data: clone(GITHUB_PR_418) },
            { instance: "github", view: "runs", kind: "list", data: clone(GITHUB_RUNS) },
            { instance: "github", view: "run_detail", kind: "pipeline", data: clone(GITHUB_RUN_9821) },
            { instance: "gitlab", view: "mrs", kind: "list", data: clone(GITLAB_MRS) },
            { instance: "gitlab", view: "mr_detail", kind: "card", data: clone(GITLAB_MR_142) },
            { instance: "gitlab", view: "pipelines", kind: "list", data: clone(GITLAB_PIPELINES) },
            { instance: "gitlab", view: "pipeline_detail", kind: "pipeline", data: clone(GITLAB_PIPELINE_48219) },
            { instance: "jira", view: "board", kind: "board", data: clone(JIRA_BOARD) },
            { instance: "jira", view: "mine", kind: "list", data: clone(JIRA_MINE) },
            { instance: "jira", view: "task_detail", kind: "card", data: clone(JIRA_TASK_1234) },
            { instance: "servers", view: "tiles", kind: "tiles", data: clone(SERVERS_TILES) },
            { instance: "network", view: "status", kind: "toggle", data: clone(NETWORK_TOGGLES) },
            { instance: "insights", view: "summary", kind: "tiles", data: clone(INSIGHTS_SUMMARY) },
        ],
    };
}
