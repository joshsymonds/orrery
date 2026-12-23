package store

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
)

func progressAt(t *testing.T, s *Store, change ChangeRow, at time.Time) DeliveryProgress {
	t.Helper()
	p, err := s.DeliveryProgress(t.Context(), change, at)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDeliveryProgressStarts(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	change, err := s.Epic(t.Context(), ordinaryEpic)
	if err != nil {
		t.Fatal(err)
	}
	change.Turns = append(change.Turns, EpicTurn{Seq: 2, State: "failed", Ended: ordinaryAt(60)},
		EpicTurn{Seq: 3, State: "free", Ended: ordinaryAt(65)}, EpicTurn{Seq: 4, State: "running"})
	for i, role := range []string{"planner", "", "implementer", "implementer", "review", "planner", "other"} {
		add := stepAddOf(fmt.Sprintf("step-%d", i))
		add.Epic, add.Role, add.Task = ordinaryEpic, role, "T1"
		add.Purpose, add.ReadOnly = "Implement T1: fake", role != "implementer"
		add.Prompt = strings.Repeat("ignored", 10000)
		if role == "other" {
			add.Epic = "another"
		}
		if err = s.ApplyEngine(t.Context(), []EngineOp{add}, ordinaryAt(int64(i)-1)); err != nil {
			t.Fatal(err)
		}
		end := StepEnd{ID: add.ID, End: "done"}
		switch i {
		case 3:
			continue
		case 5:
			end.End, end.Fault = "failed", StepFaultStart
		}
		if err = s.ApplyEngine(t.Context(), []EngineOp{end}, ordinaryAt(int64(i)+39)); err != nil {
			t.Fatal(err)
		}
	}
	p := progressAt(t, s, change, ordinaryAt(120))
	if p.Starts != 5 || p.ByRole["implementer"] != 2 || p.ByRole["planner"] != 1 || p.ByRole[""] != 1 ||
		p.ImplementTimes[1] != 40*time.Second || p.Previous == nil || p.Previous.Turn != 1 ||
		p.Previous.Starts != 3 || p.Previous.SameSecond != 1 || p.Previous.Seconds != 120 {
		t.Fatalf("progress = %+v, previous = %+v", p, p.Previous)
	}
	if again := progressAt(t, s, change, ordinaryAt(120)); !reflect.DeepEqual(again, p) {
		t.Fatal("repeated read changed totals")
	}
}

func TestDeliveryProgressReceipts(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	deliverOrdinaryTask(t, s)
	change, err := s.Epic(t.Context(), ordinaryEpic)
	if err != nil {
		t.Fatal(err)
	}
	read := func() DeliveryProgress { return progressAt(t, s, change, ordinaryAt(100)) }
	endedOrdinaryCheck(t, s, "red", evidence.PhaseRed, buildBase, 0, ordinaryPassOut, 1)
	endedOrdinaryCheck(t, s, "old", evidence.PhaseGreen, "other", 0, ordinaryPassOut, 10)
	if p := read(); len(p.Captures) != 0 || !slices.Equal(p.Retained, []int64{1}) {
		t.Fatalf("wrong revision or phase counted: %+v", p)
	}
	endedOrdinaryCheck(t, s, "green", evidence.PhaseGreen, ordinaryCandidate, 0, ordinaryPassOut, 20)
	endedOrdinaryCheck(t, s, "again", evidence.PhaseGreen, ordinaryCandidate, 0, ordinaryPassOut, 30)
	if p := read(); !slices.Equal(p.Captures, []int64{1}) || p.Previous.Captures != 1 {
		t.Fatalf("expected one current passing task capture: %+v", p)
	}
	change.Tasks[0].Generation++
	if p := read(); len(p.Captures) != 0 {
		t.Fatalf("stale generation: %+v", p)
	}
	change.Tasks[0].Generation--
	endedOrdinaryCheck(t, s, "failed", evidence.PhaseGreen, ordinaryCandidate, 1, ordinaryFailOut, 40)
	if p := read(); len(p.Captures) != 0 {
		t.Fatalf("newer failure ignored: %+v", p)
	}
}

func TestDeliveryProgressWaits(t *testing.T) {
	t.Parallel()
	s := openIntegrateStore(t)
	startIntegrateRuns(t, s, NodeRun{Path: "one", ID: "batch-one", Kind: integrateKind, Attempt: 1})
	if err := s.ClaimBatch(t.Context(), integrateEpic, "one", 1, "rev", "refs",
		`{"composed":[{"task":1,"commit":"c"}]}`, nil); err != nil {
		t.Fatal(err)
	}
	change := integrateEpicRow(t, s)
	change.Turns = []EpicTurn{{Seq: 1, State: "succeeded", Ended: integrateStartedAt()}}
	change.Questions = []EpicQuestion{{Seq: 9, State: QuestionOpen}}
	change.Tasks = []ChangeTask{
		{Seq: 1, Status: taskDone, Batch: "one", Build: TaskBuild{Revision: "rev"}},
		{Seq: 2, Status: taskDone, Batch: "one", Build: TaskBuild{Revision: "left-out"}},
		{Seq: 3, Status: taskOpen, DependsOn: []int64{1, 2}},
		{Seq: 4, Status: taskOpen, Build: TaskBuild{Held: "waiting", After: "1,5"}},
		{Seq: 5, Status: TaskSplit},
		{
			Seq:       6,
			Status:    taskOpen,
			SplitFrom: 5,
			DependsOn: []int64{2},
			Build:     TaskBuild{Stage: "green", Revision: "kept", After: "2"},
		},
		{Seq: 7, Status: TaskGap, SplitFrom: 5},
		{Seq: 8, Status: taskOpen, Build: TaskBuild{Stage: "red", Held: "asked", Question: 9}},
	}
	read := func() DeliveryProgress { return progressAt(t, s, change, integrateParkedAt()) }
	if p := read(); len(p.Integrated) != 0 || len(p.Waits) == 0 || !slices.Equal(p.Waits[0].DependsOn, []int64{1, 2}) {
		t.Fatalf("running batch treated as integrated: %+v", p)
	}
	if err := s.EndNodes(
		t.Context(),
		integrateEpic,
		[]NodeEnd{{Path: "one", Outcome: "passed"}},
		integrateEndedAt(),
	); err != nil {
		t.Fatal(err)
	}
	p := read()
	if !slices.Equal(p.Integrated, []int64{1}) || p.Previous.Integrated != 1 ||
		!slices.Equal(p.Retained, []int64{2, 6}) || len(p.Waits) != 3 ||
		!slices.Equal(p.Waits[0].DependsOn, []int64{2}) || !slices.Equal(p.Waits[1].AfterTasks, []int64{6, 7}) ||
		p.Waits[2].Question != 9 {
		t.Fatalf("wrong progress: %+v", p)
	}
	change.Tasks[0].Status = taskOpen
	if p = read(); len(p.Integrated) != 0 || len(p.Waits) == 0 || !slices.Equal(p.Waits[0].DependsOn, []int64{1, 2}) {
		t.Fatalf("reopened task still integrated: %+v", p)
	}
}

func TestDeliveryProgressAgreementAndCost(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	decideGraph(t, s, graphProposal())
	p := progressAt(t, s, ChangeRow{ID: graphFirstID}, ordinaryAt(1))
	if p.Contract != graphContractID || p.Plan != 1 || p.Version != 1 || p.Previous != nil ||
		!strings.Contains(strings.Join(p.Lines(), " "), graphContractID) {
		t.Fatalf("missing agreement link or invented prior turn: %+v", p)
	}
	requireAccess(
		t,
		s.db.DB,
		"progress holds",
		progressHoldsSQL,
		"SEARCH delivery_changes",
		"SEARCH delivery_holds USING INDEX delivery_holds_pkey",
	)
	requireAccess(t, s.db.DB, "progress starts", progressStartsSQL, "SEARCH steps USING INDEX steps_epic_task")
	requireAccess(
		t,
		s.db.DB,
		"progress batches",
		progressBatchesSQL,
		"SEARCH epic_node_runs USING INDEX epic_node_runs_pkey",
	)
	requireAccess(
		t,
		s.db.DB,
		"progress captures",
		progressCapturesSQL,
		"SEARCH epic_node_checks USING INDEX epic_node_checks_epic_created",
	)
	requireAccess(
		t,
		s.db.DB,
		"progress link",
		progressAgreementSQL,
		"SEARCH delivery_changes USING INDEX delivery_changes_parent",
	)
}

func TestDeliveryProgressCurrentChangeHolds(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	read := func(id string) string {
		row, err := s.Epic(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		progress := progressAt(t, s, row, ordinaryAt(120))
		return strings.Join(progress.Lines(), "\n")
	}
	if got := read(graphFirstID); !strings.Contains(got, "waiting on this Change: "+graphSecondID) {
		t.Fatal(got)
	}
	if got := read(graphSecondID); !strings.Contains(got, "waiting for: "+graphFirstID) {
		t.Fatal(got)
	}
	if err := s.EndEpic(t.Context(), graphFirstID, phaseReleased, "shipped", nil, ordinaryAt(100)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{graphFirstID, graphSecondID} {
		if got := read(id); strings.Contains(got, "waiting") {
			t.Fatalf("shipped prerequisite still counted: %s", got)
		}
	}
}

func TestDeliveryProgressFailedBatchAndJudgedReceipts(t *testing.T) {
	t.Parallel()
	s := openIntegrateStore(t)
	const path = "failed-batch"
	startIntegrateRuns(t, s, NodeRun{Path: path, ID: "failed", Kind: integrateKind, Attempt: 1})
	if err := s.ClaimBatch(t.Context(), integrateEpic, path, 1, "revision", "refs",
		`{"composed":[{"task":1,"commit":"commit"}]}`, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.EndNodes(
		t.Context(),
		integrateEpic,
		[]NodeEnd{{Path: path, Outcome: "failed"}},
		integrateEndedAt(),
	); err != nil {
		t.Fatal(err)
	}
	change := integrateEpicRow(t, s)
	item := evidence.Item{Supplied: []string{"demo.txt"}, Conclusion: "matches"}
	run := &EvidenceRun{ID: "proof", Epic: integrateEpic, Item: "T1", Revision: "revision", Phase: evidence.PhaseGreen,
		Spec: item, Passed: true, Ended: integrateEndedAt()}
	change.Tasks = []ChangeTask{
		{Seq: 1, Status: taskDone, Batch: path, Build: TaskBuild{Revision: "revision"}, Evidence: item, Green: run,
			AdditionalEvidence: []evidence.Item{item}, AdditionalRuns: []TaskProofRuns{{Green: run}}},
		{Seq: 2, Status: taskOpen, DependsOn: []int64{1}},
		{Seq: 3, Status: taskOpen, Build: TaskBuild{Held: "waiting", After: "1"}},
	}
	p := progressAt(t, s, change, integrateParkedAt())
	if len(p.Integrated) > 0 || !slices.Equal(p.Unconfirmed, []int64{1}) || !slices.Equal(p.Judged, []int64{1}) ||
		len(p.Waits) != 2 || !slices.Equal(p.Waits[1].Unknown, []int64{1}) ||
		!slices.Equal(p.Waits[0].Unknown, []int64{1}) || len(p.Waits[0].DependsOn) > 0 {
		t.Fatalf("failed composition or duplicate receipt misreported: %+v", p)
	}
	run.Revision = "obsolete"
	if p = progressAt(t, s, change, integrateParkedAt()); len(p.Judged) != 0 {
		t.Fatalf("stale green counted: %+v", p)
	}
}

func TestDeliveryProgressReleasedHolds(t *testing.T) {
	t.Parallel()
	s := openIntegrateStore(t)
	row := integrateEpicRow(t, s)
	row.Questions = []EpicQuestion{{Seq: 1, State: QuestionReplaced, ReplacedBy: 2}, {Seq: 2, State: QuestionOpen}}
	row.Tasks = []ChangeTask{
		{Seq: 1, Status: taskOpen, Build: TaskBuild{Held: "asked", Question: 1}},
		{Seq: 2, Status: taskOpen, Build: TaskBuild{Held: heldParked}},
		{Seq: 3, Status: taskOpen, Build: TaskBuild{Held: "stopped"}},
	}
	p := progressAt(t, s, row, integrateParkedAt())
	if len(p.Waits) != 1 || p.Waits[0].Question != 2 {
		t.Fatalf("expected replacement Q2 only: %+v", p.Waits)
	}
	row.Questions[1].State = QuestionAnswered
	row.Paused = true
	row.Tasks[1].Park = TaskPark{Reason: "parked"}
	p = progressAt(t, s, row, integrateParkedAt())
	if len(p.Waits) != 2 || p.Waits[0].Task != 2 || p.Waits[1].Task != 3 {
		t.Fatalf("wrong live holds: %+v", p.Waits)
	}
}

func TestDeliveryProgressRequiresChange(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	if _, err := s.DeliveryProgress(t.Context(), ChangeRow{}, ordinaryAt(1)); err == nil {
		t.Error("blank Change would count unrelated unlabelled steps")
	}
}

func TestDeliveryProgressLiveRead(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	ctx := t.Context()
	row, err := s.Epic(ctx, ordinaryEpic)
	if err != nil {
		t.Fatal(err)
	}
	want := progressAt(t, s, row, ordinaryAt(80))
	got, err := s.LiveDeliveryProgress(ctx, ordinaryEpic, ordinaryAt(80))
	want.Ledger = DeliveryLedger{
		Requirements: []LedgerRequirement{
			{ID: "R1", Claim: "Stored as ordered rows", Tasks: []LedgerLink{{Task: 1}}},
			{ID: "R3", Claim: "Append once per client id"},
		},
		Tasks: map[int64]LedgerTask{1: {Status: taskOpen, Proofs: []LedgerProof{{}}}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("live progress = %+v, %v, want %+v", got, err, want)
	}
}
