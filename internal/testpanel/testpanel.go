// Package testpanel stands in for the panel's local listener in the tests
// of the installer.
package testpanel

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Guard is the address of a panel that fails the test on any request. The
// installer reads and writes the map over plain HTTP, past its Machine, and
// its address by default is the listener of a panel that may run where the
// test does: a test that goes to the panel starts a server of its own.
func Guard(t testing.TB) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a test reached the panel without a server of its own: %s %s", r.Method, r.URL.Path)
		http.Error(w, "no panel here", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
