package acceptance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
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

// closed names a Design whose mandate has ended. Late facts about it are history and give nobody work.
func (x examination) closed() string {
	for _, o := range x.origins {
		if o.design.Delivered != nil || o.design.Execution == v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN {
			return o.pin.Design
		}
	}
	return ""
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
// every later one joins it. A subject with a failure starts nothing: a correction or an explicit retry comes first.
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
		w := l.start(x, i, "", by, now)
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

func (l *Ledger) start(x examination, i Item, previous, by string, now time.Time) Work {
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
		Previous: previous, RequestedBy: []string{by}, Requested: now.UnixMilli(),
	}
	if i.Kind == KindReview {
		w.Policy, w.Bounds = x.subject.Policy, x.bounds()
	}
	l.Work = append(l.Work, w)
	return w.clone()
}

// bounds leaves a Review only what every source has left. Combining work never buys a new allowance.
func (x examination) bounds() Bounds {
	p := x.subject.Policy
	b := Bounds{
		Capacity: p.Capacity, Starts: p.Starts, OverlapPercent: p.OverlapPercent,
		WindowMillis: int64(p.Seconds) * time.Second.Milliseconds(),
	}
	for _, o := range x.origins {
		for _, r := range slices.Backward(o.design.Reviews) {
			if r.Candidate != o.candidate.Submission.Id || r.Stage == "" {
				continue
			}
			b.Starts = min(b.Starts, r.Remaining)
			b.WindowMillis = min(b.WindowMillis, max(0, r.Deadline-max(r.Started, r.Sealed)))
			break
		}
	}
	return b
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

// Settle records that the result of a Work was committed to the records, and derives the subject again from what is
// current now. A result for a subject that moved meanwhile stays in the history and has no other consequence. A
// failure on a current Assembly opens or joins its one Correction. Settling twice answers the same.
func (l *Ledger) Settle(ctx context.Context, in Inputs, id string, now time.Time) (Settlement, error) {
	w := l.work(id)
	if w == nil {
		return Settlement{}, fmt.Errorf("%w: no Work %q", ErrInput, id)
	}
	x, items, err := l.examine(ctx, in, w.Subject)
	if err != nil {
		return Settlement{}, err
	}
	n := slices.IndexFunc(items, func(i Item) bool { return i.Kind == w.Kind && i.Obligation.ID == w.Obligation.ID })
	if w.Settled == 0 {
		item := Item{Standing: Missing}
		if n >= 0 {
			item = items[n]
		}
		waiting := item.Standing == Missing || item.Standing == Pending
		if waiting && in.recorded(w.Subject).attempt(w.ID).GetEnded() == 0 {
			return Settlement{}, fmt.Errorf("%w: %s", ErrUnfinished, id)
		}
		w.Settled, w.Outcome = now.UnixMilli(), item.Standing
		w.Stale = x.late(w, items)
		if w.Stale == "" {
			l.follow(x, w, item, now)
		}
	}
	s := Settlement{Work: w.clone(), Report: x.report(items)}
	if c := l.correction(
		w.Subject,
	); c != nil && w.Outcome == Failed &&
		slices.ContainsFunc(c.Causes, func(c Cause) bool {
			return c.Kind == w.Kind && c.Obligation == w.Obligation.ID
		}) {
		s.Correction = c.ID
	}
	return s, nil
}

// late says why a completed Work can no longer have a consequence.
func (x examination) late(w *Work, items []Item) string {
	switch {
	case stands(items, Superseded):
		return unmet(items)
	case w.Key != x.key:
		return "the subject changed after this was requested"
	case x.closed() != "":
		return "Design " + x.closed() + " is closed"
	default:
		return ""
	}
}

// follow gives a current result its consequence. A Candidate's own failure is routed by its Design.
func (l *Ledger) follow(x examination, w *Work, i Item, now time.Time) {
	if w.Subject.Design != "" {
		return
	}
	switch {
	case w.Outcome == Failed:
		l.correct(x, x.cause(i), now)
	case w.Outcome == Satisfied && w.Previous != "":
		l.clear(w.Subject, i)
	}
}

// Retry asks for one failed check of an Assembly to run again on the same revision, for a failure of its setup rather
// than of the software. A Candidate's own checks are retried through its Design.
func (l *Ledger) Retry(
	ctx context.Context, in Inputs, id Ref, observation, by string, now time.Time,
) (Work, error) {
	if id.Design != "" || observation == "" || by == "" {
		return Work{}, fmt.Errorf("%w: name an Assembly, its failed Observation and who asks", ErrInput)
	}
	x, items, err := l.examine(ctx, in, id)
	if err != nil {
		return Work{}, err
	}
	err = x.startable(items)
	if err != nil {
		return Work{}, err
	}
	for _, i := range items {
		if i.Proof.Observation != observation || i.Proof.Subject != id {
			continue
		}
		if w := l.work(i.Work); w != nil && w.Previous == observation {
			return w.clone(), nil
		}
		if i.Standing == Failed {
			return l.start(x, i, observation, by, now), nil
		}
	}
	return Work{}, fmt.Errorf("%w: %s is not a current failure of %s", ErrStale, observation, id.Candidate)
}

// Equate records an attributed judgment that a passing check on another revision still holds for this subject. It
// covers the one occurrence it names. Each Claim says what carries over and why.
func (l *Ledger) Equate(ctx context.Context, in Inputs, e Equivalence) error {
	x, items, err := l.examine(ctx, in, e.Subject)
	if err != nil {
		return err
	}
	if e.Key != x.key || stands(items, Superseded) {
		return fmt.Errorf("%w: judge the current subject", ErrStale)
	}
	vague := func(c Claim) bool {
		return strings.TrimSpace(c.Assertion) == "" || strings.TrimSpace(c.Explanation) == ""
	}
	if e.Author == "" || len(e.Claims) == 0 || slices.ContainsFunc(e.Claims, vague) {
		return fmt.Errorf("%w: say who judges, what the check asserts and why it still holds", ErrInput)
	}
	n := slices.IndexFunc(items, func(i Item) bool { return i.Obligation.ID != "" && i.Obligation.ID == e.Obligation })
	if n < 0 {
		return fmt.Errorf("%w: the subject has no obligation %q", ErrInput, e.Obligation)
	}
	if _, err = x.equivalent(e, items[n].Obligation); err != nil {
		return err
	}
	if items[n].Proof.Subject == e.Subject && items[n].Applicability == Exact {
		return fmt.Errorf("%w: the check already ran on this subject", ErrInput)
	}
	e.Claims = slices.Clone(e.Claims)
	for i, c := range e.Claims {
		e.Claims[i] = Claim{Assertion: capture.Summary(c.Assertion), Explanation: capture.Summary(c.Explanation)}
	}
	if !slices.ContainsFunc(l.Equivalences, func(other Equivalence) bool { return digest(other) == digest(e) }) {
		l.Equivalences = append(l.Equivalences, e)
	}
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
