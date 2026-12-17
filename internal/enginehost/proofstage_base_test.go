package enginehost

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofStageMovedBase(t *testing.T) {
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	base := stepGitTestCommit(t, scope.Repository, map[string]string{"desktop/preexisting.ts": "already on main"})
	solution := stepGitTestCommit(t, scope.Repository, map[string]string{"desktop/new.ts": "new gap"})
	pin := project.Pin
	decl, err := stageDeclaration(pin)
	if err != nil {
		t.Fatal(err)
	}
	ob := pin.Effective.Obligations[slices.IndexFunc(pin.Effective.Obligations, func(o proof.Obligation) bool { return o.ID == "accepted-claim" })]
	auth := emptySelectionAuth(scope.Repository)
	for _, tc := range []struct{ stage, phase, candidate string }{
		{TaskBaseline, "red", base},
		{TaskCandidate, "green", solution},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			scope.Candidate = tc.candidate
			spec := proof.ActivationSpec{
				Actor:             "reader",
				Authority:         pin.Authority,
				Host:              pin.Host,
				Change:            scope.Change,
				Repository:        scope.Repository,
				AgreementBase:     pin.Base,
				ExecutionBase:     base,
				Candidate:         tc.candidate,
				Task:              "T1",
				TaskStage:         tc.stage,
				Slot:              new(uint32),
				DeclarationDigest: pin.SHA256,
			}
			activation, err := proof.FreezeActivation(spec)
			if err != nil {
				t.Fatal(err)
			}
			project.Stage = proof.StageKey{Activation: activation, Stage: tc.stage}
			auth.Access.Stage = project.Stage
			project.Claims = []proof.RecipeClaim{
				{
					Agreement:   &v1.ProofRecord_Agreement{Contract: "agreement", Version: 1, Plan: 1},
					Requirement: "R1",
					Phase:       tc.phase,
					Witnesses:   []string{"matched"},
					Argv:        []string{"/bin/sh", "-ec", "echo matched"},
				},
			}
			// Resume a stage whose old comparison already wrote immutable inventory.
			replay := newProofReplay()
			prior := project.Stage.Key() + "/" + ob.ID + "/declaration"
			replay.filed[prior] = &proof.Record{Id: prior}
			driver := runDriver{host: replay.host, auth: auth}
			member, err := (ProofStageDriver{}).prepareMember(
				t.Context(),
				&project,
				&driver,
				spec,
				scope,
				pin,
				ob,
				tc.phase,
				"claim",
				decl,
			)
			if err != nil {
				t.Fatal(err)
			}
			in := member.Set.Inputs
			if in.Receiver.Scope.Base != pin.Base || in.Actual.Coverage.Basis != base ||
				in.Requested.Coverage.Basis != base {
				t.Fatalf(
					"agreement %s, execution %s, selected %s, gaps %q",
					pin.Base,
					base,
					in.Actual.Coverage.Basis,
					in.Unknowns,
				)
			}
			if tc.stage == TaskCandidate {
				if !slices.Equal(in.Unknowns, []string{"uncovered path: desktop/new.ts"}) {
					t.Fatalf("solution gaps %q", in.Unknowns)
				}
				return
			}
			if len(in.Unknowns) != 0 {
				t.Fatalf("baseline gaps %q", in.Unknowns)
			}
			check := checkSelected(t, project, auth, in, "accepted-claim")
			h := hostexec.NewLocal()
			obs := runSelectedRecipe(t, check, candidateWorktree(t, h, scope), h)
			if len(obs.Coverage.Gaps) != 0 || len(obs.Members) != 1 ||
				obs.Members[0].State != v1.ProofRecord_OUTCOME_SUCCEEDED {
				t.Fatalf("baseline observation %v", obs)
			}
			forged := in.InputRequest
			forged.Requested = proto.CloneOf(in.Requested)
			forged.Requested.Coverage.Basis = pin.Base
			if _, err = project.exchange(forged); !errors.Is(err, proof.ErrForbidden) {
				t.Fatalf("accepted wrong selection basis: %v", err)
			}
		})
	}
}
