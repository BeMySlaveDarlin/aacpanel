package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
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

func TestDoJSONConditionalETagAndErrors(t *testing.T) {
	var hits, notModified, postSeen atomic.Int64
	var gotContentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/items":
			hits.Add(1)
			if r.Header.Get("If-None-Match") == `"v1"` {
				notModified.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Link", `<https://example.test/items?page=2>; rel="next"`)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"alpha"}`))
		case "/limited":
			w.Header().Set("Retry-After", "42")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"slow down"}`))
		case "/submit":
			postSeen.Add(1)
			gotContentType = r.Header.Get("Content-Type")
			w.Header().Set("ETag", `"post-etag"`)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	etags := NewETagStore()
	cli := NewHTTPClient(5*time.Second, 2)
	type payload struct {
		Name string `json:"name"`
	}

	req1, err := NewJSONRequest(context.Background(), http.MethodGet, srv.URL+"/items", nil)
	if err != nil {
		t.Fatal(err)
	}
	var p1 payload
	h1, err := DoJSON(req1, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/items", Tag: "repo", Out: &p1})
	if err != nil || p1.Name != "alpha" || !strings.Contains(h1.Get("Link"), `rel="next"`) {
		t.Fatalf("first GET failed: p1=%+v link=%q err=%v", p1, h1.Get("Link"), err)
	}

	req2, err := NewJSONRequest(context.Background(), http.MethodGet, srv.URL+"/items", nil)
	if err != nil {
		t.Fatal(err)
	}
	var p2 payload
	h2, err := DoJSON(req2, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/items", Tag: "repo", Out: &p2})
	if err != nil || p2.Name != "alpha" || !strings.Contains(h2.Get("Link"), `rel="next"`) {
		t.Fatalf("304 GET failed: p2=%+v link=%q err=%v", p2, h2.Get("Link"), err)
	}
	if hits.Load() != 2 || notModified.Load() != 1 {
		t.Fatalf("hits=%d notModified=%d, want 2 and 1", hits.Load(), notModified.Load())
	}

	req429, err := NewJSONRequest(context.Background(), http.MethodGet, srv.URL+"/limited", nil)
	if err != nil {
		t.Fatal(err)
	}
	h429, err := DoJSON(req429, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/limited"})
	if code, ok := HTTPStatusOf(err); !ok || code != http.StatusTooManyRequests || h429.Get("Retry-After") != "42" {
		t.Fatalf("429 mismatch: code=%d ok=%v retryAfter=%q err=%v", code, ok, h429.Get("Retry-After"), err)
	}

	reqPost, err := NewJSONRequest(context.Background(), http.MethodPost, srv.URL+"/submit", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DoJSON(reqPost, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/submit"}); err != nil {
		t.Fatalf("POST 204 failed: %v", err)
	}
	if postSeen.Load() != 1 || gotContentType != "application/json" {
		t.Fatalf("POST mismatch: seen=%d ct=%q", postSeen.Load(), gotContentType)
	}
	if _, ok := etags.Get(srv.URL + "/submit"); ok {
		t.Fatal("POST responses must not enter ETagStore")
	}
}

func TestDoJSONSecretNeverLeaks(t *testing.T) {
	const secretToken = "super-secret-bearer-token-99"
	const urlPass = "super-secret-url-pass-88"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/err":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"denied"}`))
		case "/badjson":
			w.Header().Set("ETag", `"bad-v1"`)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{invalid`))
		}
	}))
	defer srv.Close()

	withUserinfo := strings.Replace(srv.URL, "http://", "http://user:"+urlPass+"@", 1)
	etags := NewETagStore()
	cli := NewHTTPClient(5*time.Second, 2)

	checkErr := func(label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error", label)
		}
		if strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), urlPass) {
			t.Fatalf("%s: secret leaked in error: %v", label, err)
		}
	}

	reqErr, _ := NewJSONRequest(context.Background(), http.MethodGet, withUserinfo+"/err", nil)
	reqErr.Header.Set("Authorization", "Bearer "+secretToken)
	_, err := DoJSON(reqErr, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/err"})
	checkErr("non-2xx", err)

	reqBad, _ := NewJSONRequest(context.Background(), http.MethodGet, withUserinfo+"/badjson", nil)
	reqBad.Header.Set("Authorization", "Bearer "+secretToken)
	var dst map[string]any
	_, err = DoJSON(reqBad, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/badjson", Out: &dst})
	checkErr("decode", err)

	closedURL := withUserinfo + "/closed"
	srv.Close()
	reqNet, _ := NewJSONRequest(context.Background(), http.MethodGet, closedURL, nil)
	reqNet.Header.Set("Authorization", "Bearer "+secretToken)
	_, err = DoJSON(reqNet, JSONCall{Client: cli, ETags: etags, Service: "Test API", Path: "/closed"})
	checkErr("transport", err)

	etags.mu.RLock()
	for key := range etags.entries {
		if strings.Contains(key, secretToken) || strings.Contains(key, urlPass) {
			etags.mu.RUnlock()
			t.Fatalf("secret leaked in ETag cache key: %q", key)
		}
	}
	etags.mu.RUnlock()
}

func TestNewHTTPClientStripsAuthAcrossHosts(t *testing.T) {
	var sameAuth, crossAuth, subAuth atomic.Value
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	otherSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	otherSrv.Listener = ln
	otherSrv.Start()
	defer otherSrv.Close()

	var apiSrv *httptest.Server
	apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, apiSrv.URL+"/same-target", http.StatusFound)
		case "/same-target":
			sameAuth.Store(r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusOK)
		case "/cross":
			http.Redirect(w, r, otherSrv.URL+"/login", http.StatusFound)
		case "/sub":
			target := strings.Replace(otherSrv.URL, "localhost", "sub.localhost", 1) + "/login"
			http.Redirect(w, r, target, http.StatusFound)
		}
	}))
	defer apiSrv.Close()

	cli := NewHTTPClient(5*time.Second, 2)
	send := func(path string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, apiSrv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok-123")
		resp, err := cli.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}

	send("/same")
	if got, _ := sameAuth.Load().(string); got != "Bearer tok-123" {
		t.Fatalf("same-host redirect Authorization = %q, want preserved token", got)
	}
	send("/cross")
	if got, _ := crossAuth.Load().(string); got != "" {
		t.Fatalf("cross-host redirect leaked Authorization: %q", got)
	}

	// Verify cross-subdomain stripping directly via CheckRedirect so DNS for sub.localhost is unnecessary.
	orig, _ := http.NewRequest(http.MethodGet, "https://example.test/api", nil)
	orig.Header.Set("Authorization", "Bearer tok-123")
	subReq, _ := http.NewRequest(http.MethodGet, "https://sub.example.test/login", nil)
	subReq.Header.Set("Authorization", "Bearer tok-123")
	if err := cli.CheckRedirect(subReq, []*http.Request{orig}); err != nil {
		t.Fatalf("CheckRedirect cross-subdomain: %v", err)
	}
	subAuth.Store(subReq.Header.Get("Authorization"))
	if got, _ := subAuth.Load().(string); got != "" {
		t.Fatalf("cross-subdomain redirect leaked Authorization: %q", got)
	}
}
