package action

import (
	"context"
	"strings"
	"testing"
)

func TestChildActionsKeepTheCallerAndNeverPermitTools(t *testing.T) {
	const caller = "11111111-1111-4111-8111-111111111111"
	question := &Answer{AskID: "q", Picks: [][]int{{1}}}
	for _, kind := range []Kind{SessionClose, SessionAnswer} {
		request := Request{ID: "parent", Kind: kind, Target: "child", Caller: caller}
		if kind == SessionAnswer {
			request.Answer = question
		}
		if err := request.Validate(); err != nil {
			t.Fatalf("a scoped %s was refused: %v", kind, err)
		}
	}
	if err := (Request{ID: "parent", Kind: SessionPermit, Target: "child", Caller: caller,
		Permit: &Permit{Option: 1, Fingerprint: "p"}}).Validate(); err == nil {
		t.Fatal("a parent can grant a child's permission")
	}
	for _, request := range []Request{
		{Ask: AskOpening, Target: "child"},
		{ID: "parent", Kind: SessionLetter, Target: "parent", ParentQuestion: caller, Conversation: "not-a-conversation", Text: "Question?"},
		{ID: "parent", Kind: SessionLetter, Target: "parent", ParentQuestion: caller, Conversation: caller, From: caller, Text: "Question?"},
	} {
		if err := request.Validate(); err == nil {
			t.Fatalf("an unbound opening or panel letter was accepted: %+v", request)
		}
	}
	if err := (Request{ID: "parent", Kind: SessionLetter, Target: "parent", ParentQuestion: caller,
		Conversation: caller, Text: "Question?"}).Validate(); err != nil {
		t.Fatalf("a panel question letter was refused: %v", err)
	}
}

type openingExecutor struct{}

func (openingExecutor) Execute(context.Context, Request) (string, error) { return "", nil }
func (openingExecutor) Opening(_ context.Context, target, conversation string) (*Opening, error) {
	return &Opening{Name: target, Conversation: conversation, Letters: true}, nil
}

type childCheckExecutor struct {
	openingExecutor
	child string
}

func (c childCheckExecutor) CheckChild(_ context.Context, target, caller string) (string, error) {
	if target != "child" || caller == "" {
		return "", ErrSessionNotFound
	}
	return c.child, nil
}

func TestTheOpeningQueryUsesTheExecutorsOwnershipSource(t *testing.T) {
	server := NewServer("", openingExecutor{}, 0)
	const id = "11111111-1111-4111-8111-111111111111"
	response := server.handle(t.Context(), Request{Ask: AskOpening, Target: "child", Conversation: id})
	if !response.OK || response.Opening == nil || response.Opening.Conversation != id || !response.Opening.Letters {
		t.Fatalf("the opening was not passed on: %+v", response)
	}
}

func TestChildOwnershipCheckProtocol(t *testing.T) {
	const (
		caller = "11111111-1111-4111-8111-111111111111"
		child  = "22222222-2222-4222-8222-222222222222"
	)
	if err := (Request{Ask: AskChild, Target: "child", Caller: caller}).Validate(); err != nil {
		t.Fatalf("valid AskChild refused: %v", err)
	}
	for _, bad := range []Request{
		{Ask: AskChild, Target: "child"},
		{Ask: AskChild, Target: "", Caller: caller},
		{Ask: AskChild, Target: "child", Caller: "not-a-uuid"},
		{Ask: AskChild, Target: "child", Caller: caller, Conversation: child},
		{Ask: AskChild, Kind: SessionConvert, Target: "child", Caller: caller},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("invalid AskChild accepted: %+v", bad)
		}
	}

	// Executor without ChildAsker refuses cleanly.
	noChecker := NewServer("", openingExecutor{}, 0)
	if resp := noChecker.handle(t.Context(), Request{Ask: AskChild, Target: "child", Caller: caller}); resp.OK || !strings.Contains(resp.Error, "child ownership") {
		t.Fatalf("executor without ChildAsker answered: %+v", resp)
	}

	// Executor with ChildAsker returns the child's conversation id.
	withChecker := NewServer("", childCheckExecutor{child: child}, 0)
	if resp := withChecker.handle(t.Context(), Request{Ask: AskChild, Target: "child", Caller: caller}); !resp.OK || resp.Conversation != child {
		t.Fatalf("executor with ChildAsker answered: %+v", resp)
	}
}

func TestHelperReportLettersBindTheThreadAndRecipientWithoutAnotherSender(t *testing.T) {
	const child = "11111111-1111-4111-8111-111111111111"
	const parent = "22222222-2222-4222-8222-222222222222"
	base := Request{ID: "report", Kind: SessionLetter, Target: "parent", Conversation: parent, Text: "A complete report", Report: &HelperReport{Thread: child, Parent: parent}}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Request){
		func(r *Request) { r.Kind = SessionSend },
		func(r *Request) { r.Report = &HelperReport{Thread: "invalid", Parent: parent} },
		func(r *Request) { r.Conversation = child },
		func(r *Request) { r.From = child },
		func(r *Request) { r.FromCodex = &CodexSender{Home: "/srv/home", Dir: "/srv/proj"} },
		func(r *Request) { r.ParentQuestion = child },
		func(r *Request) { r.Caller = child },
	} {
		bad := base
		change(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatalf("an unbound report was accepted: %+v", bad)
		}
	}
}
