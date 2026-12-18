package project_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A fulfillment receives the combined candidate of every Change in its delivery. The local Change is the one whose
// candidate it is, and each other Change in the same repository contributes its own changes from its base.
const (
	mainRef        = "refs/heads/main"
	localChange    = "journey-change-a"
	peerChange     = "journey-change-b"
	externalChange = "journey-change-c"
	notesFile      = "NOTES.md"
	notes          = "Greets the world.\n"
	// orderedDelivery is the config input that measures the delivery exactly as orreryd ordered it.
	orderedDelivery = "ordered delivery"
)

// contributions commits a peer Change branched from the base, which adds notesFile, and the combined candidate: the
// writer's fix merged with the peer.
func (p proofWorld) contributions(t *testing.T) (peer, combined string) {
	t.Helper()
	p.must(t, p.repo, "git", "checkout", "-q", "-b", "peer", p.base)
	writeFiles(t, p.repo, map[string]string{notesFile: notes})
	peer = p.commit(t, p.repo, "peer notes")
	p.must(t, p.repo, "git", "checkout", "-q", "-b", "combined", p.fixed)
	p.must(t, p.repo, "git", "merge", "-q", "--no-edit", "peer")
	combined = p.must(t, p.repo, "git", "rev-parse", "HEAD")
	p.must(t, p.repo, "git", "checkout", "-q", "main")
	return peer, combined
}

// delivery is the delivery of a fulfillment at combined: the local Change and the peer, both based on the base.
func (p proofWorld) delivery(peer, combined string) []proof.DeliveryMember {
	return []proof.DeliveryMember{
		{Change: localChange, Repository: p.repo, TargetRef: mainRef, Base: p.base, Candidate: combined},
		{Change: peerChange, Repository: p.repo, TargetRef: mainRef, Base: p.base, Candidate: peer},
	}
}

// contribution is the digest Orrery's proof reporters give a peer's contribution: each path it changed from its base,
// quoted, with its Git mode and the SHA-256 of its bytes, one line each in path order.
func contribution(files map[string]string) string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(h, "%q %s %s\n", name, "100644", sha256Hex(files[name]))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func inputsNamed(inputs []*v1.ProofRecord_Input, names ...string) []*v1.ProofRecord_Input {
	var out []*v1.ProofRecord_Input
	for _, in := range inputs {
		if slices.Contains(names, in.GetName()) {
			out = append(out, in)
		}
	}
	return out
}

// requireDelivery requires m to measure delivery as a fulfillment at its local Change: the peer's contribution as
// the checkout holds it, no other Change as a source, and the ordered delivery itself.
func requireDelivery(t *testing.T, m *v1.ProofRecord_Manifest, delivery []proof.DeliveryMember, peer string) {
	t.Helper()
	sources := inputsNamed(m.Sources, localChange, peerChange, externalChange)
	if len(sources) != 1 || sources[0].Name != peerChange || sources[0].Identity != peer ||
		sources[0].Sha256 != contribution(map[string]string{notesFile: notes}) ||
		sources[0].State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("delivery sources %v, want only %s measuring %s", sources, peerChange, notesFile)
	}
	data, err := json.Marshal(delivery)
	if err != nil {
		t.Fatal(err)
	}
	if ordered := inputsNamed(m.Config, orderedDelivery); len(ordered) != 1 || ordered[0].Identity != sha256Hex(data) {
		t.Errorf("config %v does not measure the ordered delivery", ordered)
	}
}

// The named Go recipe proves the combined candidate of a delivery, measuring each contribution it receives.
func TestDeliveryDiscoveryMeasuresEachContribution(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	peer, combined := p.contributions(t)
	elsewhere, elsewhereHead := p.checkout(t, map[string]string{notesFile: "Elsewhere.\n"})
	delivery := p.delivery(peer, combined)
	delivery = append(delivery, proof.DeliveryMember{
		Change: externalChange, Repository: elsewhere, TargetRef: mainRef, Base: elsewhereHead,
		Candidate: elsewhereHead,
	})
	req := p.request(t, combined)
	req.Delivery, req.LocalChange = delivery, localChange
	_, run := p.discover(t, req, p.c.env)
	// A Change in another repository contributes nothing to this checkout, so only its place in the order is measured.
	requireDelivery(t, run.Manifest, delivery, peer)
	_, _, witness := p.c.named(t)
	obs, _ := p.execute(t, run, p.c.env)
	if m := member(obs, witness.Member); m == nil || m.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("member %s on the combined candidate reported %+v, want success", witness.Member, m)
	}
}

// Command claims at a fulfillment run on the combined candidate and measure the same delivery.
func TestClaimsAtFulfillmentMeasureTheDelivery(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	peer, combined := p.contributions(t)
	c := claim("claim", namedTest)
	req := p.claimRequest(t, combined, "claim", []proof.RecipeClaim{c}, nil)
	req.Delivery, req.LocalChange = p.delivery(peer, combined), localChange
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	if gaps := run.Manifest.Coverage.Gaps; len(gaps) != 0 {
		t.Errorf("discovery left unmeasured inputs: %q", gaps)
	}
	requireDelivery(t, run.Manifest, req.Delivery, peer)
	obs, dir := p.observe(t, recipe, run, p.c.env, nil)
	m := member(obs, acceptedClaim)
	if m == nil || m.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("member %s on the combined candidate reported %+v, want success", acceptedClaim, m)
	}
	if report, _ := claimReport(t, dir, m); !c.Structured.SolutionReport(report) {
		t.Errorf("report does not establish %s passing:\n%s", namedTest, report)
	}
}

// The reporter refuses a delivery whose membership it cannot measure faithfully.
func TestDeliveryRefusesMembershipItCannotMeasure(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _, _ := p.c.named(t)
	peer, combined := p.contributions(t)
	p.must(t, p.repo, "git", "checkout", "-q", "-b", "substitute", p.base)
	writeFiles(t, p.repo, map[string]string{notesFile: "Greets someone else.\n"})
	substitute := p.commit(t, p.repo, "substituted notes")
	p.must(t, p.repo, "git", "checkout", "-q", "main")
	for _, c := range []struct {
		name   string
		local  string
		change func([]proof.DeliveryMember)
	}{
		{"a contribution the candidate does not hold", localChange, func(d []proof.DeliveryMember) {
			d[1].Candidate = substitute
		}},
		{"no local member", "journey-change-missing", func([]proof.DeliveryMember) {}},
		{"a local member at another candidate", localChange, func(d []proof.DeliveryMember) {
			d[0].Candidate = p.fixed
		}},
		{"a Change named like a checkout path", localChange, func(d []proof.DeliveryMember) {
			d[1].Change = "greeting.go"
		}},
		{"a repeated Change", localChange, func(d []proof.DeliveryMember) { d[1].Change = localChange }},
	} {
		req := p.request(t, combined)
		req.Delivery, req.LocalChange = p.delivery(peer, combined), c.local
		c.change(req.Delivery)
		if _, err := p.exchange(t, p.repo, req, p.c.env, recipe.Discovery[0].Argv); !exited(err) {
			t.Errorf("%s: want a non-zero exit, got %v", c.name, err)
		}
	}
}
