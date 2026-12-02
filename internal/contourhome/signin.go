package contourhome

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// SignIn tells whether the home of an account of the agent holds a sign-in,
// and who it is where the agent names them beside the sign-in: claude's
// sign-in is the claude.ai one of .credentials.json, and who signed in is the
// e-mail .claude.json keeps of the account; codex's is its auth.json, and
// codex names nobody without reading the tokens, so who is empty. Nothing of
// a token leaves here: the sign-in is read for whether it is there, not for
// what it holds. The collector's python reads the same rule
// (testdata/signin.json).
func SignIn(agent, home string) (signedIn bool, who string) {
	switch agent {
	case "claude":
		var creds struct {
			OAuth *struct {
				Token string `json:"accessToken"`
			} `json:"claudeAiOauth"`
		}
		if !readJSON(filepath.Join(home, ".credentials.json"), &creds) || creds.OAuth == nil || creds.OAuth.Token == "" {
			return false, ""
		}
		var config struct {
			Account *struct {
				Email string `json:"emailAddress"`
			} `json:"oauthAccount"`
		}
		if readJSON(filepath.Join(home, ".claude.json"), &config) && config.Account != nil {
			who = config.Account.Email
		}
		return true, who
	case "codex":
		st, err := os.Stat(filepath.Join(home, "auth.json"))
		return err == nil && st.Mode().IsRegular() && st.Size() > 0, ""
	}
	return false, ""
}

func readJSON(path string, v any) bool {
	raw, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(raw, v) == nil
}
