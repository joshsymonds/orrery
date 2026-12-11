package main

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// startStacksPrefix starts the name of each stacks file a start writes when it is not READY by flightThreshold.
const startStacksPrefix = "start-stacks-"

// Log messages of a start watch: the stacks it writes, with their path, and a write that fails.
const (
	startStacksMsg       = "start slow, goroutine stacks written"
	startStacksFailedMsg = "start slow, goroutine stacks not written"
)

// startWatchDelay is how long the start watch waits after serve starts: flightThreshold less the time already gone on
// the options' clock since opts.started. A serve that run did not start has no opts.started, so its start is taken to
// be now, and the watch gets the whole threshold.
func startWatchDelay(opts options) time.Duration {
	now := opts.flightNow()
	started := opts.started
	if started.IsZero() {
		started = now
	}
	return max(flightThreshold-now.Sub(started), 0)
}

// watchStart arms the start watch. Unless the watch ends first, its timer calls the watch after delay, and the watch
// writes every goroutine's stack once to a new file in dir and logs the file's path. A write that fails is logged. arm
// arms the timer and returns its stop, and time.AfterFunc is used when arm is nil. The returned func ends the watch,
// and returns once a write already under way has finished: READY ends it, and so does serve's return.
func watchStart(
	ctx context.Context,
	logger *slog.Logger,
	dir string,
	delay time.Duration,
	arm func(time.Duration, func()) func() bool,
) func() {
	if arm == nil {
		arm = func(d time.Duration, fire func()) func() bool {
			return time.AfterFunc(d, fire).Stop
		}
	}
	var mu sync.Mutex
	ended := false
	stop := arm(delay, func() {
		mu.Lock()
		defer mu.Unlock()
		if ended {
			return
		}
		ended = true
		path, err := writeStacks(dir, startStacksPrefix)
		if err != nil {
			logger.ErrorContext(ctx, startStacksFailedMsg, "error", err)
			return
		}
		logger.WarnContext(ctx, startStacksMsg, "path", path)
	})
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if ended {
			return
		}
		ended = true
		stop()
	}
}
