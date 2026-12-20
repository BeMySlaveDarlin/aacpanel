package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"aacpanel/plugins/sdk"
)

const (
	pluginVersion     = "0.2.0"
	userAgent         = "aacpanel-plugin-yougile/" + pluginVersion
	defaultAPIBase    = "https://ru.yougile.com/api-v2"
	envAPIBase        = "AACP_YOUGILE_API_URL"
	envTaskTTL        = "AACP_YOUGILE_TASK_TTL"
	secretAPIKey      = "api_key"
	maxAPIBytes       = 8 << 20
	pageLimit         = 1000
	maxPages          = 20
	taskListCacheTTL  = 60 * time.Second
	columnsCacheTTL   = 10 * time.Minute
	viewerCacheTTL    = 24 * time.Hour
	metaCacheTTL      = 10 * time.Minute
	defaultRetryAfter = 30 * time.Second
	maxRetryAfter     = 5 * time.Minute
	selfMoveMaxAge    = 24 * time.Hour
	stateFileName     = "state.json"
)

type ygHTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *ygHTTPError) Error() string {
	return fmt.Sprintf("YouGile API %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

type ygRateLimitError struct {
	Path       string
	Until      time.Time
	RetryAfter time.Duration
	Suppressed bool
}

func (e *ygRateLimitError) Error() string {
	wait := int(e.RetryAfter.Round(time.Second).Seconds())
	if wait < 1 {
		wait = 1
	}
	if e.Suppressed {
		return fmt.Sprintf("YouGile API rate limit cooldown active for %s (%ds remaining)", e.Path, wait)
	}
	return fmt.Sprintf("YouGile API %s returned 429 Too Many Requests (retry after %ds)", e.Path, wait)
}

func isRateLimited(err error) (*ygRateLimitError, bool) {
	var rl *ygRateLimitError
	if !errors.As(err, &rl) {
		return nil, false
	}
	return rl, true
}

func httpStatusOf(err error) (int, bool) {
	var he *ygHTTPError
	if !errors.As(err, &he) {
		return 0, false
	}
	return he.StatusCode, true
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultRetryAfter
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return defaultRetryAfter
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d < time.Second {
			return time.Second
		}
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	return defaultRetryAfter
}

func readAPIKey() (string, error) {
	key, err := sdk.ReadSecret(secretAPIKey)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", errors.New("YouGile API key contains invalid control characters")
	}
	return key, nil
}

func hashAPIKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

type ygClient struct {
	http  *http.Client
	etags *sdk.ETagStore
	now   func() time.Time

	mu         sync.Mutex
	retryUntil time.Time
}

func newYGClient() *ygClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 4
	transport.MaxConnsPerHost = 4
	return &ygClient{
		etags: sdk.NewETagStore(),
		now:   time.Now,
		http: &http.Client{
			Timeout:   20 * time.Second,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					req.Header.Del("Authorization")
				}
				return nil
			},
		},
	}
}

func (c *ygClient) apiBase() string {
	if override := strings.TrimRight(strings.TrimSpace(os.Getenv(envAPIBase)), "/"); override != "" {
		return override
	}
	return defaultAPIBase
}

func (c *ygClient) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *ygClient) do(ctx context.Context, method, path string, body any, out any) error {
	return c.doTagged(ctx, method, path, body, "", out)
}

func (c *ygClient) doGetTagged(ctx context.Context, path, tag string, out any) error {
	return c.doTagged(ctx, http.MethodGet, path, nil, tag, out)
}

func (c *ygClient) doTagged(ctx context.Context, method, path string, body any, tag string, out any) error {
	key, err := readAPIKey()
	if err != nil {
		return err
	}
	now := c.clockNow()
	c.mu.Lock()
	until := c.retryUntil
	c.mu.Unlock()
	// Refuse network calls during Retry-After cooldown to protect the shared 50 req/min company quota.
	if now.Before(until) {
		return &ygRateLimitError{
			Path:       path,
			Until:      until,
			RetryAfter: until.Sub(now),
			Suppressed: true,
		}
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	reqURL := c.apiBase() + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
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
		return fmt.Errorf("YouGile API %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev {
		if out == nil || len(bytes.TrimSpace(prev.Body)) == 0 {
			return nil
		}
		if err := json.Unmarshal(prev.Body, out); err != nil {
			return fmt.Errorf("decode cached YouGile API %s %s: %w", method, path, err)
		}
		return nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBytes))
	if err != nil {
		return fmt.Errorf("read YouGile API response: %w", err)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		hitNow := c.clockNow()
		wait := parseRetryAfter(resp.Header.Get("Retry-After"), hitNow)
		nextUntil := hitNow.Add(wait)
		c.mu.Lock()
		if nextUntil.After(c.retryUntil) {
			c.retryUntil = nextUntil
		} else {
			nextUntil = c.retryUntil
		}
		c.mu.Unlock()
		return &ygRateLimitError{
			Path:       path,
			Until:      nextUntil,
			RetryAfter: nextUntil.Sub(hitNow),
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractAPIErrorMessage(respBody)
		return &ygHTTPError{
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
		return fmt.Errorf("decode YouGile API %s %s: %w", method, path, err)
	}
	return nil
}

func extractAPIErrorMessage(respBody []byte) string {
	var apiErr struct {
		Message any    `json:"message"`
		Error   string `json:"error"`
	}
	msg := strings.TrimSpace(string(respBody))
	if json.Unmarshal(respBody, &apiErr) == nil {
		switch v := apiErr.Message.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				msg = strings.TrimSpace(v)
			}
		case []any:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			if len(parts) > 0 {
				msg = strings.Join(parts, "; ")
			}
		default:
			if strings.TrimSpace(apiErr.Error) != "" {
				msg = strings.TrimSpace(apiErr.Error)
			}
		}
	}
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}

type ygPaging struct {
	Count  int  `json:"count"`
	Limit  int  `json:"limit"`
	Offset int  `json:"offset"`
	Next   bool `json:"next"`
}

type ygListResponse[T any] struct {
	Paging  ygPaging `json:"paging"`
	Content []T      `json:"content"`
}

type ygUser struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	RealName string `json:"realName"`
	Status   string `json:"status"`
}

type ygProject struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Deleted bool   `json:"deleted,omitempty"`
}

type ygBoard struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ProjectID string `json:"projectId"`
	Deleted   bool   `json:"deleted,omitempty"`
}

type ygColumn struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	BoardID string `json:"boardId"`
	Color   int    `json:"color,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type ygDeadline struct {
	Deadline  int64 `json:"deadline"`
	StartDate int64 `json:"startDate,omitempty"`
	WithTime  bool  `json:"withTime,omitempty"`
}

type ygChecklistItem struct {
	Title       string `json:"title"`
	IsCompleted bool   `json:"isCompleted"`
}

type ygChecklist struct {
	Title string            `json:"title"`
	Items []ygChecklistItem `json:"items"`
}

type ygTask struct {
	ID                 string            `json:"id"`
	Title              string            `json:"title"`
	ColumnID           string            `json:"columnId,omitempty"`
	Description        string            `json:"description,omitempty"`
	CreatedBy          string            `json:"createdBy,omitempty"`
	Color              string            `json:"color,omitempty"`
	IDTaskCommon       string            `json:"idTaskCommon,omitempty"`
	IDTaskProject      string            `json:"idTaskProject,omitempty"`
	Type               string            `json:"type,omitempty"`
	Timestamp          int64             `json:"timestamp"`
	ArchivedTimestamp  int64             `json:"archivedTimestamp,omitempty"`
	CompletedTimestamp int64             `json:"completedTimestamp,omitempty"`
	Deleted            bool              `json:"deleted,omitempty"`
	Archived           bool              `json:"archived,omitempty"`
	Completed          bool              `json:"completed,omitempty"`
	Subtasks           []string          `json:"subtasks,omitempty"`
	Assigned           []string          `json:"assigned,omitempty"`
	Deadline           *ygDeadline       `json:"deadline,omitempty"`
	Checklists         []ygChecklist     `json:"checklists,omitempty"`
	Stickers           map[string]string `json:"stickers,omitempty"`
}

type ygStringStickerState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type ygStringSticker struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Icon    string                 `json:"icon,omitempty"`
	Deleted bool                   `json:"deleted,omitempty"`
	States  []ygStringStickerState `json:"states,omitempty"`
}

type ygSprintStickerState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Begin   int64  `json:"begin,omitempty"`
	End     int64  `json:"end,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type ygSprintSticker struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Deleted bool                   `json:"deleted,omitempty"`
	States  []ygSprintStickerState `json:"states,omitempty"`
}

type ygChatMessage struct {
	ID            int64  `json:"id"`
	FromUserID    string `json:"fromUserId"`
	Text          string `json:"text"`
	TextHTML      string `json:"textHtml"`
	Label         string `json:"label"`
	EditTimestamp int64  `json:"editTimestamp,omitempty"`
	Deleted       bool   `json:"deleted,omitempty"`
}

func listAll[T any](ctx context.Context, c *ygClient, path string, params url.Values, tag string) ([]T, error) {
	q := url.Values{}
	for k, vals := range params {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	q.Set("limit", strconv.Itoa(pageLimit))
	offset := 0
	var out []T
	for pageIdx := range maxPages {
		if pageIdx > 0 {
			q.Set("offset", strconv.Itoa(offset))
		} else {
			q.Del("offset")
		}
		var resp ygListResponse[T]
		reqPath := path + "?" + q.Encode()
		if err := c.doGetTagged(ctx, reqPath, tag, &resp); err != nil {
			return nil, err
		}
		out = append(out, resp.Content...)
		if !resp.Paging.Next {
			return out, nil
		}
		step := resp.Paging.Limit
		if step <= 0 {
			step = len(resp.Content)
		}
		nextOffset := resp.Paging.Offset + step
		if nextOffset <= offset {
			return nil, fmt.Errorf("YouGile API %s returned non-advancing pagination", path)
		}
		offset = nextOffset
	}
	return out, nil
}

func (c *ygClient) Viewer(ctx context.Context) (*ygUser, error) {
	var user ygUser
	if err := c.doGetTagged(ctx, "/users/me", "meta", &user); err != nil {
		return nil, err
	}
	if strings.TrimSpace(user.ID) == "" {
		return nil, errors.New("YouGile API /users/me returned empty user id")
	}
	return &user, nil
}

func (c *ygClient) ListProjects(ctx context.Context) ([]ygProject, error) {
	items, err := listAll[ygProject](ctx, c, "/projects", nil, "meta")
	if err != nil {
		return nil, err
	}
	out := make([]ygProject, 0, len(items))
	for _, p := range items {
		if !p.Deleted && strings.TrimSpace(p.ID) != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func (c *ygClient) ListBoards(ctx context.Context) ([]ygBoard, error) {
	items, err := listAll[ygBoard](ctx, c, "/boards", nil, "meta")
	if err != nil {
		return nil, err
	}
	out := make([]ygBoard, 0, len(items))
	for _, b := range items {
		if !b.Deleted && strings.TrimSpace(b.ID) != "" {
			out = append(out, b)
		}
	}
	return out, nil
}

func (c *ygClient) ListColumns(ctx context.Context, boardID string) ([]ygColumn, error) {
	items, err := listAll[ygColumn](ctx, c, "/columns", url.Values{"boardId": {boardID}}, "columns")
	if err != nil {
		return nil, err
	}
	out := make([]ygColumn, 0, len(items))
	for _, col := range items {
		if !col.Deleted && strings.TrimSpace(col.ID) != "" {
			out = append(out, col)
		}
	}
	return out, nil
}

// ListAssignedTasks loads the viewer's tasks in a single paginated /task-list query
// rather than issuing one request per column.
func (c *ygClient) ListAssignedTasks(ctx context.Context, userID string) ([]ygTask, error) {
	return listAll[ygTask](ctx, c, "/task-list", url.Values{"assignedTo": {userID}}, "tasks")
}

// ListColumnTasks loads tasks for one visible board column via /task-list?columnId=.
func (c *ygClient) ListColumnTasks(ctx context.Context, columnID string) ([]ygTask, error) {
	return listAll[ygTask](ctx, c, "/task-list", url.Values{"columnId": {columnID}}, "tasks")
}

func (c *ygClient) GetTask(ctx context.Context, taskID string) (*ygTask, error) {
	var task ygTask
	if err := c.doGetTagged(ctx, "/tasks/"+url.PathEscape(taskID), "tasks", &task); err != nil {
		return nil, err
	}
	return &task, nil
}

func (c *ygClient) UpdateTask(ctx context.Context, taskID string, payload map[string]any) error {
	return c.do(ctx, http.MethodPut, "/tasks/"+url.PathEscape(taskID), payload, nil)
}

func (c *ygClient) ListChatMessages(ctx context.Context, taskID string, limit int) ([]ygChatMessage, error) {
	if limit <= 0 {
		limit = 100
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	var resp ygListResponse[ygChatMessage]
	path := "/chats/" + url.PathEscape(taskID) + "/messages?" + q.Encode()
	if err := c.doGetTagged(ctx, path, "tasks", &resp); err != nil {
		return nil, err
	}
	out := make([]ygChatMessage, 0, len(resp.Content))
	for _, msg := range resp.Content {
		if !msg.Deleted {
			out = append(out, msg)
		}
	}
	return out, nil
}

func plainTextToHTML(text string) string {
	escaped := html.EscapeString(text)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	escaped = strings.ReplaceAll(escaped, "\n", "<br>")
	return "<p>" + escaped + "</p>"
}

func (c *ygClient) SendChatMessage(ctx context.Context, taskID, body string) error {
	payload := map[string]any{
		"text":     body,
		"textHtml": plainTextToHTML(body),
		"label":    "Comment",
	}
	return c.do(ctx, http.MethodPost, "/chats/"+url.PathEscape(taskID)+"/messages", payload, nil)
}

func (c *ygClient) ListStringStickers(ctx context.Context, boardID string) ([]ygStringSticker, error) {
	params := url.Values{}
	if boardID != "" {
		params.Set("boardId", boardID)
	}
	items, err := listAll[ygStringSticker](ctx, c, "/string-stickers", params, "meta")
	if err != nil {
		return nil, err
	}
	out := make([]ygStringSticker, 0, len(items))
	for _, s := range items {
		if !s.Deleted && strings.TrimSpace(s.ID) != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func (c *ygClient) ListSprintStickers(ctx context.Context, boardID string) ([]ygSprintSticker, error) {
	params := url.Values{}
	if boardID != "" {
		params.Set("boardId", boardID)
	}
	items, err := listAll[ygSprintSticker](ctx, c, "/sprint-stickers", params, "meta")
	if err != nil {
		return nil, err
	}
	out := make([]ygSprintSticker, 0, len(items))
	for _, s := range items {
		if !s.Deleted && strings.TrimSpace(s.ID) != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func (c *ygClient) ListUsers(ctx context.Context) ([]ygUser, error) {
	return listAll[ygUser](ctx, c, "/users", nil, "meta")
}

type stickerStateMeta struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

type stickerMeta struct {
	Name   string                      `json:"name"`
	States map[string]stickerStateMeta `json:"states,omitempty"`
}

type pollTaskSnap struct {
	ColumnID string `json:"columnId"`
	Key      string `json:"key,omitempty"`
	Title    string `json:"title,omitempty"`
}

type selfMoveSnap struct {
	ColumnID string    `json:"columnId"`
	At       time.Time `json:"at"`
}

type persistedState struct {
	KeyHash    string                  `json:"keyHash,omitempty"`
	Viewer     *ygUser                 `json:"viewer,omitempty"`
	ViewerAt   time.Time               `json:"viewerAt,omitempty"`
	Users      map[string]ygUser       `json:"users,omitempty"`
	UsersAt    time.Time               `json:"usersAt,omitempty"`
	BoardID    string                  `json:"boardId,omitempty"`
	BoardTitle string                  `json:"boardTitle,omitempty"`
	Columns    []ygColumn              `json:"columns,omitempty"`
	ColumnsAt  time.Time               `json:"columnsAt,omitempty"`
	Stickers   map[string]stickerMeta  `json:"stickers,omitempty"`
	StickersAt time.Time               `json:"stickersAt,omitempty"`
	PollInit   bool                    `json:"pollInit,omitempty"`
	PollTasks  map[string]pollTaskSnap `json:"pollTasks,omitempty"`
	SelfMoves  map[string]selfMoveSnap `json:"selfMoves,omitempty"`
}

func stateFilePath() string {
	dir := strings.TrimSpace(os.Getenv(sdk.EnvStateDir))
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, stateFileName)
}

func loadPersistedState() persistedState {
	path := stateFilePath()
	if path == "" {
		return persistedState{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return persistedState{}
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return persistedState{}
	}
	return st
}

func writeFileAtomic(path, tmpPattern string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func savePersistedState(st persistedState) {
	path := stateFilePath()
	if path == "" {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = writeFileAtomic(path, ".state-*.tmp", raw)
}

func ygTimestamp(raw int64) time.Time {
	if raw <= 0 {
		return time.Time{}
	}
	if raw >= 1_000_000_000_000 {
		return time.UnixMilli(raw).UTC()
	}
	return time.Unix(raw, 0).UTC()
}

func validateID(name, raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	if strings.ContainsAny(val, "/\\") {
		return "", fmt.Errorf("invalid %s", name)
	}
	for _, r := range val {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid %s", name)
		}
	}
	return val, nil
}

func buildTaskURL(team, key string) string {
	team = strings.TrimSpace(team)
	key = strings.TrimSpace(key)
	if team == "" || key == "" {
		return ""
	}
	if strings.ContainsAny(team, "/\\# \t\r\n") || strings.ContainsAny(key, "/\\# \t\r\n") {
		return ""
	}
	return "https://yougile.com/team/" + url.PathEscape(team) + "/#" + url.PathEscape(key)
}
