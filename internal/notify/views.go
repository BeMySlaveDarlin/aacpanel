package notify

import (
	"context"
	"log"
	"time"
)

// ViewFresh is how long a mark of a device looking at a session says it still
// does: a screen repeats the mark with every poll of the host.
const ViewFresh = 40 * time.Second

// Views reports who is looking at a session right now.
type Views interface {
	Watching(ctx context.Context, session string, fresh time.Duration) ([]int64, error)
}

// UseViews plugs in the view marks.
func (s *Sender) UseViews(v Views) { s.views = v }

func (s *Sender) watching(ctx context.Context, m Message) map[int64]bool {
	if s.views == nil {
		return nil
	}
	keys := make([]string, 0, 1+len(m.Watch))
	seenKey := map[string]bool{}
	add := func(k string) {
		if k != "" && !seenKey[k] {
			seenKey[k] = true
			keys = append(keys, k)
		}
	}
	add(m.Session)
	for _, k := range m.Watch {
		add(k)
	}
	if len(keys) == 0 {
		return nil
	}
	askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var out map[int64]bool
	for _, key := range keys {
		ids, err := s.views.Watching(askCtx, key, ViewFresh)
		if err != nil {
			log.Printf("notify: who is looking at %q is unknown (%v), sending to everyone", key, err)
			return nil
		}
		if len(ids) == 0 {
			continue
		}
		if out == nil {
			out = make(map[int64]bool, len(ids))
		}
		for _, id := range ids {
			out[id] = true
		}
	}
	return out
}
