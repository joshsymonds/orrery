package fleettransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// Activity exclusion rides only the existing owner control. The owner call
// carries one activityCall; the reply carries one activityReply. Exactly four
// operations exist, and each names only the fields it needs. Nothing here adds
// a command, a listener, a credential or a trust path.

const (
	activityOpAcquire = "acquire"
	activityOpRecover = "recover"
	activityOpRead    = "read"
	activityOpRelease = "release"
)

// Codes name a destination refusal the controller must not mistake for a
// lease. An absent code on a reply means the operation was applied.
const (
	activityCodeRefused = "refused"
	activityCodeStale   = "stale"
	activityCodeLost    = "lost"
)

// wireIdentity mirrors ActivityIdentity on the wire, with explicit tags.
type wireIdentity struct {
	ExerciseID          string `json:"exerciseId"`
	RequestID           string `json:"requestId"`
	GrantID             string `json:"grantId"`
	LeaseID             string `json:"leaseId"`
	HolderID            string `json:"holderId"`
	AttemptID           string `json:"attemptId"`
	MachineID           string `json:"machineId"`
	ProviderIncarnation string `json:"providerIncarnation"`
	InstanceID          string `json:"instanceId"`
	OperationID         string `json:"operationId"`
}

// The wire identity has the same fields as ActivityIdentity, so it converts
// directly; only the JSON tags differ.
func toWireIdentity(id ActivityIdentity) wireIdentity {
	return wireIdentity(id)
}

func (w wireIdentity) identity() ActivityIdentity {
	return ActivityIdentity(w)
}

// wireLease mirrors ActivityLease on the wire.
type wireLease struct {
	Identity   wireIdentity `json:"identity"`
	BootID     string       `json:"bootId"`
	Generation uint64       `json:"generation"`
	Connection uint64       `json:"connection"`
}

func toWireLease(l ActivityLease) wireLease {
	return wireLease{
		Identity:   toWireIdentity(l.Identity),
		BootID:     l.BootID,
		Generation: l.Generation,
		Connection: l.Connection,
	}
}

func (w wireLease) lease() ActivityLease {
	return ActivityLease{
		Identity:   w.Identity.identity(),
		BootID:     w.BootID,
		Generation: w.Generation,
		Connection: w.Connection,
	}
}

// activityCall is one exact operation. Acquire and Recover carry only the
// identity, Read and Release carry only the lease.
type activityCall struct {
	Op       string        `json:"op"`
	Identity *wireIdentity `json:"identity,omitempty"`
	Lease    *wireLease    `json:"lease,omitempty"`
}

// exact reports whether the call names one of the four operations with exactly
// the fields that operation takes, and no others.
func (c activityCall) exact() bool {
	hasIdentity, hasLease := c.Identity != nil, c.Lease != nil
	switch c.Op {
	case activityOpAcquire, activityOpRecover:
		return hasIdentity && !hasLease
	case activityOpRead, activityOpRelease:
		return hasLease && !hasIdentity
	}
	return false
}

// activityWireReading is the destination's own reading. It has no operator
// decision: the decision is never taken from the destination.
type activityWireReading struct {
	BootID          string         `json:"boot"`
	Generation      uint64         `json:"generation"`
	Connection      uint64         `json:"connection"`
	ObservedAt      time.Time      `json:"observedAt"`
	ValidUntil      time.Time      `json:"validUntil"`
	Authenticated   bool           `json:"authenticated"`
	Running         []wireIdentity `json:"running"`
	Complete        bool           `json:"complete"`
	CollectionClear bool           `json:"collectionClear"`
}

// activityReply is authenticated exactly like the status reply: the binding
// names the destination identity and the protocol must match.
type activityReply struct {
	Binding  string               `json:"binding"`
	Protocol uint32               `json:"protocol"`
	Code     string               `json:"code,omitempty"`
	Held     bool                 `json:"held,omitempty"`
	Lease    *wireLease           `json:"lease,omitempty"`
	Reading  *activityWireReading `json:"reading,omitempty"`
}

// controlActivity serves one activity call. Any call that is not exactly one
// of the four operations, or that mixes in a legacy field, gets no reply.
func (s *OwnerService) controlActivity(ctx context.Context, file *os.File, call ownerCall) {
	if call.Fence != nil || call.Acquire != "" || call.Release != "" || s.activity == nil {
		return
	}
	reply, ok := s.applyActivity(ctx, *call.Activity)
	if !ok {
		return
	}
	reply.Binding = statusBinding(s.host)
	reply.Protocol = ProtocolVersion
	_ = json.NewEncoder(file).Encode(reply)
}

// applyActivity runs the exact operation on the destination's activity owner.
// ok is false for a call outside the vocabulary. A destination refusal or
// uncertainty is returned as a coded reply, never as a lease.
func (s *OwnerService) applyActivity(ctx context.Context, op activityCall) (activityReply, bool) {
	if !op.exact() {
		return activityReply{}, false
	}
	var reply activityReply
	var err error
	switch op.Op {
	case activityOpAcquire:
		reply, err = s.activityAcquire(ctx, op.Identity.identity())
	case activityOpRecover:
		reply, err = s.activityRecover(ctx, op.Identity.identity())
	case activityOpRead:
		reply, err = s.activityRead(ctx, op.Lease.lease())
	case activityOpRelease:
		err = s.activity.Release(ctx, op.Lease.lease())
	}
	if err != nil {
		return activityReply{Code: activityCode(err)}, true
	}
	return reply, true
}

func (s *OwnerService) activityAcquire(
	ctx context.Context,
	want ActivityIdentity,
) (activityReply, error) {
	lease, err := s.activity.Acquire(ctx, want)
	if err != nil {
		return activityReply{}, err
	}
	wire := toWireLease(lease)
	return activityReply{Lease: &wire}, nil
}

func (s *OwnerService) activityRecover(
	ctx context.Context,
	want ActivityIdentity,
) (activityReply, error) {
	lease, held, err := s.activity.Recover(ctx, want)
	if err != nil || !held {
		return activityReply{}, err
	}
	wire := toWireLease(lease)
	return activityReply{Held: true, Lease: &wire}, nil
}

func (s *OwnerService) activityRead(
	ctx context.Context,
	lease ActivityLease,
) (activityReply, error) {
	reading, err := s.activity.Read(ctx, lease)
	if err != nil {
		return activityReply{}, err
	}
	running := make([]wireIdentity, 0, len(reading.Running))
	for _, id := range reading.Running {
		running = append(running, toWireIdentity(id))
	}
	return activityReply{Reading: &activityWireReading{
		BootID:          reading.BootID,
		Generation:      reading.Generation,
		Connection:      reading.Connection,
		ObservedAt:      reading.ObservedAt,
		ValidUntil:      reading.ValidUntil,
		Authenticated:   reading.Authenticated,
		Running:         running,
		Complete:        reading.Complete,
		CollectionClear: reading.CollectionClear,
	}}, nil
}

func activityCode(err error) string {
	switch {
	case errors.Is(err, ErrActivityRefused):
		return activityCodeRefused
	case errors.Is(err, ErrActivityStale):
		return activityCodeStale
	default:
		return activityCodeLost
	}
}

// SSHActivity is the controller's transport for ActivityExclusion. Every method
// is one exact activity call on SSHOwner's existing authenticated control.
type SSHActivity struct {
	Owner SSHOwner
}

var _ ActivityExclusion = SSHActivity{}

// ScopedDecision is the controller's operator decision together with the exact
// lease it was taken for. The controller refuses it unless Lease equals the
// lease it holds, so a decision for another lease can never be attached.
type ScopedDecision struct {
	Lease    ActivityLease
	Decision ActivityDecision
}

// ActivityDecisionSource returns the controller's own current operator decision
// for the lease asked for. The destination never supplies it.
type ActivityDecisionSource func(context.Context, ActivityLease) (ScopedDecision, error)

// ControllerActivity joins the controller's independent decision to the
// readings of an exclusion. Build it with NewControllerActivity.
type ControllerActivity struct {
	exclusion ActivityExclusion
	decision  ActivityDecisionSource
}

var _ ActivityExclusion = ControllerActivity{}

// NewControllerActivity joins the controller's independent decision to the
// readings of exclusion. A missing exclusion or decision source refuses.
func NewControllerActivity(
	exclusion ActivityExclusion,
	decision ActivityDecisionSource,
) (ControllerActivity, error) {
	if exclusion == nil || decision == nil {
		return ControllerActivity{}, ErrActivityRefused
	}
	return ControllerActivity{exclusion: exclusion, decision: decision}, nil
}

// Acquire delegates to the exclusion. A zero adapter refuses.
func (c ControllerActivity) Acquire(
	ctx context.Context,
	want ActivityIdentity,
) (ActivityLease, error) {
	if c.exclusion == nil {
		return ActivityLease{}, ErrActivityRefused
	}
	lease, err := c.exclusion.Acquire(ctx, want)
	if err != nil {
		return ActivityLease{}, fmt.Errorf("activity acquire: %w", err)
	}
	return lease, nil
}

// Recover delegates to the exclusion. A zero adapter refuses.
func (c ControllerActivity) Recover(
	ctx context.Context,
	want ActivityIdentity,
) (ActivityLease, bool, error) {
	if c.exclusion == nil {
		return ActivityLease{}, false, ErrActivityRefused
	}
	lease, held, err := c.exclusion.Recover(ctx, want)
	if err != nil {
		return ActivityLease{}, false, fmt.Errorf("activity recover: %w", err)
	}
	return lease, held, nil
}

// Release delegates to the exclusion. A zero adapter refuses.
func (c ControllerActivity) Release(ctx context.Context, lease ActivityLease) error {
	if c.exclusion == nil {
		return ErrActivityRefused
	}
	if err := c.exclusion.Release(ctx, lease); err != nil {
		return fmt.Errorf("activity release: %w", err)
	}
	return nil
}

// Read attaches the controller's decision to the destination's reading. The
// decision must name exactly lease and carry an operator and approval; anything
// else refuses before any exchange.
func (c ControllerActivity) Read(
	ctx context.Context,
	lease ActivityLease,
) (ActivityReading, error) {
	if c.exclusion == nil || c.decision == nil || !lease.Complete() {
		return ActivityReading{}, ErrActivityRefused
	}
	// The controller's decision comes first, so a missing or failed decision
	// never reaches the destination.
	scoped, err := c.decision(ctx, lease)
	if err != nil || scoped.Lease != lease ||
		scoped.Decision.OperatorID == "" || scoped.Decision.ApprovalID == "" {
		return ActivityReading{}, errors.Join(ErrActivityRefused, err)
	}
	reading, err := c.exclusion.Read(ctx, lease)
	if err != nil {
		return ActivityReading{}, fmt.Errorf("activity read: %w", err)
	}
	reading.Decision = scoped.Decision
	return reading, nil
}

func (a SSHActivity) do(ctx context.Context, op activityCall) (activityReply, error) {
	host, out, err := a.Owner.exchange(ctx, ownerCall{Activity: &op})
	if err != nil {
		return activityReply{}, errors.Join(ErrActivityLost, err)
	}
	return a.Owner.activityResponse(host, out)
}

// activityResponse authenticates a reply exactly as the status reply is: the
// peer must be unchanged, the binding and protocol must match. A reply that
// cannot be authenticated is uncertain, because the destination may hold a lease.
func (s SSHOwner) activityResponse(host fleet.Authority, out []byte) (activityReply, error) {
	var reply activityReply
	current, ok := s.AuthenticatedPeer()
	if !ok || !sameOwner(host, current) || json.Unmarshal(out, &reply) != nil ||
		reply.Binding != statusBinding(host) || reply.Protocol != ProtocolVersion {
		return activityReply{}, ErrActivityLost
	}
	switch reply.Code {
	case "":
		return reply, nil
	case activityCodeRefused:
		return activityReply{}, ErrActivityRefused
	case activityCodeStale:
		return activityReply{}, ErrActivityStale
	default:
		return activityReply{}, ErrActivityLost
	}
}

// Acquire asks the destination to hold exclusion of exactly want.
func (a SSHActivity) Acquire(ctx context.Context, want ActivityIdentity) (ActivityLease, error) {
	if !want.Complete() {
		return ActivityLease{}, ErrActivityRefused
	}
	id := toWireIdentity(want)
	reply, err := a.do(ctx, activityCall{Op: activityOpAcquire, Identity: &id})
	if err != nil {
		return ActivityLease{}, err
	}
	if reply.Lease == nil || !reply.Lease.lease().Complete() ||
		reply.Lease.Identity.identity() != want {
		return ActivityLease{}, ErrActivityLost
	}
	return reply.Lease.lease(), nil
}

// Recover returns the lease the destination still holds for want, if any.
func (a SSHActivity) Recover(
	ctx context.Context,
	want ActivityIdentity,
) (ActivityLease, bool, error) {
	if !want.Complete() {
		return ActivityLease{}, false, ErrActivityRefused
	}
	id := toWireIdentity(want)
	reply, err := a.do(ctx, activityCall{Op: activityOpRecover, Identity: &id})
	if err != nil {
		return ActivityLease{}, false, err
	}
	if !reply.Held {
		return ActivityLease{}, false, nil
	}
	if reply.Lease == nil || !reply.Lease.lease().Complete() ||
		reply.Lease.Identity.identity() != want {
		return ActivityLease{}, false, ErrActivityLost
	}
	return reply.Lease.lease(), true, nil
}

// Read returns the destination's reading under lease without any decision.
// The reading must belong to the lease's boot, generation and connection.
func (a SSHActivity) Read(ctx context.Context, lease ActivityLease) (ActivityReading, error) {
	if !lease.Complete() {
		return ActivityReading{}, ErrActivityRefused
	}
	wire := toWireLease(lease)
	reply, err := a.do(ctx, activityCall{Op: activityOpRead, Lease: &wire})
	if err != nil {
		return ActivityReading{}, err
	}
	seen := reply.Reading
	if seen == nil {
		return ActivityReading{}, ErrActivityLost
	}
	if seen.BootID != lease.BootID || seen.Generation != lease.Generation ||
		seen.Connection != lease.Connection {
		return ActivityReading{}, ErrActivityStale
	}
	running := make([]ActivityIdentity, 0, len(seen.Running))
	for _, id := range seen.Running {
		running = append(running, id.identity())
	}
	return ActivityReading{
		BootID: seen.BootID, Generation: seen.Generation, Connection: seen.Connection,
		ObservedAt: seen.ObservedAt, ValidUntil: seen.ValidUntil, Authenticated: seen.Authenticated,
		Running: running, Complete: seen.Complete, CollectionClear: seen.CollectionClear,
	}, nil
}

// Release ends exclusion for exactly lease on the destination.
func (a SSHActivity) Release(ctx context.Context, lease ActivityLease) error {
	if !lease.Complete() {
		return ErrActivityRefused
	}
	wire := toWireLease(lease)
	_, err := a.do(ctx, activityCall{Op: activityOpRelease, Lease: &wire})
	return err
}
