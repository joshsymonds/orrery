package store

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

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

func TestAssignmentBindsStartedExecution(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	assignChange(t, request.Proposed.Changes[0], nil)
	plan := decideGraph(t, s, request).GetPlan()
	if got, err := s.Assignment(t.Context(), graphFirstID); !errors.Is(err, ErrNoAssignment) || got != nil {
		t.Fatalf("a proposal commissioned work: %v, %v", got, err)
	}
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Deliver both",
	}
	if _, err := s.DecideDelivery(t.Context(), begin, "owner", "", epicCreated(),
		executionRows(t, plan.GetChanges()...), emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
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
