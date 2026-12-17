package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandWatchEvery is how often a watch of a run with a holder reads the holder's live output and the run's stored row
// again. An end recorded by another instance reaches this one by no publish, so the stored row is read on each tick. It
// is the interval the holder writes its live output at.
const commandWatchEvery = time.Second

// commandWatchChunk is the most bytes of output one CommandOutput event carries.
const commandWatchChunk = 64 << 10

// The names of the output streams a CommandOutput carries.
const (
	commandStdout = "stdout"
	commandStderr = "stderr"
)

// commandWatcher is an open watch of a command run. publish queues each event for it in order and signals wake, which the
// watch waits on.
type commandWatcher struct {
	physical int64
	mu       sync.Mutex
	queue    []CommandEvent
	wake     chan struct{}
}

// push queues ev for the watch and signals it. It does not wait for the watch to take ev.
func (watcher *commandWatcher) push(ev CommandEvent) {
	watcher.mu.Lock()
	watcher.queue = append(watcher.queue, ev)
	watcher.mu.Unlock()
	select {
	case watcher.wake <- struct{}{}:
	default:
	}
}

// take returns the events queued for the watch, oldest first, and empties the queue.
func (watcher *commandWatcher) take() []CommandEvent {
	watcher.mu.Lock()
	defer watcher.mu.Unlock()
	queued := watcher.queue
	watcher.queue = nil
	return queued
}

// commandTail is the kept bytes of one output stream of a command run: data, whose first byte is at offset from.
type commandTail struct {
	data []byte
	from int64
}

// Watch sends the events of the command run id that follow the offsets from, and returns once it has sent the run's end.
// It sends the run's current state first: its latest queued or running event, or else the state its stored row gives (see
// openWatch). Then it sends each event published after that. It sends each stream's output from its offset in from: while
// the run runs, the live output its holder publishes, and once it has ended, the tails its end stored, each from the
// offset its tail starts at. A stream whose kept bytes start past the offset in from is sent from its oldest kept byte,
// and bytes before the offset are never sent again. Each CommandOutput carries the offset of its first byte. An id that
// names no command run is ErrCommandNotFound. An error from send ends the watch with that error, and the offsets it
// reached are the ones a watch taken up again needs.
func (c *CommandRuns) Watch(ctx context.Context, id string, from CommandOffsets, send func(CommandEvent) error) error {
	return c.watch(ctx, id, from, send, nil)
}

// watch is Watch, with ticks as the times a watch of a run with a holder reads its live output and stored row again. A
// nil ticks is a ticker that fires every commandWatchEvery, started once the run has a holder to read.
func (c *CommandRuns) watch(
	ctx context.Context, id string, from CommandOffsets, send func(CommandEvent) error, ticks <-chan time.Time,
) error {
	row, err := commandRunRow(id)
	if err != nil {
		return err
	}
	watcher, state, err := c.openWatch(ctx, row)
	if err != nil {
		return err
	}
	defer c.closeWatch(watcher)
	if state != nil {
		if sendErr := send(*state); sendErr != nil {
			return sendErr
		}
	}
	var ticker *time.Ticker
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	sent := from
	for {
		stored, readErr := c.cfg.Store.CommandRunByID(ctx, row)
		if readErr != nil {
			return fmt.Errorf("watch %s: %w", commandRunID(row), readErr)
		}
		if stored.State == store.CommandEnded {
			return c.sendEnd(ctx, watcher, stored, &sent, send)
		}
		if ticks == nil && stored.State == store.CommandRunning && stored.Holder != "" {
			ticker = time.NewTicker(commandWatchEvery)
			ticks = ticker.C
		}
		if sendErr := c.sendRunning(ctx, watcher, stored, &sent, send); sendErr != nil {
			return sendErr
		}
		if waitErr := await(ctx, row, watcher, ticks); waitErr != nil {
			return waitErr
		}
	}
}

// await waits until an event is queued for watcher, a tick comes, or ctx ends. It returns the error the watch of row returns
// when ctx ends, and nil otherwise.
func await(ctx context.Context, row int64, watcher *commandWatcher, ticks <-chan time.Time) error {
	select {
	case <-watcher.wake:
	case <-ticks:
	case <-ctx.Done():
		return fmt.Errorf("watch %s: %w", commandRunID(row), ctx.Err())
	}
	return nil
}

// openWatch registers a watch of the command run of row, and returns the watch with the state event it sends first, or nil
// for none. The latest event and the stored row are read under c.mu, with the watch registered, so an event published after
// this is queued to the watch, and one published before it is either the latest event or not a state at all.
//
// A run this instance is running sends nothing of its own state: its launch published the state before this watch, or
// publishes it to the queue. A run this instance has not launched gives its state from the stored row, which is its
// running state when it ran on a machine. A queued run this instance has not launched sends nothing: its launch queues
// it, and publishes its queued events.
func (c *CommandRuns) openWatch(ctx context.Context, row int64) (*commandWatcher, *CommandEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, err := c.cfg.Store.CommandRunByID(ctx, row)
	if errors.Is(err, store.ErrCommandRunNotFound) {
		return nil, nil, fmt.Errorf("%w: %s", ErrCommandNotFound, commandRunID(row))
	}
	if err != nil {
		return nil, nil, fmt.Errorf("watch %s: %w", commandRunID(row), err)
	}
	if stored.Producer != 0 {
		row = stored.Producer
	}
	watcher := &commandWatcher{physical: row, wake: make(chan struct{}, 1)}
	if c.watchers == nil {
		c.watchers = map[int64]map[*commandWatcher]struct{}{}
	}
	if c.watchers[row] == nil {
		c.watchers[row] = map[*commandWatcher]struct{}{}
	}
	c.watchers[row][watcher] = struct{}{}
	if stored.State == store.CommandEnded && stored.Producer != 0 {
		return watcher, nil, nil
	}
	if latest, ok := c.latest[row]; ok {
		return watcher, &latest, nil
	}
	if _, launched := c.running[row]; launched || stored.Machine == "" {
		return watcher, nil, nil
	}
	return watcher, &CommandEvent{Running: &CommandRunning{Machine: stored.Machine}}, nil
}

// closeWatch removes watcher from the watches open on the command run of row.
func (c *CommandRuns) closeWatch(watcher *commandWatcher) {
	c.mu.Lock()
	defer c.mu.Unlock()
	row := watcher.physical
	delete(c.watchers[row], watcher)
	if len(c.watchers[row]) == 0 {
		delete(c.watchers, row)
	}
}

// publish sends ev to each watch open on the command run id, and remembers the run's latest queued or running event,
// which a watch that opens later sends first.
func (c *CommandRuns) publish(id int64, ev CommandEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ev.Queued != nil || ev.Running != nil {
		if c.latest == nil {
			c.latest = map[int64]CommandEvent{}
		}
		c.latest[id] = ev
	}
	for watcher := range c.watchers[id] {
		watcher.push(ev)
	}
}

// sendRunning sends the events queued for watcher, then, for a run that runs, the output its holder publishes in its
// directory. A run with no holder yet, or a holder that has published no output, sends no output.
func (c *CommandRuns) sendRunning(
	ctx context.Context,
	watcher *commandWatcher,
	stored store.CommandRun,
	sent *CommandOffsets,
	send func(CommandEvent) error,
) error {
	if stored.State != store.CommandRunning || stored.Holder == "" {
		return sendQueued(watcher, send)
	}
	host, err := c.cfg.Hosts.Host(stored.Host)
	if err != nil {
		return fmt.Errorf("watch %s: %w", commandRunID(stored.ID), err)
	}
	live, err := hostexec.ReadLive(ctx, host, stored.Holder)
	if errors.Is(err, fs.ErrNotExist) {
		return sendQueued(watcher, send)
	}
	if err != nil {
		return fmt.Errorf("watch %s: %w", commandRunID(stored.ID), err)
	}
	// The run's running event was queued before its holder could publish: the child starts after that event, and the
	// holder publishes after the child starts. So the events queued are taken after the live output is read.
	if queueErr := sendQueued(watcher, send); queueErr != nil {
		return queueErr
	}
	return sendOutput(send, sent,
		commandTail{data: []byte(live.Stdout), from: streamFrom(live.StdoutBytes, len(live.Stdout))},
		commandTail{data: []byte(live.Stderr), from: streamFrom(live.StderrBytes, len(live.Stderr))},
	)
}

// sendEnd sends the events queued for watcher, then the tails stored with the end of stored from the offsets sent, and
// then the run's end.
func (c *CommandRuns) sendEnd(
	ctx context.Context,
	watcher *commandWatcher,
	stored store.CommandRun,
	sent *CommandOffsets,
	send func(CommandEvent) error,
) error {
	physical := stored.ID
	if stored.Producer != 0 && !stored.Fenced {
		physical = stored.Producer
	}
	_, pair, feedbackErr := c.cfg.Store.LastAttempt(ctx, commandRunID(physical))
	if feedbackErr != nil {
		return fmt.Errorf("watch feedback: %w", feedbackErr)
	}
	if err := sendQueued(watcher, send); err != nil {
		return err
	}
	if err := sendOutput(send, sent,
		commandTail{data: stored.End.Stdout, from: stored.End.StdoutFrom},
		commandTail{data: stored.End.Stderr, from: stored.End.StderrFrom},
	); err != nil {
		return err
	}
	return send(CommandEvent{Ended: &CommandEnded{
		State: stored.End.State, Exit: stored.End.Exit, Reason: stored.End.Reason,
		Feedback: fleet.PublicPair(pair, true),
	}})
}

// sendQueued sends the events queued for watcher, in the order they were published. An ended event is not sent here: the
// watch sends the run's end from its stored row, which holds the end the event announces.
func sendQueued(watcher *commandWatcher, send func(CommandEvent) error) error {
	for _, ev := range watcher.take() {
		if ev.Ended != nil {
			continue
		}
		if err := send(ev); err != nil {
			return err
		}
	}
	return nil
}

// sendOutput sends the output of each stream, stdout then stderr, from the offsets sent, and advances sent past what it
// sent.
func sendOutput(send func(CommandEvent) error, sent *CommandOffsets, stdout, stderr commandTail) error {
	var err error
	if sent.Stdout, err = sendTail(send, commandStdout, stdout, sent.Stdout); err != nil {
		return err
	}
	sent.Stderr, err = sendTail(send, commandStderr, stderr, sent.Stderr)
	return err
}

// sendTail sends the bytes of tail of stream from the offset from, in pieces of at most commandWatchChunk. Bytes before
// the tail's first byte are not in it, so a from before that is sent from the tail's first byte. It returns the offset
// after the last byte sent, which is from when the tail holds nothing past from.
func sendTail(send func(CommandEvent) error, stream string, tail commandTail, from int64) (int64, error) {
	end := tail.from + int64(len(tail.data))
	if from >= end {
		return from, nil
	}
	offset := max(from, tail.from)
	data := tail.data[offset-tail.from:]
	for len(data) > 0 {
		n := min(len(data), commandWatchChunk)
		if err := send(
			CommandEvent{Output: &CommandOutput{Stream: stream, Offset: offset, Data: data[:n]}},
		); err != nil {
			return offset, err
		}
		offset += int64(n)
		data = data[n:]
	}
	return offset, nil
}
