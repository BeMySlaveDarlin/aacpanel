package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"aacpanel/internal/chat"
)

func textReply(body string, cut bool) map[string]any {
	return map[string]any{
		"ok":      true,
		"session": "567f4d24-cd5f-48fa-bdc1-04c89d203494",
		"kind":    "text",
		"text":    body,
		"cut":     cut,
	}
}

func textFor(srv *Server, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	srv.apiChatText(w, httptest.NewRequest(http.MethodGet, "/api/chat/text?"+query, nil))
	return w
}

func TestChatTextRefusesInvalidQueryBeforeReachingCollector(t *testing.T) {
	bad := []string{
		"session=sentinel&role=ai&head=hello",
		"session=sentinel&pos=-1&role=ai&head=hello",
		"session=sentinel&pos=abc&role=ai&head=hello",
		"session=sentinel&pos=10&head=hello",
		"session=sentinel&pos=10&role=note&head=hello",
		"session=sentinel&pos=10&role=tool&head=hello",
		"session=sentinel&pos=10&role=ai&nth=-1&head=hello",
		"session=sentinel&pos=10&role=ai&nth=x&head=hello",
		"session=sentinel&pos=10&role=ai",
		"session=sentinel&pos=10&role=ai&head=",
		"session=sentinel&pos=10&role=ai&head=" + strings.Repeat("a", chat.MaxTextHead+1),
		"session=sentinel&pos=10&role=ai&head=hello&at=" + strings.Repeat("t", 129),
	}
	for _, query := range bad {
		agent := startAgent(t, textReply("whole", false))
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}
		w := textFor(srv, query)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%q: response %d instead of 400: %s", query, w.Code, w.Body.String())
		}
		select {
		case req := <-agent.got:
			t.Errorf("%q reached the collector: %+v", query, req.Text)
		default:
		}
	}
}

func TestChatTextForwardsAddressAndReturnsFullBody(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const agentID = "aaudit-rules-0123456789abcdef"

	t.Run("live session via route", func(t *testing.T) {
		agent := startAgent(t, textReply("hello world and the rest", false))
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}
		mux := srv.routes(srv.localGate())

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
			"/api/chat/text?session=sentinel&pos=4096&role=ai&nth=1&at=2026-10-10T10:00:00Z&head="+url.QueryEscape("hello world"), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("response %d: %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("Cache-Control = %q, want no-cache", got)
		}

		req := <-agent.got
		if req.Session != "567f4d24-cd5f-48fa-bdc1-04c89d203494" || req.Subagent != "" {
			t.Errorf("request went to %q/%q", req.Session, req.Subagent)
		}
		if req.Text == nil || req.Text.Pos != 4096 || req.Text.Role != "ai" || req.Text.Nth != 1 ||
			req.Text.Head != "hello world" || req.Text.At != "2026-10-10T10:00:00Z" {
			t.Errorf("forwarded TextRef = %+v", req.Text)
		}

		var body chat.FullText
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("response did not parse: %v", err)
		}
		if body.Text != "hello world and the rest" || body.Cut {
			t.Errorf("response = %+v", body)
		}
	})

	t.Run("subagent of archived conversation with capped reply", func(t *testing.T) {
		reply := textReply("thought capped", true)
		reply["subagent"] = agentID
		agent := startAgent(t, reply)
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}

		w := textFor(srv, "session=april&id="+url.QueryEscape(id+":"+agentID)+"&pos=128&role=mind&head=thought")
		if w.Code != http.StatusOK {
			t.Fatalf("response %d: %s", w.Code, w.Body.String())
		}
		req := <-agent.got
		if req.Session != id || req.Subagent != agentID {
			t.Errorf("request went to %q/%q", req.Session, req.Subagent)
		}
		var body chat.FullText
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("response did not parse: %v", err)
		}
		if body.Text != "thought capped" || !body.Cut {
			t.Errorf("response = %+v", body)
		}
	})

	t.Run("plan role forwards cleanly", func(t *testing.T) {
		agent := startAgent(t, textReply("## Plan\n\nFull steps", false))
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}

		w := textFor(srv, "session=sentinel&pos=512&role=plan&head="+url.QueryEscape("## Plan"))
		if w.Code != http.StatusOK {
			t.Fatalf("response %d: %s", w.Code, w.Body.String())
		}
		req := <-agent.got
		if req.Text == nil || req.Text.Pos != 512 || req.Text.Role != "plan" || req.Text.Head != "## Plan" {
			t.Errorf("forwarded TextRef = %+v", req.Text)
		}
		var body chat.FullText
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("response did not parse: %v", err)
		}
		if body.Text != "## Plan\n\nFull steps" || body.Cut {
			t.Errorf("response = %+v", body)
		}
	})

	t.Run("bad id is rejected", func(t *testing.T) {
		agent := startAgent(t, textReply("whole", false))
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}
		w := textFor(srv, "session=sentinel&id=..%2Fetc&pos=0&role=me&head=hi")
		if w.Code != http.StatusNotFound {
			t.Errorf("response %d, want 404", w.Code)
		}
		select {
		case req := <-agent.got:
			t.Errorf("bad id reached collector: %+v", req)
		default:
		}
	})
}

func TestChatTextHandlesOldRefusingAndSilentCollector(t *testing.T) {
	t.Run("old collector falling through to feed returns 503", func(t *testing.T) {
		agent := startAgent(t, okReply())
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}
		w := textFor(srv, "session=sentinel&pos=0&role=ai&head=hello")
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "aacpanel-agent") {
			t.Errorf("old collector gave %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("refusal from shifted transcript returns 404 with reason", func(t *testing.T) {
		agent := startAgent(t, map[string]any{
			"ok":    false,
			"error": "the text is no longer at this position — refresh the conversation",
		})
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(agent.path)}
		w := textFor(srv, "session=sentinel&pos=128&role=ai&head=hello")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no longer at this position") {
			t.Errorf("refusal gave %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("silent collector returns 503", func(t *testing.T) {
		srv := &Server{host: hostWith(t, liveSnapshot), chat: chat.New(socketPath(t, "missing.sock"))}
		w := textFor(srv, "session=sentinel&pos=0&role=ai&head=hello")
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "aacpanel-agent") {
			t.Errorf("silent collector gave %d: %s", w.Code, w.Body.String())
		}
	})
}
