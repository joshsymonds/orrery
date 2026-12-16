package enginehost

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedDispatch is a managed dispatch whose reviewed selector is opened through the composition ports and whose
// approval is supplied synthetically by the test, as the external Site and approval sources would supply it.
type reviewedDispatch struct {
	x           *dispatchFixture
	site        *dispatchSite
	sel         ReviewedSelector
	authorized  ReviewedSelector
	outputs     []ft.ReviewedOutput
	binding     *ft.ReviewedBinding
	permission  *ft.ReviewedPermission
	checkpoints int
	work        *dispatchWork
}

// castTo returns v as T. A value of another type fails the test, naming both types.
func castTo[T any](t *testing.T, v any) T {
	t.Helper()
	got, ok := v.(T)
	if !ok {
		var want T
		t.Fatalf("%T is not %T", v, want)
	}
	return got
}

const (
	reviewedSourceRevision = "1111111111111111111111111111111111111111"
	reviewedCandidate      = "2222222222222222222222222222222222222222"
	reviewedOtherRevision  = "3333333333333333333333333333333333333333"
	reviewedDigest         = "4444444444444444444444444444444444444444444444444444444444444444"
)

// newReviewedDispatch builds the managed fixture with an authorized reviewed selector, a binding the Site returns, and a
// permission derived from that binding. Every field is a value a test may then change before Run.
func newReviewedDispatch(t *testing.T) *reviewedDispatch {
	t.Helper()
	x := newDispatchFixture(t)
	attempt := x.work.Reservation.Use.Attempt
	argv := x.work.Binding.Argv
	rd := &reviewedDispatch{x: x, site: castTo[*dispatchSite](t, x.dispatch.ports.Site)}
	rd.outputs = reviewedOutputs()
	rd.sel = ReviewedSelector{
		Identity: ReviewedIdentity{
			Work:        "work-1",
			Generation:  3,
			Request:     attempt.RequestID,
			Capture:     "capture-1",
			Manifest:    "manifest-1",
			Selection:   "selection-1",
			Arrival:     "2026-12-15T00:00:00Z",
			Reviewed:    reviewedSourceRevision,
			Environment: "environment-1",
		},
		Launch: ReviewedLaunch{Candidate: reviewedCandidate, Argv: slices.Clone(argv), Launch: "launch-1"},
	}
	ports := ReviewedPorts{
		Reopen: func(_ context.Context, got ReviewedSelector) (ReviewedReservation, error) {
			return ReviewedReservation{Selector: got, Source: got.Identity.Reviewed, Outputs: rd.outputs}, nil
		},
		Compare:       func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		Checkpoint:    func(context.Context, ReviewedGrant) error { rd.checkpoints++; return nil },
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		// Bind runs the real identity check of a verified return, as the import path does, before any evidence is accepted.
		Bind: func(_ context.Context, c ReviewedCommit) error {
			_, err := reviewedBinding(c.Selector, c.Imported)
			return err
		},
		Consume: func(context.Context, ReviewedCommit) error { return nil },
	}
	opened, err := ports.Open(t.Context(), rd.sel)
	if err != nil {
		t.Fatalf("open reviewed selector: %v", err)
	}
	rd.authorized = opened
	rd.binding = reviewedBindingFor(x, rd.sel, rd.outputs)
	rd.permit()

	x.dispatch.ports.Reviewed = ports
	work := castTo[*dispatchWork](t, x.dispatch.ports.Work)
	rd.work = work
	work.source.reviewed = &rd.authorized
	x.work.Invocation.reviewed = &rd.authorized
	return rd
}

// reviewedOutputs is the approved output set of a reviewed occurrence. The reservation authorizes it and the Site's binding
// returns exactly it.
func reviewedOutputs() []ft.ReviewedOutput {
	return []ft.ReviewedOutput{
		{
			Path:     "report.json",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "result.json",
			MaxBytes: 4096,
		},
	}
}

// reviewedBindingFor is the binding the Site returns for the occurrence sel names in x. It names x's attempt and request,
// and sel's proof generation, candidate, reviewed revision and the given approved outputs, so only sel's identity differs
// between occurrences.
func reviewedBindingFor(x *dispatchFixture, sel ReviewedSelector, outputs []ft.ReviewedOutput) *ft.ReviewedBinding {
	attempt := x.work.Reservation.Use.Attempt
	return &ft.ReviewedBinding{
		Version: ft.ReviewedVersion,
		Source: ft.ReviewedSource{Revision: sel.Identity.Reviewed, Files: []ft.ReviewedFile{{
			Path: "main.go", Mode: 0o644, SHA256: reviewedDigest, SizeBytes: 12,
		}}},
		Candidate:  sel.Launch.Candidate,
		Proof:      sel.Identity.Generation,
		Deployment: "deployment-1",
		Reporter:   reviewedDigest,
		Selection:  reviewedDigest,
		Request: ft.ReviewedRequest{
			RequestID: attempt.RequestID,
			AttemptID: attempt.AttemptID,
			Message:   proto.CloneOf(x.state.Histories[0].Request),
			Recipe:    []byte(`{"artifacts":"artifacts","pin":{"repository":"repo"},"root":"root"}`),
		},
		Tool:    ft.ReviewedTool{Entry: "tool", LockSHA256: reviewedDigest, ClosureSHA256: reviewedDigest},
		Outputs: slices.Clone(outputs),
	}
}

// permitReviewed derives the permission that covers binding and installs it on the Site, as an independent approval would.
// The Site and the returned pointer share one permission, so a test that edits the returned value edits what the Site holds.
func permitReviewed(site *dispatchSite, binding *ft.ReviewedBinding) *ft.ReviewedPermission {
	commitment, err := binding.Commitment()
	if err != nil {
		panic(err)
	}
	outputs, err := ft.ReviewedOutputsDigest(binding.Outputs)
	if err != nil {
		panic(err)
	}
	permission := &ft.ReviewedPermission{
		Transfer:   commitment,
		Proof:      binding.Proof,
		Deployment: binding.Deployment,
		Tool:       binding.Tool,
		Candidate:  binding.Candidate,
		Request:    binding.Request.RequestID,
		Attempt:    binding.Request.AttemptID,
		Reporter:   binding.Reporter,
		Selection:  binding.Selection,
		Outputs:    outputs,
	}
	site.access = ft.Access{
		Candidate: site.candidate,
		Policy:    ft.Policy{Reviewed: binding, ReviewedPermission: permission},
		Reviewed:  permission,
	}
	return permission
}

// permit derives the permission for the current binding and installs it on the Site. A test that changes the binding calls
// it again so only the intended field is the difference.
func (rd *reviewedDispatch) permit() {
	rd.permission = permitReviewed(rd.site, rd.binding)
}

func TestFleetReviewedDispatch_CarriesVerifiedBindingIntoExecution(t *testing.T) {
	rd := newReviewedDispatch(t)
	if !rd.permission.Matches(rd.binding) {
		t.Fatal("fixture permission does not cover its binding")
	}
	if _, err := rd.x.dispatch.Run(t.Context(), rd.x.work); err != nil {
		t.Fatalf("reviewed dispatch refused authorized work: %v", err)
	}
	if rd.x.starts != 1 || rd.x.execution.Reviewed != rd.binding {
		t.Fatalf("execution reviewed = %p, want verified binding %p (starts %d)",
			rd.x.execution.Reviewed, rd.binding, rd.x.starts)
	}
	if rd.checkpoints != 1 || rd.site.current != 1 || rd.site.route != rd.site.candidate.Route {
		t.Fatalf(
			"checkpoints %d, current %d on route %+v; want one checkpoint and one current reopen on the candidate route",
			rd.checkpoints,
			rd.site.current,
			rd.site.route,
		)
	}
}

// Ordinary work has no reviewed selector: the reopen reports no binding and no presence, with no error, and touches no port.
// A reviewed run reports presence with the verified binding, which the execution test above already checks.
func TestFleetReviewedDispatch_OrdinaryReopenIsAbsentWithoutEffect(t *testing.T) {
	d := &fleetDispatch{}
	binding, present, err := d.reviewedBinding(t.Context(), FleetRun{}, ft.Grant{}, FleetProvenance{}, fleet.Route{})
	if err != nil || present || binding != nil {
		t.Fatalf("ordinary reopen = (%v, %t, %v); want (nil, false, nil)", binding, present, err)
	}
}

func TestFleetReviewedDispatch_OrdinaryWorkKeepsNilReviewed(t *testing.T) {
	rd := newReviewedDispatch(t)
	rd.x.work.Invocation.reviewed = nil
	rd.work.source.reviewed = nil
	if _, err := rd.x.dispatch.Run(t.Context(), rd.x.work); err != nil {
		t.Fatalf("ordinary dispatch failed: %v", err)
	}
	if rd.x.starts != 1 || rd.x.execution.Reviewed != nil || rd.site.current != 0 || rd.checkpoints != 0 {
		t.Fatalf("ordinary execution reviewed = %v, current %d, checkpoints %d; want nil, no reopen, no checkpoint",
			rd.x.execution.Reviewed, rd.site.current, rd.checkpoints)
	}
}

// Each refusal must return before any checkpoint, grant consumption, start or check.
func TestFleetReviewedDispatch_RefusesMissingOrSubstitutedMaterialWithoutEffect(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*reviewedDispatch)
	}{
		{"fresh selection missing", func(rd *reviewedDispatch) {
			rd.work.source.reviewed = nil
		}},
		{"fresh selection unauthorized", func(rd *reviewedDispatch) {
			unauthorized := rd.sel
			rd.work.source.reviewed = &unauthorized
			rd.x.work.Invocation.reviewed = &unauthorized
		}},
		{"invocation identity substituted", func(rd *reviewedDispatch) {
			other := rd.authorized
			other.Identity.Capture = "capture-other"
			rd.x.work.Invocation.reviewed = &other
		}},
		{"site grants no reviewed binding", func(rd *reviewedDispatch) {
			rd.site.access.Policy.Reviewed = nil
		}},
		{"site grants no permission", func(rd *reviewedDispatch) {
			rd.site.access.Reviewed = nil
		}},
		{"permission covers other outputs", func(rd *reviewedDispatch) {
			rd.permission.Outputs = strings.Repeat("5", 64)
		}},
		{"binding candidate differs from selector", func(rd *reviewedDispatch) {
			rd.binding.Candidate = strings.Repeat("6", 40)
			rd.permit()
		}},
		{"binding revision differs from selector", func(rd *reviewedDispatch) {
			rd.binding.Source.Revision = reviewedOtherRevision
			rd.permit()
		}},
		{"binding outputs differ from reservation", func(rd *reviewedDispatch) {
			rd.binding.Outputs[0].MaxBytes = 8192
			rd.permit()
		}},
		{"binding proof generation differs", func(rd *reviewedDispatch) {
			rd.binding.Proof++
			rd.permit()
		}},
		{"binding attempt differs from grant attempt", func(rd *reviewedDispatch) {
			rd.binding.Request.AttemptID = "attempt-other"
			rd.permit()
		}},
		{"binding request differs from granted request", func(rd *reviewedDispatch) {
			rd.binding.Request.Message = proto.CloneOf(rd.binding.Request.Message)
			rd.binding.Request.Message.Origin = nil
			rd.permit()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rd := newReviewedDispatch(t)
			tc.mutate(rd)
			if _, err := rd.x.dispatch.Run(t.Context(), rd.x.work); err == nil {
				t.Fatal("reviewed dispatch with refused material succeeded")
			}
			if rd.x.starts != 0 || rd.x.checks != 0 || rd.checkpoints != 0 {
				t.Fatalf(
					"refusal had effect: starts %d, checks %d, checkpoints %d",
					rd.x.starts,
					rd.x.checks,
					rd.checkpoints,
				)
			}
		})
	}
}
