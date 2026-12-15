package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofOperatorFence is held by the authenticated installation throughout
// the synchronous callback. The operator must exclude changes to approval,
// destination execution and collection until it returns. Read both sources
// afresh under that exclusion. A snapshot-only source cannot implement it.
//
// Activity exclusion sits inside this fence, not in place of it. The
// private binding (cmd/orreryd ExercisePorts) acquires the destination's
// exclusion for ProofActivityIdentity(target) after this fence is held, reads
// the destination's state through that lease, and releases it after the
// callback returns. Order, owner and uncertainty rules are documented on
// fleettransport.ActivityExclusion. This fence's signature is unchanged.
type ProofOperatorFence func(context.Context, fleetproof.Intervention, func(ProofOperatorRead) error) error

// ProofOperatorRead refreshes both authenticated sources under exclusion.
type ProofOperatorRead func(context.Context) (ProofInterventionApproval, ProofActivity, error)

// ProofInterventionApproval is the current explicit private operator decision.
type ProofInterventionApproval struct {
	Target                 fleetproof.Intervention
	Freshness              fleet.Freshness
	OperatorID, ApprovalID string
	Approved, Disposable   bool
}

// ProofActivity inventories the destination independently of the broker.
type ProofActivity struct {
	Freshness                 fleet.Freshness
	Running                   []fleet.AttemptFence
	Complete, CollectionClear bool
}

// ProofIntervention binds a disposable operation to the controlled capacity slot.
type ProofIntervention struct {
	operator ProofOperatorFence
	launcher *CapacityLauncher
	control  *CapacityController
	sole     func(context.Context, fleet.CapacitySnapshot, fleet.AttemptFence) bool
	fence    func(context.Context, fleet.CapacitySlot, string, string, string, func() error) error
}

// NewProofIntervention receives no command or provider selector. Bind attaches
// this controller's actual broker, journal, capacity lock and private launcher.
func NewProofIntervention(operator ProofOperatorFence) *ProofIntervention {
	return &ProofIntervention{operator: operator}
}

func interventionKey(target fleetproof.Intervention) string {
	return fmt.Sprintf("proof-%x", sha256.Sum256([]byte(target.InterventionID)))
}

func interventionDigest(target fleetproof.Intervention, id fleet.CapacityIdentity) (string, error) {
	data, err := json.Marshal([]string{
		target.ExerciseID,
		target.WorkloadID,
		target.RequestID,
		target.InterventionID,
		target.FenceID,
		target.GrantID,
		target.LeaseID,
		target.HolderID,
		target.AttemptID,
		target.Machine.GetMachineId(),
		target.Machine.GetIncarnation(),
		target.InstanceID,
		id.Region,
		id.Name,
		id.ProviderID,
		id.LaunchID,
		fmt.Sprint(id.Generation),
	})
	if err != nil {
		return "", errProofSafety
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func interventionOwner(target fleetproof.Intervention) fleet.AttemptFence {
	return fleet.AttemptFence{RequestID: target.RequestID, GrantID: target.GrantID, AttemptID: target.AttemptID,
		LeaseID: target.LeaseID, HolderID: target.HolderID, Machine: proto.CloneOf(target.Machine)}
}

// ProofActivityIdentity is the exact identity carried across the activity
// exclusion boundary for one intervention target. It is closed: an incomplete
// target yields false, and the exclusion is never requested for it. The
// operation key is derived here, the same way the intervention's own key is.
func ProofActivityIdentity(target fleetproof.Intervention) (fleettransport.ActivityIdentity, bool) {
	if !completeTarget(target) || target.WorkloadID == "" || target.Machine.GetMachineId() == "" ||
		target.Machine.GetIncarnation() == "" {
		return fleettransport.ActivityIdentity{}, false
	}
	id := fleettransport.ActivityIdentity{
		ExerciseID:          target.ExerciseID,
		RequestID:           target.RequestID,
		GrantID:             target.GrantID,
		LeaseID:             target.LeaseID,
		HolderID:            target.HolderID,
		AttemptID:           target.AttemptID,
		MachineID:           target.Machine.GetMachineId(),
		ProviderIncarnation: target.Machine.GetIncarnation(),
		InstanceID:          target.InstanceID,
		OperationID:         interventionKey(target),
	}
	return id, id.Complete()
}

func (p *ProofIntervention) ready(target fleetproof.Intervention) bool {
	return p.control != nil && p.launcher != nil && p.launcher.CanBind() && OperationLauncher(p.launcher.Class) &&
		completeTarget(
			target,
		) && target.WorkloadID != "" && target.Machine.GetMachineId() != "" && target.Machine.GetIncarnation() != ""
}

// InterruptIf reserves one guarded operation for a still-owned disposable attempt.
func (p *ProofIntervention) InterruptIf(
	ctx context.Context,
	target fleetproof.Intervention,
	check func(ProofOwnership) error,
) (*v1.ProofObservation, error) {
	if !p.ready(target) || p.operator == nil || p.launcher.InterventionGuard == nil || p.sole == nil ||
		p.fence == nil ||
		check == nil {
		return nil, errProofDenied
	}
	target.Machine = proto.CloneOf(target.Machine)
	err := p.interrupt(ctx, target, check)
	if err != nil {
		return nil, fleetproof.ErrUnpublished
	}
	return p.LookupIntervention(ctx, target)
}

func (p *ProofIntervention) interrupt(
	ctx context.Context,
	target fleetproof.Intervention,
	check func(ProofOwnership) error,
) error {
	control := p.control
	control.mu.Lock()
	defer control.mu.Unlock()
	key := interventionKey(target)
	return p.fence(ctx, control.Authority.Slot, target.RequestID, target.GrantID, key, func() error {
		turn, readErr := control.read(ctx)
		if readErr != nil || !turn.canInterrupt(target, key) {
			return errProofSafety
		}
		head := turn.head
		op := fleet.CapacityOperation{Slot: head.Slot, Class: head.Class, Launcher: head.Launcher,
			Target: head.Target, Revision: turn.next.Revision, OperationID: key, Action: fleet.CapacityRetire}
		return p.launcher.InterventionGuard(ctx, op, func() error {
			requested := target
			requested.Machine = proto.CloneOf(target.Machine)
			return p.operator(ctx, requested, func(read ProofOperatorRead) error {
				return p.reserveAndIssue(ctx, target, turn, op, read, check)
			})
		})
	})
}

func (p *ProofIntervention) reserveAndIssue(
	ctx context.Context,
	target fleetproof.Intervention,
	turn *capacityTurn,
	op fleet.CapacityOperation,
	read ProofOperatorRead,
	check func(ProofOwnership) error,
) error {
	if read == nil {
		return errProofDenied
	}
	// Refuse missing authority before closing the ordinary placement latch.
	if _, ok := p.approved(ctx, target, read); !ok {
		return errProofDenied
	}
	if turn.barrier(true) != nil {
		return errProofSafety
	}
	if err := p.validate(ctx, target, turn, read, check); err != nil {
		return err
	}
	// Reject a change across the mandatory callback before reserving.
	if err := p.validate(ctx, target, turn, read, nil); err != nil {
		return err
	}
	digest, digestErr := interventionDigest(target, turn.head.Target)
	if digestErr != nil {
		return digestErr
	}
	turn.entry.EntryID, turn.entry.InterventionDigest = op.OperationID, digest
	turn.next.Intervention = op.OperationID
	turn.entry.Recorded = p.control.Signals.Now()
	if err := turn.commit(ctx); err != nil {
		return err
	}
	// Only the insert winner reaches the command. Never retry, even on
	// cancellation between this commit and the remote operation claim.
	if err := p.validate(ctx, target, turn, read, nil); err != nil {
		return err
	}
	_, err := p.launcher.issue(ctx, op)
	return err
}

func (turn *capacityTurn) canInterrupt(target fleetproof.Intervention, key string) bool {
	head := turn.head
	id := head.Target
	if !head.PlacementOpen || head.Intervention != "" || head.Pending != nil || head.EffectUncertain || head.Draining ||
		id.ProviderID != target.InstanceID || id.Region == "" || id.Machine.GetIncarnation() != id.Region+"/"+id.ProviderID ||
		!proto.Equal(
			id.Machine,
			target.Machine,
		) || slices.ContainsFunc(turn.history.Entries, func(e fleet.CapacityEntry) bool { return e.EntryID == key }) {
		return false
	}
	return turn.soleUse(target)
}

func (turn *capacityTurn) soleUse(target fleetproof.Intervention) bool {
	head := turn.head
	id := head.Target
	occ := turn.history.Occupancy
	if !occ.Complete || len(occ.Unresolved) != 0 {
		return false
	}
	found := false
	for _, use := range occ.Uses {
		if !sameCapacity(use.Target, id) || use.GrantID != target.GrantID {
			if !capacityIdle(head, fleet.CapacityOccupancy{Complete: true, Uses: []fleet.CapacityUse{use}}) {
				return false
			}
			continue
		}
		if found || !liveInterventionUse(use, target) {
			return false
		}
		found = true
	}
	return found
}

func liveInterventionUse(use fleet.CapacityUse, target fleetproof.Intervention) bool {
	return use.RequestID == target.RequestID && use.AttemptID == target.AttemptID &&
		use.LeaseID == target.LeaseID && use.HolderID == target.HolderID &&
		!use.Released && !use.HolderResolved && use.ResultID == "" && use.Collection == "" && !use.EffectUncertain
}

func (p *ProofIntervention) approved(
	ctx context.Context,
	target fleetproof.Intervention,
	read ProofOperatorRead,
) (ProofInterventionApproval, bool) {
	approval, activity, err := read(ctx)
	now := p.control.Signals.Now()
	if err != nil || ctx.Err() != nil || !approval.Approved || !approval.Disposable ||
		approval.ApprovalID == "" || approval.OperatorID == "" || !currentProofFact(approval.Freshness, now) ||
		!currentProofFact(activity.Freshness, now) || !activity.sole(target) {
		return ProofInterventionApproval{}, false
	}
	authorized := approval.Target
	if !proto.Equal(authorized.Machine, target.Machine) {
		return ProofInterventionApproval{}, false
	}
	authorized.Machine, target.Machine = nil, nil
	return approval, authorized == target
}

func (activity ProofActivity) sole(target fleetproof.Intervention) bool {
	return activity.Complete && activity.CollectionClear && len(activity.Running) == 1 &&
		store.SameAttempt(activity.Running[0], interventionOwner(target))
}

func (p *ProofIntervention) validate(
	ctx context.Context,
	target fleetproof.Intervention,
	turn *capacityTurn,
	read ProofOperatorRead,
	check func(ProofOwnership) error,
) error {
	control := p.control
	obs, fault := control.Authority.observe(ctx, p.launcher, turn.head, control.Signals.Now)
	if fault != "" || obs.Presence != fleet.CapacityPresent ||
		!permitted(control.Authority.Class, obs, fleet.CapacityRetire) ||
		!control.Authority.Class.WithinBudget(obs.Provider) ||
		!slices.Equal(obs.Occupants, []string{target.Machine.Incarnation}) {
		return errProofSafety
	}
	obs.Provider.Instances = slices.Clone(obs.Provider.Instances)
	obs.Provider.Instances[0].ID = target.InstanceID
	// Manual callers do not take the controller lock. Check the private
	// list again after the independent provider sample on the issuing pass.
	if turn.entry.InterventionDigest != "" {
		names, err := (LauncherLister{Hosts: p.launcher.Hosts}).List(ctx, p.launcher.Class)
		if err != nil || !slices.Equal(names, []string{turn.head.Target.Name}) {
			return errProofSafety
		}
	}
	if !p.sole(ctx, turn.head, interventionOwner(target)) {
		return errProofSafety
	}
	approval, ok := p.approved(ctx, target, read)
	if !ok {
		return errProofDenied
	}
	current := ProofOwnership{Owner: approval.Target, Freshness: approval.Freshness, Provider: obs.Provider,
		Authorized: true, Disposable: true, Isolated: true, CollectionClear: true}
	if !current.matches(target, control.Signals.Now()) {
		return errProofSafety
	}
	turn.next.Observation = &obs
	if check != nil {
		return check(current)
	}
	return nil
}

// LookupIntervention reconstructs the original coordinates even after release.
// Project the operation into the reader only. It checks launch provenance,
// the exact retiring/terminated pair and independent covered absence.
func (p *ProofIntervention) LookupIntervention(
	ctx context.Context,
	target fleetproof.Intervention,
) (*v1.ProofObservation, error) {
	if !p.ready(target) {
		return nil, errProofDenied
	}
	control := p.control
	history, err := control.Journal.ReadCapacity(ctx, control.Authority.Slot)
	if err != nil {
		return nil, fleetproof.ErrUnpublished
	}
	key := interventionKey(target)
	for _, entry := range history.Entries {
		if entry.EntryID != key {
			continue
		}
		head := entry.After
		digest, digestErr := interventionDigest(target, head.Target)
		if digestErr != nil || !proto.Equal(head.Target.Machine, target.Machine) ||
			entry.InterventionDigest != digest ||
			head.Intervention != key ||
			head.Pending != nil {
			return nil, errProofDenied
		}
		head.Pending = &fleet.CapacityOperation{OperationID: key, Action: fleet.CapacityRetire, Target: head.Target}
		obs, fault := control.Authority.observe(ctx, p.launcher, head, control.Signals.Now)
		if fault != "" || obs.Presence != fleet.CapacityAbsent || len(obs.Occupants) != 0 || !obs.OwnershipVerified {
			return nil, fleetproof.ErrUnpublished
		}
		return interventionFact(target, key, entry.Recorded), nil
	}
	return nil, fleetproof.ErrUnpublished
}

func interventionFact(target fleetproof.Intervention, key string, at time.Time) *v1.ProofObservation {
	return &v1.ProofObservation{
		ObservationId: key,
		Observed:      timestamppb.New(at),
		Source:        v1.ProofSource_PROOF_SOURCE_OPERATOR,
		Provenance:    v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
		RequestId:     target.RequestID,
		LeaseId:       target.LeaseID,
		GrantId:       target.GrantID,
		HolderId:      target.HolderID,
		AttemptId:     target.AttemptID,
		Machine:       proto.CloneOf(target.Machine),
		InstanceId:    target.InstanceID,
		Fact: &v1.ProofObservation_Intervention{Intervention: &v1.ProofIntervention{
			InterventionId:     target.InterventionID,
			FenceId:            target.FenceID,
			Authorized:         proto.Bool(true),
			Owned:              proto.Bool(true),
			Disposable:         proto.Bool(true),
			OtherWork:          proto.Bool(false),
			CollectionPending:  proto.Bool(false),
			OccupancyUncertain: proto.Bool(false),
			Interrupted:        proto.Bool(true),
			EffectUncertain:    proto.Bool(false),
		}},
	}
}
