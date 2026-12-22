package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/plugins/sdk"
)

const (
	pluginVersion = "0.2.0"
	userAgent     = "aacpanel-plugin-gitlab/" + pluginVersion
	envAPIBase    = "AACP_GITLAB_API_URL"
	maxAPIBytes   = 8 << 20
)

type discoveredHost struct {
	origin   string
	host     string
	projects int
}

func isGitLabHost(host string) bool {
	return strings.Contains(strings.ToLower(host), "gitlab")
}

func remoteOrigin(rawURL, host string) string {
	rawURL = strings.TrimSpace(rawURL)
	if strings.HasPrefix(strings.ToLower(rawURL), "http://") || strings.HasPrefix(strings.ToLower(rawURL), "https://") {
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
		}
	}
	return "https://" + strings.ToLower(host)
}

func discoverGitLabHosts(ctx *sdk.ContourContext) []discoveredHost {
	if ctx == nil {
		return nil
	}
	type hostEntry struct {
		origin   string
		hasHTTP  bool
		projects map[string]bool
	}
	byHost := make(map[string]*hostEntry)
	for _, proj := range ctx.Projects {
		projKey := proj.Name
		if projKey == "" {
			projKey = proj.Path
		}
		for _, rawURL := range proj.Remotes {
			host, _, ok := sdk.ParseGitRemote(rawURL)
			if !ok || !isGitLabHost(host) {
				continue
			}
			entry, exists := byHost[host]
			if !exists {
				entry = &hostEntry{
					origin:   "https://" + host,
					projects: make(map[string]bool),
				}
				byHost[host] = entry
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "http://") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "https://") {
				if !entry.hasHTTP {
					entry.origin = remoteOrigin(rawURL, host)
					entry.hasHTTP = true
				}
			}
			if projKey != "" {
				entry.projects[projKey] = true
			}
		}
	}
	out := make([]discoveredHost, 0, len(byHost))
	for host, entry := range byHost {
		out = append(out, discoveredHost{
			origin:   entry.origin,
			host:     host,
			projects: len(entry.projects),
		})
	}
	slices.SortFunc(out, func(a, b discoveredHost) int {
		if a.projects != b.projects {
			return b.projects - a.projects
		}
		return strings.Compare(a.host, b.host)
	})
	return out
}

func resolveBaseURL(ctx *sdk.ContourContext) (baseURL, remoteHost string, err error) {
	if raw := sdk.StringSetting(ctx.Settings, "baseUrl"); raw != "" {
		return sdk.NormalizeHTTPBaseURL(raw)
	}
	hosts := discoverGitLabHosts(ctx)
	switch len(hosts) {
	case 0:
		return "", "", fmt.Errorf("no GitLab host found in contour remotes; set GitLab URL in settings")
	case 1:
		return hosts[0].origin, hosts[0].host, nil
	default:
		names := make([]string, len(hosts))
		for i, h := range hosts {
			names[i] = h.host
		}
		return "", "", fmt.Errorf("multiple GitLab hosts found in contour remotes (%s); choose GitLab URL in settings", strings.Join(names, ", "))
	}
}

func validateProjectPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" || strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return "", fmt.Errorf("invalid GitLab project path %q", path)
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid GitLab project path %q (expected group/project)", path)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid GitLab project path %q", path)
		}
	}
	return path, nil
}

func encodeProjectID(projectPath string) string {
	return url.PathEscape(projectPath)
}

type glHTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *glHTTPError) Error() string {
	return fmt.Sprintf("GitLab API %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

func httpStatusOf(err error) (int, bool) {
	var he *glHTTPError
	if !errors.As(err, &he) {
		return 0, false
	}
	return he.StatusCode, true
}

type glClient struct {
	http  *http.Client
	etags *sdk.ETagStore

	mu     sync.Mutex
	viewer *glUser
}

func (c *glClient) InvalidateProject(project string) {
	if c.etags != nil {
		c.etags.InvalidateTag(project)
	}
}

func newGLClient() *glClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Keep warm connections for the 4-worker project pool instead of Go's default 2 idle per host.
	transport.MaxIdleConnsPerHost = 8
	transport.MaxConnsPerHost = 8
	return &glClient{
		etags: sdk.NewETagStore(),
		http: &http.Client{
			Timeout:   20 * time.Second,
			Transport: transport,
		},
	}
}

func (c *glClient) requestBase(resolvedBaseURL string) string {
	if override := strings.TrimRight(strings.TrimSpace(os.Getenv(envAPIBase)), "/"); override != "" {
		return override
	}
	return strings.TrimRight(resolvedBaseURL, "/")
}

func (c *glClient) do(ctx context.Context, resolvedBaseURL, method, path string, body any, out any) error {
	_, err := c.doTagged(ctx, resolvedBaseURL, method, path, body, "", out)
	return err
}

func (c *glClient) doGetTagged(ctx context.Context, resolvedBaseURL, path, tag string, out any) error {
	_, err := c.doTagged(ctx, resolvedBaseURL, http.MethodGet, path, nil, tag, out)
	return err
}

func (c *glClient) doWithHeaders(ctx context.Context, resolvedBaseURL, method, path string, body any, out any) (http.Header, error) {
	return c.doTagged(ctx, resolvedBaseURL, method, path, body, "", out)
}

func (c *glClient) doTagged(ctx context.Context, resolvedBaseURL, method, path string, body any, tag string, out any) (http.Header, error) {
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
	reqURL := c.requestBase(resolvedBaseURL) + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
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
		return nil, fmt.Errorf("GitLab API %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev {
		if out == nil || len(bytes.TrimSpace(prev.Body)) == 0 {
			return prev.Headers, nil
		}
		if err := json.Unmarshal(prev.Body, out); err != nil {
			return prev.Headers, fmt.Errorf("decode cached GitLab API %s %s: %w", method, path, err)
		}
		return prev.Headers, nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBytes))
	if err != nil {
		return nil, fmt.Errorf("read GitLab API response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, &glHTTPError{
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
		return resp.Header, fmt.Errorf("decode GitLab API %s %s: %w", method, path, err)
	}
	return resp.Header, nil
}

type glUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

type glProject struct {
	ID                int64  `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	Visibility        string `json:"visibility"`
	Archived          bool   `json:"archived"`
	Namespace         struct {
		FullPath string `json:"full_path"`
	} `json:"namespace"`
}

type glPipeline struct {
	ID        int64   `json:"id"`
	IID       int64   `json:"iid"`
	Name      string  `json:"name"`
	Source    string  `json:"source"`
	Ref       string  `json:"ref"`
	SHA       string  `json:"sha"`
	Status    string  `json:"status"`
	WebURL    string  `json:"web_url"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
	StartedAt string  `json:"started_at"`
	Duration  float64 `json:"duration"`
	User      *glUser `json:"user"`
}

// glTitled is a referenced object known by its title, such as a milestone.
type glTitled struct {
	Title string `json:"title"`
}

type glMR struct {
	ID           int64       `json:"id"`
	IID          int         `json:"iid"`
	Title        string      `json:"title"`
	Description  string      `json:"description"`
	State        string      `json:"state"`
	Draft        bool        `json:"draft"`
	WorkInProg   bool        `json:"work_in_progress"`
	SourceBranch string      `json:"source_branch"`
	TargetBranch string      `json:"target_branch"`
	WebURL       string      `json:"web_url"`
	CreatedAt    string      `json:"created_at"`
	UpdatedAt    string      `json:"updated_at"`
	MergedAt     *string     `json:"merged_at"`
	Author       glUser      `json:"author"`
	Reviewers    []glUser    `json:"reviewers"`
	Assignees    []glUser    `json:"assignees"`
	Labels       []string    `json:"labels"`
	Milestone    *glTitled   `json:"milestone"`
	HeadPipeline *glPipeline `json:"head_pipeline"`
	Approved     *bool       `json:"approved"`
	ApprovedBy   []struct {
		User glUser `json:"user"`
	} `json:"approved_by"`
	References struct {
		Full string `json:"full"`
	} `json:"references"`
}

type glApprovals struct {
	Approved          bool `json:"approved"`
	ApprovalsRequired int  `json:"approvals_required"`
	ApprovalsLeft     int  `json:"approvals_left"`
	ApprovedBy        []struct {
		User glUser `json:"user"`
	} `json:"approved_by"`
}

type glNotePosition struct {
	NewPath string `json:"new_path"`
	OldPath string `json:"old_path"`
	NewLine *int   `json:"new_line"`
	OldLine *int   `json:"old_line"`
}

type glNote struct {
	ID         int64           `json:"id"`
	Body       string          `json:"body"`
	Author     glUser          `json:"author"`
	CreatedAt  string          `json:"created_at"`
	System     bool            `json:"system"`
	Resolvable bool            `json:"resolvable"`
	Resolved   bool            `json:"resolved"`
	Position   *glNotePosition `json:"position"`
}

type glDiscussion struct {
	ID    string   `json:"id"`
	Notes []glNote `json:"notes"`
}

type glDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	DeletedFile bool   `json:"deleted_file"`
}

type glJob struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Stage        string   `json:"stage"`
	Status       string   `json:"status"`
	AllowFailure bool     `json:"allow_failure"`
	Duration     float64  `json:"duration"`
	WebURL       string   `json:"web_url"`
	StartedAt    string   `json:"started_at"`
	FinishedAt   string   `json:"finished_at"`
	Needs        []string `json:"needs"`
}

func (c *glClient) Viewer(ctx context.Context, baseURL string) (*glUser, error) {
	c.mu.Lock()
	cached := c.viewer
	c.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	var user glUser
	if err := c.do(ctx, baseURL, http.MethodGet, "/api/v4/user", nil, &user); err != nil {
		return nil, err
	}
	if user.Username == "" {
		return nil, fmt.Errorf("GitLab API /api/v4/user returned empty username")
	}
	c.mu.Lock()
	c.viewer = &user
	c.mu.Unlock()
	return &user, nil
}

func hasNextLink(linkHeader string) bool {
	for _, part := range strings.Split(linkHeader, ",") {
		if strings.Contains(part, `rel="next"`) {
			return true
		}
	}
	return false
}

func (c *glClient) ListMembershipProjects(ctx context.Context, baseURL string, limit int) ([]glProject, bool, error) {
	if limit <= 0 {
		limit = sdk.MaxOptions
	}
	const perPage = 100
	const maxPages = 20

	seen := make(map[string]bool)
	out := make([]glProject, 0, min(limit, perPage))
	for page := 1; page <= maxPages; page++ {
		path := fmt.Sprintf("/api/v4/projects?membership=true&order_by=last_activity_at&sort=desc&per_page=%d&page=%d", perPage, page)
		var batch []glProject
		headers, err := c.doWithHeaders(ctx, baseURL, http.MethodGet, path, nil, &batch)
		if err != nil {
			return nil, false, err
		}
		for _, proj := range batch {
			name := strings.TrimSpace(proj.PathWithNamespace)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			if len(out) >= limit {
				return out, true, nil
			}
			seen[key] = true
			proj.PathWithNamespace = name
			out = append(out, proj)
		}
		nextPage := strings.TrimSpace(headers.Get("X-Next-Page"))
		link := headers.Get("Link")
		more := nextPage != "" || hasNextLink(link) || (nextPage == "" && link == "" && len(batch) == perPage)
		if !more {
			return out, false, nil
		}
		if len(out) >= limit {
			return out, true, nil
		}
	}
	return out, true, nil
}

func (c *glClient) GetProject(ctx context.Context, baseURL, projectPath string) (*glProject, error) {
	var out glProject
	path := fmt.Sprintf("/api/v4/projects/%s", encodeProjectID(projectPath))
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type glGQLUsers struct {
	Nodes []struct {
		Username string `json:"username"`
	} `json:"nodes"`
}

func (u glGQLUsers) users() []glUser {
	var out []glUser
	for _, n := range u.Nodes {
		if n.Username != "" {
			out = append(out, glUser{Username: n.Username})
		}
	}
	return out
}

type glGQLMRNode struct {
	IID          string `json:"iid"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	SourceBranch string `json:"sourceBranch"`
	TargetBranch string `json:"targetBranch"`
	WebURL       string `json:"webUrl"`
	UpdatedAt    string `json:"updatedAt"`
	Approved     *bool  `json:"approved"`
	Project      *struct {
		FullPath string `json:"fullPath"`
	} `json:"project"`
	Author *struct {
		Username string `json:"username"`
	} `json:"author"`
	Reviewers  glGQLUsers `json:"reviewers"`
	ApprovedBy glGQLUsers `json:"approvedBy"`
	Assignees  glGQLUsers `json:"assignees"`
	Labels     struct {
		Nodes []glTitled `json:"nodes"`
	} `json:"labels"`
	Milestone    *glTitled `json:"milestone"`
	HeadPipeline *struct {
		Status string `json:"status"`
	} `json:"headPipeline"`
}

// mrCardFields are the merge request fields a list row and the chip read.
const mrCardFields = `
		iid
		title
		state
		draft
		sourceBranch
		targetBranch
		webUrl
		updatedAt
		approved
		project { fullPath }
		author { username }
		reviewers { nodes { username } }
		approvedBy { nodes { username } }
		headPipeline { status }`

// mrFilterFields are the fields only filter tokens read; the snapshot of the
// chip and the default view goes without them.
const mrFilterFields = `
		assignees { nodes { username } }
		labels { nodes { title } }
		milestone { title }`

func mrFragment(filterFields bool) string {
	fields := mrCardFields
	if filterFields {
		fields += mrFilterFields
	}
	return "\n\tfragment mrFields on MergeRequest {" + fields + "\n\t}"
}

// FetchGlobalMRs loads the authenticated user and their authored and
// review-requested open merge requests (including approvedBy) in one GraphQL call.
func (c *glClient) FetchGlobalMRs(ctx context.Context, baseURL string) (string, []glMR, error) {
	query := `query {
		currentUser {
			username
			name
			authoredMergeRequests(state: opened, sort: UPDATED_DESC, first: 50) {
				nodes { ...mrFields }
			}
			reviewRequestedMergeRequests(state: opened, sort: UPDATED_DESC, first: 50) {
				nodes { ...mrFields }
			}
		}
	}` + mrFragment(false)
	var res struct {
		Data struct {
			CurrentUser *struct {
				Username              string `json:"username"`
				Name                  string `json:"name"`
				AuthoredMergeRequests struct {
					Nodes []glGQLMRNode `json:"nodes"`
				} `json:"authoredMergeRequests"`
				ReviewRequestedMergeRequests struct {
					Nodes []glGQLMRNode `json:"nodes"`
				} `json:"reviewRequestedMergeRequests"`
			} `json:"currentUser"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.do(ctx, baseURL, http.MethodPost, "/api/graphql", map[string]any{"query": query}, &res); err != nil {
		return "", nil, err
	}
	if len(res.Errors) > 0 {
		return "", nil, fmt.Errorf("GitLab GraphQL error: %s", res.Errors[0].Message)
	}
	cu := res.Data.CurrentUser
	if cu == nil || cu.Username == "" {
		return "", nil, fmt.Errorf("GitLab GraphQL /api/graphql returned empty currentUser")
	}
	c.mu.Lock()
	c.viewer = &glUser{Username: cu.Username, Name: cu.Name}
	c.mu.Unlock()

	return cu.Username, mergeMRNodes(
		mrNodes{nodes: cu.AuthoredMergeRequests.Nodes},
		mrNodes{nodes: cu.ReviewRequestedMergeRequests.Nodes, reviewer: cu.Username},
	), nil
}

// mrNodes is one merge request connection. reviewer, when set, is the user
// the connection lists review requests of: they stay among the reviewers.
type mrNodes struct {
	nodes    []glGQLMRNode
	reviewer string
}

// mergeMRNodes converts connections into merge requests without duplicates.
func mergeMRNodes(conns ...mrNodes) []glMR {
	seen := make(map[string]bool)
	combined := make([]glMR, 0)
	for _, conn := range conns {
		for _, node := range conn.nodes {
			mr, proj, ok := node.toMR(conn.reviewer)
			if !ok {
				continue
			}
			dk := fmt.Sprintf("%s!%d", strings.ToLower(proj), mr.IID)
			if seen[dk] {
				continue
			}
			seen[dk] = true
			combined = append(combined, mr)
		}
	}
	return combined
}

func (n glGQLMRNode) toMR(reviewer string) (glMR, string, bool) {
	iid, err := strconv.Atoi(strings.TrimSpace(n.IID))
	if err != nil || iid <= 0 {
		return glMR{}, "", false
	}
	proj := ""
	if n.Project != nil {
		proj = strings.Trim(strings.TrimSpace(n.Project.FullPath), "/")
	}
	mr := glMR{
		IID:          iid,
		Title:        n.Title,
		State:        strings.ToLower(n.State),
		Draft:        n.Draft,
		SourceBranch: n.SourceBranch,
		TargetBranch: n.TargetBranch,
		WebURL:       n.WebURL,
		UpdatedAt:    n.UpdatedAt,
		Approved:     n.Approved,
	}
	if proj != "" {
		mr.References.Full = fmt.Sprintf("%s!%d", proj, iid)
	} else {
		proj = mrProjectPath(mr)
	}
	if proj == "" {
		return glMR{}, "", false
	}
	if n.Author != nil {
		mr.Author = glUser{Username: n.Author.Username}
	}
	mr.Reviewers = n.Reviewers.users()
	if reviewer != "" && !slices.ContainsFunc(mr.Reviewers, func(u glUser) bool { return strings.EqualFold(u.Username, reviewer) }) {
		mr.Reviewers = append(mr.Reviewers, glUser{Username: reviewer})
	}
	for _, a := range n.ApprovedBy.users() {
		mr.ApprovedBy = append(mr.ApprovedBy, struct {
			User glUser `json:"user"`
		}{User: a})
	}
	mr.Assignees = n.Assignees.users()
	for _, l := range n.Labels.Nodes {
		if l.Title != "" {
			mr.Labels = append(mr.Labels, l.Title)
		}
	}
	if n.Milestone != nil && n.Milestone.Title != "" {
		mr.Milestone = &glTitled{Title: n.Milestone.Title}
	}
	if n.HeadPipeline != nil && n.HeadPipeline.Status != "" {
		mr.HeadPipeline = &glPipeline{Status: strings.ToLower(n.HeadPipeline.Status)}
	}
	return mr, proj, true
}

// mrArg is one mergeRequests filter argument and the variable that carries it.
type mrArg struct {
	name    string
	varType string
	value   any
}

// mrConnection writes one merge requests connection with args, except those
// named in skip: a user's connection fixes its author or its reviewer itself
// and does not take that argument.
func mrConnection(field string, args []mrArg, skip ...string) string {
	var b strings.Builder
	b.WriteString(field)
	b.WriteString("(state: opened, sort: UPDATED_DESC, first: 50")
	for _, a := range args {
		if !slices.Contains(skip, a.name) {
			fmt.Fprintf(&b, ", %s: $%s", a.name, a.name)
		}
	}
	b.WriteString(") { nodes { ...mrFields } }")
	return b.String()
}

func mrArgDefs(args []mrArg, vars map[string]any) []string {
	defs := make([]string, 0, len(args))
	for _, a := range args {
		defs = append(defs, "$"+a.name+": "+a.varType)
		vars[a.name] = a.value
	}
	return defs
}

func mrOperation(defs []string, body string) string {
	head := "query"
	if len(defs) > 0 {
		head += "(" + strings.Join(defs, ", ") + ")"
	}
	return head + " {\n" + body + "\n\t}" + mrFragment(true)
}

type glGQLError struct {
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

// FetchUserMRs loads the open merge requests a user wrote and those awaiting
// their review, narrowed by args, in one GraphQL call. An empty username is
// the token's own user.
func (c *glClient) FetchUserMRs(ctx context.Context, baseURL, username string, args []mrArg) ([]glMR, error) {
	vars := map[string]any{}
	defs := mrArgDefs(args, vars)
	root := "currentUser"
	if username != "" {
		root = "user(username: $who)"
		defs = append([]string{"$who: String!"}, defs...)
		vars["who"] = username
	}
	body := fmt.Sprintf("\t\tu: %s {\n\t\t\tusername\n\t\t\t%s\n\t\t\t%s\n\t\t}", root,
		mrConnection("authoredMergeRequests", args, "authorUsername"),
		mrConnection("reviewRequestedMergeRequests", args, "reviewerUsername", "reviewerWildcardId"))
	type conn struct {
		Nodes []glGQLMRNode `json:"nodes"`
	}
	var res struct {
		Data struct {
			U *struct {
				Username                     string `json:"username"`
				AuthoredMergeRequests        conn   `json:"authoredMergeRequests"`
				ReviewRequestedMergeRequests conn   `json:"reviewRequestedMergeRequests"`
			} `json:"u"`
		} `json:"data"`
		Errors []glGQLError `json:"errors"`
	}
	if err := c.do(ctx, baseURL, http.MethodPost, "/api/graphql", map[string]any{"query": mrOperation(defs, body), "variables": vars}, &res); err != nil {
		return nil, err
	}
	if len(res.Errors) > 0 {
		return nil, fmt.Errorf("GitLab GraphQL error: %s", res.Errors[0].Message)
	}
	u := res.Data.U
	if u == nil {
		// No such user: nothing involves them.
		return []glMR{}, nil
	}
	return mergeMRNodes(
		mrNodes{nodes: u.AuthoredMergeRequests.Nodes},
		mrNodes{nodes: u.ReviewRequestedMergeRequests.Nodes, reviewer: u.Username},
	), nil
}

// mrProjectsPerRequest caps the projects of one merge request query. GitLab
// limits a query's complexity to 250; by its rules (a field adds 1, a
// connection of 50 adds half of what it holds) one project's open merge
// requests with the fields of a filtered row score about 75.
const mrProjectsPerRequest = 3

// FetchProjectMRs loads the open merge requests of projects narrowed by args,
// mrProjectsPerRequest projects per GraphQL call. A project that fails is
// left out; every project failing is an error.
func (c *glClient) FetchProjectMRs(ctx context.Context, baseURL string, projects []string, args []mrArg) ([]glMR, error) {
	batches := slices.Collect(slices.Chunk(projects, mrProjectsPerRequest))
	outcomes, err := sdk.FetchIsolated(batches, maxProjectConcurrency, func(batch []string) ([]glMR, error) {
		return c.fetchProjectBatch(ctx, baseURL, batch, args)
	}, func(batch []string) string { return strings.Join(batch, ", ") })
	if err != nil {
		return nil, err
	}
	out := make([]glMR, 0)
	for _, o := range outcomes {
		out = append(out, o.Value...)
	}
	return out, nil
}

func (c *glClient) fetchProjectBatch(ctx context.Context, baseURL string, batch []string, args []mrArg) ([]glMR, error) {
	vars := map[string]any{}
	defs := make([]string, 0, len(batch)+len(args))
	aliases := make(map[string]bool, len(batch))
	lines := make([]string, 0, len(batch))
	conn := mrConnection("mergeRequests", args)
	for i, proj := range batch {
		alias := fmt.Sprintf("p%d", i)
		aliases[alias] = true
		defs = append(defs, "$"+alias+": ID!")
		vars[alias] = proj
		lines = append(lines, fmt.Sprintf("\t\t%s: project(fullPath: $%s) { %s }", alias, alias, conn))
	}
	defs = append(defs, mrArgDefs(args, vars)...)
	var res struct {
		Data map[string]*struct {
			MergeRequests struct {
				Nodes []glGQLMRNode `json:"nodes"`
			} `json:"mergeRequests"`
		} `json:"data"`
		Errors []glGQLError `json:"errors"`
	}
	if err := c.do(ctx, baseURL, http.MethodPost, "/api/graphql", map[string]any{"query": mrOperation(defs, strings.Join(lines, "\n")), "variables": vars}, &res); err != nil {
		return nil, err
	}
	for _, e := range res.Errors {
		if len(e.Path) > 0 {
			if alias, ok := e.Path[0].(string); ok && aliases[alias] {
				continue
			}
		}
		return nil, fmt.Errorf("GitLab GraphQL error: %s", e.Message)
	}
	conns := make([]mrNodes, 0, len(batch))
	for i := range batch {
		if p := res.Data[fmt.Sprintf("p%d", i)]; p != nil {
			conns = append(conns, mrNodes{nodes: p.MergeRequests.Nodes})
		}
	}
	if len(conns) == 0 {
		return nil, fmt.Errorf("projects unavailable: %s", strings.Join(batch, ", "))
	}
	return mergeMRNodes(conns...), nil
}

func (c *glClient) ListMergeRequests(ctx context.Context, baseURL, projectPath, state string, perPage int) ([]glMR, error) {
	if perPage <= 0 {
		perPage = 50
	}
	q := url.Values{}
	q.Set("state", state)
	q.Set("order_by", "updated_at")
	q.Set("sort", "desc")
	q.Set("per_page", fmt.Sprintf("%d", perPage))
	var out []glMR
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests?%s", encodeProjectID(projectPath), q.Encode())
	if err := c.doGetTagged(ctx, baseURL, path, projectPath, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// projectRefPaths are the reference lists behind filter suggestions, first
// page each: members who can be named, labels, active milestones, branches.
var projectRefPaths = map[string]string{
	"members":    "members/all?per_page=100",
	"labels":     "labels?per_page=100",
	"milestones": "milestones?state=active&per_page=100",
	"branches":   "repository/branches?per_page=100",
}

// ListProjectRefs returns one reference list of a project as options: a
// member by username with their name, the rest by name or title.
func (c *glClient) ListProjectRefs(ctx context.Context, baseURL, projectPath, kind string) ([]sdk.Option, error) {
	path := fmt.Sprintf("/api/v4/projects/%s/%s", encodeProjectID(projectPath), projectRefPaths[kind])
	var items []struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Title    string `json:"title"`
	}
	if err := c.doGetTagged(ctx, baseURL, path, projectPath, &items); err != nil {
		return nil, err
	}
	out := make([]sdk.Option, 0, len(items))
	for _, it := range items {
		switch name := strings.TrimSpace(cmp.Or(it.Name, it.Title)); {
		case it.Username != "":
			out = append(out, sdk.Option{Value: it.Username, Label: cmp.Or(name, it.Username), Hint: "@" + it.Username})
		case name != "":
			out = append(out, sdk.Option{Value: name, Label: name})
		}
	}
	return out, nil
}

func (c *glClient) GetMergeRequest(ctx context.Context, baseURL, projectPath string, iid int) (*glMR, error) {
	var out glMR
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d", encodeProjectID(projectPath), iid)
	if err := c.doGetTagged(ctx, baseURL, path, projectPath, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *glClient) GetMRApprovals(ctx context.Context, baseURL, projectPath string, iid int) (*glApprovals, error) {
	var out glApprovals
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/approvals", encodeProjectID(projectPath), iid)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *glClient) ListMRDiscussions(ctx context.Context, baseURL, projectPath string, iid int) ([]glDiscussion, error) {
	var out []glDiscussion
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/discussions?per_page=100", encodeProjectID(projectPath), iid)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *glClient) ListMRDiffs(ctx context.Context, baseURL, projectPath string, iid int) ([]glDiff, error) {
	var out []glDiff
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/diffs?per_page=100", encodeProjectID(projectPath), iid)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// pipelineQuery is what the pipelines list filters on at GitLab; an empty
// field does not filter.
type pipelineQuery struct {
	Ref      string
	Status   string
	Source   string
	Username string
}

func (pq pipelineQuery) key() string {
	return strings.Join([]string{pq.Ref, pq.Status, pq.Source, pq.Username}, "|")
}

func (c *glClient) ListPipelines(ctx context.Context, baseURL, projectPath string, pq pipelineQuery, perPage int) ([]glPipeline, error) {
	if perPage <= 0 {
		perPage = 30
	}
	q := url.Values{}
	q.Set("per_page", fmt.Sprintf("%d", perPage))
	q.Set("order_by", "id")
	q.Set("sort", "desc")
	for key, value := range map[string]string{"ref": pq.Ref, "status": pq.Status, "source": pq.Source, "username": pq.Username} {
		if value != "" {
			q.Set(key, value)
		}
	}
	var out []glPipeline
	path := fmt.Sprintf("/api/v4/projects/%s/pipelines?%s", encodeProjectID(projectPath), q.Encode())
	if err := c.doGetTagged(ctx, baseURL, path, projectPath, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *glClient) ListMRPipelines(ctx context.Context, baseURL, projectPath string, iid int) ([]glPipeline, error) {
	var out []glPipeline
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/pipelines?per_page=20", encodeProjectID(projectPath), iid)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *glClient) GetPipeline(ctx context.Context, baseURL, projectPath string, pipelineID int64) (*glPipeline, error) {
	var out glPipeline
	path := fmt.Sprintf("/api/v4/projects/%s/pipelines/%d", encodeProjectID(projectPath), pipelineID)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *glClient) ListPipelineJobs(ctx context.Context, baseURL, projectPath string, pipelineID int64) ([]glJob, error) {
	var out []glJob
	path := fmt.Sprintf("/api/v4/projects/%s/pipelines/%d/jobs?per_page=100", encodeProjectID(projectPath), pipelineID)
	if err := c.do(ctx, baseURL, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPipelineJobNeeds queries GitLab GraphQL for DAG job needs keyed by job name.
// Failure degrades cleanly to an empty map so REST-only deployments still render stages.
func (c *glClient) GetPipelineJobNeeds(ctx context.Context, baseURL, projectPath string, pipelineIID int64) map[string][]string {
	out := make(map[string][]string)
	if pipelineIID <= 0 {
		return out
	}
	query := `query($fullPath: ID!, $iid: ID!) {
		project(fullPath: $fullPath) {
			pipeline(iid: $iid) {
				jobs(first: 100) {
					nodes {
						name
						needs {
							nodes { name }
						}
					}
				}
			}
		}
	}`
	payload := map[string]any{
		"query": query,
		"variables": map[string]any{
			"fullPath": projectPath,
			"iid":      fmt.Sprintf("%d", pipelineIID),
		},
	}
	var res struct {
		Data struct {
			Project struct {
				Pipeline struct {
					Jobs struct {
						Nodes []struct {
							Name  string `json:"name"`
							Needs struct {
								Nodes []struct {
									Name string `json:"name"`
								} `json:"nodes"`
							} `json:"needs"`
						} `json:"nodes"`
					} `json:"jobs"`
				} `json:"pipeline"`
			} `json:"project"`
		} `json:"data"`
	}
	if err := c.do(ctx, baseURL, http.MethodPost, "/api/graphql", payload, &res); err != nil {
		return out
	}
	for _, j := range res.Data.Project.Pipeline.Jobs.Nodes {
		if j.Name == "" || len(j.Needs.Nodes) == 0 {
			continue
		}
		deps := make([]string, 0, len(j.Needs.Nodes))
		for _, dep := range j.Needs.Nodes {
			if dep.Name != "" {
				deps = append(deps, dep.Name)
			}
		}
		if len(deps) > 0 {
			out[j.Name] = deps
		}
	}
	return out
}

func (c *glClient) ApproveMR(ctx context.Context, baseURL, projectPath string, iid int) error {
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/approve", encodeProjectID(projectPath), iid)
	return c.do(ctx, baseURL, http.MethodPost, path, map[string]any{}, nil)
}

func (c *glClient) UnapproveMR(ctx context.Context, baseURL, projectPath string, iid int) error {
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/unapprove", encodeProjectID(projectPath), iid)
	return c.do(ctx, baseURL, http.MethodPost, path, map[string]any{}, nil)
}

func (c *glClient) CreateMRNote(ctx context.Context, baseURL, projectPath string, iid int, body string) error {
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/notes", encodeProjectID(projectPath), iid)
	return c.do(ctx, baseURL, http.MethodPost, path, map[string]any{"body": body}, nil)
}

func (c *glClient) ReplyMRDiscussion(ctx context.Context, baseURL, projectPath string, iid int, discussionID, body string) error {
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/discussions/%s/notes",
		encodeProjectID(projectPath), iid, url.PathEscape(discussionID))
	return c.do(ctx, baseURL, http.MethodPost, path, map[string]any{"body": body}, nil)
}

func (c *glClient) RetryPipeline(ctx context.Context, baseURL, projectPath string, pipelineID int64) error {
	path := fmt.Sprintf("/api/v4/projects/%s/pipelines/%d/retry", encodeProjectID(projectPath), pipelineID)
	return c.do(ctx, baseURL, http.MethodPost, path, map[string]any{}, nil)
}

func (c *glClient) MergeMR(ctx context.Context, baseURL, projectPath string, iid int, squash, deleteSourceBranch bool, commitMsg string) error {
	payload := map[string]any{}
	if squash {
		payload["squash"] = true
	}
	if deleteSourceBranch {
		payload["should_remove_source_branch"] = true
	}
	if commitMsg != "" {
		payload["merge_commit_message"] = commitMsg
	}
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d/merge", encodeProjectID(projectPath), iid)
	return c.do(ctx, baseURL, http.MethodPut, path, payload, nil)
}

func (c *glClient) CloseMR(ctx context.Context, baseURL, projectPath string, iid int) error {
	path := fmt.Sprintf("/api/v4/projects/%s/merge_requests/%d", encodeProjectID(projectPath), iid)
	return c.do(ctx, baseURL, http.MethodPut, path, map[string]any{"state_event": "close"}, nil)
}
