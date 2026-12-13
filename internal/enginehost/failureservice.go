package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	FailureItems(ctx context.Context, filter store.FailureFilter) ([]store.FailureItem, error)
	FailureItemOccurrences(ctx context.Context, id int64) (store.FailureItem, []store.FailureOccurrence, error)
	SetFailure(ctx context.Context, id int64, change store.FailureStateChange, at time.Time) error
	CallerSession(ctx context.Context, caller store.EpicCaller) (string, bool, error)
}

// failureService implements the Failures RPCs over ledger. A nil ledger answers every RPC as unavailable. now is the
// clock a set item's change time is read from.
type failureService struct {
	enginev1connect.UnimplementedFailuresHandler
	ledger  FailureStore
	signals SignalAccess
	now     func() time.Time
}

// ready returns the refusal every Failures RPC gets when there is no failure ledger.
func (s *failureService) ready() error {
	if s.ledger == nil {
		return refuseEpic(connect.CodeUnavailable, failureUnavailableMessage)
	}
	return nil
}

// ListFailures returns the items of the repository the request names, or of every repository when it names none, only
// the open ones when the request sets open, and only those whose package, test, file, sign, kind or description holds
// the request's search, compared without case, when it gives one, only those of the request's kind, compared without
// case, when it gives one, most recently changed first (store.FailureFilter).
func (s *failureService) ListFailures(
	ctx context.Context,
	req *connect.Request[v1.ListFailuresRequest],
) (*connect.Response[v1.ListFailuresResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	scope, err := s.failureScope(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	repository := req.Msg.GetRepository()
	if !scope.Fleet {
		if repository != "" && !scope.allows(repository) {
			return nil, signalDenied()
		}
		repository = scope.Project
	}
	items, err := s.ledger.FailureItems(ctx, store.FailureFilter{
		Repository: repository, Open: req.Msg.GetOpen(), Kind: req.Msg.GetKind(),
		Search: req.Msg.GetSearch(),
	})
	if err != nil {
		return nil, refuseEpic(connect.CodeInternal, "failure list unavailable")
	}
	out := &v1.ListFailuresResponse{Items: epicMap(items, failureItemOf)}
	sanitize(out)
	return connect.NewResponse(out), nil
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
	scope, err := s.failureScope(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id := req.Msg.GetItem()
	item, occurrences, err := s.ledger.FailureItemOccurrences(ctx, id)
	if !scope.Fleet && (err != nil || !scope.allows(item.Repository)) {
		return nil, signalDenied()
	}
	if err != nil {
		if errors.Is(err, store.ErrFailureItemNotFound) {
			return nil, failureItemError(err, id)
		}
		return nil, refuseEpic(connect.CodeInternal, "failure unavailable")
	}
	out := &v1.GetFailureResponse{
		Item:        failureItemOf(item),
		Occurrences: epicMap(occurrences, failureOccurrenceOf),
	}
	sanitize(out)
	return connect.NewResponse(out), nil
}

// SetFailure moves the item the request names to the state the request gives, with the words and the maker given, and
// returns the item as read back. The words must not be blank, and the maker must be one the caller may make (see
// makerOf). Only the owner, or a conversation that names a design and delegation, may set an item aside. An item no one
// holds is refused as NotFound, and the store's other refusals are refused as InvalidArgument or FailedPrecondition.
func (s *failureService) SetFailure(
	ctx context.Context,
	req *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id, state, words := req.Msg.GetItem(), req.Msg.GetState(), req.Msg.GetWords()
	if isBlank(words) {
		return nil, refuseBlank("words")
	}
	maker, err := s.makerOf(ctx, req.Header(), req.Msg.GetMaker())
	if err != nil {
		return nil, err
	}
	if state == store.FailureSetAside && !setAsideBy(maker) {
		return nil, refuseEpic(connect.CodePermissionDenied,
			"state: set_aside needs the owner, or a conversation that names a design and delegation")
	}
	change := store.FailureStateChange{State: state, Words: words, Epic: req.Msg.GetEpic(), Maker: maker}
	if err = s.ledger.SetFailure(ctx, id, change, s.now()); err != nil {
		return nil, setFailureError(err, req.Msg, maker)
	}
	item, _, err := s.ledger.FailureItemOccurrences(ctx, id)
	if err != nil {
		return nil, failureItemError(err, id)
	}
	return connect.NewResponse(&v1.SetFailureResponse{Item: failureItemOf(item)}), nil
}

// makerOf returns the maker a SetFailure call names, checked as stage.checkMaker checks a stage maker: the kind decides
// what the caller must be and what evidence the maker carries.
//
//   - owner_serve is the owner through serve's call, so the caller must resolve to no session.
//   - owner_conversation is the owner in the conversation, so the caller must resolve to a session and the maker must
//     quote the owner's words.
//   - conversation is the conversation deciding for the owner, so the caller must resolve to a session and the maker
//     must give the reason. It may name the design and delegation it rests on.
//
// The returned maker holds the session the caller resolved to and only the evidence its kind takes. A caller of the
// wrong kind is refused as permission denied, and a kind that is none of the three, or evidence it lacks, as an invalid
// argument.
func (s *failureService) makerOf(
	ctx context.Context, header http.Header, maker *v1.FailureMaker,
) (store.FailureMaker, error) {
	caller, _ := CallerOf(header)
	session, _, err := s.ledger.CallerSession(ctx, caller)
	if err != nil {
		return store.FailureMaker{}, epicStoreError(fmt.Errorf("resolve caller: %w", err))
	}
	kind := maker.GetKind()
	switch kind {
	case store.StageMakerOwnerServe:
		if session != "" {
			return store.FailureMaker{}, refuseEpic(connect.CodePermissionDenied,
				"maker: owner_serve is serve's call, which carries no session")
		}
		return store.FailureMaker{Kind: kind}, nil
	case store.StageMakerOwnerConversation:
		if session == "" {
			return store.FailureMaker{}, refuseEpic(connect.CodePermissionDenied, "caller: resolves to no session")
		}
		if isBlank(maker.GetQuote()) {
			return store.FailureMaker{}, refuseBlank("quote")
		}
		return store.FailureMaker{Kind: kind, Quote: maker.GetQuote(), Session: session}, nil
	case store.StageMakerConversation:
		if session == "" {
			return store.FailureMaker{}, refuseEpic(connect.CodePermissionDenied, "caller: resolves to no session")
		}
		if isBlank(maker.GetReason()) {
			return store.FailureMaker{}, refuseBlank("reason")
		}
		return store.FailureMaker{
			Kind: kind, Reason: maker.GetReason(), Session: session,
			Design: maker.GetDesign(), Delegation: maker.GetDelegation(),
		}, nil
	}
	return store.FailureMaker{}, refuseEpic(connect.CodeInvalidArgument,
		fmt.Sprintf("kind: %q is not owner_serve, owner_conversation or conversation", kind))
}

// setAsideBy reports whether maker may set an item aside: the owner, through serve or in the conversation, or a
// conversation that names the design and delegation it rests on.
func setAsideBy(maker store.FailureMaker) bool {
	switch maker.Kind {
	case store.StageMakerOwnerServe, store.StageMakerOwnerConversation:
		return true
	case store.StageMakerConversation:
		return maker.Design != "" && maker.Delegation != 0
	}
	return false
}

// setFailureError maps an error from the ledger's SetFailure of req, made by maker, to its Connect error: an item no
// one holds is NotFound, a state, epic or delegation the ledger refuses is refused as the request's own field, and any
// other error is internal.
func setFailureError(err error, req *v1.SetFailureRequest, maker store.FailureMaker) error {
	switch {
	case errors.Is(err, store.ErrFailureItemNotFound):
		return failureItemError(err, req.GetItem())
	case errors.Is(err, store.ErrFailureStateUnknown):
		return refuseEpic(connect.CodeInvalidArgument,
			fmt.Sprintf("state: %q is not open, fixing, closed or set_aside", req.GetState()))
	case errors.Is(err, store.ErrFailureEpicState):
		return refuseEpic(connect.CodeInvalidArgument,
			"epic: fixing names the epic fixing the item, and only fixing names one")
	case errors.Is(err, store.ErrNoEpic):
		return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("epic: no epic %s", req.GetEpic()))
	case errors.Is(err, store.ErrFailureDelegationNotFound):
		return refuseEpic(connect.CodeFailedPrecondition,
			fmt.Sprintf("maker: design %s holds no delegation %d", maker.Design, maker.Delegation))
	default:
		return epicStoreError(err)
	}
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
		FixingEpic:      item.FixingEpic,
		Maker:           failureMakerOf(item.Maker),
	}
	if item.Occurrences > 0 {
		out.Newest = failureOccurrenceOf(item.Newest)
	}
	return out
}

// failureMakerOf returns maker as its message, and nil when no maker moved the item to its state, as for an item no
// SetFailure has moved.
func failureMakerOf(maker store.FailureMaker) *v1.FailureMaker {
	if maker.Kind == "" {
		return nil
	}
	return &v1.FailureMaker{
		Kind: maker.Kind, Quote: maker.Quote, Reason: maker.Reason, Design: maker.Design,
		Delegation: maker.Delegation, DelegationWords: maker.DelegationWords,
	}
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

func (s *failureService) failureScope(ctx context.Context, header http.Header) (SignalScope, error) {
	if s.signals.Resolve == nil {
		return SignalScope{Fleet: true}, nil
	}
	caller, ok := CallerOf(header)
	if !ok {
		return SignalScope{}, signalDenied()
	}
	scope, err := s.signals.Resolve(ctx, caller)
	if err != nil || scope.Session == "" || !scope.Fleet && scope.Project == "" {
		return SignalScope{}, signalDenied()
	}
	return scope, nil
}
