package acceptance_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Journey 1. An accepted singleton is recognized from its records, and asking again starts nothing.
func TestJourney1AcceptedSingletonNeedsNoWork(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.accepted("alpha", p.emitter())
	unchanged := p.snapshot()

	r := p.inspect(ref(d))
	p.accept(r, true)
	check := item(r, acceptance.KindCheck)
	if check.Applicability != acceptance.Exact || check.Proof.Observation != "check/alpha-candidate/0" ||
		check.Proof.Revision != d.Candidates[0].Revision {
		t.Fatalf("check not explained by its own Observation: %+v", check)
	}
	if s := r.Subject; s.Base != p.base || s.Revision != d.Candidates[0].Revision || len(s.Sources) != 1 ||
		s.Sources[0].Generation != 1 || s.Sources[0].Environment.Version != environment || !s.Policy.Bounded ||
		s.Sources[0].Version != 7 {
		t.Fatalf("subject not pinned: %+v", s)
	}
	for _, by := range []string{"engineer", "shipper", "shipper"} {
		if got := p.request(ref(d), by); len(got.Started)+len(got.Joined) != 0 || got.Report.Key != r.Key {
			t.Fatalf("an accepted Candidate started work: %+v", got)
		}
	}
	if got, err := p.ledger.Authorize(t.Context(), p.in, ref(d), r.Key, p.base); err != nil || !got.Accepted {
		t.Fatalf("Authorize = %+v, %v", got, err)
	}
	if data, err := json.Marshal(p.ledger); err != nil || string(data) != "{}" {
		t.Fatalf("inspection left state %s, %v", data, err)
	}
	p.counts(0, 0)
	unchanged()
}

// Journey 2. Two Designs combine into a distinct Candidate that earns its own acceptance once.
func TestJourney2CombinationEarnsItsOwnAcceptance(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter())
	b := p.accepted("beta", p.change(p.base, map[string]string{"guide": "new guide\n"}))
	unchanged := p.snapshot()
	head := p.git(p.repo, "rev-parse", "HEAD")

	made := p.assemble(p.plan("batch-1", a, b))
	revision := made.Subject.Revision
	if revision == "" || revision == a.Candidates[0].Revision || revision == b.Candidates[0].Revision {
		t.Fatalf("the combination is not a distinct revision: %+v", made)
	}
	if got := made.Subject.Sources; len(got) != 2 || got[0].Ref != ref(a) || got[1].Ref != ref(b) ||
		got[1].Revision != b.Candidates[0].Revision {
		t.Fatalf("ordered provenance lost: %+v", got)
	}
	guide, err := os.ReadFile(filepath.Join(made.Plan.Directory, "guide"))
	if err != nil || string(guide) != "new guide\n" || p.git(made.Plan.Directory, "rev-parse", "HEAD") != revision {
		t.Fatalf("isolated worktree holds %q, %v", guide, err)
	}
	if p.git(p.repo, "rev-parse", "HEAD") != head || p.git(p.repo, "status", "--porcelain") != "" {
		t.Fatal("assembly touched the source checkout")
	}

	id := acceptance.Ref{Candidate: "batch-1"}
	p.accept(p.inspect(id), false)
	first := p.request(id, "shipper")
	kinds := map[acceptance.Kind]int{}
	for _, w := range first.Started {
		kinds[w.Kind]++
	}
	// Both Designs owe the same command in the same environment, so it runs once.
	if len(first.Started) != 3 || kinds[acceptance.KindCheck] != 1 || kinds[acceptance.KindInterface] != 1 ||
		kinds[acceptance.KindReview] != 1 {
		t.Fatalf("started %v", kinds)
	}
	if owed := first.Report.Subject.Obligations[0].Owed; len(owed) != 2 {
		t.Fatalf("shared obligation owed by %v", owed)
	}
	again := p.request(id, "engineer")
	if len(again.Started) != 0 || len(again.Joined) != 3 || again.Joined[0].ID != first.Started[0].ID ||
		!slices.Equal(again.Joined[0].RequestedBy, []string{"shipper", "engineer"}) {
		t.Fatalf("a duplicate request started %d and joined %+v", len(again.Started), again.Joined)
	}
	for _, w := range first.Started {
		p.perform(w)
		p.accept(p.settle(w).Report, w.ID == first.Started[2].ID)
	}
	p.counts(2, 1)
	r := p.inspect(id)
	p.accept(r, true)
	if got := p.request(id, "shipper"); len(got.Started)+len(got.Joined) != 0 {
		t.Fatalf("accepted combination started %+v", got)
	}
	if _, err = p.ledger.Authorize(t.Context(), p.in, id, r.Key, p.base); err != nil {
		t.Fatal(err)
	}
	p.accept(p.inspect(ref(a)), true)
	p.accept(p.inspect(ref(b)), true)
	unchanged()
}

// Journey 4. The base moves after approval and one source conflicts with it. Another still ships.
func TestJourney4MovedBaseAndConflict(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter())
	b := p.accepted("beta", p.change(p.base, map[string]string{"guide": "new guide\n"}))
	unchanged := p.snapshot()
	before := p.inspect(ref(a))
	p.write("emit", "#!/bin/sh\necho name=one\necho note=changed\n")
	moved := p.commit("Another publication")

	_, err := p.ledger.Authorize(t.Context(), p.in, ref(a), before.Key, moved)
	p.refused(err, acceptance.ErrStale)

	conflicted := p.plan("batch-1", b, a)
	conflicted.Base = moved
	made := p.assemble(conflicted)
	if made.Conflict == nil || made.Subject.Revision != "" || made.Conflict.Source != ref(a) ||
		!slices.Equal(made.Conflict.Paths, []string{"emit"}) {
		t.Fatalf("conflict not recorded: %+v", made)
	}
	if len(p.ledger.Corrections) != 1 {
		t.Fatalf("conflict reached %d Engineers", len(p.ledger.Corrections))
	}
	c := p.ledger.Corrections[0]
	if c.Owner != (acceptance.Owner{Design: "alpha", Change: "alpha-change"}) {
		t.Fatalf("conflict given to %+v", c.Owner)
	}
	p.reproduces(c.Causes[0].Reproducer)
	id := acceptance.Ref{Candidate: "batch-1"}
	_, err = p.ledger.Request(t.Context(), p.in, id, "shipper", p.now)
	p.refused(err, acceptance.ErrNotAccepted)

	alone := p.plan("batch-2", b)
	alone.Base, alone.Interface = moved, nil
	p.assemble(alone)
	shipped := p.finish(acceptance.Ref{Candidate: "batch-2"})
	p.accept(shipped, true)
	if _, err = p.ledger.Authorize(
		t.Context(), p.in, acceptance.Ref{Candidate: "batch-2"}, shipped.Key, moved,
	); err != nil {
		t.Fatalf("unrelated work held back: %v", err)
	}

	// The Engineer merges by hand from the commit the reproducer names.
	fixed := p.resolve(c.Causes[0].Reproducer, "#!/bin/sh\necho name=one\n")
	next := p.plan("batch-3", b, a)
	next.Base, next.Previous, next.Resolution = moved, "batch-1", fixed
	repaired := p.assemble(next)
	if repaired.Subject.Revision != fixed || p.ledger.Corrections[0].Successor != "batch-3" {
		t.Fatalf("correction not linked: %+v", p.ledger.Corrections)
	}
	corrected := acceptance.Ref{Candidate: "batch-3"}
	p.accept(p.inspect(corrected), false)
	p.checks, p.review = 0, 0
	p.accept(p.finish(corrected), true)
	p.counts(2, 1)
	unchanged()
}

func (p *project) reproduces(r acceptance.Reproducer) {
	p.t.Helper()
	dir := filepath.Join(p.root, "reproduce", r.Revision)
	if err := workspace.Checkout(p.t.Context(), r.Repository, dir, r.Revision); err != nil {
		p.t.Fatal(err)
	}
	//nolint:gosec // G204: the argv under test comes from the fixture's own ledger.
	cmd := exec.CommandContext(p.t.Context(), r.Argv[0], r.Argv[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil {
		p.t.Fatalf("%v succeeded: %s", r.Argv, out)
	}
}

func (p *project) resolve(r acceptance.Reproducer, emit string) string {
	p.t.Helper()
	dir := filepath.Join(p.root, "reproduce", r.Revision)
	//nolint:gosec // G306: the fixture's program must be executable.
	if err := os.WriteFile(filepath.Join(dir, "emit"), []byte(emit), 0o755); err != nil {
		p.t.Fatal(err)
	}
	p.git(dir, "add", "-A")
	p.git(dir, "commit", "-q", "-m", "Resolve")
	revision := p.git(dir, "rev-parse", "HEAD")
	if err := workspace.Pin(p.t.Context(), p.repo, revision); err != nil {
		p.t.Fatal(err)
	}
	return revision
}

// Journey 8. Hosted CI never holds back acceptance. Its late failure reaches the Engineer with the tested revision.
func TestJourney8HostedResultIsAdvisory(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.accepted("alpha", p.emitter())
	revision := d.Candidates[0].Revision
	d.Attempts = append(d.Attempts, &v1.CommandAttempt{
		Id: "hosted/1", Candidate: "alpha-candidate", Origin: "hosted", Actor: "controller",
		Manifest: &v1.InputManifest{Revision: revision},
	})
	r := p.inspect(ref(d))
	p.accept(r, true)
	if _, err := p.ledger.Authorize(t.Context(), p.in, ref(d), r.Key, p.base); err != nil {
		t.Fatal(err)
	}

	hosted := func(id, revision string) {
		d.Observations = append(d.Observations, &v1.Observation{
			Id: id, Origin: "hosted", Revision: revision, ExitCode: proto.Int32(1),
			Evidence: &v1.Evidence{Text: "hosted package job failed", Subject: &v1.Subject{
				Kind: v1.SubjectKind_SUBJECT_KIND_CANDIDATE, Id: "alpha-candidate",
			}},
		})
	}
	hosted("hosted/1", revision)
	hosted("hosted/2", p.base)
	for range 2 {
		id, err := p.ledger.Advise(t.Context(), p.in, ref(d), "hosted/1", p.now)
		if err != nil || id == "" {
			t.Fatalf("Advise = %q, %v", id, err)
		}
		p.restart()
	}
	if len(p.ledger.Corrections) != 1 || len(p.ledger.Corrections[0].Causes) != 1 {
		t.Fatalf("one hosted failure opened %+v", p.ledger.Corrections)
	}
	if c := p.ledger.Corrections[0]; c.Owner.Change != "alpha-change" || c.Causes[0].Observation != "hosted/1" ||
		c.Revision != revision || c.Causes[0].Reproducer.Revision != revision {
		t.Fatalf("the Engineer cannot tell what failed: %+v", c)
	}
	_, err := p.ledger.Advise(t.Context(), p.in, ref(d), "hosted/2", p.now)
	p.refused(err, acceptance.ErrInput)
	after := p.inspect(ref(d))
	p.accept(after, true)
	if len(after.Advisories) != 1 || after.Advisories[0].Passed {
		t.Fatalf("late failure not visible: %+v", after.Advisories)
	}

	// The same failure on a required local check does block.
	d.Observations[0].ExitCode = proto.Int32(1)
	failed := p.inspect(ref(d))
	p.accept(failed, false)
	_, err = p.ledger.Authorize(t.Context(), p.in, ref(d), failed.Key, p.base)
	p.refused(err, acceptance.ErrNotAccepted)
	_, err = p.ledger.Advise(t.Context(), p.in, ref(d), d.Observations[0].Id, p.now)
	p.refused(err, acceptance.ErrInput)
}

// Journey 9. Both sources pass. Only their combination loses a record whose field is absent.
func TestJourney9InterfaceFailure(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter())
	b := p.accepted("beta", p.reader())
	unchanged := p.snapshot()
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	var corrections []string
	for _, w := range p.request(id, "shipper").Started {
		p.perform(w)
		s := p.settle(w)
		if s.Correction != "" {
			corrections = append(corrections, s.Correction)
		}
		if again := p.settle(w); again.Correction != s.Correction {
			t.Fatalf("a replayed completion answered %q, then %q", s.Correction, again.Correction)
		}
	}
	r := p.inspect(id)
	p.accept(r, false)
	if item(r, acceptance.KindInterface).Standing != acceptance.Failed ||
		item(r, acceptance.KindCheck).Standing != acceptance.Satisfied {
		t.Fatalf("wrong failure: %s", describe(r))
	}
	_, err := p.ledger.Authorize(t.Context(), p.in, id, r.Key, p.base)
	p.refused(err, acceptance.ErrNotAccepted)
	if len(corrections) != 1 || len(p.ledger.Corrections) != 1 || len(p.ledger.Corrections[0].Causes) != 1 {
		t.Fatalf("one failure produced corrections %v: %+v", corrections, p.ledger.Corrections)
	}
	c := p.ledger.Corrections[0]
	if c.Owner.Design != "beta" || c.Revision != r.Subject.Revision {
		t.Fatalf("correction not accountable: %+v", c)
	}
	p.reproduces(c.Causes[0].Reproducer)
	if again := p.request(id, "engineer"); len(again.Started)+len(again.Joined) != 0 {
		t.Fatalf("a failed combination started %+v", again)
	}
	p.accept(p.inspect(ref(a)), true)
	p.accept(p.inspect(ref(b)), true)
	unchanged()

	fixed := p.change(r.Subject.Revision, map[string]string{"show": "#!/bin/sh\n./emit | sed -n s/^name=//p\n"})
	next := p.plan("batch-2", a, b)
	next.Previous, next.Resolution = "batch-1", fixed
	p.assemble(next)
	repaired := acceptance.Ref{Candidate: "batch-2"}
	p.checks, p.review = 0, 0
	p.accept(p.finish(repaired), true)
	p.counts(2, 1)
	if len(p.request(repaired, "shipper").Started) != 0 || len(p.ledger.Corrections) != 1 {
		t.Fatal("a duplicate acceptance request started work")
	}
	_, err = p.ledger.Request(t.Context(), p.in, id, "shipper", p.now)
	p.refused(err, acceptance.ErrStale)
	unchanged()
}
