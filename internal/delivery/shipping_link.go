package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ships reports whether a record can affect when software is published.
func (s *state) ships() bool {
	if len(s.Agreements) == 0 {
		return false
	}
	return len(s.agreement().Destinations) > 0 || len(s.Grants) > 0 || len(s.Relations) > 0 ||
		len(s.Instructions) > 0 || len(s.Releases) > 0
}

// wakeLane asks for a new release decision when something it reads changed.
// The digest saves the repository's lane from every unrelated note.
func (c *Controller) wakeLane(s *state) {
	if !s.ships() {
		return
	}
	parts := &v1.Design{
		Agreements: s.Agreements, Generation: s.Generation, Execution: s.Execution, Delivered: s.Delivered,
		Changes: s.Changes, Candidates: s.Candidates, Releases: s.Releases, Relations: s.Relations,
		Instructions: s.Instructions, Grants: s.Grants, Reviews: s.Reviews,
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(parts)
	if err != nil {
		return
	}
	id := laneID(s.agreement().Repository)
	c.lanes.Store(id, s.agreement().Repository)
	sum := sha256.Sum256(data)
	if last, ok := c.shippable.Swap(s.id, sum); !ok || last != sum {
		c.wakeDesign(id)
	}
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
	c.wakeLane(s)
	if err := c.assemble(ctx, s); err != nil {
		return err
	}
	if err := c.workRequested(ctx, s); err != nil {
		return err
	}
	return c.releases(ctx, s)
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
	case r == nil && !combined && b.State == batchActive:
		return c.admitBatch(ctx, b)
	}
	if b.State == batchDissolved && len(r.GetAttempts()) == 0 {
		return c.releaseBatch(ctx, b)
	}
	if b.State == batchActive && held(r) {
		// Time or a record may now allow what its last look could not start.
		c.wakeDesign(b.Host)
	}
	if err := c.linkMembers(ctx, b, r); err != nil || !combined {
		return err
	}
	return c.finishBatch(ctx, l, b, host, r, designs)
}

// held reports a Release that has not begun or that waits for something.
func held(r *v1.Release) bool { return r != nil && (r.Execution == "" || r.Waiting != "") }

// finishBatch passes on what a combination still learns, and closes its
// record when nobody can have to decide about it any more.
func (c *Controller) finishBatch(
	ctx context.Context,
	l *lane,
	b *v1.ShippingBatch,
	host *state,
	r *v1.Release,
	designs []*state,
) error {
	if err := c.routeHosted(ctx, host, b); err != nil {
		return err
	}
	if b.State == batchDissolved || b.State == batchReleased && c.done(l, b, r, designs) {
		return c.close(ctx, b)
	}
	return nil
}

// admitBatch starts the Release of an unchanged Candidate in its own Design.
func (c *Controller) admitBatch(ctx context.Context, b *v1.ShippingBatch) error {
	stop := ""
	err := c.change(ctx, b.Host, func(s *state) bool {
		k := s.candidate(b.Candidate)
		if !s.publishable(k) || s.closed() {
			return false
		}
		if r := s.release(b.Candidate); r != nil {
			if r.Batch != "" || r.Released {
				return false
			}
			if len(r.Attempts) > 0 {
				// It wrote before the project entered the queue. Its receipts stay.
				r.Batch, r.Revision = b.Id, k.Revision
				return true
			}
			stop = s.withdraw(r)
		}
		s.admitRelease(b, k, b.Destinations)
		c.history(s, controllerActor, "", "admitted to "+b.Id, b.Why, subject(releaseKind, b.Candidate))
		return true
	})
	return c.stopWithdrawn(ctx, b, stop, err)
}

// withdraw removes a Release that wrote nothing. It returns the Shipper that
// still has to be stopped, if one is running.
func (s *state) withdraw(r *v1.Release) string {
	s.Releases = slices.DeleteFunc(s.Releases, func(other *v1.Release) bool { return other == r })
	delete(s.record.Rollouts, r.Candidate)
	switch i := s.invocation(r.Execution); i.GetState() {
	case queued:
		i.State = retired
	case running:
		return i.Id
	}
	return ""
}

func (c *Controller) stopWithdrawn(ctx context.Context, b *v1.ShippingBatch, id string, err error) error {
	if err == nil && id != "" {
		err = c.steps.Stop(ctx, id)
	}
	if err != nil {
		return fmt.Errorf("withdraw the earlier Release for %s: %w", b.Id, err)
	}
	return nil
}

func (c *Controller) linkMembers(ctx context.Context, b *v1.ShippingBatch, r *v1.Release) error {
	if r == nil {
		return nil
	}
	for _, m := range b.Members {
		if m.Design == b.Host {
			continue
		}
		if err := c.link(ctx, b, m, r); err != nil {
			return err
		}
	}
	return nil
}

// done reports whether nobody can still have to decide about a released
// combination's health.
func (c *Controller) done(l *lane, b *v1.ShippingBatch, r *v1.Release, designs []*state) bool {
	if r.GetHealth() == "" || r.GetHealth() == healthy {
		return true
	}
	last := l.Batches[len(l.Batches)-1]
	return last != b && last.State == batchReleased || !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return s != nil && !s.closed()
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
// written for it, or every write is known and stays in the record.
func (c *Controller) releaseBatch(ctx context.Context, b *v1.ShippingBatch) error {
	if b.Host == b.Id {
		return c.close(ctx, b)
	}
	stop := ""
	err := c.change(ctx, b.Host, func(s *state) bool {
		r := s.release(b.Candidate)
		if r == nil || r.Batch != b.Id || len(r.Attempts) > 0 || s.closed() {
			return false
		}
		stop = s.withdraw(r)
		c.history(s, controllerActor, "", "batch dissolved", b.Id+" "+b.Detail, subject(releaseKind, b.Candidate))
		return true
	})
	return c.stopWithdrawn(ctx, b, stop, err)
}

// link gives one member Design the shared receipt. A closed Design keeps the
// fact in its history and starts no work.
func (c *Controller) link(ctx context.Context, b *v1.ShippingBatch, m *v1.ShippingMember, r *v1.Release) error {
	return c.change(ctx, m.Design, func(s *state) bool {
		k := s.candidate(m.Candidate)
		if k == nil {
			return false
		}
		next := proto.CloneOf(r)
		next.Candidate, next.Host, next.Batch = m.Candidate, b.Host, b.Id
		next.Released = completed(r)
		prior := s.release(m.Candidate)
		if prior == nil {
			prior = new(v1.Release)
			s.Releases = append(s.Releases, prior)
		} else if proto.Equal(prior, next) || prior.Host == "" {
			return false
		}
		before := proto.CloneOf(prior)
		proto.Reset(prior)
		proto.Merge(prior, next)
		detail := capture.Summary(strings.TrimSpace(b.Id + " " + next.Health + " " + next.Waiting + " " + next.Failure))
		c.history(s, controllerActor, "", "shared Release", detail, subject(releaseKind, m.Candidate))
		if s.closed() {
			return true
		}
		switch {
		case next.Released && !before.Released:
			for _, id := range k.Submission.Changes {
				if s.change(id).Candidate == k.Submission.Id {
					s.change(id).Phase = released
				}
			}
			s.handoff(k)
		case before.Released && (before.Health != next.Health || before.Failure != next.Failure):
			s.direct(b.Id, "release health "+cmp.Or(next.Failure, next.Health), k.Revision)
		}
		return true
	})
}

func (s *state) publishedRevision(id string) string {
	return cmp.Or(s.release(id).GetRevision(), s.candidate(id).GetRevision())
}

// startHosted begins the checks that run beside a rollout. None of them holds
// it back, and each result is recorded whenever it arrives.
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

// routeHosted passes a combination's failed hosted checks to the Change that
// answers for it, once.
func (c *Controller) routeHosted(ctx context.Context, host *state, b *v1.ShippingBatch) error {
	m := b.Members[len(b.Members)-1]
	for _, a := range host.Attempts {
		if a.Origin != hostedOrigin || a.Ended == 0 {
			continue
		}
		n := slices.IndexFunc(host.Observations, func(o *v1.Observation) bool { return o.Id == a.Observation })
		if n < 0 || host.Observations[n].GetExitCode() == 0 {
			continue
		}
		failure := proto.CloneOf(host.Observations[n])
		if err := c.restoreOutput(ctx, host, failure); err != nil {
			return err
		}
		failure.Id = b.Id + "/" + failure.Id
		err := c.change(ctx, m.Design, func(s *state) bool {
			if slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == failure.Id }) {
				return false
			}
			failure.Attempt, failure.Generation = "", s.Generation
			failure.Evidence.Subject = subject(candidateKind, m.Candidate)
			s.Observations = append(s.Observations, failure)
			c.history(s, controllerActor, "", "hosted check failed", failure.Id, failure.Evidence.Subject)
			if ch := s.change(s.candidate(m.Candidate).GetAssembler()); ch != nil && !s.closed() {
				s.inform(ch, failure.Id, "hosted check failed at "+failure.Revision)
			}
			return true
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// relate records a role's own judgement about how Changes ship together.
func (s *state) relate(i *v1.Invocation, op string, r *v1.ShippingRelation) error {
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

// instruct records an owner decision about timing. Orrery applies it from the
// next decision on, and again before each write. Operation IDs are unique in
// one Design only, so the Design is part of the instruction's own ID.
func (s *state) instruct(op string, i *v1.ShippingInstruction, shared []*v1.ShippingInstruction, now time.Time) error {
	i.Id, i.Recorded, i.Design = s.id+"/"+op, now.UnixMilli(), s.id
	if i.Withdraw != "" {
		if !strings.Contains(i.Withdraw, "/") {
			i.Withdraw = s.id + "/" + i.Withdraw
		}
		if standing := inEffect(merge(shared, s.Instructions)); !slices.Contains(standing, i.Withdraw) {
			return invalid(
				"withdraw an instruction that stands: " + cmp.Or(strings.Join(standing, ", "), "there is none"),
			)
		}
	}
	i.Text, _ = capture.Prose(i.Text)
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
		return invalid(
			"say what the instruction does: hold, waitSeconds, limit, windows, ignoreWindows, approve or withdraw",
		)
	}
	if i.Until != 0 && i.Until <= i.From || i.GetWaitSeconds() < 0 || i.GetLimit() < 0 {
		return invalid("give the instruction an end after its start and no negative setting")
	}
	// The selection package owns the window rules, so let it judge them.
	if _, _, err := selection.Decide(selection.Input{
		Now: now, Target: selection.Target{Repository: "-", Destination: "-"},
		Policies: []selection.Policy{{Version: op, Windows: windows(i.Windows)}},
	}); err != nil {
		return invalid(err.Error())
	}
	s.Instructions = append(s.Instructions, i)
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

func decides(i *v1.ShippingInstruction) bool {
	return i.Hold || i.WaitSeconds != nil || i.Limit != nil || len(i.Windows) > 0 || i.IgnoreWindows ||
		len(i.Approve) > 0 || i.Withdraw != ""
}

func windows(all []*v1.ShippingWindow) []selection.Window {
	out := make([]selection.Window, 0, len(all))
	for _, w := range all {
		out = append(out, selection.Window{Days: w.Days, Start: w.Start, End: w.End, Zone: w.Zone})
	}
	return out
}
