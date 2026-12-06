package notify

import (
	"fmt"
	"strings"
)

// GuardMessage says the guard of the homes found the home of an account
// apart from what the accounts of its contour share: the entries that came
// back into shared/, and the copies kept aside in detached, so a write of the
// agent's that lost to another is found there. One push stands per account,
// the later replacing the earlier on the phone.
func GuardMessage(contour, account, detached string, returned, kept []string) Message {
	var said []string
	if len(returned) > 0 {
		said = append(said, "back in shared: "+namesOf(returned))
	}
	if len(kept) > 0 {
		said = append(said, "a copy kept in "+detached+": "+namesOf(kept))
	}
	return Message{
		Title:    "The home of an account drifted apart",
		Body:     fmt.Sprintf("%s of %s — %s", account, contour, strings.Join(said, "; ")),
		Tag:      "account:" + contour + "/" + account,
		Kind:     KindAccount,
		Severity: Info,
	}
}

// TokenMessage says a session the panel was to start again stands where it
// is: the account it starts on runs on its token, and the host has no token of
// it to start on. It starts on nothing else — the sign-in of the account's
// home is another account — so the person puts the token, and the next
// restart goes on. One push stands per session, the later replacing the
// earlier on the phone.
func TokenMessage(session, reason string) Message {
	return Message{
		Title:    "A session stands: no token for its account",
		Body:     fmt.Sprintf("%s was not restarted and runs on as it was: %s", session, reason),
		Tag:      "account:token:" + session,
		Session:  session,
		Kind:     KindAccount,
		Severity: Warning,
	}
}

// namesOf lists the entries a push names, the first few of them.
func namesOf(names []string) string {
	const shown = 5
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}
