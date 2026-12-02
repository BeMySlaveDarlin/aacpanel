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

// namesOf lists the entries a push names, the first few of them.
func namesOf(names []string) string {
	const shown = 5
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}
