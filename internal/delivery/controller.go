// Package delivery records Designs and directs their execution on the controller.
package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/reuse"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/artifacts"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	"github.com/joshsymonds/vada/internal/delivery/peer"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	retired     = "retired"
	running     = "running"
	blocked     = "blocked"
	queued      = "queued"
	ended       = "ended"
	active      = v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE
	paused      = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED
	withdrawn   = v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN
	director    = "Director"
	engineer    = "Engineer"
	implementer = "Implementer"
	reviewer    = "Reviewer"
	shipper     = "Shipper"
	owner       = "owner"
)

// Controller serializes decisions for one Design, while unrelated Designs and
// external checks can proceed independently. PostgreSQL is authoritative.
type Controller struct {
	// DirectorEvent delivers notices through the session manager, including after a move.
	DirectorEvent func(context.Context, enginehost.DeliverRequest) error
	// DesignChanged schedules a recheck of optional waits. Set before Start.
	// It runs under the Design gate and must not block.
	DesignChanged func()

	// Scheduler chooses between feasible placements, set before Start. Without one the ledger's default applies.
	Scheduler     Chooser
	ShipperChat   Chooser
	ThreadChanges func(int64, []string)
	threadIndex   threadIndex
	owning        sync.Mutex // serializes the owner's fleet operations
	ledger        *fleet.Ledger

	shared    *reuse.Store // nil when shared results are unavailable
	fleetWake chan struct{}
	flights   sync.Map // execution to its running driver
	placing   placer

	// CommandPending durably registers a session's first asynchronous submission.
	// Set before Start. Recovery may retry the same actor and operation after a crash.
	CommandPending func(ctx context.Context, actor, operation string) error
	// CommandChanged schedules a wake check after committing a terminal result.
	CommandChanged func()
	commandWake    chan struct{}
	liveCommands   sync.Map // session command key to whether scheduled, until settled
	// WorkerScope is the configured systemd-run path, set before Start.
	WorkerScope string
	// Integrator prepares the commits that a project publishes. New has it run the command of the agreed policy. Another
	// one is set before Start.
	Integrator Integrator
	// Alerts is the owner's alert inbox, set before Start. Without it incidents show in the records only.
	Alerts        Alerts
	db            *store.Store
	steps         *enginehost.Steps
	root, host    string
	log           *slog.Logger
	mu            sync.Mutex
	sourceMu      sync.Mutex                        // Serialize source publication and recovery, including discovery.
	knownSources  map[string]*v1.ProjectEnvironment // public checkout paths under sourceMu
	profileMu     sync.Mutex                        // Serialize owner changes to the source default across Designs.
	locks         map[string]*lock
	snapshots     map[string]chan struct{} // under mu, only during snapshot admission or cleanup
	directors     sync.Map                 // Open Design ID to owner conversation ID.
	checking      sync.Map
	lanes         sync.Map // lane ID to repository
	shippable     sync.Map // Design ID to the digest of what its lane last read
	artifacts     artifacts.Turns
	underway      sync.Map // Rollouts whose activation or health check runs without the Design's gate
	moves         sync.Map // Batch ID to the base that its lane was last told of
	raised        sync.Map // Alert ID to whether the inbox is done with it, since this controller started
	settledOrders sync.Map // immutable order charges by execution until the next retention sweep
	executions    sync.Map // live execution id to Design id, never an authority cache
	wake          chan struct{}
	dirty         map[string]bool // Design IDs under mu, empty ID requests full recovery
	retryScan     chan struct{}
	intervals     clock.Clock
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	now           func() time.Time
}

type lock struct {
	// At most one conversation wake per Design is in flight. It never holds
	// the gate while waiting for a remote session to resume.
	notifying     context.CancelFunc
	noticeID      string
	noticeSession string
	stopTimer     func() bool
	sync.Mutex
	launching      atomic.Pointer[roleLaunch]
	watchMu        sync.Mutex
	changed        chan struct{}
	wakeDigest     []byte               // last committed input to optional Director waits
	commandWaiters map[*job]chan string // session links awaiting a terminal Design attempt

	// Protected by Controller.mu so a slow reconciliation cannot hold up dispatch.
	scanning, pending bool
}

// The Design gate serializes launches after workspace transfer. A provider
// can inspect before Start returns, while its durable invocation is queued.
type roleLaunch struct {
	actor string
	done  chan struct{}
}

func (l *lock) beginLaunch(actor string) func() {
	start := &roleLaunch{actor: actor, done: make(chan struct{})}
	l.launching.Store(start)
	return func() {
		l.launching.Store(nil)
		close(start.done)
	}
}

// Only the starting role waits. Read and authorize from the committed
// snapshot afterwards, including when the launch or its save failed.
func (l *lock) waitForLaunch(ctx context.Context, actor string) error {
	start := l.launching.Load()
	if start == nil || start.actor != actor {
		return nil
	}
	select {
	case <-start.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for role launch: %w", ctx.Err())
	}
}

// Subscribe before reading the committed snapshot. A concurrent commit is
// either visible in the read or closes this channel, so a waiter cannot miss it.
// Never hold watchMu during a database read or while waiting for a decision.
func (l *lock) watch() <-chan struct{} {
	l.watchMu.Lock()
	defer l.watchMu.Unlock()
	return l.changed
}

func (l *lock) signal() {
	l.watchMu.Lock()
	defer l.watchMu.Unlock()
	close(l.changed)
	l.changed = make(chan struct{})
}

func (c *Controller) gate(id string) *lock {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.locks[id] == nil {
		c.locks[id] = &lock{changed: make(chan struct{})}
	}
	return c.locks[id]
}

type state struct {
	sessionPlan *sessionPlan
	controller  *Controller
	*v1.Design
	record         *v1.DeliveryRecord
	version        int64
	id             string
	gate           *lock
	savedEntries   int
	savedNotice    *v1.Notice // last notice addressed to the Director at load or commit
	retiring       []string   // shelved ledgers whose claims must end before this save
	operation      string
	ownerPrompt    *store.DeliveryInstruction
	agreementPath  string // recheck this local submission after policy and profile discovery
	observedSource *v1.ProjectEnvironment
	publishProfile *profile
	publishBranch  *v1.ProjectCheckout
	project        *v1.ShippingInstruction // current lane mandate, never saved on another Design
	pendingLane    bool                    // repository instructions the lane has yet to retain
	rowClosed      bool                    // PostgreSQL has closed this row
	managed        func(*state) bool
	bodies         map[string][]byte // texts that the next save stores apart from the record
}

func (s *state) agreement() *v1.AgreeRequest { return s.Agreements[len(s.Agreements)-1] }

func (c *Controller) load(ctx context.Context, id string) (*state, error) {
	s, err := c.snapshot(ctx, id)
	if err != nil || s.version == 0 {
		return s, err
	}
	if failure := c.recall(ctx, s); failure != nil {
		return nil, failure
	}
	if !s.rowClosed && (s.owesPublication() || len(s.Instructions) > 0) {
		l, laneErr := c.loadLane(ctx, laneID(s.agreement().Repository))
		if laneErr != nil {
			return nil, laneErr
		}
		// Even if this Design closes before the next lane pass, a project
		// instruction or withdrawal must remain visible to recovery.
		before := len(l.Instructions)
		l.adopt([]*state{s})
		s.pendingLane = len(l.Instructions) != before
		s.project = l.projectMandate()
	}
	return s, nil
}

// recall adds the complete history to a snapshot.
func (c *Controller) recall(ctx context.Context, s *state) error {
	batches, err := c.db.DeliveryHistory(ctx, s.id, s.version)
	if err != nil {
		return fmt.Errorf("load Design history: %w", err)
	}
	// Protobuf merge appends repeated entries and replaces each receipt by
	// its latest value, including a completion after an interrupted intent.
	merge := proto.UnmarshalOptions{Merge: true}
	for _, data := range batches {
		if err = merge.Unmarshal(data, s.record); err != nil {
			return fmt.Errorf("decode Design history: %w", err)
		}
	}
	s.savedEntries = len(s.History)
	return nil
}

// Continuation authority depends only on current state.
func (c *Controller) snapshot(ctx context.Context, id string) (*state, error) {
	row, found, err := c.db.Delivery(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read Design: %w", err)
	}
	record := &v1.DeliveryRecord{Design: &v1.Design{}}
	if !found {
		// Pin before the first draft or agreement. Loading an older Design with
		// implicit controller placement must never relocate running work.
		record.Design.Placement = c.initialPlacement()
	} else {
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return nil, fmt.Errorf("decode Design: %w", err)
		}
		if record.Design == nil || len(record.Design.Agreements) == 0 && record.Design.Draft == nil {
			return nil, errors.New("missing durable agreement")
		}
	}
	if record.Operations == nil {
		record.Operations = make(map[string]*v1.OperationReceipt)
	}
	return &state{
		controller: c, Design: record.Design,
		savedNotice: latestDirectorNotice(record.Design),
		record:      record,
		version:     row.Version,
		rowClosed:   row.Closed,
		id:          id,
		gate:        c.gate(id),
		managed:     func(s *state) bool { return c.managed(ctx, s) },
	}, nil
}

// A state is private to this operation. Omit the append-only fields
// while encoding its snapshot without cloning the entire history.
func marshalSnapshot(record *v1.DeliveryRecord) ([]byte, error) {
	h, ops := record.Design.History, record.Operations
	record.Design.History, record.Operations = nil, nil
	data, err := proto.Marshal(record)
	record.Design.History, record.Operations = h, ops
	return data, errors.Join(err)
}

func (s *state) newHistory() ([]byte, error) {
	batch := &v1.DeliveryRecord{}
	if len(s.History) > s.savedEntries {
		batch.Design = &v1.Design{History: s.History[s.savedEntries:]}
	}
	if s.operation != "" {
		batch.Operations = map[string]*v1.OperationReceipt{s.operation: s.record.Operations[s.operation]}
	}
	data, err := proto.Marshal(batch)
	if err != nil {
		return nil, fmt.Errorf("encode Design history: %w", err)
	}
	return data, nil
}

func (c *Controller) save(ctx context.Context, s *state) error {
	if err := c.retireClaims(ctx, s); err != nil {
		return err
	}
	for _, i := range s.Invocations {
		if i.State == queued && i.GetReviewTask().GetStarted() == 0 &&
			(s.closed() || i.Generation != s.Generation || !s.responsible(i)) {
			i.State = retired
		}
	}
	if s.publishProfile != nil || s.publishBranch != nil || s.observedSource != nil {
		c.sourceMu.Lock()
		defer c.sourceMu.Unlock()
		if err := c.reconcileDiscovery(ctx, s); err != nil {
			return fmt.Errorf("resolve discovered source: %w", err)
		}
	}
	history, err := s.newHistory()
	if err != nil {
		return err
	}
	digest, err := s.prepareDesignWake()
	if err != nil {
		return err
	}
	record, outputs := s.separateOutputs()
	data, err := marshalSnapshot(record)
	if err != nil {
		return fmt.Errorf("encode Design: %w", err)
	}
	row := store.DeliveryRecord{
		ID:      s.id,
		Version: s.version + 1,
		Data:    data,
		Closed:  c.finished(s),
	}
	return c.commitSnapshot(ctx, s, row, history, outputs, record, digest)
}

func (c *Controller) commitSnapshot(
	ctx context.Context,
	s *state,
	row store.DeliveryRecord,
	history []byte,
	outputs map[string][]byte,
	record *v1.DeliveryRecord,
	digest []byte,
) (result error) {
	if s.agreementPath != "" && workspace.CheckoutID(s.agreementPath) != s.agreementIdentity() {
		return stale("checkout changed before commit; restore the agreed checkout and retry")
	}
	if b := s.publishBranch; b != nil {
		if err := c.stageBranch(ctx, s, row, history); err != nil {
			return err
		}
		defer func() {
			result = errors.Join(result, c.recoverSource(context.WithoutCancel(ctx), branchKey(b)))
			if result != nil && s.version == row.Version {
				result = errors.Join(store.ErrCommitUnknown, result)
			}
			s.publishBranch = nil
		}()
	}
	if s.publishProfile != nil {
		if err := c.stageSource(ctx, s, row, history); err != nil {
			return fmt.Errorf("stage approved source: %w", err)
		}
	}
	if err := c.db.SaveDeliveryDecision(ctx, row, history, outputs, s.ownerPrompt); err != nil {
		return c.snapshotCommitError(ctx, s, err)
	}
	s.savedEntries, s.operation, s.bodies = len(s.History), "", nil
	s.savedNotice = latestDirectorNotice(s.Design)
	s.record.Outputs = record.Outputs
	s.version++
	s.ownerPrompt = nil
	s.agreementPath = ""
	s.observedSource = nil
	s.rowClosed = row.Closed
	c.indexDirector(s)
	s.cancelObsoleteNotice()
	c.indexInvocations(ctx, s)
	c.notifyDesign(s)
	s.notifyDirectorCommands()
	if c.DesignChanged != nil && !bytes.Equal(s.gate.wakeDigest, digest) {
		s.gate.wakeDigest = digest
		c.DesignChanged()
	}
	s.gate.signal()
	if s.Delivered == nil || s.publishProfile == nil {
		c.wakeDesign(s.id)
		c.wakeLane(s)
	}
	return c.publishSource(ctx, s)
}

func (c *Controller) snapshotCommitError(ctx context.Context, s *state, err error) error {
	if s.publishProfile != nil {
		err = errors.Join(err, c.recoverSource(context.WithoutCancel(ctx), s.publishProfile.Source))
	}
	// A lost acknowledgement may hide a committed pause. Invalidate
	// any transfer in flight and let waiters reread the durable state.
	if errors.Is(err, store.ErrCommitUnknown) || errors.Is(err, store.ErrDeliveryConflict) {
		s.gate.signal()
	}
	return fmt.Errorf("commit Design: %w", err)
}

func (s *state) afterClosure(m mutation) bool {
	if act, ok := m.(*v1.ActRequest); ok {
		return act.GetObserve() != nil
	}
	control, ok := m.(*v1.ControlRequest)
	return ok &&
		(control.GetObserve() != nil || control.GetMessage() != "" || control.GetStop() != "" ||
			s.Delivered != nil && control.GetEnvironment().GetActivate() == reuseRelease ||
			// A resource stays closed to others until the last write is settled.
			control.GetRollout().GetSettled() != "")
}

func (s *state) closed() bool {
	b := s.combination()
	return s.Delivered != nil || s.Execution == withdrawn || b != nil && b.State != batchActive
}

// finished reports a closed Design in which nothing runs and no write has an
// unknown result.
func (c *Controller) finished(s *state) bool {
	return s.closed() && !s.pendingLane && s.quiet() && !c.pendingChecks(s) && !s.uncertain() && !c.alerting(s)
}

func (s *state) quiet() bool {
	for _, i := range s.Invocations {
		if i.State == running || i.State == queued {
			return false
		}
	}
	return true
}

func (c *Controller) history(s *state, actor, op, cause, detail string, sub *v1.Subject) {
	s.History = append(
		s.History,
		&v1.HistoryEntry{
			Actor:       actor,
			OperationId: op,
			Cause:       cause,
			Detail:      detail,
			Subject:     sub,
			Version:     s.version + 1,
			Generation:  s.Generation,
			UnixMillis:  c.now().UnixMilli(),
		},
	)
}

func refuse(code connect.Code, msg string) error {
	return errors.Join(connect.NewError(code, errors.New(msg)))
}
func denied(msg string) error  { return refuse(connect.CodePermissionDenied, msg) }
func invalid(msg string) error { return refuse(connect.CodeInvalidArgument, msg) }
func stale(msg string) error {
	return refuse(connect.CodeFailedPrecondition, msg+"; inspect the current Design")
}

type mutation interface {
	proto.Message
	GetDesignId() string
	GetOperationId() string
}

func fingerprint(actor string, m mutation) ([]byte, error) {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode operation: %w", err)
	}
	key := fmt.Sprintf("%T/%s/", m, actor)
	sum := sha256.Sum256(append([]byte(key), raw...))
	return sum[:], nil
}

func (c *Controller) write(
	ctx context.Context,
	actor string,
	m mutation,
	out proto.Message,
	apply func(*state) error,
) error {
	id, op := m.GetDesignId(), m.GetOperationId()
	if !validID(id) || !validID(op) {
		return invalid("supply stable Design and operation identifiers")
	}
	key, err := fingerprint(actor, m)
	if err != nil {
		return err
	}
	l := c.gate(id)
	l.Lock()
	defer l.Unlock()
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	receipt := s.record.Operations[op]
	if receipt != nil && !bytes.Equal(key, receipt.Fingerprint) {
		return refuse(
			connect.CodeAlreadyExists,
			"operation identity reused with different input; choose another operation ID",
		)
	}
	// Every completed response carries at least a version or identity.
	// A publication intent with no response can be inspected under current authority.
	if len(receipt.GetResponse()) > 0 {
		return c.replay(ctx, s, receipt, m, out)
	}
	if act, ok := m.(*v1.ActRequest); receipt != nil && ok && act.GetCapture() != nil {
		return stale("capture pending or interrupted; inspect history before choosing a new operation")
	}
	if s.closed() && !s.afterClosure(m) {
		return stale("mandate ended; start a new Design")
	}
	s.operation = op
	s.record.Operations[op] = &v1.OperationReceipt{Fingerprint: key}
	if failure := apply(s); failure != nil {
		return failure
	}
	if failure := c.complete(ctx, s, op, key, out); failure != nil {
		return failure
	}
	return c.awaitResponse(ctx, s, m, out)
}

// Commit intent and its receipt before dispatch or subscription.
func (c *Controller) complete(ctx context.Context, s *state, op string, key []byte, out proto.Message) error {
	data, err := encodeReceipt(out)
	if err != nil {
		return fmt.Errorf("encode receipt: %w", err)
	}
	s.operation = op
	s.record.Operations[op] = &v1.OperationReceipt{Fingerprint: key, Response: data}
	if response, ok := out.(*v1.ActResponse); ok && (response.Observation != nil || response.Attempt != nil) {
		ctx = context.WithoutCancel(ctx)
	}
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	return captureRefusal(out)
}

// Inspect reads a role projection, optionally waiting for a later version.
func (c *Controller) Inspect(
	ctx context.Context,
	r *connect.Request[v1.InspectRequest],
) (*connect.Response[v1.InspectResponse], error) {
	req := r.Msg
	actor := r.Header().Get(protocol.HeaderSession)
	if failure := c.authorizeRole(ctx, r.Header(), actor); failure != nil {
		return nil, failure
	}
	if req.DesignId == "" && actor == "" {
		return c.list(ctx)
	}
	if !validID(req.DesignId) {
		return nil, invalid("name a Design")
	}
	return c.inspect(ctx, actor, req)
}

func (c *Controller) list(ctx context.Context) (*connect.Response[v1.InspectResponse], error) {
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open Designs: %w", err)
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return reserved(id) || combines(id) })
	out := &v1.InspectResponse{Designs: ids}
	return connect.NewResponse(out), nil
}

func (c *Controller) view(
	ctx context.Context,
	s *state,
	actor string,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	i := s.invocation(actor)
	if actor != "" && (i == nil || i.State != running) {
		return nil, denied("inspect from an active role on this Design")
	}
	if scopedReviewRead(i, r.Part) {
		return c.reviewView(ctx, s, i, r)
	}
	if r.Part == deliberationPart {
		return s.deliberationView(i, r)
	}
	if r.Part == "verification" {
		return s.verificationView(ctx, i, r)
	}
	if r.Part == guidancePart {
		return c.guidanceView(ctx, s, i, r)
	}
	if r.Part == shippingPart || r.Part == acceptancePart || r.Part == assurancePart {
		return c.shipmentView(ctx, s, i, r)
	}
	return c.recordView(ctx, s, i, r)
}

func (c *Controller) recordView(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	out := &v1.InspectResponse{Version: s.version}
	var err error
	if r.Part == diffPart {
		k := s.candidate(r.Id)
		work, accessErr := knowledge.View(s.Design, i, "work", r.Id)
		if k == nil || accessErr != nil || len(work.GetCandidates()) != 1 {
			return nil, denied("select an accessible Candidate")
		}
		out.Diff, err = workspace.Diff(ctx, s.agreement().Repository, k.Submission.Base, k.Revision)
	} else {
		record := s.Design
		if r.Part == "" || r.Part == "index" || r.Part == "work" || r.Part == "releases" {
			record = knowledge.WithConditions(record)
		}
		out.Design, err = knowledge.View(record, i, r.Part, r.Id)
	}
	if err != nil {
		return nil, invalid(err.Error())
	}
	if failure := c.restoreView(ctx, s, out.Design, r.Part, i.GetId()); failure != nil {
		return nil, failure
	}
	return connect.NewResponse(out), nil
}

// New prepares recovery. Start it after the private socket and step manager are ready.
func New(
	db *store.Store,
	steps *enginehost.Steps,
	dir, host string,
	logger *slog.Logger,
	intervals clock.Clock,
) *Controller {
	if intervals == nil {
		intervals = clock.System{}
	}
	c := &Controller{
		db:          db,
		locks:       make(map[string]*lock),
		snapshots:   make(map[string]chan struct{}),
		steps:       steps,
		root:        filepath.Join(dir, "delivery"),
		host:        host,
		log:         logger,
		wake:        make(chan struct{}, 1),
		commandWake: make(chan struct{}, 1),
		now:         intervals.Now,
		intervals:   intervals,
		retryScan:   make(chan struct{}, 1),
		fleetWake:   make(chan struct{}, 1),
		placing: placer{
			verdicts: map[string]verdict{}, watch: newHostWatch(), probing: map[string]time.Time{},
			silent: map[string]bool{}, debts: map[string]*debt{},
		},
	}
	c.ledger = fleet.New(
		&scheduledStorage{ledgerStorage: ledgerStorage{db}, controller: c},
		fleet.DefaultPolicy(),
		c.now,
	)
	c.Integrator = agreedIntegrator{c}
	return c
}

func (c *Controller) authorize(ctx context.Context, actor string) error {
	if err := peer.Authorize(ctx, filepath.Dir(c.root), actor); err != nil {
		return denied(err.Error())
	}
	return nil
}

// actionName uses the stable wire name of the validated decision.
func actionName(m proto.Message) string {
	r := m.ProtoReflect()
	return string(r.WhichOneof(r.Descriptor().Oneofs().ByName("action")).Name())
}

// The receipt refers to immutable captured output by id.
func encodeReceipt(out proto.Message) ([]byte, error) {
	if response, ok := out.(*v1.ActResponse); ok && (response.Observation != nil || response.Attempt != nil) {
		out = &v1.ActResponse{Id: response.Id, Version: response.Version}
	}
	data, err := proto.Marshal(out)
	return data, errors.Join(err)
}

func (c *Controller) replay(
	ctx context.Context,
	s *state,
	receipt *v1.OperationReceipt,
	m mutation,
	out proto.Message,
) error {
	if s.GetCheckout().GetBranch() != "" {
		if failure := c.resumeSource(ctx, branchKey(s.Checkout)); failure != nil {
			return errors.Join(store.ErrCommitUnknown, failure)
		}
	}
	if control, ok := m.(*v1.ControlRequest); ok && control.GetEnvironment() != nil {
		if failure := c.resumeSource(ctx, sourceKey(c.source(ctx, s))); failure != nil {
			return failure
		}
	}
	if err := proto.Unmarshal(receipt.Response, out); err != nil {
		return fmt.Errorf("recover operation: %w", err)
	}
	act, ok := m.(*v1.ActRequest)
	if !ok || act.GetCapture() == nil && act.GetRetryAttempt() == "" {
		return nil
	}
	response, valid := out.(*v1.ActResponse)
	if !valid {
		return errors.New("expected a capture response")
	}
	if act.GetRetryAttempt() != "" {
		response.Attempt = s.attempt(act.OperationId)
		return nil
	}
	return c.replayCapture(ctx, s, act, response)
}
func (c *Controller) replayCapture(ctx context.Context, s *state, act *v1.ActRequest, response *v1.ActResponse) error {
	if s.record.Consumers[act.OperationId] != "" {
		a := s.attempt(s.record.Consumers[act.OperationId])
		if a != nil && a.Ended == 0 && a.Schedule == nil && !act.GetCapture().Async && !exists(c.spool(a), "receipt") {
			return stale("capture in progress; inspect attempt " + a.Id)
		}
		return c.captureAnswer(ctx, s, act, response)
	}
	for _, o := range s.Observations {
		if o.Id == act.OperationId {
			if failure := c.restoreOutput(ctx, s, o); failure != nil {
				return failure
			}
			response.Observation = o
			return captureRefusal(response)
		}
	}
	return errors.New("missing observation for capture receipt")
}

// Allowed rechecks authority at a provider prompt boundary. Steps can call it
// during launch or notice delivery, while the controller holds the Design lock.
// Use the last committed state, including on restart before the first scan.
func (c *Controller) Allowed(ctx context.Context, execution string) bool {
	if design, ok := c.executions.Load(execution); ok {
		id, valid := design.(string)
		return valid && c.permits(ctx, id, execution)
	}
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return false
	}
	for _, id := range ids {
		if !reserved(id) && c.permits(ctx, id, execution) {
			c.executions.Store(execution, id)
			return true
		}
	}
	return false
}

func (c *Controller) permits(ctx context.Context, id, execution string) bool {
	s, err := c.snapshot(ctx, id)
	if err != nil {
		return false
	}
	i := s.invocation(execution)
	return s.authorized(i) && (i.State == running || i.State == queued)
}

func (c *Controller) awaitResponse(ctx context.Context, s *state, m mutation, out proto.Message) error {
	if act, ok := m.(*v1.ActRequest); ok && act.GetCapture() != nil {
		if response, valid := out.(*v1.ActResponse); valid {
			return c.captureAnswer(ctx, s, act, response)
		}
	}
	return nil
}

func executionRequest(req *v1.InspectRequest) bool {
	return req.Await || req.Part == attemptPart || req.Part == batchPart || req.Part == environmentPart
}

func (c *Controller) inspect(
	ctx context.Context,
	actor string,
	req *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	l := c.gate(req.DesignId)
	if err := l.waitForLaunch(ctx, actor); err != nil {
		return nil, err
	}
	if req.Part == pressurePart {
		return c.pressureView(ctx, actor, req)
	}
	for {
		// History is bounded by the version of the committed snapshot.
		changed := l.watch()
		s, err := c.load(ctx, req.DesignId)
		if err != nil {
			return nil, err
		}
		if s.version == 0 {
			return nil, refuse(connect.CodeNotFound, "unknown Design")
		}
		if executionRequest(req) {
			read := c.executionView
			if req.Part == deliberationPart {
				read = c.view
			}
			answer, e := read(ctx, s, actor, req)
			if !errors.Is(e, errAwait) {
				return answer, e
			}
		} else if req.AfterVersion < s.version || req.Part == shippingPart {
			return c.view(ctx, s, actor, req)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for Design: %w", ctx.Err())
		case <-changed:
		}
	}
}

func (c *Controller) publishSource(ctx context.Context, s *state) error {
	p := s.publishProfile
	if p == nil {
		return nil
	}
	defer c.wakeFleet()
	if err := c.finishSource(p.Source, p.Public); err != nil {
		c.log.ErrorContext(ctx, "save approved source profile", "design", s.id, "error", err)
		return err
	}
	s.publishProfile = nil
	c.wakeDesign("")
	return nil
}

func (c *Controller) indexInvocations(ctx context.Context, s *state) {
	for _, i := range s.Invocations {
		if i.State == running || i.State == queued {
			c.executions.Store(i.Id, s.id)
		} else {
			c.executions.Delete(i.Id)
			if i.State == retired {
				c.clearMaterials(ctx, s, i)
			}
		}
	}
}
