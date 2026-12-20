package sdk

import (
	"fmt"
	"sync"
)

// DefaultConcurrency caps simultaneous upstream repository/project requests so
// views stay inside host call timeouts without flooding the remote API.
const DefaultConcurrency = 4

// ForEachBounded runs fn over items using at most limit workers and returns
// results in input order.
func ForEachBounded[T, R any](items []T, limit int, fn func(T) R) []R {
	results := make([]R, len(items))
	if len(items) == 0 {
		return results
	}
	workers := limit
	if workers < 1 {
		workers = 1
	}
	if workers > len(items) {
		workers = len(items)
	}
	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				results[idx] = fn(items[idx])
			}
		}()
	}
	wg.Wait()
	return results
}

// FetchOutcome holds the value or error for one item in FetchIsolated.
type FetchOutcome[R any] struct {
	Value R
	Err   error
}

// FetchIsolated runs fn across items with bounded concurrency, preserving order.
// Individual item errors are returned inside FetchOutcome so callers can skip
// unavailable targets; an error is returned only when every item fails.
func FetchIsolated[T, R any](items []T, limit int, fn func(T) (R, error), label func(T) string) ([]FetchOutcome[R], error) {
	outcomes := ForEachBounded(items, limit, func(item T) FetchOutcome[R] {
		val, err := fn(item)
		return FetchOutcome[R]{Value: val, Err: err}
	})
	okCount := 0
	firstIdx := -1
	for i := range outcomes {
		if outcomes[i].Err == nil {
			okCount++
			continue
		}
		if firstIdx < 0 {
			firstIdx = i
		}
	}
	if okCount == 0 && firstIdx >= 0 {
		name := ""
		if label != nil {
			name = label(items[firstIdx])
		}
		if name != "" {
			return nil, fmt.Errorf("all %d targets failed (first: %s: %w)", len(items), name, outcomes[firstIdx].Err)
		}
		return nil, fmt.Errorf("all %d targets failed (first: %w)", len(items), outcomes[firstIdx].Err)
	}
	return outcomes, nil
}
