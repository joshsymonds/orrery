package delivery

import (
	"fmt"
	"os"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Exercise both conversations together. An owner can approve just a concrete
// destination before the first Design, without giving it a second name.
func TestRepositoryPublicationStart(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.write(projectFile, projectTOML)
	y.agree()
	const words = "Deliver future work to service:app and exclude service:other"
	const terms = `{"mandate":true,"destinations":["service:app"],"exclusions":["service:other"]}`
	reply, _ := y.chat("terms", words, "[]", shipEdit("defaults", "", words, terms))
	y.Controller = y.restarted()
	start := func(id string) *v1.DesignReceipt {
		t.Helper()
		m := y.publicationProposal()
		m.DesignId, m.OperationId, m.Repository = id, "start-"+id, "."
		m.OwnerInstruction = "Start " + id + " with the project defaults."
		m.Publication, m.Audience = unstated, ""
		y.ownerDecision(m)
		receipt, err := y.recordDecision(m)
		if err != nil {
			t.Fatalf("START %s after %q: %v", id, reply, err)
		}
		return receipt
	}
	r := start("first")
	if r.Mandate != "first/start-first" || r.Audience != "service:app" ||
		!slices.Equal(r.DeliveryBounds.GetDestinations(), []string{"service:app"}) ||
		!slices.Equal(r.DeliveryBounds.GetExclusions(), []string{"service:other"}) ||
		r.DeliveryBounds.Provenance == "" {
		t.Fatal("first agreement omitted project terms", r)
	}
	clone := y.target("clone")
	y.git("clone", "-q", y.repo, clone)
	if err := os.Rename(y.repo, y.target("previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, y.repo); err != nil {
		t.Fatal(err)
	}
	if r = start("replacement"); r.Publication != acceptanceOnly || r.Mandate != "" || r.DeliveryBounds != nil {
		t.Fatal("replacement inherited previous project terms", r)
	}
}

func TestRepositoryRevocationBeforeDispatch(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	rev := y.commit(y.base, map[string]string{"notes": "accepted"})
	y.edit("list", func(s *state) { y.proposeSource(s, "list", rev) })
	y.acceptSource("list")
	y.settle()
	y.admitService("list")
	marker := y.target("published")
	y.deliveryStep("list", "queued", fmt.Sprintf(`{"capture":{"argv":["touch",%q],"async":true}}`, marker))
	const words = "Revoke delivery for this repository"
	reply, _ := y.chat("stop", words, "[]", shipEdit("defaults", "", words, `{"revoked":true}`))
	y.Controller = y.restarted()
	y.settle()
	a := y.state("list").attempt("queued")
	if a.Ended == 0 || a.Status.Phase == passed {
		t.Fatal(reply, a)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("published after revocation", err)
	}
}
