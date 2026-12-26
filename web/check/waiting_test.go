package check

import "testing"

// One conversation exercises the form lifecycle on both shells without a
// browser per case. The checks read controls and messages, never dimensions.
func TestMoveFormsOnPhoneAndDesktop(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desktop", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got map[string]bool
			screen.run(t, "waiting.html", &got)
			for _, key := range []string{"toolsHome", "terminal", "outsideDeck", "outsideCard"} {
				if !got[key] {
					t.Errorf("%s: the conversation tools lost their home or action: %+v", key, got)
				}
			}
			for _, key := range []string{"head", "markerKeeps", "next", "inFeed", "sentStays", "runConfirms", "run", "auto", "waitTime", "markers", "noteQuiet", "focus", "clipTap", "replyKeeps", "keepsCurrent", "cantReason", "failureKeeps", "cant", "done", "nextForm", "secretPath", "decline", "quietReply", "fullReply", "oneStep", "steps", "back", "review", "round", "twoWays", "dismissHint", "dismissFirst", "discussion", "dropPress", "order", "closedWins", "panelCard", "detachedReply", "detachedCard", "askHistory", "askReply", "askDetached", "askOneTitle", "askDeclined", "claimOut", "claimAnswered", "claimIncoming", "claimOverdue", "claimClosed", "claimReply", "claimNotMove", "claimCapability", "claimRefused", "claimWithdraw", "claimArchive", "sentAgyLands", "sentClaudeByUse", "permitAgyNext", "permitCodexNext"} {
				if !got[key] {
					t.Errorf("%s: %+v", key, got)
				}
			}
		})
	}
}
