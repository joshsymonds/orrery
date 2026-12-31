package delivery

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

func TestRepositoryClosedOrigin(t *testing.T) {
	y := newYard(t)
	y.write(projectFile, projectTOML)
	y.agree()
	ctx := t.Context()
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "talk", Host: y.host, Dir: y.repo, Kind: store.KindEngine}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	s := y.state("past")
	a := &v1.AgreeRequest{Base: y.base, DesignId: s.id}
	if err := y.selectCheckout(ctx, s, "talk", a); err != nil {
		t.Fatal(err)
	}
	s.Generation = 1
	s.Agreements = []*v1.AgreeRequest{a}
	s.Delivered = &v1.Fulfillment{Explanation: "done"}
	if err := y.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	const words = "Deliver future Designs to west"
	y.chat("defaults", words, "[]", shipEdit("defaults", "", words, `{"mandate":true,"destinations":["west"]}`))
	y.Controller = y.restarted()
	d, err := y.directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := d.addAddress(localProject(y.repo))
	if p.repository != a.Repository || len(p.designs) != 0 {
		t.Fatal(p)
	}
	status, _, err := y.repositoryTurn(ctx, p, "status", "Defaults?", "[]")
	if err != nil || !strings.Contains(status, "west") || strings.Contains(status, "Design past") {
		t.Error(status, err)
	}
	const revoke = "Revoke project delivery"
	y.ShipperChat = chatScript(func(string) string { return shipEdit("defaults", "", revoke, `{"revoked":true}`) })
	reply, _, err := y.repositoryTurn(ctx, p, "revoke", revoke, "[]")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := y.submissionDefaults(ctx, a.Repository, s.Checkout)
	if err != nil || !policy.Revoked || policy.Mandate {
		t.Fatal(reply, policy, err)
	}
}

func TestRepositoryAssuranceSnapshot(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	inspection := readOnce(ctx)
	first := &lane{ShippingLane: &v1.ShippingLane{Repository: y.repo}}
	if _, err := y.designs(inspection, first); err != nil || first.defaults.Revoked {
		t.Fatal(err)
	}
	const words = "Revoke project delivery"
	y.chat("revoke", words, "[]", shipEdit("defaults", "", words, `{"revoked":true}`))
	second := &lane{ShippingLane: &v1.ShippingLane{Repository: y.repo}}
	if _, err := y.designs(inspection, second); err != nil || second.defaults.Revoked {
		t.Error(second.defaults, err)
	}
	if p, err := y.submissionDefaults(inspection, y.repo, nil); err != nil || p.Revoked {
		t.Error(p, err)
	}
	if p, err := y.submissionDefaults(readOnce(ctx), y.repo, nil); err != nil || !p.Revoked {
		t.Fatal(p, err)
	}
}
