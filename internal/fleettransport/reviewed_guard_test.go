package fleettransport

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedRigBuilder wraps the rig's manifest builder and attaches exactly the
// descriptor the test chooses. A nil descriptor models a builder that drops it.
type reviewedRigBuilder struct {
	r      *controllerRig
	attach func(Execution) *wire.ReviewedExchange
}

func (b reviewedRigBuilder) Build(ctx context.Context, in Execution, access Access) (Plan, Blobs, error) {
	plan, blobs, err := b.r.Build(ctx, in, access)
	if err != nil {
		return Plan{}, nil, err
	}
	if descriptor := b.attach(in); descriptor != nil {
		plan.Manifest.Reviewed = proto.CloneOf(descriptor)
	}
	digest, err := ManifestSHA256(plan.Manifest)
	if err != nil {
		return Plan{}, nil, err
	}
	return Plan{Manifest: plan.Manifest, Fence: controllerFence(in.Grant, digest)}, blobs, nil
}

// honestDescriptor is what an independent builder derives from the approved binding.
func honestDescriptor(in Execution) *wire.ReviewedExchange {
	if in.Reviewed == nil {
		return nil
	}
	exchange, _, err := in.Reviewed.Encoded()
	if err != nil {
		return nil
	}
	return exchange
}

// reviewedFixture approves exactly the rig's request, attempt and tool.
func reviewedFixture(t *testing.T, r *controllerRig) *ReviewedBinding {
	t.Helper()
	b := reviewedBinding()
	// Only the grant fields are assigned: the canonical private Recipe stays.
	b.Request.RequestID = r.exec.Grant.Request.GetRequestId()
	b.Request.AttemptID = r.exec.Grant.Attempt.GetRecordId()
	b.Request.Message = proto.CloneOf(r.exec.Grant.Request)
	b.Tool = ReviewedTool{
		Entry:         r.access.Policy.Tool.Entry,
		LockSHA256:    r.access.Policy.Tool.LockSHA256,
		ClosureSHA256: r.access.Policy.Tool.ClosureSHA256,
	}
	return b
}

// mutatedRecipe is a valid canonical recipe that differs from reviewedRecipe in
// one destination path, so it changes the transfer commitment.
func mutatedRecipe() []byte {
	return []byte(`{"version":1,"root":"reviewed-other","artifacts":"outputs","pin":{"repository":"repo"}}`)
}

func reviewedRigFor(t *testing.T, binding *ReviewedBinding, permission *ReviewedPermission,
	attach func(Execution) *wire.ReviewedExchange,
) *controllerRig {
	t.Helper()
	r := newControllerRig(t)
	r.exec.Reviewed = binding
	r.access.Reviewed = permission
	r.cfg.Builder = reviewedRigBuilder{r: r, attach: attach}
	r.restart()
	return r
}

func TestFleetR10_ReviewedExecutionGate(t *testing.T) {
	t.Run("ordinary-unchanged", func(t *testing.T) {
		r := reviewedRigFor(t, nil, nil, honestDescriptor)
		if _, err := r.Execute(t.Context(), r.exec); err != nil || r.launches != 1 {
			t.Fatalf("ordinary work refused: err=%v launches=%d", err, r.launches)
		}
	})
	t.Run("exact-reviewed-proceeds", func(t *testing.T) {
		probe := newControllerRig(t)
		b := reviewedFixture(t, probe)
		permission := reviewedPermissionOf(t, b)
		r := reviewedRigFor(t, b, &permission, honestDescriptor)
		if _, err := r.Execute(t.Context(), r.exec); err != nil || r.launches != 1 {
			t.Fatalf("exact reviewed work refused: err=%v launches=%d", err, r.launches)
		}
	})
	refused := map[string]func(t *testing.T) *controllerRig{
		"binding-without-permission": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			return reviewedRigFor(t, reviewedFixture(t, probe), nil, honestDescriptor)
		},
		"permission-without-binding": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			permission := reviewedPermissionOf(t, reviewedFixture(t, probe))
			return reviewedRigFor(t, nil, &permission, honestDescriptor)
		},
		"dropped-descriptor": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			b := reviewedFixture(t, probe)
			permission := reviewedPermissionOf(t, b)
			return reviewedRigFor(t, b, &permission, func(Execution) *wire.ReviewedExchange { return nil })
		},
		"injected-descriptor": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			return reviewedRigFor(t, nil, nil, func(Execution) *wire.ReviewedExchange {
				b := reviewedFixture(t, probe)
				exchange, _, err := b.Encoded()
				if err != nil {
					t.Fatal(err)
				}
				return exchange
			})
		},
		"descriptor-of-other-outputs": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			b := reviewedFixture(t, probe)
			permission := reviewedPermissionOf(t, b)
			return reviewedRigFor(t, b, &permission, func(_ Execution) *wire.ReviewedExchange {
				other := reviewedFixture(t, probe)
				other.Outputs[0].Path = "out/other.xml"
				exchange, _, err := other.Encoded()
				if err != nil {
					t.Fatal(err)
				}
				return exchange
			})
		},
		"recipe-mutated-binding": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			permission := reviewedPermissionOf(t, reviewedFixture(t, probe))
			mutated := reviewedFixture(t, probe)
			mutated.Request.Recipe = mutatedRecipe()
			return reviewedRigFor(t, mutated, &permission, honestDescriptor)
		},
		"recipe-mutated-descriptor": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			b := reviewedFixture(t, probe)
			permission := reviewedPermissionOf(t, b)
			return reviewedRigFor(t, b, &permission, func(Execution) *wire.ReviewedExchange {
				mutated := reviewedFixture(t, probe)
				mutated.Request.Recipe = mutatedRecipe()
				exchange, _, err := mutated.Encoded()
				if err != nil {
					t.Fatal(err)
				}
				return exchange
			})
		},
		"permission-for-other-proof": func(t *testing.T) *controllerRig {
			t.Helper()
			probe := newControllerRig(t)
			b := reviewedFixture(t, probe)
			permission := reviewedPermissionOf(t, b)
			permission.Proof++
			return reviewedRigFor(t, b, &permission, honestDescriptor)
		},
	}
	for name, build := range refused {
		t.Run(name, func(t *testing.T) {
			r := build(t)
			if _, err := r.Execute(t.Context(), r.exec); err == nil || r.connects != 0 || r.launches != 0 {
				t.Fatalf("reviewed gate let work start: err=%v connects=%d launches=%d", err, r.connects, r.launches)
			}
		})
	}
}

func TestFleetR10_ReviewedAttestation(t *testing.T) {
	b := reviewedBinding()
	exchange, _, err := b.Encoded()
	if err != nil {
		t.Fatal(err)
	}
	permission := reviewedPermissionOf(t, b)
	reviewed := reviewedManifest(exchange)
	ordinary := &wire.Manifest{Pins: reviewed.Pins, Argv: reviewed.Argv, Tree: "."}

	if err := attestReviewed(ordinary, nil); err != nil {
		t.Fatalf("ordinary work refused: %v", err)
	}
	if err := attestReviewed(reviewed, &permission); err != nil {
		t.Fatalf("matching authority refused: %v", err)
	}
	if err := attestReviewed(reviewed, nil); err == nil {
		t.Fatal("reviewed descriptor attested without permission")
	}
	if err := attestReviewed(ordinary, &permission); err == nil {
		t.Fatal("permission for reviewed work accepted a dropped descriptor")
	}
	other := permission
	other.Transfer = exchange.GetSource().GetSha256()
	if err := attestReviewed(reviewed, &other); err == nil {
		t.Fatal("permission for another transfer attested the descriptor")
	}
	tampered := proto.CloneOf(exchange)
	tampered.Outputs[0].Path = "out/other.xml"
	if err := attestReviewed(reviewedManifest(tampered), &permission); err == nil {
		t.Fatal("tampered descriptor attested with an unchanged commitment")
	}
}
