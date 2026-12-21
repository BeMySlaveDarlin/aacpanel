package sdk

import (
	"bytes"
	"encoding/json"
	"html"
	"mime"
	"net/http"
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

func isHTMLResponse(contentType string, body []byte) bool {
	if mediaType := parseMediaType(contentType); mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		return true
	}
	if json.Valid(body) {
		return false
	}
	trimmed := trimLeadingSpaceAndBOM(body)
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return false
	}
	// Skip leading HTML comments so proxied pages with header comments are still recognized.
	for bytes.HasPrefix(trimmed, []byte("<!--")) {
		end := bytes.Index(trimmed[4:], []byte("-->"))
		if end < 0 {
			return false
		}
		trimmed = trimLeadingSpaceAndBOM(trimmed[4+end+3:])
	}
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return false
	}
	head := trimmed
	if len(head) > 512 {
		head = head[:512]
	}
	lower := strings.ToLower(string(head))
	for _, prefix := range []string{
		"<!doctype html", "<html", "<head", "<body", "<title", "<meta", "<h1", "<center",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func parseMediaType(contentType string) string {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		return strings.ToLower(mt)
	}
	head, _, _ := strings.Cut(ct, ";")
	return strings.ToLower(strings.TrimSpace(head))
}

func trimLeadingSpaceAndBOM(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	return bytes.TrimLeftFunc(b, unicode.IsSpace)
}

var (
	skipTagNames = map[string]bool{
		"script":   true,
		"style":    true,
		"svg":      true,
		"template": true,
	}
	blockTagNames = map[string]bool{
		"p": true, "div": true, "br": true, "hr": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"li": true, "ul": true, "ol": true, "tr": true, "td": true, "th": true,
		"section": true, "article": true, "header": true, "footer": true,
		"main": true, "aside": true, "nav": true, "center": true, "pre": true,
		"blockquote": true, "dd": true, "dt": true, "figcaption": true, "figure": true, "form": true,
	}
)

func extractHTMLSummary(body []byte) string {
	s := strings.TrimPrefix(string(body), "\uFEFF")
	var titleBuf, bodyBuf strings.Builder
	inTitle := false

	writeText := func(seg string) {
		if inTitle {
			titleBuf.WriteString(seg)
		} else {
			bodyBuf.WriteString(seg)
		}
	}

	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			writeText(s[i:])
			break
		}
		if lt > 0 {
			writeText(s[i : i+lt])
		}
		pos := i + lt
		if strings.HasPrefix(s[pos:], "<!--") {
			end := strings.Index(s[pos+4:], "-->")
			if end < 0 {
				break
			}
			i = pos + 4 + end + 3
			continue
		}
		gt := findTagEnd(s, pos+1)
		if gt < 0 {
			break
		}
		tagContent := strings.TrimSpace(s[pos+1 : gt])
		i = gt + 1
		if tagContent == "" || tagContent[0] == '!' || tagContent[0] == '?' {
			continue
		}
		closing := false
		if tagContent[0] == '/' {
			closing = true
			tagContent = strings.TrimSpace(tagContent[1:])
		}
		nameEnd := 0
		for nameEnd < len(tagContent) {
			ch := tagContent[nameEnd]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '/' {
				break
			}
			nameEnd++
		}
		name := strings.ToLower(tagContent[:nameEnd])
		selfClosing := strings.HasSuffix(tagContent, "/")

		if name == "title" {
			inTitle = !closing && !selfClosing
			continue
		}
		if !closing && !selfClosing && skipTagNames[name] {
			i = skipRawElement(s, i, name)
			continue
		}
		if blockTagNames[name] && !inTitle {
			bodyBuf.WriteByte(' ')
		}
	}

	title := collapseSpace(html.UnescapeString(titleBuf.String()))
	visible := collapseSpace(html.UnescapeString(bodyBuf.String()))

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

func findTagEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '>' {
			return i
		}
	}
	return -1
}

// skipRawElement advances past the closing </name> tag of script/style/svg/template
// so comparison operators inside inline scripts do not confuse tag scanning.
func skipRawElement(s string, start int, name string) int {
	needle := "</" + name
	i := start
	for i < len(s) {
		idx := indexASCIICaseInsensitive(s[i:], needle)
		if idx < 0 {
			return len(s)
		}
		after := i + idx + len(needle)
		if after < len(s) {
			ch := s[after]
			if ch != '>' && ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' && ch != '/' {
				i = after
				continue
			}
		}
		gt := strings.IndexByte(s[after:], '>')
		if gt < 0 {
			return len(s)
		}
		return after + gt + 1
	}
	return len(s)
}

func indexASCIICaseInsensitive(s, lowerNeedle string) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	for i := 0; i+n <= len(s); i++ {
		match := true
		for j := 0; j < n; j++ {
			ch := s[i+j]
			if ch >= 'A' && ch <= 'Z' {
				ch += 'a' - 'A'
			}
			if ch != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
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
