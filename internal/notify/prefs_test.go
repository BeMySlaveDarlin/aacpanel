package notify

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	personal = "/home/me/.claude"
	acme     = "/home/me/.claude-profiles/acme"
)

func msg(key string, src Source) Message {
	return Message{Title: "t", Body: "b", Tag: key, Kind: kindOf(key), Source: src}
}

// Every kind a push has is read off the key of its event.
func TestTheKindOfAPushIsReadOffItsKey(t *testing.T) {
	for key, want := range map[string]string{
		"note:4d89:2026": KindCall, "ask:4d89:x": KindAsk, "wait:4d89:1": KindWait, "brief:b1:x": KindBrief,
		"done:4d89:1": KindDone, "gone:4d89": KindGone, "stack:shop": KindStack, "container:shop-php": KindContainer,
		"health:shop-php": KindContainer, "alert:152": KindRule, "probe:3": KindProbe,
		"limit:5h:globex:1790": KindLimit, "codex:personal:0.163.0": KindCodex, "blind:agent": KindBlind,
		"release:v1.3.0": KindRelease, "plugin:gh_acme:1": KindPlugin, "node:2": KindNode, "service:42": KindService, "test": "", "push:1": "",
	} {
		if got := kindOf(key); got != want {
			t.Errorf("%q is a %q push, want %q", key, got, want)
		}
	}
}

// A kind turned off is held back; a call and a blind panel are not, whatever
// the choice says: a session asked to fetch the person, and a panel that
// cannot see would fail in silence.
func TestAKindTurnedOffIsHeldBackButACallAndABlindPanelAreNot(t *testing.T) {
	p := Prefs{Off: []string{KindAsk, KindDone, KindCall, KindBlind}}.Clean()
	if p.Allows(msg("ask:x:1", Source{})) || p.Allows(msg("done:x:1", Source{})) {
		t.Error("a kind turned off went out")
	}
	if !p.Allows(msg("wait:x:1", Source{})) {
		t.Error("a kind left on was held back")
	}
	if !p.Allows(msg("note:x:1", Source{})) || !p.Allows(msg("blind:agent", Source{})) {
		t.Error("a call or a blind panel was held back")
	}
	if !reflect.DeepEqual(p.Off, []string{KindAsk, KindDone}) {
		t.Errorf("the choice keeps %v off: a call and a blind panel cannot be turned off", p.Off)
	}
	if !p.Allows(Message{Title: "t", Body: "b", Tag: "test"}) {
		t.Error("the panel's own word was held back")
	}
}

// The turns and closings of a session are held back by its contour or by its
// directory and what lies inside it; what needs the person comes from
// everywhere.
func TestTheNewsOfASessionIsHeldBackByItsContourOrItsPlace(t *testing.T) {
	p := Prefs{Sessions: []string{acme, "/srv/proj/Side/lab/"}}
	for _, c := range []struct {
		key  string
		src  Source
		goes bool
	}{
		{"done:a:1", Source{Contour: acme, Place: "/srv/proj/Acme/infra"}, false},
		{"gone:a", Source{Contour: personal, Place: "/srv/proj/Side/lab"}, false},
		{"done:a:1", Source{Contour: personal, Place: "/srv/proj/Side/lab/sub"}, false},
		{"done:a:1", Source{Contour: personal, Place: "/srv/proj/Side/labs"}, true},
		{"done:a:1", Source{Contour: personal, Place: "/srv/proj/Side/aacpanel"}, true},
		{"ask:a:1", Source{Contour: acme, Place: "/srv/proj/Acme/infra"}, true},
		{"wait:a:1", Source{Contour: acme, Place: "/srv/proj/Acme/infra"}, true},
	} {
		if got := p.Allows(msg(c.key, c.src)); got != c.goes {
			t.Errorf("%s from %+v goes: %v, want %v", c.key, c.src, got, c.goes)
		}
	}
}

// Stacks, rules and the limits of a contour are held back by name; the
// recovery of a container or a stack has a switch of its own.
func TestStacksRulesAndLimitsAreHeldBackByName(t *testing.T) {
	p := Prefs{Stacks: []string{"shop"}, Rules: []int64{7}, Limits: []string{acme}, Off: []string{KindBack}}
	if p.Allows(msg("container:shop-php", Source{Stack: "shop"})) || p.Allows(msg("stack:shop", Source{Stack: "shop"})) {
		t.Error("a quiet stack pushed")
	}
	if !p.Allows(msg("container:aacpanel-db", Source{Stack: "aacpanel"})) {
		t.Error("a stack left on was held back")
	}
	if p.Allows(msg("alert:9", Source{Rule: 7})) || !p.Allows(msg("alert:9", Source{Rule: 8})) {
		t.Error("the rules were not told apart")
	}
	if p.Allows(msg("limit:5h:acme:1", Source{Contour: acme})) || !p.Allows(msg("limit:5h:personal:1", Source{Contour: personal})) {
		t.Error("the limits of the contours were not told apart")
	}
	up := msg("container:aacpanel-db", Source{Stack: "aacpanel"})
	up.Back = true
	if p.Allows(up) {
		t.Error("a container came back with recoveries turned off")
	}
	cleared := msg("alert:9", Source{Rule: 8})
	cleared.Back = true
	if !p.Allows(cleared) {
		t.Error("the recovery switch of the containers held back a rule")
	}
}

// A button of a push turns its source off, and one that names nothing the
// choice knows changes nothing.
func TestAButtonOfAPushTurnsItsSourceOff(t *testing.T) {
	p := Prefs{}
	for _, q := range []Quiet{
		{What: "stacks", Key: "shop"}, {What: "stacks", Key: "shop"}, {What: "services", Key: "nightly-backup"},
		{What: "sessions", Key: "/opt/p"}, {What: "rules", Key: "14"}, {What: "limits", Key: acme}, {What: "off", Key: KindProbe},
	} {
		var ok bool
		if p, ok = p.Mute(q); !ok {
			t.Errorf("%+v was refused", q)
		}
	}
	want := Prefs{Off: []string{KindProbe}, Rules: []int64{14}, Sessions: []string{"/opt/p"},
		Stacks: []string{"shop"}, Services: []string{"nightly-backup"}, Limits: []string{acme}}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("the choice is %+v, want %+v", p, want)
	}
	for _, q := range []Quiet{{What: "off", Key: KindCall}, {What: "rules", Key: "x"}, {What: "nope", Key: "k"},
		{What: "stacks", Key: " "}} {
		if _, ok := p.Mute(q); ok {
			t.Errorf("%+v was taken", q)
		}
	}
}

// What a push can be quieted by rides in its body; what needs the person has
// no such button.
func TestAPushCarriesTheButtonThatQuietsItsSource(t *testing.T) {
	for _, c := range []struct {
		key  string
		src  Source
		want *Quiet
	}{
		{"done:a:1", Source{Place: "/opt/p/harness", Name: "harness"}, &Quiet{What: "sessions", Key: "/opt/p/harness", Label: "Quiet: harness"}},
		{"stack:shop", Source{Stack: "shop"}, &Quiet{What: "stacks", Key: "shop", Label: "Quiet: shop"}},
		{"service:42", Source{Service: "nightly-backup"}, &Quiet{What: "services", Key: "nightly-backup", Label: "Quiet: nightly-backup"}},
		{"alert:9", Source{Rule: 14}, &Quiet{What: "rules", Key: "14", Label: "Quiet this rule"}},
		{"limit:5h:x:1", Source{Contour: acme, Name: "acme"}, &Quiet{What: "limits", Key: acme, Label: "Quiet: acme"}},
		{"ask:a:1", Source{Place: "/opt/p"}, nil},
		{"container:solo", Source{}, nil},
	} {
		got := quietOf(kindOf(c.key), c.src)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s from %+v carries %+v, want %+v", c.key, c.src, got, c.want)
		}
	}
	raw, err := payloadOf(msg("stack:shop", Source{Stack: "shop"}))
	if err != nil || !strings.Contains(string(raw), `"quiet":{"what":"stacks","key":"shop","label":"Quiet: shop"}`) {
		t.Errorf("the body of the push is %s (%v)", raw, err)
	}
}

// A stack that goes down whole is one push, its own: its containers going
// down with it say nothing, while a container that falls in a stack still
// running is news of its own.
func TestAStackDownWholeIsOnePush(t *testing.T) {
	up := func(name, stack string) Container { return Container{Name: name, Stack: stack, State: "running"} }
	down := func(name, stack string) Container { return Container{Name: name, Stack: stack, State: "exited"} }
	prev, cur := snapshotWorld(), snapshotWorld()
	prev.Containers = []Container{up("shop-php", "shop"), up("shop-db", "shop"), up("web-a", "web"), up("web-b", "web")}
	prev.Stacks = []Stack{{Name: "shop", Running: 2, Total: 2}, {Name: "web", Running: 2, Total: 2}}
	cur.Containers = []Container{down("shop-php", "shop"), down("shop-db", "shop"), down("web-a", "web"), up("web-b", "web")}
	cur.Stacks = []Stack{{Name: "shop", Running: 0, Total: 2}, {Name: "web", Running: 1, Total: 2}}

	var keys []string
	for _, e := range Look(prev, cur).Raise {
		keys = append(keys, e.Key)
	}
	if strings.Join(keys, " ") != "container:web-a stack:shop" {
		t.Errorf("the pushes are %v: the whole stack says it once, the lone fall says its own", keys)
	}
}

// The rule that a whole stack is down says what the stack said minutes ago:
// it pushes nothing, and one it already pushed is forgotten without a
// cleared push.
func TestTheRuleOfAStackDownPushesNothing(t *testing.T) {
	cur := snapshotWorld()
	cur.Alerts = []Alert{{ID: 152, RuleID: 14, RuleKey: ruleStackDown, Rule: "The whole stack is down", Subject: "shop"},
		{ID: 153, RuleID: 7, RuleKey: "disk.filling", Rule: "Disk is filling up", Subject: "/"}}
	r := Look(snapshotWorld(), cur)
	if len(r.Raise) == 0 || r.Raise[len(r.Raise)-1].Key != "alert:153" {
		t.Fatalf("raised %+v", r.Raise)
	}
	for _, e := range r.Raise {
		if e.Key == "alert:152" {
			t.Error("the rule of a whole stack down pushed")
		}
	}
	dropped := false
	for _, k := range r.Drop {
		dropped = dropped || k == "alert:152"
	}
	if !dropped {
		t.Error("an alert of a whole stack down told before stays remembered, and its end would push")
	}
	if r.Raise[len(r.Raise)-1].Source.Rule != 7 {
		t.Errorf("the alert does not carry its rule: %+v", r.Raise[len(r.Raise)-1].Source)
	}
}

// The news of a session names its contour and its directory, so the choice
// can hold it back.
func TestTheNewsOfASessionNamesWhereItComesFrom(t *testing.T) {
	busy, idle := sess(), sess()
	busy.ConfigDir, idle.ConfigDir = acme, acme
	busy.Status, busy.StatusAt = "busy", ms(when.Add(-42*time.Minute))
	idle.Status, idle.StatusAt = "idle", ms(when)
	prev, cur := snapshotWorld(), snapshotWorld()
	prev.Sessions, cur.Sessions = []Session{busy}, []Session{idle}
	r := Look(prev, cur)
	if len(r.Raise) != 1 {
		t.Fatalf("raised %+v", r.Raise)
	}
	want := Source{Contour: acme, Place: "/srv/proj/aacpanel", Name: "aacpanel"}
	if !reflect.DeepEqual(r.Raise[0].Source, want) {
		t.Errorf("a finished turn comes from %+v, want %+v", r.Raise[0].Source, want)
	}
	if b, _ := json.Marshal(r.Raise[0]); !strings.Contains(string(b), `"source":{"contour"`) {
		t.Errorf("the source is not kept with the event: %s", b)
	}
}

func TestTurnClassificationHasALiveChoice(t *testing.T) {
	off := false
	if !(Prefs{}).ClassifyQuestions() || (Prefs{CheckQuestions: &off}).Clean().ClassifyQuestions() {
		t.Fatal("classification default or saved choice was lost")
	}
}

func TestClaimsHaveTheirOwnPushChoice(t *testing.T) {
	m := msg("claim:example", Source{})
	if m.Kind != KindClaim || !(Prefs{}).Allows(m) {
		t.Fatal("a claim is not heard by default")
	}
	off := Prefs{Off: []string{KindClaim}}.Clean()
	if off.Allows(m) || len(off.Off) != 1 || off.Off[0] != KindClaim {
		t.Fatal("claim notifications cannot be turned off")
	}
}

func TestPluginsHaveTheirOwnPushChoice(t *testing.T) {
	m := msg("plugin:gh_acme:1", Source{})
	if m.Kind != KindPlugin || !(Prefs{}).Allows(m) {
		t.Fatal("a plugin event is not heard by default")
	}
	off := Prefs{Off: []string{KindPlugin}}.Clean()
	if off.Allows(m) || len(off.Off) != 1 || off.Off[0] != KindPlugin {
		t.Fatal("plugin notifications cannot be turned off")
	}
	q := quietOf(KindPlugin, Source{})
	if q == nil || q.What != "off" || q.Key != KindPlugin {
		t.Fatalf("quiet button for plugin = %+v, want off/%s", q, KindPlugin)
	}
}

func TestPluginsPerInstanceAndEventChoice(t *testing.T) {
	onMsg := Message{
		Title: "CI", Body: "failed", Tag: "plugin:gh_acme:1", Kind: KindPlugin,
		Plugin: &PluginPush{Instance: "gh_acme", Event: "ci_failed"},
	}
	offMsg := Message{
		Title: "PR", Body: "merged", Tag: "plugin:gh_acme:2", Kind: KindPlugin,
		Plugin:           &PluginPush{Instance: "gh_acme", Event: "pr_merged"},
		PluginDefaultOff: true,
	}
	if !(Prefs{}).Allows(onMsg) || (Prefs{}).Allows(offMsg) {
		t.Fatal("plugin baseline default was not respected")
	}
	raw := Prefs{Plugins: map[string]map[string]bool{
		" gh_acme ": {" ci_failed ": false, " pr_merged ": true, " ": true},
		" ":         {"ev": true},
		"empty":     {},
	}}
	cleaned := raw.Clean()
	raw.Plugins[" gh_acme "][" ci_failed "] = true
	if cleaned.Allows(onMsg) || !cleaned.Allows(offMsg) {
		t.Fatalf("cleaned per-device plugin prefs = %+v", cleaned.Plugins)
	}
	if len(cleaned.Plugins) != 1 || len(cleaned.Plugins["gh_acme"]) != 2 {
		t.Fatalf("Clean did not trim/drop empty plugin entries: %+v", cleaned.Plugins)
	}
	if (Prefs{Off: []string{KindPlugin}, Plugins: map[string]map[string]bool{"gh_acme": {"pr_merged": true}}}).Allows(offMsg) {
		t.Fatal("muting KindPlugin must override a per-event enable")
	}
	if (Prefs{Plugins: map[string]map[string]bool{" ": {"x": true}}}).Clean().Plugins != nil {
		t.Fatal("Clean must leave empty Plugins nil so omitempty hides it")
	}
}

func TestMergedLimitIsSilentOnlyWhenAllContoursAreMuted(t *testing.T) {
	shared := msg("limit:agy:5h:host:100", Source{Contours: []string{personal, acme, "contour:9"}})
	for _, tc := range []struct {
		name   string
		limits []string
		want   bool
	}{
		{"none muted", nil, true},
		{"one muted", []string{personal}, true},
		{"two muted", []string{personal, acme}, true},
		{"all three muted", []string{personal, acme, "contour:9"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Prefs{Limits: tc.limits}).Allows(shared); got != tc.want {
				t.Errorf("Allows = %v, want %v", got, tc.want)
			}
		})
	}
	if q := quietOf(KindLimit, shared.Source); q != nil {
		t.Errorf("multi-contour limit push must not carry a single-contour Quiet button, got %+v", q)
	}
	unkeyed := msg("limit:codex:7d:abc:100", Source{Contours: []string{"", acme}})
	if !(Prefs{Limits: []string{acme}}).Allows(unkeyed) {
		t.Error("muting keyed contours alone must not silence an unkeyed contour in the same sign-in")
	}
}

func TestNodeKindAndRemoteQuietAndDropPrefix(t *testing.T) {
	if !ValidKind(KindNode) || ValidKind("") || ValidKind(KindBack) || ValidKind("bogus") {
		t.Fatal("ValidKind misclassified notification kinds")
	}
	nodeMsg := msg("node:2", Source{})
	if nodeMsg.Kind != KindNode || !(Prefs{}).Allows(nodeMsg) {
		t.Fatal("node push is not heard by default")
	}
	if (Prefs{Off: []string{KindNode}}).Clean().Allows(nodeMsg) {
		t.Fatal("muting node did not hold back node push")
	}
	if q := quietOf(KindNode, Source{}); q == nil || q.What != "off" || q.Key != KindNode {
		t.Fatalf("node quiet button = %+v", q)
	}
	doneQ := quietOf(KindDone, Source{Contour: "2~contour:1", Name: "mini · personal"})
	wantDone := &Quiet{What: "sessions", Key: "2~contour:1", Label: "Quiet: mini · personal"}
	if !reflect.DeepEqual(doneQ, wantDone) {
		t.Fatalf("remote done quiet button = %+v, want %+v", doneQ, wantDone)
	}
	stackQ := quietOf(KindStack, Source{Stack: "2~shop", Name: "mini · shop"})
	if stackQ == nil || stackQ.Key != "2~shop" || stackQ.Label != "Quiet: mini · shop" {
		t.Fatalf("remote stack quiet button = %+v", stackQ)
	}
	p := Prefs{
		Sessions: []string{"2~contour:1", "3~contour:1", "contour:1", "/srv/proj"},
		Limits:   []string{"2~contour:1", "contour:1"},
		Stacks:   []string{"2~shop", "shop"},
		Services: []string{"2~nightly-backup", "nightly-backup"},
	}
	cleaned, changed := p.DropPrefix("2~")
	if !changed {
		t.Fatal("DropPrefix reported no change")
	}
	want := Prefs{
		Off:      []string{},
		Rules:    []int64{},
		Sessions: []string{"/srv/proj", "3~contour:1", "contour:1"},
		Limits:   []string{"contour:1"},
		Stacks:   []string{"shop"},
		Services: []string{"nightly-backup"},
	}
	if !reflect.DeepEqual(cleaned, want) {
		t.Fatalf("DropPrefix = %+v, want %+v", cleaned, want)
	}
	if _, changed := cleaned.DropPrefix("2~"); changed {
		t.Fatal("second DropPrefix reported change")
	}
}

func TestServiceKindAndPayloadTruncationWithLink(t *testing.T) {
	if !ValidKind(KindService) {
		t.Fatal("ValidKind rejected KindService")
	}
	m := Message{
		Title:    "Critical · nightly-backup",
		Body:     "backup failed",
		Tag:      "service:7",
		Severity: Critical,
		Kind:     KindService,
		Source:   Source{Service: "nightly-backup", Name: "nightly-backup"},
		Link:     "https://status.example/jobs/7?a=1&b=2",
	}
	if !(Prefs{}).Allows(m) {
		t.Fatal("default prefs silenced service alert")
	}
	if (Prefs{Off: []string{KindService}}).Clean().Allows(m) {
		t.Fatal("muting KindService did not silence service alert")
	}
	if (Prefs{Services: []string{"nightly-backup"}}).Clean().Allows(m) {
		t.Fatal("muting nightly-backup did not silence it")
	}
	if !(Prefs{Services: []string{"other-service"}}).Clean().Allows(m) {
		t.Fatal("muting another service silenced nightly-backup")
	}

	raw, err := payloadOf(m)
	if err != nil {
		t.Fatal(err)
	}
	var short struct {
		Body string `json:"body"`
		URL  string `json:"url"`
		Link string `json:"link"`
	}
	if err := json.Unmarshal(raw, &short); err != nil {
		t.Fatal(err)
	}
	if short.Body != "backup failed" || short.Link != m.Link || short.URL != "" {
		t.Fatalf("short payload mismatch: %+v", short)
	}

	// 1000 four-byte emoji plus a 500-byte link containing JSON-escaped '&'.
	prefix := "https://status.example/jobs/?"
	query := strings.Repeat("a=1&", (500-len(prefix))/4)
	longLink := prefix + query + strings.Repeat("x", 500-len(prefix)-len(query))
	if len(longLink) != 500 {
		t.Fatalf("test link length = %d, want 500", len(longLink))
	}
	long := m
	long.Body = strings.Repeat("🔥", 1000)
	long.Link = longLink
	payload, err := payloadOf(long)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) > maxPayload {
		t.Fatalf("payload is %d bytes, exceeds maxPayload %d", len(payload), maxPayload)
	}
	var decoded struct {
		Body string `json:"body"`
		Link string `json:"link"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Link != longLink {
		t.Fatalf("link changed: %q", decoded.Link)
	}
	if !strings.HasSuffix(decoded.Body, "…") || len([]rune(decoded.Body)) >= 1000 {
		t.Fatalf("expected truncated body ending with ellipsis, got %d runes", len([]rune(decoded.Body)))
	}
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub := Subscription{
		Device:   1,
		Endpoint: "https://fcm.googleapis.com/fcm/send/example",
		P256dh:   uaPriv.PublicKey().Bytes(),
		Auth:     make([]byte, authLen),
	}
	if _, err := encrypt(payload, sub); err != nil {
		t.Fatalf("truncated payload failed encrypt: %v", err)
	}
}
