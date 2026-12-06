package main

import (
	"context"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

// A restart by the cap that stands for want of the token of the session's
// account calls the person by a push, since nothing will start until they
// put one, unless they turned the pushes of accounts off; a restart that
// failed for anything else stays a line of the journal, as it was.
func TestARestartWithoutATokenCallsThePersonPG(t *testing.T) {
	for _, c := range []struct {
		name string
		code string
		off  []string
		push bool
	}{
		{"no token", action.NoToken, nil, true},
		{"no token and the pushes of accounts off", action.NoToken, []string{notify.KindAccount}, false},
		{"any other failure", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _, dir := restartServer(t)
			list, err := srv.db.Profiles(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := srv.db.UpdateProfile(t.Context(), list[0].ID, store.ProfileEdit{LaunchSet: map[string]any{"autoRestart": true}}); err != nil {
				t.Fatal(err)
			}
			client, fake := startFakeExec(t, action.Response{OK: false, Code: c.code,
				Error: "the session did not start: account night of contour work runs on a token and the host keeps none for it"})
			srv.exec = client
			if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{Off: c.off}); err != nil {
				t.Fatal(err)
			}
			queue := &pushStore{taken: make(chan time.Time, 16)}
			srv.push = notify.New(queue, "")
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); srv.push.Run(ctx) }()
			t.Cleanup(func() { cancel(); <-done })

			now := time.Now().Truncate(time.Second)
			reminded := now.Add(-5 * time.Minute)
			cycle := store.RestartCycle{Conversation: switchSID, Session: "aacpanel-2", CommandAt: reminded.Add(-time.Minute),
				Commanded: true, RemindedAt: &reminded}
			if err := srv.db.KeepRestartCycle(t.Context(), cycle); err != nil {
				t.Fatal(err)
			}
			row := restartSession{LiveSession: host.LiveSession{Name: cycle.Session, SessionID: switchSID, CWD: dir}, Status: "busy"}
			restartSnapshot(t, srv, row, now)
			if err := srv.restartOnce(t.Context(), now); err != nil {
				t.Fatal(err)
			}
			if req := asked(t, fake, action.SessionRestart); req.Conversation != switchSID {
				t.Fatalf("the cycle asked %+v", req)
			}
			if c.push {
				taken(t, queue, time.Second, "the push of a session standing without its token")
			} else {
				nothingTaken(t, queue, 200*time.Millisecond, "in the case "+c.name)
			}
		})
	}
}
