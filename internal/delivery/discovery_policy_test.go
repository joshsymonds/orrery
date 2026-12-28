package delivery

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDiscoveryPolicyConcurrentApproval(t *testing.T) {
	t.Run("published", func(t *testing.T) { discoveryAfterApproval(t, false) })
	t.Run("interrupted", func(t *testing.T) { discoveryAfterApproval(t, true) })
}

func discoveryAfterApproval(t *testing.T, interrupted bool) {
	t.Helper()
	f := newCaptureFixture(t)
	ctx := t.Context()
	discovered := f.state(t)
	f.discover(ctx, discovered)
	approved, err := f.load(ctx, "another")
	if err != nil {
		t.Fatal(err)
	}
	approved.Generation, approved.Execution = 1, active
	approved.Agreements = []*v1.AgreeRequest{{DesignId: approved.id, Repository: f.repo, Base: f.base}}
	policy := &v1.SchedulingPolicy{Hosts: []*v1.HostGrant{{Host: "worker"}}}
	if err := f.configure(ctx, approved, &v1.ProjectRecipe{Activate: hostTools, Scheduling: policy}, ""); err != nil {
		t.Fatal(err)
	}
	if interrupted {
		// Stop between the database commit and publishing the source file.
		data, err := marshalSnapshot(approved.record)
		if err != nil {
			t.Fatal(err)
		}
		row := store.DeliveryRecord{ID: approved.id, Version: approved.version + 1, Data: data}
		if err := f.stageSource(ctx, approved, row, nil); err != nil {
			t.Fatal(err)
		}
		if err := f.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
			t.Fatal(err)
		}
	} else if err := f.save(ctx, approved); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, discovered); err != nil {
		t.Fatal(err)
	}
	key := sourceKey(approved.Environment)
	if got, err := f.policyOf(key); err != nil || !proto.Equal(got, policy) {
		t.Errorf("discovery replaced approved policy with %v, %v", got, err)
	}
	if got := f.state(t).Environment; !proto.Equal(got, approved.Environment) {
		t.Errorf("discovery saved stale profile %v, want %v", got, approved.Environment)
	}
}
