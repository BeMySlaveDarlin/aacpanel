package action

import (
	"strings"
	"unicode/utf8"
)

const peerAboutMax = 200

// ValidPeerName reports whether name is a safe external peer identifier.
// Names also appear as directory names under the peers root and as targets in
// send_to_session, so path separators, whitespace, and leading punctuation are
// rejected.
func ValidPeerName(name string) error {
	if name == "" || len(name) > sessionNameMax {
		return badRequest("peer name needs 1 to 64 characters")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isPunct := i > 0 && (c == '-' || c == '_' || c == '.')
		if !isAlphaNum && !isPunct {
			return badRequest("peer name has an invalid character")
		}
	}
	if strings.Contains(name, "..") {
		return badRequest("peer name cannot contain dots in a row")
	}
	switch strings.ToLower(name) {
	case "alarm", "observer", "panel":
		return badRequest("peer name %q is reserved for the panel", name)
	}
	return nil
}

// SafeTarget exposes the action target check for package-external callers.
func SafeTarget(s string) error {
	return safeTarget(s)
}

// SafeText exposes the action text control-character check for package-external
// callers.
func SafeText(s string) error {
	return safeText(s)
}

func validatePeerSender(p *PeerSender) error {
	if p == nil {
		return nil
	}
	if err := ValidPeerName(p.Name); err != nil {
		return err
	}
	if p.About == "" {
		return nil
	}
	if strings.ContainsAny(p.About, "\r\n") {
		return badRequest("peer description must fit on one line")
	}
	if err := safeText(p.About); err != nil {
		return badRequest("peer description has disallowed characters: %v", err)
	}
	if utf8.RuneCountInString(p.About) > peerAboutMax {
		return badRequest("peer description must be at most %d characters", peerAboutMax)
	}
	return nil
}
