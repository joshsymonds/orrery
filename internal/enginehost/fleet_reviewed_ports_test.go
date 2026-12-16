package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestFleetR9_ReviewedPorts(t *testing.T) {
	t.Run("incomplete-authority", reviewedIncomplete)
	t.Run("exact-selector-round-trip", reviewedSelectorRoundTrip)
	t.Run("separate-argv-and-envelope", reviewedSeparateIdentities)
	t.Run("refuse-substitution", reviewedSubstitution)
	t.Run("reclaim-carries-authenticated-selector", reviewedReclaimSelector)
}

func reviewedSelector() ReviewedSelector {
	return ReviewedSelector{
		Identity: ReviewedIdentity{
			Work: "work-a", Generation: 2, Request: "request-b", Capture: "capture-c", Manifest: "manifest-d",
			Selection: "selection-e", Arrival: "arrival-f", Reviewed: "reviewed-g", Environment: "environment-h",
		},
		Launch: ReviewedLaunch{Candidate: "candidate-i", Argv: []string{"just", "check-changed"}, Launch: "launch-j"},
	}
}

// reviewedFakePorts counts calls so a refusal can prove no callback ran.
type reviewedFakePorts struct {
	calls    int
	reopened ReviewedReservation
	err      error
}

func (f *reviewedFakePorts) ports() ReviewedPorts {
	count := func() { f.calls++ }
	return ReviewedPorts{
		Reopen: func(context.Context, ReviewedSelector) (ReviewedReservation, error) {
			count()
			return f.reopened, f.err
		},
		Compare: func(context.Context, ReviewedSelector, ReviewedPlacement) error { count(); return f.err },
		Checkpoint: func(context.Context, ReviewedGrant) error {
			count()
			return f.err
		},
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { count(); return f.err },
		Bind:          func(context.Context, ReviewedCommit) error { count(); return f.err },
		Consume:       func(context.Context, ReviewedCommit) error { count(); return f.err },
	}
}

func reviewedIncomplete(t *testing.T) {
	sel := reviewedSelector()
	fake := &reviewedFakePorts{reopened: ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed}}
	full := fake.ports()
	partials := map[string]ReviewedPorts{
		"zero": {},
		"no-reopen": {
			Compare:       full.Compare,
			Checkpoint:    full.Checkpoint,
			VerifyReclaim: full.VerifyReclaim,
			Bind:          full.Bind,
			Consume:       full.Consume,
		},
		"no-bind": {
			Reopen:        full.Reopen,
			Compare:       full.Compare,
			Checkpoint:    full.Checkpoint,
			VerifyReclaim: full.VerifyReclaim,
			Consume:       full.Consume,
		},
		"no-compare": {
			Reopen:        full.Reopen,
			Checkpoint:    full.Checkpoint,
			VerifyReclaim: full.VerifyReclaim,
			Consume:       full.Consume,
		},
		"no-consume": {
			Reopen:        full.Reopen,
			Compare:       full.Compare,
			Checkpoint:    full.Checkpoint,
			VerifyReclaim: full.VerifyReclaim,
		},
		"no-reclaim": {
			Reopen:     full.Reopen,
			Compare:    full.Compare,
			Checkpoint: full.Checkpoint,
			Consume:    full.Consume,
		},
		"no-checkpoint": {
			Reopen:        full.Reopen,
			Compare:       full.Compare,
			VerifyReclaim: full.VerifyReclaim,
			Consume:       full.Consume,
		},
	}
	for name, ports := range partials {
		if _, err := ports.Open(context.Background(), sel); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("%s: open without complete authority: %v", name, err)
		}
	}
	if fake.calls != 0 {
		t.Fatalf("incomplete authority invoked %d callbacks", fake.calls)
	}
	// Unauthorized selectors cannot resume, checkpoint, reclaim or commit.
	bare := sel
	ctx := context.Background()
	placement := ReviewedPlacement{Generation: sel.Identity.Generation, Grant: "grant"}
	for name, err := range map[string]error{
		"resume":  full.Resume(ctx, bare, placement),
		"record":  full.Record(ctx, bare, placement),
		"reclaim": full.Reclaim(ctx, bare, placement),
		"commit":  full.Commit(ctx, bare, ReviewedImported{Digest: "receipt"}),
	} {
		if !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("%s: unauthorized selector was not refused: %v", name, err)
		}
	}
	if fake.calls != 0 {
		t.Fatalf("unauthorized selector invoked %d callbacks", fake.calls)
	}
}

func reviewedSelectorRoundTrip(t *testing.T) {
	sel := reviewedSelector()
	data, err := json.Marshal(sel)
	if err != nil {
		t.Fatal("could not encode selector")
	}
	if strings.Contains(string(data), "reservation") || strings.Contains(string(data), "func") {
		t.Fatal("selector persisted authority or a callback")
	}
	var restored ReviewedSelector
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal("could not decode selector")
	}
	if !reflect.DeepEqual(restored, sel) {
		t.Fatalf("selector did not round trip: %+v", restored)
	}
	// A restored selector carries no authority until a live reopen proves it.
	fake := &reviewedFakePorts{reopened: ReviewedReservation{Selector: restored, Source: sel.Identity.Reviewed}}
	if err := fake.ports().
		Resume(context.Background(), restored, ReviewedPlacement{Generation: 2}); !errors.Is(
		err,
		ErrReviewedAuthority,
	) {
		t.Fatalf("serialized selector granted authority: %v", err)
	}
	opened, err := fake.ports().Open(context.Background(), restored)
	if err != nil || !opened.authorized() || !reflect.DeepEqual(opened.Identity, sel.Identity) {
		t.Fatalf("exact selector was not reopened: %v", err)
	}
}

func reviewedSeparateIdentities(t *testing.T) {
	base := reviewedSelector().Launch
	otherArgv := base
	otherArgv.Argv = []string{"just", "check"}
	if base.ArgvIdentity() == otherArgv.ArgvIdentity() || base.EnvelopeIdentity() != otherArgv.EnvelopeIdentity() {
		t.Fatal("argv change did not isolate the argv identity")
	}
	otherEnvelope := base
	otherEnvelope.Candidate = "candidate-other"
	if base.EnvelopeIdentity() == otherEnvelope.EnvelopeIdentity() ||
		base.ArgvIdentity() != otherEnvelope.ArgvIdentity() {
		t.Fatal("candidate change did not isolate the envelope identity")
	}
	otherLaunch := base
	otherLaunch.Launch = "launch-other"
	if base.EnvelopeIdentity() == otherLaunch.EnvelopeIdentity() || base.ArgvIdentity() != otherLaunch.ArgvIdentity() {
		t.Fatal("launch change did not isolate the envelope identity")
	}
}

func reviewedSubstitution(t *testing.T) {
	ctx := context.Background()
	sel := reviewedSelector()
	cases := map[string]func(*reviewedFakePorts){
		"other-source": func(f *reviewedFakePorts) { f.reopened.Source = "reviewed-other" },
		"other-work": func(f *reviewedFakePorts) {
			f.reopened.Selector.Identity.Work = "work-other"
		},
		"other-generation": func(f *reviewedFakePorts) { f.reopened.Selector.Identity.Generation = 3 },
		"other-argv": func(f *reviewedFakePorts) {
			f.reopened.Selector.Launch.Argv = []string{"rm", "-rf"}
		},
	}
	for name, substitute := range cases {
		fake := &reviewedFakePorts{reopened: ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed}}
		substitute(fake)
		if _, err := fake.ports().Open(ctx, sel); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("%s: reopened substitute accepted: %v", name, err)
		}
	}
	fake := &reviewedFakePorts{reopened: ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed}}
	opened, err := fake.ports().Open(ctx, sel)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	before := fake.calls
	prior := ReviewedPlacement{Generation: sel.Identity.Generation + 1, Grant: "grant"}
	if err := fake.ports().Resume(ctx, opened, prior); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("prior placement of another generation accepted: %v", err)
	}
	if fake.calls != before {
		t.Fatal("generation mismatch reached the store comparison")
	}
	if err := fake.ports().Commit(ctx, opened, ReviewedImported{}); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("empty receipt accepted: %v", err)
	}
}

// reviewedReclaimSelector checks that a reclaim reaches VerifyReclaim with the reopened selector, so the durable check compares
// the placement against that selector's own occurrence, and that a placement of another generation never reaches the callback.
func reviewedReclaimSelector(t *testing.T) {
	sel := reviewedSelector()
	ctx := context.Background()
	fake := &reviewedFakePorts{reopened: ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed}}
	ports := fake.ports()
	var got ReviewedSelector
	reclaims := 0
	ports.VerifyReclaim = func(_ context.Context, s ReviewedSelector, _ ReviewedPlacement) error {
		reclaims++
		got = s
		return nil
	}
	opened, err := ports.Open(ctx, sel)
	if err != nil {
		t.Fatal(err)
	}
	placement := ReviewedPlacement{
		Generation: sel.Identity.Generation,
		Grant:      "grant",
		Host:       "host",
		Attempt:    "attempt",
	}
	if err = ports.Reclaim(ctx, opened, placement); err != nil {
		t.Fatalf("reclaim of the reopened occurrence: %v", err)
	}
	if !got.authorized() || !reflect.DeepEqual(got.Identity, sel.Identity) {
		t.Fatalf("reclaim verified selector %+v, want the reopened occurrence", got.Identity)
	}
	other := placement
	other.Generation++
	if err = ports.Reclaim(ctx, opened, other); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("reclaim of another generation: %v, want ErrReviewedSubstitution", err)
	}
	if reclaims != 1 {
		t.Fatalf("verify reclaim ran %d times, want once", reclaims)
	}
}
