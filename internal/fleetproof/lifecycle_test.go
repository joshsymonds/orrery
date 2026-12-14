package fleetproof

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	firstBill    = 5_000_000
	secondCharge = 12
	retireAt     = 31
	zeroAt       = 32
)

func (ex example) spotWork() {
	ex.profile.Disposable = proto.Bool(true)
	ex.machine = &fv.FleetMachine{MachineId: "spot", Incarnation: "first"}
	ex.instance = "one"
	ex.work(interrupted, "", "")
	ex.list("empty", holdAt, false)
	ex.launchBox()
	intervention := ex.fact("operator", reliefAt, operator, "attempt")
	intervention.ValidUntil = tick(cpuEnd)
	intervention.Fact = &v1.ProofObservation_Intervention{Intervention: &v1.ProofIntervention{
		InterventionId: "interrupt-one",
		FenceId:        "snapshot",
		Authorized:     proto.Bool(true),
		Owned:          proto.Bool(true),
		Disposable:     proto.Bool(true),
		OtherWork: proto.Bool(
			false,
		),
		CollectionPending:  proto.Bool(false),
		OccupancyUncertain: proto.Bool(false),
		Interrupted:        proto.Bool(true),
		EffectUncertain:    proto.Bool(false),
	}}
	ex.action(interruptAction, "release", cpuEnd)
	ex.list("absent", acceptedAt, false)
	bill := ex.fact("bill", releasedAt, billing, "release")
	bill.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{Receipt: reference("billing-one"), BillableUsec: proto.Int64(firstBill)},
	}
	ex.instance = "two"
	ex.label = "-new"
	ex.at = recoveryAt
	ex.machine = &fv.FleetMachine{MachineId: "spot", Incarnation: "second"}
	ex.work(success, "", "release-jade")
	ex.launchBox()
	cleanup := factByID(ex.FleetExercise, "cleanup-new").GetCleanup()
	cleanup.Idle, cleanup.Retired = proto.Bool(true), proto.Bool(true)
	ex.action(retireAction, "release", retireAt)
	ex.list("zero", zeroAt, false)
	final := ex.fact("bill", lastAt, billing, "release")
	final.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{Receipt: reference("billing-two"), ActualUsdMicros: proto.Int64(secondCharge)},
	}
}

func (ex example) launchBox() {
	budget := ex.fact("budget", ex.at-1, policy, "lease")
	budget.ValidUntil = tick(ex.at)
	budget.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{
			Receipt:                  reference("authority" + ex.label),
			BudgetAuthorized:         proto.Bool(true),
			BudgetRemainingUsdMicros: proto.Int64(100),
		},
	}
	ex.action(launchAction, "lease", ex.at-1)
	ex.list("present", ex.at, true)
}

func (ex example) list(id string, when int64, present bool) {
	list := &v1.ProofProvider{
		ClassId:       "box",
		Action:        "list",
		ListSucceeded: proto.Bool(true),
		Uncertain:     proto.Bool(false),
		Authorized:    proto.Bool(true),
	}
	if present {
		list.Instances = []*v1.ProofInstance{
			{
				InstanceId: ex.instance,
				Machine:    proto.CloneOf(ex.machine),
				Spot:       proto.Bool(true),
				Pending:    proto.Bool(false),
				Uncertain:  proto.Bool(false),
			},
		}
	}
	ex.Observations = append(
		ex.Observations,
		&observation{
			ObservationId: id + ex.label,
			Provenance:    ex.Provenance,
			Source:        provider,
			Observed:      tick(when),
			ValidUntil:    tick(lastAt),
			Fact:          &v1.ProofObservation_Provider{Provider: list},
		},
	)
}

func (ex example) action(action, kind string, when int64) {
	obs := ex.fact(action, when, provider, kind)
	ref := reference(action + ex.label)
	obs.Fact = &v1.ProofObservation_Provider{
		Provider: &v1.ProofProvider{
			ClassId: "box", Action: action, Authorized: proto.Bool(true), Uncertain: proto.Bool(false), Receipt: ref,
		},
	}
	rec := recordByID(ex.history, obs.RecordId)
	rec.Evidence = append(rec.Evidence, proto.CloneOf(ref))
}

func TestFleetR12_ProviderTrace(t *testing.T) {
	damaged(t, []damage{
		{
			"unowned work",
			"ownership",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "operator-jade").GetIntervention().Owned = proto.Bool(false) },
		},
		{"uncertain occupancy", "uncertain-occupancy", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "operator-jade").GetIntervention().OccupancyUncertain = proto.Bool(true)
		}},
		{"another worker", "shared-interruption", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "operator-jade").GetIntervention().OtherWork = proto.Bool(true)
		}},
		{
			"fence expired",
			"expired-fence",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "operator-jade").ValidUntil = tick(reliefAt) },
		},
		{
			"missing cost",
			"billable-time-or-cost",
			Incomplete,
			func(ex *v1.FleetExercise) { factByID(ex, "bill-jade").GetCost().BillableUsec = nil },
		},
		{
			"excess charge",
			"over-budget",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "bill-new").GetCost().ActualUsdMicros = proto.Int64(1000) },
		},
		{
			"budget refused",
			"budget-denied",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "budget-jade").GetCost().BudgetAuthorized = proto.Bool(false) },
		},
		{"unknown action certainty", "uncertain-action", Incomplete, func(ex *v1.FleetExercise) {
			factByID(ex, "interrupt-jade").GetProvider().Uncertain = nil
		}},
		{"launch before admission", "launch-admission", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "launch-jade").Observed = tick(holdAt)
		}},
		{"bill disagrees with rate", "billing-mismatch", Contradictory, func(ex *v1.FleetExercise) {
			bill := factByID(ex, "bill-new").GetCost()
			bill.BillableUsec, bill.HourlyUsdMicros = proto.Int64(3_600_000_000), proto.Int64(secondCharge+1)
		}},
		{"action receipt damaged", "launch-receipt", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "launch-jade").GetProvider().Receipt.Sha256 = hashFor("other")
		}},
		{
			"late effect",
			"late-acceptance",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "effect-jade").GetAcceptance().Accepted = proto.Bool(true) },
		},
		{
			"identity reused",
			"instance-reuse",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "launch-new").InstanceId = "one" },
		},
		{
			"incarnation reused",
			"incarnation-reuse",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "launch-new").Machine.Incarnation = "first" },
		},
		{"not spot", "non-spot", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "present-jade").GetProvider().Instances[0].Spot = proto.Bool(false)
		}},
		{"pending second box", "multiple-occupants", Contradictory, func(ex *v1.FleetExercise) {
			list := factByID(ex, "present-new").GetProvider()
			row := proto.CloneOf(list.Instances[0])
			row.InstanceId = "extra"
			row.Pending = proto.Bool(true)
			list.Instances = append(list.Instances, row)
		}},
		{"link loss not absence", "unconfirmed-replacement", Contradictory, func(ex *v1.FleetExercise) {
			obs := factByID(ex, "absent-jade")
			obs.ReasonCode = "link-lost"
			obs.GetProvider().ListSucceeded = proto.Bool(false)
		}},
		{
			"uncertain list not absence",
			"unconfirmed-replacement",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "absent-jade").GetProvider().Uncertain = proto.Bool(true) },
		},
		{
			"failed final list",
			"observed-zero",
			Incomplete,
			func(ex *v1.FleetExercise) { factByID(ex, "zero-new").GetProvider().ListSucceeded = proto.Bool(false) },
		},
		{"still occupied", "leaked-capacity", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "zero-new").GetProvider().Instances = factByID(ex, "present-new").GetProvider().Instances
		}},
		{"lost work not cleaned", "worktree-cleanup", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "cleanup-jade").GetCleanup().WorktreeRemoved = proto.Bool(false)
		}},
		{
			"retired busy",
			"busy-retirement",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "cleanup-new").GetCleanup().Idle = proto.Bool(false) },
		},
	})
}
