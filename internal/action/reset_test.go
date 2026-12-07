package action

import (
	"context"
	"strings"
	"testing"
)

func TestValidateSessionReset(t *testing.T) {
	const conv = "11111111-2222-4333-8444-555555555555"
	valid := []Request{
		{ID: "r1", Kind: SessionReset, Target: "lab"},
		{ID: "r2", Kind: SessionReset, Target: "lab", Conversation: conv, Text: "Continue from the saved handoff.", AutoRestart: true, Anyway: true},
		{ID: "r3", Kind: SessionReset, Target: "codex-1", Agent: ResumeCodex, Conversation: conv, Clean: true},
		{ID: "r4", Kind: SessionReset, Target: "codex-1", Agent: ResumeCodex, Conversation: conv, Text: strings.Repeat("a", 1200)},
		{ID: "r5", Kind: SessionReset, Target: "gem", Agent: ResumeAgy, Conversation: conv, Text: "Line 1\nLine 2"},
	}
	for _, req := range valid {
		if err := req.Validate(); err != nil {
			t.Errorf("%s: unexpected error: %v", req.ID, err)
		}
	}

	invalid := []struct {
		name string
		req  Request
		want string
	}{
		{"empty target", Request{ID: "i1", Kind: SessionReset}, "target"},
		{"bad conversation", Request{ID: "i2", Kind: SessionReset, Target: "lab", Conversation: "not-a-uuid"}, "uuid"},
		{"leading dash intent", Request{ID: "i3", Kind: SessionReset, Target: "lab", Text: "--resume"}, "dash"},
		{"leading slash intent", Request{ID: "i4", Kind: SessionReset, Target: "lab", Text: "/clear"}, "starts with /"},
		{"control char intent", Request{ID: "i5", Kind: SessionReset, Target: "lab", Text: "hello\x00world"}, "control"},
		{"resume forbidden", Request{ID: "i6", Kind: SessionReset, Target: "lab", Resume: conv}, "takes no conversation id"},
		{"clean with text", Request{ID: "i7", Kind: SessionReset, Target: "lab", Clean: true, Text: "hello"}, "without a message"},
		{"unsupported agent", Request{ID: "i8", Kind: SessionReset, Target: "lab", Agent: "other"}, "codex"},
	}
	for _, tc := range invalid {
		err := tc.req.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

type fakeResetExec struct {
	got       Request
	detail    string
	ownership *OwnerTransfer
	err       error
}

func (f *fakeResetExec) Execute(_ context.Context, req Request) (string, error) {
	return "", nil
}

func (f *fakeResetExec) Restart(_ context.Context, req Request) (string, *OwnerTransfer, error) {
	f.got = req
	return f.detail, f.ownership, f.err
}

func TestServerRoutesResetAndClear(t *testing.T) {
	const oldID = "11111111-2222-4333-8444-555555555555"
	const newID = "66666666-7777-4888-8999-aaaaaaaaaaaa"

	exec := &fakeResetExec{
		detail: "context reset",
		ownership: &OwnerTransfer{
			From:         oldID,
			Conversation: newID,
			Name:         "codex-aaaaaaaa",
		},
	}
	client := serve(t, exec)

	resp, err := client.Do(context.Background(), Request{
		ID:           "reset-1",
		Kind:         SessionReset,
		Target:       "codex-55555555",
		Conversation: oldID,
		Text:         "Continue from handoff",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Detail != "context reset" || resp.Session != "codex-aaaaaaaa" ||
		resp.Ownership == nil || resp.Ownership.From != oldID || resp.Ownership.Conversation != newID {
		t.Fatalf("reset response = %+v", resp)
	}
	if exec.got.Kind != SessionReset || exec.got.Conversation != oldID || exec.got.Text != "Continue from handoff" {
		t.Fatalf("restarter received %+v", exec.got)
	}

	// /clear via SessionCommand also routes through Restarter so OwnerTransfer reaches the service.
	exec.ownership = &OwnerTransfer{From: oldID, Conversation: newID, Name: "lab"}
	exec.detail = "cleared"
	resp, err = client.Do(context.Background(), Request{
		ID:      "clear-1",
		Kind:    SessionCommand,
		Target:  "lab",
		Command: &Command{Name: "clear"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Ownership == nil || resp.Ownership.From != oldID || resp.Ownership.Conversation != newID {
		t.Fatalf("/clear response = %+v", resp)
	}
	if exec.got.Kind != SessionCommand || exec.got.Command == nil || exec.got.Command.Name != "clear" {
		t.Fatalf("restarter received %+v", exec.got)
	}
}
