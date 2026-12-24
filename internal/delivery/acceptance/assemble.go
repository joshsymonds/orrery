package acceptance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// Assemble integrates accepted Candidates, in the order given, on the target's current base. The result is a new
// subject that inherits no acceptance. Its commits depend only on the sources and the base, so repeating an interrupted
// call finds the same revision. The result is retained and checked out alone in Plan.Directory. No existing checkout,
// branch or source record is touched. When a source does not merge, the Assembly records the conflict and its Owner
// gets the one Correction. The caller may assemble other sources meanwhile.
func (l *Ledger) Assemble(ctx context.Context, in Inputs, plan Plan, now time.Time) (Assembly, error) {
	plan.Sources, plan.Interface = slices.Clone(plan.Sources), slices.Clone(plan.Interface)
	x, err := l.gather(ctx, in, &plan)
	if err != nil {
		return Assembly{}, err
	}
	if a := l.assembly(plan.ID); a != nil {
		return a.repeat(ctx, plan)
	}
	err = l.admit(ctx, in, plan, x)
	if err != nil {
		return Assembly{}, err
	}
	a := Assembly{Plan: plan, Created: now.UnixMilli()}
	a.Subject = x.subject
	if plan.Resolution != "" {
		a.Subject.Revision = plan.Resolution
		err = x.resolved(ctx, plan)
	} else {
		a.Subject.Revision, a.Conflict, err = x.integrate(ctx)
	}
	if err != nil {
		return Assembly{}, err
	}
	if a.Conflict == nil {
		err = a.materialize(ctx)
		if err != nil {
			return Assembly{}, err
		}
	}
	a.Key = a.Subject.key()
	l.Assemblies = append(l.Assemblies, a)
	if prior := l.assembly(plan.Previous); prior != nil {
		prior.Successor = plan.ID
		if c := l.correction(Ref{Candidate: plan.Previous}); c != nil {
			c.Successor = plan.ID
		}
	}
	if a.Conflict != nil {
		l.correct(x, x.conflict(a.Conflict), now)
	}
	return a, nil
}

// gather pins the sources as they are now and fills in the plan's defaults.
func (l *Ledger) gather(ctx context.Context, in Inputs, plan *Plan) (examination, error) {
	if plan.ID == "" || len(plan.Sources) == 0 || !fullCommit(plan.Base) {
		return examination{}, fmt.Errorf("%w: name an Assembly, its sources and the target's exact revision", ErrInput)
	}
	x := examination{ledger: l, in: in}
	for n, id := range plan.Sources {
		if slices.Contains(plan.Sources[:n], id) {
			return examination{}, fmt.Errorf("%w: source %v is repeated", ErrInput, id)
		}
		o, err := in.origin(id)
		if err != nil {
			return examination{}, err
		}
		x.origins = append(x.origins, o)
	}
	repository, err := sharedRepository(ctx, x.origins)
	if err != nil {
		return examination{}, err
	}
	last := x.origins[len(x.origins)-1]
	if plan.Owner == (Owner{}) {
		plan.Owner = Owner{Design: last.pin.Design, Change: last.responsible()}
	}
	x.subject = Subject{Ref: Ref{Candidate: plan.ID}, Repository: repository, Base: plan.Base}
	for _, o := range x.origins {
		x.subject.Sources = append(x.subject.Sources, o.pin)
	}
	x.subject.Policy = tightest(x.subject.Sources)
	x.subject.Obligations = append(obligations(x.origins), interfaces(plan.Interface, x.subject.Sources)...)
	return x, nil
}

func sharedRepository(ctx context.Context, origins []origin) (string, error) {
	first := ""
	for _, o := range origins {
		common, _, err := workspace.Source(ctx, o.agreement.Repository)
		if err != nil {
			return "", fmt.Errorf("identify repository: %w", err)
		}
		if first == "" {
			first = common
		}
		if common != first {
			return "", fmt.Errorf("%w: the sources live in different repositories", ErrInput)
		}
	}
	return origins[0].agreement.Repository, nil
}

// repeat answers a plan that was already carried out.
func (a *Assembly) repeat(ctx context.Context, plan Plan) (Assembly, error) {
	if digest(a.Plan) != digest(plan) {
		return Assembly{}, fmt.Errorf("%w: Assembly %s was made from another plan", ErrInput, plan.ID)
	}
	if a.Conflict == nil && a.Successor == "" {
		if err := a.materialize(ctx); err != nil {
			return Assembly{}, err
		}
	}
	return *a, nil
}

// admit refuses a plan before Git changes anything.
func (l *Ledger) admit(ctx context.Context, in Inputs, plan Plan, x examination) error {
	if err := x.held(); err != nil {
		return err
	}
	if err := validPlan(in, plan, x); err != nil {
		return err
	}
	if prior := l.assembly(plan.Previous); plan.Previous != "" {
		if prior == nil {
			return fmt.Errorf("%w: no Assembly %q to replace", ErrInput, plan.Previous)
		}
		if prior.Successor != "" {
			return fmt.Errorf("%w: Assembly %s was replaced by %s", ErrStale, plan.Previous, prior.Successor)
		}
	}
	proofs := l.proofs(in)
	for _, o := range x.origins {
		_, items, err := l.examineCandidate(ctx, in, o.pin.Ref, proofs)
		if err != nil {
			return err
		}
		if why := unmet(items); why != "" {
			return fmt.Errorf("%w: source %s/%s: %s", ErrNotAccepted, o.pin.Design, o.pin.Candidate, why)
		}
		ok, err := workspace.Contains(ctx, x.subject.Repository, plan.Base, o.pin.Base)
		if errors.Is(err, workspace.ErrRevision) {
			return fmt.Errorf("%w: %w", ErrInput, err)
		}
		if err != nil {
			return fmt.Errorf("relate the target to a source: %w", err)
		}
		if !ok {
			return fmt.Errorf("%w: the target %s does not hold %s, the base of %s", ErrStale, plan.Base, o.pin.Base,
				o.pin.Candidate)
		}
	}
	return nil
}

func validPlan(in Inputs, plan Plan, x examination) error {
	for _, r := range in.Designs {
		if candidate(r.Design, plan.ID) != nil {
			return fmt.Errorf("%w: %q already names a Candidate of Design %s", ErrInput, plan.ID, designID(r.Design))
		}
	}
	if len(plan.Sources) > 1 && len(plan.Interface) == 0 {
		return fmt.Errorf("%w: add a check that exercises the sources together", ErrInput)
	}
	for n, check := range plan.Interface {
		if check.ID == "" || check.Command == "" || check.Assertion == "" ||
			slices.ContainsFunc(plan.Interface[:n], func(other InterfaceCheck) bool {
				return other.ID == check.ID || other.Command == check.Command
			}) {
			return fmt.Errorf("%w: give each interface check its own ID, command and assertion", ErrInput)
		}
	}
	if !slices.ContainsFunc(x.origins, func(o origin) bool {
		return o.pin.Design == plan.Owner.Design && slices.Contains(o.pin.Changes, plan.Owner.Change)
	}) {
		return fmt.Errorf("%w: the owner must be a Change of a source", ErrInput)
	}
	return nil
}

// resolved checks a commit the owner made by hand. It must hold the base and every source, and its own commits may
// touch only paths the sources' Changes own.
func (x examination) resolved(ctx context.Context, plan Plan) error {
	if !fullCommit(plan.Resolution) {
		return fmt.Errorf("%w: name the resolution's exact revision", ErrInput)
	}
	x.subject.Revision = plan.Resolution
	if err := x.subject.verify(ctx); err != nil {
		return err
	}
	owned := []string{}
	inputs := make([]workspace.Input, 0, len(x.origins))
	for _, o := range x.origins {
		for _, id := range o.pin.Changes {
			owned = append(owned, change(o.design, id).GetCommission().GetOwned()...)
		}
		inputs = append(inputs, workspace.Input{Commit: o.pin.Revision})
	}
	if err := workspace.VerifyAssembly(
		ctx, x.subject.Repository, plan.Base, plan.Resolution, owned, inputs,
	); errors.Is(err, workspace.ErrScope) {
		return fmt.Errorf("%w: %w", ErrInput, err)
	} else if err != nil {
		return fmt.Errorf("verify the resolution: %w", err)
	}
	return nil
}

// materialize retains the result and checks it out where nothing else works.
func (a *Assembly) materialize(ctx context.Context) error {
	s := a.Subject
	if s.Revision == s.Base || len(s.Sources) == 1 && s.Revision == s.Sources[0].Revision {
		return fmt.Errorf("%w: %s integrates nothing new; inspect the source itself", ErrInput, s.Revision)
	}
	if err := workspace.Pin(ctx, s.Repository, s.Revision); err != nil {
		return fmt.Errorf("retain the combination: %w", err)
	}
	err := workspace.Checkout(ctx, s.Repository, a.Plan.Directory, s.Revision)
	if errors.Is(err, workspace.ErrNotWorkspace) || errors.Is(err, workspace.ErrDirty) ||
		errors.Is(err, workspace.ErrMoved) {
		return fmt.Errorf("%w: %w", ErrInput, err)
	}
	if err != nil {
		return fmt.Errorf("check out the combination: %w", err)
	}
	return nil
}

func (x examination) conflict(c *Conflict) Cause {
	source := x.subject.Sources[slices.IndexFunc(x.subject.Sources, func(s Source) bool { return s.Ref == c.Source })]
	return Cause{
		Kind: KindConflict, Paths: slices.Clone(c.Paths),
		Detail: fmt.Sprintf("%s/%s does not merge onto %s", c.Source.Design, c.Source.Candidate, c.Onto),
		Reproducer: Reproducer{
			Repository: x.subject.Repository, Revision: c.Onto,
			Argv: []string{"git", "merge", "--no-ff", "--no-commit", source.Revision},
		},
	}
}
