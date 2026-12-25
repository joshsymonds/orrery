package acceptance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// held returns ErrHeld when a Design involved may not start work now.
func (x examination) held() error {
	for _, o := range x.origins {
		if o.design.Delivered != nil {
			return fmt.Errorf("%w: Design %s is Delivered", ErrHeld, o.pin.Design)
		}
		if o.design.Execution != v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE {
			return fmt.Errorf("%w: Design %s is not active; the owner can resume it", ErrHeld, o.pin.Design)
		}
	}
	return nil
}

// startable refuses work on a subject that can no longer be accepted as it is.
func (x examination) startable(items []Item) error {
	if stands(items, Superseded) {
		return fmt.Errorf("%w: %s", ErrStale, unmet(items))
	}
	if err := x.held(); err != nil {
		return err
	}
	for _, i := range items {
		if (i.Kind == KindSource || i.Kind == KindConflict) && i.Standing != Satisfied {
			return fmt.Errorf("%w: %s", ErrNotAccepted, unmet(items))
		}
	}
	return nil
}

// Request asks for everything a subject still lacks, on behalf of by. The first request for a result starts it and
// every later one joins it. A subject with a failure starts nothing: a correction comes first.
func (l *Ledger) Request(ctx context.Context, in Inputs, id Ref, by string, now time.Time) (Receipt, error) {
	x, items, err := l.examine(ctx, in, id)
	if err != nil {
		return Receipt{}, err
	}
	if by == "" {
		return Receipt{}, fmt.Errorf("%w: name who asks", ErrInput)
	}
	if r := x.report(items); r.Accepted {
		return Receipt{Report: r}, nil
	}
	err = x.startable(items)
	if err != nil {
		return Receipt{}, err
	}
	var receipt Receipt
	failed := stands(items, Failed)
	for n, i := range items {
		if i.Work != "" {
			w := l.work(i.Work)
			if !slices.Contains(w.RequestedBy, by) {
				w.RequestedBy = append(w.RequestedBy, by)
			}
			receipt.Joined = append(receipt.Joined, w.clone())
		}
		if i.Standing != Missing || failed {
			continue
		}
		w := l.start(x, i, by, now)
		items[n].Standing, items[n].Work, items[n].Reason = Pending, w.ID, requested
		receipt.Started = append(receipt.Started, w)
	}
	receipt.Report = x.report(items)
	return receipt, nil
}

func (l *Ledger) work(id string) *Work {
	for n := range l.Work {
		if l.Work[n].ID == id {
			return &l.Work[n]
		}
	}
	return nil
}

// clone shares no slice with the Ledger that a later call changes.
func (w Work) clone() Work {
	w.RequestedBy = slices.Clone(w.RequestedBy)
	return w
}

func (l *Ledger) start(x examination, i Item, by string, now time.Time) Work {
	id := fmt.Sprintf("accept/%s/%s", x.subject.Candidate, short(x.key, i.Kind, i.Obligation.ID))
	runs := 0
	for _, w := range l.Work {
		if w.ID == id || strings.HasPrefix(w.ID, id+"/r") {
			runs++
		}
	}
	if runs > 0 {
		id += fmt.Sprintf("/r%d", runs+1)
	}
	w := Work{
		ID: id, Subject: x.subject.Ref, Key: x.key, Kind: i.Kind, Obligation: i.Obligation,
		Repository: x.subject.Repository, Base: x.subject.Base, Revision: x.subject.Revision,
		RequestedBy: []string{by}, Requested: now.UnixMilli(),
	}
	l.Work = append(l.Work, w)
	return w.clone()
}

// Command returns the exact command of a check to run. The controller must not log it unredacted.
func (l *Ledger) Command(in Inputs, w Work) (string, error) {
	o := w.Obligation
	command := ""
	if a := l.assembly(w.Subject.Candidate); o.Kind == KindInterface && w.Subject.Design == "" && a != nil {
		for _, check := range a.Plan.Interface {
			if check.ID == o.Interface {
				command = check.Command
			}
		}
	}
	for _, record := range in.Designs {
		for _, s := range o.Owed {
			if d := record.Design; designID(d) == s.Design && s.Generation > 0 &&
				s.Generation <= int64(len(d.Agreements)) &&
				s.Index < len(d.Agreements[s.Generation-1].Checks) {
				command = d.Agreements[s.Generation-1].Checks[s.Index]
			}
		}
	}
	if command == "" || signature(o.Kind, command, o.Occurrence) != o.Signature {
		return "", fmt.Errorf("%w: no recorded command for %s", ErrInput, w.ID)
	}
	return command, nil
}

// Settle closes a Work once its result is in the records, so that a later request may start it again if the subject
// still lacks it. Settling twice changes nothing.
func (l *Ledger) Settle(ctx context.Context, in Inputs, id string, now time.Time) error {
	w := l.work(id)
	if w == nil {
		return fmt.Errorf("%w: no Work %q", ErrInput, id)
	}
	if w.Settled != 0 {
		return nil
	}
	_, items, err := l.examine(ctx, in, w.Subject)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(items, func(i Item) bool { return i.Kind == w.Kind && i.Obligation.ID == w.Obligation.ID })
	waiting := n < 0 || items[n].Standing == Missing || items[n].Standing == Pending
	if waiting && in.recorded(w.Subject).attempt(w.ID).GetEnded() == 0 {
		return fmt.Errorf("%w: %s", ErrUnfinished, id)
	}
	w.Settled = now.UnixMilli()
	return nil
}

// Authorize derives acceptance once more immediately before an external effect. key is the subject that was approved
// and target is the revision the destination's base has now. Success is no grant to publish. The caller still checks
// publication authority, and commits its intent only if every Design is at the version the Report names.
func (l *Ledger) Authorize(ctx context.Context, in Inputs, id Ref, key, target string) (Report, error) {
	x, items, err := l.examine(ctx, in, id)
	if err != nil {
		return Report{}, err
	}
	r := x.report(items)
	switch {
	case !fullCommit(target):
		return Report{}, fmt.Errorf("%w: observe the target's exact revision first", ErrInput)
	case key != x.key || stands(items, Superseded):
		return Report{}, fmt.Errorf("%w: approved %s, now %s %s", ErrStale, key, x.key, unmet(items))
	case !r.Accepted:
		return Report{}, fmt.Errorf("%w: %s", ErrNotAccepted, unmet(items))
	case target != x.subject.Base:
		return Report{}, fmt.Errorf("%w: the target moved from %s to %s; assemble on the new base",
			ErrStale, x.subject.Base, target)
	}
	err = x.held()
	if err != nil {
		return Report{}, err
	}
	return r, nil
}
