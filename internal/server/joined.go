package server

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientsend"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Resolve the row and membership together before reading events. A reserved
// address can still belong to an ordinary session created before reservation.
func (w *sessionWatch) prepareHistory(ctx context.Context) error {
	if w.threads == nil || !protocol.ServiceThread(w.id) {
		return nil
	}
	kind, err := w.reader.SessionKind(ctx, w.id)
	if err != nil && !errors.Is(err, store.ErrNoEngineSession) {
		return sessionReadError(err)
	}
	if err == nil && kind != store.KindService {
		return nil
	}
	row, ids, err := w.serviceProjection(ctx)
	if err != nil {
		return err
	}
	return w.useHistory(ctx, row, ids)
}

func (w *sessionWatch) serviceProjection(ctx context.Context) (*v1.HeadlessSession, []string, error) {
	result, err := w.threads.Project(ctx, connect.NewRequest(&enginev1.ProjectRequest{Id: w.id}))
	if err != nil {
		return nil, nil, listError(connect.CodeUnavailable, "service status unavailable")
	}
	for _, row := range result.Msg.Threads {
		if row.Id == w.id {
			return row, result.Msg.HistoryIds, nil
		}
	}
	return nil, nil, sessionNotFound()
}

func (w *sessionWatch) useHistory(ctx context.Context, row *v1.HeadlessSession, ids []string) error {
	scheduler := protocol.ServiceID("scheduler")
	if w.id == scheduler {
		ids = nil
	} else if len(ids) == 0 {
		ids = []string{w.id}
	}
	if len(ids) > 0 && (!slices.Contains(ids, w.id) || slices.Contains(ids, scheduler)) {
		return sessionNotFound()
	}
	reset := w.sent != nil && !slices.Equal(w.historyIDs, ids)
	// A cursor identifies an event, not the membership that produced the
	// saved view. Even a singleton today may have included another Shipper.
	// Resume incrementally only if no foreign items existed at that cursor.
	if w.sent == nil && w.after > 0 && w.id != scheduler {
		var err error
		reset, err = w.reader.OtherShipperHistory(ctx, w.id, scheduler, w.after)
		if err != nil {
			return sessionReadError(err)
		}
	}
	if reset {
		*w = sessionWatch{
			reader:  w.reader,
			threads: w.threads,
			steps:   w.steps,
			home:    w.home,
			now:     w.now,
			id:      w.id,
			limit:   w.limit,
		}
	}
	w.service = row
	w.historyIDs = slices.Clone(ids)
	return nil
}

func (w *sessionWatch) history(ctx context.Context, after int64) (store.EngineHistory, error) {
	var page store.EngineHistory
	var err error
	if len(w.historyIDs) == 0 {
		page, err = w.reader.EngineHistory(ctx, w.id, after, eventPageSize)
		if w.emptyThread(err) {
			return store.EngineHistory{Kind: store.KindService}, nil
		}
	} else {
		page.Kind = store.KindService
		page.Events, err = w.reader.ServiceEventsAfter(ctx, w.historyIDs, after, eventPageSize)
	}
	if err != nil {
		return store.EngineHistory{}, sessionReadError(err)
	}
	return page, nil
}

func (w *sessionWatch) eventsBefore(ctx context.Context, before int64) (store.EngineEventPage, error) {
	var page store.EngineEventPage
	var err error
	if len(w.historyIDs) == 0 {
		page, err = w.reader.EngineEventsBefore(ctx, w.id, before, eventPageSize)
		if w.emptyThread(err) {
			return store.EngineEventPage{Kind: store.KindService}, nil
		}
	} else {
		page.Kind = store.KindService
		page.Events, err = w.reader.ServiceEventsBefore(ctx, w.historyIDs, before, eventPageSize)
	}
	if err != nil {
		return store.EngineEventPage{}, sessionReadError(err)
	}
	return page, nil
}

func (w *sessionWatch) markMessages(ctx context.Context, items []*v1.ConversationItem) error {
	ids := w.historyIDs
	if len(ids) == 0 {
		ids = []string{w.id}
	}
	targets := make([]string, 0, len(ids))
	for _, id := range ids {
		targets = append(targets, clientsend.SessionTarget(id))
	}
	return withClientMessages(ctx, w.reader, targets, items)
}
