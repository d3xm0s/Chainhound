// Package fanout runs a batch of slow reads side by side under a time budget.
// History sources answer in seconds for a quiet wallet and in minutes for a
// busy contract, so every read gets its own deadline and the batch as a whole
// stops starting new work once the budget of the caller is spent.
package fanout

import (
	"context"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/safe"
)

// State - how one job of a batch ended
type State int

const (
	// Done - the job returned inside its deadline
	Done State = iota
	// TimedOut - the job was started and did not return in time; its value is abandoned
	TimedOut
	// NotStarted - the budget of the batch ran out, or its gate closed, before the job got a slot
	NotStarted
	// Failed - the job broke down on its input instead of returning; Err says how
	Failed
)

// Outcome - result of one job, in the position of the job that produced it
type Outcome[T any] struct {
	Value   T
	State   State
	Err     error // set with Failed
	Elapsed time.Duration
}

// Run - execute jobs with at most workers of them in flight. Each job gets a
// context that expires after each (zero means no limit of its own) or when ctx
// does. Outcomes keep the order of jobs. A job that ignores its context keeps
// running after it is abandoned, so jobs must not touch shared state. A job
// that panics ends as Failed: one broken read never takes the batch down.
func Run[T any](ctx context.Context, workers int, each time.Duration, jobs []func(context.Context) T) []Outcome[T] {
	return RunGated(ctx, workers, each, jobs, nil)
}

// RunGated - Run that asks gate right before each job starts, on the calling
// goroutine and in job order. A false answer leaves that job and every later
// one NotStarted, while the jobs already in flight are waited for as usual.
func RunGated[T any](ctx context.Context, workers int, each time.Duration, jobs []func(context.Context) T, gate func(job int) bool) []Outcome[T] {
	if ctx == nil {
		ctx = context.Background()
	}
	if workers < 1 {
		workers = 1
	}
	out := make([]Outcome[T], len(jobs))
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for i := range jobs {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			for k := i; k < len(jobs); k++ {
				out[k].State = NotStarted
			}
			wg.Wait()
			return out
		}
		// a slot and an expired budget can be ready at once: the budget wins
		if ctx.Err() != nil || (gate != nil && !gate(i)) {
			<-slots
			for k := i; k < len(jobs); k++ {
				out[k].State = NotStarted
			}
			break
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-slots }()
			jctx, cancel := ctx, context.CancelFunc(func() {})
			if each > 0 {
				jctx, cancel = context.WithTimeout(ctx, each)
			}
			defer cancel()

			start := time.Now()
			result := make(chan T, 1)
			fault := make(chan error, 1)
			go func() {
				defer safe.Recover(func(f error) { fault <- f })
				result <- jobs[i](jctx)
			}()
			select {
			case err := <-fault:
				out[i] = Outcome[T]{State: Failed, Err: err, Elapsed: time.Since(start)}
			case v := <-result:
				// a job that returns because its time ran out hands back whatever
				// it had by then: that is not an answer inside the deadline
				if jctx.Err() != nil {
					out[i] = Outcome[T]{State: TimedOut, Elapsed: time.Since(start)}
					return
				}
				out[i] = Outcome[T]{Value: v, State: Done, Elapsed: time.Since(start)}
			case <-jctx.Done():
				out[i] = Outcome[T]{State: TimedOut, Elapsed: time.Since(start)}
			}
		}(i)
	}
	wg.Wait()
	return out
}
