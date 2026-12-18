package enginehost

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// observeCost runs one selected check through the real gate, capture and observation, and returns what it recorded.
func (f *physicalFixture) observeCost(t *testing.T) (physicalResult, proof.RunWork) {
	t.Helper()
	w := f.work("selected")
	var r physicalResult
	f.port.judge(t, func() error { r = f.execute(t.Context(), w); return r.err }, 0)
	if r.record.GetObservation() == nil {
		t.Fatalf("no observation recorded: %+v", r.record)
	}
	return r, w
}

// costLeavesCorrectness checks that what the run measured, or failed to measure, of its cost decides nothing about the
// proof: the passing check succeeds intact, and its only uncertainties are the inputs' own.
func costLeavesCorrectness(t *testing.T, r physicalResult, w proof.RunWork) {
	t.Helper()
	obs := r.record.GetObservation()
	if r.record.State != proofIntact || obs.Integrity != proofIntact {
		t.Errorf(
			"passing check recorded state %v integrity %v; want %v for both",
			r.record.State,
			obs.Integrity,
			proofIntact,
		)
	}
	if !slices.Equal(r.record.Uncertainties, w.Source.Inputs.Unknowns) {
		t.Errorf("uncertainties = %q; want only the inputs' %q", r.record.Uncertainties, w.Source.Inputs.Unknowns)
	}
	if len(obs.Coverage.Gaps) != 0 {
		t.Errorf("coverage gaps = %q; want none", obs.Coverage.Gaps)
	}
}

// keptMatchesClaim checks the store's own rule for an observation's cost (physicalProof.measurement): the CPU time an
// observation claims is the CPU time its capture kept, and an observation claims none when the capture kept none.
func keptMatchesClaim(t *testing.T, f *physicalFixture, r physicalResult) {
	t.Helper()
	claimed := r.record.GetObservation().GetCost().CpuMicros
	kept := f.kept[r.end.GetAttempt().GetRun()].Cost
	switch {
	case claimed == nil && kept == nil:
	case claimed != nil && kept != nil && *claimed == kept.CPUUsec:
	default:
		keptCPU, claimedCPU := "none", "none"
		if kept != nil {
			keptCPU = strconv.FormatInt(kept.CPUUsec, 10)
		}
		if claimed != nil {
			claimedCPU = strconv.FormatInt(*claimed, 10)
		}
		t.Errorf("observation claims CPU %s but its capture kept %s", claimedCPU, keptCPU)
	}
}

// The holder says why it could not read a gate's cost. That reason belongs in the observation's diagnostic, and
// never in its correctness: an unread cost leaves the proof as certain as its inputs.
func TestProofCostUnreadReasonReachesDiagnostic(t *testing.T) {
	for _, unread := range []string{
		"no holder scope",
		"cpu.stat missing or malformed",
		"memory.peak missing or malformed",
		"no destination execution report",
	} {
		t.Run(strings.ReplaceAll(unread, " ", "_"), func(t *testing.T) {
			f := newPhysicalFixture(t)
			f.unmetered, f.unread = true, unread
			r, w := f.observeCost(t)
			if !strings.Contains(r.record.Reason, unread) {
				t.Errorf("reason %q does not say why cost was unread (%q)", r.record.Reason, unread)
			}
			if cost := r.record.GetObservation().GetCost(); cost != nil {
				t.Errorf("unread cost became a measurement: %v", cost)
			}
			if kept := f.kept[r.end.GetAttempt().GetRun()].Cost; kept != nil {
				t.Errorf("capture kept cost %+v for an unread holder", kept)
			}
			for _, u := range r.record.Uncertainties {
				if strings.Contains(u, unread) {
					t.Errorf("unread reason became an uncertainty: %q", u)
				}
			}
			costLeavesCorrectness(t, r, w)
		})
	}
}

// A fleet execution can end with its wall time measured and no CPU reading, as when its cpu.stat or process tree
// could not be read. The elapsed time is kept, no CPU is claimed, and the proof is unaffected.
func TestProofCostElapsedWithoutCPU(t *testing.T) {
	f := newPhysicalFixture(t)
	f.execution = &fleetv1.FleetReadings{
		WallUsec: proto.Int64(5000),
		Actual:   &fleetv1.FleetDimensions{RamBytes: proto.Int64(4096)},
		Progress: &fleetv1.FleetProgress{},
		Scope:    &fleetv1.FleetSample{Source: runinfo.Direct},
	}
	r, w := f.observeCost(t)
	cost := r.record.GetObservation().GetCost()
	if cost.GetElapsedMicros() != 5000 || cost.CpuMicros != nil || cost.GetMeasuredBy() != "fleet" {
		t.Errorf("cost = %v; want elapsed 5000 µs, no CPU, measured by fleet", cost)
	}
	keptMatchesClaim(t, f, r)
	costLeavesCorrectness(t, r, w)
}

// A fleet execution can read CPU time and no memory peak (fleettransport leaves RamBytes nil when memory.peak is
// unreadable). The capture keeps a cost only with both, so the observation must not claim a CPU time its capture lacks:
// the store refuses that observation as an integrity failure.
func TestProofCostCPUWithoutRAM(t *testing.T) {
	f := newPhysicalFixture(t)
	f.execution = &fleetv1.FleetReadings{
		CpuUsec:  proto.Int64(213),
		WallUsec: proto.Int64(5000),
		Actual:   &fleetv1.FleetDimensions{},
		Progress: &fleetv1.FleetProgress{},
		Scope:    &fleetv1.FleetSample{Source: runinfo.Direct},
	}
	r, w := f.observeCost(t)
	if got := r.record.GetObservation().GetCost().GetElapsedMicros(); got != 5000 {
		t.Errorf("elapsed = %d µs; want 5000", got)
	}
	keptMatchesClaim(t, f, r)
	costLeavesCorrectness(t, r, w)
}
