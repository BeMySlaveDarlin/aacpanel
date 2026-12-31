package check

import (
	"strings"
	"testing"
)

type permittedRow struct {
	Tool       string `json:"tool"`
	Subject    string `json:"subject"`
	SubjectTag string `json:"subjectTag"`
	Answer     string `json:"answer"`
	Tone       string `json:"tone"`
}

type permittedShot struct {
	Cards []struct {
		Asked   bool           `json:"asked"`
		Label   string         `json:"label"`
		Stamped bool           `json:"stamped"`
		Rows    []permittedRow `json:"rows"`
	} `json:"cards"`
	Buttons int `json:"buttons"`
	Opened  struct {
		Asked   []string `json:"asked"`
		Crosses int      `json:"crosses"`
		Whole   bool     `json:"whole"`
		Chat    string   `json:"chat"`
		Timeout string   `json:"timeout"`
	} `json:"opened"`
	Closed bool `json:"closed"`
}

// A permission answered on the stream leaves nothing in the transcript but the
// call and its result. The feed shows the answer the way it shows an answered
// question: what was asked about, and what the person said.
func TestAnAnsweredPermissionReadsLikeAnAnsweredQuestion(t *testing.T) {
	var got permittedShot
	runFixture(t, "permittedrow.html", &got)

	if len(got.Cards) != 3 {
		t.Fatalf("cards drawn: %+v", got.Cards)
	}
	for i, card := range got.Cards {
		if !card.Asked {
			t.Errorf("card %d is not drawn as an answered question", i)
		}
		if !card.Stamped {
			t.Errorf("card %d does not say when it was answered", i)
		}
	}
	if got.Cards[0].Label != "permission" || got.Cards[1].Label != "permissions" {
		t.Errorf("labels: %q, %q", got.Cards[0].Label, got.Cards[1].Label)
	}

	once := got.Cards[0].Rows
	if len(once) != 1 || once[0].Tool != "Bash" || once[0].Subject != "git push origin main" || once[0].Answer != "Allowed" {
		t.Errorf("a call allowed once reads %+v", once)
	}
	if once[0].SubjectTag != "code" {
		t.Errorf("what the call was about stands in <%s>, not as code", once[0].SubjectTag)
	}

	together := got.Cards[1].Rows
	if len(together) != 2 {
		t.Fatalf("calls answered together: %+v", together)
	}
	if together[0].Answer != "Allowed, not asked again" {
		t.Errorf("an answer for good reads %q", together[0].Answer)
	}
	if together[1].Answer != "Denied" {
		t.Errorf("a refusal reads %q", together[1].Answer)
	}
	if together[0].Tone != "s-ok" || together[1].Tone != "s-crit" {
		t.Errorf("an answer for good takes the tone %q and a refusal %q, want s-ok and s-crit",
			together[0].Tone, together[1].Tone)
	}

	bare := got.Cards[2].Rows
	if len(bare) != 1 || bare[0].Tool != "WebFetch" || bare[0].Subject != "" || bare[0].Answer != "Allowed" {
		t.Errorf("a call known only by its tool reads %+v", bare)
	}

	if got.Buttons != 2 {
		t.Errorf("rows that open their call: %d, want the two whose call has a place", got.Buttons)
	}
	open := got.Opened
	if len(open.Asked) != 1 || !strings.Contains(open.Asked[0], "pos=150&i=1") {
		t.Errorf("the second of two calls made together was read as %q", open.Asked)
	}
	if open.Crosses != 1 {
		t.Errorf("a call opened alone has %d close buttons, want the one of its sheet", open.Crosses)
	}
	if !open.Whole {
		t.Error("the command does not stand as it was written, line by line")
	}
	if open.Chat != "1234567890123456789" || open.Timeout != "5000" {
		t.Errorf("numbers of the call read %q and %q", open.Chat, open.Timeout)
	}
	if !got.Closed {
		t.Error("a back from a call opened alone leads to a list of that one call, or leaves the page open")
	}
}
