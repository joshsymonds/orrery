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

// designUnavailableMessage is the message every Designs RPC is refused with when there is no design store.
const designUnavailableMessage = "design store unavailable"

// designNotFoundMessage is the message a design no one holds is refused with.
const designNotFoundMessage = "design not found"

// DesignStore is the set of design operations the Designs service answers with. *store.Store satisfies it.
type DesignStore interface {
	CallerSession(ctx context.Context, caller store.EpicCaller) (string, bool, error)
	CreateDesign(ctx context.Context, design store.Design) error
	Design(ctx context.Context, id string) (store.DesignRecord, error)
	Designs(ctx context.Context) ([]store.DesignRecord, error)
	AddDesignEdge(ctx context.Context, designID, contract, after, reason string, at time.Time) error
	RemoveDesignEdge(ctx context.Context, designID, contract, after string, maker store.Maker, at time.Time) error
	SetDesignIdea(ctx context.Context, id string, idea store.DesignIdea) error
	AppendDesignLog(ctx context.Context, line store.DesignLogLine) error
}

// Designs is what orreryd's Designs service answers with. Now is the clock every stored time is read from: a design's
// creation and each starts-after edge it orders or removes.
type Designs struct {
	Store DesignStore
	Now   func() time.Time
	// Placement places each design's steps on the host they run on.
	Placement HostPlacer
}

// designService implements the Designs RPCs over designs. A nil designs answers the RPCs as unavailable.
type designService struct {
	enginev1connect.UnimplementedDesignsHandler
	designs  *Designs
	delivery bool
}

// ready returns the refusal every Designs RPC gets when there is no design store.
func (s *designService) ready() error {
	if s.designs == nil {
		return refuseEpic(connect.CodeUnavailable, designUnavailableMessage)
	}
	return nil
}

// CreateDesign stores a design with no contracts, at the clock's time, with the conversation of the sessions row the
// caller resolves to and the host its steps run on, as the Placement places the host the request names. It stores the
// request's idea and the times of its messages, written by that conversation at the clock's time. The id, the title and
// the idea must not be blank. The reply is the stored design read back.
func (s *designService) CreateDesign(
	ctx context.Context,
	req *connect.Request[v1.CreateDesignRequest],
) (*connect.Response[v1.CreateDesignResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id, title, idea := req.Msg.GetId(), req.Msg.GetTitle(), req.Msg.GetIdea()
	if isBlank(id) {
		return nil, refuseBlank("id")
	}
	if isBlank(title) {
		return nil, refuseBlank("title")
	}
	if isBlank(idea) {
		return nil, refuseBlank("idea")
	}
	host, err := s.placeHost(req.Msg.GetHost())
	if err != nil {
		return nil, err
	}
	conversation, err := s.writerSession(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	at := s.designs.Now()
	err = s.designs.Store.CreateDesign(ctx, store.Design{
		ID: id, Title: title, Conversation: conversation, Host: host, Created: at, Delivery: s.delivery,
		Idea: store.DesignIdea{
			Text: idea, Messages: ideaTimes(req.Msg.GetMessages()), Writer: conversation, At: at,
		},
	})
	if errors.Is(err, store.ErrDesignExists) {
		return nil, refuseEpic(
			connect.CodeAlreadyExists,
			fmt.Sprintf("id: %s is already held by a design or a contract", id),
		)
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	if err = s.designs.Store.AppendDesignLog(ctx, store.DesignLogLine{
		Design: id, At: at.Unix(), Maker: store.LogMakerConversation, Session: conversation,
		What: "created", IDs: []string{id}, Words: idea,
	}); err != nil {
		return nil, epicStoreError(err)
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateDesignResponse{Design: stored}), nil
}

// GetDesign returns the design with its contracts.
func (s *designService) GetDesign(
	ctx context.Context,
	req *connect.Request[v1.GetDesignRequest],
) (*connect.Response[v1.GetDesignResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	stored, err := s.read(ctx, req.Msg.GetId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetDesignResponse{Design: stored}), nil
}

// ListDesigns returns every design, the contracts in no design included as designs of one.
func (s *designService) ListDesigns(
	ctx context.Context,
	_ *connect.Request[v1.ListDesignsRequest],
) (*connect.Response[v1.ListDesignsResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	records, err := s.designs.Store.Designs(ctx)
	if err != nil {
		return nil, epicStoreError(err)
	}
	return connect.NewResponse(&v1.ListDesignsResponse{Designs: epicMap(records, storedDesignOf)}), nil
}

// OrderDesign adds a starts-after edge from the contract to each contract in after, all of the design, each with the
// reason given, and logs the design's 'ordered' line. The contract and each after is a contract of the design or a
// draft that joins it. An edge already stored has its reason replaced when a reason is given. With remove set it
// removes the stored edge from the contract to each contract in after instead, ignoring the reason, and logs an
// 'unordered' line (order). The design, the contract and each after id must not be blank. An order with no after
// changes nothing and logs nothing. The reply is the design read back.
func (s *designService) OrderDesign(
	ctx context.Context,
	req *connect.Request[v1.OrderDesignRequest],
) (*connect.Response[v1.OrderDesignResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	design, contract, afters := req.Msg.GetDesign(), req.Msg.GetContract(), req.Msg.GetAfter()
	if isBlank(design) {
		return nil, refuseBlank("design")
	}
	if isBlank(contract) {
		return nil, refuseBlank("contract")
	}
	for i, after := range afters {
		if isBlank(after) {
			return nil, refuseBlank(fmt.Sprintf("after[%d]", i))
		}
	}
	// An order with no after changes no edge, so it logs nothing.
	if len(afters) > 0 {
		if err := s.order(ctx, req.Header(), req.Msg); err != nil {
			return nil, err
		}
	}
	stored, err := s.read(ctx, design)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.OrderDesignResponse{Design: stored}), nil
}

// SetDesignIdea replaces the idea of a design with the request's idea and messages, written now by the caller's session,
// and appends an 'idea written' line to the design's log once the idea is stored. The idea must not be blank, and a
// design no one holds is refused as not found. The reply is the design read back.
func (s *designService) SetDesignIdea(
	ctx context.Context,
	req *connect.Request[v1.SetDesignIdeaRequest],
) (*connect.Response[v1.SetDesignIdeaResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id, idea := req.Msg.GetDesign(), req.Msg.GetIdea()
	if isBlank(idea) {
		return nil, refuseBlank("idea")
	}
	conversation, err := s.writerSession(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	at := s.designs.Now()
	err = s.designs.Store.SetDesignIdea(ctx, id, store.DesignIdea{
		Text: idea, Messages: ideaTimes(req.Msg.GetMessages()), Writer: conversation, At: at,
	})
	if errors.Is(err, store.ErrNoDesign) {
		return nil, refuseEpic(connect.CodeNotFound, designNotFoundMessage)
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	if err = s.designs.Store.AppendDesignLog(ctx, store.DesignLogLine{
		Design: id, At: at.Unix(), Maker: store.LogMakerConversation, Session: conversation,
		What: "idea written", IDs: []string{id}, Words: idea,
	}); err != nil {
		return nil, epicStoreError(err)
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetDesignIdeaResponse{Design: stored}), nil
}

// ideaTimes returns the times of the unix seconds of an idea's messages, in the order given, or none for no messages.
func ideaTimes(seconds []int64) []time.Time {
	times := make([]time.Time, 0, len(seconds))
	for _, second := range seconds {
		times = append(times, time.Unix(second, 0))
	}
	return times
}

// placeHost returns the orrery name of the host a design that names named runs its steps on: the name the Placement
// places it on. With no Placement a design names no host, so it stores "" when it names none, and a named host is
// refused as unknown. A host the Placement refuses is InvalidArgument, and the message names the host.
func (s *designService) placeHost(named string) (string, error) {
	if s.designs.Placement == nil {
		if named != "" {
			return "", refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("host: %v: %s", ErrUnknownHost, named))
		}
		return "", nil
	}
	host, err := s.designs.Placement.Place(named)
	switch {
	case errors.Is(err, ErrUnknownHost):
		return "", refuseEpic(connect.CodeInvalidArgument, "host: "+err.Error())
	case err != nil:
		return "", epicStoreError(err)
	}
	return host, nil
}

// writerSession returns the sessions row a design is written by, resolved as a contract's writer is. A caller that
// resolves to no session is refused, since only a session writes a design.
func (s *designService) writerSession(ctx context.Context, header http.Header) (string, error) {
	caller, _ := epicCallerOf(header)
	session, ok, err := s.designs.Store.CallerSession(ctx, caller)
	if err != nil {
		return "", epicStoreError(err)
	}
	if !ok {
		return "", refuseEpic(connect.CodePermissionDenied, "caller: resolves to no session")
	}
	return session, nil
}

// callerSession returns the sessions row the caller resolves to, or "" when it resolves to none. Unlike writerSession
// it refuses no caller.
func (s *designService) callerSession(ctx context.Context, header http.Header) (string, error) {
	caller, _ := epicCallerOf(header)
	session, _, err := s.designs.Store.CallerSession(ctx, caller)
	if err != nil {
		return "", epicStoreError(err)
	}
	return session, nil
}

// read returns the design with id as the store holds it, with its contracts. A design no one holds is refused as not
// found.
func (s *designService) read(ctx context.Context, id string) (*v1.StoredDesign, error) {
	record, err := s.designs.Store.Design(ctx, id)
	if errors.Is(err, store.ErrNoDesign) {
		return nil, refuseEpic(connect.CodeNotFound, designNotFoundMessage)
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	return storedDesignOf(record), nil
}

// order adds or removes the starts-after edges of req, whose after is not empty, made by the caller's session as a
// conversation, then logs the design's line for it: 'ordered' for edges added, each with req's reason
// (store.Store.AddDesignEdge), and 'unordered' for edges removed (store.Store.RemoveDesignEdge), its ids the contract and
// then each contract in after. An edge the store refuses is refused as orderRefusal gives, and logs nothing.
func (s *designService) order(ctx context.Context, header http.Header, req *v1.OrderDesignRequest) error {
	session, err := s.callerSession(ctx, header)
	if err != nil {
		return err
	}
	design, contract, afters := req.GetDesign(), req.GetContract(), req.GetAfter()
	what := "ordered"
	if req.GetRemove() {
		what = "unordered"
	}
	maker := store.Maker{By: store.MakerConversation, Session: session}
	for _, after := range afters {
		if req.GetRemove() {
			err = s.designs.Store.RemoveDesignEdge(ctx, design, contract, after, maker, s.designs.Now())
		} else {
			err = s.designs.Store.AddDesignEdge(ctx, design, contract, after, req.GetReason(), s.designs.Now())
		}
		if err != nil {
			return orderRefusal(err)
		}
	}
	if err = s.designs.Store.AppendDesignLog(ctx, store.DesignLogLine{
		Design: design, At: s.designs.Now().Unix(), Maker: store.LogMakerConversation, Session: session,
		What: what, IDs: append([]string{contract}, afters...),
	}); err != nil {
		return epicStoreError(err)
	}
	return nil
}

// orderRefusal returns the refusal a starts-after edge the store refuses gets. An unknown design is not found. An edge
// to remove that is not stored is not found too, with the store's message, which names both contracts. A contract
// outside its design, an edge across designs and a cycle are a failed precondition whose message is the store's, which
// names why. Any other error is internal.
func orderRefusal(err error) error {
	switch {
	case errors.Is(err, store.ErrNoDesign):
		return refuseEpic(connect.CodeNotFound, designNotFoundMessage)
	case errors.Is(err, store.ErrNoDesignEdge):
		return refuseEpic(connect.CodeNotFound, err.Error())
	case errors.Is(err, store.ErrDesignMember),
		errors.Is(err, store.ErrDesignAcross),
		errors.Is(err, store.ErrDesignCycle):
		return refuseEpic(connect.CodeFailedPrecondition, err.Error())
	default:
		return epicStoreError(err)
	}
}

// refuseBlank returns the refusal a blank field gets.
func refuseBlank(field string) error {
	return refuseEpic(connect.CodeInvalidArgument, (&epicFieldError{field: field, reason: epicReasonEmpty}).Error())
}

// storedDesignOf returns the StoredDesign of record, its contracts in position order and its drafts in the order they
// were drafted.
func storedDesignOf(record store.DesignRecord) *v1.StoredDesign {
	return &v1.StoredDesign{
		Id:           record.ID,
		Title:        record.Title,
		Conversation: record.Conversation,
		Created:      record.Created.Unix(),
		OfOne:        record.OfOne,
		State:        record.State,
		Contracts:    epicMap(record.Contracts, storedDesignContractOf),
		Host:         record.Host,
		Drafts:       epicMap(record.Drafts, storedDesignDraftOf),
	}
}

// storedDesignContractOf returns the StoredDesignContract of contract as its design holds it.
func storedDesignContractOf(contract store.DesignContract) *v1.StoredDesignContract {
	return &v1.StoredDesignContract{
		Id:          contract.ID,
		Title:       contract.Title,
		Repository:  contract.Repository,
		State:       contract.State,
		Position:    contract.Position,
		After:       contract.After,
		Epic:        contract.Epic,
		EpicPhase:   contract.EpicPhase,
		StartsAfter: epicMap(contract.StartsAfter, storedDesignEdgeOf),
	}
}

// storedDesignDraftOf returns the StoredDesignDraft of draft as its design holds it.
func storedDesignDraftOf(draft store.DesignDraft) *v1.StoredDesignDraft {
	return &v1.StoredDesignDraft{
		Id:          draft.ID,
		Title:       draft.Title,
		Repository:  draft.Repository,
		After:       draft.After,
		StartsAfter: epicMap(draft.StartsAfter, storedDesignEdgeOf),
	}
}

// storedDesignEdgeOf returns the StoredDesignEdge of edge, one contract or draft another starts after.
func storedDesignEdgeOf(edge store.DesignEdgeReason) *v1.StoredDesignEdge {
	return &v1.StoredDesignEdge{After: edge.After, Reason: edge.Reason}
}
