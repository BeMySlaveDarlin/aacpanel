package action

import (
	"strings"
	"testing"
	"time"
)

func TestHostShutdownIsNotExecutorAction(t *testing.T) {
	if Valid(HostShutdown) {
		t.Fatal("HostShutdown must stay out of action.Kinds")
	}
	if err := (Request{ID: "s", Kind: HostShutdown, Target: "host"}).Validate(); err == nil {
		t.Fatal("executor Request.Validate accepted HostShutdown")
	}
}

func TestShutdownValidate(t *testing.T) {
	cases := []struct {
		name    string
		in      Shutdown
		want    time.Duration
		wantErr bool
	}{
		{name: "default 5m", in: Shutdown{}, want: 5 * time.Minute},
		{name: "1m", in: Shutdown{Minutes: 1, Wait: true}, want: time.Minute},
		{name: "12m", in: Shutdown{Minutes: 12, Wait: true}, want: 12 * time.Minute},
		{name: "60m", in: Shutdown{Minutes: 60}, want: 60 * time.Minute},
		{name: "negative minutes", in: Shutdown{Minutes: -1}, wantErr: true},
		{name: "above max", in: Shutdown{Minutes: 61}, wantErr: true},
		{name: "cancel alone", in: Shutdown{Cancel: true}, want: 0},
		{name: "cancel with minutes", in: Shutdown{Cancel: true, Minutes: 5}, wantErr: true},
		{name: "cancel with wait", in: Shutdown{Cancel: true, Wait: true}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.Validate()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Validate(%+v) = %v, nil, want error", tc.in, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("Validate(%+v) = (%v, %v), want (%v, nil)", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestShutdownMessagesArePanelMessages(t *testing.T) {
	loc := time.FixedZone("UTC+7", 7*3600)
	deadline := time.Date(2026, 12, 15, 7, 42, 0, 0, loc)
	wantStamp := deadline.Local().Format("15:04 (UTC-07:00)")

	first := ShutdownMessage(deadline, 5)
	if !IsPanelMessage(first) {
		t.Fatalf("ShutdownMessage is not a panel message: %q", first)
	}
	for _, needle := range []string{`from="host shutdown"`, "Host shutdown in 5 minutes", wantStamp, "session_ready"} {
		if !strings.Contains(first, needle) {
			t.Errorf("ShutdownMessage missing %q:\n%s", needle, first)
		}
	}

	warn := ShutdownFinalWarningMessage(deadline)
	if !IsPanelMessage(warn) {
		t.Fatalf("ShutdownFinalWarningMessage is not a panel message: %q", warn)
	}
	for _, needle := range []string{`from="host shutdown"`, "Your turn was interrupted", wantStamp, "session_ready"} {
		if !strings.Contains(warn, needle) {
			t.Errorf("ShutdownFinalWarningMessage missing %q:\n%s", needle, warn)
		}
	}
}
