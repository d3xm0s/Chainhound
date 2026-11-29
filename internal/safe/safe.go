// Package safe keeps a fault in one unit of work from ending the process.
//
// Decoders walk documents written by third parties and by whoever crafted the
// transaction under investigation. A slip in one of them must cost one answer,
// not the server together with its watchlist and open cases. Go ends the whole
// process on a panic in any goroutine, so every goroutine that touches such
// data contains its own faults and reports the unit of work as failed.
package safe

import (
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"sync/atomic"
)

// loudFaults - faults reported with a stack trace before the log turns terse
const loudFaults = 20

var (
	faults atomic.Int64
	logger atomic.Pointer[log.Logger]
)

func init() { logger.Store(log.New(os.Stderr, "[chainhound] ", log.LstdFlags)) }

// Fault - a contained panic
type Fault struct {
	Value any    // what was passed to panic
	Stack []byte // where it happened
}

func (f *Fault) Error() string { return fmt.Sprintf("internal fault: %v", f.Value) }

// Faults - how many panics were contained since the process started
func Faults() int64 { return faults.Load() }

// Recover - deferred at the top of a goroutine or of a call into a decoder.
// It stops a panic, logs it and hands it to mark, which may be nil, so the
// unit of work can record itself as failed instead of looking empty.
//
//	defer safe.Recover(func(f error) { result.err = f })
func Recover(mark func(fault error)) {
	r := recover()
	if r == nil {
		return
	}
	f := &Fault{Value: r, Stack: debug.Stack()}
	if n := faults.Add(1); n <= loudFaults {
		logger.Load().Printf("internal fault contained: %v\n%s", r, f.Stack)
	} else {
		logger.Load().Printf("internal fault contained: %v", r)
	}
	if mark != nil {
		mark(f)
	}
}

// Call - run fn and return its error; a panic in fn comes back as a *Fault
func Call(fn func() error) (err error) {
	defer Recover(func(f error) { err = f })
	return fn()
}

// Go - run fn on its own goroutine with its faults contained. fn must leave
// whatever it reports in a state that reads as failed until it has finished.
func Go(fn func()) {
	go func() {
		defer Recover(nil)
		fn()
	}()
}
