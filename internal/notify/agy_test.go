package notify

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func agyOn(release string) World {
	w := snapshotWorld()
	w.AgySeen = true
	w.Agy = []Agy{{Contour: "personal", Release: release, Reference: "1.5.25"}}
	return w
}

func ofAgy(said []Message) []Message {
	var out []Message
	for _, m := range said {
		if m.Kind == KindAgy {
			out = append(out, m)
		}
	}
	return out
}

// An agy holder running a release past the contract reference warns once per
// release to run make agy-contract, stays silent on subsequent snapshots and
// service restarts, warns again on a further release, and clears silently once
// brought level with the reference.
func TestAnAgyReleasePastTheReferenceIsSaidOnce(t *testing.T) {
	ctx := context.Background()
	journal := newJournal()
	tr := started(journal)
	step := func(prev, cur World) []Message { return ofAgy(tr.Step(ctx, Look(prev, cur))) }

	level, moved, further := agyOn("1.5.25"), agyOn("1.6.0"), agyOn("1.7.0")
	if said := step(snapshotWorld(), level); len(said) > 0 {
		t.Fatalf("an agy on the reference release raised: %+v", said)
	}
	said := step(level, moved)
	if len(said) != 1 || said[0].Kind != KindAgy || !strings.Contains(said[0].Body, "moved to 1.6.0") ||
		!strings.Contains(said[0].Body, "checked against 1.5.25") || !strings.Contains(said[0].Body, "make agy-contract") {
		t.Fatalf("agy past reference said %+v", said)
	}
	for range 3 {
		if again := step(moved, moved); len(again) > 0 {
			t.Fatalf("same agy release repeated: %+v", again)
		}
	}
	if again := ofAgy(NewTracker(journal).Step(ctx, Look(moved, moved))); len(again) > 0 {
		t.Fatalf("same agy release repeated after tracker restart: %+v", again)
	}
	if said := step(moved, further); len(said) != 1 || !strings.Contains(said[0].Body, "moved to 1.7.0") {
		t.Fatalf("further agy release said %+v", said)
	}
	if said := step(further, level); len(said) > 0 {
		t.Fatalf("agy brought back level raised: %+v", said)
	}
}

func TestUnknownAgyReleaseAndMute(t *testing.T) {
	for _, a := range []Agy{
		{Contour: "personal", Release: "", Reference: "1.5.25"},
		{Contour: "personal", Release: "1.6.0", Reference: ""},
	} {
		w := snapshotWorld()
		w.AgySeen = true
		w.Agy = []Agy{a}
		if r := Look(snapshotWorld(), w); len(r.Raise) > 0 {
			t.Errorf("%+v raised %v", a, keys(r.Raise))
		}
	}
	unseen := agyOn("1.6.0")
	unseen.AgySeen = false
	if r := Look(snapshotWorld(), unseen); len(r.Raise) > 0 || has(r.Seen, domainAgy) {
		t.Errorf("unseen agy releases judged: %v %v", keys(r.Raise), r.Seen)
	}
	e := only(t, Look(snapshotWorld(), agyOn("1.6.0")), "agy:personal:1.6.0").raised()
	off := Prefs{Off: []string{KindAgy}}.Clean()
	if !(Prefs{}).Allows(e) || !reflect.DeepEqual(off.Off, []string{KindAgy}) || off.Allows(e) {
		t.Errorf("agy updates mute failed: %v", off.Off)
	}
	want := &Quiet{What: "off", Key: KindAgy, Label: "Quiet: agy updates"}
	if got := quietOf(e.Kind, e.Source); !reflect.DeepEqual(got, want) {
		t.Errorf("quietOf = %+v, want %+v", got, want)
	}
}
