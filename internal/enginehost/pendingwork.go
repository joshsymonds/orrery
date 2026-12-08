package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/store"
)

// WorkKind is a kind of pending work whose end the caller events deliver. Name is the kind, as store.PendingWork.Kind
// names it. EndBlock returns the text of the block that tells the caller the work of the kind ended.
type WorkKind struct {
	Name     string
	EndBlock func(context.Context, store.PendingWork) (string, error)
}

// PendingWorkStore is the store the pending-work events read the owed ends from. *store.Store satisfies it.
type PendingWorkStore interface {
	OwedWork(ctx context.Context) ([]store.OwedWork, error)
}

// PendingWorkEventsConfig configures a PendingWorkEvents. Store lists the ended work whose end is owed. Sender sends each
// end to its caller. Kinds are the kinds of work the events cover. A nil Logger discards.
type PendingWorkEventsConfig struct {
	Store  PendingWorkStore
	Sender *CallerSender
	Kinds  []WorkKind
	Logger *slog.Logger
}

// PendingWorkEvents sends the end of each piece of pending work to the session that waits on it, as a caller event,
// through a CallerPass.
type PendingWorkEvents struct {
	store  PendingWorkStore
	sender *CallerSender
	kinds  []WorkKind
	logger *slog.Logger
}

// NewPendingWorkEvents returns a PendingWorkEvents configured by cfg.
func NewPendingWorkEvents(cfg PendingWorkEventsConfig) *PendingWorkEvents {
	return &PendingWorkEvents{store: cfg.Store, sender: cfg.Sender, kinds: cfg.Kinds, logger: cfg.Logger}
}

// Pass is one pass over the pending work's ends. It satisfies CallerPass. It sends the end of each owed row to its
// caller through CallerSender.SendStepEnd, with the text its registered WorkKind renders. A row whose kind is not
// registered stays owed, and the pass goes on to the other rows. It returns the read error of the owed work, or else
// the errors of the rows that failed, joined.
func (p *PendingWorkEvents) Pass(ctx context.Context) error {
	owed, err := p.store.OwedWork(ctx)
	if err != nil {
		return fmt.Errorf("read owed work: %w", err)
	}
	errs := make([]error, 0, len(owed))
	for _, row := range owed {
		errs = append(errs, p.send(ctx, row))
	}
	return errors.Join(errs...)
}

// send renders the end of row with the WorkKind registered under its kind, and sends it to its caller. It returns the
// error of the render or of the send, and names the kind when no kind is registered.
func (p *PendingWorkEvents) send(ctx context.Context, row store.OwedWork) error {
	kind, ok := p.kindNamed(row.Work.Kind)
	if !ok {
		return fmt.Errorf("pending work %s: no work kind registered under %q", row.Work.Work, row.Work.Kind)
	}
	text, err := kind.EndBlock(ctx, row.Work)
	if err != nil {
		return fmt.Errorf("render end of %s work %s: %w", row.Work.Kind, row.Work.Work, err)
	}
	if sendErr := p.sender.SendStepEnd(ctx, row.Caller, row.Work.Event, text); sendErr != nil {
		return fmt.Errorf(
			"send end of %s work %s to caller %s: %w", row.Work.Kind, row.Work.Work, row.Caller.ID, sendErr,
		)
	}
	return nil
}

// kindNamed returns the WorkKind registered under name, and false when none is.
func (p *PendingWorkEvents) kindNamed(name string) (WorkKind, bool) {
	for _, kind := range p.kinds {
		if kind.Name == name {
			return kind, true
		}
	}
	return WorkKind{}, false
}
