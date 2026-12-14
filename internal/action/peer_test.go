package action

import "testing"

func TestValidPeerName(t *testing.T) {
	good := []string{"bot", "mail_1", "repo-sync.v2", "A9"}
	for _, name := range good {
		if err := ValidPeerName(name); err != nil {
			t.Fatalf("ValidPeerName(%q) unexpected error: %v", name, err)
		}
	}
	bad := []string{"", ".", "..", ".hidden", "-dash", "a/b", "a b", "a..b", "alarm", "Observer", "PANEL", "01234567890123456789012345678901234567890123456789012345678901234"}
	for _, name := range bad {
		if err := ValidPeerName(name); err == nil {
			t.Fatalf("ValidPeerName(%q) expected error, got nil", name)
		}
	}
}

func TestValidateFromPeerLetter(t *testing.T) {
	base := func() Request {
		return Request{
			ID:     "11111111-1111-4111-8111-111111111111",
			Kind:   SessionLetter,
			Target: "worker",
			Text:   "Please review the patch.",
			Origin: OriginPeer,
			FromPeer: &PeerSender{
				Name:  "bot",
				About: "Mail triage bridge",
			},
		}
	}

	if err := base().Validate(); err != nil {
		t.Fatalf("valid peer letter rejected: %v", err)
	}

	withClaim := base()
	withClaim.Claim = "abcdef0123456789abcdef0123456789"
	if err := withClaim.Validate(); err != nil {
		t.Fatalf("valid peer claim letter rejected: %v", err)
	}

	badSender := base()
	badSender.From = "22222222-2222-4222-8222-222222222222"
	if err := badSender.Validate(); err == nil {
		t.Fatal("expected rejection when combining From and FromPeer")
	}

	badAbout := base()
	badAbout.FromPeer.About = "line1\nline2"
	if err := badAbout.Validate(); err == nil {
		t.Fatal("expected rejection for multiline About")
	}

	wrongKind := base()
	wrongKind.Kind = SessionRestart
	if err := wrongKind.Validate(); err == nil {
		t.Fatal("expected rejection when FromPeer is attached to non-letter action")
	}

	withMsgID := withClaim
	withMsgID.MessageID = "msg-1"
	if err := withMsgID.Validate(); err == nil {
		t.Fatal("expected rejection when FromPeer carries MessageID")
	}
}
