package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/launcher"
	"aacpanel/internal/stream"
)

// AgyUsageFlag starts the executor's binary as the poll of agy's quota.
const AgyUsageFlag = "-agy-usage"

// AgyHostSignIn names the sign-in of agy every home on the host shares: the
// one in the Secret Service of the desktop. The quota is the sign-in's, so
// the file of it is named by the sign-in rather than by a contour or a home,
// and a home with a sign-in of its own would have a file of its own.
const AgyHostSignIn = "host"

// agyUsageWait bounds a poll whole: agy's own time, and the start of the unit
// it runs in.
const agyUsageWait = launcher.AgyUsageTimeout + 30*time.Second

// The buckets of agy's quota the panel shows, by their ids, and the names of
// claude's windows they go by. agy tells the quota of the models of other
// vendors beside them, in buckets with windows of the same names: a bucket
// is taken by its id, never by its window, so those never reach a screen.
var agyBuckets = map[string]string{"gemini-5h": "fiveHour", "gemini-weekly": "sevenDay"}

// AgyLimitsPath is where the executor keeps the quota of a sign-in of agy,
// beside the limits of codex's homes, for the collector to read.
func AgyLimitsPath(signIn string) string {
	return filepath.Join(stream.Dir(), "agy-limits", signIn+".json")
}

// AgyLimits is the quota of a sign-in of agy as the executor last read it:
// whether agy is signed in, and the share used of each window in percent,
// the way the snapshot of claude's limits says it.
type AgyLimits struct {
	At       int64      `json:"at"`
	SignedIn *bool      `json:"signedIn"`
	FiveHour *agyWindow `json:"fiveHour,omitempty"`
	SevenDay *agyWindow `json:"sevenDay,omitempty"`
}

type agyWindow struct {
	Pct      float64 `json:"pct"`
	ResetsAt *int64  `json:"resetsAt"`
}

// AgySignIn says whether agy is signed in on the host, as the last poll
// found; known is false before any poll has told.
func AgySignIn() (signedIn, known bool) {
	raw, err := os.ReadFile(AgyLimitsPath(AgyHostSignIn))
	if err != nil {
		return false, false
	}
	var l AgyLimits
	if json.Unmarshal(raw, &l) != nil || l.SignedIn == nil {
		return false, false
	}
	return *l.SignedIn, true
}

// AgyPoll reads agy's quota for the host's sign-in. It keeps when it last
// tried in memory, and waits out the interval after a try that failed as
// after one that did not: agy that hangs or is gone is asked no more often
// than agy that answers.
type AgyPoll struct {
	e     *Executor
	tried time.Time
	said  string
}

// AgyPoll is the poll of agy's quota that runs agy as this executor runs a
// session: in a unit of the agents' slice, held to its cores.
func (e *Executor) AgyPoll() *AgyPoll { return &AgyPoll{e: e} }

// Renew reads the quota, on a host that serves agy, when the last try is as
// old as every, and writes it where the collector reads it. The looks come a
// LimitsLook apart, each a little late by the probes run before it: half a
// look of slack keeps a try due at the look the interval ends on, where a
// strict age would put it off to the next. A failure writes nothing, so the
// last quota read stays with its time; it is logged when its words change,
// not at every try it lasts.
func (p *AgyPoll) Renew(ctx context.Context, now time.Time, every time.Duration) {
	if !registry.Serves("agy") || (!p.tried.IsZero() && now.Sub(p.tried)+LimitsLook/2 <= every) {
		return
	}
	p.tried = now
	said := ""
	if err := p.read(ctx, now); err != nil {
		said = err.Error()
	}
	if said != p.said && said != "" {
		log.Printf("agy's quota was not read: %s", said)
	}
	p.said = said
}

func (p *AgyPoll) read(ctx context.Context, now time.Time) error {
	if _, found := launcher.AgyProgram(); !found {
		return errors.New("there is no agy to ask: neither AACP_AGY, PATH nor ~/.local/bin/agy has one")
	}
	bin, err := launcherPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, agyUsageWait)
	defer cancel()
	var rep launcher.AgyUsageReport
	dir := filepath.Join(hostpaths.New(os.Getenv).Cache(), "agy-usage")
	if err := p.e.runUnit(ctx, bin, AgyUsageFlag, "reading agy's quota", p.e.memory.Session,
		launcher.AgyUsageSpec{Dir: dir}, &rep); err != nil {
		return err
	}
	snap, err := agyQuota(rep, now)
	if err != nil {
		return err
	}
	path := AgyLimitsPath(AgyHostSignIn)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return stream.WriteSnapshot(path, snap)
}

// agyQuota reads the quota out of what agy said. agy that is not signed in
// says so in words and ends as if all went well: that is an answer — the
// host is signed out — and not a failure to try again.
func agyQuota(rep launcher.AgyUsageReport, now time.Time) ([]byte, error) {
	if rep.Error != "" {
		return nil, errors.New(rep.Error)
	}
	var said struct {
		Command struct {
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID        string   `json:"id"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	signedIn := true
	l := AgyLimits{At: now.Unix(), SignedIn: &signedIn}
	if json.Unmarshal([]byte(strings.TrimSpace(rep.Stdout)), &said) == nil {
		for _, g := range said.Command.Data.Groups {
			for _, b := range g.Buckets {
				key, ok := agyBuckets[b.ID]
				if !ok || b.Remaining == nil {
					continue
				}
				w := &agyWindow{Pct: math.Round((1-min(max(*b.Remaining, 0), 1))*1000) / 10}
				if at, err := time.Parse(time.RFC3339, b.ResetTime); err == nil && at.Unix() > 0 {
					resets := at.Unix()
					w.ResetsAt = &resets
				}
				if key == "fiveHour" {
					l.FiveHour = w
				} else {
					l.SevenDay = w
				}
			}
		}
	}
	if l.FiveHour == nil && l.SevenDay == nil {
		if !agySignedOut(rep) {
			return nil, fmt.Errorf("agy told no quota of the Gemini models (exit %d): %.200s",
				rep.Exit, firstLine(rep.Stderr, rep.Stdout))
		}
		signedIn = false
	}
	snap, err := json.Marshal(l)
	return append(snap, '\n'), err
}

// agySignedOut tells agy's word for a host with no sign-in, wherever it
// prints it.
func agySignedOut(rep launcher.AgyUsageReport) bool {
	return strings.Contains(strings.ToLower(rep.Stdout+"\n"+rep.Stderr), "please sign in")
}

func firstLine(texts ...string) string {
	for _, t := range texts {
		if line, _, _ := strings.Cut(strings.TrimSpace(t), "\n"); line != "" {
			return line
		}
	}
	return "nothing"
}
