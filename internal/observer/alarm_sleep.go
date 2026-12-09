package observer

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"aacpanel/internal/action"
)

// handoffWait bounds how long a same-conversation restart mark keeps an
// observer or alarm alive if the executor exits before rolling it back or
// seeing the replacement.
var handoffWait = 5 * time.Minute

// SetHandoff marks or clears an owner's alarms and observers before a restart
// that continues the same conversation. While marked, the keeper holds them
// without expiring or waking the old process until a replacement process for
// the same conversation takes them over. Clearing the mark rolls back a failed
// restart so live work returns to the old owner, or lets an already-exited
// session's work clean up normally.
func (k *Keeper) SetHandoff(owner Owner, active bool) error {
	if owner.Codex {
		return nil
	}
	var at time.Time
	if active {
		at = k.now()
	}
	k.mu.Lock()
	alarms := make([]*ringing, 0, len(k.alarms))
	for _, r := range k.alarms {
		if r.rec.Owner.Same(owner) {
			alarms = append(alarms, r)
		}
	}
	watches := make([]*watch, 0, len(k.watch))
	for _, w := range k.watch {
		if w.ready && w.rec.Owner.Same(owner) {
			watches = append(watches, w)
		}
	}
	k.mu.Unlock()
	for _, r := range alarms {
		r.busy.Lock()
		k.mu.Lock()
		rec, kept := r.rec, k.alarms[r.rec.ID] == r
		k.mu.Unlock()
		if kept && rec.Owner.Same(owner) && rec.HandoffAt.IsZero() == active {
			rec.HandoffAt = at
			if err := writeAlarm(k.alarmDir, rec); err != nil {
				r.busy.Unlock()
				return fmt.Errorf("alarm %s: the restart mark was not written: %w", rec.Name, err)
			}
			k.mu.Lock()
			r.rec = rec
			k.mu.Unlock()
		}
		r.busy.Unlock()
	}
	for _, w := range watches {
		w.busy.Lock()
		k.mu.Lock()
		rec, kept := w.rec, k.watch[w.rec.ID] == w
		k.mu.Unlock()
		if kept && rec.Owner.Same(owner) && rec.HandoffAt.IsZero() == active {
			rec.HandoffAt = at
			if err := k.writeWatchRecord(w, rec); err != nil {
				w.busy.Unlock()
				return fmt.Errorf("observer %s: the restart mark was not written: %w", rec.Spec.Name, err)
			}
			k.mu.Lock()
			w.rec = rec
			k.mu.Unlock()
		}
		w.busy.Unlock()
	}
	return nil
}

// FinishHandoff rebinds an owner's handed-off alarms and observers right after
// its replacement starts, so the new session sees them without waiting for the
// next keeper tick. If the replacement is not visible yet, the marks remain for
// the keeper's look loop to complete.
func (k *Keeper) FinishHandoff(ctx context.Context, old Owner) {
	if old.Codex {
		return
	}
	k.mu.Lock()
	var alarms []*ringing
	for _, r := range k.alarms {
		if !r.rec.HandoffAt.IsZero() && r.rec.Owner.Same(old) {
			alarms = append(alarms, r)
		}
	}
	var watches []*watch
	for _, w := range k.watch {
		if w.ready && !w.rec.HandoffAt.IsZero() && w.rec.Owner.Same(old) {
			watches = append(watches, w)
		}
	}
	k.mu.Unlock()
	if len(alarms) == 0 && len(watches) == 0 {
		return
	}
	replacement, found, err := k.owners.Find(ctx, old.Conversation)
	if err != nil || !found || replacement.Same(old) {
		return
	}
	for _, r := range alarms {
		r.busy.Lock()
		k.mu.Lock()
		rec, kept := r.rec, k.alarms[r.rec.ID] == r
		k.mu.Unlock()
		if kept && !rec.HandoffAt.IsZero() && rec.Owner.Same(old) {
			rec.Owner, rec.Sleeping, rec.HandoffAt = replacement, false, time.Time{}
			if err := writeAlarm(k.alarmDir, rec); err != nil {
				log.Printf("alarm %s: the restarted owner was not written: %v", rec.Name, err)
			} else {
				r.gone, r.tries = 0, 0
				k.mu.Lock()
				r.rec = rec
				k.mu.Unlock()
			}
		}
		r.busy.Unlock()
	}
	for _, w := range watches {
		w.busy.Lock()
		k.mu.Lock()
		rec, kept := w.rec, k.watch[w.rec.ID] == w
		k.mu.Unlock()
		if kept && !rec.HandoffAt.IsZero() && rec.Owner.Same(old) {
			rec.Owner, rec.HandoffAt = replacement, time.Time{}
			if err := k.writeWatchRecord(w, rec); err != nil {
				log.Printf("observer %s: the restarted owner was not written: %v", rec.Spec.Name, err)
			} else {
				w.gone, w.tries = 0, 0
				k.mu.Lock()
				w.rec = rec
				k.mu.Unlock()
			}
		}
		w.busy.Unlock()
	}
}

// SetAlarmsSleeping persists the mark before the executor closes the process.
// The same owner clears it if the close fails, so its live alarms keep ringing.
func (k *Keeper) SetAlarmsSleeping(owner Owner, sleeping bool) error {
	if owner.Codex {
		return fmt.Errorf("only Claude alarms can sleep")
	}
	k.mu.Lock()
	all := make([]*ringing, 0, len(k.alarms))
	for _, r := range k.alarms {
		if r.rec.Owner.Same(owner) {
			all = append(all, r)
		}
	}
	k.mu.Unlock()
	for _, r := range all {
		r.busy.Lock()
		k.mu.Lock()
		rec, kept := r.rec, k.alarms[r.rec.ID] == r
		k.mu.Unlock()
		if kept && rec.Owner.Same(owner) && rec.Sleeping != sleeping {
			rec.Sleeping = sleeping
			if err := writeAlarm(k.alarmDir, rec); err != nil {
				r.busy.Unlock()
				return fmt.Errorf("alarm %s: the sleep mark was not written: %w", rec.Name, err)
			}
			k.mu.Lock()
			r.rec = rec
			k.mu.Unlock()
		}
		r.busy.Unlock()
	}
	return nil
}

// SleepingAlarms exposes schedules without giving the service another copy
// to maintain. A single read covers every sleeping conversation on the host.
func (k *Keeper) SleepingAlarms() *action.SleepingAlarms {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := &action.SleepingAlarms{Alarms: []action.SleepingAlarm{}}
	for _, r := range k.alarms {
		if r.rec.Sleeping && !r.rec.Owner.Codex {
			out.Alarms = append(out.Alarms, action.SleepingAlarm{ID: r.rec.ID, Session: r.rec.Owner.Session,
				Conversation: r.rec.Owner.Conversation, Next: r.rec.Next})
		}
	}
	slices.SortFunc(out.Alarms, func(a, b action.SleepingAlarm) int { return a.Next.Compare(b.Next) })
	return out
}

// CancelSleepingAlarm reconciles a closed sleeping conversation. A concurrent
// resume wins: neither an already rebound alarm nor a live owner is removed.
func (k *Keeper) CancelSleepingAlarm(ctx context.Context, conversation, id string) error {
	k.mu.Lock()
	r := k.alarms[id]
	k.mu.Unlock()
	if r == nil {
		return nil
	}
	r.busy.Lock()
	defer r.busy.Unlock()
	k.mu.Lock()
	rec := r.rec
	k.mu.Unlock()
	if !rec.Sleeping || rec.Owner.Codex || rec.Owner.Conversation != conversation {
		return nil
	}
	_, live, err := k.owners.Find(ctx, conversation)
	if err != nil || live {
		return err
	}
	k.dropAlarm(r, "the sleeping conversation was closed")
	return nil
}
