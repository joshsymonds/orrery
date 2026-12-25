package selection

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (in *Input) validate() error {
	if in.Now.IsZero() || in.Target.Repository == "" || in.Target.Destination == "" {
		return fmt.Errorf("%w: a decision needs a time, a repository and a destination", ErrInvalid)
	}
	if in.State.Target != (Target{}) && in.State.Target != in.Target {
		return fmt.Errorf("%w: the state belongs to %s", ErrInvalid, in.State.Target.Destination)
	}
	seen := map[string]bool{}
	for _, d := range in.Designs {
		r, ok := newRecord(d)
		if ok && seen[r.id] {
			return fmt.Errorf("%w: Design %s is given twice", ErrInvalid, r.id)
		}
		seen[r.id] = true
	}
	return in.validateScopes()
}

func (in *Input) validateScopes() error {
	for _, i := range in.Instructions {
		if i.Scope.Change != "" && i.Scope.Design == "" {
			return fmt.Errorf("%w: instruction %s names a Change without its Design", ErrInvalid, i.ID)
		}
	}
	for _, g := range in.Grants {
		if g.ID == "" || g.Design == "" || g.Destination == "" {
			return fmt.Errorf("%w: a grant needs an ID, a Design and a destination", ErrInvalid)
		}
	}
	for _, e := range in.Relations {
		if e.Source == "" || e.Of == e.With || e.Kind != Requires && e.Kind != Companion && e.Kind != Conflicts {
			return fmt.Errorf("%w: a relation needs a known kind, a source and two Changes", ErrInvalid)
		}
	}
	return nil
}

// selector holds one decision's inputs, projected and resolved.
type selector struct {
	*projection
	in    *Input
	rules *rules
}

func newSelector(in *Input) (*selector, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	r, err := newRules(in)
	if err != nil {
		return nil, err
	}
	s := &selector{project(in), in, r}
	for _, w := range s.ready {
		w.Blockers = append(w.Blockers, r.blockers(w, in.Now)...)
	}
	for _, w := range slices.Concat(s.ready, s.coming) {
		s.relate(w)
	}
	for _, w := range s.coming {
		switch {
		case w.Expected.IsZero():
			w.Uncertain = cmp.Or(w.Uncertain, "no arrival time is recorded")
		case !w.Expected.After(in.Now):
			w.Uncertain = cmp.Or(w.Uncertain, "expected at "+w.Expected.Format(time.RFC3339)+" and not here")
		}
	}
	return s, nil
}

// relate adds what the relations say about the work.
func (s *selector) relate(w *work) {
	for _, e := range s.in.Relations {
		if e.Kind == Requires && w.covers(e.Of) && !w.covers(e.With) {
			w.Dependencies = append(w.Dependencies, Dependency{e.With, s.shipped[e.With], e.Source, e.Reason})
		}
		if e.Kind == Companion && w.covers(e.With) && !e.Expected.IsZero() {
			w.Expected = e.Expected
		}
	}
}

// remember fixes the first readiness and deadline of each ready revision, and returns the state that holds them.
func (s *selector) remember() State {
	state := s.in.State
	state.Target = s.in.Target
	state.Ready = slices.Clone(state.Ready)
	for _, w := range s.ready {
		design := w.Covers[0].Design
		n := slices.IndexFunc(state.Ready, func(r Readiness) bool {
			return r.Design == design && r.Revision == w.Revision
		})
		if n < 0 {
			at := w.ReadyAt
			if at.IsZero() {
				at = s.in.Now
			}
			n = len(state.Ready)
			state.Ready = append(state.Ready, Readiness{design, w.Revision, at, time.Time{}})
		}
		r := &state.Ready[n]
		r.At = earliest(w.ReadyAt, r.At)
		r.Deadline = earliest(r.Deadline, r.At.Add(s.rules.at(w, s.in.Now).wait.value))
		w.ReadyAt, w.Deadline = r.At, r.Deadline
	}
	return state
}

// Decide projects the queue of one target, keeps or freezes its batch, and says what the timing rules call for. The
// caller persists the State before it acts. Decide changes nothing in the Input.
func Decide(in Input) (Decision, State, error) {
	in.Now = in.Now.UTC().Round(0)
	s, err := newSelector(&in)
	if err != nil {
		return Decision{}, State{}, err
	}
	state := s.remember()
	d := Decision{Target: in.Target, At: in.Now}
	if state.Batch != nil && s.recorded(state.Batch) {
		if state, err = Finish(state, state.Batch.ID, Released); err != nil {
			return Decision{}, State{}, err
		}
	}
	if state.Batch == nil {
		s.choose(&d, &state)
	}
	if state.Batch != nil {
		s.hold(&d, state.Batch)
		if in.State.Batch == nil || in.State.Batch.ID != state.Batch.ID {
			in.State = state
			s.obligations = project(&in).obligations
		}
	}
	d.Queue = s.queue()
	return d, state, nil
}

// recorded reports whether the Designs' own receipts confirm the whole batch at the target.
func (s *selector) recorded(b *Batch) bool {
	return !slices.ContainsFunc(b.Members, func(m Member) bool {
		return slices.ContainsFunc(m.Covers, func(c Covered) bool {
			return !s.published[candidateRef{c.Design, c.Candidate}]
		})
	})
}

func (s *selector) queue() Queue {
	q := Queue{Obligations: s.obligations}
	merged := s.merge()
	slices.SortStableFunc(merged, older)
	for _, w := range merged {
		q.Ready = append(q.Ready, w.Entry)
	}
	for _, w := range s.coming {
		q.Coming = append(q.Coming, w.Entry)
	}
	return q
}

func older(a, b *work) int {
	return cmp.Or(a.ReadyAt.Compare(b.ReadyAt), cmp.Compare(a.name(), b.name()))
}

// merge joins unblocked work of several Designs that is the same commit. Blocked work stays apart, so that what stops one
// Design does not stop another, and so does work that a relation keeps out of one batch.
func (s *selector) merge() []*work {
	var out []*work
	for _, w := range s.ready {
		n := slices.IndexFunc(out, func(o *work) bool {
			return o.Revision == w.Revision && len(o.Blockers) == 0 && len(w.Blockers) == 0 &&
				s.conflict([]*work{o, w}) == nil
		})
		if n < 0 {
			joined := *w
			joined.Covers, joined.granted = slices.Clone(w.Covers), slices.Clone(w.granted)
			joined.Dependencies = slices.Clone(w.Dependencies)
			out = append(out, &joined)
			continue
		}
		o := out[n]
		o.Covers = append(o.Covers, w.Covers...)
		o.granted = append(o.granted, w.granted...)
		o.Dependencies = append(o.Dependencies, w.Dependencies...)
		o.ReadyAt, o.Deadline = earliest(o.ReadyAt, w.ReadyAt), earliest(o.Deadline, w.Deadline)
		o.Uncertain = cmp.Or(o.Uncertain, w.Uncertain)
	}
	return out
}

// conflict returns the relation that keeps a group from sharing a batch.
func (s *selector) conflict(group []*work) *Relation {
	for n, e := range s.in.Relations {
		if e.Kind == Conflicts && covered(group, e.Of) && covered(group, e.With) {
			return &s.in.Relations[n]
		}
	}
	return nil
}

func covered(group []*work, ref ChangeRef) bool {
	return slices.ContainsFunc(group, func(w *work) bool { return w.covers(ref) })
}

// unmet returns the first requirement of the group that neither the group nor the target has.
func (s *selector) unmet(group []*work) *Relation {
	for n, e := range s.in.Relations {
		if e.Kind == Requires && covered(group, e.Of) && !covered(group, e.With) && !s.shipped[e.With] {
			return &s.in.Relations[n]
		}
	}
	return nil
}

func pair(e *Relation) string {
	text := e.Of.Design + "/" + e.Of.Change + " and " + e.With.Design + "/" + e.With.Change
	if e.Reason != "" {
		text += ": " + e.Reason
	}
	return text + " (" + e.Source + ")"
}

func requirement(e *Relation) string {
	text := e.Of.Design + "/" + e.Of.Change + " requires " + e.With.Design + "/" + e.With.Change
	if e.Reason != "" {
		text += ": " + e.Reason
	}
	return text + " (" + e.Source + ")"
}

// closure is the work and everything eligible that it requires, or the reason that the whole cannot ship.
func (s *selector) closure(w *work, eligible []*work) ([]*work, *Blocker) {
	group := []*work{w}
	for {
		e := s.unmet(group)
		if e == nil {
			break
		}
		n := slices.IndexFunc(eligible, func(o *work) bool { return o.covers(e.With) })
		if n < 0 {
			return nil, &Blocker{BlockedDependency, requirement(e)}
		}
		group = append(group, eligible[n])
	}
	if e := s.conflict(group); e != nil {
		return nil, &Blocker{BlockedConflict, "requires what it conflicts with, " + pair(e)}
	}
	if n := s.rules.limit(group, s.in.Now); n > 0 && len(group) > n {
		return nil, &Blocker{
			BlockedLimit,
			fmt.Sprintf("%d entries must ship together and the limit is %d", len(group), n),
		}
	}
	if _, ok := s.rules.clear(group, s.in.Now); !ok {
		return nil, &Blocker{BlockedWindow, "no opening while its authority lasts"}
	}
	return group, nil
}

// unit is the smallest group that can ship, with when it may and how old it is.
type unit struct {
	group    []*work
	opening  time.Time
	oldest   *work
	deadline time.Time
}

// units returns the eligible groups, first to go first, and records on the ready work why the rest are not eligible.
func (s *selector) units() []unit {
	eligible := s.merge()
	eligible = slices.DeleteFunc(eligible, func(w *work) bool { return len(w.Blockers) > 0 })
	for {
		// Judge each against the same set, so that every member of an impossible group gives the group's own reason.
		faults := map[*work]*Blocker{}
		for _, w := range eligible {
			if _, b := s.closure(w, eligible); b != nil {
				faults[w] = b
			}
		}
		if len(faults) == 0 {
			break
		}
		for w, b := range faults {
			s.exclude(w, *b)
		}
		eligible = slices.DeleteFunc(eligible, func(w *work) bool { return faults[w] != nil })
	}
	out := make([]unit, 0, len(eligible))
	for _, w := range eligible {
		group, _ := s.closure(w, eligible)
		u := unit{group: group, oldest: slices.MinFunc(group, older)}
		u.opening, _ = s.rules.clear(group, s.in.Now)
		for _, m := range group {
			u.deadline = earliest(u.deadline, m.Deadline)
		}
		out = append(out, u)
	}
	slices.SortStableFunc(out, func(a, b unit) int {
		return cmp.Or(a.opening.Compare(b.opening), older(a.oldest, b.oldest), cmp.Compare(len(a.group), len(b.group)))
	})
	return out
}

func (s *selector) exclude(merged *work, b Blocker) {
	for _, w := range s.ready {
		if w.Revision == merged.Revision && len(w.Blockers) == 0 && merged.contains(w.Covers[0]) {
			w.Blockers = append(w.Blockers, b)
		}
	}
}

// choose freezes the next batch into the state, or explains why there is none.
func (s *selector) choose(d *Decision, state *State) {
	units := s.units()
	if len(units) == 0 {
		s.stuck(d)
		return
	}
	first := units[0]
	d.Companions = s.companions(first)
	d.Rules = s.rules.explain(first.group, s.in.Now)
	if n := slices.IndexFunc(d.Companions, func(c CompanionDecision) bool { return c.Waiting }); n >= 0 {
		e := d.Companions[n].Relation
		d.Action = Waiting
		d.Why = fmt.Sprintf("%s waits for %s/%s until %s", first.oldest.name(), e.With.Design, e.With.Change,
			first.deadline.Format(time.RFC3339))
		// A hold that ends or an instruction that begins can release the work before its deadline.
		d.Wake = earliest(first.deadline, s.rules.edge(s.in.Now))
		return
	}
	group := s.fill(first, units[1:])
	slices.SortFunc(group, older)
	state.Sequence++
	b := &Batch{ID: fmt.Sprintf("batch-%d", state.Sequence), FrozenAt: s.in.Now}
	for _, w := range group {
		b.Members = append(b.Members, Member{w.Revision, w.Covers, w.ReadyAt, w.Deadline})
	}
	b.Why = first.oldest.name() + " is the oldest eligible work and waits for nothing"
	if first.oldest.Deadline.After(first.oldest.ReadyAt) && !s.in.Now.Before(first.deadline) {
		b.Why = first.oldest.name() + " reached its deadline of " + first.deadline.Format(time.RFC3339)
	}
	state.Batch = b
}

// stuck explains a target with no eligible work.
func (s *selector) stuck(d *Decision) {
	d.Action, d.Why = Idle, "nothing is ready"
	if len(s.ready) == 0 {
		return
	}
	d.Action, d.Wake = Blocked, s.wake()
	oldest := slices.MinFunc(s.ready, older)
	d.Rules = s.rules.explain([]*work{oldest}, s.in.Now)
	d.Why = oldest.name() + " is ready and blocked by " + list(oldest.Blockers)
}

func list(blockers []Blocker) string {
	out := make([]string, 0, len(blockers))
	for _, b := range blockers {
		out = append(out, string(b.Kind)+" ("+b.Detail+")")
	}
	return strings.Join(out, ", ")
}

// wake is the first time at which time alone lets some blocked ready work go.
func (s *selector) wake() time.Time {
	var next time.Time
	for _, w := range s.ready {
		if slices.ContainsFunc(w.Blockers, func(b Blocker) bool { return b.Kind == BlockedLimit }) {
			next = earliest(next, s.rules.edge(s.in.Now))
		}
		if !timed(w.Blockers) {
			continue
		}
		if t, ok := s.rules.clear([]*work{w}, s.in.Now); ok && t.After(s.in.Now) {
			next = earliest(next, t)
		}
	}
	return next
}

// timed reports whether time alone could remove every blocker.
func timed(blockers []Blocker) bool {
	return !slices.ContainsFunc(blockers, func(b Blocker) bool {
		return b.Kind != BlockedHold && b.Kind != BlockedAuthority && b.Kind != BlockedWindow
	})
}

// companions judges each companion named for the group.
func (s *selector) companions(u unit) []CompanionDecision {
	var out []CompanionDecision
	for _, e := range s.in.Relations {
		if e.Kind != Companion || !covered(u.group, e.Of) {
			continue
		}
		why := s.implausible(u, e)
		c := CompanionDecision{Relation: e, Waiting: why == "", Why: why}
		if c.Waiting {
			c.Why = "it can still arrive before the deadline"
		}
		out = append(out, c)
	}
	return out
}

// implausible says why the group does not wait for a companion, or nothing when it does.
func (s *selector) implausible(u unit, e Relation) string {
	switch {
	case covered(u.group, e.With):
		return "it is in this batch"
	case s.shipped[e.With]:
		return "the target already has it"
	case !s.in.Now.Before(u.deadline):
		return "the deadline has passed"
	case e.Expected.After(u.deadline):
		return "it is expected after the deadline"
	}
	all := slices.Concat(s.ready, s.coming)
	n := slices.IndexFunc(all, func(w *work) bool { return w.covers(e.With) })
	if n < 0 {
		return "no open Design is bringing it to this target"
	}
	w := all[n]
	joined := append(slices.Clone(u.group), w)
	if w.paused {
		return "its Design is not active"
	}
	if c := s.conflict(joined); c != nil {
		return "they conflict, " + pair(c)
	}
	if limit := s.rules.limit(joined, s.in.Now); limit > 0 && len(joined) > limit {
		return "the batch has no room for it"
	}
	if n < len(s.ready) && len(w.Blockers) == 0 {
		return "it is ready, and joins unless that delays this work"
	}
	return ""
}

// fill adds the other groups that delay nothing. The first group's companions go first, and then the oldest.
func (s *selector) fill(first unit, rest []unit) []*work {
	named := func(u unit) int {
		for _, e := range s.in.Relations {
			if e.Kind == Companion && covered(first.group, e.Of) && covered(u.group, e.With) {
				return 0
			}
		}
		return 1
	}
	rest = slices.Clone(rest)
	slices.SortStableFunc(rest, func(a, b unit) int { return cmp.Compare(named(a), named(b)) })
	group := first.group
	for _, u := range rest {
		if named(u) == 1 && slices.ContainsFunc(s.companions(u), func(c CompanionDecision) bool { return c.Waiting }) {
			continue
		}
		joined := slices.Clone(group)
		for _, w := range u.group {
			if !slices.Contains(joined, w) {
				joined = append(joined, w)
			}
		}
		limit := s.rules.limit(joined, s.in.Now)
		at, ok := s.rules.clear(joined, s.in.Now)
		if limit > 0 && len(joined) > limit || s.conflict(joined) != nil || !ok || at.After(first.opening) {
			continue
		}
		group = joined
	}
	return group
}

// hold explains the frozen batch.
func (s *selector) hold(d *Decision, b *Batch) {
	d.Batch = b
	group, blockers := s.members(b)
	d.Rules = s.rules.explain(group, s.in.Now)
	at, ok := s.rules.clear(group, s.in.Now)
	switch {
	case len(blockers) > 0:
		d.Action, d.Why = Blocked, b.ID+" is frozen and blocked by "+list(blockers)
		if ok && timed(blockers) {
			d.Wake = at
		}
	case !ok:
		d.Action, d.Why = Blocked, b.ID+" has no opening while its authority lasts"
	case at.After(s.in.Now):
		d.Action, d.Wake = Scheduled, at
		d.Why = b.ID + ": " + b.Why + ", and the next opening is " + at.Format(time.RFC3339)
	default:
		d.Action, d.Why = Proceed, b.ID+": "+b.Why
	}
}

// members returns the batch's work that still awaits publication, and what stops it now apart from a closed window.
func (s *selector) members(b *Batch) ([]*work, []Blocker) {
	var group []*work
	var blockers []Blocker
	for _, m := range b.Members {
		for _, c := range m.Covers {
			if s.published[candidateRef{c.Design, c.Candidate}] {
				continue
			}
			n := slices.IndexFunc(s.ready, func(w *work) bool {
				return w.Revision == m.Revision && w.Covers[0].Design == c.Design &&
					w.Covers[0].Candidate == c.Candidate
			})
			if n < 0 {
				blockers = append(blockers, Blocker{
					BlockedMember,
					c.Design + "/" + c.Candidate + " is no longer the accepted work; dissolve the batch to select again",
				})
				continue
			}
			w := s.ready[n]
			group = append(group, w)
			blockers = append(blockers, w.Blockers...)
		}
	}
	if e := s.conflict(group); e != nil {
		blockers = append(blockers, Blocker{BlockedConflict, pair(e) + "; dissolve the batch to select again"})
	}
	if e := s.unmet(group); e != nil && !b.covers(e.With) {
		blockers = append(blockers, Blocker{BlockedDependency, requirement(e)})
	}
	return group, blockers
}

// Validate checks, immediately before an external effect, that timing still permits the frozen batch. It needs current
// records and the persisted State. A refusal is a *RefusedError. Nil is not authority: the caller still establishes
// acceptance of the exact assembly and performs its own authorization.
func Validate(in Input, e Effect) error {
	in.Now = in.Now.UTC().Round(0)
	s, err := newSelector(&in)
	if err != nil {
		return err
	}
	b := in.State.Batch
	if b == nil || b.ID != e.Batch {
		return fmt.Errorf("%w: %q", ErrBatch, e.Batch)
	}
	var refusal RefusedError
	if e.AcceptedBase != e.ObservedBase {
		refusal.Blockers = append(refusal.Blockers, Blocker{
			BlockedBase,
			fmt.Sprintf(
				"accepted on %q and the target is at %q; accept a new assembly",
				e.AcceptedBase,
				e.ObservedBase,
			),
		})
	}
	group, blockers := s.members(b)
	refusal.Blockers = append(refusal.Blockers, blockers...)
	at, ok := s.rules.clear(group, in.Now)
	for _, w := range group {
		if closed := s.rules.closed(w, in.Now); closed != nil {
			refusal.Blockers = append(refusal.Blockers, *closed)
		}
	}
	if len(refusal.Blockers) == 0 {
		return nil
	}
	if ok && timed(refusal.Blockers) {
		refusal.Wake = at
	}
	return &refusal
}

// Check applies the rules of the target to published work, whose membership was settled when its batch was frozen. It
// asks again about the holds, the publisher, the authority and the windows of every covered Candidate. Restoring earlier
// software is held back only by a hold, and granted then says whether every Candidate still has its grant. A refusal is
// a *RefusedError.
func Check(in Input, covers []Covered, restoring bool) (granted bool, err error) {
	in.Now = in.Now.UTC().Round(0)
	if failure := in.validate(); failure != nil {
		return false, failure
	}
	r, err := newRules(&in)
	if err != nil {
		return false, err
	}
	group := make([]*work, 0, len(covers))
	refusal := &RefusedError{}
	granted = true
	for _, c := range covers {
		w := &work{Entry: Entry{Covers: []Covered{c}}, granted: []bool{true}}
		group = append(group, w)
		for _, b := range r.blockers(w, in.Now) {
			granted = granted && b.Kind != BlockedAuthority
			if !restoring || b.Kind == BlockedHold {
				refusal.Blockers = append(refusal.Blockers, b)
			}
		}
		if b := r.closed(w, in.Now); b != nil && !restoring {
			refusal.Blockers = append(refusal.Blockers, *b)
		}
	}
	switch {
	case len(refusal.Blockers) == 0:
		return granted, nil
	case restoring:
		refusal.Wake = r.edge(in.Now)
	case timed(refusal.Blockers):
		refusal.Wake, _ = r.clear(group, in.Now)
	}
	return granted, refusal
}

// Finish ends the frozen batch. Released records what the target now has. Dissolved returns the members to the queue
// with the readiness and the deadlines they had. Finish changes nothing in the State it is given.
func Finish(s State, batch string, outcome Outcome) (State, error) {
	if outcome != Released && outcome != Dissolved {
		return State{}, fmt.Errorf("%w: outcome %q", ErrInvalid, outcome)
	}
	if s.Batch == nil || s.Batch.ID != batch {
		return State{}, fmt.Errorf("%w: %q", ErrBatch, batch)
	}
	members := s.Batch.Members
	s.Batch = nil
	if outcome == Dissolved {
		return s, nil
	}
	s.Shipped, s.Ready = slices.Clone(s.Shipped), slices.Clone(s.Ready)
	for _, m := range members {
		for _, c := range m.Covers {
			for _, id := range c.Changes {
				if e := (Shipped{c.Design, id, m.Revision}); !slices.Contains(s.Shipped, e) {
					s.Shipped = append(s.Shipped, e)
				}
			}
			s.Ready = slices.DeleteFunc(s.Ready, func(r Readiness) bool {
				return r.Design == c.Design && r.Revision == m.Revision
			})
		}
	}
	return s, nil
}
