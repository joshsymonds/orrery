package storetest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/store"
)

// Counting returns the store option that makes a store report its calls to a Counter, and the Counter. A test opens its
// store with the option to count the store's writes and reads, hold a write open, or fail a write or a statement.
func Counting() (store.Option, *Counter) {
	c := &Counter{reads: map[string]int{}}
	return store.WithCallObserver(c), c
}

// Counter counts the calls of a store opened with the option Counting returns, and holds or fails the ones its matches
// select. It is safe for concurrent use.
type Counter struct {
	mu        sync.Mutex
	writes    []store.Call
	reads     map[string]int
	holds     []*Hold
	fails     []writeFailure
	stmtFails []statementFailure
}

// writeFailure is a write Fail rolls back with err, the next write match selects.
type writeFailure struct {
	match func(store.Call) bool
	err   error
}

// statementFailure is a statement FailStatement fails with err, the next statement match selects.
type statementFailure struct {
	match func(query string) bool
	err   error
}

// Hold is a write Counter.Hold holds open: the next write its match selects blocks in its commit until Release.
type Hold struct {
	match   func(store.Call) bool
	reached chan store.Call
	release chan struct{}
	once    sync.Once
}

// Reached delivers the write once it is held open, in its commit, and is ready to be released.
func (h *Hold) Reached() <-chan store.Call {
	return h.reached
}

// Release lets the held write commit. Calls after the first do nothing.
func (h *Hold) Release() {
	h.once.Do(func() { close(h.release) })
}

// Read counts call against each query it ran: a read call counts once for each distinct query it names.
func (c *Counter) Read(call store.Call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	for _, query := range call.Queries {
		if !seen[query] {
			seen[query] = true
			c.reads[query]++
		}
	}
}

// Statement fails the next statement FailStatement selects with its error, and lets every other statement run.
func (c *Counter) Statement(_ context.Context, query string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, f := range c.stmtFails {
		if f.match(query) {
			c.stmtFails = slices.Delete(c.stmtFails, i, i+1)
			return f.err
		}
	}
	return nil
}

// Commit records the write. It fails the write with the error of the next write Fail selects. Otherwise it holds the
// write open, when the next write Hold selects, until the hold is released or ctx is done.
func (c *Counter) Commit(ctx context.Context, call store.Call) error {
	c.mu.Lock()
	c.writes = append(c.writes, call)
	for i, f := range c.fails {
		if f.match(call) {
			c.fails = slices.Delete(c.fails, i, i+1)
			c.mu.Unlock()
			return f.err
		}
	}
	var held *Hold
	for i, h := range c.holds {
		if h.match(call) {
			held = h
			c.holds = slices.Delete(c.holds, i, i+1)
			break
		}
	}
	c.mu.Unlock()
	if held == nil {
		return nil
	}
	held.reached <- call
	select {
	case <-held.release:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("hold of the write ended: %w", ctx.Err())
	}
}

// Writes returns each write that reached its commit, in order.
func (c *Counter) Writes() []store.Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.writes)
}

// Reads returns how many read calls ran query.
func (c *Counter) Reads(query string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads[query]
}

// WritesRunning returns how many writes that reached their commit ran query.
func (c *Counter) WritesRunning(query string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, call := range c.writes {
		if slices.Contains(call.Queries, query) {
			n++
		}
	}
	return n
}

// Hold holds open the next write that match selects: it blocks in its commit, and Reached delivers it, until Release.
func (c *Counter) Hold(match func(store.Call) bool) *Hold {
	h := &Hold{match: match, reached: make(chan store.Call, 1), release: make(chan struct{})}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.holds = append(c.holds, h)
	return h
}

// Fail rolls back the next write that match selects, and the store returns err for it.
func (c *Counter) Fail(match func(store.Call) bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fails = append(c.fails, writeFailure{match: match, err: err})
}

// FailStatement fails the next statement that match selects, by its name, and the store returns err for it. The write
// the statement belongs to rolls back.
func (c *Counter) FailStatement(match func(query string) bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stmtFails = append(c.stmtFails, statementFailure{match: match, err: err})
}
