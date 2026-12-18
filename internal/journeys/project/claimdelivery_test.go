package project_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/project"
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
	requireOrdered(t, m, delivery)
}

// requireOrdered requires m to measure the ordered delivery vector as a config input.
func requireOrdered(t *testing.T, m *v1.ProofRecord_Manifest, delivery []proof.DeliveryMember) {
	t.Helper()
	data, err := json.Marshal(delivery)
	if err != nil {
		t.Fatal(err)
	}
	if ordered := inputsNamed(m.Config, orderedDelivery); len(ordered) != 1 || ordered[0].Identity != sha256Hex(data) {
		t.Errorf("config %v does not measure the ordered delivery", ordered)
	}
}

// In a same-repository sequence the earlier Change releases the writer's fix and the later Change, based on that
// release, adds notesFile on the same target.
const (
	earlierChange = localChange
	laterChange   = peerChange
)

// branch commits files on a new branch from commit from and returns the commit; nil files commit nothing.
func (p proofWorld) branch(t *testing.T, name, from string, files map[string]string, message string) string {
	t.Helper()
	p.must(t, p.repo, "git", "checkout", "-q", "-b", name, from)
	writeFiles(t, p.repo, files)
	commit := p.commit(t, p.repo, message)
	p.must(t, p.repo, "git", "checkout", "-q", "main")
	return commit
}

// sequence is the ordered delivery of the sequence: the earlier Change released at the fix, then the later Change
// released at later from the fix.
func (p proofWorld) sequence(later string) []proof.DeliveryMember {
	return []proof.DeliveryMember{
		{Change: earlierChange, Repository: p.repo, TargetRef: mainRef, Base: p.base, Candidate: p.fixed},
		{Change: laterChange, Repository: p.repo, TargetRef: mainRef, Base: p.fixed, Candidate: later},
	}
}

// The earlier release's checkout is its own candidate, the strict ancestor of the later release, so it measures
// itself and binds the later release by the ordered delivery alone, as Orrery's proof reporter does, instead of
// crediting it as a source it does not hold or measuring it under its Change name.
func TestEarlierReleaseBindsTheLaterReleaseItPrecedes(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _, witness := p.c.named(t)
	later := p.branch(t, "later", p.fixed, map[string]string{notesFile: notes}, "later notes")
	req := p.request(t, p.fixed)
	req.Delivery, req.LocalChange = p.sequence(later), earlierChange
	_, run := p.discover(t, req, p.c.env)
	m := run.Manifest
	if credited := inputsNamed(m.Sources, earlierChange, laterChange, notesFile); len(credited) != 0 {
		t.Errorf("earlier release sources %v credit the later release its checkout does not hold", credited)
	}
	if bound := inputsNamed(m.Config, earlierChange, laterChange); len(bound) != 0 {
		t.Errorf("config %v measures a Change beyond the ordered delivery", bound)
	}
	requireOrdered(t, m, req.Delivery)
	prior := p.effects(t)
	obs, dir := p.execute(t, run, p.c.env)
	p.launched(t, prior, recipe.Argv, dir)
	if got := member(obs, witness.Member); got == nil || got.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("member %s on the earlier release reported %+v, want success", witness.Member, got)
	}
}

// Each retained policy measures the checkout it was given. Even the local
// claim is bound to the later release that was present at discovery.
func TestEarlierReleaseClaimRejectsChangedDelivery(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _ := p.c.claimsDeclared(t)
	later := p.branch(t, "later", p.fixed, map[string]string{notesFile: notes}, "later notes")
	req := p.claimRequest(t, p.fixed, "claim", []proof.RecipeClaim{claim("claim", namedTest)}, nil)
	req.Delivery, req.LocalChange = p.sequence(later), earlierChange
	// Plan order need not be release order. Both bases resolve at
	// acceptance, before the first Change ships.
	req.Delivery[1].Base = p.base
	slices.Reverse(req.Delivery)
	_, run := p.choose(t, recipe, req, p.c.env, nil)
	requireOrdered(t, run.Manifest, req.Delivery)
	if len(run.Manifest.Coverage.Gaps) != 0 || len(inputsNamed(run.Manifest.Sources, laterChange)) != 0 {
		t.Fatalf("earlier claim must measure only the local release: %v", run.Manifest)
	}
	obs, _ := p.observe(t, recipe, run, p.c.env, nil)
	if member(obs, acceptedClaim).GetState() != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatal("local greeting claim did not pass")
	}
	run.Delivery[0].Candidate = p.branch(t, "another", p.fixed,
		map[string]string{notesFile: notes}, "different release with identical files")
	if _, err := p.exchange(t, p.repo, run, p.c.env, recipe.Argv); !exited(err) {
		t.Fatalf("executed after later release changed: %v", err)
	}
}

// A fresh measurement at the later release holds the earlier release and credits it as a source, as any held peer.
func TestLaterReleaseMeasuresTheEarlierRelease(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	later := p.branch(t, "later", p.fixed, map[string]string{notesFile: notes}, "later notes")
	req := p.request(t, later)
	req.Delivery, req.LocalChange = p.sequence(later), laterChange
	_, run := p.discover(t, req, p.c.env)
	m := run.Manifest
	sources := inputsNamed(m.Sources, earlierChange, laterChange)
	if len(sources) != 1 || sources[0].Name != earlierChange || sources[0].Identity != p.fixed ||
		sources[0].Sha256 != contribution(map[string]string{"greeting.go": project.Fixed}) ||
		sources[0].State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Errorf("later release sources %v, want only %s measuring greeting.go", sources, earlierChange)
	}
	if bound := inputsNamed(m.Config, earlierChange, laterChange); len(bound) != 0 {
		t.Errorf("config %v binds a Change the later release measures or is", bound)
	}
	requireOrdered(t, m, req.Delivery)
}

// The earlier release binds only a nonempty later release on its target that Git shows descends from its exact
// candidate in this repository.
func TestEarlierReleaseRefusesALaterReleaseItCannotMeasure(t *testing.T) {
	t.Parallel()
	p := newProofWorld(t)
	recipe, _, _ := p.c.named(t)
	later := p.branch(t, "later", p.fixed, map[string]string{notesFile: notes}, "later notes")
	sibling := p.branch(t, "sibling", p.base, map[string]string{notesFile: notes}, "sibling notes")
	// The same trees as the fix and the later release, on a history without the earlier candidate.
	rewritten := p.branch(t, "rewritten", p.base, map[string]string{"greeting.go": project.Fixed}, "rewritten fix")
	rewrittenLater := p.branch(t, "rewritten-later", rewritten, map[string]string{notesFile: notes}, "later notes")
	empty := p.branch(t, "empty", p.fixed, nil, "later release changing nothing")
	// A later release adding a symlink, which is not a regular file.
	p.must(t, p.repo, "git", "checkout", "-q", "-b", "symlinked", p.fixed)
	if err := os.Symlink(notesFile, filepath.Join(p.repo, "LINK.md")); err != nil {
		t.Fatal(err)
	}
	symlinked := p.commit(t, p.repo, "later link")
	p.must(t, p.repo, "git", "checkout", "-q", "main")
	for _, c := range []struct {
		name   string
		change func([]proof.DeliveryMember)
	}{
		{"a sibling of the earlier release", func(d []proof.DeliveryMember) {
			d[1].Base, d[1].Candidate = p.base, sibling
		}},
		{"a substituted history holding the same trees", func(d []proof.DeliveryMember) {
			d[1].Base, d[1].Candidate = rewritten, rewrittenLater
		}},
		{"a later release on another target", func(d []proof.DeliveryMember) { d[1].TargetRef = "refs/heads/other" }},
		{"an abbreviated release", func(d []proof.DeliveryMember) { d[1].Candidate = later[:12] }},
		{"an unknown release", func(d []proof.DeliveryMember) { d[1].Candidate = "ffffffffffffffffffffffffffffffffffffffff" }},
		{"a later release with an empty delta from its base", func(d []proof.DeliveryMember) {
			d[1].Candidate = empty
		}},
		{"a later release changing nothing from the earlier release", func(d []proof.DeliveryMember) {
			d[1].Base, d[1].Candidate = p.base, empty
		}},
		{"a later release adding a symlink", func(d []proof.DeliveryMember) {
			d[1].Candidate = symlinked
		}},
	} {
		req := p.request(t, p.fixed)
		req.Delivery, req.LocalChange = p.sequence(later), earlierChange
		c.change(req.Delivery)
		if _, err := p.exchange(t, p.repo, req, p.c.env, recipe.Discovery[0].Argv); !exited(err) {
			t.Errorf("%s: want a non-zero exit, got %v", c.name, err)
		}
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
