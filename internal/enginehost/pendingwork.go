package enginehost

import (
	"context"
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

// Pass is one pass over the pending work's ends. It satisfies CallerPass. It is a stub that sends nothing yet.
func (*PendingWorkEvents) Pass(context.Context) error {
	return nil
}
