package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// cardPrefix names what the turn hook leaves for the stamp: the requests the
// panel put into the feed from the session's own words. The turn has ended and
// must not go on for it, so the session is told with its next prompt; without
// the word it would put the same step before the person again.
const cardPrefix = "card-"

func cardPath(dir, conversation string) string {
	return filepath.Join(dir, cardPrefix+conversation+".state")
}

func leaveCard(dir, conversation, id, title string) {
	if dir == "" || filepath.Base(conversation) != conversation {
		return
	}
	f, err := os.OpenFile(cardPath(dir, conversation), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "Request:  the panel put your ask into the feed as “%s” (%s): do not post it again. Report your steps of it with request {id, step, outcome}; withdraw it with {id, withdraw: true} if it is wrong.\n", strings.Join(strings.Fields(title), " "), id)
}

// takeCards reads what was left and takes it away: it is said once.
func takeCards(dir, conversation string) []string {
	if dir == "" || conversation == "" || filepath.Base(conversation) != conversation {
		return nil
	}
	path := cardPath(dir, conversation)
	raw, err := os.ReadFile(path)
	if err != nil || os.Remove(path) != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}
