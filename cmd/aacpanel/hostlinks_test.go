package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/chat"
	"aacpanel/internal/usage"
)

// The sockets of the host may come up after the service: a reboot starts the
// container from the system docker ahead of the owner's executor and
// collector. Each test links the service with nothing listening, asks, puts a
// listener where the path points, and asks again.

// linkHostFirst links the service while none of the host's sockets is there,
// and gives the path of the one under test.
func linkHostFirst(t *testing.T, key string) (hostLinks, string) {
	t.Helper()
	nowhere := filepath.Join(t.TempDir(), "not-yet")
	for _, k := range []string{"AACP_TERM_SOCKET", "AACP_CHAT_SOCKET", "AACP_REVIEW_SOCKET", "AACP_USAGE_SOCKET"} {
		t.Setenv(k, filepath.Join(nowhere, k))
	}
	path := socketPath(t, "s.sock")
	t.Setenv(key, path)
	return linkHost(), path
}

// answerAt listens at path and answers every request, read to its end, with
// reply.
func answerAt(t *testing.T, path, reply string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("the socket %s did not come up: %v", path, err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.ReadAll(conn)
				_, _ = io.WriteString(conn, reply)
			}()
		}
	}()
}

func TestTerminalComesAliveWhenItsSocketAppears(t *testing.T) {
	links, path := linkHostFirst(t, "AACP_TERM_SOCKET")
	srv := &Server{terms: links.terms}
	mux := srv.routes(srv.localGate())

	status := func() map[string]any {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/term", nil))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("the response is not json: %s", rec.Body.String())
		}
		return out
	}
	const attach = "/api/term/stream?name=aacpanel&cols=80&rows=24"

	if out := status(); out["available"] != false || out["reason"] == "" {
		t.Errorf("with no socket yet the status is %v — the reason is not named", out)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, attach, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a stream with no socket yet answered %d, expected 503", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "unavailable") || strings.Contains(body, "not configured") {
		t.Errorf("a socket that is not there yet is told as %q: a terminal turned off and one not up yet read alike", body)
	}

	// The screen ends at once: the stream says ready, then end, and the
	// handler returns.
	screen, feed := io.Pipe()
	feed.Close()
	serveTerm(t, path, &screenOpener{screen: &fakeScreen{out: screen}})

	if out := status(); out["available"] != true {
		t.Errorf("the socket is up, and the status is still %v", out)
	}
	r := httptest.NewRequest(http.MethodGet, attach, nil)
	r.Header.Set("Accept", "text/event-stream")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("the stream answered %d once the socket is up: %s", rec.Code, rec.Body.String())
	}
	if ev := readEvent(t, bufio.NewReader(rec.Body)); ev.event != "ready" {
		t.Errorf("the socket is up, and the stream began with %q (%s) instead of ready", ev.event, ev.data)
	}
}

func TestChatComesAliveWhenItsSocketAppears(t *testing.T) {
	links, path := linkHostFirst(t, "AACP_CHAT_SOCKET")
	srv := &Server{host: hostWith(t, liveSnapshot), chat: links.chat}
	ask := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.apiChat(w, httptest.NewRequest(http.MethodGet, "/api/chat?session=sentinel", nil))
		return w
	}

	w := ask()
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("the chat with no socket yet answered %d, expected 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), "does not answer") {
		t.Errorf("a socket that is not there yet is told as %q, not as a collector that does not answer", w.Body.String())
	}

	reply, err := json.Marshal(okReply())
	if err != nil {
		t.Fatal(err)
	}
	answerAt(t, path, string(reply))

	if w := ask(); w.Code != http.StatusOK {
		t.Errorf("the socket is up, and the chat answered %d: %s", w.Code, w.Body.String())
	}
}

func TestShelfComesAliveWhenItsSocketAppears(t *testing.T) {
	links, path := linkHostFirst(t, "AACP_REVIEW_SOCKET")
	put := chat.ReviewPut{ID: "lab-20260919-081500", Session: "lab"}

	if !links.shelf.Available() {
		t.Fatal("a shelf whose socket is not there yet is taken for no shelf at all")
	}
	if _, err := links.shelf.Put(context.Background(), put); !errors.Is(err, chat.ErrNoShelf) {
		t.Errorf("a reading with no socket yet got %v, expected the shelf to be unreachable", err)
	}

	const landed = "/var/lib/aacpanel/reviews/lab-20260919-081500.json"
	answerAt(t, path, `{"ok":true,"path":"`+landed+`"}`)

	got, err := links.shelf.Put(context.Background(), put)
	if err != nil {
		t.Fatalf("the socket is up, and the reading was refused: %v", err)
	}
	if got != landed {
		t.Errorf("the reading landed at %q, the shelf said %q", got, landed)
	}
}

func TestUsageComesAliveWhenItsSocketAppears(t *testing.T) {
	links, path := linkHostFirst(t, "AACP_USAGE_SOCKET")

	if !links.usage.Available() {
		t.Fatal("collection whose socket is not there yet is taken for no collection at all")
	}
	_, err := links.usage.Ping(context.Background())
	if err == nil || errors.Is(err, usage.ErrNoAgent) {
		t.Errorf("a ping with no socket yet got %v, expected the agent to be unreachable", err)
	}

	answerAt(t, path, "{\"pong\":true,\"workers\":3}\n{\"end\":true}\n")

	pong, err := links.usage.Ping(context.Background())
	if err != nil {
		t.Fatalf("the socket is up, and the ping failed: %v", err)
	}
	if !pong.OK || pong.Workers != 3 {
		t.Errorf("the agent answered %+v", pong)
	}
}
