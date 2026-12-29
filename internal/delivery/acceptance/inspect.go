package acceptance

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Inspect derives the acceptance of a source Candidate or a merge from the current records. It changes nothing and
// answers every reader alike.
func (l *Ledger) Inspect(ctx context.Context, in Inputs, id Ref) (Report, error) {
	x, items, err := l.examine(ctx, in, id)
	if err != nil {
		return Report{}, err
	}
	return x.report(items), nil
}

func (x examination) report(items []Item) Report {
	r := Report{Key: x.key, Subject: x.subject, Items: items}
	r.Accepted = !slices.ContainsFunc(items, func(i Item) bool { return i.Standing != Satisfied })
	return r
}

func (l *Ledger) examine(ctx context.Context, in Inputs, id Ref) (examination, []Item, error) {
	proofs := l.proofs(in)
	if id.Design == "" {
		return l.examineMerge(ctx, in, id, proofs)
	}
	return l.examineCandidate(ctx, in, id, proofs)
}

func (l *Ledger) examineCandidate(
	ctx context.Context, in Inputs, id Ref, proofs []proof,
) (examination, []Item, error) {
	o, err := in.origin(id)
	if err != nil {
		return examination{}, nil, err
	}
	subject := Subject{
		Ref: id, Repository: o.agreement.Repository, Base: o.pin.Base, Revision: o.pin.Revision,
		Sources: []Source{o.pin}, Obligations: obligations([]origin{o}), Policy: o.pin.Policy,
	}
	err = subject.verify(ctx)
	if err != nil {
		return examination{}, nil, err
	}
	x := examination{
		ledger: l, in: in, subject: subject, key: subject.key(), proofs: proofs, origins: []origin{o},
	}
	submission := Item{Kind: KindSubmission, Source: id, Standing: Satisfied, Reason: "current submission"}
	if why := o.superseded(); why != "" {
		submission.Standing, submission.Reason = Superseded, why
	}
	items := []Item{submission}
	for _, obligation := range subject.Obligations {
		items = append(items, x.check(obligation))
	}
	review := o.review()
	if review.Standing == Missing {
		if review.Work = l.open(in, x.key, KindReview, ""); review.Work != "" {
			review.Standing, review.Reason = Pending, requested
		}
	}
	return x, append(items, review), nil
}

func (l *Ledger) merged(id string) *Merge {
	for n := range l.Merges {
		if l.Merges[n].Plan.ID == id {
			return &l.Merges[n]
		}
	}
	return nil
}

func (l *Ledger) examineMerge(
	ctx context.Context, in Inputs, id Ref, proofs []proof,
) (examination, []Item, error) {
	a := l.merged(id.Candidate)
	if a == nil {
		return examination{}, nil, fmt.Errorf("%w: no merge %q", ErrInput, id.Candidate)
	}
	x := examination{ledger: l, in: in, subject: a.Subject, key: a.Key, proofs: proofs}
	x.subject.Sources = slices.Clone(a.Subject.Sources)
	submission := Item{Kind: KindSubmission, Source: id, Standing: Satisfied, Reason: "current merge"}
	if a.Successor != "" {
		submission.Standing, submission.Reason = Superseded, "replaced by merge "+a.Successor
	}
	items := []Item{submission}
	for n, pinned := range a.Subject.Sources {
		o, err := in.origin(pinned.Ref)
		if err != nil {
			return examination{}, nil, err
		}
		x.origins = append(x.origins, o)
		// The current record supplies what a stored pin leaves out: the store version and the kept environments.
		x.subject.Sources[n].Version = o.pin.Version
		x.subject.Sources[n].Environment.preserved = o.pin.Environment.preserved
		item, err := x.source(ctx, pinned, o)
		if err != nil {
			return examination{}, nil, err
		}
		items = append(items, item)
	}
	if a.Conflict != nil {
		return x, append(items, Item{
			Kind: KindConflict, Source: a.Conflict.Source, Standing: Failed,
			Reason: "does not merge: " + strings.Join(a.Conflict.Paths, ", "),
		}), nil
	}
	if err := a.Subject.verify(ctx); err != nil {
		return examination{}, nil, err
	}
	for _, obligation := range a.Subject.Obligations {
		items = append(items, x.check(obligation))
	}
	// Current integrations owe the pinned sources and the checks on the
	// result. Do not approve an older, still disputed merge on upgrade.
	if a.Subject.Policy.Bounded {
		items = append(items, x.verdict())
	}
	return x, items, nil
}

// source compares a pinned source with its current record and requires it to be accepted still.
func (x examination) source(ctx context.Context, pinned Source, now origin) (Item, error) {
	i := Item{Kind: KindSource, Source: pinned.Ref, Standing: Satisfied, Reason: "accepted as pinned"}
	current := now.pin
	pinned.Version, current.Version = 0, 0
	if digest(pinned) != digest(current) {
		i.Standing = Superseded
		i.Reason = fmt.Sprintf(
			"pinned generation %d, revision %s and environment %s; now generation %d, revision %s and "+
				"environment %s",
			pinned.Generation,
			pinned.Revision,
			pinned.Environment.Version,
			current.Generation,
			current.Revision,
			current.Environment.Version,
		)
		return i, nil
	}
	_, items, err := x.ledger.examineCandidate(ctx, x.in, pinned.Ref, x.proofs)
	if err != nil {
		return Item{}, err
	}
	if why := unmet(items); why != "" {
		i.Standing, i.Reason = Failed, why
		if stands(items, Superseded) {
			i.Standing = Superseded
		}
	}
	return i, nil
}

func stands(items []Item, standing Standing) bool {
	return slices.ContainsFunc(items, func(i Item) bool { return i.Standing == standing })
}

// unmet names everything that keeps a subject from acceptance.
func unmet(items []Item) string {
	var reasons []string
	for _, i := range items {
		if i.Standing != Satisfied {
			reasons = append(reasons, fmt.Sprintf("%s %s: %s", i.Kind, i.Standing, i.Reason))
		}
	}
	return strings.Join(reasons, "; ")
}
