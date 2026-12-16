package fleettransport

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// originBuilder is the real controller builder over a counting snapshot port,
// so tests can prove which refusals happen before any source object is read.
func originBuilder(snaps fleet.Snapshotter) SourceBuilder[Blobs] {
	return NewBuilder(SourceConfig{Binder: fleet.LocalBinder{}, Snapshots: snaps})
}

func TestFleetR9_ReviewedOrigin(t *testing.T) {
	t.Run("candidate-and-comparison-agree-with-build", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		snaps := &countingSnapshots{}
		derived, err := originBuilder(snaps).ReviewedSource(t.Context(), fx.execution, fx.access, fx.head)
		sourceOK(t, err)
		if derived.Revision != fx.head {
			t.Fatalf("candidate revision %s, want %s", derived.Revision, fx.head)
		}
		want := approvedSourceBinding(t, fx, ordinary).Source
		if !reflect.DeepEqual(derived.Files, want.Files) {
			t.Fatal("derived candidate list differs from the ordinary build's authenticated tree")
		}
		if snaps.reads == 0 {
			t.Fatal("derivation read no source snapshot")
		}

		base, err := originBuilder(&countingSnapshots{}).ReviewedSource(t.Context(), fx.execution, fx.access, fx.base)
		sourceOK(t, err)
		if base.Revision != fx.base {
			t.Fatalf("comparison revision %s, want %s", base.Revision, fx.base)
		}
		if !reflect.DeepEqual(base.Files, comparisonBinding(t, fx, ordinary).Source.Files) {
			t.Fatal("derived comparison list differs from the ordinary build's authenticated base")
		}
	})

	t.Run("derived-source-attaches-to-build", func(t *testing.T) {
		for _, revision := range []string{"candidate", "comparison"} {
			t.Run(revision, func(t *testing.T) {
				fx, ordinary := comparisonFixture(t)
				want := fx.head
				if revision == "comparison" {
					want = fx.base
				}
				derived, err := originBuilder(
					&countingSnapshots{},
				).ReviewedSource(t.Context(), fx.execution, fx.access, want)
				sourceOK(t, err)
				binding := approvedSourceBinding(t, fx, ordinary)
				binding.Source = derived
				approved := withApproval(t, fx, binding)
				plan, _, err := sourceTestBuilder().Build(t.Context(), approved.execution, approved.access)
				sourceOK(t, err)
				exchange, _, err := binding.Encoded()
				sourceOK(t, err)
				if !proto.Equal(plan.Manifest.GetReviewed(), exchange) {
					t.Fatal("build did not attach the descriptor of the derived source")
				}
			})
		}
	})

	t.Run("unlisted-revision-reads-nothing", func(t *testing.T) {
		fx, _ := comparisonFixture(t)
		for _, revision := range []string{fx.middle, fx.history, "", fx.head[:39]} {
			snaps := &countingSnapshots{}
			if _, err := originBuilder(
				snaps,
			).ReviewedSource(t.Context(), fx.execution, fx.access, revision); !errors.Is(
				err,
				errSource,
			) {
				t.Fatalf("revision %q error %v, want refusal", revision, err)
			}
			if snaps.reads != 0 {
				t.Fatalf("revision %q read %d snapshots before refusal", revision, snaps.reads)
			}
		}
	})

	t.Run("reviewed-work-without-permission-reads-nothing", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		exec := fx.execution
		exec.Reviewed = comparisonBinding(t, fx, ordinary)
		snaps := &countingSnapshots{}
		if _, err := originBuilder(
			snaps,
		).ReviewedSource(t.Context(), exec, fx.access, fx.head); !errors.Is(
			err,
			ErrReviewedPermission,
		) {
			t.Fatalf("error %v, want reviewed permission refusal", err)
		}
		if snaps.reads != 0 {
			t.Fatalf("read %d snapshots before the permission was checked", snaps.reads)
		}
	})

	t.Run("stale-binding-reads-nothing", func(t *testing.T) {
		fx, _ := comparisonFixture(t)
		exec := fx.execution
		exec.Binding.Argv = []string{"changed", "argv"}
		snaps := &countingSnapshots{}
		if _, err := originBuilder(
			snaps,
		).ReviewedSource(t.Context(), exec, fx.access, fx.head); !errors.Is(
			err,
			errSource,
		) {
			t.Fatalf("error %v, want stale grant refusal", err)
		}
		if snaps.reads != 0 {
			t.Fatalf("read %d snapshots for a stale grant", snaps.reads)
		}
	})

	t.Run("route-mismatch-reads-nothing", func(t *testing.T) {
		fx, _ := comparisonFixture(t)
		exec := fx.execution
		exec.Route = fleet.Route{Class: "lab", Name: "build"}
		fx.access.Candidate.Route = fleet.Route{Class: "lab", Name: "other"}
		snaps := &countingSnapshots{}
		if _, err := originBuilder(
			snaps,
		).ReviewedSource(t.Context(), exec, fx.access, fx.head); !errors.Is(
			err,
			errSource,
		) {
			t.Fatalf("error %v, want route refusal", err)
		}
		if snaps.reads != 0 {
			t.Fatalf("read %d snapshots for another route", snaps.reads)
		}
	})

	t.Run("unauthorized-selection-refused", func(t *testing.T) {
		fx, _ := comparisonFixture(t)
		fx.access.Policy.AllowSource = func(context.Context, Material) error { return errSource }
		if _, err := originBuilder(
			&countingSnapshots{},
		).ReviewedSource(t.Context(), fx.execution, fx.access, fx.head); !errors.Is(
			err,
			errSource,
		) {
			t.Fatalf("error %v, want per-object approval refusal", err)
		}
	})

	t.Run("caller-edits-are-not-disclosed", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		exec := fx.execution
		exec.Source.Edits = append(exec.Source.Edits, FileData{Path: "extra", Mode: 0o100644, Data: []byte("EXTRA")})
		derived, err := originBuilder(&countingSnapshots{}).ReviewedSource(t.Context(), exec, fx.access, fx.head)
		sourceOK(t, err)
		if !reflect.DeepEqual(derived.Files, approvedSourceBinding(t, fx, ordinary).Source.Files) {
			t.Fatal("caller-supplied edit entered the reviewed selection")
		}
	})
}
