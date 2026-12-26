package request

import (
	"strings"
	"testing"
)

func TestADraftTakesOnlyACardThatIsSafeToPutUp(t *testing.T) {
	const message = "PR is green.\n\n```\ngh pr merge 7 --merge\n```\nThen I watch the rollout."
	step := func(command string) string {
		return `{"verdict":"card","title":" Merge PR 7 ","steps":[{"who":"you","text":"Merge it","command":"` + command + `"},{"who":"agent","text":"Watch the rollout"}]}`
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"a command of the message", step("gh pr merge 7 --merge"), DraftCard},
		{"no command", step(""), DraftCard},
		{"a command the model completed", step("gh pr merge 7 --merge --admin"), DraftAgent},
		{"the agent goes first", `{"verdict":"card","title":"T","steps":[{"who":"agent","text":"Watch"}]}`, DraftAgent},
		{"a command of the agent", `{"verdict":"card","title":"T","steps":[{"who":"you","text":"Look"},{"who":"agent","text":"Merge","command":"gh pr merge 7 --merge"}]}`, DraftAgent},
		{"no steps", `{"verdict":"card","title":"T","steps":[]}`, DraftAgent},
		{"a step too long", `{"verdict":"card","title":"T","steps":[{"who":"you","text":"` + strings.Repeat("a", TextMax+1) + `"}]}`, DraftAgent},
		{"the card stands", `{"verdict":"none","ground":"duplicate"}`, DraftNone},
		{"another session leads", `{"verdict":"none","ground":"led"}`, DraftNone},
		{"nothing is asked now", `{"verdict":"none","ground":"idle"}`, DraftAgent},
		{"no ground", `{"verdict":"none"}`, DraftAgent},
		{"left to the agent", `{"verdict":"agent"}`, DraftAgent},
	} {
		got, err := ParseDraft([]byte(tc.raw), message)
		if err != nil || got.Verdict != tc.want {
			t.Errorf("%s: %+v, %v; want %s", tc.name, got, err, tc.want)
		}
		if (got.Verdict == DraftCard) != (got.Title == "Merge PR 7" && len(got.Steps) == 2) {
			t.Errorf("%s: the card is %+v", tc.name, got)
		}
	}
	for _, raw := range []string{"", "no", `{}`, `{"verdict":"maybe"}`} {
		if got, err := ParseDraft([]byte(raw), message); err == nil {
			t.Errorf("%q passed for a draft: %+v", raw, got)
		}
	}
}
