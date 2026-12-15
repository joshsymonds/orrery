package main

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"
)

// ClientServiceEdges binds controller-only callbacks to an unopened relay.
// Association must resolve only assertions consumed on this live stream.
type ClientServiceEdges struct {
	Exchange    *hostrelay.ClientExchange
	Association func(context.Context, hostrelay.ClientAssertion) (hostrelay.ClientAssociation, error)
	Restore     func(context.Context) (store.FleetRestore, error)
	Custody     grants.ClientCustody
	Acknowledge func(context.Context, grants.ClientObservation) error
}

// OpenClientService constructs the adapter before Relay.Serve. It performs
// no I/O and requires no connected nodes.
func OpenClientService(edges ClientServiceEdges) (ClientConnections, error) {
	if !edges.Exchange.Complete() || edges.Association == nil || edges.Restore == nil || !edges.Custody.Complete() ||
		edges.Acknowledge == nil {
		return ClientConnections{}, fleet.ErrRulingsUnavailable
	}
	return ClientConnections{
		Consume: hostrelay.ConsumeAssertion,
		Current: edges.current,
		Custody: edges.Custody,
		Lifecycle: &enginehost.ClientLifecycle{
			Register:    edges.register,
			Confirm:     edges.confirm,
			Acknowledge: edges.Acknowledge,
		},
	}, nil
}

func (e ClientServiceEdges) current(ctx context.Context, assertion hostrelay.ClientAssertion) (string, string, error) {
	link, err := e.Association(ctx, assertion)
	if err != nil || link.Assertion != assertion {
		return "", "", fleet.ErrStaleRuling
	}
	reply, err := e.Exchange.Call(ctx, hostrelay.ClientCommand{
		Session: link.Session, Operation: hostrelay.ClientCurrent, Assertion: assertion,
	})
	if err != nil {
		return "", "", fleet.ErrStaleRuling
	}
	return reply.Reading.Directory, reply.Reading.Config, nil
}

func (e ClientServiceEdges) register(
	ctx context.Context,
	admission fleet.ClientAdmission,
	grant grants.ClientGrant,
) error {
	return e.transition(ctx, admission, grant, hostrelay.ClientRegister)
}

func (e ClientServiceEdges) confirm(
	ctx context.Context,
	admission fleet.ClientAdmission,
	grant grants.ClientGrant,
) error {
	return e.transition(ctx, admission, grant, hostrelay.ClientConfirm)
}

func (e ClientServiceEdges) transition(
	ctx context.Context,
	admission fleet.ClientAdmission,
	grant grants.ClientGrant,
	op hostrelay.ClientOperation,
) error {
	assertion := clientAssertion(admission)
	link, err := e.Association(ctx, assertion)
	if err != nil || link.Assertion != assertion || admission.Lease != grant.Lease {
		return fleet.ErrStaleRuling
	}
	state, err := e.Restore(ctx)
	if err != nil {
		return fmt.Errorf("read committed client: %w", err)
	}
	saved, started, err := grants.CommittedClient(state, grant.Use.Attempt.GrantID)
	expected := hostrelay.ClientAttempt(saved)
	if err != nil || started != (op == hostrelay.ClientConfirm) || !expected.Matches(hostrelay.ClientAttempt(grant)) {
		return fleet.ErrStaleRuling
	}
	_, err = e.Exchange.Call(ctx, hostrelay.ClientCommand{
		Session: link.Session, Operation: op, Assertion: assertion, Attempt: expected,
	})
	if err != nil {
		return fmt.Errorf("client %s: %w", op, err)
	}
	return nil
}
