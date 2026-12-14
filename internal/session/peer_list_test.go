package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListingIncludesExternalPeers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/host" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"sessions": [
				{"session":"worker","sessionId":"11111111-1111-4111-8111-111111111111","profile":"work","cwd":"/srv/app","agent":"claude"}
			],
			"peers": [
				{"name":"bot","about":"Mail triage agent"},
				{"name":"worker","about":"Colliding peer name"}
			],
			"sessionsAt": 1700000000
		}`))
	}))
	defer srv.Close()

	h := Host{Panel: srv.URL}
	out, failed := listing(context.Background(), h, "")
	if failed {
		t.Fatalf("listing failed: %s", out)
	}
	if !strings.Contains(out, "- bot — external agent — Mail triage agent") {
		t.Fatalf("missing bot peer in listing:\n%s", out)
	}
	if !strings.Contains(out, "- worker — external agent — Colliding peer name (shares a name with a session; the session takes precedence)") {
		t.Fatalf("missing session-precedence warning for colliding peer in listing:\n%s", out)
	}
}

func TestListingOnlyExternalPeersWithoutSessions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"sessions": [],
			"peers": [{"name":"bot","about":"Only peer"}],
			"sessionsAt": 1700000000
		}`))
	}))
	defer srv.Close()

	h := Host{Panel: srv.URL}
	out, failed := listing(context.Background(), h, "")
	if failed {
		t.Fatalf("listing failed: %s", out)
	}
	if !strings.Contains(out, "- bot — external agent — Only peer") {
		t.Fatalf("expected peer line when zero live sessions exist:\n%s", out)
	}
}
