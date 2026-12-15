package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	providerSource = v1.ProofSource_PROOF_SOURCE_PROVIDER
	billingSource  = v1.ProofSource_PROOF_SOURCE_BILLING
	policySource   = v1.ProofSource_PROOF_SOURCE_POLICY
)

// ProofProviderSources reads the immutable private prefix through Cut. The
// collection stores raw replies in acquisition order, including failed reads.
// Bindings indexed by launch operation may become known after the budget read.
type ProofProviderSources struct {
	installed  bool
	Class      string
	Provenance v1.ProofProvenance
	Read       func(context.Context, fleetproof.CollectionCut) (ProviderPrefix, error)
}

type ProviderPrefix struct {
	Cut      fleetproof.CollectionCut
	Bindings map[string]ProviderBinding
	Reads    []ProviderRead
}

type ProviderBinding struct {
	Target    fleet.CapacityIdentity
	Owner     fleetproof.Intervention
	ReleaseID string
	StopID    string
}

// ProviderRead carries exactly one independent read. Guard is the serialized
// decision at issue, never inferred from the balance. Loss is the operator's
// independently committed intervention for a controlled stop.
type ProviderRead struct {
	At        time.Time
	Class     string
	LaunchID  string
	Sample    *spotSample
	Fresh     fleet.Freshness
	Guard     *fleet.CapacityObservation
	Operation *spotRecord
	Loss      *fleetproof.Intervention
	Bill      *InstanceBill
}

// InstanceBill comes from a restricted per-resource billing export. Nil
// quantities remain unknown. A delayed export need not emit a row until final.
type InstanceBill struct {
	Region, Instance, ReceiptID                    string
	BillableUsec, HourlyUSDMicros, ActualUSDMicros *int64
}

// ReadProofList and ReadProofOperation run only during acquisition. Reopening
// a cut must never re-sample the live launcher for a historical fact.
func (a spotAuthority) ReadProofList(ctx context.Context) (ProviderRead, error) {
	sample, fresh, err := a.sample(ctx)
	return ProviderRead{At: a.Now(), Class: a.Class.Name, Sample: &sample, Fresh: fresh}, err
}

func (a spotAuthority) ReadProofOperation(ctx context.Context, id, action string) (ProviderRead, error) {
	events, err := a.operation(ctx, id, action)
	return ProviderRead{At: a.Now(), Class: a.Class.Name, Operation: &spotRecord{id, action, events}}, err
}

func (p ProofProviderSources) producer(sources ...v1.ProofSource) fleetproof.ObservationProducer {
	return func(ctx context.Context, cut fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
		batch := fleetproof.ObservationBatch{Cut: cut}
		prefix, err := p.Read(ctx, cut)
		if err != nil || prefix.Cut != cut || p.Class == "" {
			return batch, fleetproof.ErrUnavailable
		}
		trace := providerTrace{
			installed: p.installed,
			class:     p.Class,
			occupied:  map[string]bool{},
			absent:    map[string]bool{},
		}
		for i, read := range prefix.Reads {
			if read.At.IsZero() || i > 0 && !prefix.Reads[i-1].At.Before(read.At) {
				return batch, fleetproof.ErrUnavailable
			}
			binding := prefix.Bindings[read.LaunchID]
			for _, obs := range trace.project(read, binding, cut.ExerciseID) {
				if !slices.Contains(sources, obs.Source) {
					continue
				}
				obs.ObservationId = fmt.Sprintf("spot-%d-%d", i, obs.Source)
				obs.Provenance = p.Provenance
				obs.Observed = timestamppb.New(read.At)
				batch.Facts = append(batch.Facts, obs)
			}
		}
		return batch, nil
	}
}

type providerTrace struct {
	installed        bool
	class            string
	occupied, absent map[string]bool
	active           string
	attempt          spotEvent
	present, stopped bool
	freshUntil       time.Time
	approved         string
	budgetUntil      time.Time
}

func (binding ProviderBinding) valid(id, exercise string, installed bool) bool {
	target, obs := binding.Target, binding.Owner
	instance := target.Name
	if installed {
		instance = target.ProviderID
	}
	return id != "" && id == target.LaunchID && obs.ExerciseID == exercise &&
		obs.RequestID != "" && obs.AttemptID != "" &&
		obs.GrantID != "" && obs.HolderID != "" && obs.LeaseID != "" && obs.InstanceID == instance && instance != "" && target.Name != "" &&
		target.Machine.GetMachineId() != "" &&
		target.Machine.GetIncarnation() == target.Region+"/"+target.ProviderID &&
		proto.Equal(target.Machine, obs.Machine)
}

func (binding ProviderBinding) fact(source v1.ProofSource, record string) *v1.ProofObservation {
	obs := binding.Owner
	return &v1.ProofObservation{
		Source:     source,
		RequestId:  obs.RequestID,
		AttemptId:  obs.AttemptID,
		Machine:    proto.CloneOf(obs.Machine),
		InstanceId: obs.InstanceID,
		LeaseId:    obs.LeaseID,
		HolderId:   obs.HolderID,
		GrantId:    obs.GrantID,
		RecordId:   record,
	}
}

func providerEvidence(id string, value any) *fv.FleetEvidence {
	data, err := json.Marshal(value)
	if err != nil || id == "" {
		return nil
	}
	return &fv.FleetEvidence{
		ArtifactId: id,
		Sha256:     fmt.Sprintf("%x", sha256.Sum256(data)),
		SizeBytes:  int64(len(data)),
	}
}

func (s *providerTrace) project(read ProviderRead, binding ProviderBinding, exercise string) []*v1.ProofObservation {
	valid := binding.valid(read.LaunchID, exercise, s.installed)
	switch {
	case read.Sample != nil:
		facts := []*v1.ProofObservation{s.list(read, binding, valid)}
		if read.Guard != nil {
			facts = append(facts, s.budget(read, binding, valid))
		}
		return facts
	case read.Operation != nil:
		return []*v1.ProofObservation{s.action(read, binding, valid)}
	case read.Bill != nil:
		return []*v1.ProofObservation{s.bill(read, binding, valid)}
	default:
		return []*v1.ProofObservation{{Source: providerSource, ReasonCode: "provider-unavailable"}}
	}
}

func (s *providerTrace) addBox(
	fact *v1.ProofProvider,
	box spotBox,
	seen map[string]bool,
	owned bool,
	machine *fv.FleetMachine,
	instanceID string,
) bool {
	key := box.Region + "/" + box.Instance
	known := !seen[key] && spotID.MatchString(box.Instance) && spotID.MatchString(box.Name)
	seen[key] = true
	if box.State == phaseTerminated {
		if fact.GetListSucceeded() && known && owned && s.stopped {
			delete(s.occupied, key)
		}
		return known
	}
	s.occupied[key] = true
	row := box.instance()
	if !owned {
		instanceID = box.Name
		machine = &fv.FleetMachine{MachineId: box.Name, Incarnation: key}
	}
	fact.Instances = append(fact.Instances, &v1.ProofInstance{
		InstanceId: instanceID, Machine: proto.CloneOf(machine), Spot: proto.Bool(row.Spot),
		Pending: proto.Bool(row.Pending), Uncertain: proto.Bool(!owned || row.Uncertain),
	})
	return known && owned && !row.Uncertain
}

func (s *providerTrace) list(read ProviderRead, binding ProviderBinding, valid bool) *v1.ProofObservation {
	ok := read.Class == s.class && read.Fresh.Authenticated && !read.Fresh.ObservedAt.IsZero() &&
		!read.At.Before(read.Fresh.ObservedAt) &&
		read.At.Before(read.Fresh.ValidUntil) &&
		read.Sample.Boxes != nil
	fact := &v1.ProofProvider{
		ClassId:       s.class,
		Action:        "list",
		Authorized:    proto.Bool(read.Fresh.Authenticated),
		ListSucceeded: proto.Bool(ok),
	}
	obs := &v1.ProofObservation{Source: providerSource, Fact: &v1.ProofObservation_Provider{Provider: fact}}
	if ok {
		obs.ValidUntil = timestamppb.New(read.Fresh.ValidUntil)
	}
	uncertain := s.occupancyUncertain(fact, read, binding, valid)
	s.freshUntil = time.Time{}
	if !uncertain {
		s.freshUntil = read.Fresh.ValidUntil
		if len(fact.Instances) == 1 {
			s.present = true
		}
		if len(fact.Instances) == 0 && s.stopped {
			s.absent[s.active] = true
			s.active = ""
			s.stopped = false
			s.present = false
		}
	} else {
		obs.ReasonCode = "provider-list-uncertain"
	}
	fact.Uncertain = proto.Bool(uncertain)
	return obs
}

func (s *providerTrace) occupancyUncertain(
	fact *v1.ProofProvider,
	read ProviderRead,
	binding ProviderBinding,
	valid bool,
) bool {
	seen := map[string]bool{}
	uncertain := !fact.GetListSucceeded()
	for _, box := range read.Sample.Boxes {
		owned := valid && read.LaunchID == s.active && box.matches(s.attempt) && box.owns(binding.Target)
		if !s.addBox(fact, box, seen, owned, binding.Target.Machine, binding.Owner.InstanceID) {
			uncertain = true
		}
	}
	return uncertain || len(s.occupied) != len(fact.Instances) || len(fact.Instances) > 1
}

func remainingMicros(sample *spotSample) *int64 {
	const microsPerUSD = 1000000
	limit, lok := new(big.Rat).SetString(sample.Limit)
	spent, sok := new(big.Rat).SetString(sample.Spent)
	if lok && sok && spent.Sign() >= 0 {
		remaining := new(big.Rat).Sub(limit, spent)
		remaining.Mul(remaining, big.NewRat(microsPerUSD, 1))
		if remaining.IsInt() && remaining.Num().IsInt64() {
			return proto.Int64(remaining.Num().Int64())
		}
	}
	return nil
}

func permitsLaunch(guard *fleet.CapacityObservation) bool {
	return guard.Permission == fleet.CapacityAuthorized && !guard.SafetyShutdown &&
		!guard.Provider.ListFailed && !guard.Provider.Uncertain && len(guard.Provider.Instances) == 0 &&
		len(guard.Occupants) == 0 && guard.Presence == fleet.CapacityAbsent &&
		slices.Contains(guard.AuthorizedActions, fleet.CapacityLaunch)
}

func (s *providerTrace) budget(read ProviderRead, binding ProviderBinding, valid bool) *v1.ProofObservation {
	guard := read.Guard
	obs := binding.fact(policySource, binding.Owner.LeaseID)
	cost := &v1.ProofCost{Receipt: providerEvidence("budget/"+read.LaunchID, read)}
	obs.Fact = &v1.ProofObservation_Cost{Cost: cost}
	cost.BudgetRemainingUsdMicros = remainingMicros(read.Sample)
	fresh := guard.Provider.Freshness
	until := s.freshUntil
	if fresh.ValidUntil.Before(until) {
		until = fresh.ValidUntil
	}
	if valid && guard.Provider.Class == s.class && guard.SerializedGuard && fresh.Authenticated &&
		!fresh.ObservedAt.IsZero() && !read.At.Before(fresh.ObservedAt) && read.At.Before(until) && cost.BudgetRemainingUsdMicros != nil {
		obs.ValidUntil = timestamppb.New(until)
		cost.BudgetAuthorized = proto.Bool(permitsLaunch(guard))
	} else {
		obs.ReasonCode = "budget-unavailable"
	}
	s.approved = ""
	if cost.GetBudgetAuthorized() && cost.GetBudgetRemainingUsdMicros() > 0 {
		s.approved, s.budgetUntil = read.LaunchID, until
	}
	return obs
}

func (s *providerTrace) action(read ProviderRead, binding ProviderBinding, valid bool) *v1.ProofObservation {
	op := read.Operation
	fact := &v1.ProofProvider{ClassId: s.class, Action: op.Action, Receipt: providerEvidence(op.Operation, op)}
	obs := binding.fact(providerSource, binding.ReleaseID)
	obs.Fact = &v1.ProofObservation_Provider{Provider: fact}
	ok := valid && read.Class == s.class && read.At.Before(s.freshUntil) && spotID.MatchString(op.Operation)
	switch op.Action {
	case "launch":
		obs.RecordId = binding.Owner.LeaseID
		fact.Authorized = proto.Bool(s.approved == read.LaunchID && read.At.Before(s.budgetUntil))
		s.approved = ""
		ok = ok && s.launch(op, binding.Target)
	case "retire":
		ok = ok && s.stop(read, binding, fact)
		fact.Authorized = proto.Bool(ok)
		if ok {
			s.stopped = true
		}
	default:
		ok = false
	}
	s.freshUntil = time.Time{}
	fact.Uncertain = proto.Bool(!ok)
	if !ok {
		obs.ReasonCode = "provider-operation-unverified"
	}
	return obs
}

func (s *providerTrace) launch(op *spotRecord, target fleet.CapacityIdentity) bool {
	attempts, complete := launchAttempts(op.Events)
	if !complete || s.active != "" || op.Operation != target.LaunchID || len(s.occupied) != 0 {
		return false
	}
	last := attempts[len(attempts)-1]
	if last.Phase != phaseReady || last.Instance != target.ProviderID || last.Region != target.Region ||
		last.Name != target.Name {
		return false
	}
	s.active, s.attempt = target.LaunchID, last
	s.occupied[target.Machine.Incarnation] = true
	return true
}

func (s *providerTrace) stop(read ProviderRead, binding ProviderBinding, fact *v1.ProofProvider) bool {
	target := binding.Target
	start := spotEvent{phaseRetiring, target.Region, target.Name, target.ProviderID, ""}
	end := start
	end.Phase = phaseTerminated
	if read.Loss != nil || binding.Owner.InterventionID != "" {
		fact.Action = "interrupt"
		// The installed transaction reserves a digest of the exercise intent.
		operation := binding.Owner.InterventionID
		if s.installed {
			operation = "proof-" + proofHash([]byte(operation))
		}
		if read.Loss == nil || binding.Owner.InterventionID == "" || operation != read.Operation.Operation ||
			binding.Owner.FenceID == "" ||
			!sameOwner(binding.Owner, *read.Loss) {
			return false
		}
	}
	return read.Operation.Operation == binding.StopID && s.active == read.LaunchID && s.present && !s.stopped &&
		binding.ReleaseID != "" &&
		slices.Equal(read.Operation.Events, []spotEvent{start, end})
}

func sameOwner(owner, binding fleetproof.Intervention) bool {
	return owner.Occurrence == binding.Occurrence && owner.InterventionID == binding.InterventionID &&
		owner.FenceID == binding.FenceID &&
		owner.LeaseID == binding.LeaseID && owner.GrantID == binding.GrantID &&
		owner.HolderID == binding.HolderID &&
		owner.AttemptID == binding.AttemptID &&
		owner.InstanceID == binding.InstanceID &&
		proto.Equal(owner.Machine, binding.Machine)
}

func (s *providerTrace) bill(read ProviderRead, binding ProviderBinding, valid bool) *v1.ProofObservation {
	obs := binding.fact(billingSource, binding.ReleaseID)
	cost := &v1.ProofCost{}
	obs.Fact = &v1.ProofObservation_Cost{Cost: cost}
	bill := read.Bill
	if valid && s.absent[read.LaunchID] && bill.Region == binding.Target.Region &&
		bill.Instance == binding.Target.ProviderID &&
		bill.ReceiptID != "" {
		cost.Receipt = providerEvidence(bill.ReceiptID, bill)
		cost.ActualUsdMicros = bill.ActualUSDMicros
		cost.BillableUsec = bill.BillableUsec
		cost.HourlyUsdMicros = bill.HourlyUSDMicros
	}
	if cost.ActualUsdMicros == nil && cost.GetBillableUsec() <= 0 {
		obs.ReasonCode = "instance-billing-unavailable"
	}
	return obs
}
