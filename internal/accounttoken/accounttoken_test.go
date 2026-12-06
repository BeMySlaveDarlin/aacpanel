package accounttoken

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fake is shaped like a token and is no token of anybody's.
const fake = "fake-oat-Token_0123456789abcdefABCDEF-xyz"

func stateIn(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

func put(t *testing.T, contour, account, text string) {
	t.Helper()
	if err := os.MkdirAll(Mark(contour, account), 0o700); err != nil {
		t.Fatal(err)
	}
	if text == "" {
		return
	}
	if err := os.WriteFile(Path(contour, account), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRefusesWhatIsNoTokenWithoutQuotingIt(t *testing.T) {
	for _, good := range []string{fake, fake + "==", "fake/oat+Token~0123.456789"} {
		if err := Check(good); err != nil {
			t.Errorf("a token of the shape claude setup-token prints is refused: %v", err)
		}
	}
	for name, bad := range map[string]string{
		"short":          "fake-oat",
		"long":           strings.Repeat("a", maxLen+1),
		"a space inside": "fake-oat Token_0123456789",
		"a quote":        `"` + fake + `"`,
		"two lines":      fake + "\n" + fake,
		"a shell line":   "export CLAUDE_CODE_OAUTH_TOKEN=" + fake,
		"a line of env":  "CLAUDE_CODE_OAUTH_TOKEN=" + fake,
	} {
		err := Check(bad)
		if err == nil {
			t.Errorf("%s: taken for a token", name)
			continue
		}
		if strings.Contains(err.Error(), "Token_0123") || strings.Contains(err.Error(), "fake-oat") {
			t.Errorf("%s: the refusal quotes what it was given: %v", name, err)
		}
	}
}

func TestPrintTellsTokensApartAndGivesNothingBack(t *testing.T) {
	one, again, other := Print(fake), Print(fake), Print(fake+"x")
	if one != again {
		t.Errorf("the same token gives two prints: %s and %s", one, again)
	}
	if one == other {
		t.Errorf("two tokens give one print %s", one)
	}
	if len(one) != 8 || strings.Trim(one, "0123456789abcdef") != "" {
		t.Errorf("the print %q is not eight hex digits", one)
	}
	if strings.Contains(fake, one) {
		t.Errorf("the print %q is a piece of the token", one)
	}
}

func TestOfTellsAMissingTokenFromAnAccountOfItsHome(t *testing.T) {
	stateIn(t)

	if token, on, err := Of("work", "day"); token != "" || on || err != nil {
		t.Errorf("an account without a mark reads (%q, %v, %v): it runs on the sign-in of its home", token, on, err)
	}

	put(t, "work", "night", "")
	if _, on, err := Of("work", "night"); !on || !errors.Is(err, ErrMissing) {
		t.Errorf("a marked account whose token is gone reads (%v, %v): it stands rather than start on its home", on, err)
	}

	put(t, "work", "night", fake+"\n")
	token, on, err := Of("work", "night")
	if token != fake || !on || err != nil {
		t.Errorf("a marked account with its token reads (on %v, err %v, token right %v)", on, err, token == fake)
	}

	put(t, "work", "broken", "not a token at all")
	_, on, err = Of("work", "broken")
	if !on || !errors.Is(err, ErrMissing) {
		t.Errorf("a file holding no token reads (%v, %v): it stands", on, err)
	}
	if err != nil && strings.Contains(err.Error(), "not a token at all") {
		t.Errorf("the refusal quotes the file: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(Mark("work", "flat")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Mark("work", "flat"), []byte(fake), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, on, err := Of("work", "flat"); !on || !errors.Is(err, ErrMissing) {
		t.Errorf("a mark that is no directory reads (%v, %v)", on, err)
	}

	// A mark the host cannot look at is no word that the account is on its
	// home: it stands.
	put(t, "locked", "night", fake)
	closed := filepath.Dir(Mark("locked", "night"))
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	if _, on, err := Of("locked", "night"); !on || !errors.Is(err, ErrMissing) {
		t.Errorf("a mark that cannot be looked at reads (%v, %v)", on, err)
	}

	if _, on, err := Of("../work", "night"); on || err != nil {
		t.Errorf("a contour that is no name reads (%v, %v): no mark is looked up by it", on, err)
	}
}

func TestOfHomeReadsTheNamesOffTheHome(t *testing.T) {
	stateIn(t)
	put(t, "work", "night", fake)
	root := t.TempDir()

	token, on, err := OfHome(filepath.Join(root, "contours", "work", "claude", "accounts", "night"))
	if token != fake || !on || err != nil {
		t.Errorf("the home of a claude account on its token reads (on %v, err %v)", on, err)
	}
	for _, dir := range []string{
		filepath.Join(root, "contours", "work", "codex", "accounts", "night"),
		filepath.Join(root, "contours", "work", "claude"),
		filepath.Join(root, ".claude"),
		"contours/work/claude/accounts/night",
	} {
		if token, on, err := OfHome(dir); token != "" || on || err != nil {
			t.Errorf("%s reads (%v, %v): it is no home of a claude account", dir, on, err)
		}
	}
}
