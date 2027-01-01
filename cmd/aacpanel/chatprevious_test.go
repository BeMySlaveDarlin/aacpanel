package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aacpanel/internal/store"
)

// The conversation before this one is asked for the way the feed is: by the
// name of a live session, or by the id of a conversation whatever session is
// open under the name.
func TestPreviousConversationIsAddressedAsTheFeedIsPG(t *testing.T) {
	const (
		live   = "567f4d24-cd5f-48fa-bdc1-04c89d203494"
		middle = "667f4d24-cd5f-48fa-bdc1-04c89d203495"
		oldest = "767f4d24-cd5f-48fa-bdc1-04c89d203496"
	)
	srv := &Server{host: hostWith(t, liveSnapshot), db: sharedDB(t), hostName: t.Name()}
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 2, 1, 48, 0, 0, time.UTC)
	if err := srv.db.MoveActs(t.Context(), hostID, oldest, middle, "sentinel", store.SwitchConvert, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.MoveActs(t.Context(), hostID, middle, live, "sentinel", store.SwitchRestart, at); err != nil {
		t.Fatal(err)
	}

	type answer struct {
		Conversation string    `json:"conversation"`
		At           time.Time `json:"at"`
		Reason       string    `json:"reason"`
	}
	ask := func(s *Server, query string) (int, answer) {
		w := httptest.NewRecorder()
		s.apiChatPrevious(w, httptest.NewRequest(http.MethodGet, "/api/chat/previous?"+query, nil))
		var got answer
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, got
	}
	for query, want := range map[string]answer{
		"session=sentinel":                       {middle, at, "restart"},
		"session=sentinel&id=" + live:            {middle, at, "restart"},
		"session=sentinel&id=" + middle:          {oldest, at.Add(-time.Hour), "convert"},
		"session=sentinel&id=" + oldest:          {},
		"session=sentinel&id=" + live + ":a1b2c": {},
	} {
		code, got := ask(srv, query)
		if code != http.StatusOK || got.Conversation != want.Conversation || got.Reason != want.Reason || !got.At.Equal(want.At) {
			t.Errorf("%s = %d %+v, want %+v", query, code, got, want)
		}
	}
	if code, _ := ask(srv, "session=gone"); code != http.StatusNotFound {
		t.Errorf("a name no session has = %d, want 404 as the feed answers", code)
	}
	if code, got := ask(&Server{host: srv.host}, "session=sentinel"); code != http.StatusOK || got != (answer{}) {
		t.Errorf("without a database = %d %+v, want nothing", code, got)
	}
}
