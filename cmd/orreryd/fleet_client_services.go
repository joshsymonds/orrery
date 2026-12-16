package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// ClientRelay installs the authenticated transport on the unopened relay.
// The transport calls Connected on readiness and on retained evidence.
type ClientRelay func(*hostrelay.Relay, func(hostrelay.ClientSession)) (
	*hostrelay.ClientExchange, func(string) (hostrelay.ClientSession, bool), error)

type clientService struct {
	live        bool
	exchange    *hostrelay.ClientExchange
	session     func(string) (hostrelay.ClientSession, bool)
	links       sync.Map
	mu          sync.Mutex
	events      map[string]*hostrelay.ClientEvents
	generations map[string]hostrelay.ClientSession
}

func installedClients(state ControllerState, install ClientRelay) (ClientConnections, error) {
	if state.Relay == nil || state.Store == nil {
		return ClientConnections{}, fleet.ErrRulingsUnavailable
	}
	ready := make(chan struct{}, 1)
	notify := func(hostrelay.ClientSession) {
		select {
		case ready <- struct{}{}:
		default:
		}
	}
	var exchange *hostrelay.ClientExchange
	var session func(string) (hostrelay.ClientSession, bool)
	var err error
	if install == nil {
		exchange, err = state.Relay.OpenClientExchange(notify)
		session = exchange.Session
	} else {
		exchange, session, err = install(state.Relay, notify)
	}
	if err != nil {
		return ClientConnections{}, fmt.Errorf("install client relay: %w", err)
	}
	if session == nil {
		return ClientConnections{}, fleet.ErrRulingsUnavailable
	}
	service := &clientService{
		live:        install == nil,
		exchange:    exchange,
		session:     session,
		events:      make(map[string]*hostrelay.ClientEvents),
		generations: make(map[string]hostrelay.ClientSession),
	}
	links, err := OpenClientService(ClientServiceEdges{
		Exchange:    exchange,
		Association: service.association,
		Restore:     state.Store.RestoreFleet,
		Custody: grants.ClientCustody{
			Reclaim:   service.reclaim,
			Stop:      service.stop,
			Terminal:  service.terminal,
			Reconcile: service.inspect,
		},
		Acknowledge: service.ack,
	})
	if err != nil {
		return ClientConnections{}, fmt.Errorf("open client service: %w", err)
	}
	links.Lifecycle.Ready = ready
	if !service.live {
		links.service = service
	}
	return links, nil
}

func (s *clientService) consume(read hostrelay.ConsumeClient) hostrelay.ConsumeClient {
	return func(ctx context.Context) (hostrelay.ClientAssertion, error) {
		assertion, err := read(ctx)
		if err != nil {
			return hostrelay.ClientAssertion{}, fmt.Errorf("consume client: %w", err)
		}
		session, ok := s.session(assertion.Peer.Host)
		if !ok {
			return hostrelay.ClientAssertion{}, fleet.ErrStaleRuling
		}
		reply, err := s.exchange.Call(
			ctx,
			hostrelay.ClientCommand{Session: session, Operation: hostrelay.ClientAssociate, Assertion: assertion},
		)
		if err != nil {
			return hostrelay.ClientAssertion{}, fmt.Errorf("associate client: %w", err)
		}
		s.links.Store(assertion, reply.Reading.Association)
		context.AfterFunc(ctx, func() { s.links.Delete(assertion) })
		return assertion, nil
	}
}

func (s *clientService) association(
	ctx context.Context,
	assertion hostrelay.ClientAssertion,
) (hostrelay.ClientAssociation, error) {
	// The relay already consumed the nonce and bound the admission to
	// the request lifetime. Re-read it on each transition, including reclaim.
	if s.live {
		link, err := s.exchange.Association(ctx, assertion)
		if err != nil {
			return link, fmt.Errorf("associate client: %w", err)
		}
		return link, nil
	}
	raw, _ := s.links.Load(assertion)
	link, ok := raw.(hostrelay.ClientAssociation)
	if !ok {
		return hostrelay.ClientAssociation{}, fleet.ErrStaleRuling
	}
	return link, nil
}

func (s *clientService) reclaim(ctx context.Context, admission fleet.ClientAdmission, grant grants.ClientGrant) error {
	link, err := s.association(ctx, clientAssertion(admission))
	if err != nil {
		return err
	}
	op := hostrelay.ClientReclaim
	if admission.AfterStop {
		op = hostrelay.ClientReoffer
	}
	_, err = s.exchange.Call(
		ctx,
		hostrelay.ClientCommand{
			Session:   link.Session,
			Operation: op,
			Assertion: link.Assertion,
			Attempt:   hostrelay.ClientAttempt(grant),
		},
	)
	if err != nil {
		return fmt.Errorf("recover client: %w", err)
	}
	return nil
}

func (s *clientService) call(
	ctx context.Context,
	grant grants.ClientGrant,
	op hostrelay.ClientOperation,
	event string,
) (hostrelay.ClientReply, error) {
	session, ok := s.session(grant.Lease.Process.Host)
	if !ok {
		return hostrelay.ClientReply{}, fleet.ErrRulingsUnavailable
	}
	reply, err := s.exchange.Call(
		ctx,
		hostrelay.ClientCommand{
			Session:   session,
			Operation: op,
			Attempt:   hostrelay.ClientAttempt(grant),
			EventID:   event,
		},
	)
	if err != nil {
		return hostrelay.ClientReply{}, fmt.Errorf("client %s: %w", op, err)
	}
	return reply, nil
}

func (s *clientService) ack(ctx context.Context, observation grants.ClientObservation) error {
	_, err := s.call(ctx, observation.Grant, hostrelay.ClientAcknowledge, observation.ObservationID)
	return err
}

func (s *clientService) stop(ctx context.Context, grant grants.ClientGrant) (grants.ClientObservation, error) {
	if _, err := s.call(ctx, grant, hostrelay.ClientStop, ""); err != nil {
		return grants.ClientObservation{}, err
	}
	return s.inspect(ctx, grant)
}

func (s *clientService) inspect(ctx context.Context, grant grants.ClientGrant) (grants.ClientObservation, error) {
	reply, err := s.call(ctx, grant, hostrelay.ClientInspect, "")
	if err != nil {
		return grants.ClientObservation{}, err
	}
	return clientObservation(reply.Record)
}

func clientObservation(record hostrelay.ClientRecord) (grants.ClientObservation, error) {
	observation := grants.ClientObservation{
		Grant:         grants.ClientGrant(record.Attempt),
		ObservationID: record.EventID,
		ExitCode:      record.ExitCode,
	}
	if record.EventID == "" || record.Child.PID <= 0 || record.Child.Group <= 0 || record.Child.Start <= 0 {
		return grants.ClientObservation{}, fleet.ErrStaleRuling
	}
	switch record.State {
	case hostrelay.ClientExited:
		observation.State = grants.ClientExited
	case hostrelay.ClientStopped:
		observation.State = grants.ClientStopped
	default:
		return grants.ClientObservation{}, fleet.ErrStaleRuling
	}
	return observation, nil
}

func (s *clientService) terminal(ctx context.Context, grant grants.ClientGrant) (grants.ClientObservation, error) {
	saved, err := s.call(ctx, grant, hostrelay.ClientInspect, "")
	if err != nil {
		return grants.ClientObservation{}, err
	}
	observation, err := clientObservation(saved.Record)
	if err != nil {
		return grants.ClientObservation{}, err
	}
	session := saved.Session
	attempt := hostrelay.ClientAttempt(grant)
	reply, err := s.exchange.Call(
		ctx,
		hostrelay.ClientCommand{
			Session:   session,
			Operation: hostrelay.ClientRedeem,
			Attempt:   attempt,
			EventID:   observation.ObservationID,
		},
	)
	if err != nil || reply.Record.State != saved.Record.State || reply.Record.ExitCode != saved.Record.ExitCode {
		return grants.ClientObservation{}, fleet.ErrStaleRuling
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generations[session.Host] != session {
		current, ok := s.session(session.Host)
		if !ok || current != session {
			return grants.ClientObservation{}, fleet.ErrStaleRuling
		}
		events, openErr := hostrelay.NewClientEvents(session)
		if openErr != nil {
			return grants.ClientObservation{}, fmt.Errorf("client events: %w", openErr)
		}
		s.events[session.Host] = events
		s.generations[session.Host] = session
	}
	if err = s.events[session.Host].Redeem(reply, attempt, saved.Record.Child); err != nil {
		return grants.ClientObservation{}, fmt.Errorf("redeem client: %w", err)
	}
	return observation, nil
}
