package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

func TestSessionChecklistJournalOmitsStepTextPG(t *testing.T) {
	s, _ := profilesServer(t)
	db := s.db
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "session demo checklist add (1 steps)"})
	s.hostName = "STAND-01"
	s.exec = client
	const secretText = "do not leak this checklist text"

	for _, body := range []string{
		`{"kind":"session.checklist","target":"demo","params":{"op":"add","text":"` + secretText + `"}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"mark","text":"` + secretText + `","was":"pending","status":"active"}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"keep","from":[{"text":"` + secretText + `","status":"pending"}],"items":[{"text":"` + secretText + `","status":"done"}]}}`,
	} {
		w := post(t, s, body)
		if w.Code != http.StatusOK {
			t.Fatalf("POST %s -> %d %s", body, w.Code, w.Body.String())
		}
		<-fake.got
	}

	rows, err := db.Actions(t.Context(), store.ActionsReq{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 3 {
		t.Fatalf("expected 3 journal entries, got %d", len(rows))
	}
	for _, row := range rows {
		raw, _ := json.Marshal(row.Params)
		if strings.Contains(string(raw)+row.Detail, secretText) {
			t.Fatalf("journal leaked step text: params=%s detail=%q", raw, row.Detail)
		}
	}
	for _, bad := range []string{
		`{"kind":"session.checklist","target":"demo","params":{}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"mark","text":"a","was":"pending"}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"keep","from":[],"items":"bad"}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"keep","was":[],"items":[]}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"keep","at":"2026-12-29T10:00:00Z","from":[],"items":[]}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"keep","from":[],"items":[{"text":"a","status":"done","extra":1}]}}`,
		`{"kind":"session.checklist","target":"demo","params":{"op":"unknown"}}`,
	} {
		if w := post(t, s, bad); w.Code != http.StatusBadRequest {
			t.Errorf("bad body %s -> %d, want 400", bad, w.Code)
		}
	}
}
