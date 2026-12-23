package store

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// assignChange commissions change with complete evidence, then lets edit alter the specification.
func assignChange(t *testing.T, change *v1.DeliveryChange, edit func(*enginev1.EpicContract)) {
	t.Helper()
	spec, err := DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	for _, requirement := range spec.GetRequirements() {
		requirement.Item = &enginev1.EvidenceItem{
			Kind: "test", Capture: []string{"scripts/check"}, Limit: 60, Judge: "reviewer",
			Conclusion: "The interface answers.", Tests: []string{"api_test.go"},
		}
	}
	spec.Assignment = &enginev1.EngineerAssignment{
		Writer: "implementer", WriterReason: "One small interface.",
		Files: []string{"api.go", "api_test.go"}, TestChanges: []string{"api_test.go"}, Gate: "check",
	}
	if edit != nil {
		edit(spec)
	}
	body, err := protojson.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	change.Specification = string(body)
}

func TestAssignmentRefusedAtProposal(t *testing.T) {
	t.Parallel()
	type assignment = enginev1.EngineerAssignment
	assigned := func(edit func(*assignment)) func(*enginev1.EpicContract) {
		return func(spec *enginev1.EpicContract) { edit(spec.GetAssignment()) }
	}
	discover := func(tests ...string) func(*enginev1.EpicContract) {
		return assigned(func(a *assignment) { a.Files, a.TestChanges = nil, tests })
	}
	// Offering a candidate skips the first writer and none of these checks.
	extra := func(edit func(*enginev1.EvidenceItem)) func(*enginev1.EpicContract) {
		return assigned(func(a *assignment) {
			a.Candidate = strings.Repeat("c", 40)
			good := &enginev1.EvidenceItem{
				Kind: "capture", Capture: []string{"scripts/bench"}, Limit: 60, Judge: "reviewer",
				Conclusion: "The interface stays fast.", BaselineShows: "ok",
			}
			edited := proto.CloneOf(good)
			edit(edited)
			a.AdditionalEvidence = []*enginev1.EvidenceItem{good, edited}
		})
	}
	for name, test := range map[string]struct {
		edit func(*enginev1.EpicContract)
		want string
	}{
		"extra proofs": {extra(func(*enginev1.EvidenceItem) {}), ""},
		"extra without capture": {
			extra(func(item *enginev1.EvidenceItem) { item.Capture = nil }), "assignment.additional_evidence[1].kind",
		},
		"extra without judge": {
			extra(func(item *enginev1.EvidenceItem) { item.Judge = "" }), "assignment.additional_evidence[1].judge",
		},
		"extra after release": {
			extra(func(item *enginev1.EvidenceItem) { item.AfterRelease, item.BaselineShows = true, "" }),
			"assignment.additional_evidence[1].after_release",
		},
		"closure as primary proof": {
			func(spec *enginev1.EpicContract) {
				spec.Requirements[0].Item = &enginev1.EvidenceItem{Kind: "closure", Conclusion: "The finding is closed."}
			}, "requirements[0].item.kind",
		},
		"extra closure": {
			extra(func(item *enginev1.EvidenceItem) {
				proto.Reset(item)
				item.Kind, item.Conclusion = "closure", "The finding is closed."
			}),
			"assignment.additional_evidence[1].kind",
		},
		"extra replacing required evidence": {
			func(spec *enginev1.EpicContract) {
				extra(func(*enginev1.EvidenceItem) {})(spec)
				spec.Requirements[1].Item = nil
			},
			"requirements[1].item",
		},
		"complete":        {nil, ""},
		"full candidate":  {assigned(func(a *assignment) { a.Candidate = strings.Repeat("c", 40) }), ""},
		"short candidate": {assigned(func(a *assignment) { a.Candidate = "ccccccc" }), "assignment.candidate"},
		"named candidate": {assigned(func(a *assignment) { a.Candidate = "main" }), "assignment.candidate"},
		"no writer":       {assigned(func(a *assignment) { a.Writer = " " }), "assignment.writer:"},
		"no reason":       {assigned(func(a *assignment) { a.WriterReason = "" }), "assignment.writer_reason"},
		"no gate":         {assigned(func(a *assignment) { a.Gate = "" }), "assignment.gate"},
		"no files":        {assigned(func(a *assignment) { a.Files, a.TestChanges = nil, nil }), "assignment.files"},
		"escaping file":   {assigned(func(a *assignment) { a.Files[0] = "../api.go" }), "assignment.files[0]"},
		"git file":        {assigned(func(a *assignment) { a.Files[0] = ".git/hooks/x" }), "assignment.files[0]"},
		"unowned test": {
			assigned(func(a *assignment) { a.TestChanges[0] = "other_test.go" }), "assignment.test_changes[0]",
		},
		"missing evidence": {
			func(spec *enginev1.EpicContract) { spec.Requirements[1].Item = nil }, "requirements[1].item",
		},
		"discovery":         {discover("api_test.go", "cli/cli_test.go"), ""},
		"discovery blank":   {discover("api_test.go", " "), "assignment.test_changes[1]"},
		"discovery escape":  {discover("../api_test.go"), "assignment.test_changes[0]"},
		"discovery git dir": {discover(".git/hooks/x"), "assignment.test_changes[0]"},
		// Ownership reads a trailing slash as everything below the directory.
		"discovery directory": {discover("cli/"), "assignment.test_changes[0]"},
		"discovery repeat":    {discover("api_test.go", "api_test.go"), "assignment.test_changes[1]"},
		"offered without files": {
			func(spec *enginev1.EpicContract) {
				discover("api_test.go")(spec)
				spec.Assignment.Candidate = strings.Repeat("c", 40)
			}, "assignment.files",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			request := graphProposal()
			assignChange(t, request.Proposed.Changes[0], test.edit)
			err := validateDeliveryPlan(graphContractID, graphAgreement, request.GetProposed(), nil)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("refusal = %v, want %q", err, test.want)
			}
		})
	}
	agreement := strings.Replace(graphAgreement, `"intent"`, `"assignment":{"writer":"implementer"},"intent"`, 1)
	err := validateDeliveryPlan(graphContractID, agreement, graphProposal().GetProposed(), nil)
	if err == nil || !strings.Contains(err.Error(), "agreement cannot carry an assignment") {
		t.Fatalf("agreement assignment: %v", err)
	}
}

// beginAssigned accepts plan with every execution prepared.
func beginAssigned(t *testing.T, s *Store, plan *v1.DeliveryPlan) {
	t.Helper()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Deliver both",
	}
	if _, err := s.DecideDelivery(t.Context(), begin, "owner", "", epicCreated(),
		executionRows(t, plan.GetChanges()...), emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
}

// directTask returns the one task of an assigned Change that no planner has touched.
func directTask(t *testing.T, s *Store, id, phase string) ChangeTask {
	t.Helper()
	row := executionHead(t, s, id, phase)
	if len(row.Turns) != 0 || len(row.Tasks) != 1 || row.Tasks[0].Seq != 1 || row.Tasks[0].Turn != 0 {
		t.Fatalf("%s: turns %+v, tasks %+v", id, row.Turns, row.Tasks)
	}
	return row.Tasks[0]
}

func TestAssignmentCreatesTaskAtAcceptance(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	extra := &enginev1.EvidenceItem{
		Kind: "capture", Capture: []string{"scripts/bench"}, Limit: 60, Judge: "reviewer",
		Conclusion: "The interface stays fast.", BaselineShows: "ok",
	}
	assignChange(t, request.Proposed.Changes[0], func(spec *enginev1.EpicContract) {
		spec.Requirements[1].Item.Conclusion = "The server half answers."
		spec.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{extra}
	})
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())

	task := directTask(t, s, graphFirstID, phaseAccepted)
	if task.Status != "open" || task.Writer != "implementer" || task.WriterReason != "One small interface." ||
		task.Gate != "check" || !slices.Equal(task.Files, []string{"api.go", "api_test.go"}) ||
		!slices.Equal(task.TestChanges, []string{"api_test.go"}) ||
		!slices.Equal(task.Requirements, []string{"R3", "R7"}) {
		t.Fatalf("task differs from the assignment: %+v", task)
	}
	if task.Evidence.Conclusion != "The interface answers." || len(task.AdditionalEvidence) != 2 ||
		task.AdditionalEvidence[0].Conclusion != "The server half answers." ||
		!evidence.Current(task.AdditionalEvidence[1], EvidenceItemOf(extra)) {
		t.Fatalf("proofs = %+v, %+v", task.Evidence, task.AdditionalEvidence)
	}
	// Only the unassigned Change asks for a planner.
	states, err := s.PlanStates(t.Context())
	if err != nil || len(states) != 1 || states[0].Epic != graphSecondID {
		t.Fatalf("pending planning = %+v, %v", states, err)
	}
	// An intervention still reaches a planner, which finds the task in place.
	if err = s.KickEpic(t.Context(), graphFirstID, "Look again", Maker{By: MakerOwner}, epicCreated()); err != nil {
		t.Fatal(err)
	}
	turn, err := s.ClaimTurn(t.Context(), graphFirstID, epicCreated())
	if err != nil || turn.Seq != 1 {
		t.Fatalf("intervention turn = %+v, %v", turn, err)
	}
	if row := executionHead(t, s, graphFirstID, phaseAccepted); len(row.Tasks) != 1 || row.Tasks[0].Turn != 0 {
		t.Fatalf("intervention changed the assignment: %+v", row.Tasks)
	}
}

func TestAssignmentDiscoveryOwnsGrantedTests(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	grants := []string{"api_test.go", "cli/cli_test.go"}
	assignChange(t, request.Proposed.Changes[0], func(spec *enginev1.EpicContract) {
		spec.Assignment.Files, spec.Assignment.TestChanges = nil, grants
	})
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())
	task := directTask(t, s, graphFirstID, phaseAccepted)
	if !slices.Equal(task.Files, grants) || !slices.Equal(task.TestChanges, grants) {
		t.Fatalf("files %q, test changes %q, want %q for both", task.Files, task.TestChanges, grants)
	}
	if task.Writer != "implementer" || task.Gate != "check" ||
		!slices.Equal(task.Evidence.Tests, []string{"api_test.go"}) {
		t.Fatalf("discovery changed the rest of the assignment: %+v", task)
	}
	// The accepted Plan still shows that the files were left to the Engineer.
	accepted, err := s.Assignment(t.Context(), graphFirstID)
	if err != nil || len(accepted.GetFiles()) != 0 || !slices.Equal(accepted.GetTestChanges(), grants) {
		t.Fatalf("accepted assignment = %v, %v", accepted, err)
	}
}

func TestHeldAssignmentKeepsCurrentEvidenceAndBase(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	first, held := request.Proposed.Changes[0], request.Proposed.Changes[1]
	candidate := strings.Repeat("c", 40)
	limit := func(seconds int64) {
		assignChange(t, held, func(spec *enginev1.EpicContract) {
			spec.Assignment.Candidate = candidate
			spec.Requirements[0].Item.Limit = seconds
			if seconds == 90 {
				spec.Requirements[0].Text = "The joined check responds."
			}
		})
	}
	limit(60)
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())
	// The base moves when the hold ends, so the task cannot quote the accepted one.
	task := directTask(t, s, graphSecondID, PhaseHeld)
	if task.Evidence.Limit != 60 || !strings.Contains(task.Deliverable, candidate) ||
		strings.Contains(task.Deliverable, held.GetBase()) {
		t.Fatalf("held task = %+v", task)
	}

	request.Plan, request.Action, request.Reason = 1, "revise", "The joined check needs longer"
	request.Body = strings.ReplaceAll(graphAgreement, "Shared interface", "Published interface")
	first.Specification = strings.ReplaceAll(first.Specification, "Shared interface", "Published interface")
	limit(90)
	decideGraph(t, s, request)
	if task = directTask(t, s, graphSecondID, PhaseHeld); task.Evidence.Limit != 90 {
		t.Fatalf("held task kept replaced evidence: %+v", task.Evidence)
	}

	if err := s.EndEpic(t.Context(), graphFirstID, phaseReleased, "Shipped", nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	holds, err := s.HeldEpics(t.Context())
	if err != nil || len(holds) != 1 {
		t.Fatalf("holds = %+v, %v", holds, err)
	}
	if err = s.StartHeldEpic(t.Context(), holds[0], "new-head", "it shipped", epicCreated()); err != nil {
		t.Fatal(err)
	}
	if task = directTask(t, s, graphSecondID, phaseAccepted); task.Evidence.Limit != 90 {
		t.Fatalf("started task = %+v", task)
	}
	states, err := s.PlanStates(t.Context())
	if err != nil ||
		slices.ContainsFunc(states, func(state EpicPlanState) bool { return state.Epic == graphSecondID }) {
		t.Fatalf("the revised assignment asked for planning: %+v, %v", states, err)
	}
}

func TestAssignmentBindsStartedExecution(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	assignChange(t, request.Proposed.Changes[0], nil)
	plan := decideGraph(t, s, request).GetPlan()
	if got, err := s.Assignment(t.Context(), graphFirstID); !errors.Is(err, ErrNoAssignment) || got != nil {
		t.Fatalf("a proposal commissioned work: %v, %v", got, err)
	}
	beginAssigned(t, s, plan)
	want, err := s.Assignment(t.Context(), graphFirstID)
	if err != nil || want.GetWriter() != "implementer" {
		t.Fatalf("started assignment = %v, %v", want, err)
	}
	// Neither a Plan edit nor an agreement revision can reassign started work.
	for _, action := range []string{"plan", "revise"} {
		edit := graphProposal()
		edit.Plan, edit.Action = 1, action
		if action == "revise" {
			edit.Body = strings.ReplaceAll(graphAgreement, "Joined result", "Combined result")
		}
		assignChange(t, edit.Proposed.Changes[0], func(spec *enginev1.EpicContract) {
			spec.Assignment.Writer = "other"
		})
		_, err = s.DecideDelivery(
			t.Context(), edit, "director", "writer", epicCreated(), nil, emptyDeliveryStage,
		)
		if err == nil || !strings.Contains(err.Error(), graphFirstID) {
			t.Fatalf("%s reassigned a started execution: %v", action, err)
		}
		if got, readErr := s.Assignment(t.Context(), graphFirstID); readErr != nil || !proto.Equal(got, want) {
			t.Fatalf("assignment after %s = %v, %v", action, got, readErr)
		}
	}
}

func TestDirectAssignmentInterventionBeforeBuild(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	first := request.Proposed.Changes[0]
	setLimit := func(seconds int64) {
		assignChange(t, first, func(spec *enginev1.EpicContract) { spec.Requirements[0].Item.Limit = seconds })
	}
	setLimit(60)
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())
	owner := Maker{By: MakerOwner}
	if err := s.PauseEpic(t.Context(), graphFirstID, owner, epicCreated()); err != nil {
		t.Fatal(err)
	}
	request.Plan, request.Action, request.Reason = 1, "revise", "Make the check longer"
	request.Body = strings.ReplaceAll(graphAgreement, "Joined result", "Combined result")
	setLimit(90)
	decideGraph(t, s, request)
	if got := directTask(t, s, graphFirstID, phaseAccepted).Evidence.Limit; got != 90 {
		t.Errorf("T1 still measures with limit %d, want 90", got)
	}
	if err := s.ResumeEpic(t.Context(), graphFirstID, owner, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err := s.KickEpic(t.Context(), graphFirstID, "Check the inputs first", owner, epicCreated()); err != nil {
		t.Fatal(err)
	}
	// The interpreter could have chosen this start just before the kick.
	run := NodeRun{ID: "build", Node: "build", Path: "plan/build/T1", Kind: "build", Task: 1}
	if err := s.StartNodes(t.Context(), graphFirstID, []NodeRun{run}, nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if runs, err := s.NodeRuns(t.Context(), graphFirstID); err != nil || len(runs) != 0 {
		t.Errorf("stale start raced pending instructions: %+v, %v", runs, err)
	}
	turn, err := s.ClaimTurn(t.Context(), graphFirstID, epicCreated())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteTurn(
		t.Context(),
		graphFirstID,
		turn.Seq,
		PlannerTurnResult{Outcome: PlanOutcomeComplete},
		epicCreated(),
	); err != nil {
		t.Fatal(err)
	}
	if err = s.StartNodes(t.Context(), graphFirstID, []NodeRun{run}, nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if runs, readErr := s.NodeRuns(t.Context(), graphFirstID); readErr != nil || len(runs) != 1 {
		t.Fatalf("settled intervention did not release the build: %+v, %v", runs, readErr)
	}
	request.Plan, request.Version, request.Reason = 2, 2, "New proof after start"
	request.Body = strings.ReplaceAll(graphAgreement, "Joined result", "Combined response")
	setLimit(120)
	decideGraph(t, s, request)
	row := executionHead(t, s, graphFirstID, phaseAccepted)
	if row.Requirements[0].Item.Limit != 120 || row.Tasks[0].Evidence.Limit != 90 {
		t.Error("a revision must update the claim and keep the started task's evidence")
	}
}
