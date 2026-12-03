package enginehost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// failureUnavailableMessage is the message every Failures RPC is refused with when there is no failure ledger.
const failureUnavailableMessage = "failure ledger unavailable"

// FailureStore is the set of failure ledger operations the Failures service answers with. *store.Store satisfies it.
type FailureStore interface {
	FailureItems(ctx context.Context, repository string) ([]store.FailureItem, error)
	FailureItemOccurrences(ctx context.Context, id int64) (store.FailureItem, []store.FailureOccurrence, error)
	SetFailureState(ctx context.Context, id int64, state, words string, at time.Time) error
}

// failureService implements the Failures RPCs over ledger. A nil ledger answers every RPC as unavailable. now is the
// clock a reopened item's change time is read from.
type failureService struct {
	enginev1connect.UnimplementedFailuresHandler
	ledger FailureStore
	now    func() time.Time
}

// ready returns the refusal every Failures RPC gets when there is no failure ledger.
func (s *failureService) ready() error {
	if s.ledger == nil {
		return refuseEpic(connect.CodeUnavailable, failureUnavailableMessage)
	}
	return nil
}

// ListFailures returns the items of the repository the request names, or of every repository when it names none, most
// recently changed first.
func (s *failureService) ListFailures(
	ctx context.Context,
	req *connect.Request[v1.ListFailuresRequest],
) (*connect.Response[v1.ListFailuresResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	items, err := s.ledger.FailureItems(ctx, req.Msg.GetRepository())
	if err != nil {
		return nil, epicStoreError(err)
	}
	return connect.NewResponse(&v1.ListFailuresResponse{Items: epicMap(items, failureItemOf)}), nil
}

// GetFailure returns the item the request names, with its occurrences, oldest first. An id no item has is refused as
// NotFound.
func (s *failureService) GetFailure(
	ctx context.Context,
	req *connect.Request[v1.GetFailureRequest],
) (*connect.Response[v1.GetFailureResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetItem()
	item, occurrences, err := s.ledger.FailureItemOccurrences(ctx, id)
	if err != nil {
		return nil, failureItemError(err, id)
	}
	return connect.NewResponse(&v1.GetFailureResponse{
		Item:        failureItemOf(item),
		Occurrences: epicMap(occurrences, failureOccurrenceOf),
	}), nil
}

// ReopenFailure moves the item the request names to open with the words the request gives, and returns the item. The
// words must not be blank, and an id no item has is refused as NotFound.
func (s *failureService) ReopenFailure(
	ctx context.Context,
	req *connect.Request[v1.ReopenFailureRequest],
) (*connect.Response[v1.ReopenFailureResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id, words := req.Msg.GetItem(), req.Msg.GetWords()
	if isBlank(words) {
		return nil, refuseBlank("words")
	}
	if err := s.ledger.SetFailureState(ctx, id, store.FailureOpen, words, s.now()); err != nil {
		return nil, failureItemError(err, id)
	}
	item, _, err := s.ledger.FailureItemOccurrences(ctx, id)
	if err != nil {
		return nil, failureItemError(err, id)
	}
	return connect.NewResponse(&v1.ReopenFailureResponse{Item: failureItemOf(item)}), nil
}

// SetFailure is not served yet: every SetFailure is refused as unimplemented.
func (s *failureService) SetFailure(
	_ context.Context,
	_ *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	return nil, connect.NewError(
		connect.CodeUnimplemented,
		errors.New("orrery.engine.v1.Failures.SetFailure is not implemented"),
	)
}

// failureItemError maps an error from the ledger about the item id to a Connect error: an item no one holds is
// NotFound, and any other error is internal.
func failureItemError(err error, id int64) error {
	if errors.Is(err, store.ErrFailureItemNotFound) {
		return refuseEpic(connect.CodeNotFound, fmt.Sprintf("item: no failure item %d", id))
	}
	return epicStoreError(err)
}

// failureItemOf returns item as its message. Its newest occurrence is set only when the item has one.
func failureItemOf(item store.FailureItem) *v1.FailureItem {
	out := &v1.FailureItem{
		Id:         item.ID,
		Repository: item.Repository,
		Identity: &v1.FailureIdentity{
			Package:     item.Identity.Package,
			Test:        item.Identity.Test,
			File:        item.Identity.File,
			Sign:        item.Identity.Sign,
			Kind:        item.Identity.Kind,
			Description: item.Identity.Description,
		},
		State:           item.State,
		Words:           item.Words,
		OccurrenceCount: int64(item.Occurrences),
		Created:         item.Created.Unix(),
		Changed:         item.Changed.Unix(),
	}
	if item.Occurrences > 0 {
		out.Newest = failureOccurrenceOf(item.Newest)
	}
	return out
}

// failureOccurrenceOf returns occurrence as its message.
func failureOccurrenceOf(occurrence store.FailureOccurrence) *v1.FailureOccurrence {
	return &v1.FailureOccurrence{
		Id:          occurrence.ID,
		Epic:        occurrence.Epic,
		Source:      occurrence.Source,
		Commit:      occurrence.Commit,
		Ruling:      occurrence.Ruling,
		KeyLines:    occurrence.KeyLines,
		Description: occurrence.Description,
		Created:     occurrence.Created.Unix(),
	}
}
