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
                { tool: "rerun_ci", title: "Rerun CI", args: { repo: "acme/shop", runId: 9821 }, primary: true, tone: "warn" },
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
                { tool: "assign_reviewer", title: "Assign", args: { repo: "acme/shop", number: 423 }, tone: "idle" },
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
        { tool: "review_pr", title: "Approve", args: { repo: "acme/shop", number: 418, event: "APPROVE" }, primary: true, tone: "ok" },
        { tool: "review_pr", title: "Request changes", args: { repo: "acme/shop", number: 418, event: "REQUEST_CHANGES" }, tone: "warn" },
        { tool: "merge_pr", title: "Merge", args: { repo: "acme/shop", number: 418 }, tone: "idle" },
        { tool: "comment_pr", title: "Comment PR", args: { repo: "acme/shop", number: 418 } },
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
                { tool: "rerun_ci", title: "Rerun", args: { repo: "acme/shop", runId: 9821 }, primary: true, tone: "warn" },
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
        { tool: "rerun_ci", title: "Rerun failed", args: { repo: "acme/shop", runId: 9821, failedOnly: true }, primary: true, tone: "warn" },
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
                { tool: "rerun_ci", title: "Rerun test-auth", args: { repo: "acme/shop", runId: 9821, jobId: "test-auth" }, primary: true, tone: "warn" },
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
        { tool: "approve_mr", title: "Approve", args: { project: "north/lms-core", iid: 142 }, primary: true, tone: "ok" },
        { tool: "comment_mr", title: "Comment MR", args: { project: "north/lms-core", iid: 142 } },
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
                { tool: "retry_job", title: "Retry failed", args: { project: "north/lms-core", pipelineId: 48219 }, primary: true, tone: "warn" },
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
        { tool: "retry_job", title: "Retry failed", args: { project: "north/lms-core", pipelineId: 48219 }, primary: true, tone: "warn" },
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
                { tool: "retry_job", title: "Retry test:auth", args: { project: "north/lms-core", pipelineId: 48219, jobId: "test:auth" }, primary: true, tone: "warn" },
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
            { tool: "review_pr", title: "Approve", args: { repo, number: num, event: "APPROVE" }, primary: true, tone: "ok" },
            { tool: "review_pr", title: "Request changes", args: { repo, number: num, event: "REQUEST_CHANGES" }, tone: "warn" },
            { tool: "merge_pr", title: "Merge", args: { repo, number: num }, tone: "idle" },
            { tool: "comment_pr", title: "Comment PR", args: { repo, number: num } },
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

const REGISTRY = {
    "inst-github-4": {
        profileId: 4,
        contourName: "Acme",
        manifest: GITHUB_MANIFEST,
        tools: GITHUB_TOOLS,
        chip: GITHUB_CHIP,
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
        getView(viewId, args) {
            if (viewId === "mrs") return filterByBranch(GITLAB_MRS, args);
            if (viewId === "mr_detail") return clone(GITLAB_MR_142);
            if (viewId === "pipelines") return filterByBranch(GITLAB_PIPELINES, args);
            if (viewId === "pipeline_detail") return clone(GITLAB_PIPELINE_48219);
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
        secrets: [],
        settingsSchema: {},
        settings: {},
        exposeToAgents: false,
        toolPolicy: {},
        pushPrefs: {},
        status: okStatus(),
        chip: {
            tone: entry.chip.tone,
            segments: clone(entry.chip.segments),
            updatedAt: MOCK_AT,
        },
        pendingUpdate: null,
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
            updatedAt: MOCK_AT,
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

export function mockPluginPayloads() {
    return {
        manifests: [
            { instance: "github", data: clone(GITHUB_MANIFEST) },
            { instance: "gitlab", data: clone(GITLAB_MANIFEST) },
        ],
        chips: [
            { instance: "github", data: clone(GITHUB_CHIP) },
            { instance: "gitlab", data: clone(GITLAB_CHIP) },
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
        ],
    };
}
