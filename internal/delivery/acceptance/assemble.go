package acceptance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// Integrate merges accepted Candidates, in the order given, on the target's current base. The result is a new
// revision that needs its own checks. Its commits depend only on the sources and the base, so repeating an interrupted
// call finds the same revision. The result is retained and checked out alone in Plan.Directory. No existing checkout,
// branch or source record is touched. When a source does not merge, the merge records the conflict.
// The caller may assemble other sources meanwhile.
func (l *Ledger) Integrate(ctx context.Context, in Inputs, plan Plan, now time.Time) (Merge, error) {
	plan.Sources, plan.Interface = slices.Clone(plan.Sources), slices.Clone(plan.Interface)
	x, err := l.gather(ctx, in, &plan)
	if err != nil {
		return Merge{}, err
	}
	if a := l.merged(plan.ID); a != nil {
		return a.repeat(ctx, plan)
	}
	err = l.admit(ctx, in, plan, x)
	if err != nil {
		return Merge{}, err
	}
	a := Merge{Plan: plan, Created: now.UnixMilli()}
	a.Subject = x.subject
	a.Subject.Revision, a.Conflict, err = x.combined(ctx, plan)
	if err == nil && a.Conflict == nil && plan.Prepared != "" {
		err = x.prepared(ctx, plan, a.Subject.Revision)
		a.Subject.Revision = plan.Prepared
	}
	if err != nil {
		return Merge{}, err
	}
	if a.Conflict == nil {
		err = a.materialize(ctx)
		if err != nil {
			return Merge{}, err
		}
	}
	a.Key = a.Subject.key()
	l.Merges = append(l.Merges, a)
	if prior := l.merged(plan.Previous); prior != nil {
		prior.Successor = plan.ID
	}
	return a, nil
}

// Propose shows what a plan makes of its sources and records nothing, so that the commit to publish can be prepared
// elsewhere before anything is checked or reviewed. It refuses what Integrate refuses. Name the result in Plan.Prepared.
func (l *Ledger) Propose(ctx context.Context, in Inputs, plan Plan) (Proposal, error) {
	plan.Sources = slices.Clone(plan.Sources)
	x, err := l.gather(ctx, in, &plan)
	if err != nil {
		return Proposal{}, err
	}
	if failure := l.admit(ctx, in, plan, x); failure != nil {
		return Proposal{}, failure
	}
	p := Proposal{
		ID: plan.ID, Repository: x.subject.Repository, Base: plan.Base, Sources: revisions(x.subject.Sources),
	}
	p.Revision, p.Conflict, err = x.combined(ctx, plan)
	if err != nil || p.Conflict != nil {
		return p, err
	}
	if err = workspace.Pin(ctx, p.Repository, p.Revision); err != nil {
		return Proposal{}, fmt.Errorf("retain the proposal: %w", err)
	}
	p.Tree, err = tree(ctx, p.Repository, p.Revision)
	return p, err
}

// combined returns the commit in which the owner integrated the sources, or else merges them.
func (x examination) combined(ctx context.Context, plan Plan) (string, *Conflict, error) {
	if plan.Resolution == "" {
		return x.integrate(ctx)
	}
	return plan.Resolution, nil, x.resolved(ctx, plan)
}

// prepared checks a commit made elsewhere. It may add a signature, a message and parents, but no edit of its own.
func (x examination) prepared(ctx context.Context, plan Plan, want string) error {
	revision := plan.Prepared
	if !fullCommit(revision) {
		return fmt.Errorf("%w: name the prepared commit's exact revision", ErrInput)
	}
	x.subject.Revision = revision
	if plan.Resolution != "" {
		x.subject.Sources = append(slices.Clone(x.subject.Sources), Source{Revision: plan.Resolution})
	}
	if err := x.subject.verify(ctx); err != nil {
		return err
	}
	made, err := tree(ctx, x.subject.Repository, revision)
	if err != nil {
		return err
	}
	expected, err := tree(ctx, x.subject.Repository, want)
	if err != nil {
		return err
	}
	if made != expected {
		return fmt.Errorf("%w: prepared commit %s holds tree %s and the sources make %s; submit edits as a resolution",
			ErrInput, revision, made, expected)
	}
	return nil
}

// gather pins the sources as they are now and fills in the plan's defaults.
func (l *Ledger) gather(ctx context.Context, in Inputs, plan *Plan) (examination, error) {
	if plan.ID == "" || len(plan.Sources) == 0 || !fullCommit(plan.Base) {
		return examination{}, fmt.Errorf("%w: name a merge, its sources and the target's exact revision", ErrInput)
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
	x.subject = Subject{Ref: Ref{Candidate: plan.ID}, Repository: repository, Base: plan.Base}
	for _, o := range x.origins {
		x.subject.Sources = append(x.subject.Sources, o.pin)
	}
	x.subject.Policy = Policy{Bounded: plan.ContinueReview}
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
func (a *Merge) repeat(ctx context.Context, plan Plan) (Merge, error) {
	if digest(a.Plan) != digest(plan) {
		return Merge{}, fmt.Errorf("%w: merge %s was made from another plan", ErrInput, plan.ID)
	}
	if a.Conflict == nil && a.Successor == "" {
		if err := a.materialize(ctx); err != nil {
			return Merge{}, err
		}
	}
	return *a, nil
}

// admit refuses a plan before Git changes anything.
func (l *Ledger) admit(ctx context.Context, in Inputs, plan Plan, x examination) error {
	if err := x.held(); err != nil {
		return err
	}
	if err := validPlan(in, plan); err != nil {
		return err
	}
	if prior := l.merged(plan.Previous); plan.Previous != "" {
		if prior == nil {
			return fmt.Errorf("%w: no merge %q to replace", ErrInput, plan.Previous)
		}
		if prior.Successor != "" {
			return fmt.Errorf("%w: merge %s was replaced by %s", ErrStale, plan.Previous, prior.Successor)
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
		// A source can bring history the target has not integrated yet.
		// Merge related tips and let the assembly surface any conflicts.
		common, err := workspace.CommonBase(ctx, x.subject.Repository, plan.Base, o.pin.Revision)
		if err != nil {
			_, missing := workspace.Commit(ctx, x.subject.Repository, plan.Base)
			if errors.Is(missing, workspace.ErrRevision) {
				return fmt.Errorf("%w: %w", ErrInput, missing)
			}
			return fmt.Errorf("relate the target to a source: %w", err)
		}
		if common == "" {
			return fmt.Errorf("%w: target %s and %s have unrelated histories", ErrStale, plan.Base, o.pin.Candidate)
		}
	}
	return nil
}

func validPlan(in Inputs, plan Plan) error {
	for _, r := range in.Designs {
		if candidate(r.Design, plan.ID) != nil {
			return fmt.Errorf("%w: %q already names a Candidate of Design %s", ErrInput, plan.ID, designID(r.Design))
		}
	}
	for n, check := range plan.Interface {
		if strings.TrimSpace(check.ID) == "" || strings.TrimSpace(check.Command) == "" ||
			strings.TrimSpace(check.Assertion) == "" ||
			slices.ContainsFunc(plan.Interface[:n], func(other InterfaceCheck) bool {
				return other.ID == check.ID
			}) {
			return fmt.Errorf("%w: give each interface check a unique ID, a command and an assertion", ErrInput)
		}
	}
	return nil
}

// resolved checks a commit the owner made by hand. It must hold the base and every source, and its own commits may
// touch any path, because making the sources work together can need one that no source owns.
func (x examination) resolved(ctx context.Context, plan Plan) error {
	if !fullCommit(plan.Resolution) {
		return fmt.Errorf("%w: name the resolution's exact revision", ErrInput)
	}
	x.subject.Revision = plan.Resolution
	if err := x.subject.verify(ctx); err != nil {
		return err
	}
	inputs := make([]workspace.Input, 0, len(x.origins))
	for _, o := range x.origins {
		inputs = append(inputs, workspace.Input{Commit: o.pin.Revision})
	}
	if err := workspace.VerifyAssembly(
		ctx, x.subject.Repository, plan.Base, plan.Resolution, []string{"."}, inputs,
	); errors.Is(err, workspace.ErrScope) {
		return fmt.Errorf("%w: %w", ErrInput, err)
	} else if err != nil {
		return fmt.Errorf("verify the resolution: %w", err)
	}
	return nil
}

// materialize retains the result and checks it out where nothing else works.
func (a *Merge) materialize(ctx context.Context) error {
	s := a.Subject
	// The Shipper may explicitly verify the target itself after resolving
	// a possible revert. resolved has checked every source against it.
	verifiedTarget := s.Revision == s.Base && a.Plan.Resolution == s.Base
	if !verifiedTarget && (s.Revision == s.Base || len(s.Sources) == 1 && s.Revision == s.Sources[0].Revision) {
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
