// Package demo plays the installer on a made-up machine. The screen is the
// installer's own and so is everything on it: the check of the machine, the
// questions of the survey block by block, the plan, the list of steps and
// the report, each made by the installer's code from what the made-up
// machine holds. Only the steps are stood in for: each waits its turn and
// passes, and the one --fail names stops the run the way a failed step does.
// The demo reads nothing of the computer it runs on, writes nothing, runs
// nothing and sends nothing.
package demo

import (
	"context"
	"errors"
	"time"

	"aacpanel/internal/install"
	"aacpanel/internal/install/ui"
	"aacpanel/internal/install/view"
)

// Options shape a run of the demo.
type Options struct {
	// Speed divides the time every step takes: 3 makes a run three times
	// as quick.
	Speed float64
	// Fail is the ID of a step that stops the run instead of passing; it
	// is one of Failures.
	Fail  string
	Theme ui.Theme
}

// took is how long a step of the demo takes before --speed.
const took = 1500 * time.Millisecond

// errNoFile is the answer to "Save the plan to a file".
var errNoFile = errors.New("the demo writes no file; a real run saves the plan into the installer's directory")

// Run plays the demo in the terminal and returns its exit status.
func Run(opt Options) (int, error) {
	return view.Plan(screen(opt, time.Now()))
}

// screen is the demo as the installer's screen takes it: the check and the
// survey of the made-up machine, and the steps the answers make, stood in for.
func screen(opt Options, now time.Time) view.PlanOptions {
	m := helios(now)
	return view.PlanOptions{
		Theme:   opt.Theme,
		Inspect: func() install.Inspection { return install.Inspect(m, clone) },
		Survey: func(in install.Inspection) *install.Survey {
			return install.NewSurvey(m, in, &install.Run{}, now)
		},
		Save: func(string) (string, error) { return "", errNoFile },
		Begin: func(s *install.Survey) (*install.Run, []*install.Step, error) {
			return &install.Run{}, standIns((&install.Install{S: s, M: m}).Steps(), opt), nil
		},
	}
}

// standIns keep the steps of a run to their IDs and titles: each waits its
// turn and passes, touching nothing, and the one opt.Fail names stops the
// run with a failure.
func standIns(steps []*install.Step, opt Options) []*install.Step {
	speed := opt.Speed
	if speed <= 0 {
		speed = 1
	}
	wait := time.Duration(float64(took) / speed)
	out := make([]*install.Step, len(steps))
	for i, s := range steps {
		id := s.ID
		out[i] = &install.Step{ID: id, Title: s.Title, Apply: func(r *install.Run) error {
			ctx := r.Ctx
			if ctx == nil {
				ctx = context.Background()
			}
			// The second Ctrl+C ends the step at work, as it ends a command.
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
			if id == opt.Fail {
				return &install.Failed{
					Diagnosis: "the demo stops here, as --fail " + id + " asked",
					Fix:       []string{"A real failure says here what went wrong and what to do about it, under it the last lines of its command."},
				}
			}
			return nil
		}}
	}
	return out
}

// Failures are the steps --fail can name: the steps the suggested answers
// make on the made-up machine.
func Failures() []string {
	now := time.Now()
	m := helios(now)
	s := install.NewSurvey(m, install.Offered(install.Inspect(m, clone)), &install.Run{Yes: true}, now)
	for _, b := range install.Blocks {
		s.Settle(b)
	}
	var ids []string
	for _, st := range (&install.Install{S: s, M: m}).Steps() {
		ids = append(ids, st.ID)
	}
	return ids
}
