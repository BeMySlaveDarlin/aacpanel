package notify

import (
	"strings"
	"testing"
)

// A drifted home pushes as its own kind, which the person may turn off: the
// push names the account, what came back into shared/ and where the copy
// kept aside lies, and its button quiets the kind.
func TestADriftedHomeOfAnAccountIsAKindOfItsOwn(t *testing.T) {
	m := GuardMessage("work", "one", "/r/contours/work/claude/detached/one", []string{"settings.json"}, []string{"settings.json"})
	if m.Kind != KindAccount || kindOf(m.Tag) != KindAccount {
		t.Errorf("the push is of kind %q, its tag of %q", m.Kind, kindOf(m.Tag))
	}
	for _, want := range []string{"one of work", "back in shared: settings.json", "/r/contours/work/claude/detached/one"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("the push %q does not say %q", m.Body, want)
		}
	}
	if !(Prefs{}).Allows(m) || (Prefs{Off: []string{KindAccount}}).Clean().Allows(m) {
		t.Error("the kind is not the person's to turn off")
	}
	if quiet := quietOf(m.Kind, m.Source); quiet == nil || quiet.What != "off" || quiet.Key != KindAccount {
		t.Errorf("the button of the push is %+v", quiet)
	}
}
