package enginehost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// ShellPools adds trusted controller lookup to the session listener's broker.
// Lookup must independently authenticate the process on the listener-stamped
// host (PID and grant are selectors only), resolve its checkout and component
// pins, and for reclaim verify ownership including process incarnation. It
// never receives the client's project, pool definitions or command as pins.
// The broker remains responsible for binding and atomic ownership checks.
type ShellPools struct {
	Clients *FleetClientPorts
	PoolCommands
	Lookup func(context.Context, string, int, string) (ShellSource, error)
	Now    func() time.Time
}

// ShellSource describes a verified client. On reclaim Original and Prior are
// the stored request and committed use. Stopped means positively confirmed
// operator stop and exit, safe to reoffer, never merely a lost connection.
type ShellSource struct {
	Inputs   FleetInputs
	Original *grants.Request
	Prior    fleet.Use
	Stopped  bool
}

// Ruled follows the underlying broker even if lookup is unavailable.
func (p *ShellPools) Ruled() bool { return FleetRuled(p.PoolCommands) }

type shellOffer struct {
	client  *fleet.ClientAdmission
	request grants.Request
	prior   fleet.Use
	attach  bool
	now     func() time.Time
	broker  PoolCommands
}

func (s *poolService) shellClient(
	ctx context.Context,
	req grants.Request,
	msg *v1.AcquireRequest,
	afterStop bool,
) (shellOffer, ShellSource, error) {
	offer := shellOffer{request: req, now: time.Now, broker: s.pools}
	var source ShellSource
	var err error
	adapter, ok := s.pools.(*ShellPools)
	if !ok {
		return offer, source, nil
	}
	offer.broker = adapter.PoolCommands
	if adapter.Now != nil {
		offer.now = adapter.Now
	}
	if adapter.Clients != nil {
		return adapter.authenticatedShell(ctx, offer, msg, afterStop)
	}
	if adapter.Lookup == nil {
		return offer, source, nil
	}
	var assertion hostrelay.ClientAssertion
	if s.relay {
		assertion, err = hostrelay.ConsumeAssertion(ctx)
		if err != nil || assertion.Peer.Host != req.ClientHost || assertion.Peer.Host == s.callerHost ||
			assertion.Peer.PID != req.ClientPID || assertion.Request.GrantID != req.GrantID {
			return offer, source, ErrFleetRoute
		}
	}
	source, err = adapter.Lookup(ctx, req.ClientHost, req.ClientPID, req.GrantID)
	if s.relay && !matchesClientOrigin(source.Inputs, assertion.Peer) {
		return offer, ShellSource{}, ErrFleetRoute
	}
	return offer, source, err
}

func (p *ShellPools) authenticatedShell(
	ctx context.Context,
	offer shellOffer,
	msg *v1.AcquireRequest,
	afterStop bool,
) (shellOffer, ShellSource, error) {
	var source ShellSource
	req := offer.request
	admission, in, admitErr := p.Clients.Admit(ctx, req.ClientHost, msg, afterStop)
	if admitErr != nil {
		return offer, source, admitErr
	}
	offer.client = &admission
	source.Inputs = in
	if admission.GrantID == "" {
		return offer, source, nil
	}
	broker, ok := p.PoolCommands.(*grants.Broker)
	if !ok {
		return offer, source, ErrFleetRoute
	}
	prior, saved, lookupErr := broker.ClientPrior(ctx, admission)
	if lookupErr != nil || saved == nil {
		return offer, source, grants.ErrNoGrant
	}
	in.RequestID, in.Provenance, in.Prior, in.Submitted = saved.RequestId, saved.Provenance, saved.Prior, saved.Submitted
	binding := in.binding(
		fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND,
		saved.RequestId,
		saved.Arrived.AsTime(),
		saved.Argv,
	)
	req.Fleet = &grants.Occurrence{Binding: &binding}
	source.Original, source.Prior, source.Stopped = &req, prior, admission.AfterStop
	return offer, source, nil
}

func (s *poolService) shellOffer(
	ctx context.Context,
	req grants.Request,
	msg *v1.AcquireRequest,
	afterStop bool,
) shellOffer {
	offer, source, err := s.shellClient(ctx, req, msg, afterStop)
	id := rand.Text()
	arrived := offer.now()
	in := source.Inputs
	in.RequestID = id
	in.Submitted = req.Submitted
	if in.Checkout.Start > 0 {
		in.Provenance = signalSubmission(
			"",
			"shell",
			in.Selection.Repository,
			shellIdentity(req, in.Checkout),
			req.Command,
			arrived,
			req.Submitted,
		).Provenance
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, id, arrived, slices.Clone(req.Command))
	valid := err == nil && source.identifies(req, afterStop)
	occurrence := &grants.Occurrence{Binding: &binding, Client: offer.client}
	if valid && req.GrantID != "" {
		offer.prior = source.Prior
		occurrence.Binding = source.Original.Fleet.Binding
		offer.attach = !afterStop
		if afterStop {
			occurrence.Previous = &source.Prior.Attempt
			offer.request.GrantID = ""
		}
	}
	if !valid {
		// A failed lookup is visible to Warden, never a new executable
		// request (in particular not a reclaim of an unverified grant).
		offer.request.GrantID = ""
		occurrence = &grants.Occurrence{Diagnostic: &fleet.DiagnosticIntake{
			RequestID: id,
			Arrived:   arrived,
			Findings: []fleet.Diagnostic{
				{
					Code:    "shell-binding",
					Field:   "client",
					Summary: "Cannot verify shell origin, command or prior attempt; check controller provenance and grant ownership.",
				},
			},
		}}
		if in.Selection.Repository != "" {
			occurrence.Diagnostic.Keys = binding.Keys
		}
	} else {
		offer.request.Repository = in.Selection.Repository
		// Only the original argv on this client. Do not rewrite the profile
		// to origin-only: a portable request still needs an eligible route.
		offer.request.Routes = []grants.Route{{Argv: slices.Clone(req.Command)}}
	}
	offer.request.Fleet = occurrence
	return offer
}

func (s ShellSource) identifies(req grants.Request, afterStop bool) bool {
	if s.Inputs.Origin.GetMachineId() == "" || s.Inputs.Origin.GetIncarnation() == "" ||
		s.Inputs.Selection.Repository == "" ||
		len(req.Command) == 0 ||
		req.Command[0] == "" {
		return false
	}
	if req.GrantID == "" {
		return !afterStop
	}
	return afterStop == s.Stopped && s.matches(req)
}

func (s ShellSource) matches(req grants.Request) bool {
	old := s.Original
	if old == nil || old.Fleet == nil || old.Fleet.Binding == nil || old.ClientPID != req.ClientPID ||
		old.ClientHost != req.ClientHost ||
		old.Project != req.Project {
		return false
	}
	binding := old.Fleet.Binding
	if binding.Checkout.Start > 0 {
		// The broker stores only definitions needed for its reservations.
		// Check the full original shell request, including unused definitions,
		// rather than mistaking that projection for what the caller sent.
		if shellIdentity(req, binding.Checkout) != binding.Provenance.GetEnvironment() {
			return false
		}
	} else if !slices.Equal(old.Needs, req.Needs) || !slices.EqualFunc(old.Pools, req.Pools, pools.Pool.Equal) {
		return false
	}
	return s.matchesAttempt(req, binding) && proto.Equal(req.Submitted, binding.Submitted)
}

func (s ShellSource) matchesAttempt(req grants.Request, binding *fleet.Binding) bool {
	return shellUse(req.GrantID, s.Prior, binding) && proto.Equal(binding.Origin, s.Inputs.Origin) &&
		binding.Selection.Repository == s.Inputs.Selection.Repository &&
		slices.Equal(req.Command, binding.Argv)
}

func (s *poolService) acquireShell(
	ctx context.Context,
	req grants.Request,
	msg *v1.AcquireRequest,
	afterStop bool,
	send func(grants.Event) error,
) error {
	offer := s.shellOffer(ctx, req, msg, afterStop)
	granted := false
	err := s.pools.Acquire(ctx, offer.request, func(event grants.Event) error {
		if event.Ruled != nil {
			event = grants.Event{Stop: []grants.Member{}}
		}
		switch {
		case event.Grant != nil:
			if granted || !offer.accepts(event.Grant) {
				return offer.unsupported(ctx, event.Grant)
			}
			if !offer.attach {
				if err := event.Grant.Fleet.BeforeStart(ctx); err != nil {
					return fmt.Errorf("shell pre-start: %w: %w", grants.ErrRefused, err)
				}
			}
			granted = true
		case offer.attach && !granted:
			// Even a queued first answer makes old clients stop and rerun.
			return offer.unsupported(ctx, event.Grant)
		}
		return send(event)
	})
	if err != nil && ctx.Err() == nil && req.GrantID != "" && !errors.Is(err, grants.ErrNoGrant) {
		// The CLI retries transport errors, not explicit controller refusals.
		return fmt.Errorf("cannot reclaim shell grant: %w: %w", grants.ErrRefused, err)
	}
	if err != nil {
		return fmt.Errorf("acquire shell grant: %w", err)
	}
	return nil
}

func (o shellOffer) accepts(grant *grants.Grant) bool {
	binding := o.request.Fleet.Binding
	reservation := grant.Fleet
	if binding == nil || reservation == nil || reservation.Reattached != o.attach ||
		!shellRoute(grant.Placed, reservation.Route, binding) ||
		!shellUse(grant.ID, reservation.Use, binding) {
		return false
	}
	use := reservation.Use
	attempt := use.Attempt
	if !slices.EqualFunc(
		grant.Members,
		use.Placement.Members,
		func(m grants.Member, n fleet.Member) bool { return fleet.Member(m) == n },
	) {
		return false
	}
	prior := o.prior.Attempt
	if o.attach {
		return sameShellUse(use, o.prior)
	}
	return attempt.GrantID != prior.GrantID && attempt.AttemptID != prior.AttemptID &&
		attempt.LeaseID != prior.LeaseID &&
		use.DecisionID != o.prior.DecisionID
}

func (o shellOffer) unsupported(ctx context.Context, grant *grants.Grant) error {
	refusal := fmt.Errorf("%w: shell client cannot use this placement or replay this attempt", grants.ErrRefused)
	if incidents, ok := o.broker.(interface {
		Raise(context.Context, fleet.Reason) error
	}); ok {
		id := rand.Text()
		now := o.now()
		reason := fleet.Reason{
			ID:          id,
			IncidentID:  id,
			Lane:        fleet.Distress,
			Raised:      now,
			Due:         now,
			Cause:       "shell-route",
			Explanation: refusal.Error(),
		}
		if grant != nil && grant.Fleet != nil {
			reason.Request = &grant.Fleet.Use.Version
		} else if o.attach {
			reason.Request = &o.prior.Version
		}
		err := incidents.Raise(context.WithoutCancel(ctx), reason)
		return errors.Join(refusal, err)
	}
	return errors.Join(refusal, fleet.ErrRulingsUnavailable)
}

// AcquireGranted can convey pool members, but not a remote runner, a
// machine environment or a device assignment.
func shellRoute(placed grants.Candidate, route grants.Route, binding *fleet.Binding) bool {
	return route.Runner == "" && route.MachineEnv == "" && slices.Equal(route.Argv, binding.Argv) &&
		placed.Runner == "" &&
		placed.Address == "" &&
		placed.Instance == "" &&
		(placed.Machine == "" || placed.Machine == binding.Origin.GetMachineId())
}

func shellUse(id string, use fleet.Use, binding *fleet.Binding) bool {
	attempt := use.Attempt
	return binding.RequestID != "" && id != "" && attempt.GrantID == id && attempt.RequestID == binding.RequestID &&
		use.Version.RequestID == binding.RequestID &&
		attempt.AttemptID != "" &&
		attempt.LeaseID != "" &&
		attempt.HolderID != "" &&
		attempt.HolderID == use.Placement.HolderID &&
		use.DecisionID != "" &&
		use.Placement.RouteID != "" &&
		len(use.Placement.DeviceIDs) == 0 &&
		proto.Equal(attempt.Machine, binding.Origin) &&
		proto.Equal(use.Placement.Destination, binding.Origin)
}

func sameShellUse(use, prior fleet.Use) bool {
	attempt, previous := use.Attempt, prior.Attempt
	return use.Version == prior.Version && use.Snapshot == prior.Snapshot && attempt.GrantID == previous.GrantID &&
		attempt.AttemptID == previous.AttemptID &&
		attempt.LeaseID == previous.LeaseID &&
		attempt.HolderID == previous.HolderID &&
		proto.Equal(attempt.Machine, previous.Machine) &&
		use.DecisionID == prior.DecisionID &&
		use.Placement.RouteID == prior.Placement.RouteID &&
		slices.Equal(use.Placement.Members, prior.Placement.Members) &&
		slices.Equal(use.Placement.DeviceIDs, prior.Placement.DeviceIDs)
}

func shellIdentity(req grants.Request, c fleet.Checkout) string {
	return signalIdentity(
		c.Host,
		c.Directory,
		fmt.Sprint(c.PID),
		fmt.Sprint(c.Start),
		req.Project,
		fmt.Sprintf("%#v", req.Pools),
		fmt.Sprintf("%#v", req.Needs),
	)
}

func (w *workAuthority) Lookup(ctx context.Context, listener string, pid int, grant string) (ShellSource, error) {
	name := w.host(listener)
	if name == w.Controller && proofPID(ctx) != pid {
		return ShellSource{}, ErrFleetRoute
	}
	host, err := w.Hosts.Host(name)
	if err != nil {
		return ShellSource{}, ErrFleetRoute
	}
	cwd, start, err := shellProcess(ctx, host, pid)
	if err != nil {
		return ShellSource{}, err
	}
	repo, err := fleetGit(ctx, host, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return ShellSource{}, err
	}
	origin, host, err := w.origin(ctx, name, repo)
	if err != nil {
		return ShellSource{}, err
	}
	rev, err := fleetRevision(ctx, host, cwd, "HEAD")
	if err != nil {
		return ShellSource{}, err
	}
	in := origin.inputs(repo, rev, fleet.Checkout{Host: name, Directory: cwd, PID: pid, Start: start})
	if checkErr := verifyCheckout(ctx, host, in.Checkout, in.Selection); checkErr != nil {
		return ShellSource{}, checkErr
	}
	if grant == "" {
		return ShellSource{Inputs: in}, nil
	}
	state, err := w.Store.RestoreFleet(ctx)
	if err != nil {
		return ShellSource{}, fmt.Errorf("read shell grant: %w", err)
	}
	return w.reclaim(ctx, state, listener, grant, in)
}

func (w *workAuthority) reclaim(
	ctx context.Context,
	state store.FleetRestore,
	listener, grant string,
	in FleetInputs,
) (ShellSource, error) {
	c := in.Checkout
	req, use, saved, err := grants.RestoreShell(state, grant, c.Host, c.PID, c.Start)
	if err != nil {
		return ShellSource{}, fmt.Errorf("recover shell: %w", err)
	}
	req.ClientHost = listener
	in.RequestID, in.Provenance, in.Prior, in.Submitted = saved.RequestId, saved.Provenance, saved.Prior, saved.Submitted
	b := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, saved.RequestId, saved.Arrived.AsTime(), req.Command)
	if !shellUse(grant, use, &b) || w.Revalidate(ctx, b, saved) != nil {
		return ShellSource{}, fleet.ErrStaleRuling
	}
	req.Fleet = &grants.Occurrence{Binding: &b}
	return ShellSource{Inputs: in, Original: &req, Prior: use}, nil
}
