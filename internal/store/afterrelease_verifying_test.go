package store

import (
	"testing"
)

// verifyingStoreReason is the judge's reason the verifying close test gives an after-release check that cannot be told
// yet.
const verifyingStoreReason = "the running system has not yet pushed the tag the check reads"

// verifyingTag is the commit the verifying close test's after-release record checks its Requirement at.
const verifyingTag = "0123456789abcdef0123456789abcdef01234567"

// TestAfterReleaseVerifyingCloseEnds: a close ends an epic's verifying. The closed phase replaces verifying, the pending
// verifying trigger is consumed, and a resume of the closed epic is refused, so a closed epic is never served as
// verifying. The close appends no verified event to the field of the epic's repository.
func TestAfterReleaseVerifyingCloseEnds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, kind, phase string
	}{
		{name: "closed as shipped", kind: "shipped", phase: PhaseClosedShipped},
		{name: "closed as abandoned", kind: "abandoned", phase: PhaseClosedAbandoned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openEpicStore(t)
			startRelease(t, s, []EpicReleaseStep{
				{Step: "push tag", Target: "origin", Undo: "delete tag"},
				{Step: "publish", Target: "registry", Undo: "none"},
			})
			at := claimedAt()
			if err := s.RecordRelease(ctx, claimEpic, ReleaseRun{
				Part: ReleasePartAfterRelease, Position: 1, Attempt: 1, Step: "R1", Head: verifyingTag,
				Evidence: "run-r1", End: ReleaseEndUndetermined, Reason: verifyingStoreReason, At: at,
			}); err != nil {
				t.Fatalf("RecordRelease of the undetermined check: %v", err)
			}
			if err := s.VerifyRelease(ctx, claimEpic, 1, verifyingStoreReason, at); err != nil {
				t.Fatalf("VerifyRelease: %v", err)
			}
			if phase := closeRow(t, s, claimEpic).Phase; phase != PhaseVerifying {
				t.Fatalf("phase before the close = %q, want verifying", phase)
			}
			if state, _ := triggerRow(t, s, claimEpic, "verifying:1"); state != triggerPending {
				t.Fatalf("verifying trigger state before the close = %q, want pending", state)
			}
			repo := closeRow(t, s, claimEpic).Repository
			before, err := s.FieldEventsAfter(ctx, repo, 0)
			if err != nil {
				t.Fatalf("FieldEventsAfter before the close: %v", err)
			}

			if _, err = s.CloseEpic(
				ctx, claimEpic, tc.kind, "", CloserOwner, Maker{By: MakerOwner}, closeAt(),
			); err != nil {
				t.Fatalf("CloseEpic as %s: %v", tc.kind, err)
			}
			if phase := closeRow(t, s, claimEpic).Phase; phase != tc.phase {
				t.Errorf("phase after the close = %q, want %q: the closed phase replaces verifying", phase, tc.phase)
			}
			if state, _ := triggerRow(t, s, claimEpic, "verifying:1"); state != "consumed" {
				t.Errorf("verifying trigger state after the close = %q, want consumed", state)
			}
			if err = s.ReleaseEpic(ctx, claimEpic, Maker{By: MakerOwner}, closeAt()); err == nil {
				t.Errorf("ReleaseEpic of the closed epic = nil, want a refusal: a closed epic is not verifying")
			}

			after, err := s.FieldEventsAfter(ctx, repo, 0)
			if err != nil {
				t.Fatalf("FieldEventsAfter after the close: %v", err)
			}
			if len(after) != len(before) {
				t.Errorf("field events = %d after the close, want the %d before it: a close appends none",
					len(after), len(before))
			}
			for _, event := range after {
				if event.GetVerified() != nil {
					t.Errorf("field event %d is verified, want no verified event at a close", event.GetSeq())
				}
			}
		})
	}
}
