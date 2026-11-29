package safe

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
)

// quiet - keep expected fault reports out of the test output and hand them to the test
func quiet(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := logger.Swap(log.New(&buf, "", 0))
	t.Cleanup(func() { logger.Store(prev) })
	return &buf
}

func TestCallTurnsAPanicIntoAnError(t *testing.T) {
	out := quiet(t)
	before := Faults()
	var short []int
	err := Call(func() error {
		_ = short[3] // a decoder trusting the length of a foreign document
		return nil
	})
	var fault *Fault
	if !errors.As(err, &fault) || !strings.Contains(err.Error(), "index out of range") || len(fault.Stack) == 0 {
		t.Fatalf("got %v", err)
	}
	if Faults() != before+1 || !strings.Contains(out.String(), "internal fault contained") {
		t.Errorf("the fault must be counted and logged: %d, %q", Faults()-before, out.String())
	}
	sentinel := errors.New("plain failure")
	if err := Call(func() error { return sentinel }); err != sentinel {
		t.Errorf("an ordinary error must pass through untouched: %v", err)
	}
	if err := Call(func() error { return nil }); err != nil {
		t.Errorf("success must stay success: %v", err)
	}
}

func TestGoroutineFaultIsContainedAndMarked(t *testing.T) {
	quiet(t)
	var wg sync.WaitGroup
	var failed error
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer Recover(func(f error) { failed = f })
		var nothing map[string]int
		nothing["x"] = 1
	}()
	wg.Wait()
	if failed == nil {
		t.Fatal("the unit of work must learn that it failed")
	}

	done := make(chan struct{})
	Go(func() {
		defer close(done)
		panic("boom")
	})
	<-done // the process is still here
}

func TestOnlyTheFirstFaultsCarryAStack(t *testing.T) {
	out := quiet(t)
	faults.Store(loudFaults)
	t.Cleanup(func() { faults.Store(0) })
	_ = Call(func() error { panic("again") })
	if strings.Contains(out.String(), "goroutine ") {
		t.Errorf("a flood of faults must not flood the log with stacks: %q", out.String())
	}
}
