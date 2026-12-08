package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// wardenAlert heads the alert a warden's tell is keyed by. The alert names the host whose queue the warden reads.
const wardenAlert = "queue warden on "

// exceptionalTasksRelay hands the exceptional runs the warden rules on that name a task to the runner set once startFlow
// builds the build runner, which is after the warden resumes. Until then a call waits for set, and a call whose
// context ends first returns that context's error. It is safe from any goroutine. The zero value is ready to use.
type exceptionalTasksRelay struct {
	once  sync.Once
	ready chan struct{}
	tasks enginehost.ExceptionalTasks
}

// readyChan returns the channel that set closes once it has made the tasks.
func (r *exceptionalTasksRelay) readyChan() chan struct{} {
	r.once.Do(func() { r.ready = make(chan struct{}) })
	return r.ready
}

// set makes tasks the runner the calls carry out their rulings through, and releases the calls that wait for it. It is
// called once.
func (r *exceptionalTasksRelay) set(tasks enginehost.ExceptionalTasks) {
	r.tasks = tasks
	close(r.readyChan())
}

// Exceptional carries the ruling on run out through the runner once one is set, and returns the ruling's error.
func (r *exceptionalTasksRelay) Exceptional(ctx context.Context, run enginehost.ExceptionalRun) error {
	select {
	case <-r.readyChan():
	case <-ctx.Done():
		return fmt.Errorf("exceptional run %s waits for the build runner: %w", run.Run.Grant, ctx.Err())
	}
	if err := r.tasks.Exceptional(ctx, run); err != nil {
		return fmt.Errorf("exceptional run %s: %w", run.Run.Grant, err)
	}
	return nil
}

// wardenOwner is how a warden tells the owner of a host what it has seen: each tell is one notice through router.
type wardenOwner struct {
	router enginehost.Router
}

// Tell routes the notice of a tell about host, with the warden's words and the board it read (see wardenNotice).
func (o wardenOwner) Tell(ctx context.Context, host, words, board string) {
	o.router.Notify(ctx, wardenNotice(host, words, board))
}

// wardenNotice is the notice of a warden's tell about host. It is keyed as the alert "queue warden on <host>" and is
// firing, as registryNotice is. Its desk body and its push summary carry the warden's words, then the board it read. It
// offers no choice, and it is never watched or judged.
func wardenNotice(host, words, board string) route.Notice {
	title := wardenAlert + host
	text := words + "\n" + board
	return route.Notice{
		Key:   notice.Key{Alert: title},
		State: firing,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{Title: title, Body: text}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: title, State: protocol.State(firing), Summary: text}, nil
		},
	}
}
