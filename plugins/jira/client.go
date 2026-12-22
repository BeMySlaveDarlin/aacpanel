package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aacpanel/plugins/sdk"
)

const (
	pluginVersion  = "0.3.0"
	userAgent      = "aacpanel-plugin-jira/" + pluginVersion
	envAPIBase     = "AACP_JIRA_API_URL"
	envIssueTTL    = "AACP_JIRA_ISSUE_TTL"
	secretToken    = "token"
	maxAPIBytes    = 8 << 20
	searchPageSize = 100
	maxSearchTotal = 500
	issueCacheTTL  = 60 * time.Second
	metaCacheTTL   = 10 * time.Minute
	boardPageSize  = 50
	boardMaxPages  = 4
	selfMoveMaxAge = 24 * time.Hour
	stateFileName  = "state.json"

	boardSearchFields = "summary,status,issuetype,priority,assignee,duedate,labels,updated,project"
	issueDetailFields = "summary,description,status,issuetype,priority,assignee,reporter,duedate,labels,comment,updated,created,project"
)

var (
	issueKeyPattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
	projectKeyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)
)

type jiraHTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *jiraHTTPError) Error() string {
	return fmt.Sprintf("Jira API %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

func httpStatusOf(err error) (int, bool) {
	var he *jiraHTTPError
	if !errors.As(err, &he) {
		return 0, false
	}
	return he.StatusCode, true
}

func readToken() (string, error) {
	tok, err := sdk.ReadSecret(secretToken)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(tok, "\r\n") {
		return "", errors.New("Jira API token contains invalid control characters")
	}
	return tok, nil
}

func validateIssueKey(raw string) (string, error) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if !issueKeyPattern.MatchString(key) {
		return "", fmt.Errorf("invalid Jira issue key %q", raw)
	}
	return key, nil
}

func validateProjectKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if !projectKeyPattern.MatchString(key) {
		return "", fmt.Errorf("invalid Jira project key %q", raw)
	}
	return key, nil
}

func validateID(name, raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	for _, r := range val {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("invalid %s", name)
		}
	}
	return val, nil
}

func buildIssueURL(baseURL, issueKey string) string {
	base, _, err := sdk.NormalizeHTTPBaseURL(baseURL)
	if err != nil || issueKey == "" {
		return ""
	}
	return base + "/browse/" + url.PathEscape(issueKey)
}

type jiraClient struct {
	http     *http.Client
	etags    *sdk.ETagStore
	now      func() time.Time
	cooldown sdk.RateLimitCooldown
}

func newJiraClient() *jiraClient {
	return &jiraClient{
		etags: sdk.NewETagStore(),
		now:   time.Now,
		http:  sdk.NewHTTPClient(20*time.Second, 4),
	}
}

func (c *jiraClient) requestBase(configuredBaseURL string) string {
	if override := strings.TrimRight(strings.TrimSpace(os.Getenv(envAPIBase)), "/"); override != "" {
		return override
	}
	return strings.TrimRight(configuredBaseURL, "/")
}

func (c *jiraClient) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *jiraClient) do(ctx context.Context, baseURL, email, method, path string, body any, out any) error {
	return c.doTagged(ctx, baseURL, email, method, path, body, "", out)
}

func (c *jiraClient) doGetTagged(ctx context.Context, baseURL, email, path, tag string, out any) error {
	return c.doTagged(ctx, baseURL, email, http.MethodGet, path, nil, tag, out)
}

func (c *jiraClient) doTagged(ctx context.Context, baseURL, email, method, path string, body any, tag string, out any) error {
	tok, err := readToken()
	if err != nil {
		return err
	}
	if err := c.cooldown.Check(c.clockNow(), "Jira API", path); err != nil {
		return err
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	reqURL := c.requestBase(baseURL) + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return err
	}
	req.SetBasicAuth(email, tok)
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
		return fmt.Errorf("Jira API %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev {
		if out == nil || len(bytes.TrimSpace(prev.Body)) == 0 {
			return nil
		}
		if err := json.Unmarshal(prev.Body, out); err != nil {
			return fmt.Errorf("decode cached Jira API %s %s: %w", method, path, err)
		}
		return nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBytes))
	if err != nil {
		return fmt.Errorf("read Jira API response: %w", err)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		return c.cooldown.Record(c.clockNow(), resp.Header.Get("Retry-After"), "Jira API", path)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := sdk.APIErrorMessage(resp.StatusCode, resp.Header.Get("Content-Type"), respBody)
		return &jiraHTTPError{
			Method:     method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Message:    msg,
		}
	}

	if method == http.MethodGet && c.etags != nil {
		if etag := resp.Header.Get("ETag"); etag != "" {
			c.etags.Put(reqURL, etag, respBody, resp.Header, tag)
		}
	}
	if out == nil || len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode Jira API %s %s: %w", method, path, err)
	}
	return nil
}

type jiraUser struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
	Email       string `json:"emailAddress,omitempty"`
}

type jiraStatusCategory struct {
	ID        int    `json:"id,omitempty"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	ColorName string `json:"colorName,omitempty"`
}

type jiraStatus struct {
	ID             string             `json:"id"`
	Name           string             `json:"name"`
	Description    string             `json:"description,omitempty"`
	StatusCategory jiraStatusCategory `json:"statusCategory"`
}

type jiraProject struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	Style    string `json:"style,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	Deleted  bool   `json:"deleted,omitempty"`
}

type jiraProjectSearchResp struct {
	StartAt    int           `json:"startAt"`
	MaxResults int           `json:"maxResults"`
	Total      int           `json:"total"`
	IsLast     bool          `json:"isLast"`
	Values     []jiraProject `json:"values"`
}

type jiraProjectIssueTypeStatuses struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Statuses []jiraStatus `json:"statuses"`
}

type jiraIssueType struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

type jiraPriority struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

type jiraComment struct {
	ID      string          `json:"id"`
	Author  *jiraUser       `json:"author,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
	Created string          `json:"created,omitempty"`
	Updated string          `json:"updated,omitempty"`
}

type jiraCommentList struct {
	Comments []jiraComment `json:"comments"`
	Total    int           `json:"total,omitempty"`
}

type jiraIssueFields struct {
	Summary     string           `json:"summary"`
	Description json.RawMessage  `json:"description,omitempty"`
	Status      *jiraStatus      `json:"status,omitempty"`
	IssueType   *jiraIssueType   `json:"issuetype,omitempty"`
	Priority    *jiraPriority    `json:"priority,omitempty"`
	Assignee    *jiraUser        `json:"assignee,omitempty"`
	Reporter    *jiraUser        `json:"reporter,omitempty"`
	DueDate     string           `json:"duedate,omitempty"`
	Labels      []string         `json:"labels,omitempty"`
	Comment     *jiraCommentList `json:"comment,omitempty"`
	Project     *jiraProject     `json:"project,omitempty"`
	Created     string           `json:"created,omitempty"`
	Updated     string           `json:"updated,omitempty"`
}

type jiraIssue struct {
	ID     string          `json:"id"`
	Key    string          `json:"key"`
	Fields jiraIssueFields `json:"fields"`
}

type jiraSearchJQLResp struct {
	Issues        []jiraIssue `json:"issues"`
	NextPageToken string      `json:"nextPageToken,omitempty"`
	IsLast        bool        `json:"isLast,omitempty"`
}

type jiraFieldSchema struct {
	Type     string `json:"type"`
	Items    string `json:"items,omitempty"`
	System   string `json:"system,omitempty"`
	Custom   string `json:"custom,omitempty"`
	CustomID int64  `json:"customId,omitempty"`
}

type jiraAllowedValue struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

type jiraTransitionField struct {
	Required        bool               `json:"required"`
	Schema          jiraFieldSchema    `json:"schema"`
	Name            string             `json:"name"`
	Key             string             `json:"key"`
	HasDefaultValue bool               `json:"hasDefaultValue"`
	Operations      []string           `json:"operations,omitempty"`
	AllowedValues   []jiraAllowedValue `json:"allowedValues,omitempty"`
}

type jiraTransition struct {
	ID     string                         `json:"id"`
	Name   string                         `json:"name"`
	To     jiraStatus                     `json:"to"`
	Fields map[string]jiraTransitionField `json:"fields,omitempty"`
}

type jiraTransitionsResp struct {
	Transitions []jiraTransition `json:"transitions"`
}

// jiraBoard is a Jira Software (agile) board; location names the project the
// board lives in.
type jiraBoard struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Location struct {
		ProjectKey string `json:"projectKey,omitempty"`
	} `json:"location"`
}

// jiraBoardColumn is one column of an agile board with the statuses mapped to
// it; a status reference carries only its id.
type jiraBoardColumn struct {
	Name     string       `json:"name"`
	Statuses []jiraStatus `json:"statuses"`
}

type jiraBoardConfig struct {
	ColumnConfig struct {
		Columns []jiraBoardColumn `json:"columns"`
	} `json:"columnConfig"`
}

// SearchJQL runs paginated POST /rest/api/3/search/jql queries using nextPageToken.
// The legacy /rest/api/3/search endpoint is intentionally never called.
func (c *jiraClient) SearchJQL(ctx context.Context, baseURL, email, jql string, fields []string, maxTotal int) ([]jiraIssue, error) {
	if maxTotal <= 0 || maxTotal > maxSearchTotal {
		maxTotal = maxSearchTotal
	}
	var out []jiraIssue
	token := ""
	seenTokens := make(map[string]bool)
	for {
		remaining := maxTotal - len(out)
		if remaining <= 0 {
			return out, nil
		}
		limit := min(searchPageSize, remaining)
		reqBody := map[string]any{
			"jql":        jql,
			"fields":     fields,
			"maxResults": limit,
		}
		if token != "" {
			reqBody["nextPageToken"] = token
		}
		var resp jiraSearchJQLResp
		if err := c.do(ctx, baseURL, email, http.MethodPost, "/rest/api/3/search/jql", reqBody, &resp); err != nil {
			return nil, err
		}
		out = append(out, resp.Issues...)
		if len(out) >= maxTotal {
			return out[:maxTotal], nil
		}
		if resp.IsLast || resp.NextPageToken == "" {
			return out, nil
		}
		if resp.NextPageToken == token || seenTokens[resp.NextPageToken] {
			return nil, errors.New("Jira API /rest/api/3/search/jql returned non-advancing nextPageToken")
		}
		seenTokens[resp.NextPageToken] = true
		token = resp.NextPageToken
	}
}

func (c *jiraClient) Myself(ctx context.Context, baseURL, email string) (*jiraUser, error) {
	var user jiraUser
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/myself", "meta", &user); err != nil {
		return nil, err
	}
	if strings.TrimSpace(user.AccountID) == "" {
		return nil, errors.New("Jira API /rest/api/3/myself returned empty accountId")
	}
	return &user, nil
}

func (c *jiraClient) ListProjects(ctx context.Context, baseURL, email string) ([]jiraProject, error) {
	startAt := 0
	const pageSize = 50
	var out []jiraProject
	for range 20 {
		q := url.Values{
			"maxResults": {strconv.Itoa(pageSize)},
			"startAt":    {strconv.Itoa(startAt)},
		}
		var resp jiraProjectSearchResp
		if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/project/search?"+q.Encode(), "meta", &resp); err != nil {
			return nil, err
		}
		for _, p := range resp.Values {
			if !p.Archived && !p.Deleted && strings.TrimSpace(p.Key) != "" {
				out = append(out, p)
			}
		}
		if resp.IsLast || len(resp.Values) == 0 {
			return out, nil
		}
		next := startAt + len(resp.Values)
		if resp.Total > 0 && next >= resp.Total {
			return out, nil
		}
		if next <= startAt {
			return nil, errors.New("Jira API /rest/api/3/project/search returned non-advancing pagination")
		}
		startAt = next
	}
	return out, nil
}

func (c *jiraClient) ListProjectStatuses(ctx context.Context, baseURL, email, projectKey string) ([]jiraStatus, error) {
	path := "/rest/api/3/project/" + url.PathEscape(projectKey) + "/statuses"
	var groups []jiraProjectIssueTypeStatuses
	if err := c.doGetTagged(ctx, baseURL, email, path, "meta", &groups); err != nil {
		return nil, err
	}
	var out []jiraStatus
	for _, g := range groups {
		out = append(out, g.Statuses...)
	}
	return out, nil
}

func (c *jiraClient) ListAllStatuses(ctx context.Context, baseURL, email string) ([]jiraStatus, error) {
	var out []jiraStatus
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/status", "meta", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// jiraPage is one page of a startAt-paginated list.
type jiraPage[T any] struct {
	StartAt    int  `json:"startAt"`
	MaxResults int  `json:"maxResults"`
	Total      int  `json:"total"`
	IsLast     bool `json:"isLast"`
	Values     []T  `json:"values"`
}

// listPaged reads a startAt-paginated list, at most maxPages pages of pageSize.
// path may carry a query of its own.
func listPaged[T any](ctx context.Context, c *jiraClient, baseURL, email, path string, pageSize, maxPages int) ([]T, error) {
	var out []T
	startAt := 0
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for range maxPages {
		q := url.Values{
			"maxResults": {strconv.Itoa(pageSize)},
			"startAt":    {strconv.Itoa(startAt)},
		}
		var page jiraPage[T]
		if err := c.doGetTagged(ctx, baseURL, email, path+sep+q.Encode(), "meta", &page); err != nil {
			return nil, err
		}
		out = append(out, page.Values...)
		if page.IsLast || len(page.Values) == 0 {
			return out, nil
		}
		startAt += len(page.Values)
		if page.Total > 0 && startAt >= page.Total {
			return out, nil
		}
	}
	return out, nil
}

// SearchAssignableUsers asks Jira for people who can be assigned issues in
// the projects; Jira matches query against names and email addresses itself.
func (c *jiraClient) SearchAssignableUsers(ctx context.Context, baseURL, email string, projectKeys []string, query string) ([]jiraUser, error) {
	q := url.Values{
		"projectKeys": {strings.Join(projectKeys, ",")},
		"maxResults":  {strconv.Itoa(sdk.MaxFilterValues)},
	}
	if query != "" {
		q.Set("query", query)
	}
	var out []jiraUser
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/user/assignable/multiProjectSearch?"+q.Encode(), "meta", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *jiraClient) ListLabels(ctx context.Context, baseURL, email string) ([]string, error) {
	return listPaged[string](ctx, c, baseURL, email, "/rest/api/3/label", 1000, 5)
}

func (c *jiraClient) ListPriorities(ctx context.Context, baseURL, email string) ([]jiraPriority, error) {
	return listPaged[jiraPriority](ctx, c, baseURL, email, "/rest/api/3/priority/search", 100, 5)
}

func (c *jiraClient) ListIssueTypes(ctx context.Context, baseURL, email string) ([]jiraIssueType, error) {
	var out []jiraIssueType
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/issuetype", "meta", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListBoards reads the agile boards relevant to a project, the ones whose
// filter names it, in the order the agile API returns them; an empty
// projectKey reads every board the account can see.
func (c *jiraClient) ListBoards(ctx context.Context, baseURL, email, projectKey string, pageSize, maxPages int) ([]jiraBoard, error) {
	path := "/rest/agile/1.0/board"
	if projectKey != "" {
		path += "?" + url.Values{"projectKeyOrId": {projectKey}}.Encode()
	}
	return listPaged[jiraBoard](ctx, c, baseURL, email, path, pageSize, maxPages)
}

// BoardColumnStatuses reads the status ids an agile board maps to its
// columns: column by column, each column in the order its configuration lists
// them.
func (c *jiraClient) BoardColumnStatuses(ctx context.Context, baseURL, email, boardID string) ([]string, error) {
	var cfg jiraBoardConfig
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/agile/1.0/board/"+url.PathEscape(boardID)+"/configuration", "meta", &cfg); err != nil {
		return nil, err
	}
	var out []string
	for _, col := range cfg.ColumnConfig.Columns {
		for _, st := range col.Statuses {
			if id := strings.TrimSpace(st.ID); id != "" {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func (c *jiraClient) GetIssue(ctx context.Context, baseURL, email, issueKey string) (*jiraIssue, error) {
	q := url.Values{"fields": {issueDetailFields}}
	var issue jiraIssue
	if err := c.doGetTagged(ctx, baseURL, email, "/rest/api/3/issue/"+url.PathEscape(issueKey)+"?"+q.Encode(), "issues", &issue); err != nil {
		return nil, err
	}
	return &issue, nil
}

func (c *jiraClient) GetTransitions(ctx context.Context, baseURL, email, issueKey string, expandFields bool) ([]jiraTransition, error) {
	path := "/rest/api/3/issue/" + url.PathEscape(issueKey) + "/transitions"
	if expandFields {
		path += "?expand=transitions.fields"
	}
	var resp jiraTransitionsResp
	// Transitions are state-dependent and never cached.
	if err := c.do(ctx, baseURL, email, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Transitions, nil
}

func (c *jiraClient) DoTransition(ctx context.Context, baseURL, email, issueKey string, payload map[string]any) error {
	return c.do(ctx, baseURL, email, http.MethodPost, "/rest/api/3/issue/"+url.PathEscape(issueKey)+"/transitions", payload, nil)
}

func (c *jiraClient) AddComment(ctx context.Context, baseURL, email, issueKey, bodyText string) error {
	payload := map[string]any{"body": textToADF(bodyText)}
	return c.do(ctx, baseURL, email, http.MethodPost, "/rest/api/3/issue/"+url.PathEscape(issueKey)+"/comment", payload, nil)
}

type pollIssueSnap struct {
	StatusID   string `json:"statusId"`
	StatusName string `json:"statusName,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type selfMoveSnap struct {
	StatusID string    `json:"statusId"`
	At       time.Time `json:"at"`
}

type persistedState struct {
	CredHash      string                   `json:"credHash,omitempty"`
	Myself        *jiraUser                `json:"myself,omitempty"`
	MyselfAt      time.Time                `json:"myselfAt,omitempty"`
	Projects      []jiraProject            `json:"projects,omitempty"`
	ProjectsAt    time.Time                `json:"projectsAt,omitempty"`
	StatusesScope string                   `json:"statusesScope,omitempty"`
	Statuses      []jiraStatus             `json:"statuses,omitempty"`
	StatusesAt    time.Time                `json:"statusesAt,omitempty"`
	BoardScope    string                   `json:"boardScope,omitempty"`
	BoardStatuses []string                 `json:"boardStatuses,omitempty"`
	BoardAt       time.Time                `json:"boardAt,omitempty"`
	PollInit      bool                     `json:"pollInit,omitempty"`
	PollIssues    map[string]pollIssueSnap `json:"pollIssues,omitempty"`
	SelfMoves     map[string]selfMoveSnap  `json:"selfMoves,omitempty"`
	// People names account ids the filter values tool found, so a filter
	// chip shows a name for someone who has no issue on the board.
	People map[string]string `json:"people,omitempty"`
}

func loadPersistedState() persistedState {
	var st persistedState
	sdk.LoadStateJSON(stateFileName, &st)
	return st
}

func savePersistedState(st persistedState) {
	_ = sdk.SaveStateJSON(stateFileName, st)
}

func formatUnixMillisDate(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}
