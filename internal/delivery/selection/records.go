package selection

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	phaseBlocked = "blocked"
	// checkSlot is the position of the command's index in a local release check's Observation ID.
	checkSlot = 2
)

// record reads one Design as the controller wrote it.
type record struct {
	*v1.Design
	id string
}

func newRecord(d *v1.Design) (record, bool) {
	if len(d.GetAgreements()) == 0 {
		return record{}, false
	}
	return record{Design: d, id: d.Agreements[len(d.Agreements)-1].DesignId}, true
}

func (r record) agreement() *v1.AgreeRequest { return r.Agreements[len(r.Agreements)-1] }

func (r record) closed() bool {
	return r.Delivered != nil || r.Execution == v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN
}

func (r record) change(id string) *v1.Change {
	return find(r.Changes, func(c *v1.Change) bool { return c.Commission.GetId() == id })
}

func (r record) candidate(id string) *v1.Candidate {
	return find(r.Candidates, func(k *v1.Candidate) bool { return k.Submission.GetId() == id })
}

func (r record) release(id string) *v1.Release {
	return find(r.Releases, func(e *v1.Release) bool { return e.Candidate == id })
}

func find[T any](all []*T, match func(*T) bool) *T {
	if i := slices.IndexFunc(all, match); i >= 0 {
		return all[i]
	}
	return nil
}

func (r record) acceptanceOnly(ch *v1.Change) bool {
	return !obligation.Publishes(r.agreement(), ch.Commission)
}

// submitted reports whether every Change of the Candidate still points at it.
func (r record) submitted(k *v1.Candidate) bool {
	return !slices.ContainsFunc(k.Submission.Changes, func(id string) bool {
		return r.change(id).GetCandidate() != k.Submission.Id
	})
}

func (r record) applicable(k *v1.Candidate) bool {
	return k.Generation == r.Generation || k.RetainedGeneration == r.Generation
}

func (r record) review(k *v1.Candidate) *v1.Review {
	for _, e := range slices.Backward(r.Reviews) {
		if e.Candidate == k.Submission.Id && e.Generation == k.Generation {
			return e
		}
	}
	return nil
}

func (r record) reviewed(e *v1.Review) time.Time {
	if at := e.GetSealed(); at != 0 {
		return instant(at)
	}
	var at time.Time
	for _, h := range r.History {
		if h.Cause == "return" && h.Actor == e.GetExecution() {
			at = later(at, instant(h.UnixMillis))
		}
	}
	return at
}

func instant(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

// slot matches an Observation to the nth occurrence of its command among the checks required now. It is negative when
// the current agreement no longer requires that command.
func (r record) slot(o *v1.Observation) int {
	fields := strings.Split(o.Id, "/")
	if len(fields) <= checkSlot || o.Generation < 1 || o.Generation > int64(len(r.Agreements)) {
		return -1
	}
	n, err := strconv.Atoi(fields[checkSlot])
	if err != nil {
		return -1
	}
	return Slot(r.Agreements[o.Generation-1].Checks, n, r.agreement().Checks)
}

// Slot maps the nth command of one list of checks to the same occurrence of that command in another. It is negative
// when there is none.
func Slot(commands []string, n int, required []string) int {
	if n < 0 || n >= len(commands) {
		return -1
	}
	nth := 0
	for _, c := range commands[:n] {
		if c == commands[n] {
			nth++
		}
	}
	for i, c := range required {
		if c != commands[n] {
			continue
		}
		if nth == 0 {
			return i
		}
		nth--
	}
	return -1
}

// Checks returns the last Observation of each mandatory check of a Candidate, or nil where it is pending.
func Checks(d *v1.Design, k *v1.Candidate) []*v1.Observation {
	r, _ := newRecord(d)
	return r.latest(k)
}

func (r record) latest(k *v1.Candidate) []*v1.Observation {
	latest := make([]*v1.Observation, len(r.agreement().Checks))
	for _, o := range r.Observations {
		if !slices.Contains(k.Checks, o.Id) {
			continue
		}
		if n := r.slot(o); n >= 0 {
			latest[n] = o
		}
	}
	return latest
}

// Accepted reports whether a Candidate is current, accepted by its Review and checked. It is the one rule by which the
// controller continues with a Candidate and by which the Candidate is ready to ship.
func Accepted(d *v1.Design, k *v1.Candidate) bool {
	r, ok := newRecord(d)
	if !ok || k == nil {
		return false
	}
	blockers, _ := r.readiness(k)
	return !slices.ContainsFunc(blockers, unaccepted)
}

// checks returns why the Candidate's mandatory checks are not satisfied, and when the last of them was recorded.
func (r record) checks(k *v1.Candidate) ([]Blocker, time.Time) {
	required := r.agreement().Checks
	var blockers []Blocker
	var last time.Time
	for n, o := range r.latest(k) {
		switch {
		case o == nil:
			blockers = append(blockers, Blocker{BlockedCheck, "pending: " + required[n]})
		case !Passed(k, o):
			blockers = append(blockers, Blocker{BlockedCheck, "failed: " + required[n] + " (" + o.Id + ")"})
		default:
			last = later(last, instant(o.UnixMillis))
		}
	}
	return blockers, last
}

// Passed reports whether an Observation is a pass of one of the Candidate's mandatory checks.
func Passed(k *v1.Candidate, o *v1.Observation) bool {
	subject := o.Evidence.GetSubject()
	return o.Actor == "controller" && subject.GetKind() == v1.SubjectKind_SUBJECT_KIND_CANDIDATE &&
		subject.GetId() == k.Submission.Id && o.Generation >= k.Generation && o.ExitCode != nil && *o.ExitCode == 0 &&
		o.Revision == k.Revision
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// readiness returns why the Candidate is not independently accepted and checked, or when it became so. The time is zero
// when the records do not hold it.
func (r record) readiness(k *v1.Candidate) ([]Blocker, time.Time) {
	var blockers []Blocker
	if !r.submitted(k) {
		blockers = append(blockers, Blocker{BlockedAgreement, "superseded as the current work of a Change"})
	}
	if !r.applicable(k) {
		blockers = append(blockers, Blocker{
			BlockedAgreement,
			fmt.Sprintf("assessed against generation %d of %d", k.Generation, r.Generation),
		})
	}
	verdict := r.review(k)
	switch verdict.GetConclusion() {
	case v1.Conclusion_CONCLUSION_ACCEPTED:
	case v1.Conclusion_CONCLUSION_CHANGES_REQUESTED:
		blockers = append(blockers, Blocker{BlockedReview, "changes requested"})
	case v1.Conclusion_CONCLUSION_INCONCLUSIVE:
		blockers = append(blockers, Blocker{BlockedReview, "inconclusive"})
	case v1.Conclusion_CONCLUSION_UNSPECIFIED:
		blockers = append(blockers, Blocker{BlockedReview, "pending"})
	}
	failed, checked := r.checks(k)
	blockers = append(blockers, failed...)
	for _, id := range k.Submission.Changes {
		if ch := r.change(id); ch != nil && r.acceptanceOnly(ch) {
			blockers = append(blockers, Blocker{BlockedScope, "includes " + id + ", agreed only through acceptance"})
		}
	}
	reviewed := r.reviewed(verdict)
	if len(blockers) > 0 || reviewed.IsZero() || checked.IsZero() && len(r.agreement().Checks) > 0 {
		return blockers, time.Time{}
	}
	return nil, later(reviewed, checked)
}

// destinations are those that the records ask for, in their order.
func (r record) destinations(k *v1.Candidate) []string {
	if e := r.release(k.GetSubmission().GetId()); k != nil && e != nil {
		return e.Destinations
	}
	if named := k.GetSubmission().GetDestinations(); len(named) > 0 {
		return named
	}
	return r.agreement().Destinations
}

// granted reports whether the records themselves authorize the destination.
func (r record) granted(k *v1.Candidate, destination string) bool {
	if e := r.release(k.Submission.Id); e != nil {
		return slices.Contains(e.Destinations, destination)
	}
	return slices.Contains(r.destinations(k), destination) && slices.Contains(r.agreement().Destinations, destination)
}

// effect is the latest publication attempt of the Candidate at the destination.
func (r record) effect(candidate, destination string) *v1.Effect {
	var last *v1.Effect
	for _, e := range r.release(candidate).GetAttempts() {
		if e.Destination == destination {
			last = e
		}
	}
	return last
}

// work is an Entry with what the public one does not show.
type work struct {
	Entry
	repository string
	// granted holds, for each covered Candidate, whether the records grant the target.
	granted []bool
	// paused is a member's Design that starts no work now.
	paused bool
}

func (w *work) covers(ref ChangeRef) bool {
	return slices.ContainsFunc(w.Covers, func(c Covered) bool {
		return c.Design == ref.Design && slices.Contains(c.Changes, ref.Change)
	})
}

func (w *work) contains(one Covered) bool {
	return slices.ContainsFunc(w.Covers, func(c Covered) bool {
		return c.Design == one.Design && c.Candidate == one.Candidate
	})
}

func (w *work) block(kind BlockerKind, detail string) {
	w.Blockers = append(w.Blockers, Blocker{Kind: kind, Detail: detail})
}

func (w *work) name() string {
	names := make([]string, 0, len(w.Covers))
	for _, c := range w.Covers {
		names = append(names, c.Design+"/"+cmp.Or(c.Candidate, strings.Join(c.Changes, ",")))
	}
	return strings.Join(names, " and ")
}

// projection is the target's queue before any timing rule applies.
type projection struct {
	ready, coming []*work
	obligations   []Obligation
	// shipped holds each Change that has ever reached the target, and published each Candidate confirmed there.
	shipped   map[ChangeRef]bool
	published map[candidateRef]bool
}

type candidateRef struct{ design, candidate string }

// project reads every Design. It fixes no time that the records do not hold.
func project(in *Input) *projection {
	p := &projection{shipped: map[ChangeRef]bool{}, published: map[candidateRef]bool{}}
	for _, s := range in.State.Shipped {
		p.shipped[ChangeRef{s.Design, s.Change}] = true
	}
	for _, ref := range in.Met {
		p.shipped[ref] = true
	}
	for _, c := range in.Excused {
		p.published[candidateRef{c.Design, c.Candidate}] = true
	}
	records := make([]record, 0, len(in.Designs))
	for _, d := range in.Designs {
		if r, ok := newRecord(d); ok && r.agreement().Repository == in.Target.Repository {
			records = append(records, r)
		}
	}
	slices.SortFunc(records, func(a, b record) int { return cmp.Compare(a.id, b.id) })
	for _, r := range records {
		p.releases(in, r)
		if !r.closed() {
			p.changes(in, r)
			p.owes(in, r)
		}
	}
	return p
}

func (p *projection) releases(in *Input, r record) {
	for _, k := range r.Candidates {
		confirmed := r.effect(k.Submission.Id, in.Target.Destination).GetConfirmed()
		inBatch := len(k.Submission.Changes) > 0
		for _, id := range k.Submission.Changes {
			inBatch = inBatch && slices.Contains(in.State.Shipped, Shipped{r.id, id, k.Revision})
		}
		if !confirmed && !inBatch {
			continue
		}
		p.published[candidateRef{r.id, k.Submission.Id}] = true
		for _, id := range k.Submission.Changes {
			p.shipped[ChangeRef{r.id, id}] = true
		}
	}
}

func (p *projection) changes(in *Input, r record) {
	seen := map[string]bool{}
	for _, ch := range r.Changes {
		k := r.candidate(ch.Candidate)
		if k == nil && r.acceptanceOnly(ch) || k != nil && r.unpublishable(k) || !targeted(in, r, k) {
			continue
		}
		w := &work{
			Entry:      Entry{Covers: []Covered{{Design: r.id, Changes: []string{ch.Commission.Id}}}, Phase: ch.Phase},
			repository: r.agreement().Repository,
			paused:     r.Execution != v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE,
		}
		if k == nil {
			w.engineering(r, ch)
			p.coming = append(p.coming, w)
			continue
		}
		id := k.Submission.Id
		if seen[id] || p.published[candidateRef{r.id, id}] {
			continue
		}
		seen[id] = true
		p.candidate(in, r, k, w)
	}
}

// unpublishable reports that every Change of the Candidate stops at acceptance.
func (r record) unpublishable(k *v1.Candidate) bool {
	return !slices.ContainsFunc(k.Submission.Changes, func(id string) bool {
		ch := r.change(id)
		return ch != nil && !r.acceptanceOnly(ch)
	})
}

// targeted reports whether the work is meant for the target. Work with no destination yet may still get this one.
func targeted(in *Input, r record, k *v1.Candidate) bool {
	named := r.destinations(k)
	granted := false
	for _, g := range in.Grants {
		if g.Design == r.id && (g.Candidate == "" || g.Candidate == k.GetSubmission().GetId()) {
			granted = true
			if g.Destination == in.Target.Destination {
				return true
			}
		}
	}
	return slices.Contains(named, in.Target.Destination) || len(named) == 0 && !granted
}

func (p *projection) candidate(in *Input, r record, k *v1.Candidate, w *work) {
	w.Covers[0] = Covered{r.id, k.Submission.Id, slices.Clone(k.Submission.Changes)}
	w.Revision = k.Revision
	w.granted = []bool{r.granted(k, in.Target.Destination)}
	if w.paused {
		w.block(BlockedExecution, r.id+" is not active")
	}
	if e := r.effect(k.Submission.Id, in.Target.Destination); e != nil && !e.Confirmed {
		w.Uncertain = "an earlier publication is unconfirmed: " + e.Uncertainty
	}
	blockers, at := r.readiness(k)
	w.Blockers = append(w.Blockers, blockers...)
	if len(blockers) > 0 {
		w.waits(r)
		p.coming = append(p.coming, w)
		return
	}
	w.ReadyAt = at
	p.ready = append(p.ready, w)
}

func (w *work) engineering(r record, ch *v1.Change) {
	if w.paused {
		w.block(BlockedExecution, r.id+" is not active")
	}
	if ch.Generation != r.Generation {
		w.block(BlockedAgreement, fmt.Sprintf("commissioned at generation %d of %d", ch.Generation, r.Generation))
	}
	detail := "no Candidate submitted"
	if ch.Phase == phaseBlocked {
		detail = "the Engineer is blocked"
	}
	w.block(BlockedWork, detail)
	w.waits(r)
}

// waits shows what the Engineers of unready work recorded that they wait for.
func (w *work) waits(r record) {
	for _, id := range w.Covers[0].Changes {
		for _, e := range r.Waits {
			if engineer := r.change(id).GetEngineer(); engineer != "" && !e.Satisfied && e.Recipient == engineer {
				w.block(BlockedWork, id+" waits for "+cmp.Or(e.Reason.GetChange(), e.Reason.GetEvent()))
			}
		}
	}
}

// owes lists what the Design has left, whatever this target ships.
func (p *projection) owes(in *Input, r record) {
	for _, ch := range r.Changes {
		if obligation.Owed(r.Design) {
			// Its own audience says what is owed, whatever is authorized. The caller has that.
			continue
		}
		if !r.acceptanceOnly(ch) {
			p.owesRelease(in, r, ch)
		} else if !r.met(ch) {
			p.obligations = append(p.obligations, Obligation{
				Design: r.id, Change: ch.Commission.Id, Owed: OwedAcceptance,
			})
		}
	}
	p.obligations = append(p.obligations, Obligation{Design: r.id, Owed: OwedFulfillment})
}

// met reports whether a Change agreed only through acceptance is accepted.
func (r record) met(ch *v1.Change) bool {
	k := r.candidate(ch.Candidate)
	if k == nil {
		return false
	}
	blockers, _ := r.readiness(k)
	return !slices.ContainsFunc(blockers, unaccepted)
}

func (p *projection) owesRelease(in *Input, r record, ch *v1.Change) {
	k := r.candidate(ch.Candidate)
	destinations := slices.Clone(r.destinations(k))
	for _, g := range in.Grants {
		if g.Design == r.id && (g.Candidate == "" || g.Candidate == ch.Candidate) {
			destinations = append(destinations, g.Destination)
		}
	}
	if len(destinations) == 0 {
		destinations = []string{""}
	}
	for n, d := range destinations {
		here := d == in.Target.Destination
		if slices.Contains(destinations[:n], d) || r.effect(ch.Candidate, d).GetConfirmed() ||
			here && p.published[candidateRef{r.id, ch.Candidate}] {
			continue
		}
		o := Obligation{Design: r.id, Change: ch.Commission.Id, Owed: OwedRelease, Destination: d}
		if b := in.State.Batch; here && b != nil && b.holds(r.id, ch.Candidate) {
			o.Batch = b.ID
		}
		p.obligations = append(p.obligations, o)
	}
}

func unaccepted(b Blocker) bool { return b.Kind != BlockedScope }

func (b *Batch) covers(ref ChangeRef) bool {
	return slices.ContainsFunc(b.Members, func(m Member) bool {
		w := work{Entry: Entry{Covers: m.Covers}}
		return w.covers(ref)
	})
}

func (b *Batch) holds(design, candidate string) bool {
	return slices.ContainsFunc(b.Members, func(m Member) bool {
		return slices.ContainsFunc(m.Covers, func(c Covered) bool {
			return c.Design == design && c.Candidate == candidate
		})
	})
}
