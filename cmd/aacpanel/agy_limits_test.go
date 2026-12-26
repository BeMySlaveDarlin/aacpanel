package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"aacpanel/internal/host"
	"aacpanel/internal/store"
)

// agy's quota passes the service as the collector read it: a contour's row
// keeps it under "gemini" beside its own number, the row of a home of agy
// names the account of the map and its contour and leaves the home's path
// behind, and the rows of the accounts and their sign-ins are found by the
// agent "agy" as claude's and codex's are by theirs.
func TestTheQuotaOfAgyPassesTheService(t *testing.T) {
	list := []store.Profile{{ID: 3, Name: "personal", ConfigDir: "/home/u/.claude"},
		{ID: 9, Name: "lab", Accounts: []store.Account{{ID: 51, Agent: "agy", Name: "gem"}, {ID: 52, Agent: "claude", Name: "gem"}}}}
	const home = "/home/u/.aacpanel/contours/lab/agy/accounts/gem"
	const quota = `"at":100,"ageSec":30,"fiveHour":{"pct":60,"resetsAt":200},"sevenDay":{"pct":25,"resetsAt":300}`
	const withSignIn = `"signIn":"host",` + quota
	payload := `{"at":1,"limits":{"contours":[` +
		`{"profile":"personal","configDir":"/home/u/.claude","fiveHour":{"pct":5},"gemini":{` + withSignIn + `}},` +
		`{"profile":"lab","gemini":{` + withSignIn + `}}],` +
		`"accounts":[{"profile":"lab","agent":"agy","account":"gem","configDir":"` + home + `",` + withSignIn + `}]},` +
		`"signIns":[{"profile":"lab","agent":"agy","account":"gem","signedIn":false,"who":""}]}`

	var snap struct {
		Limits struct {
			Contours []map[string]any `json:"contours"`
			Accounts []map[string]any `json:"accounts"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(limitsByContour([]byte(payload), list), &snap); err != nil {
		t.Fatal(err)
	}
	var window map[string]any
	if err := json.Unmarshal([]byte(`{`+quota+`}`), &window); err != nil {
		t.Fatal(err)
	}
	personal := snap.Limits.Contours[0]
	if personal["contour"] != float64(3) || !reflect.DeepEqual(personal["gemini"], window) {
		t.Errorf("the personal contour's row reads %v", personal)
	}
	if lab := snap.Limits.Contours[1]; lab["profile"] != "lab" || !reflect.DeepEqual(lab["gemini"], window) {
		t.Errorf("the row of a contour with homes of agy alone reads %v", lab)
	}
	row := snap.Limits.Accounts[0]
	if row["accountId"] != float64(51) || row["contour"] != float64(9) || row["configDir"] != nil {
		t.Errorf("the row of the home of agy reads %v, meant account 51 of contour 9 with no path", row)
	}

	s := &Server{host: host.NewReader(snapshotWith(t, payload))}
	name := accountName{"lab", "agy", "gem"}
	var limits map[string]any
	if err := json.Unmarshal(s.accountLimits()[name], &limits); err != nil || limits["fiveHour"] == nil || limits["configDir"] != nil {
		t.Errorf("the limits of the Gemini account read %v (%v)", limits, err)
	}
	if in, ok := s.accountSignIns()[name]; !ok || in.SignedIn {
		t.Errorf("the sign-in of the Gemini account reads %+v (%v), meant signed out", in, ok)
	}
	if _, ok := s.accountSignIns()[accountName{"lab", "claude", "gem"}]; ok {
		t.Error("the sign-in of agy was taken for claude's account of the same name")
	}
}
