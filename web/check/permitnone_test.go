package check

import (
	"strings"
	"testing"
)

// An answer has gone to a session's question and the snapshot still says the
// session waits. The executor knows of no request. A session on the stream has
// no screen, so nothing is being asked and the card stays away: sending the
// person to a terminal the session does not have is a lie. A session in tmux
// keeps the card, since a dialog the panel cannot read may stand on its screen.
func TestNoPermissionCardForASessionWithoutAScreen(t *testing.T) {
	var got struct {
		Asked  []string `json:"asked"`
		Stream string   `json:"stream"`
		Tmux   string   `json:"tmux"`
	}
	runFixture(t, "permitnone.html", &got)

	if strings.Join(got.Asked, " ") != "console feed" {
		t.Fatalf("the cards asked the executor about %v, want both sessions", got.Asked)
	}
	if got.Stream != "" {
		t.Errorf("a session on the stream with no request shows the card %q — it sends the person to a terminal "+
			"the session does not have", got.Stream)
	}
	if !strings.Contains(got.Tmux, "only be answered in the terminal") {
		t.Errorf("a session in tmux with no readable request lost its card: %q", got.Tmux)
	}
}
