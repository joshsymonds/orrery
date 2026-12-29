package acceptance_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A crash after Git finished and before the Ledger was stored leaves the same combination to find.
func TestAssemblyIsRepeatable(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	plan := p.plan("batch-1", a, b)
	first := p.assemble(plan)
	p.ledger = new(acceptance.Ledger)
	second := p.assemble(plan)
	third := p.assemble(plan)
	if first.Subject.Revision == "" || second.Subject.Revision != first.Subject.Revision || second.Key != first.Key ||
		third.Key != first.Key || len(p.ledger.Merges) != 1 {
		t.Fatalf("repeated assembly differs: %+v then %+v", first, second)
	}
	// Two runs within one second would also agree by accident.
	if at := p.git(p.repo, "show", "-s", "--format=@%ct +0000", first.Subject.Revision); at != committed {
		t.Fatalf("the combination is dated %s, not by its sources", at)
	}
	plan.Interface[0].Command = "true"
	_, err := p.ledger.Integrate(t.Context(), p.in, plan, p.now)
	p.refused(err, acceptance.ErrInput)

	reversed := p.plan("batch-2", b, a)
	if got := p.assemble(reversed); got.Subject.Revision == first.Subject.Revision || got.Key == first.Key {
		t.Fatal("source order is not part of the subject")
	}
}

func TestAssembleRefusals(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	shared.accepted("alpha", shared.emitter())
	shared.accepted("beta", shared.reader())
	for name, tc := range map[string]struct {
		change func(*project, *acceptance.Plan, *v1.Design)
		want   error
	}{
		"unaccepted source": {want: acceptance.ErrNotAccepted, change: func(_ *project, _ *acceptance.Plan, a *v1.Design) {
			a.Reviews = nil
		}},
		"superseded source": {want: acceptance.ErrNotAccepted, change: func(_ *project, _ *acceptance.Plan, a *v1.Design) {
			a.Changes[0].Candidate = "later"
		}},
		"vague interface check": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Interface[0].Assertion = ""
		}},
		"repeated source": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Sources[1] = plan.Sources[0]
		}},
		"source's own identity": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.ID = "alpha-candidate"
		}},
		"branch as base": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Base = "main"
		}},
		"unrelated base": {want: acceptance.ErrStale, change: func(p *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Base = p.git(p.repo, "commit-tree", "-m", "Unrelated", p.base+"^{tree}")
		}},
		"single unchanged source": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Sources = plan.Sources[:1]
		}},
		"occupied directory": {want: acceptance.ErrInput, change: func(p *project, plan *acceptance.Plan, _ *v1.Design) {
			if err := os.MkdirAll(filepath.Join(plan.Directory, "work"), 0o700); err != nil {
				p.t.Fatal(err)
			}
		}},
		"unknown previous": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Previous = "batch-0"
		}},
		"resolution missing a source": {want: acceptance.ErrInput,
			change: func(_ *project, plan *acceptance.Plan, a *v1.Design) { plan.Resolution = a.Candidates[0].Revision },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := shared.fork(t)
			a, b := p.in.Designs[0].Design, p.in.Designs[1].Design
			plan := p.plan("batch-1", a, b)
			tc.change(p, &plan, a)
			_, err := p.ledger.Integrate(t.Context(), p.in, plan, p.now)
			p.refused(err, tc.want)
			if len(p.ledger.Merges) != 0 {
				t.Fatal("a refusal left state")
			}
		})
	}
}

// Making the sources work together can need a path that neither of them owns.
func TestResolutionMayRepairOtherPaths(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	made := p.assemble(p.plan("batch-1", a, b))
	next := p.plan("batch-2", a, b)
	next.Previous = "batch-1"
	next.Resolution = p.change(made.Subject.Revision, map[string]string{
		"elsewhere": "extra\n", "show": "#!/bin/sh\necho one\n",
	})
	if repaired := p.assemble(next); repaired.Subject.Revision != next.Resolution {
		t.Fatalf("want the repaired revision: %v", repaired.Subject)
	}
	other := p.plan("batch-3", a, b)
	other.Previous = "batch-1"
	_, err := p.ledger.Integrate(t.Context(), p.in, other, p.now)
	p.refused(err, acceptance.ErrStale)
}

// sign commits a tree with the given parents and a signature header, as a signer outside this package would.
func (p *project) sign(tree string, parents ...string) string {
	p.t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "tree %s\n", tree)
	for _, parent := range parents {
		fmt.Fprintf(&b, "parent %s\n", parent)
	}
	b.WriteString("author Owner <owner@example.test> 1700000000 +0000\n" +
		"committer Owner <owner@example.test> 1700000000 +0000\n" +
		"gpgsig -----BEGIN SSH SIGNATURE-----\n example\n -----END SSH SIGNATURE-----\n\nRelease\n")
	cmd := exec.CommandContext(p.t.Context(), "git", "-C", p.repo, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(b.String())
	out, err := cmd.Output()
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// A commit that was signed elsewhere is the subject itself. The unsigned one that Orrery proposed is not accepted
// by it, and nothing that the sources established is run for more than the exact commit needs.
func TestPreparedCommitIsTheSubject(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter())
	b := p.accepted("beta", p.change(p.base, map[string]string{"guide": "new guide\n"}))
	plan := p.plan("batch-1", a, b)
	proposal, err := p.ledger.Propose(t.Context(), p.in, plan)
	if err != nil || proposal.Conflict != nil || len(p.ledger.Merges) != 0 {
		t.Fatalf("a proposal should only describe the result: %+v %v", proposal, err)
	}
	plan.Prepared = p.sign(proposal.Tree, append([]string{proposal.Base}, proposal.Sources...)...)
	made := p.assemble(plan)
	if made.Subject.Revision != plan.Prepared || proposal.Revision == plan.Prepared ||
		p.git(made.Plan.Directory, "rev-parse", "HEAD") != plan.Prepared {
		t.Fatalf("want the signed commit checked out as the subject: %+v", made)
	}
	id := acceptance.Ref{Candidate: "batch-1"}
	r := p.finish(id)
	p.accept(r, true)
	p.counts(2, 0)
	for _, w := range p.ledger.Work {
		if w.Revision != plan.Prepared {
			t.Fatalf("%s examined %s", w.ID, w.Revision)
		}
	}
	p.assemble(plan)
	if again := p.request(id, "shipper"); len(again.Started) != 0 {
		t.Fatalf("a repeated plan started %+v", again.Started)
	}
	// The unsigned commit is another subject, whatever its content.
	unsigned := p.plan("batch-2", a, b)
	unsigned.Previous = "batch-1"
	p.assemble(unsigned)
	if other := p.inspect(acceptance.Ref{Candidate: "batch-2"}); other.Accepted || other.Key == r.Key {
		t.Fatal("the signed commit's acceptance reached the unsigned one")
	}
}

// One accepted source that only lacks a signature gets a commit of its own on the same base.
func TestPreparedCommitOfOneSource(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	plan := p.plan("batch-1", p.accepted("alpha", p.emitter()))
	plan.Interface = nil
	proposal, err := p.ledger.Propose(t.Context(), p.in, plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.Prepared = p.sign(proposal.Tree, proposal.Base, proposal.Sources[0])
	p.assemble(plan)
	p.accept(p.finish(acceptance.Ref{Candidate: "batch-1"}), true)
	p.counts(1, 0)
}

func TestPreparedCommitRefusals(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	a, b := shared.accepted("alpha", shared.emitter()), shared.accepted("beta", shared.reader())
	plan := shared.plan("batch-1", a, b)
	proposal, err := shared.ledger.Propose(t.Context(), shared.in, plan)
	if err != nil {
		t.Fatal(err)
	}
	edited := shared.change(proposal.Revision, map[string]string{"guide": "slipped in\n"})
	for name, prepared := range map[string]string{
		"missing source": shared.sign(proposal.Tree, proposal.Base, proposal.Sources[0]),
		"missing base":   shared.sign(proposal.Tree),
		"own edit":       edited,
		"branch":         "main",
		"unknown commit": strings.Repeat("0", len(proposal.Revision)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := shared.fork(t)
			next := p.plan("batch-1", p.in.Designs[0].Design, p.in.Designs[1].Design)
			next.Prepared = prepared
			_, assembleErr := p.ledger.Integrate(t.Context(), p.in, next, p.now)
			p.refused(assembleErr, acceptance.ErrInput)
			if len(p.ledger.Merges) != 0 {
				t.Fatal("a refusal left state")
			}
		})
	}
}

func TestAssemblyWithoutInterfaceCommand(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	plan := p.plan("batch-1", a, b)
	plan.Interface = nil
	id := p.assemble(plan).Subject.Ref
	p.accept(p.inspect(id), false)
	p.accept(p.finish(id), true)
	p.counts(1, 0)
}

func TestReapplyAfterRevert(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter())
	b := p.accepted("beta", p.change(p.base, map[string]string{"guide": "new guide\n"}))
	p.assemble(p.plan("batch-1", a, b))
	r := p.finish(acceptance.Ref{Candidate: "batch-1"})
	p.accept(r, true)
	base := p.change(r.Subject.Revision, map[string]string{"guide": "reverted\n"})
	if rev, conflict, err := r.Reapply(t.Context(), base); err != nil || rev != "" || conflict == nil {
		t.Fatalf("must reconcile a target that already contains the resolution: %s %v %v", rev, conflict, err)
	}
}

func TestTargetAlreadyContainsSources(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	plan := p.plan("inspect", a, b)
	proposal, err := p.ledger.Propose(t.Context(), p.in, plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.Base = proposal.Revision
	check := p.assemble(plan)
	if check.Conflict == nil || check.Conflict.Onto != plan.Base {
		t.Fatal("ancestry alone must prompt a check for reverts")
	}
	verified := p.plan("verified", a, b)
	verified.Previous, verified.Base, verified.Resolution = plan.ID, plan.Base, plan.Base
	p.assemble(verified)
	id := acceptance.Ref{Candidate: verified.ID}
	if p.inspect(id).Accepted {
		t.Fatal("the verified target skipped the project checks")
	}
	// The reader is incompatible with the emitter. Explicit selection
	// of main cannot bypass the interface check.
	report := p.finish(id)
	p.accept(report, false)
	if !strings.Contains(describe(report), "interface failed") {
		t.Fatalf("missing interface failure: %s", describe(report))
	}
	p.counts(2, 0)
}
