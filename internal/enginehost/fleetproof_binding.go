package enginehost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofPlan is a private, immutable installation record, never an RPC input.
// Its bindings name existing occurrences, not instructions to create them.
type ProofPlan struct {
	ExerciseID string
	Scenario   fleetproof.Scenario
	Program    fleetproof.Program
}

// ProofProcess identifies a local process by PID and kernel start ticks.
type ProofProcess struct {
	PID   int
	Start int64
}

// ProofAccess is a current operator-session and work ownership snapshot.
// Complete covers steps and holder/child ownership (including detached work)
// for the supplied lineage and live grant rows. Unknown is not clearance.
type ProofAccess struct {
	Operator   ProofProcess
	Complete   bool
	InsideWork bool
}

// ProofApproval is independent private policy for the exact pinned request.
type ProofApproval struct {
	Freshness                                fleet.Freshness
	GameFree, PolicyApproved, LossAuthorized bool
	HourlyUSD                                *float64
}

// ProofCursor binds seven independent durable snapshots to one collection cut.
type ProofCursor struct {
	ExerciseID string
	Freshness  fleet.Freshness
	Sources    ProofSources
	Order      ProofOrder
	Next       func(context.Context, string) (bool, error)
}

// ProofInstallation is supplied only by the private composition root. Neither
// the installation records nor the caller can provide a queue or a launcher.
type ProofInstallation struct {
	Work       fleettransport.WorkObserver
	Refusal    func(string, fleet.History) error
	Plans      []ProofPlan
	AliasKey   [32]byte
	Access     func(context.Context, []ProofProcess, []store.GrantRow) (ProofAccess, error)
	Approve    func(context.Context, fleetproof.Occurrence, *fv.FleetRequest) (ProofApproval, error)
	Deployment fleetproof.Deployment
	Sealer     fleetproof.Sealer
	Open       func(context.Context, string) (ProofCursor, error)
	Loss       ProofLossOperator
}

type proofBinding struct {
	install  ProofInstallation
	ports    FleetAdapters
	broker   *grants.Broker
	commands *CommandRuns
	queueID  string
	offers   map[string]*proofOffer
	closed   <-chan struct{}
	stop     context.CancelFunc
}

// Bind installs the optional proof factory. An incomplete installation must
// not change ordinary command service or make controller startup fail.
func (i ProofInstallation) Bind(factories *FleetFactories) {
	factories.Proof = func(_ context.Context, ports FleetAdapters, commands *CommandRuns, recovery FleetRecovery) (FleetProofAdapter, error) {
		var adapter FleetProofAdapter
		if bound := i.optional(ports, commands, recovery); bound != nil {
			adapter = bound
		}
		return adapter, nil
	}
}

// Valid checks static installation inputs before attaching private services.
func (i ProofInstallation) Valid() bool {
	q := proofBinding{install: i, offers: make(map[string]*proofOffer)}
	return i.complete() && q.index()
}

func (i ProofInstallation) complete() bool {
	return i.Access != nil && i.Approve != nil && i.Open != nil && !missingFleetPort(i.Loss) &&
		!missingFleetPort(i.Deployment) &&
		i.AliasKey != [32]byte{} &&
		len(i.Plans) > 0
}

func (i ProofInstallation) bindIntervention(ports FleetAdapters, broker *grants.Broker) ProofInstallation {
	if loss, ok := i.Loss.(*ProofIntervention); ok {
		bound := *loss
		bound.control = ports.Provider.Launcher.control
		bound.launcher = ports.Provider.Launcher
		bound.sole = broker.SoleCapacityAttempt
		bound.fence = ports.Store.WithInterventionFence
		i.Loss = &bound
	}
	return i
}

func (i ProofInstallation) launcherReady(ports FleetAdapters) bool {
	launcher := ports.Provider.Launcher
	if !proofLauncher(launcher) {
		return false
	}
	if _, protected := i.Loss.(*ProofIntervention); !protected {
		return true
	}
	return launcher.control != nil && ports.Capacity == launcher.control && launcher.CanBind() &&
		launcher.InterventionGuard != nil && OperationLauncher(launcher.Class)
}

func (i ProofInstallation) optional(
	ports FleetAdapters,
	commands *CommandRuns,
	recovery FleetRecovery,
) *proofBinding {
	if !i.complete() || commands == nil || commands.cfg.Store != ports.Store || ports.Store == nil ||
		missingFleetPort(recovery) || ports.Controller == "" ||
		!i.launcherReady(ports) {
		return nil
	}
	ingress := ingressOf(commands.cfg.Pools)
	if ingress == nil || ingress.proof != nil || missingFleetPort(ingress.Transport) || ingress.Reoffer == nil {
		return nil
	}
	broker, ok := ingress.PoolCommands.(*grants.Broker)
	if !ok || !broker.Ruled() {
		return nil
	}
	i = i.bindIntervention(ports, broker)
	adapter := &proofBinding{
		install:  i,
		ports:    ports,
		broker:   broker,
		commands: commands,
		offers:   make(map[string]*proofOffer),
		queueID:  signalIdentity(ports.Controller, ports.StateDir),
	}
	if !adapter.index() {
		return nil
	}
	life, stop := context.WithCancel(context.Background())
	adapter.closed, adapter.stop = life.Done(), stop
	ingress.proof = adapter
	return adapter
}

func (q *proofBinding) index() bool {
	ids := make(map[string]bool)
	for _, plan := range q.install.Plans {
		ref := plan.Scenario.Ref
		if !fleetproof.ValidExercise(&v1.ExerciseFleetRequest{Scenario: ref, ExerciseId: plan.ExerciseID}) ||
			!fleetproof.ValidReceiptID(
				ref.ScenarioId,
			) || !fleetproof.ValidReceiptID(plan.ExerciseID) || ids[plan.ExerciseID] ||
			plan.Scenario.Tuple == nil || len(plan.Scenario.Bindings) == 0 {
			return false
		}
		ids[plan.ExerciseID] = true
		for name, binding := range plan.Scenario.Bindings {
			id := binding.RequestID
			if id == "" || name == "" || q.offers[id] != nil || len(binding.Keys) == 0 {
				return false
			}
			key := fleetproof.Occurrence{ExerciseID: plan.ExerciseID, WorkloadID: name, RequestID: id}
			q.offers[id] = &proofOffer{key: key, plan: plan, binding: binding, prepared: make(chan struct{})}
		}
	}
	return true
}

func proofLauncher(l *CapacityLauncher) bool {
	return l != nil && l.Guard != nil && l.Now != nil && !missingFleetPort(l.Facts) &&
		!missingFleetPort(
			l.Authority.Inventory,
		) && l.bound(l.Authority.Slot, l.Authority.Class.Name, l.Authority.Class.Launcher)
}

func proofProcess(pid int) (ProofProcess, int) {
	ticks, parent := hostexec.LocalPeerProcess(pid)
	return ProofProcess{PID: pid, Start: ticks}, parent
}

func proofLineage(pid int) []ProofProcess {
	var chain []ProofProcess
	for pid > 0 {
		process, parent := proofProcess(pid)
		if process.Start == 0 || slices.Contains(chain, process) || (parent == 0 && pid != 1) {
			return nil
		}
		chain = append(chain, process)
		pid = parent
	}
	return chain
}

func (q *proofBinding) ProofAuthority(ctx context.Context, pid int) (ProofCaller, error) {
	peer, ok := ctx.Value(proofPeerKey{}).(ProofProcess)
	if !ok || peer.PID != pid || pid <= 0 || ctx.Err() != nil || closedProof(q.closed) {
		return ProofCaller{}, errProofDenied
	}
	chain := proofLineage(pid)
	if len(chain) == 0 || chain[0] != peer {
		return ProofCaller{}, errProofDenied
	}
	rows, err := q.ports.Store.Grants(ctx)
	if err != nil {
		return ProofCaller{}, errProofDenied
	}
	if !q.outsideGrants(rows, chain) {
		return ProofCaller{}, errProofDenied
	}
	access, err := q.install.Access(ctx, slices.Clone(chain), rows)
	if err != nil || !access.Complete || access.InsideWork || access.Operator != peer ||
		!slices.Equal(chain, proofLineage(pid)) {
		return ProofCaller{}, errProofDenied
	}
	return ProofCaller{LocalOperator: true, OutsideWork: true}, nil
}

func (q *proofBinding) outsideGrants(rows []store.GrantRow, chain []ProofProcess) bool {
	for _, row := range rows {
		if !row.ClientPlaced {
			return false
		}
		if row.ClientHost != "" && row.ClientHost != q.ports.Controller {
			continue
		}
		for _, ancestor := range chain {
			// A recycled PID is ambiguous, not clearance.
			if row.ClientPID == ancestor.PID {
				return false
			}
		}
	}
	return true
}

func (q *proofBinding) current(ctx context.Context, plan ProofPlan) bool {
	pins, err := q.install.Deployment.Current(ctx, proto.CloneOf(plan.Scenario.Ref))
	return err == nil && proto.Equal(pins, plan.Scenario.Tuple)
}

func (q *proofBinding) OpenProof(ctx context.Context, ref *v1.FleetScenarioRef, id string) (ProofSession, error) {
	if _, err := q.ProofAuthority(ctx, proofPID(ctx)); err != nil {
		return ProofSession{}, err
	}
	for _, plan := range q.install.Plans {
		if plan.ExerciseID != id || !proto.Equal(plan.Scenario.Ref, ref) {
			continue
		}
		if !q.current(ctx, plan) {
			return ProofSession{}, fleetproof.ErrScenario
		}
		cursor, err := q.install.Open(ctx, id)
		if err != nil || cursor.Next == nil || !cursor.Sources.ready() || cursor.ExerciseID != id ||
			!currentProofFact(cursor.Freshness, q.ports.Clock.Now()) {
			return ProofSession{}, fleetproof.ErrUnavailable
		}
		return ProofSession{
			Scenario:   plan.Scenario,
			Program:    plan.Program,
			QueueID:    q.queueID,
			AliasKey:   q.install.AliasKey,
			Deployment: q.install.Deployment,
			Sealer:     q.install.Sealer,
			Sources:    cursor.Sources,
			Order:      cursor.Order,
			Next:       cursor.Next,
			Loss:       proofLoss{q, plan},
		}, nil
	}
	return ProofSession{}, fleetproof.ErrScenario
}

// Only the live effect requires a still-current broker owner. Lookup after
// loss must work even after the grant is gone and must never reissue it.
type proofLoss struct {
	queue *proofBinding
	plan  ProofPlan
}

func (l proofLoss) matches(target fleetproof.Intervention) bool {
	return completeTarget(target) && target.ExerciseID == l.plan.ExerciseID &&
		target.WorkloadID == l.plan.Program.Loss &&
		target.RequestID == l.plan.Scenario.Bindings[l.plan.Program.Loss].RequestID
}

func (l proofLoss) InterruptIf(
	ctx context.Context,
	target fleetproof.Intervention,
	check func(ProofOwnership) error,
) (*v1.ProofObservation, error) {
	if !l.matches(target) || check == nil || !l.queue.current(ctx, l.plan) {
		return nil, errProofDenied
	}
	history, err := l.queue.ports.Store.ReadFleetHistory(ctx, target.RequestID)
	if err != nil || !l.queue.approved(ctx, target.Occurrence, history.Request) {
		return nil, errProofDenied
	}
	owner, err := l.queue.broker.CurrentAttempt(ctx, target.GrantID)
	if err != nil || owner.RequestID != target.RequestID || owner.AttemptID != target.AttemptID ||
		owner.GrantID != target.GrantID || owner.HolderID != target.HolderID || owner.LeaseID != target.LeaseID ||
		!proto.Equal(owner.Machine, target.Machine) {
		return nil, errProofDenied
	}
	fact, err := l.queue.install.Loss.InterruptIf(ctx, target, check)
	if err != nil {
		return fact, fmt.Errorf("interrupt owned attempt: %w", err)
	}
	return fact, nil
}

func (l proofLoss) LookupIntervention(
	ctx context.Context,
	target fleetproof.Intervention,
) (*v1.ProofObservation, error) {
	if !l.matches(target) || !l.queue.current(ctx, l.plan) {
		return nil, errProofDenied
	}
	fact, err := l.queue.install.Loss.LookupIntervention(ctx, target)
	if err != nil {
		return fact, fmt.Errorf("lookup intervention: %w", err)
	}
	return fact, nil
}

// An offer is a rendezvous with one existing ordinary Acquire, not a work
// queue. That caller owns the envelope, context, grant, completion and retries.
type proofOffer struct {
	plan     ProofPlan
	key      fleetproof.Occurrence
	binding  fleet.Binding
	mu       sync.Mutex
	prepared chan struct{}
	waiting  *proofWait
}

type proofWait struct {
	closed  <-chan struct{}
	release chan *fv.FleetRequest
	ack     chan error
	claimed bool
}

func closedProof(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (offer *proofOffer) probe() bool { return offer.key.WorkloadID == offer.plan.Program.Relocation }

func (offer *proofOffer) ready() bool {
	select {
	case <-offer.prepared:
		offer.mu.Lock()
		defer offer.mu.Unlock()
		return !offer.waiting.claimed && !closedProof(offer.waiting.closed)
	default:
		return offer.probe()
	}
}

// The binding includes private fields absent from the wire request. Compare
// those too. Only the driver's durable arrival stamp may differ at submission.
func sameProofBinding(expected, actual fleet.Binding) bool {
	if expected.Checkout != actual.Checkout {
		return false
	}
	return expected.RequestID == actual.RequestID && reflect.DeepEqual(expected.Selection, actual.Selection) &&
		slices.Equal(expected.Files, actual.Files) &&
		slices.Equal(expected.Argv, actual.Argv) &&
		proto.Equal(expected.Minimum.Wire(), actual.Minimum.Wire()) &&
		proto.Equal(expected.Origin, actual.Origin) &&
		proto.Equal(expected.Policy, actual.Policy) &&
		proto.Equal(expected.Runner, actual.Runner) &&
		proto.Equal(expected.Capabilities, actual.Capabilities) &&
		proto.Equal(expected.Submitted, actual.Submitted) &&
		proto.Equal(expected.Provenance, actual.Provenance) &&
		proto.Equal(expected.Reproduces, actual.Reproduces) &&
		slices.EqualFunc(expected.Keys, actual.Keys, func(x, y *fv.FleetWorkKey) bool { return proto.Equal(x, y) }) &&
		slices.EqualFunc(expected.Prior, actual.Prior, func(x, y *fv.FleetFeedback) bool { return proto.Equal(x, y) })
}

func (q *proofBinding) forward(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if err := q.broker.Acquire(ctx, req, send); err != nil {
		return fmt.Errorf("fleet acquire: %w", err)
	}
	return nil
}

func (q *proofBinding) acquire(
	ctx context.Context,
	offer *proofOffer,
	req grants.Request,
	send func(grants.Event) error,
) error {
	binding := req.Fleet.Binding
	if !sameProofBinding(offer.binding, *binding) || offer.probe() != req.Fleet.RelocationProbe {
		return fleet.ErrStaleRuling
	}
	if offer.probe() {
		return q.forward(ctx, req, send)
	}
	history, err := q.ports.Store.ReadFleetHistory(ctx, binding.RequestID)
	if err == nil {
		if !q.resume(ctx, offer, req, history) {
			return fleet.ErrStaleRuling
		}
		return q.forward(ctx, req, send)
	}
	if !errors.Is(err, sql.ErrNoRows) || req.GrantID != "" || req.Fleet.Previous != nil ||
		!binding.Arrived.Equal(offer.binding.Arrived) {
		return fleet.ErrStaleRuling
	}
	waiter := &proofWait{closed: ctx.Done(), release: make(chan *fv.FleetRequest, 1), ack: make(chan error, 1)}
	offer.mu.Lock()
	if offer.waiting != nil {
		offer.mu.Unlock()
		return fleet.ErrStaleRuling
	}
	offer.waiting = waiter
	close(offer.prepared)
	offer.mu.Unlock()
	select {
	case <-ctx.Done():
		return fmt.Errorf("withdraw prepared occurrence: %w", ctx.Err())
	case <-q.closed:
		return grants.ErrClosed
	case expected := <-waiter.release:
		stamped := *binding
		stamped.Arrived = expected.Arrived.AsTime()
		req.Fleet.Binding = &stamped
		req.Fleet.Expected = expected
		return acknowledge(
			waiter.ack,
			send,
			func(notify func(grants.Event) error) error { return q.broker.Acquire(ctx, req, notify) },
		)
	}
}

func (q *proofBinding) approved(ctx context.Context, key fleetproof.Occurrence, req *fv.FleetRequest) bool {
	if req.GetRequestId() != key.RequestID {
		return false
	}
	approval, err := q.install.Approve(ctx, key, proto.CloneOf(req))
	return err == nil && currentProofFact(approval.Freshness, q.ports.Clock.Now()) && approval.PolicyApproved &&
		approval.GameFree && approval.LossAuthorized && knownPositive(approval.HourlyUSD)
}

// Readoption and normal reoffers carry the journaled arrival, never the time
// of the new connection. A holder name cannot substitute for the right grant.
func (q *proofBinding) resume(ctx context.Context, offer *proofOffer, req grants.Request, history fleet.History) bool {
	if !q.current(ctx, offer.plan) {
		return false
	}
	if !q.approved(ctx, offer.key, history.Request) {
		return false
	}
	if req.GrantID != "" {
		owner, _ := store.FleetOwner(history)
		if owner.GrantID != req.GrantID || owner.RequestID != req.Fleet.Binding.RequestID {
			return false
		}
	}
	binding := *req.Fleet.Binding
	binding.Arrived = history.Request.Arrived.AsTime()
	if q.ports.Work.Revalidate(ctx, binding, history.Request) != nil {
		return false
	}
	req.Fleet.Binding = &binding
	req.Fleet.Expected = history.Request
	return true
}

// Position is emitted only after the broker commits intake, before a ruling.
func acknowledge(ack chan error, send func(grants.Event) error, acquire func(func(grants.Event) error) error) error {
	err := acquire(func(event grants.Event) error {
		if err := send(event); err != nil {
			return err
		}
		if event.Position > 0 && ack != nil {
			ack <- nil
			ack = nil
		}
		return nil
	})
	if ack != nil {
		ack <- fleetproof.ErrUnpublished
	}
	return err
}

// Join a refused non-executable stream to its committed ruling.
func (q *proofBinding) probeResult(ctx context.Context, work ProofWork, result error) error {
	if q.install.Refusal == nil || !errors.Is(result, grants.ErrRefused) {
		return result
	}
	id := work.Occurrence.RequestID
	history, err := q.ports.Store.ReadFleetHistory(ctx, id)
	if err != nil || history.ValidateLinks() != nil || !proto.Equal(history.Request, work.Request) {
		return fleetproof.ErrUnpublished
	}
	if q.install.Refusal(id, history) != nil {
		return fleetproof.ErrUnpublished
	}
	return nil
}

func (q *proofBinding) Enqueue(ctx context.Context, work ProofWork) error {
	if _, err := q.Inspect(ctx, work); err != nil {
		return err
	}
	offer := q.offers[work.Occurrence.RequestID]
	var ack chan error
	var closed <-chan struct{}
	if offer.probe() {
		ack = make(chan error, 1)
		req := grants.Request{Command: work.Binding.Argv, Repository: work.Binding.Selection.Repository,
			Fleet: &grants.Occurrence{Binding: &work.Binding, Expected: work.Request, RelocationProbe: true}}
		probeCtx := context.WithoutCancel(ctx)
		go func() {
			// There is no executable caller, even on the origin. The durable
			// journal and cursor report the decision after enqueue.
			err := acknowledge(ack, func(event grants.Event) error {
				if event.Grant != nil {
					return errProofSafety
				}
				return nil
			}, func(send func(grants.Event) error) error { return q.commands.cfg.Pools.Acquire(probeCtx, req, send) })
			err = q.probeResult(probeCtx, work, err)
			if err != nil && !errors.Is(err, grants.ErrClosed) {
				q.commands.cfg.Logger.ErrorContext(probeCtx, "fleet policy probe ended", "err", err)
			}
		}()
	} else {
		offer.mu.Lock()
		waiter := offer.waiting
		if waiter == nil || waiter.claimed || closedProof(waiter.closed) {
			offer.mu.Unlock()
			return fleetproof.ErrUnpublished
		}
		waiter.claimed = true
		closed = waiter.closed
		waiter.release <- proto.CloneOf(work.Request)
		ack = waiter.ack
		offer.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		return fleetproof.ErrUnpublished
	case <-q.closed:
		return fleetproof.ErrUnpublished
	case <-closed:
		return fleetproof.ErrUnpublished
	case err := <-ack:
		return err
	}
}

func (offer *proofOffer) matches(work ProofWork) bool {
	request := work.Request
	return offer.key == work.Occurrence && offer.probe() == work.RelocationProbe &&
		sameProofBinding(offer.binding, work.Binding) &&
		request.GetRequestId() == offer.key.RequestID &&
		request.Pins != nil &&
		request.Arrived.IsValid() &&
		request.Arrived.AsTime().Equal(work.Binding.Arrived)
}

func (q *proofBinding) Inspect(ctx context.Context, work ProofWork) (ProofReadiness, error) {
	var facts ProofReadiness
	if _, err := q.ProofAuthority(ctx, proofPID(ctx)); err != nil {
		return facts, err
	}
	offer := q.offers[work.Occurrence.RequestID]
	if offer == nil || !offer.matches(work) || !offer.ready() || !q.current(ctx, offer.plan) ||
		q.ports.Work.Revalidate(ctx, work.Binding, work.Request) != nil {
		return facts, fleet.ErrStaleRuling
	}
	if _, err := q.ports.Store.ReadFleetHistory(ctx, offer.key.RequestID); !errors.Is(err, sql.ErrNoRows) {
		return facts, fleet.ErrStaleRuling
	}
	approval, err := q.install.Approve(ctx, offer.key, proto.CloneOf(work.Request))
	if err != nil || !currentProofFact(approval.Freshness, q.ports.Clock.Now()) {
		return facts, errProofSafety
	}
	facts, err = q.safety(ctx, approval)
	if err != nil {
		return facts, err
	}
	// Read the approved template for passive locked-tool verification.
	// The safety check above and ordinary intake retain the actual wave stamp.
	work.Request = proto.CloneOf(work.Request)
	work.Request.Arrived = timestamppb.New(offer.binding.Arrived)
	work.Binding.Arrived = offer.binding.Arrived
	return q.routes(ctx, work, offer.plan.Program, facts)
}

func (q *proofBinding) safety(ctx context.Context, approval ProofApproval) (ProofReadiness, error) {
	launcher := q.ports.Provider.Launcher
	var facts ProofReadiness
	control := CapacityController{
		Authority: launcher.Authority,
		Journal:   q.ports.Store,
		Signals:   CapacitySignals{Now: q.ports.Clock.Now},
	}
	turn, err := control.read(ctx)
	if err != nil || turn.head.Pending != nil {
		return facts, errProofSafety
	}
	obs, failure := launcher.Authority.observe(ctx, launcher, turn.head, q.ports.Clock.Now)
	action := fleet.CapacityLaunch
	if obs.Presence == fleet.CapacityPresent {
		action = fleet.CapacityReuse
	}
	facts = ProofReadiness{
		QueueID:          q.queueID,
		Class:            launcher.Authority.Class,
		Provider:         obs.Provider,
		HourlyUSD:        approval.HourlyUSD,
		GameFree:         approval.GameFree,
		PolicyApproved:   approval.PolicyApproved,
		LossAuthorized:   approval.LossAuthorized,
		BudgetAuthorized: permitted(launcher.Authority.Class, obs, action),
	}
	if failure != "" || !facts.safe(q.ports.Clock.Now()) {
		return ProofReadiness{}, errProofSafety
	}
	return facts, nil
}

type proofInventoryKey struct{}

// ProofInventoryRequest returns the already revalidated occurrence only
// during passive route inspection, before the broker records intake.
func ProofInventoryRequest(ctx context.Context, id string) *fv.FleetRequest {
	req, ok := ctx.Value(proofInventoryKey{}).(*fv.FleetRequest)
	if !ok || id == "" || req.GetRequestId() != id {
		return nil
	}
	return proto.CloneOf(req)
}

func (q *proofBinding) routes(
	ctx context.Context,
	work ProofWork,
	program fleetproof.Program,
	facts ProofReadiness,
) (ProofReadiness, error) {
	now := q.ports.Clock.Now
	ctx = context.WithValue(ctx, proofInventoryKey{}, work.Request)
	inventory, err := q.ports.Site.Inventory(ctx, work.Binding, now())
	if err != nil || inventory.Version == "" || inventory.Inventory.StoreUnavailable ||
		work.RelocationProbe && !work.Request.OriginOnly {
		return ProofReadiness{}, errProofRoute
	}
	control := ProofController{Now: now, Program: program, Negotiator: q.ports.Site}
	for id, candidate := range inventory.Routes {
		candidate.Inventory = inventory.Inventory
		if id == "" || !control.permittedProfile(work, candidate.Profile) ||
			!eligibleProofRoute(candidate, work.Request, now()) {
			continue
		}
		peer, readyErr := q.ports.Site.Ready(ctx, candidate)
		if readyErr == nil && control.active(peer, work.Request.Pins.DeclarationVersion) {
			facts.Peer = peer
			facts.Candidates = append(facts.Candidates, candidate)
		}
	}
	if len(facts.Candidates) == 0 {
		return ProofReadiness{}, errProofRoute
	}
	return facts, nil
}
