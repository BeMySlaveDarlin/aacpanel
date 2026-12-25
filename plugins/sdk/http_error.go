package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxAPIErrorRunes  = 200
	htmlForbiddenHint = "the service blocked access from this host's address; check the host VPN or proxy"

	// DefaultRetryAfter is used when an HTTP 429 omits or sends an unparseable Retry-After header.
	DefaultRetryAfter = 30 * time.Second
	// MaxRetryAfter caps how long a plugin suppresses requests after HTTP 429.
	MaxRetryAfter = 5 * time.Minute
	// DefaultMaxAPIBytes caps upstream API response bodies read into memory.
	DefaultMaxAPIBytes = 8 << 20
)

// HTTPError describes a non-2xx upstream API response.
type HTTPError struct {
	Service    string
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *HTTPError) Error() string {
	label := e.Service
	if label == "" {
		label = "API"
	}
	return fmt.Sprintf("%s %s %s returned %d: %s", label, e.Method, e.Path, e.StatusCode, e.Message)
}

// HTTPStatusOf reports the status code of an HTTPError wrapped in err.
func HTTPStatusOf(err error) (int, bool) {
	var he *HTTPError
	if !errors.As(err, &he) {
		return 0, false
	}
	return he.StatusCode, true
}

// NewJSONRequest builds an HTTP request carrying Accept: application/json and,
// when body is non-nil, its marshaled JSON payload with Content-Type set.
func NewJSONRequest(ctx context.Context, method, rawURL string, body any) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// JSONCall configures conditional ETag caching and response decoding for DoJSON.
type JSONCall struct {
	Client  *http.Client
	ETags   *ETagStore
	Service string
	Path    string
	Tag     string
	Out     any
}

// DoJSON sends req with conditional ETag handling for GET requests, returns
// response headers alongside any HTTPError, and decodes JSON into call.Out.
// Cache keys use req.URL.Redacted() so embedded credentials never enter ETags.
func DoJSON(req *http.Request, call JSONCall) (http.Header, error) {
	client := call.Client
	if client == nil {
		client = http.DefaultClient
	}
	service := call.Service
	if service == "" {
		service = "API"
	}
	path := call.Path
	if path == "" {
		path = req.URL.RequestURI()
	}
	cacheKey := req.URL.Redacted()

	var prev ETagEntry
	hasPrev := false
	if req.Method == http.MethodGet && call.ETags != nil {
		prev, hasPrev = call.ETags.Get(cacheKey)
		if hasPrev && prev.ETag != "" {
			req.Header.Set("If-None-Match", prev.ETag)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s %s: %w", service, req.Method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev {
		if call.Out == nil || len(bytes.TrimSpace(prev.Body)) == 0 {
			return prev.Headers, nil
		}
		if err := json.Unmarshal(prev.Body, call.Out); err != nil {
			return prev.Headers, fmt.Errorf("decode cached %s %s %s: %w", service, req.Method, path, err)
		}
		return prev.Headers, nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, DefaultMaxAPIBytes))
	if err != nil {
		return nil, fmt.Errorf("read %s response: %w", service, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, &HTTPError{
			Service:    service,
			Method:     req.Method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Message:    APIErrorMessage(resp.StatusCode, resp.Header.Get("Content-Type"), respBody),
		}
	}
	if req.Method == http.MethodGet && call.ETags != nil {
		if etag := resp.Header.Get("ETag"); etag != "" {
			call.ETags.Put(cacheKey, etag, respBody, resp.Header, call.Tag)
		}
	}
	if call.Out == nil || len(bytes.TrimSpace(respBody)) == 0 {
		return resp.Header, nil
	}
	if err := json.Unmarshal(respBody, call.Out); err != nil {
		return resp.Header, fmt.Errorf("decode %s %s %s: %w", service, req.Method, path, err)
	}
	return resp.Header, nil
}

// RateLimitError marks an upstream HTTP 429 or an active Retry-After cooldown.
type RateLimitError struct {
	Service    string
	Path       string
	Until      time.Time
	RetryAfter time.Duration
	Suppressed bool
}

func (e *RateLimitError) Error() string {
	wait := int(e.RetryAfter.Round(time.Second).Seconds())
	if wait < 1 {
		wait = 1
	}
	label := e.Service
	if label == "" {
		label = "API"
	}
	if e.Suppressed {
		return fmt.Sprintf("%s rate limit cooldown active for %s (%ds remaining)", label, e.Path, wait)
	}
	return fmt.Sprintf("%s %s returned 429 Too Many Requests (retry after %ds)", label, e.Path, wait)
}

// IsRateLimited reports whether err wraps a RateLimitError.
func IsRateLimited(err error) (*RateLimitError, bool) {
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		return nil, false
	}
	return rl, true
}

// ParseRetryAfter parses an HTTP Retry-After delta-seconds or HTTP-date value,
// falling back to DefaultRetryAfter and clamping to MaxRetryAfter.
func ParseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultRetryAfter
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return DefaultRetryAfter
		}
		d := time.Duration(secs) * time.Second
		if d > MaxRetryAfter {
			return MaxRetryAfter
		}
		return d
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d < time.Second {
			return time.Second
		}
		if d > MaxRetryAfter {
			return MaxRetryAfter
		}
		return d
	}
	return DefaultRetryAfter
}

// RateLimitCooldown suppresses upstream requests until an HTTP 429 Retry-After window expires.
type RateLimitCooldown struct {
	mu    sync.Mutex
	until time.Time
}

// Check returns a suppressed RateLimitError if now precedes the active cooldown.
func (c *RateLimitCooldown) Check(now time.Time, service, path string) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	until := c.until
	c.mu.Unlock()
	if !now.Before(until) {
		return nil
	}
	return &RateLimitError{
		Service:    service,
		Path:       path,
		Until:      until,
		RetryAfter: until.Sub(now),
		Suppressed: true,
	}
}

// Record extends the active cooldown from an HTTP 429 Retry-After header and returns its error.
func (c *RateLimitCooldown) Record(now time.Time, retryAfterHeader, service, path string) *RateLimitError {
	wait := ParseRetryAfter(retryAfterHeader, now)
	nextUntil := now.Add(wait)
	if c != nil {
		c.mu.Lock()
		if nextUntil.After(c.until) {
			c.until = nextUntil
		} else {
			nextUntil = c.until
		}
		c.mu.Unlock()
	}
	return &RateLimitError{
		Service:    service,
		Path:       path,
		Until:      nextUntil,
		RetryAfter: nextUntil.Sub(now),
	}
}

// NewHTTPClient creates an HTTP client with bounded per-host pooling that drops
// Authorization headers on cross-host redirects.
func NewHTTPClient(timeout time.Duration, maxConnsPerHost int) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if maxConnsPerHost > 0 {
		transport.MaxIdleConnsPerHost = maxConnsPerHost
		transport.MaxConnsPerHost = maxConnsPerHost
	}
	return &http.Client{
		Timeout:   timeout,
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
	}
}

// APIErrorMessage turns an HTTP error response body into a short, valid UTF-8
// message suitable for plugin status cards and logs. JSON error bodies keep
// their extracted text; HTML pages are reduced to title and visible text with a
// host-network hint on 403; plain text is trimmed and cut on rune boundaries.
func APIErrorMessage(statusCode int, contentType string, body []byte) string {
	if msg := extractJSONErrorMessage(body); msg != "" {
		return TruncateRunes(msg, maxAPIErrorRunes)
	}
	if isHTMLResponse(contentType, body) {
		summary := TruncateRunes(extractHTMLSummary(body), maxAPIErrorRunes)
		if statusCode == http.StatusForbidden {
			if summary == "" {
				return htmlForbiddenHint
			}
			return summary + " — " + htmlForbiddenHint
		}
		if summary == "" {
			if text := http.StatusText(statusCode); text != "" {
				return text
			}
			return "unexpected HTML response"
		}
		return summary
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return http.StatusText(statusCode)
	}
	return TruncateRunes(msg, maxAPIErrorRunes)
}

func extractJSONErrorMessage(body []byte) string {
	var apiErr struct {
		Message          any      `json:"message"`
		Error            string   `json:"error"`
		ErrorDescription string   `json:"error_description"`
		ErrorMessages    []string `json:"errorMessages"`
		Errors           any      `json:"errors"`
	}
	if json.Unmarshal(body, &apiErr) != nil {
		return ""
	}
	switch v := apiErr.Message.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	case []any:
		if parts := collectJSONStrings(v); len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	if errMsg := strings.TrimSpace(apiErr.Error); errMsg != "" {
		desc := strings.TrimSpace(apiErr.ErrorDescription)
		if desc != "" && !strings.EqualFold(desc, errMsg) {
			return errMsg + ": " + desc
		}
		return errMsg
	}
	if len(apiErr.ErrorMessages) > 0 {
		parts := make([]string, 0, len(apiErr.ErrorMessages))
		for _, m := range apiErr.ErrorMessages {
			if s := strings.TrimSpace(m); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	switch errs := apiErr.Errors.(type) {
	case []any:
		if parts := collectJSONErrorItems(errs); len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	case map[string]any:
		keys := make([]string, 0, len(errs))
		for k := range errs {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var parts []string
		for _, k := range keys {
			if s, ok := errs[k].(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					parts = append(parts, k+": "+s)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	return ""
}

func collectJSONStrings(items []any) []string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return parts
}

func collectJSONErrorItems(items []any) []string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				parts = append(parts, s)
			}
		case map[string]any:
			if raw, ok := v["message"].(string); ok {
				if s := strings.TrimSpace(raw); s != "" {
					parts = append(parts, s)
				}
			}
		}
	}
	return parts
}

var (
	htmlTitleRE = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title\s*>`)
	htmlDropRE  = regexp.MustCompile(`(?is)<!--.*?-->|<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>|<svg\b[^>]*>.*?</svg\s*>|<template\b[^>]*>.*?</template\s*>`)
	htmlTagRE   = regexp.MustCompile(`(?s)<[^>]*>`)
)

func isHTMLResponse(contentType string, body []byte) bool {
	if mt, _, err := mime.ParseMediaType(contentType); err == nil && (mt == "text/html" || mt == "application/xhtml+xml") {
		return true
	}
	if json.Valid(body) {
		return false
	}
	return strings.HasPrefix(http.DetectContentType(body), "text/html")
}

func extractHTMLSummary(body []byte) string {
	cleaned := htmlDropRE.ReplaceAllString(string(body), " ")
	var title string
	if m := htmlTitleRE.FindStringSubmatch(cleaned); len(m) == 2 {
		title = collapseSpace(html.UnescapeString(htmlTagRE.ReplaceAllString(m[1], " ")))
		cleaned = htmlTitleRE.ReplaceAllString(cleaned, " ")
	}
	visible := collapseSpace(html.UnescapeString(htmlTagRE.ReplaceAllString(cleaned, " ")))

	switch {
	case visible == "":
		return title
	case title == "":
		return visible
	case strings.EqualFold(title, visible):
		return title
	}
	if rest, ok := trimPrefixFold(visible, title); ok {
		rest = strings.TrimLeft(rest, " :-—–·•|/")
		if rest == "" {
			return title
		}
		return title + ": " + rest
	}
	return title + ": " + visible
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func trimPrefixFold(s, prefix string) (string, bool) {
	sr := []rune(s)
	pr := []rune(prefix)
	if len(sr) < len(pr) {
		return s, false
	}
	for i := range pr {
		if unicode.ToLower(sr[i]) != unicode.ToLower(pr[i]) {
			return s, false
		}
	}
	return string(sr[len(pr):]), true
}
