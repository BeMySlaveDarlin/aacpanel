package executor

import (
	"os"
	"slices"
	"testing"
	"time"

	"aacpanel/internal/codex"
	registry "aacpanel/internal/contours"
)

// The fakes the tests drive answer at once or never, so a tenth of every wait
// is as long as any of them needs, and a test of a wait running out does not
// sit out the whole of it. The pace the executor keeps with a live screen —
// a pause between two keys, between two looks — is a tenth too: a fake takes
// keys at any pace, and a test that types or looks a hundred times would
// otherwise sit out a pace measured for a person's screen.
//
// The waits for the text to show on the screen and for Enter to take are left
// whole. The fake terminal of konsole is a python process a call, and a send
// that goes through looks at the screen and presses Enter there several times
// over: a tenth of either wait is a few of those calls on a loaded runner. A
// whole wait costs a send that goes through nothing, and a test that waits
// one out takes a short one with quickWaits.
func TestMain(m *testing.M) {
	if os.Getenv("EXEC_FAKE_ACP") == "1" {
		os.Exit(fakeExecACP())
	}
	if slices.Contains(os.Args, MoveFlag) {
		os.Exit(movesHistory())
	}
	if cfg := os.Getenv("EXEC_FAKE_BUSCTL"); cfg != "" {
		os.Exit(fakeExecBusctl(cfg))
	}
	for _, wait := range []*time.Duration{
		&fieldWait, &freeWait, &seenTimeout,
		&sendTimeout, &softWait, &pollEvery, &windowWait, &tmuxTimeout, &remoteWait, &remoteStepWait,
		&clientGone, &keyPause, &fieldPoll, &transcriptLookup, &pastePoll, &typePause, &workStepWait,
		&upPoll, &windowPoll,
	} {
		*wait /= 10
	}
	// The fake busctl is a Go self-re-exec starting in milliseconds, so
	// shortened screen waits leave wide margin for loaded runners while
	// keeping timeouts short.
	fieldWait = 80 * time.Millisecond
	freeWait = 60 * time.Millisecond
	arriveWait = 600 * time.Millisecond
	sendWait = 1000 * time.Millisecond
	// Both workOpenWait and freezeWait wait on local fakes or kernel files.
	workOpenWait = 100 * time.Millisecond
	freezeWait = 100 * time.Millisecond
	// Leave PollEvery at 20ms because codex.Link.poll releases l.sub between
	// clearing l.activity entries and reading each thread's status, so a 10ms
	// poll loop collides with RestartIdle in TestCodexUpdateInstallsChecksAndRestarts.
	codex.PollEvery = 20 * time.Millisecond
	codex.StopPoll = 10 * time.Millisecond
	codex.ReadyPoll = 10 * time.Millisecond
	// The contours a test does not list are none: a session of the host
	// lists its own, and a make of an account wires the panel the way their
	// settings say. Nor does the host's choice of agents take one away from
	// a test: a test that leaves one out says so.
	for _, name := range []string{registry.HomeEnv, registry.RegistryEnv, registry.CodexHomesEnv, registry.AgentsEnv} {
		os.Unsetenv(name)
	}
	os.Exit(m.Run())
}

// quickWaits cuts the waits TestMain leaves long to a tenth for a test that
// waits them out: a screen that never shows the text, a fake that never lets
// it go or lets it go only past the hundredth Enter, which a longer wait would
// reach.
func quickWaits(t *testing.T, waits ...*time.Duration) {
	t.Helper()
	for _, wait := range waits {
		prev := *wait
		*wait = prev / 10
		t.Cleanup(func() { *wait = prev })
	}
}
