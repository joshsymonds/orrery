package enginehost

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// gateCostKeptHolderCost returns the cost a holder's exit record measures in the GateCostKept tests: 4.2 ms of CPU time
// and 8 MiB of peak memory.
func gateCostKeptHolderCost() *holder.GateCost {
	return &holder.GateCost{CPUUsec: 4200, PeakBytes: 8 << 20}
}

// gateCostKeptWant returns the cost gateCostKeptHolderCost measures as the store keeps it.
func gateCostKeptWant() *store.GateCost {
	return &store.GateCost{CPUUsec: 4200, PeakBytes: 8 << 20}
}

// gateCostKeptExit returns the exit record of a gate that ended on its own with code 0 and cost.
func gateCostKeptExit(cost *holder.GateCost) hostexec.Exit {
	return hostexec.Exit{Reason: hostexec.ReasonExited, Code: 0, Cost: cost}
}

// gateCostKeptResult returns how a gate ended with exit, as gateExitResult reads the record.
func gateCostKeptResult(exit hostexec.Exit) gateResult {
	return gateExitResult(grants.Grant{}, gatePlan{tail: gateTailDefault}, exit)
}

// requireGateCostKept fails unless got is want: the same cost, or both nil for a cost that was not kept.
func requireGateCostKept(t *testing.T, what string, got, want *store.GateCost) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s cost = %+v, want %+v", what, got, want)
	}
}

// TestGateCostKeptTakenFromTheExitRecord checks which exit records give their gate a cost: one that ended on its own
// keeps the cost its record measured, even when the gate was killed at its limit, and one that did not end on its own,
// or whose record measured nothing, keeps none.
func TestGateCostKeptTakenFromTheExitRecord(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		exit hostexec.Exit
		want *store.GateCost
	}{
		{
			name: "gate ended with its cost",
			exit: gateCostKeptExit(gateCostKeptHolderCost()),
			want: gateCostKeptWant(),
		},
		{
			name: "gate killed at its limit keeps its cost",
			exit: hostexec.Exit{
				Reason: hostexec.ReasonLimit, Code: -1, Signal: "killed", Cost: gateCostKeptHolderCost(),
			},
			want: gateCostKeptWant(),
		},
		{
			name: "record without a cost",
			exit: gateCostKeptExit(nil),
		},
		{
			name: "holder stopped by a controller keeps none",
			exit: hostexec.Exit{
				Reason: hostexec.ReasonStopped, Code: -1, Signal: "terminated", Cost: gateCostKeptHolderCost(),
			},
		},
		{
			name: "child that never started keeps none",
			exit: hostexec.Exit{Reason: hostexec.ReasonExited, Code: -1, Cost: gateCostKeptHolderCost()},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireGateCostKept(t, tc.name, gateCostKeptResult(tc.exit).Cost, tc.want)
		})
	}
}

// TestGateCostKeptOnCapture ends captures from a gate whose record measured a cost, from one whose record measured
// nothing, and from no gate that ran to an end: the end record of the first keeps the cost, and the others keep none.
func TestGateCostKeptOnCapture(t *testing.T) {
	t.Parallel()
	c := evidenceCaptureFor(t, &fakeGatePools{})
	item := evidenceCaptureItem()
	worktree := t.TempDir()
	measured := gateCostKeptResult(gateCostKeptExit(gateCostKeptHolderCost()))
	unmeasured := gateCostKeptResult(gateCostKeptExit(nil))
	cases := []struct {
		name   string
		result *gateResult
		want   *store.GateCost
	}{
		{name: "gate measured its cost", result: &measured, want: gateCostKeptWant()},
		{name: "gate whose record measured nothing", result: &unmeasured},
		{name: "no gate ran to an end"},
	}
	for _, tc := range cases {
		capture := c.end(t.Context(), worktree, item, tc.result, "")
		requireGateCostKept(t, "capture "+tc.name, capture.Cost, tc.want)
	}
}

// TestGateCostKeptOnNodeCheck ends node checks from a gate whose record measured a cost, from one whose record measured
// nothing, and from no gate that ran to an end: the end of the first keeps the cost, and the others keep none.
func TestGateCostKeptOnNodeCheck(t *testing.T) {
	t.Parallel()
	repo, _ := evidenceCaptureRepo(t)
	n := NewNodeChecks(NodeChecksConfig{StateDir: t.TempDir()})
	host := hostexec.NewLocal()
	worktree := filepath.Join(t.TempDir(), "absent")
	measured := gateCostKeptResult(gateCostKeptExit(gateCostKeptHolderCost()))
	unmeasured := gateCostKeptResult(gateCostKeptExit(nil))
	cases := []struct {
		name   string
		result *gateResult
		reason string
		want   *store.GateCost
	}{
		{name: "gate measured its cost", result: &measured, want: gateCostKeptWant()},
		{name: "gate whose record measured nothing", result: &unmeasured},
		{name: "no gate ran to an end", reason: "could not start"},
	}
	for _, tc := range cases {
		end := n.end(t.Context(), host, repo, worktree, tc.result, tc.reason)
		requireGateCostKept(t, "node check "+tc.name, end.Cost, tc.want)
	}
}

// TestGateCostKeptOnStepCheck reads step gate checks from a gate whose record measured a cost, from one whose record
// measured nothing, and from no gate that ran to an end: the check of the first keeps the cost, and the others keep none.
func TestGateCostKeptOnStepCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		result gateResult
		want   *store.GateCost
	}{
		{
			name:   "gate measured its cost",
			result: gateCostKeptResult(gateCostKeptExit(gateCostKeptHolderCost())),
			want:   gateCostKeptWant(),
		},
		{name: "gate whose record measured nothing", result: gateCostKeptResult(gateCostKeptExit(nil))},
		{name: "no gate ran to an end"},
	}
	for _, tc := range cases {
		check := stepLoopGateCheck(1, tc.result, time.Minute)
		requireGateCostKept(t, "step check "+tc.name, check.Cost, tc.want)
	}
}
