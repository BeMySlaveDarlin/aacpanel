package demo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/install"
	"aacpanel/internal/install/ui"
	"aacpanel/internal/install/view"
)

var now = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

// installers is the installer's own survey of the made-up machine: what an
// install there would ask, built without the demo.
func installers() *install.Survey {
	m := helios(now)
	return install.NewSurvey(m, install.Offered(install.Inspect(m, clone)), &install.Run{}, now)
}

// asked walks the blocks in their order and takes the suggested answer of
// every question left open, the way Enter takes it on the screen, and gives
// the questions each block left open, with their prompts and options.
func asked(t *testing.T, s *install.Survey) []string {
	t.Helper()
	var out []string
	for _, b := range install.Blocks {
		open, err := s.Settle(b)
		if err != nil {
			t.Fatalf("block %s: %v", b, err)
		}
		for _, q := range open {
			var opts []string
			for _, o := range q.Options {
				opts = append(opts, o.Value+"="+o.Name())
			}
			out = append(out, fmt.Sprintf("%s %s %q %q", b, q.ID, q.Prompt, opts))
			s.Set(q, q.Default, s.Source(q, q.Default))
		}
	}
	if err := s.Refused(); err != nil {
		t.Fatalf("the suggested answers stop the install: %v", err)
	}
	return out
}

// TestTheDemoAsksTheInstallersQuestions: the screen of the demo asks what
// the survey of the made-up machine leaves open, block by block in the
// order of the install, and the machine is the one the demo promises — the
// agents claude, codex and agy found, one claude account, the home of codex
// and agy's own profile.
func TestTheDemoAsksTheInstallersQuestions(t *testing.T) {
	o := screen(Options{}, now)
	s := o.Survey(install.Offered(o.Inspect()))
	got, want := asked(t, s), asked(t, installers())
	if !slices.Equal(got, want) {
		t.Fatalf("the demo asks\n%s\nthe installer asks\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for id, v := range map[string]string{
		"agents":     "claude,codex,agy",
		"accounts":   home + "/.claude",
		"codexhomes": home + "/.codex",
		"agyhomes":   home,
		"pkg:tmux":   "yes",
	} {
		if g, ok := s.Value(id); !ok || g.Value != v {
			t.Errorf("%s is %+v, want %q", id, g, v)
		}
	}
}

// TestTheDemoRunsTheStepsOfItsAnswers: the steps of the demo are the steps
// the answers make, by ID and title in their order, and they pass without
// running a command, writing a line of a manifest or changing a thing.
func TestTheDemoRunsTheStepsOfItsAnswers(t *testing.T) {
	m := helios(now)
	o := screen(Options{Speed: 1000}, now)
	s := o.Survey(install.Offered(o.Inspect()))
	asked(t, s)
	r, steps, err := o.Begin(s)
	if err != nil {
		t.Fatal(err)
	}
	real := (&install.Install{S: s, M: m}).Steps()
	if len(steps) != len(real) {
		t.Fatalf("the demo has %d steps, the answers make %d", len(steps), len(real))
	}
	for i := range real {
		if steps[i].ID != real[i].ID || steps[i].Title != real[i].Title {
			t.Errorf("step %d is %s %q, the answers make %s %q", i, steps[i].ID, steps[i].Title, real[i].ID, real[i].Title)
		}
	}
	var closed []string
	r.Sink = func(e install.Event) {
		switch e.Type {
		case install.Closed:
			if e.Err != nil {
				t.Errorf("%s failed: %v", e.Title, e.Err)
			}
			closed = append(closed, e.Title)
		case install.Said, install.Output, install.Changed:
			t.Errorf("%s did something: %+v", e.Title, e)
		}
	}
	if err := install.Perform(r, steps); err != nil {
		t.Fatal(err)
	}
	if len(closed) != len(real) {
		t.Errorf("%d steps closed of %d", len(closed), len(real))
	}
	if r.Manifest != nil || r.Journal != nil || r.Shell != nil || len(r.Changes()) > 0 || len(m.Ran) > 0 {
		t.Errorf("the run of the demo can touch the machine: %+v", r)
	}
}

// TestFailStopsTheStepItNames: every step --fail takes stops the run at
// itself with the failure the screen draws for a step that failed, after
// the steps before it passed; and --fail takes the steps the suggested
// answers make, no other name.
func TestFailStopsTheStepItNames(t *testing.T) {
	s := installers()
	asked(t, s)
	var ids []string
	for _, st := range (&install.Install{S: s, M: helios(now)}).Steps() {
		ids = append(ids, st.ID)
	}
	if got := Failures(); !slices.Equal(got, ids) {
		t.Fatalf("--fail takes %q, the steps are %q", got, ids)
	}
	for at, id := range ids {
		o := screen(Options{Speed: 1000, Fail: id}, now)
		s := o.Survey(install.Offered(o.Inspect()))
		asked(t, s)
		r, steps, _ := o.Begin(s)
		opened := 0
		r.Sink = func(e install.Event) {
			if e.Type == install.Opened {
				opened++
			}
		}
		err := install.Perform(r, steps)
		var f *install.Failed
		if !errors.As(err, &f) || !strings.Contains(f.Diagnosis, "--fail "+id) {
			t.Errorf("--fail %s ended the run with %v", id, err)
		}
		if opened != at+1 {
			t.Errorf("--fail %s opened %d steps, want %d", id, opened, at+1)
		}
	}
}

// TestTheSecondCtrlCEndsTheStepAtWork: a step of the demo waits on the run's
// context, as a command does, so the second Ctrl+C does not wait it out.
func TestTheSecondCtrlCEndsTheStepAtWork(t *testing.T) {
	steps := standIns([]*install.Step{{ID: "slow", Title: "Slow"}}, Options{Speed: 0.0001})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	began := time.Now()
	err := (&install.Run{Ctx: ctx}).Do(steps[0])
	if !errors.Is(err, context.Canceled) || time.Since(began) > time.Second {
		t.Fatalf("a cancelled step ended with %v after %s", err, time.Since(began))
	}
}

// TestTheDemoSavesNoPlan: the save of the demo is a run that writes no file
// by design, which the screen says without the mark of a failure.
func TestTheDemoSavesNoPlan(t *testing.T) {
	where, err := screen(Options{}, now).Save("plan")
	var unsaved view.Unsaved
	if where != "" || !errors.As(err, &unsaved) {
		t.Errorf("the demo saved into %q with %v", where, err)
	}
}

// TestTheDemoRunsToTheReport goes the whole way through the installer's own
// view, in its plain form, which needs no terminal and asks nothing: the
// check of the made-up machine, the answers, the plan, the steps of the demo
// and the report. --yes stands in for the person, as it does for a run
// without a terminal.
func TestTheDemoRunsToTheReport(t *testing.T) {
	yes := func(in install.Inspection) *install.Survey {
		return install.NewSurvey(helios(now), in, &install.Run{Yes: true}, now)
	}
	want := yes(install.Offered(install.Inspect(helios(now), clone)))
	asked(t, want)
	o := screen(Options{Speed: 1000}, now)
	var out bytes.Buffer
	o.Survey, o.Plain, o.Yes, o.Out, o.Theme = yes, true, true, &out, ui.NewTheme(false)
	status, err := view.Plan(o)
	feed := out.String()
	if err != nil || status != 0 {
		t.Fatalf("the demo ended with %d, %v:\n%s", status, err, feed)
	}
	lines := []string{"Check the machine", "Install plan", "Installed in"}
	for _, st := range (&install.Install{S: want, M: helios(now)}).Steps() {
		lines = append(lines, st.Title)
	}
	for _, l := range lines {
		if !strings.Contains(feed, l) {
			t.Errorf("the demo never says %q", l)
		}
	}
	if t.Failed() {
		t.Logf("the feed:\n%s", feed)
	}
}
