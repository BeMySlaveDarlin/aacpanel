package check

import (
	"regexp"
	"strings"
	"testing"
)

// The home session of the host is the one the panel itself lives next to: the
// panel does not close it, just as it does not stop its own container. The
// unified SessionTools list — opened from the conversation header, a desktop
// card or a node of the home graph — leaves Close out entirely for the home
// session, rather than dimming it; the pie of a phone card leaves its slot empty.
const (
	cardFile     = "src/screens/sessions/sessioncard.js"
	controlsFile = "src/screens/sessions/controls.js"
	menuFile     = "src/desktop/sessionmenu.js"
	toolsFile    = "src/screens/chat/sessiontools.js"
)

func TestDesktopHidesCloseForTheHomeSession(t *testing.T) {
	files := srcFiles(t)
	menuSrc := stripComments(files[menuFile])
	if !strings.Contains(menuSrc, "<${SessionTools}") {
		t.Fatalf("%s does not reuse SessionTools — desktop menus diverged", menuFile)
	}
	src := stripComments(files[toolsFile])
	if src == "" {
		t.Fatalf("%s not found — the test looks in the wrong place", toolsFile)
	}
	end := funcBody(t, src, "function EndLine(")
	closeItem := strings.Index(end, `label="Close the session"`)
	if closeItem < 0 || !strings.Contains(end, `run("session.close"`) {
		t.Fatalf("%s: EndLine holds no close — the test guards the wrong place", toolsFile)
	}
	gate := regexp.MustCompile(`!live\.home\s*&&`).FindStringIndex(end)
	if gate == nil {
		t.Fatalf("%s: EndLine offers to close the home session — the panel does not close the main session of the host, just as it does not stop its own container", toolsFile)
	}
	if gate[0] > closeItem {
		t.Errorf("%s: the home check comes after the close item — the item is still drawn, only its handler is gated", toolsFile)
	}
}

// The home session gets the one action the panel does have for it: a restart
// from scratch. SessionTools offers it through the host check; the home
// session offers no close.
func TestHomeSessionRestartsFromScratchOnTheDesktop(t *testing.T) {
	files := srcFiles(t)
	src := stripComments(files[toolsFile])
	if src == "" {
		t.Fatalf("%s not found — the test looks in the wrong place", toolsFile)
	}
	end := funcBody(t, src, "function EndLine(")
	restart := strings.Index(end, `label="Restart the session"`)
	if restart < 0 {
		t.Fatalf("%s: EndLine has no restart", toolsFile)
	}
	item := end[restart:]
	if finish := strings.Index(item, "/>"); finish >= 0 {
		item = item[:finish]
	}
	if !strings.Contains(item, `run("session.restart"`) {
		t.Errorf("%s: the restart of a session does not restart", toolsFile)
	}
	if strings.Contains(item, "!live.home") || strings.Contains(item, `"session.close"`) {
		t.Errorf("%s: the restart of a session is gated by the home check or closes it", toolsFile)
	}
	if !strings.Contains(end, `knows(exec, "session.restart")`) {
		t.Errorf("%s: the restart item does not ask whether the host can do it", toolsFile)
	}

	block := after(files[registryFile], `"session.restart":`)
	if block == "" {
		t.Fatalf("%s: the registry has no session.restart — the menu would press an unknown action", registryFile)
	}
	for _, want := range []string{"danger: true", `ok: "Restart"`, "choice: restartChoice"} {
		if !strings.Contains(block, want) {
			t.Errorf("%s: session.restart does not say %q — the sheet has to name what the person loses and what stays", registryFile, want)
		}
	}
}
