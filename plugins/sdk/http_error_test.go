package sdk

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAPIErrorMessageYouGile403HTML(t *testing.T) {
	raw, err := os.ReadFile("testdata/yougile_403.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, ct := range []string{"text/html; charset=utf-8", ""} {
		got := APIErrorMessage(http.StatusForbidden, ct, raw)
		if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
			t.Fatalf("ct=%q produced invalid UTF-8: %q", ct, got)
		}
		for _, bad := range []string{"<", ">", "doctype", "font-family", "console.log", "\n", "  "} {
			if strings.Contains(got, bad) {
				t.Errorf("ct=%q leaked %q in message: %q", ct, bad, got)
			}
		}
		if !strings.Contains(got, "Доступ ограничен") {
			t.Errorf("ct=%q missing title: %q", ct, got)
		}
		if !strings.Contains(got, "Доступ к ресурсу временно ограничен с вашего IP-адреса") {
			t.Errorf("ct=%q missing visible text: %q", ct, got)
		}
		if !strings.Contains(got, "VPN") || !strings.Contains(got, "proxy") {
			t.Errorf("ct=%q missing 403 VPN/proxy hint: %q", ct, got)
		}
		lower := strings.ToLower(got)
		if strings.Contains(lower, "disable vpn") || strings.Contains(lower, "turn off vpn") || strings.Contains(lower, "disable the vpn") {
			t.Errorf("ct=%q must not advise disabling VPN: %q", ct, got)
		}
	}
}

func TestAPIErrorMessageProxy502HTML(t *testing.T) {
	page := []byte(`<html><head><title>502 Bad Gateway</title></head><body><center><h1>502 Bad Gateway</h1></center><hr><center>nginx/1.24.0</center></body></html>`)
	got := APIErrorMessage(http.StatusBadGateway, "text/html", page)
	if got != "502 Bad Gateway: nginx/1.24.0" {
		t.Fatalf("502 summary = %q, want %q", got, "502 Bad Gateway: nginx/1.24.0")
	}

	commented := []byte(`<!-- proxy error --><!doctype html><html><head><title>Error &amp; Notice</title><style>.a{color:red}</style><script>var a=1<2;</script></head><body><p>Upstream   unavailable</p></body></html>`)
	gotCommented := APIErrorMessage(http.StatusBadGateway, "", commented)
	if gotCommented != "Error & Notice: Upstream unavailable" {
		t.Fatalf("commented HTML summary = %q", gotCommented)
	}

	empty := APIErrorMessage(http.StatusBadGateway, "text/html", []byte(`<html><head></head><body><script>x=1</script></body></html>`))
	if empty != "Bad Gateway" {
		t.Fatalf("empty HTML summary = %q, want Bad Gateway", empty)
	}
}

func TestAPIErrorMessageJSONUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		status int
		ct     string
		body   string
		want   string
	}{
		{"404 message", http.StatusNotFound, "application/json", `{"message":"Not Found"}`, "Not Found"},
		{"403 json has no html hint", http.StatusForbidden, "application/json", `{"message":"Resource not accessible"}`, "Resource not accessible"},
		{"400 message array", http.StatusBadRequest, "application/json", `{"message":["a","b"]}`, "a; b"},
		{"401 error field", http.StatusUnauthorized, "application/json", `{"error":"invalid_token"}`, "invalid_token"},
		{"422 errors array", http.StatusUnprocessableEntity, "application/json", `{"errors":[{"message":"bad ref"}]}`, "bad ref"},
		{"400 jira errorMessages", http.StatusBadRequest, "application/json", `{"errorMessages":["Issue does not exist"],"errors":{}}`, "Issue does not exist"},
		{"400 jira errors map", http.StatusBadRequest, "application/json", `{"errorMessages":[],"errors":{"resolution":"is required","comment":"too short"}}`, "comment: too short; resolution: is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := APIErrorMessage(tc.status, tc.ct, []byte(tc.body))
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAPIErrorMessageLongCyrillicTruncatedByRunes(t *testing.T) {
	// Odd ASCII prefix guarantees a 200-byte cut lands mid-UTF-8 rune.
	cyr := "a" + strings.Repeat(string(rune(0x0414)), 250)
	cases := []struct {
		name   string
		status int
		ct     string
		body   string
	}{
		{"plain", http.StatusBadGateway, "text/plain; charset=utf-8", cyr},
		{"json", http.StatusBadRequest, "application/json", `{"message":"` + cyr + `"}`},
		{"html", http.StatusBadGateway, "text/html", `<html><body><p>` + cyr + `</p></body></html>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := APIErrorMessage(tc.status, tc.ct, []byte(tc.body))
			if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
				t.Fatalf("invalid UTF-8 after truncation: %q", got)
			}
			if n := utf8.RuneCountInString(got); n > maxAPIErrorRunes {
				t.Fatalf("rune count = %d, want <= %d", n, maxAPIErrorRunes)
			}
			if !strings.HasSuffix(got, "…") {
				t.Fatalf("expected ellipsis suffix, got %q", got)
			}
		})
	}

	short := ShortErr(errors.New("a" + strings.Repeat(string(rune(0x0414)), 140)))
	if !utf8.ValidString(short) || strings.ContainsRune(short, utf8.RuneError) {
		t.Fatalf("ShortErr produced invalid UTF-8: %q", short)
	}
	if n := utf8.RuneCountInString(short); n > 120 {
		t.Fatalf("ShortErr rune count = %d, want <= 120", n)
	}
	if !strings.HasSuffix(short, "…") {
		t.Fatalf("ShortErr expected ellipsis suffix, got %q", short)
	}
}

func TestRateLimitCooldownAndParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if d := ParseRetryAfter("", now); d != DefaultRetryAfter {
		t.Fatalf("empty Retry-After = %v, want %v", d, DefaultRetryAfter)
	}
	if d := ParseRetryAfter("45", now); d != 45*time.Second {
		t.Fatalf("45 Retry-After = %v, want 45s", d)
	}
	if d := ParseRetryAfter("9999", now); d != MaxRetryAfter {
		t.Fatalf("clamped Retry-After = %v, want %v", d, MaxRetryAfter)
	}
	httpDate := now.Add(20 * time.Second).Format(http.TimeFormat)
	if d := ParseRetryAfter(httpDate, now); d != 20*time.Second {
		t.Fatalf("HTTP-date Retry-After = %v, want 20s", d)
	}

	var cd RateLimitCooldown
	if err := cd.Check(now, "Jira API", "/rest/api/3/search/jql"); err != nil {
		t.Fatalf("unexpected cooldown before 429: %v", err)
	}
	rl := cd.Record(now, "60", "Jira API", "/rest/api/3/search/jql")
	if _, ok := IsRateLimited(rl); !ok || rl.Suppressed {
		t.Fatalf("unexpected recorded error: %+v", rl)
	}
	err := cd.Check(now.Add(10*time.Second), "Jira API", "/rest/api/3/myself")
	if got, ok := IsRateLimited(err); !ok || !got.Suppressed || !strings.Contains(got.Error(), "Jira API") {
		t.Fatalf("expected suppressed rate limit error, got %v", err)
	}
	if err := cd.Check(now.Add(60*time.Second), "Jira API", "/rest/api/3/myself"); err != nil {
		t.Fatalf("cooldown should expire at 60s: %v", err)
	}
}
