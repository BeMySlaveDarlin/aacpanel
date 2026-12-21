package sdk

import (
	"encoding/json"
	"html"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode"
)

const (
	maxAPIErrorRunes  = 200
	htmlForbiddenHint = "the service blocked access from this host's address; check the host VPN or proxy"
)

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
		Message          any    `json:"message"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Errors           any    `json:"errors"`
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
	if list, ok := apiErr.Errors.([]any); ok {
		if parts := collectJSONErrorItems(list); len(parts) > 0 {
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
