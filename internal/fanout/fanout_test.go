package fanout

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunKeepsOrderAndBoundsConcurrency(t *testing.T) {
	var inFlight, peak atomic.Int32
	jobs := make([]func(context.Context) int, 12)
	for i := range jobs {
		i := i
		jobs[i] = func(context.Context) int {
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlight.Add(-1)
			return i * i
		}
	}
	out := Run(context.Background(), 3, time.Second, jobs)
	if len(out) != len(jobs) {
		t.Fatalf("got %d outcomes for %d jobs", len(out), len(jobs))
	}
	for i, o := range out {
		if o.State != Done || o.Value != i*i {
			t.Errorf("job %d: state %v value %d", i, o.State, o.Value)
		}
	}
	if p := peak.Load(); p > 3 || p < 2 {
		t.Errorf("peak concurrency %d, want at most 3 and real parallelism", p)
	}
}

func TestSlowJobIsAbandonedOthersFinish(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	jobs := []func(context.Context) string{
		func(context.Context) string { return "fast" },
		func(context.Context) string { <-release; return "stuck" }, // ignores its context on purpose
		func(ctx context.Context) string { <-ctx.Done(); return "obedient" },
		func(context.Context) string { return "also fast" },
	}
	start := time.Now()
	out := Run(context.Background(), 4, 40*time.Millisecond, jobs)
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("a stuck job held the batch for %v", took)
	}
	want := []State{Done, TimedOut, Done, Done}
	for i, o := range out {
		// the obedient job returns as its deadline fires: either reading of that race is correct
		if i == 2 && (o.State == Done || o.State == TimedOut) {
			continue
		}
		if o.State != want[i] {
			t.Errorf("job %d: state %v, want %v", i, o.State, want[i])
		}
	}
	if out[0].Value != "fast" || out[3].Value != "also fast" || out[1].Value != "" {
		t.Errorf("values: %+v", out)
	}
}

func TestBudgetStopsStartingNewJobs(t *testing.T) {
	var started atomic.Int32
	jobs := make([]func(context.Context) bool, 10)
	for i := range jobs {
		jobs[i] = func(ctx context.Context) bool {
			started.Add(1)
			select {
			case <-time.After(60 * time.Millisecond):
				return true
			case <-ctx.Done():
				return false
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
	defer cancel()
	out := Run(ctx, 2, 0, jobs)

	done, skipped := 0, 0
	for _, o := range out {
		switch o.State {
		case Done:
			done++
		case NotStarted:
			skipped++
		}
	}
	if done < 2 || skipped < 4 {
		t.Errorf("done %d, never started %d of %d - the budget must cut the tail, not the head", done, skipped, len(jobs))
	}
	if int(started.Load())+skipped != len(jobs) {
		t.Errorf("%d started + %d skipped != %d jobs", started.Load(), skipped, len(jobs))
	}
	// order: nothing after the first skipped job may have run
	seenSkipped := false
	for i, o := range out {
		if o.State == NotStarted {
			seenSkipped = true
		} else if seenSkipped {
			t.Errorf("job %d ran after an earlier job was skipped", i)
		}
	}
}

func TestEmptyAndDegenerateInput(t *testing.T) {
	if out := Run[int](context.Background(), 4, time.Second, nil); len(out) != 0 {
		t.Errorf("empty batch returned %d outcomes", len(out))
	}
	out := Run(context.Background(), 0, 0, []func(context.Context) int{func(context.Context) int { return 7 }})
	if len(out) != 1 || out[0].State != Done || out[0].Value != 7 {
		t.Errorf("zero workers must still run the job: %+v", out)
	}
}

func TestGateIsAskedInOrderBeforeEachStartAndStopsTheRest(t *testing.T) {
	var started atomic.Int32
	jobs := make([]func(context.Context) int, 6)
	for i := range jobs {
		i := i
		jobs[i] = func(context.Context) int {
			started.Add(1)
			return i
		}
	}
	var asked []int
	out := RunGated(context.Background(), 2, time.Second, jobs, func(job int) bool {
		asked = append(asked, job) // the calling goroutine alone runs the gate, so no lock is needed
		return job < 3
	})
	if len(asked) != 4 || asked[0] != 0 || asked[1] != 1 || asked[2] != 2 || asked[3] != 3 {
		t.Fatalf("gate calls: %v", asked)
	}
	if started.Load() != 3 {
		t.Fatalf("%d jobs started behind a gate that let 3 through", started.Load())
	}
	for i, o := range out {
		if want := map[bool]State{true: Done, false: NotStarted}[i < 3]; o.State != want || (i < 3 && o.Value != i) {
			t.Errorf("job %d: %+v", i, o)
		}
	}
}

func TestJobThatGivesUpAtItsDeadlineIsNotDone(t *testing.T) {
	obedient := []func(context.Context) string{func(ctx context.Context) string {
		<-ctx.Done()
		return "whatever was at hand"
	}}
	for i := 0; i < 200; i++ {
		if o := Run(context.Background(), 1, time.Millisecond, obedient)[0]; o.State != TimedOut || o.Value != "" {
			t.Fatalf("run %d: %+v", i, o)
		}
	}
}

func TestJobThatPanicsFailsAloneAndTheBatchGoesOn(t *testing.T) {
	jobs := []func(context.Context) int{
		func(context.Context) int { return 1 },
		func(context.Context) int {
			var short []int
			return short[5] // a decoder trusting a foreign document
		},
		func(context.Context) int { return 3 },
	}
	out := Run(context.Background(), 2, time.Second, jobs)
	if out[0].State != Done || out[0].Value != 1 || out[2].State != Done || out[2].Value != 3 {
		t.Fatalf("the healthy jobs must finish: %+v", out)
	}
	if out[1].State != Failed || out[1].Err == nil || out[1].Value != 0 {
		t.Fatalf("the broken job must end as failed with its reason: %+v", out[1])
	}
}
