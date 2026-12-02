package contourhome

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// signInCase is a case of testdata/signin.json, which the collector's python
// reads as well: the one rule of a sign-in in a home, in two languages.
type signInCase struct {
	Name     string            `json:"name"`
	Agent    string            `json:"agent"`
	Files    map[string]string `json:"files"`
	SignedIn bool              `json:"signedIn"`
	Who      string            `json:"who"`
}

// A home is signed in by the sign-in of its agent alone, and names who only
// where the agent keeps it beside the tokens.
func TestASignInIsReadOffTheHome(t *testing.T) {
	raw, err := os.ReadFile("testdata/signin.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []signInCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home := t.TempDir()
			for name, body := range c.Files {
				if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			signedIn, who := SignIn(c.Agent, home)
			if signedIn != c.SignedIn || who != c.Who {
				t.Errorf("signed in %v as %q, want %v as %q", signedIn, who, c.SignedIn, c.Who)
			}
		})
	}
}
