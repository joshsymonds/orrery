package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// resolved is the state of the notice that tells the owner a warden's standing notice no longer holds.
const resolved = "resolved"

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

// wardenAlerts is the part of the alert inbox a warden's notice is read and changed through: the newest alert of a key,
// and a change of an alert's body in place, which alerts no one. *alertinbox.Inbox satisfies it.
type wardenAlerts interface {
	Newest(ctx context.Context, key notice.Key) (store.AlertRow, bool, error)
	Change(ctx context.Context, id, body string) error
}

// wardenOwner is how the wardens reach the owner (enginehost.WardenOwner). A warden's notice is keyed as the alert of
// the warden's name, such as "queue warden on <host>", and titled with that name and the cause it was told under (see
// wardenNotice). The notice that stands for a warden is the newest alert of its key while that alert is firing, read
// from the store through alerts, so it outlives a restart. Without alerts, as without a store, no notice stands and
// each tell is routed anew. A read or a change that fails is logged to logger.
type wardenOwner struct {
	router enginehost.Router
	alerts wardenAlerts
	logger *slog.Logger
}

// Told returns the notice that stands for warden, and false when none stands.
func (o wardenOwner) Told(ctx context.Context, warden string) (enginehost.WardenTold, bool) {
	told, _, standing := o.standing(ctx, warden)
	return told, standing
}

// standing returns the notice that stands for warden, with the id of its alert, and false when none stands: the newest
// alert of the warden's key is not firing, the key has no alert, or it cannot be read. An alert the owner has seen
// still stands, since what it says has not cleared.
func (o wardenOwner) standing(ctx context.Context, warden string) (enginehost.WardenTold, string, bool) {
	if o.alerts == nil {
		return enginehost.WardenTold{}, "", false
	}
	row, found, err := o.alerts.Newest(ctx, notice.Key{Alert: warden})
	if err != nil {
		o.logger.ErrorContext(ctx, "read a warden's standing notice", "warden", warden, "error", err)
		return enginehost.WardenTold{}, "", false
	}
	if !found || row.State != firing {
		return enginehost.WardenTold{}, "", false
	}
	told := enginehost.WardenTold{Cause: wardenCause(warden, row.Title), Text: row.Body, At: time.Unix(row.Time, 0)}
	return told, row.ID, true
}

// Tell tells the owner text under cause, and reports whether the owner was alerted. A tell under the cause of the notice
// that stands for warden changes that notice's body to text in place, which raises no alert and sends no push. Any
// other tell routes one firing notice, which supersedes the notice that stood and pushes once.
func (o wardenOwner) Tell(ctx context.Context, warden, cause, text string) bool {
	if told, id, standing := o.standing(ctx, warden); standing && told.Cause == cause {
		if err := o.alerts.Change(ctx, id, text); err != nil {
			o.logger.ErrorContext(ctx, "change a warden's standing notice", "warden", warden, "error", err)
		}
		return false
	}
	o.router.Notify(ctx, wardenNotice(warden, cause, firing, text))
	return true
}

// Clear tells the owner that the notice that stands for warden no longer holds, with text, and reports whether one
// stood. It routes one resolved notice under the standing notice's cause, which supersedes it and pushes once, so the
// next read finds no notice standing. When none stands it routes nothing.
func (o wardenOwner) Clear(ctx context.Context, warden, text string) bool {
	told, _, standing := o.standing(ctx, warden)
	if !standing {
		return false
	}
	o.router.Notify(ctx, wardenNotice(warden, told.Cause, resolved, text))
	return true
}

// wardenTitle is the title of the notice of warden told under cause: the warden's name, then the cause. A notice with no
// cause is titled with the name alone.
func wardenTitle(warden, cause string) string {
	if cause == "" {
		return warden
	}
	return warden + ": " + cause
}

// wardenCause is the cause the notice of warden titled title was told under, as wardenTitle wrote it, and "" for a
// title that names none.
func wardenCause(warden, title string) string {
	cause, _ := strings.CutPrefix(title, warden+": ")
	if cause == title {
		return ""
	}
	return cause
}

// wardenNotice is the notice of warden under cause in state, firing for a tell and resolved for a cleared one. It is
// keyed as the alert of the warden's name, and titled with the name and the cause, so the newest alert of the key says
// what stands for the warden and under what cause. A resolved notice's title ends ", cleared", so the owner reads that
// it cleared before opening it. Its desk notice carries the state, which the alert keeps, and its desk body and its
// push summary are text, the warden's words and then the board it read. It offers no choice, and it is never watched
// or judged.
func wardenNotice(warden, cause, state, text string) route.Notice {
	title := wardenTitle(warden, cause)
	if state == resolved {
		title += ", cleared"
	}
	return route.Notice{
		Key:   notice.Key{Alert: warden},
		State: state,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{State: state, Title: title, Body: text}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: title, State: protocol.State(state), Summary: text}, nil
		},
	}
}
