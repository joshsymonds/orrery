package delivery

import (
	"os"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func pendingRevocation(t *testing.T) (*captureFixture, *state, string) {
	t.Helper()
	f := newCaptureFixture(t)
	s := f.state(t)
	policy := &v1.SchedulingPolicy{Hosts: []*v1.HostGrant{{Host: "worker"}}}
	if err := f.configure(t.Context(), s, &v1.ProjectRecipe{Activate: hostTools, Scheduling: policy}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	key := sourceKey(s.Environment)
	if _, err := (grants{f.Controller}).host(key, "worker"); err != nil {
		t.Fatal(err)
	}
	version := s.Environment.Version
	if err := f.configure(t.Context(), s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if s.Environment.Version != version {
		t.Fatal("revocation changed input version")
	}
	return f, s, key
}

func TestPolicyPublicationFailure(t *testing.T) {
	f, s, key := pendingRevocation(t)
	// Block staging before grant withdrawal even when the process can bypass permissions.
	journal := profilePath(f.root, publicationPrefix+key)
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err == nil {
		t.Error("acknowledged revocation despite failed publication")
	}
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	if f.state(t).Environment.Recipe.Scheduling == nil {
		t.Fatal("committed revocation without fencing the previous grant")
	}
	if _, err := (grants{f.Controller}).host(key, "worker"); err != nil {
		t.Fatal("lost previous grant before commit", err)
	}
}

func TestPolicyPublicationRestart(t *testing.T) {
	f, s, key := pendingRevocation(t)
	ctx := t.Context()
	data, err := marshalSnapshot(s.record)
	if err != nil {
		t.Fatal(err)
	}
	row := store.DeliveryRecord{ID: s.id, Version: s.version + 1, Data: data}
	if err = f.stageSource(ctx, s, row, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = (grants{f.Controller}).host(key, "worker"); err == nil {
		t.Fatal("old grant usable during commit")
	}
	restart := func() *Controller {
		c := f.restarted()
		c.Start(ctx)
		c.Stop()
		c.Wait()
		return c
	}
	c := restart()
	if _, err = (grants{c}).host(key, "worker"); err != nil {
		t.Fatal("failed to roll back interrupted approval", err)
	}

	if err = c.stageSource(ctx, s, row, nil); err != nil {
		t.Fatal(err)
	}
	if err = f.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = (grants{c}).host(key, "worker"); err == nil {
		t.Fatal("committed revocation left old grant usable")
	}
	c = restart()
	var env v1.ProjectEnvironment
	if err = readPrivate(profilePath(c.root, key), &env); err != nil || !proto.Equal(&env, s.Environment) {
		t.Fatalf("interrupted revocation recovered as %v: %v", &env, err)
	}
	if _, err = (grants{c}).host(key, "worker"); err == nil {
		t.Fatal("restart restored revoked grant")
	}
}

func TestPolicyPublicationReplay(t *testing.T) {
	f, s, key := pendingRevocation(t)
	ctx := t.Context()
	m := environmentControl(&v1.ProjectRecipe{Activate: hostTools})
	m.DesignId, m.OperationId, m.Generation = s.id, "revoke", s.Generation
	fp, err := fingerprint(owner, m)
	if err != nil {
		t.Fatal(err)
	}
	out := &v1.ControlResponse{Version: s.version + 1}
	response, err := encodeReceipt(out)
	if err != nil {
		t.Fatal(err)
	}
	s.operation = m.OperationId
	s.record.Operations[s.operation] = &v1.OperationReceipt{Fingerprint: fp, Response: response}
	history, err := s.newHistory()
	if err != nil {
		t.Fatal(err)
	}
	data, err := marshalSnapshot(s.record)
	if err != nil {
		t.Fatal(err)
	}
	row := store.DeliveryRecord{ID: s.id, Version: out.Version, Data: data}
	if err = f.stageSource(ctx, s, row, history); err != nil {
		t.Fatal(err)
	}
	if err = f.db.SaveDeliveryVersion(ctx, row, history, nil); err != nil {
		t.Fatal(err)
	}
	// Block the final rename after the database accepted the operation.
	path := profilePath(f.root, key)
	if err = os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = f.publishSource(ctx, s); err == nil {
		t.Fatal("failed publication reported success")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = (grants{f.Controller}).host(key, "worker"); err == nil {
		t.Fatal("failed publication left a stale grant")
	}
	// A later reconciliation replaced the snapshot before the owner retried.
	if err = f.save(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	answer := new(v1.ControlResponse)
	err = f.write(ctx, owner, m, answer, func(*state) error {
		t.Fatal("reapplied completed operation")
		return nil
	})
	if err != nil || !proto.Equal(out, answer) {
		t.Fatalf("replay: %v, %v", answer, err)
	}
	policy, err := f.policyOf(key)
	if err != nil || policy != nil {
		t.Fatalf("replayed policy: %v, %v", policy, err)
	}
}
