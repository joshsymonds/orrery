package kinds

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// verifyGates are the Done gates of integrateEpic as the floors read them: just check is declared always, just lint is
// not.
func verifyGates() []DoneGate {
	return []DoneGate{{Name: "just check", Always: true}, {Name: "just lint"}}
}

// verifiedOne returns unverifiedOne with batch recorded as its verification.
func verifiedOne(batch Verification) string {
	return withRecorded(unverifiedOne, &batch, nil)
}

// TestSettleGatesFloors: a gate declared always runs whatever the step chose, a gate that does not resolve runs, a gate
// the step does not name runs, and a gate the step chose to skip that no floor holds is skipped. A name that is no Done
// gate is ignored and noted, and a gate named twice runs when either entry runs.
func TestSettleGatesFloors(t *testing.T) {
	t.Parallel()
	gates := []DoneGate{
		{Name: "check", Always: true}, {Name: "android"}, {Name: "web"}, {Name: "gone", Unresolved: "no gate gone"},
		{Name: "docs"},
	}
	chosen := []GateChoice{
		{Gate: "check", Run: false, Reason: "only docs changed"},
		{Gate: "android", Run: false, Reason: "nothing under android/ or proto/ changed"},
		{Gate: "gone", Run: false, Reason: "not needed"},
		{Gate: "lint", Run: false, Reason: "no such gate"},
		{Gate: "docs", Run: false, Reason: "first entry"},
		{Gate: "docs", Run: true, Reason: "docs changed"},
	}
	got, ignored := SettleGates(gates, chosen)
	want := []GateChoice{
		{Gate: "check", Run: true, Reason: "only docs changed", Floor: FloorAlways},
		{Gate: "android", Run: false, Reason: "nothing under android/ or proto/ changed"},
		{Gate: "web", Run: true, Floor: FloorUnmentioned},
		{Gate: "gone", Run: true, Reason: "not needed", Floor: FloorUnresolved},
		{Gate: "docs", Run: true, Reason: "docs changed"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SettleGates = %+v, want %+v", got, want)
	}
	wantIgnored := []string{"gate lint, which is not a Done gate of the epic", "a second entry for gate docs"}
	if !reflect.DeepEqual(ignored, wantIgnored) {
		t.Errorf("ignored = %q, want %q", ignored, wantIgnored)
	}
}

// TestGateChoiceFailuresRefuseWhatCodeCannotRun: a step that runs the gates it chooses must name every Done gate once,
// each with a reason, run a gate declared always and name no other gate, and no choice holds while a Done gate does not
// resolve. A complete choice that runs the always gate and skips another with a reason holds.
func TestGateChoiceFailuresRefuseWhatCodeCannotRun(t *testing.T) {
	t.Parallel()
	gates := []DoneGate{{Name: "check", Always: true}, {Name: "android"}}
	complete := []GateChoice{
		{Gate: "check", Run: true, Reason: "it is declared always"},
		{Gate: "android", Run: false, Reason: "neither side changed android/ or proto/"},
	}
	if got := GateChoiceFailures(gates, complete); len(got) != 0 {
		t.Errorf("GateChoiceFailures(complete) = %q, want none", got)
	}
	cases := []struct {
		name   string
		gates  []DoneGate
		chosen []GateChoice
		want   string
	}{
		{
			name: "a gate left out", gates: gates, chosen: complete[:1],
			want: "gates: Done gate android is not named; name every Done gate once",
		},
		{
			name: "a gate named twice", gates: gates, chosen: append(slices.Clone(complete), complete[1]),
			want: "gates: Done gate android is named 2 times; name it once",
		},
		{
			name: "a reasonless entry", gates: gates,
			chosen: []GateChoice{complete[0], {Gate: "android", Run: true, Reason: "  "}},
			want:   "gates: Done gate android gives no reason",
		},
		{
			name: "an always gate skipped", gates: gates,
			chosen: []GateChoice{{Gate: "check", Run: false, Reason: "only docs changed"}, complete[1]},
			want:   "gates: Done gate check is declared always, so it is never skipped",
		},
		{
			name: "an unknown gate", gates: gates,
			chosen: append(slices.Clone(complete), GateChoice{Gate: "lint", Run: true, Reason: "ran it"}),
			want:   "gates: lint is not a Done gate of the epic",
		},
		{
			name:  "a gate that does not resolve",
			gates: []DoneGate{gates[0], {Name: "android", Unresolved: "no gate android"}},
			chosen: []GateChoice{
				complete[0], {Gate: "android", Run: true, Reason: "it runs whatever the choice says"},
			},
			want: "gates: Done gate android does not resolve (no gate android), so it cannot run",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := GateChoiceFailures(tc.gates, tc.chosen)
			if len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
				t.Errorf("GateChoiceFailures = %q, want the one line %q", got, tc.want)
			}
		})
	}
}

// TestIntegrateSkippedGates: a gate the choice skips starts no check and is passed over, the gate after it keeps its
// own check id, a failed gate that ran still fails the batch, and a batch whose only gates ran green advances with the
// choice's lines in its output. A skipped gate has no check, and its line says it was skipped, never that it passed.
func TestIntegrateSkippedGates(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	skipFirst := verifiedOne(
		Verification{Step: PlannedSource(plannedTurn()), Turn: 1, Deferred: DeferredToRelease, Gates: []GateChoice{
			{Gate: "just check", Run: false, Reason: "docs only"},
			{Gate: "just lint", Run: true, Reason: "lint reads docs"},
		}},
	)
	skipBoth := verifiedOne(
		Verification{Step: PlannedSource(plannedTurn()), Turn: 1, Deferred: DeferredToRelease, Gates: []GateChoice{
			{Gate: "just check", Run: false, Reason: "docs only"}, {Gate: "just lint", Run: false, Reason: "docs only"},
		}},
	)
	lines := "verification skipped Done gate just check: docs only\nverification ran Done gate just lint: lint reads docs"
	cases := []decideCase{
		{"the gate after a skipped one starts under its own id", batchNode(testRev, skipFirst, false),
			Rows{Epic: epic}, Action{Kind: ActStart, IDs: []string{workID("done 2")}, Items: []string{"just lint"}}},
		{
			"a skipped gate's check is never started, so refs follow the gate that ran",
			batchNode(testRev, skipFirst, false),
			Rows{Epic: epic, Checks: []store.NodeCheck{passedCheck("done 2")}},
			Action{Kind: ActRefs},
		},
		{"a gate that ran and failed starts its triage under its own id", batchNode(testRev, skipFirst, true),
			Rows{Epic: epic, Checks: []store.NodeCheck{failedCheck("done 2")}},
			Action{
				Kind: ActTriage, IDs: []string{workID("triage done 2"), workID("done 2")},
				Items: []string{TriageStart, "just lint"},
			}},
		{
			"a gate that ran and failed fails the batch with the choice",
			batchNode(testRev, skipFirst, true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{failedCheck("done 2")},
				Triages: []store.GateTriage{changeTriaged(workID("done 2"))},
			},
			Action{
				Kind:    ActEnd,
				Outcome: outcomeFailed,
				Output:  "Done gate just lint failed; " + changeNote + "\n" + lines,
			},
		},
		{
			"a batch with every gate skipped checks refs",
			batchNode(testRev, skipBoth, false),
			Rows{Epic: epic},
			Action{Kind: ActRefs},
		},
		{
			"a green batch advances with the choice's lines",
			batchNode(testRev, skipFirst, true),
			Rows{Epic: epic, Checks: []store.NodeCheck{passedCheck("done 2")}, Evidence: []store.EvidenceRun{
				greenCapture("capture R1", true), greenCapture("capture R2", true),
			}},
			Action{
				Kind:   ActAdvance,
				Output: "no Requirement is proven at integration; the release proves R1, R2 on the integrated candidate\n" + lines,
			},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

func TestVerificationLines(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 300)
	got := VerificationLines(Verification{
		Step: "v",
		Gates: []GateChoice{
			{Gate: "check", Run: true, Reason: "docs only", Floor: FloorAlways},
			{Gate: "web", Run: true, Floor: FloorUnmentioned},
			{Gate: "gone", Run: true, Floor: FloorUnresolved},
			{Gate: "android", Run: false, Reason: long},
		},
		Ignored: []string{"gate lint, which is not a Done gate of the epic"},
	})
	want := []string{
		"verification ran Done gate check: it is declared always; the step said: docs only",
		"verification ran Done gate web: the selection did not name it",
		"verification ran Done gate gone: it does not resolve, so it runs and fails as an unresolved gate does",
		"verification skipped Done gate android: " + strings.Repeat("x", verifyReasonMax-3) + "...",
		"verification ignored gate lint, which is not a Done gate of the epic",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if slices.ContainsFunc(got, func(line string) bool { return strings.Contains(line, "passed") }) {
		t.Errorf("lines %q say a gate passed", got)
	}
}

func TestBatchReproductionSelection(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	epic.Tasks[0].Requirements = []string{"R1"}
	rows := Rows{Epic: epic, Checks: gatesPassed()}
	node := batchNode(testRev, unverifiedOne, true)
	const reply = `{"status":"done","gates":[],"requirements":[],
	"reproductions":[{"requirement":"R1","run":true,"reason":"new assertions"},
	{"requirement":"R3","run":false,"reason":"unrelated fixture"}]}`
	choice := SettlePlannedVerification(plannedTurn(), reply, verifyGates(), VerifyScopeOf(node.Run, rows, 0))
	node.Run.Result = verifiedOne(choice)
	decide := func() Action { return (Integrate{}).Decide(node, rows) }
	if act := decide(); act.Kind != ActRepro || !slices.Equal(act.Items, []string{"R1"}) {
		t.Fatalf("want only the relevant reproduction, got %+v", act)
	}
	rows.Checks = append(rows.Checks, reproRan("repro R1", "overlay", 0))
	act := decide()
	if act.Kind != ActAdvance || !strings.Contains(act.Output, "skipped reproduction R3") ||
		!strings.Contains(act.Output, "unrelated fixture") || strings.Contains(act.Output, "R3 green") {
		t.Fatalf("want explicit skip without a pass: %+v", act)
	}
}

func TestBatchReproductionDefaultsToRun(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: reproEpic(), Checks: gatesPassed(), Evidence: []store.EvidenceRun{
		greenCapture("capture R1", true), greenCapture("capture R2", true), greenCapture("capture R3", true),
	}}
	node := batchNode(testRev, unverifiedOne, false)
	for _, tail := range []string{
		"",
		`,"reproductions":[]`,
		`,"reproductions":[{"requirement":"R1","run":true,"reason":"new tests"},
		{"requirement":"R1","run":false,"reason":"conflict"}]`,
	} {
		reply := `{"status":"done","gates":[],"requirements":[]` + tail + "}"
		choice := SettlePlannedVerification(plannedTurn(), reply, verifyGates(), VerifyScopeOf(node.Run, rows, 0))
		node.Run.Result = verifiedOne(choice)
		act := (Integrate{}).Decide(node, rows)
		if act.Kind != ActRepro || !slices.Equal(act.Items, []string{"R1", "R3"}) {
			t.Fatalf("unsafe skip for %s: %+v", reply, act)
		}
	}
}

func TestMalformedReproductionFailsBeforeGates(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: reproEpic()}
	node := batchNode(testRev, unverifiedOne, false)
	for _, tail := range []string{
		`,"reproductions":[{"requirement":"R1","run":false,"reason":" " }]`,
		`,"reproductions":[{"requirement":"R1","reason":"missing decision"}]`,
	} {
		reply := `{"gates":[]` + tail + "}"
		choice := SettlePlannedVerification(plannedTurn(), reply, verifyGates(), VerifyScopeOf(node.Run, rows, 0))
		node.Run.Result = verifiedOne(choice)
		if act := (Integrate{}).Decide(node, rows); act.Kind != ActRefs {
			t.Fatalf("want refs checked before failure, got %+v", act)
		}
		checked := node
		checked.Run.RefsChecked = true
		act := (Integrate{}).Decide(checked, rows)
		if choice.Unplanned == "" || act.Kind != ActEnd || act.Outcome != outcomeFailed ||
			!strings.Contains(act.Output, choice.Unplanned) {
			t.Fatalf("invalid selection %s: %+v, action %+v", reply, choice, act)
		}
	}
}
