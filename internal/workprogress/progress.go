// Package workprogress counts settled operations in a request-scoped plan.
// A completed read can still have incomplete data in the report's coverage.
package workprogress

import "context"

type Event struct {
	Stage     string `json:"stage"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	Network   string `json:"network,omitempty"`
	Hop       int    `json:"hop,omitempty"`
}

// Counter is updated by the calling goroutine, including for parallel reads.
type Counter struct {
	ctx              context.Context
	total, completed int
	notify           func(Event) error
	err              error
}

func New(ctx context.Context, total int, notify func(Event) error) *Counter {
	return &Counter{ctx: ctx, total: total, notify: notify}
}

func (c *Counter) Err() error {
	if c.err != nil {
		return c.err
	}
	return c.ctx.Err()
}

func (c *Counter) emit(stage, network string, hop int) error {
	if err := c.Err(); err != nil {
		return err
	}
	if c.notify == nil {
		return nil
	}
	c.err = c.notify(Event{Stage: stage, Total: c.total, Completed: c.completed, Network: network, Hop: hop})
	return c.Err()
}

func (c *Counter) Stage(stage string) error               { return c.emit(stage, "", 0) }
func (c *Counter) FundingHop(hop int, chain string) error { return c.emit("funding", chain, hop) }

func (c *Counter) Finish(stage, network string) error {
	c.completed++
	return c.emit(stage, network, 0)
}
