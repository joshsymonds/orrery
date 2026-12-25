package acceptance_test

import (
	"os"
	"path/filepath"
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
		third.Key != first.Key || len(p.ledger.Assemblies) != 1 {
		t.Fatalf("repeated assembly differs: %+v then %+v", first, second)
	}
	// Two runs within one second would also agree by accident.
	if at := p.git(p.repo, "show", "-s", "--format=@%ct +0000", first.Subject.Revision); at != committed {
		t.Fatalf("the combination is dated %s, not by its sources", at)
	}
	plan.Interface[0].Command = "true"
	_, err := p.ledger.Assemble(t.Context(), p.in, plan, p.now)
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
		// own rows change the repository or write a directory, so they cannot share the built project.
		own    bool
		change func(*project, *acceptance.Plan, *v1.Design)
		want   error
	}{
		"unaccepted source": {want: acceptance.ErrNotAccepted, change: func(_ *project, _ *acceptance.Plan, a *v1.Design) {
			a.Reviews = nil
		}},
		"superseded source": {want: acceptance.ErrNotAccepted, change: func(_ *project, _ *acceptance.Plan, a *v1.Design) {
			a.Changes[0].Candidate = "later"
		}},
		"no interface check": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Interface = nil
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
		"outside owner": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Owner = acceptance.Owner{Design: "alpha", Change: "beta-change"}
		}},
		"unrelated base": {own: true, want: acceptance.ErrStale, change: func(p *project, plan *acceptance.Plan, _ *v1.Design) {
			p.git(p.repo, "checkout", "-q", "--orphan", "other")
			plan.Base = p.commit("Unrelated")
		}},
		"single unchanged source": {want: acceptance.ErrInput, change: func(_ *project, plan *acceptance.Plan, _ *v1.Design) {
			plan.Sources = plan.Sources[:1]
		}},
		"occupied directory": {own: true, want: acceptance.ErrInput, change: func(p *project, plan *acceptance.Plan, _ *v1.Design) {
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
			if tc.own {
				p = newProject(t)
				a, b = p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
			}
			plan := p.plan("batch-1", a, b)
			tc.change(p, &plan, a)
			_, err := p.ledger.Assemble(t.Context(), p.in, plan, p.now)
			p.refused(err, tc.want)
			if len(p.ledger.Assemblies)+len(p.ledger.Corrections) != 0 {
				t.Fatal("a refusal left state")
			}
		})
	}
}

// A resolution may touch only what the sources' Changes own.
func TestResolutionStaysInScope(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	made := p.assemble(p.plan("batch-1", a, b))
	next := p.plan("batch-2", a, b)
	next.Previous = "batch-1"
	next.Resolution = p.change(made.Subject.Revision, map[string]string{"elsewhere": "extra\n"})
	_, err := p.ledger.Assemble(t.Context(), p.in, next, p.now)
	p.refused(err, acceptance.ErrInput)
	next.Resolution = p.change(made.Subject.Revision, map[string]string{"show": "#!/bin/sh\necho one\n"})
	p.assemble(next)
	other := p.plan("batch-3", a, b)
	other.Previous = "batch-1"
	_, err = p.ledger.Assemble(t.Context(), p.in, other, p.now)
	p.refused(err, acceptance.ErrStale)
}
