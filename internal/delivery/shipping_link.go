package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ships reports whether a record can affect when software is published.
func (s *state) ships() bool {
	if len(s.Agreements) == 0 {
		return false
	}
	return len(s.agreement().Destinations) > 0 || len(s.Grants) > 0 || len(s.Relations) > 0 ||
		len(s.Instructions) > 0 || len(s.Releases) > 0 || s.owesPublication()
}

// wakeLane asks for a new release decision when something it reads changed.
// The digest saves the repository's lane from every unrelated note.
func (c *Controller) wakeLane(s *state) {
	if !s.ships() {
		return
	}
	id := laneID(s.agreement().Repository)
	c.lanes.Store(id, s.agreement().Repository)
	sum := s.shippingInputs()
	if last, ok := c.shippable.Swap(s.id, sum); !ok || last != sum {
		c.wakeDesign(id)
	}
}

// shippingInputs is a digest of everything a lane reads of one record.
func (s *state) shippingInputs() [sha256.Size]byte {
	parts := &v1.Design{
		Agreements:   s.Agreements,
		Environment:  s.Environment,
		Generation:   s.Generation,
		Execution:    s.Execution,
		Delivered:    s.Delivered,
		Changes:      s.Changes,
		Candidates:   s.Candidates,
		Releases:     s.Releases,
		Relations:    s.Relations,
		Instructions: s.Instructions,
		Grants:       s.Grants,
		Reviews:      s.Reviews,
		Audience:     s.Audience,
		Incidents:    s.Incidents,
	}
	for _, n := range s.Notices {
		if n.Forwarded != nil {
			parts.Notices = append(parts.Notices, n)
		}
	}
	for _, a := range s.Attempts {
		if a.Origin == hostedOrigin {
			parts.Attempts = append(parts.Attempts, a)
		}
	}
	for _, r := range s.Releases {
		if i := s.invocation(r.Execution); i.GetState() == running {
			parts.Invocations = append(parts.Invocations, &v1.Invocation{Id: i.Id})
		}
	}
	if b := s.combination(); b != nil {
		// Why a combination cannot be assembled is no part of its Design.
		parts.History = []*v1.HistoryEntry{{Detail: b.Detail}}
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(parts)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(data)
}

func (c *Controller) repository(lane string) string {
	value, ok := c.lanes.Load(lane)
	if !ok {
		return ""
	}
	name, valid := value.(string)
	if !valid {
		return ""
	}
	return name
}

// shipments advances what this record owes to its Releases.
func (c *Controller) shipments(ctx context.Context, s *state) error {
	defer c.armRollouts(s)
	c.wakeLane(s)
	if err := c.awaken(ctx, s); err != nil {
		return err
	}
	if err := c.assemble(ctx, s); err != nil {
		return err
	}
	if err := c.workRequested(ctx, s); err != nil {
		return err
	}
	if b := s.combination(); b != nil {
		queued, err := c.combinationChecks(ctx, s, b)
		if err != nil {
			return err
		}
		if queued {
			return c.save(ctx, s)
		}
	}
	if err := c.releases(ctx, s); err != nil {
		return err
	}
	return c.incidents(ctx, s)
}

// change applies one controller decision to a record under its own gate.
func (c *Controller) change(ctx context.Context, id string, apply func(*state) bool) error {
	gate := c.gate(id)
	gate.Lock()
	defer gate.Unlock()
	s, err := c.load(ctx, id)
	if err != nil || s.version == 0 || !apply(s) {
		return err
	}
	return c.save(ctx, s)
}

// carry takes one batch through its record and gives every member the shared
// receipt. Each step can repeat after a crash, because each finds what it did.
func (c *Controller) carry(ctx context.Context, l *lane, b *v1.ShippingBatch, designs []*state) error {
	host, r := find(designs, b.Host), hosted(designs, b)
	combined := b.Host == b.Id
	switch {
	case host == nil && combined && b.State == batchActive:
		return c.combine(ctx, b, designs)
	case host == nil:
		return nil
	case b.State == batchActive && host.awaitsRelease(b):
		return c.admitBatch(ctx, b)
	case b.State == batchDissolved && len(r.GetAttempts()) == 0:
		return c.releaseBatch(ctx, b, designs)
	case outdated(designs, b):
		return c.discardPlan(ctx, b)
	}
	if err := c.narrow(ctx, b, designs); err != nil {
		return err
	}
	if held(r) {
		// Time or a record may now allow what its last look could not start.
		c.wakeDesign(b.Host)
	}
	recorded, err := host.rollout(r.GetCandidate())
	if err != nil {
		return err
	}
	if err = c.linkMembers(ctx, l, b, r, recorded); err != nil || !combined {
		return err
	}
	return c.finishBatch(ctx, l, b, host, r, designs)
}

// held reports a Release that has not begun or that waits for something.
func held(r *v1.Release) bool {
	return r != nil && r.Failure == "" && (r.Execution == "" || r.Waiting != "")
}

// finishBatch passes on what a combination still learns, and closes its
// record when nothing more can come of it.
func (c *Controller) finishBatch(
	ctx context.Context,
	l *lane,
	b *v1.ShippingBatch,
	host *state,
	r *v1.Release,
	designs []*state,
) error {
	if err := c.relayQuestions(ctx, b, host, r); err != nil {
		return err
	}
	if err := c.routeHosted(ctx, host, b); err != nil {
		return err
	}
	if !unfinished(b) && l.over(b, host, r, designs) {
		return c.close(ctx, b)
	}
	return nil
}

// carries returns the Candidate with which this record ships a batch. A
// combination has none before it is assembled.
func (s *state) carries(b *v1.ShippingBatch) *v1.Candidate {
	if s.combination() != nil {
		return s.candidate(s.change(combinationChange).GetCandidate())
	}
	return s.candidate(b.Candidate)
}

// awaitsRelease reports whether the accepted Candidate of a batch has no
// Release for it yet. An earlier Candidate of a combination may have had one.
func (s *state) awaitsRelease(b *v1.ShippingBatch) bool {
	k := s.carries(b)
	if !s.publishable(k) || s.closed() ||
		s.combination() != nil && s.nextShippingCheck(k, s.agreement().Checks) != len(s.agreement().Checks) {
		return false
	}
	r := s.release(k.Submission.Id)
	return r == nil || routeless(r) || r.Batch != b.Id && (r.Failure != "" || !r.Released || len(s.further(r)) > 0)
}

// admitBatch starts the Release of an accepted Candidate that has the target.
// A combination is offered once, when it is accepted. If it was set aside
// since, its Release was withdrawn, and this starts a new one.
func (c *Controller) admitBatch(ctx context.Context, b *v1.ShippingBatch) error {
	return c.change(ctx, b.Host, func(s *state) bool {
		if !s.awaitsRelease(b) {
			return false
		}
		k := s.carries(b)
		switch r := s.release(k.Submission.Id); {
		case r == nil:
		case r.Failure != "" || r.Released || r.Host != "" && len(r.Attempts) > 0:
			s.shelve(r)
			s.unpublished(k)
		case r.Discovery && s.activeShipper(s.invocation(r.Execution)) && s.mandate() != nil:
			r.Discovery, r.Batch, r.Revision, r.Destinations = false, b.Id, k.Revision, b.Destinations
			s.notify(r.Execution, r.Candidate, "Release admitted")
			c.history(s, controllerActor, "", "admitted to "+b.Id, b.Why, subject(releaseKind, k.Submission.Id))
			return true
		case routeless(r) && len(r.Transitions) > 0:
			// Its guarded operations go on beside the rollout, which gets a Shipper of its own.
			s.remember(r)
			r.Discovery, r.Batch, r.Revision, r.Destinations, r.Execution = false, b.Id, k.Revision, b.Destinations, ""
			c.history(s, controllerActor, "", "admitted to "+b.Id, b.Why, subject(releaseKind, k.Submission.Id))
			return true
		case len(r.Attempts) > 0:
			// It wrote before the project entered the queue, or in a batch that
			// ended early. Its receipts stay and the rest follows.
			r.Batch, r.Revision = b.Id, k.Revision
			c.history(s, controllerActor, "", "admitted to "+b.Id, b.Why, subject(releaseKind, k.Submission.Id))
			return true
		default:
			s.withdraw(r)
		}
		s.admitRelease(b, k, b.Destinations)
		c.history(s, controllerActor, "", "admitted to "+b.Id, b.Why, subject(releaseKind, k.Submission.Id))
		return true
	})
}

// shelve keeps an ended Release of a Candidate beside the next one.
func (s *state) shelve(r *v1.Release) {
	if data := s.record.Rollouts[r.Candidate]; data != nil && r.Host == "" {
		s.record.Rollouts[r.Candidate+"@"+r.Batch] = data
		delete(s.record.Rollouts, r.Candidate)
	}
	s.shelveLedger(r)
}

// withdraw removes a Release that wrote nothing. Its Shipper is responsible
// for nothing then, so it does not start, or it is stopped.
func (s *state) withdraw(r *v1.Release) {
	s.remember(r)
	s.Releases = slices.DeleteFunc(s.Releases, func(other *v1.Release) bool { return other == r })
	delete(s.record.Rollouts, r.Candidate)
	s.shelveLedger(r)
}

// shelveLedger keeps the refused intents of an ended Release, so that the next
// one starts with a plan of its own. While a write can still happen, or nobody
// knows its result, the next Release goes on with the plan instead. Nothing else
// would read it back or free its resource.
func (s *state) shelveLedger(r *v1.Release) {
	data := s.record.Ledgers[r.Candidate]
	if data == nil || r.Host != "" {
		return
	}
	l, err := s.guarded(r.Candidate)
	if err != nil || l.Unresolved() {
		return
	}
	first := r.Candidate + "@" + cmp.Or(r.Batch, "withdrawn")
	key := first
	for n := 2; s.record.Ledgers[key] != nil; n++ {
		key = fmt.Sprintf("%s#%d", first, n)
	}
	// Only claim cleanup can remain once all writes are resolved.
	if l.Uncertain() {
		s.retiring = append(s.retiring, key)
	}
	s.record.Ledgers[key] = data
	delete(s.record.Ledgers, r.Candidate)
}

// unknown reports whether a guarded operation of a Release may still write, or
// is watched by its host.
func (s *state) unknown(candidate string) bool {
	l, err := s.guarded(candidate)
	return err != nil || l.Unresolved()
}

// outdated reports the plan of a batch that was set aside before it wrote
// anything. Other work can change the destinations meanwhile. A stopped rollout
// keeps its plan until somebody has decided about it.
func outdated(designs []*state, b *v1.ShippingBatch) bool {
	plan := unwritten(designs, b)
	return b.State == batchAside && plan != nil && plan.Stop == nil
}

// discardPlan withdraws the Release of an outdated plan. A new one is planned
// when the batch has its place again. The rollout may have written or stopped
// since the lane read it.
func (c *Controller) discardPlan(ctx context.Context, b *v1.ShippingBatch) error {
	return c.change(ctx, b.Host, func(s *state) bool {
		now := []*state{s}
		if !outdated(now, b) {
			return false
		}
		r := hosted(now, b)
		s.withdraw(r)
		c.history(s, controllerActor, "", "batch set aside", b.Id+" "+b.Detail, subject(releaseKind, r.Candidate))
		return true
	})
}

func (c *Controller) linkMembers(
	ctx context.Context,
	l *lane,
	b *v1.ShippingBatch,
	r *v1.Release,
	recorded *rollout.State,
) error {
	if r == nil {
		return nil
	}
	for _, m := range b.Members {
		if m.Design == b.Host && m.Candidate == b.Candidate || l.latest(m) != b {
			continue
		}
		if err := c.link(ctx, b, m, r, recorded); err != nil {
			return err
		}
	}
	return nil
}

// latest is the newest batch that a Candidate was part of.
func (l *lane) latest(m *v1.ShippingMember) *v1.ShippingBatch {
	for _, b := range slices.Backward(l.Batches) {
		if slices.ContainsFunc(b.Members, func(o *v1.ShippingMember) bool {
			return o.Design == m.Design && o.Candidate == m.Candidate
		}) {
			return b
		}
	}
	return nil
}

// over reports whether nothing more can come of an ended combination: no
// hosted result, no decision about its health, no destination that returns and
// no evidence that its Shipper still gathers.
func (l *lane) over(b *v1.ShippingBatch, host *state, r *v1.Release, designs []*state) bool {
	if slices.ContainsFunc(host.Attempts, func(a *v1.CommandAttempt) bool {
		return a.Origin == hostedOrigin && a.Ended == 0
	}) {
		return false
	}
	if r.GetFailure() == restored && host.unrecovered() {
		// Its next pass records the recovery, which the members then share.
		return false
	}
	if len(r.GetAttempts()) == 0 || r.Failure == restored || l.replaced(b) || !wantedBy(b, designs) {
		return true
	}
	return !host.gathering(r) && b.State == batchReleased && r.Waiting == "" && (r.Health == "" || r.Health == healthy)
}

// gathering reports whether evidence about a Release can still come.
func (s *state) gathering(r *v1.Release) bool {
	return s.invocation(r.Execution).GetState() == running || len(assurance.Outstanding(r)) > 0 || s.unrecovered()
}

// wantedBy reports whether a member of the batch is still open.
func wantedBy(b *v1.ShippingBatch, designs []*state) bool {
	return slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return s != nil && !s.closed()
	})
}

// replaced reports whether other batches have written to every destination of
// this one since. One that it has not reached counts from its last write.
func (l *lane) replaced(b *v1.ShippingBatch) bool {
	last := b.Frozen
	for _, at := range b.Holding {
		last = max(last, at)
	}
	return !slices.ContainsFunc(b.Destinations, func(d string) bool {
		return l.holder(d, b).GetHolding()[d] <= cmp.Or(b.Holding[d], last)
	})
}

func (c *Controller) close(ctx context.Context, b *v1.ShippingBatch) error {
	return c.change(ctx, b.Host, func(s *state) bool {
		if s.combination() == nil || s.combination().State == b.State {
			return false
		}
		s.combination().State, s.combination().Detail = b.State, b.Detail
		s.retireQueued()
		c.history(s, controllerActor, "", "batch "+b.State, b.Detail, subject(designKind, s.id))
		return true
	})
}

// releaseBatch withdraws whatever a dissolved batch had started. Nothing was
// written for it.
func (c *Controller) releaseBatch(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	for _, m := range b.Members {
		if r := find(designs, m.Design).lastRelease(m.Candidate); r == nil || r.Batch != b.Id {
			continue
		}
		if err := c.change(ctx, m.Design, func(s *state) bool {
			r := s.release(m.Candidate)
			if r == nil || r.Batch != b.Id || len(r.Attempts) > 0 || s.closed() {
				return false
			}
			s.withdraw(r)
			c.history(s, controllerActor, "", "batch dissolved", b.Id+" "+b.Detail, subject(releaseKind, m.Candidate))
			return true
		}); err != nil {
			return err
		}
	}
	if b.Host == b.Id {
		return c.close(ctx, b)
	}
	return nil
}

// lastRelease is release for a Design that may not be loaded.
func (s *state) lastRelease(candidate string) *v1.Release {
	if s == nil {
		return nil
	}
	return s.release(candidate)
}

// link gives one member Design the shared receipt. A closed Design keeps the
// fact in its history and starts no work.
func (c *Controller) link(
	ctx context.Context,
	b *v1.ShippingBatch,
	m *v1.ShippingMember,
	r *v1.Release,
	recorded *rollout.State,
) error {
	return c.change(ctx, m.Design, func(s *state) bool {
		k := s.candidate(m.Candidate)
		if k == nil {
			return false
		}
		if prior := s.release(m.Candidate); prior != nil && prior.Host == "" && prior.Batch != b.Id &&
			s.unknown(m.Candidate) {
			// Its own Release still has to learn what became of a write.
			return false
		}
		next := memberReceipt(b, m, r)
		if len(next.Destinations) < len(r.Destinations) && !s.owesPublication() {
			next.Released, next.Health = reached(next, recorded, next.Destinations)
		} else {
			next.Released, next.Health = s.share(next, recorded)
		}
		next.Released = completed(next)
		if proto.Equal(established(s.release(m.Candidate)), established(next)) {
			return false
		}
		prior := s.receipt(k, b)
		before := proto.CloneOf(prior)
		proto.Reset(prior)
		proto.Merge(prior, next)
		detail := capture.Summary(strings.TrimSpace(b.Id + " " + next.Health + " " + next.Waiting + " " + next.Failure))
		c.history(s, controllerActor, "", "shared Release", detail, subject(releaseKind, m.Candidate))
		if s.closed() {
			return true
		}
		s.learned(b.Id, k, before, next)
		return true
	})
}

// memberReceipt projects destination evidence onto a source. The host keeps
// the complete ledger. Intermediate operations still concern the whole batch.
func memberReceipt(b *v1.ShippingBatch, m *v1.ShippingMember, r *v1.Release) *v1.Release {
	next := proto.CloneOf(r)
	next.Candidate, next.Host, next.Batch = m.Candidate, b.Host, b.Id
	other := func(d string) bool {
		return slices.Contains(b.Destinations, d) && !servesDestination(m, d)
	}
	next.Destinations = slices.DeleteFunc(next.Destinations, other)
	next.Dropped = slices.DeleteFunc(next.Dropped, other)
	next.Attempts = slices.DeleteFunc(next.Attempts, func(e *v1.Effect) bool { return other(e.Destination) })
	next.Transitions = slices.DeleteFunc(next.Transitions, func(t *v1.ReleaseTransition) bool {
		t.Changes = slices.DeleteFunc(t.Changes, func(change *v1.ReleaseChange) bool {
			return other(change.Kind + ":" + change.Id)
		})
		return len(t.Changes) == 0
	})
	return next
}

// established leaves out when a Release was last looked at and will be again. A
// destination that is away changes nothing else for days.
func established(r *v1.Release) *v1.Release {
	out := proto.CloneOf(r)
	if out == nil {
		return nil
	}
	out.Waiting = nextTime.ReplaceAllString(out.Waiting, "")
	for _, t := range out.Transitions {
		t.Detail = nextTime.ReplaceAllString(t.Detail, "")
		for _, change := range t.Changes {
			change.ObservedAt = 0
		}
	}
	return out
}

// nextTime is what refusal and transitionView add to a reason.
var nextTime = regexp.MustCompile(` \(next at [^()]*\)`)

// learned tells the Director of a member what changed about the shared Release.
func (s *state) learned(batch string, k *v1.Candidate, before, next *v1.Release) {
	switch {
	case next.Released && s.publicationOwed(k) && !s.expects(next):
		s.publicationDone(k)
	case before.Released && !next.Released && next.Failure == "" && s.owesPublication():
		s.unpublished(k)
	case before.Released && (before.Health != next.Health || before.Failure != next.Failure):
		s.direct(batch, "release health "+cmp.Or(next.Failure, next.Health), k.Revision)
	case before.Released && !sharedAssurance(before, next):
		s.direct(batch, "release evidence "+assurance.Standing(next), k.Revision)
	}
}

// receipt is the record of a batch's Release in a member Design. An earlier
// Release of the same Candidate stays beside it, unless it wrote nothing.
func (s *state) receipt(k *v1.Candidate, b *v1.ShippingBatch) *v1.Release {
	prior := s.release(k.Submission.Id)
	switch {
	case prior == nil:
	case prior.Batch == b.Id:
		return prior
	case len(prior.Attempts) == 0:
		s.withdraw(prior)
	default:
		s.shelve(prior)
		s.unpublished(k)
	}
	out := new(v1.Release)
	s.Releases = append(s.Releases, out)
	return out
}

func (s *state) publishedRevision(id string) string {
	return cmp.Or(s.release(id).GetRevision(), s.candidate(id).GetRevision())
}

// sourcePublished reports whether the revision that a hosted check tests is
// confirmed at a resource. A Release with guarded operations counts only a
// confirmed write of that revision, whatever else it wrote first. If none of
// them names the revision, the whole publication shows it. A Release without
// any keeps its first confirmed destination as the published source.
func (s *state) sourcePublished(a *v1.CommandAttempt) bool {
	r := s.release(a.Subject.GetId())
	if len(r.GetTransitions()) == 0 {
		return r.GetSourceEvidence() != nil || slices.ContainsFunc(r.GetAttempts(), confirmedWrite)
	}
	source := publishing(r, a.Manifest.GetRevision())
	if len(source) == 0 {
		return r.Released
	}
	return slices.ContainsFunc(r.GetAttempts(), func(e *v1.Effect) bool {
		return confirmedWrite(e) && slices.Contains(source, e.Destination)
	})
}

func confirmedWrite(e *v1.Effect) bool { return e.Confirmed && !e.Rollback }

// publishing lists the resources that the operations of a Release put revision at.
func publishing(r *v1.Release, revision string) []string {
	var out []string
	for _, t := range r.GetTransitions() {
		if t.State == transitionReplaced {
			continue
		}
		for _, change := range t.Changes {
			if change.Desired == revision {
				out = append(out, rollout.Resource{Kind: change.Kind, ID: change.Id}.Key())
			}
		}
	}
	return out
}

// awaitedSource says what a hosted check of a revision still waits for.
func (s *state) awaitedSource(a *v1.CommandAttempt) string {
	revision := a.Manifest.GetRevision()
	if r := s.release(a.Subject.GetId()); len(r.GetTransitions()) > 0 && len(publishing(r, revision)) == 0 {
		return "no operation publishes " + revision + " yet, so it waits for the end of the publication"
	}
	return "waits for a confirmed write of " + revision
}

// startHosted records the checks that run beside a rollout, under the policy
// that planned it. Each waits until the source is published. None of them
// holds the rollout back, and each result is recorded whenever it arrives.
func (c *Controller) startHosted(s *state, r *v1.Release, k *v1.Candidate, policy *shippingPolicy) {
	now := c.now().UnixMilli()
	for _, h := range policy.Hosted {
		id := hostedOrigin + "/" + k.Submission.Id + "/" + h.ID
		if s.attempt(id) != nil {
			continue
		}
		s.Attempts = append(s.Attempts, &v1.CommandAttempt{
			Id: id, Actor: controllerActor, Agreement: s.Generation, Host: c.host, Submitted: now,
			Subject: subject(candidateKind, k.Submission.Id), Origin: hostedOrigin,
			Status: status(pending, "queued", id, now),
			Manifest: &v1.InputManifest{
				Revision: cmp.Or(r.Revision, k.Revision), Directory: ".", Environment: s.Environment.GetVersion(),
				Argv: []string{"sh", shellFlags, h.Command},
			},
		})
	}
}

// hostedResult routes a late failure with the revision it tested. A
// combination's failure goes to the source Design that answers for it.
func (c *Controller) hostedResult(s *state, a *v1.CommandAttempt, o *v1.Observation) {
	if o.GetExitCode() == noResult {
		// Nothing is known about the revision, so nobody has to correct it. A
		// closed Design's result reaches its open members through routeHosted.
		if !s.closed() {
			s.notify(owner, o.Id, "hosted check gave no result")
		}
		return
	}
	if o.GetExitCode() == 0 || s.closed() || s.combination() != nil {
		return
	}
	k := s.candidate(a.Subject.GetId())
	ch := s.change(k.GetAssembler())
	if ch == nil {
		s.direct(o.Id, "hosted check failed", o.Revision)
		return
	}
	s.inform(ch, o.Id, "hosted check failed at "+o.Revision)
}

// routeLeft passes on what a hosted check found after the Design with the
// Release of a shared commit closed. A Design that was open then has told its
// own Engineer.
func (c *Controller) routeLeft(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	if b.Host == "" || b.Host == b.Id || len(b.Members) == 1 || !wantedBy(b, designs) {
		return nil
	}
	host := find(designs, b.Host)
	if host == nil {
		var err error
		if host, err = c.snapshot(ctx, b.Host); err != nil {
			return err
		}
	}
	if !host.closed() {
		return nil
	}
	return c.routeHosted(ctx, host, b)
}

// A combination has its own record. Other hosts may ship the same
// revision in several batches under different Candidate IDs.
func testedBatch(b *v1.ShippingBatch, a *v1.CommandAttempt) bool {
	return a.Manifest.GetRevision() == b.Revision && (b.Host == b.Id || a.Subject.GetId() == b.Candidate)
}

// routeHosted passes the failed hosted checks of a batch to the one Change
// that answers for them, once.
func (c *Controller) routeHosted(ctx context.Context, host *state, b *v1.ShippingBatch) error {
	for _, a := range host.Attempts {
		if a.Origin != hostedOrigin || a.Ended == 0 {
			continue
		}
		// A shared commit's Design holds checks of several batches. A check of
		// another batch's candidate tested that batch's revision, not this one.
		if !testedBatch(b, a) {
			continue
		}
		n := slices.IndexFunc(host.Observations, func(o *v1.Observation) bool { return o.Id == a.Observation })
		if n < 0 || host.Observations[n].GetExitCode() == 0 {
			continue
		}
		if slices.ContainsFunc(host.Notices, func(n *v1.Notice) bool { return n.Source == a.Observation }) {
			continue
		}
		failure := proto.CloneOf(host.Observations[n])
		routed := b.Id + "/" + failure.Id
		m, err := c.answerable(ctx, b, routed)
		if err != nil {
			return err
		}
		if m == nil {
			continue
		}
		if problem := c.restoreOutput(ctx, host, failure); problem != nil {
			return problem
		}
		failure.Id = routed
		record := func(s *state) bool { return c.hostedFailure(s, m, failure) }
		if problem := c.change(ctx, m.Design, record); problem != nil {
			return problem
		}
	}
	return nil
}

// answerable is the last source whose Design is still open. When all have
// closed, the last one keeps the result as history. It is nil once any of them
// has the result.
func (c *Controller) answerable(
	ctx context.Context,
	b *v1.ShippingBatch,
	failure string,
) (*v1.ShippingMember, error) {
	last := b.Members[len(b.Members)-1]
	var open *v1.ShippingMember
	for _, m := range slices.Backward(b.Members) {
		s, err := c.load(ctx, m.Design)
		if err != nil {
			return nil, err
		}
		if s.observed(failure) {
			return nil, nil //nolint:nilnil // It was routed before, perhaps to a Design that closed since.
		}
		if open == nil && !s.closed() {
			open = m
		}
	}
	return cmp.Or(open, last), nil
}

func (s *state) observed(id string) bool {
	return slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == id })
}

func (c *Controller) hostedFailure(s *state, m *v1.ShippingMember, failure *v1.Observation) bool {
	if s.observed(failure.Id) {
		return false
	}
	failure.Attempt, failure.Generation = "", s.Generation
	failure.Evidence.Subject = subject(candidateKind, m.Candidate)
	s.Observations = append(s.Observations, failure)
	c.history(s, controllerActor, "", "hosted check failed", failure.Id, failure.Evidence.Subject)
	if s.closed() {
		return true
	}
	if failure.GetExitCode() == noResult {
		// Nothing is known about the revision, so the owner decides and no Engineer is woken.
		s.notify(owner, failure.Id, "hosted check gave no result")
		return true
	}
	if ch := s.change(s.candidate(m.Candidate).GetAssembler()); ch != nil {
		s.inform(ch, failure.Id, "hosted check failed at "+failure.Revision)
	}
	return true
}

// relations are the judgements in force. A role can withdraw one, and a later
// one about the same two Changes replaces the earlier one.
func (s *state) relations() []*v1.ShippingRelation {
	var out []*v1.ShippingRelation
	for n, r := range s.Relations {
		if r.Withdraw != "" || slices.ContainsFunc(s.Relations[n+1:], func(o *v1.ShippingRelation) bool {
			return o.Withdraw == r.Id || o.Withdraw == "" && o.Kind == r.Kind && o.Change == r.Change &&
				o.WithDesign == r.WithDesign && o.WithChange == r.WithChange
		}) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// relate records a role's own judgement about how Changes ship together.
func (s *state) relate(i *v1.Invocation, op string, r *v1.ShippingRelation) error {
	if r.Withdraw != "" {
		return s.unrelate(i, op, r)
	}
	switch selection.RelationKind(r.Kind) {
	case selection.Companion, selection.Requires, selection.Conflicts:
	default:
		return invalid("name the relation companion, requires or conflicts")
	}
	if i.Role == engineer {
		r.Change = cmp.Or(r.Change, i.Subject.Id)
		if r.Change != i.Subject.Id {
			return denied("relate your own Change")
		}
	}
	if s.change(r.Change) == nil || !validID(r.WithDesign) || !validID(r.WithChange) ||
		r.WithDesign == s.id && r.WithChange == r.Change {
		return invalid("name a Change of this Design and the Change it relates to")
	}
	if strings.TrimSpace(r.Reason) == "" {
		return invalid("say why they ship together or apart")
	}
	r.Id, r.Actor, r.Reason = op, i.Id, capture.Summary(r.Reason)
	s.Relations = append(s.Relations, r)
	return nil
}

// unrelate withdraws a relation. An Engineer withdraws those of its Change.
func (s *state) unrelate(i *v1.Invocation, op string, r *v1.ShippingRelation) error {
	standing := s.relations()
	n := slices.IndexFunc(standing, func(o *v1.ShippingRelation) bool { return o.Id == r.Withdraw })
	if n < 0 {
		ids := make([]string, 0, len(standing))
		for _, o := range standing {
			ids = append(ids, o.Id)
		}
		return invalid("withdraw a relation that stands: " + cmp.Or(strings.Join(ids, ", "), "there is none"))
	}
	if i.Role == engineer && standing[n].Change != i.Subject.Id {
		return denied("withdraw relations of your own Change")
	}
	s.Relations = append(s.Relations, &v1.ShippingRelation{
		Id: op, Actor: i.Id, Withdraw: r.Withdraw, Reason: capture.Summary(r.Reason),
	})
	return nil
}

// instruct records an owner decision about timing. Orrery applies it from the
// next decision on, and again before each write. Operation IDs are unique in
// one Design only, so the Design is part of the instruction's own ID.
func (s *state) instruct(op string, i *v1.ShippingInstruction, l *lane, now time.Time) error {
	i.Id, i.Recorded, i.Design = s.id+"/"+op, now.UnixMilli(), s.id
	if err := s.withdraws(i, l); err != nil {
		return err
	}
	i.Text, _ = capture.Prose(i.Text)
	if err := s.validateMandate(i); err != nil {
		return err
	}
	if i.Repository {
		if i.Change != "" {
			return invalid("an instruction for the repository cannot name a Change")
		}
		i.Design = ""
	}
	if i.Change != "" && s.change(i.Change) == nil {
		return invalid("name a Change of this Design")
	}
	if !decides(i) {
		return invalid("say what the instruction does: hold, waitSeconds, limit, windows, ignoreWindows, approve, " +
			"mandate, withdraw or dissolve")
	}
	if i.Dissolve != "" && !activeBatch(l.batch(i.Dissolve)) {
		return invalid("name an unfinished batch to dissolve")
	}
	if i.Until != 0 && i.Until <= i.From || i.GetWaitSeconds() < 0 || i.GetLimit() < 0 {
		return invalid("give the instruction an end after its start and no negative setting")
	}
	if err := cmp.Or(validTiming(windows(i.Windows), 0, 0), validEffects(i)); err != nil {
		return invalid(err.Error())
	}
	s.Instructions = append(s.Instructions, i)
	return nil
}

func activeBatch(b *v1.ShippingBatch) bool { return b != nil && unfinished(b) }

// withdraws completes and checks the ID of the instruction that another ends.
func (s *state) withdraws(i *v1.ShippingInstruction, l *lane) error {
	if i.Withdraw == "" {
		return nil
	}
	if !strings.Contains(i.Withdraw, "/") {
		i.Withdraw = s.id + "/" + i.Withdraw
	}
	if standing := inEffect(merge(l.Instructions, s.Instructions)); !slices.Contains(standing, i.Withdraw) {
		return invalid(
			"withdraw an instruction that stands: " + cmp.Or(strings.Join(standing, ", "), "there is none"),
		)
	}
	return nil
}

// merge joins instructions without repeating one that both lists hold.
func merge(all []*v1.ShippingInstruction, more []*v1.ShippingInstruction) []*v1.ShippingInstruction {
	out := slices.Clone(all)
	for _, i := range more {
		if !slices.ContainsFunc(out, func(o *v1.ShippingInstruction) bool { return o.Id == i.Id }) {
			out = append(out, i)
		}
	}
	return out
}

// inEffect names the instructions that nobody has withdrawn.
func inEffect(all []*v1.ShippingInstruction) []string {
	withdrawn := map[string]bool{}
	for _, i := range all {
		withdrawn[i.Withdraw] = true
	}
	var out []string
	for _, i := range all {
		if !withdrawn[i.Id] {
			out = append(out, i.Id)
		}
	}
	return out
}

// validEffects refuses a permission or an approval that leaves its meaning open.
func validEffects(i *v1.ShippingInstruction) error {
	reach := rollout.Binding{ID: "effects", Command: []string{"effects"}}
	for _, e := range i.Effects {
		reach.Writes = append(reach.Writes, rollout.Reach{Kind: e.Kind, ID: e.Id, Action: e.Action})
	}
	if err := reach.Validate(); err != nil {
		return fmt.Errorf("name each effect: %w", err)
	}
	if i.Binding == nil {
		return nil
	}
	if i.Hold {
		return errors.New("a hold approves no command")
	}
	return errors.Join(instructed(i.Binding).Validate())
}

// queues reports instructions about when work ships. One that only permits
// effects or approves a command, or that withdraws such a one, puts no project
// into the queue.
func queues(all []*v1.ShippingInstruction) bool {
	return slices.ContainsFunc(all, func(i *v1.ShippingInstruction) bool {
		return i.Mandate || i.Hold && len(i.Effects) == 0 || i.WaitSeconds != nil || i.Limit != nil ||
			len(i.Windows) > 0 ||
			i.IgnoreWindows ||
			len(i.Approve) > 0 ||
			i.Dissolve != ""
	})
}

func decides(i *v1.ShippingInstruction) bool {
	return i.Mandate || i.Hold || i.WaitSeconds != nil || i.Limit != nil || len(i.Windows) > 0 || i.IgnoreWindows ||
		len(i.Approve) > 0 || i.Withdraw != "" || i.Dissolve != "" || len(i.Effects) > 0 || i.Binding != nil
}

func windows(all []*v1.ShippingWindow) []selection.Window {
	out := make([]selection.Window, 0, len(all))
	for _, w := range all {
		out = append(out, selection.Window{Days: w.Days, Start: w.Start, End: w.End, Zone: w.Zone})
	}
	return out
}
