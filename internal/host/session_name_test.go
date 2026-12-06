package host

import "testing"

func TestLiveCodexSessionIsFoundByTitleAndStableAddress(t *testing.T) {
	r := readerWith(t, `{"sessions":[{"session":"codex-00000001","sessionId":"thread-one","agent":"codex","title":"review"}]}`)
	for _, name := range []string{"review", "codex-00000001"} {
		if got, ok := r.LiveSession(name); !ok || got.SessionID != "thread-one" || got.Name != "codex-00000001" {
			t.Errorf("%s resolved to %+v, %t", name, got, ok)
		}
	}
	for _, rows := range []string{
		`{"session":"codex-00000002","sessionId":"thread-two","agent":"codex","title":"review"}`,
		`{"session":"review","sessionId":"claude-one"}`,
	} {
		r := readerWith(t, `{"sessions":[{"session":"codex-00000001","sessionId":"thread-one","agent":"codex","title":"review"},`+rows+`]}`)
		if got, ok := r.LiveSession("review"); ok {
			t.Errorf("an ambiguous name resolved to %+v", got)
		}
	}
}

func TestLiveAgySessionIsFoundByTitleAndReadsAgyHome(t *testing.T) {
	const home = "/home/u/.aacpanel/contours/work/agy/accounts/g1"
	r := readerWith(t, `{"sessions":[{"session":"agy-00000001","sessionId":"conv-one","agent":"agy","title":"planner","agyHome":"`+home+`"}]}`)
	for _, name := range []string{"planner", "agy-00000001"} {
		got, ok := r.LiveSession(name)
		if !ok || got.SessionID != "conv-one" || got.Name != "agy-00000001" || got.AgyHome != home {
			t.Errorf("%s resolved to %+v, %t", name, got, ok)
		}
	}
}
