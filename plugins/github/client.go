package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"aacpanel/plugins/sdk"
)

const (
	pluginVersion  = "0.4.0"
	defaultAPIBase = "https://api.github.com"
	envAPIBase     = "AACP_GITHUB_API_URL"
	userAgent      = "aacpanel-plugin-github/" + pluginVersion
	maxAPIBytes    = 8 << 20
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

type ghClient struct {
	baseURL string
	http    *http.Client
	etags   *sdk.ETagStore

	mu     sync.Mutex
	viewer string
}

func (c *ghClient) InvalidateRepo(repo string) {
	if c.etags != nil {
		c.etags.InvalidateTag(repo)
	}
}

type ghHTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *ghHTTPError) Error() string {
	return fmt.Sprintf("GitHub API %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

func httpStatusOf(err error) (int, bool) {
	var he *ghHTTPError
	if !errors.As(err, &he) {
		return 0, false
	}
	return he.StatusCode, true
}

func newGHClient() *ghClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(envAPIBase)), "/")
	if base == "" {
		base = defaultAPIBase
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Keep warm connections for the 4-worker repo pool instead of Go's default 2 idle per host.
	transport.MaxIdleConnsPerHost = 8
	transport.MaxConnsPerHost = 8
	return &ghClient{
		baseURL: base,
		etags:   sdk.NewETagStore(),
		http: &http.Client{
			Timeout:   20 * time.Second,
			Transport: transport,
		},
	}
}

func splitRepo(repo string) (owner, name string, err error) {
	repo = strings.TrimSpace(repo)
	if !repoPattern.MatchString(repo) {
		return "", "", fmt.Errorf("invalid repository %q (expected owner/repo)", repo)
	}
	owner, name, _ = strings.Cut(repo, "/")
	if owner == "." || owner == ".." || name == "." || name == ".." {
		return "", "", fmt.Errorf("invalid repository %q", repo)
	}
	return owner, name, nil
}

func (c *ghClient) do(ctx context.Context, method, path string, body any, out any) error {
	_, err := c.doTagged(ctx, method, path, body, "", out)
	return err
}

func (c *ghClient) doGetTagged(ctx context.Context, path, tag string, out any) error {
	_, err := c.doTagged(ctx, http.MethodGet, path, nil, tag, out)
	return err
}

func (c *ghClient) doWithHeaders(ctx context.Context, method, path string, body any, out any) (http.Header, error) {
	return c.doTagged(ctx, method, path, body, "", out)
}

func (c *ghClient) doTagged(ctx context.Context, method, path string, body any, tag string, out any) (http.Header, error) {
	token, err := sdk.ReadSecret("token")
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	reqURL := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var prev sdk.ETagEntry
	hasPrev := false
	if method == http.MethodGet && c.etags != nil {
		prev, hasPrev = c.etags.Get(reqURL)
		if hasPrev && prev.ETag != "" {
			req.Header.Set("If-None-Match", prev.ETag)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub API %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev {
		if out == nil || len(bytes.TrimSpace(prev.Body)) == 0 {
			return prev.Headers, nil
		}
		if err := json.Unmarshal(prev.Body, out); err != nil {
			return prev.Headers, fmt.Errorf("decode cached GitHub API %s %s: %w", method, path, err)
		}
		return prev.Headers, nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBytes))
	if err != nil {
		return nil, fmt.Errorf("read GitHub API response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, &ghHTTPError{
			Method:     method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Message:    sdk.APIErrorMessage(resp.StatusCode, resp.Header.Get("Content-Type"), respBody),
		}
	}
	if method == http.MethodGet && c.etags != nil {
		if etag := resp.Header.Get("ETag"); etag != "" {
			c.etags.Put(reqURL, etag, respBody, resp.Header, tag)
		}
	}
	if out == nil || len(bytes.TrimSpace(respBody)) == 0 {
		return resp.Header, nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return resp.Header, fmt.Errorf("decode GitHub API %s %s: %w", method, path, err)
	}
	return resp.Header, nil
}

type ghUser struct {
	Login string `json:"login"`
}

type ghBranchRef struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type ghPull struct {
	Number             int         `json:"number"`
	Title              string      `json:"title"`
	Body               string      `json:"body"`
	State              string      `json:"state"`
	Draft              bool        `json:"draft"`
	HTMLURL            string      `json:"html_url"`
	UpdatedAt          string      `json:"updated_at"`
	MergedAt           *string     `json:"merged_at"`
	Additions          int         `json:"additions"`
	Deletions          int         `json:"deletions"`
	ChangedFiles       int         `json:"changed_files"`
	User               ghUser      `json:"user"`
	Head               ghBranchRef `json:"head"`
	Base               ghBranchRef `json:"base"`
	RequestedReviewers []ghUser    `json:"requested_reviewers"`
}

type ghComment struct {
	ID          int64  `json:"id"`
	Body        string `json:"body"`
	User        ghUser `json:"user"`
	CreatedAt   string `json:"created_at"`
	Path        string `json:"path"`
	Line        *int   `json:"line"`
	OriginalLn  *int   `json:"original_line"`
	DiffHunk    string `json:"diff_hunk"`
	InReplyToID *int64 `json:"in_reply_to_id"`
}

type ghReview struct {
	ID    int64  `json:"id"`
	User  ghUser `json:"user"`
	State string `json:"state"`
	Body  string `json:"body"`
}

type ghWorkflowRun struct {
	ID           int64  `json:"id"`
	WorkflowID   int64  `json:"workflow_id"`
	Name         string `json:"name"`
	DisplayTitle string `json:"display_title"`
	HeadBranch   string `json:"head_branch"`
	HeadSHA      string `json:"head_sha"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	RunAttempt   int    `json:"run_attempt"`
	HTMLURL      string `json:"html_url"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	RunStartedAt string `json:"run_started_at"`
	Event        string `json:"event"`
	Actor        ghUser `json:"actor"`
	PullRequests []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
}

type ghJobStep struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at"`
}

type ghJob struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	Status      string      `json:"status"`
	Conclusion  string      `json:"conclusion"`
	HTMLURL     string      `json:"html_url"`
	StartedAt   string      `json:"started_at"`
	CompletedAt string      `json:"completed_at"`
	Steps       []ghJobStep `json:"steps"`
}

func (c *ghClient) ViewerLogin(ctx context.Context) (string, error) {
	c.mu.Lock()
	cached := c.viewer
	c.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	var user ghUser
	if err := c.do(ctx, http.MethodGet, "/user", nil, &user); err != nil {
		return "", err
	}
	if user.Login == "" {
		return "", fmt.Errorf("GitHub API /user returned empty login")
	}
	c.mu.Lock()
	c.viewer = user.Login
	c.mu.Unlock()
	return user.Login, nil
}

func (c *ghClient) ListPulls(ctx context.Context, owner, repo, state string, perPage int) ([]ghPull, error) {
	if perPage <= 0 {
		perPage = 50
	}
	q := url.Values{}
	q.Set("state", state)
	q.Set("sort", "updated")
	q.Set("direction", "desc")
	q.Set("per_page", fmt.Sprintf("%d", perPage))
	var out []ghPull
	path := fmt.Sprintf("/repos/%s/%s/pulls?%s", owner, repo, q.Encode())
	if err := c.doGetTagged(ctx, path, owner+"/"+repo, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *ghClient) GetPull(ctx context.Context, owner, repo string, number int) (*ghPull, error) {
	var out ghPull
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number)
	if err := c.doGetTagged(ctx, path, owner+"/"+repo, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *ghClient) ListIssueComments(ctx context.Context, owner, repo string, number int) ([]ghComment, error) {
	var out []ghComment
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=100", owner, repo, number)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *ghClient) ListPullComments(ctx context.Context, owner, repo string, number int) ([]ghComment, error) {
	var out []ghComment
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments?per_page=100", owner, repo, number)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *ghClient) ListPullReviews(ctx context.Context, owner, repo string, number int) ([]ghReview, error) {
	var out []ghReview
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews?per_page=50", owner, repo, number)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListReviewThreadStates queries GraphQL for isResolved state keyed by each
// thread's root comment databaseId. Failure degrades gracefully to an empty map
// so REST-only setups still render review threads.
func (c *ghClient) ListReviewThreadStates(ctx context.Context, owner, repo string, number int) map[int64]bool {
	out := make(map[int64]bool)
	query := `query($owner:String!, $repo:String!, $number:Int!) {
		repository(owner:$owner, name:$repo) {
			pullRequest(number:$number) {
				reviewThreads(first:100) {
					nodes {
						isResolved
						comments(first:1) {
							nodes { databaseId }
						}
					}
				}
			}
		}
	}`
	payload := map[string]any{
		"query": query,
		"variables": map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": number,
		},
	}
	var res struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						Nodes []struct {
							IsResolved bool `json:"isResolved"`
							Comments   struct {
								Nodes []struct {
									DatabaseID int64 `json:"databaseId"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, "/graphql", payload, &res); err != nil {
		return out
	}
	for _, node := range res.Data.Repository.PullRequest.ReviewThreads.Nodes {
		if len(node.Comments.Nodes) == 0 {
			continue
		}
		id := node.Comments.Nodes[0].DatabaseID
		if id > 0 {
			out[id] = node.IsResolved
		}
	}
	return out
}

// runQuery is what the workflow runs list filters on at GitHub; an empty
// field does not filter.
type runQuery struct {
	Branch string
	Actor  string
	Status string
	Event  string
}

func (c *ghClient) ListWorkflowRuns(ctx context.Context, owner, repo string, rq runQuery, perPage int) ([]ghWorkflowRun, error) {
	if perPage <= 0 {
		perPage = 30
	}
	q := url.Values{}
	q.Set("per_page", fmt.Sprintf("%d", perPage))
	for key, value := range map[string]string{"branch": rq.Branch, "actor": rq.Actor, "status": rq.Status, "event": rq.Event} {
		if value != "" {
			q.Set(key, value)
		}
	}
	var res struct {
		WorkflowRuns []ghWorkflowRun `json:"workflow_runs"`
	}
	path := fmt.Sprintf("/repos/%s/%s/actions/runs?%s", owner, repo, q.Encode())
	if err := c.doGetTagged(ctx, path, owner+"/"+repo, &res); err != nil {
		return nil, err
	}
	return res.WorkflowRuns, nil
}

// ListRepoNames returns the first page of one reference list of a repository
// by name: "assignees" (logins), "labels", "branches" (names), or
// "milestones" (titles of the open ones).
func (c *ghClient) ListRepoNames(ctx context.Context, owner, repo, kind string) ([]string, error) {
	path := fmt.Sprintf("/repos/%s/%s/%s?per_page=100", owner, repo, kind)
	if kind == "milestones" {
		path += "&state=open"
	}
	var items []struct {
		Login string `json:"login"`
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if err := c.doGetTagged(ctx, path, owner+"/"+repo, &items); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if name := strings.TrimSpace(cmp.Or(it.Login, it.Name, it.Title)); name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

func (c *ghClient) GetWorkflowRun(ctx context.Context, owner, repo string, runID int64) (*ghWorkflowRun, error) {
	var out ghWorkflowRun
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d", owner, repo, runID)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *ghClient) ListRunJobs(ctx context.Context, owner, repo string, runID int64) ([]ghJob, error) {
	var res struct {
		Jobs []ghJob `json:"jobs"`
	}
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d/jobs?per_page=100", owner, repo, runID)
	if err := c.do(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	return res.Jobs, nil
}

type workflowJobDef struct {
	key   string
	name  string
	needs []string
}

type stringOrList []string

func (s *stringOrList) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		var single string
		if err := value.Decode(&single); err != nil {
			return err
		}
		if single != "" {
			*s = []string{single}
		}
		return nil
	case yaml.SequenceNode:
		var list []string
		if err := value.Decode(&list); err != nil {
			return err
		}
		*s = list
		return nil
	default:
		return nil
	}
}

func (c *ghClient) GetWorkflowNeeds(ctx context.Context, owner, repo, wfPath, ref string) []workflowJobDef {
	wfPath = strings.TrimPrefix(strings.TrimSpace(wfPath), "/")
	if wfPath == "" || strings.Contains(wfPath, "..") {
		return nil
	}
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	path := fmt.Sprintf("/repos/%s/%s/contents/%s", owner, repo, wfPath)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var contentResp struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &contentResp); err != nil {
		return nil
	}
	var rawYAML []byte
	if strings.EqualFold(contentResp.Encoding, "base64") {
		cleaned := strings.ReplaceAll(contentResp.Content, "\n", "")
		decoded, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return nil
		}
		rawYAML = decoded
	} else {
		rawYAML = []byte(contentResp.Content)
	}
	var doc struct {
		Jobs map[string]struct {
			Name  string       `yaml:"name"`
			Needs stringOrList `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		return nil
	}
	defs := make([]workflowJobDef, 0, len(doc.Jobs))
	for k, v := range doc.Jobs {
		defs = append(defs, workflowJobDef{
			key:   k,
			name:  v.Name,
			needs: []string(v.Needs),
		})
	}
	return defs
}

func (c *ghClient) CreateReview(ctx context.Context, owner, repo string, number int, event, body string) error {
	payload := map[string]any{"event": event}
	if body != "" {
		payload["body"] = body
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", owner, repo, number)
	return c.do(ctx, http.MethodPost, path, payload, nil)
}

func (c *ghClient) CreateIssueComment(ctx context.Context, owner, repo string, number int, body string) error {
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, repo, number)
	return c.do(ctx, http.MethodPost, path, map[string]any{"body": body}, nil)
}

func (c *ghClient) ReplyPullComment(ctx context.Context, owner, repo string, number int, commentID int64, body string) error {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments/%d/replies", owner, repo, number, commentID)
	return c.do(ctx, http.MethodPost, path, map[string]any{"body": body}, nil)
}

func (c *ghClient) RerunWorkflow(ctx context.Context, owner, repo string, runID int64, failedOnly bool) error {
	endpoint := "rerun"
	if failedOnly {
		endpoint = "rerun-failed-jobs"
	}
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d/%s", owner, repo, runID, endpoint)
	return c.do(ctx, http.MethodPost, path, map[string]any{}, nil)
}

func (c *ghClient) MergePull(ctx context.Context, owner, repo string, number int, method, commitTitle string) error {
	payload := map[string]any{}
	if method != "" {
		payload["merge_method"] = method
	}
	if commitTitle != "" {
		payload["commit_title"] = commitTitle
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/merge", owner, repo, number)
	return c.do(ctx, http.MethodPut, path, payload, nil)
}

func (c *ghClient) ClosePull(ctx context.Context, owner, repo string, number int) error {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number)
	return c.do(ctx, http.MethodPatch, path, map[string]any{"state": "closed"}, nil)
}

type ghRepo struct {
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
	Archived bool   `json:"archived"`
	PushedAt string `json:"pushed_at"`
	Owner    ghUser `json:"owner"`
}

func (c *ghClient) GetRepo(ctx context.Context, owner, repo string) (*ghRepo, error) {
	var out ghRepo
	path := fmt.Sprintf("/repos/%s/%s", owner, repo)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func hasNextLink(linkHeader string) bool {
	for _, part := range strings.Split(linkHeader, ",") {
		if strings.Contains(part, `rel="next"`) {
			return true
		}
	}
	return false
}

// ListUserRepos sequentially pages through GET /user/repos sorted by pushed_at
// until exhausted, maxPages is reached, or limit unique repositories are collected.
func (c *ghClient) ListUserRepos(ctx context.Context, limit int) ([]ghRepo, bool, error) {
	if limit <= 0 {
		limit = 1000
	}
	const perPage = 100
	const maxPages = 20

	seen := make(map[string]bool)
	out := make([]ghRepo, 0, min(limit, perPage))
	truncated := false

	for page := 1; page <= maxPages; page++ {
		path := fmt.Sprintf("/user/repos?per_page=%d&sort=pushed&direction=desc&page=%d", perPage, page)
		var batch []ghRepo
		headers, err := c.doWithHeaders(ctx, http.MethodGet, path, nil, &batch)
		if err != nil {
			return nil, false, err
		}
		for _, r := range batch {
			name := strings.TrimSpace(r.FullName)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			if len(out) >= limit {
				truncated = true
				return out, truncated, nil
			}
			seen[key] = true
			r.FullName = name
			out = append(out, r)
		}
		link := headers.Get("Link")
		more := hasNextLink(link) || (link == "" && len(batch) == perPage)
		if !more {
			return out, false, nil
		}
		if len(out) >= limit {
			return out, true, nil
		}
	}
	return out, true, nil
}
