package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The row of a repository's lane, and the prefix of the records that ship a
// combination. No Design can have an ID with a slash, so the two never meet.
const (
	lanePrefix     = "shipping/"
	artifactPrefix = "artifact/"
	batchPrefix    = "ship-"
	batchActive    = "active"
	batchReleased  = "released"
	batchDissolved = "dissolved"
	shortIdentity  = 12
)

// lane is the release selection shared by every Design of one repository.
// Its own row serializes decisions that span Designs. Nothing holds a
// Design's gate while it waits for a lane's, or the reverse.
type lane struct {
	*v1.ShippingLane
	id      string
	version int64
	saved   []byte
}

func identity(parts ...string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", parts))
	return hex.EncodeToString(sum[:])[:shortIdentity]
}

func laneID(repository string) string { return lanePrefix + identity(repository) }

func reserved(id string) bool { return strings.Contains(id, "/") }

var combinationID = regexp.MustCompile(`^` + batchPrefix + `[0-9a-f]{12}-batch-\d+$`)

// combines reports whether an ID belongs to the record of a combination.
func combines(id string) bool { return combinationID.MatchString(id) }

func (s *state) combination() *v1.ShippingBatch { return s.record.GetCombination() }

func (c *Controller) loadLane(ctx context.Context, id string) (*lane, error) {
	row, found, err := c.db.Delivery(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read shipping lane: %w", err)
	}
	record := &v1.DeliveryRecord{}
	if found {
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return nil, fmt.Errorf("decode shipping lane: %w", err)
		}
	}
	if record.Lane == nil {
		record.Lane = &v1.ShippingLane{}
	}
	l := &lane{ShippingLane: record.Lane, id: id, version: row.Version}
	l.saved, err = l.encode()
	return l, err
}

func (l *lane) encode() ([]byte, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(&v1.DeliveryRecord{Lane: l.ShippingLane})
	if err != nil {
		return nil, fmt.Errorf("encode shipping lane: %w", err)
	}
	return data, nil
}

// saveLane commits the decision before anything acts on it.
func (c *Controller) saveLane(ctx context.Context, l *lane) error {
	data, err := l.encode()
	if err != nil || bytes.Equal(data, l.saved) {
		return err
	}
	row := store.DeliveryRecord{ID: l.id, Version: l.version + 1, Data: data}
	if err = c.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
		return fmt.Errorf("commit shipping lane: %w", err)
	}
	l.version, l.saved = row.Version, data
	return nil
}

func (l *lane) batch(id string) *v1.ShippingBatch {
	for _, b := range l.Batches {
		if b.Id == id {
			return b
		}
	}
	return nil
}

// designs loads every open Design of a repository, and the closed ones that
// an unfinished batch still names.
func (c *Controller) designs(ctx context.Context, l *lane) ([]*state, error) {
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list Designs that ship together: %w", err)
	}
	for _, id := range l.waiting() {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	out := make([]*state, 0, len(ids))
	for _, id := range ids {
		if reserved(id) {
			continue
		}
		s, readErr := c.shares(ctx, id, l.Repository)
		if readErr != nil {
			return nil, readErr
		}
		if s != nil {
			out = append(out, s)
		}
	}
	return out, nil
}

// waiting names the Designs that the lane's unfinished batches cover.
func (l *lane) waiting() []string {
	var ids []string
	for _, b := range l.Batches {
		if b.State != batchActive {
			continue
		}
		for _, m := range b.Members {
			ids = append(ids, m.Design)
		}
	}
	return ids
}

// shares reads a record of the repository, or returns nil for another one's.
func (c *Controller) shares(ctx context.Context, id, repository string) (*state, error) {
	s, err := c.snapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(s.Agreements) == 0 || s.agreement().Repository != repository {
		return nil, nil //nolint:nilnil // The row belongs to another project or to a draft.
	}
	if len(s.Candidates) == 0 {
		return s, nil
	}
	// Readiness is the time of the return that completed it.
	return c.load(ctx, id)
}

// destinations are where the current authority sends a Candidate.
func (s *state) destinations(k *v1.Candidate) []string {
	if k == nil {
		return s.agreement().Destinations
	}
	if r := s.release(k.Submission.Id); r != nil {
		return r.Destinations
	}
	for _, g := range slices.Backward(s.Grants) {
		if g.Grant.Candidate == k.Submission.Id && !g.Grant.Revoke {
			return g.Grant.Destinations
		}
	}
	if len(k.Submission.Destinations) > 0 {
		return k.Submission.Destinations
	}
	return s.agreement().Destinations
}

// primary identifies the target a Candidate competes for.
func (p *shippingPolicy) primary(destinations []string) string {
	if len(destinations) == 0 {
		return ""
	}
	return p.order(destinations)[0]
}

// restrict leaves the work of one target in a copy of a Design. A Release is
// shown as published only when all of it is, so a batch stays frozen while
// its rollout is under way.
func (s *state) restrict(p *shippingPolicy, target string) *v1.Design {
	out := &v1.Design{
		Agreements: s.Agreements, Generation: s.Generation, Execution: s.Execution, Reviews: s.Reviews,
		Observations: s.Observations, History: s.History, Waits: s.Waits, Delivered: s.Delivered,
	}
	foreign := map[string]bool{}
	for _, k := range s.Candidates {
		id := k.Submission.Id
		r := s.release(id)
		if p.primary(s.destinations(k)) != target && len(s.destinations(k)) > 0 || r.GetFailure() == restored {
			foreign[id] = true
			continue
		}
		if !slices.Equal(k.Submission.Destinations, s.destinations(k)) && r == nil {
			k = proto.CloneOf(k)
			k.Submission.Destinations = s.destinations(k)
		}
		out.Candidates = append(out.Candidates, k)
	}
	for _, ch := range s.Changes {
		if foreign[ch.Candidate] ||
			ch.Candidate == "" && len(s.agreement().Destinations) > 0 &&
				p.primary(s.agreement().Destinations) != target {
			continue
		}
		out.Changes = append(out.Changes, ch)
	}
	for _, r := range s.Releases {
		if foreign[r.Candidate] {
			continue
		}
		if !completed(r) {
			r = &v1.Release{Candidate: r.Candidate, Destinations: r.Destinations}
		}
		out.Releases = append(out.Releases, r)
	}
	return out
}

func (l *lane) targets(p *shippingPolicy, designs []*state) []string {
	var out []string
	add := func(destinations []string) {
		if t := p.primary(destinations); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, s := range designs {
		if s.combination() != nil || s.closed() {
			continue
		}
		add(s.agreement().Destinations)
		for _, k := range s.Candidates {
			if s.current(k) {
				add(s.destinations(k))
			}
		}
	}
	for t := range l.Selections {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

func moment(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// input gathers what a timing decision for one target depends on. Every fact
// comes from the current records, so a caller can ask again before an effect.
func (l *lane) input(p *shippingPolicy, designs []*state, target string, now time.Time) (selection.Input, error) {
	in := selection.Input{
		Now:      now,
		Target:   selection.Target{Repository: l.Repository, Destination: target},
		Policies: []selection.Policy{p.timing(target)},
	}
	if p == nil && !l.directed(designs) {
		// Outside the queue, the agreement's tracked executable and absolute
		// path define how to publish.
		in.Policies[0].Publisher = rollout.LocalExecutable
	}
	if data := l.Selections[target]; len(data) > 0 {
		if err := json.Unmarshal(data, &in.State); err != nil {
			return in, fmt.Errorf("decode shipping selection: %w", err)
		}
	}
	instructions := slices.Clone(l.Instructions)
	for _, s := range designs {
		if s.combination() != nil {
			continue
		}
		in.Designs = append(in.Designs, s.restrict(p, target))
		instructions = merge(instructions, s.Instructions)
		for _, r := range s.Relations {
			in.Relations = append(in.Relations, selection.Relation{
				Kind:     selection.RelationKind(r.Kind),
				Of:       selection.ChangeRef{Design: s.id, Change: r.Change},
				With:     selection.ChangeRef{Design: r.WithDesign, Change: r.WithChange},
				Source:   r.Actor + "/" + r.Id,
				Reason:   r.Reason,
				Expected: moment(r.Expected),
			})
		}
		for _, g := range s.Grants {
			for _, d := range g.Grant.Destinations {
				in.Grants = append(in.Grants, selection.Grant{
					ID: g.Id, Design: s.id, Candidate: g.Grant.Candidate, Destination: d, At: moment(g.Recorded),
					Expires: moment(g.Grant.Expires), Revoked: g.Grant.Revoke,
				})
			}
		}
	}
	in.Instructions = l.instructions(instructions)
	in.Relations = append(in.Relations, apart(designs)...)
	return in, nil
}

func (l *lane) instructions(all []*v1.ShippingInstruction) []selection.Instruction {
	standing := inEffect(all)
	var out []selection.Instruction
	for _, i := range all {
		if !slices.Contains(standing, i.Id) {
			continue
		}
		next := selection.Instruction{
			ID: i.Id, Authority: owner, Text: i.Text, At: moment(i.Recorded), From: moment(i.From),
			Until: moment(i.Until), Hold: i.Hold, WaitSeconds: i.WaitSeconds, IgnoreWindows: i.IgnoreWindows,
			Scope: selection.Scope{
				Repository: l.Repository, Destination: i.Destination, Design: i.Design, Change: i.Change,
			},
		}
		if i.Limit != nil {
			limit := int(i.GetLimit())
			next.Limit = &limit
		}
		next.Windows = windows(i.Windows)
		out = append(out, next)
	}
	return out
}

// apart keeps Candidates out of one batch when a single Release could not
// serve both: they go to different places or need different environments.
func apart(designs []*state) []selection.Relation {
	type candidate struct {
		s *state
		k *v1.Candidate
	}
	var all []candidate
	for _, s := range designs {
		if s.combination() != nil || s.closed() {
			continue
		}
		for _, k := range s.Candidates {
			if s.publishable(k) {
				all = append(all, candidate{s, k})
			}
		}
	}
	why := func(a, b candidate) string {
		same := sameDestinations(a.s.destinations(a.k), b.s.destinations(b.k))
		switch {
		case !same:
			return "they are authorized for different destinations"
		case a.k.Revision == b.k.Revision:
			return ""
		case a.s.agreement().Artifact != b.s.agreement().Artifact:
			return "they deliver different artifacts"
		case a.s.Environment.GetVersion() != b.s.Environment.GetVersion():
			return "they were checked in different approved environments"
		case a.s == b.s:
			return "both belong to one Design, whose Director decides how they combine"
		default:
			return ""
		}
	}
	var out []selection.Relation
	for n, a := range all {
		for _, b := range all[n+1:] {
			reason := why(a, b)
			if reason == "" {
				continue
			}
			out = append(out, selection.Relation{
				Kind:   selection.Conflicts,
				Of:     selection.ChangeRef{Design: a.s.id, Change: a.k.Submission.Changes[0]},
				With:   selection.ChangeRef{Design: b.s.id, Change: b.k.Submission.Changes[0]},
				Source: controllerActor, Reason: reason,
			})
		}
	}
	return out
}

// ship decides and carries out the timing of one repository's releases.
func (c *Controller) ship(ctx context.Context, id string) error {
	gate := c.gate(id)
	gate.Lock()
	defer gate.Unlock()
	l, err := c.loadLane(ctx, id)
	if err != nil {
		return err
	}
	if l.Repository == "" {
		if l.Repository = c.repository(id); l.Repository == "" {
			return nil
		}
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return err
	}
	if failure := c.approvePolicy(ctx, l.ShippingLane, designs); failure != nil {
		return failure
	}
	l.adopt(designs)
	policy, invalidPolicy := readPolicy(ctx, l.Repository, l.PolicyRevision)
	var wake time.Time
	switch {
	case invalidPolicy != nil:
		if failure := c.reportPolicy(ctx, designs, invalidPolicy); failure != nil {
			return failure
		}
	case policy != nil || l.directed(designs):
		if wake, err = c.decide(ctx, l, policy, designs); err != nil {
			return err
		}
	}
	if failure := c.saveLane(ctx, l); failure != nil {
		return failure
	}
	c.armLane(gate, id, wake)
	// A step below can wake this lane again. It takes only other gates.
	var failures []error
	for _, b := range l.Batches {
		if b.State == batchActive || find(designs, b.Host) != nil {
			failures = append(failures, c.carry(ctx, l, b, designs))
		}
	}
	return errors.Join(failures...)
}

// reportPolicy tells the owner of every accepted Candidate that an unreadable
// policy holds it, once per policy and cause.
func (c *Controller) reportPolicy(ctx context.Context, designs []*state, problem error) error {
	why := capture.Summary(problem.Error())
	for _, d := range designs {
		if d.combination() != nil || !slices.ContainsFunc(d.Candidates, func(k *v1.Candidate) bool {
			return d.publishable(k) && !d.release(k.Submission.Id).GetReleased()
		}) {
			continue
		}
		if err := c.change(ctx, d.id, func(s *state) bool {
			const cause = "shipping policy invalid"
			if slices.ContainsFunc(
				s.History,
				func(h *v1.HistoryEntry) bool { return h.Cause == cause && h.Detail == why },
			) {
				return false
			}
			c.history(s, controllerActor, "", cause, why, subject(designKind, s.id))
			s.notify(owner, s.id, cause)
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

// managed reports whether the repository's lane decides when this record's
// work ships. A project that states no policy, with an owner and roles that
// state no timing, publishes each accepted Candidate at once as before.
func (c *Controller) managed(ctx context.Context, s *state) bool {
	if len(s.Instructions)+len(s.Relations) > 0 {
		return true
	}
	a := s.agreement()
	if workspace.Object(ctx, a.Repository, a.Base, policyFile) != "" {
		return true
	}
	l, err := c.loadLane(ctx, laneID(a.Repository))
	// A lane that cannot be read decides later instead of being passed over.
	return err != nil || l.PolicyVersion != "" || l.entered()
}

func (s *state) inLane() bool { return s.managed != nil && s.managed(s) }

// entered reports whether the queue has ever decided for this project. Work
// that waits in it cannot leave when whatever put it there has ended.
func (l *lane) entered() bool { return len(l.Instructions)+len(l.Selections) > 0 }

// directed reports whether a project without a policy is in the queue.
func (l *lane) directed(designs []*state) bool {
	return l.entered() || slices.ContainsFunc(designs, func(s *state) bool {
		return len(s.Instructions)+len(s.Relations) > 0
	})
}

// adopt keeps a repository-wide instruction, and what withdraws it, after the
// Design that recorded it has closed.
func (l *lane) adopt(designs []*state) {
	keep := func(lasting func(*v1.ShippingInstruction) bool) {
		for _, s := range designs {
			for _, i := range s.Instructions {
				if lasting(i) {
					l.Instructions = merge(l.Instructions, []*v1.ShippingInstruction{i})
				}
			}
		}
	}
	keep(func(i *v1.ShippingInstruction) bool { return i.Repository })
	keep(func(i *v1.ShippingInstruction) bool {
		return slices.ContainsFunc(l.Instructions, func(o *v1.ShippingInstruction) bool { return o.Id == i.Withdraw })
	})
}

func (c *Controller) armLane(gate *lock, id string, wake time.Time) {
	if gate.stopTimer != nil {
		gate.stopTimer()
		gate.stopTimer = nil
	}
	if !wake.IsZero() {
		gate.stopTimer = c.intervals.AfterFunc(wake.Sub(c.now()), func() { c.wakeDesign(id) })
	}
}

func (c *Controller) decide(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	designs []*state,
) (time.Time, error) {
	var wake time.Time
	for _, target := range l.targets(policy, designs) {
		next, err := c.decideTarget(ctx, l, policy, target, designs)
		if err != nil {
			return wake, err
		}
		if !next.IsZero() && (wake.IsZero() || next.Before(wake)) {
			wake = next
		}
	}
	for _, b := range l.Batches {
		if b.State == batchActive && b.Host == "" {
			if err := c.place(ctx, l, policy, b); err != nil {
				return wake, err
			}
		}
	}
	return wake, nil
}

// decideTarget settles and selects for one target. It returns when to look again.
func (c *Controller) decideTarget(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) (time.Time, error) {
	if err := c.settle(ctx, l, policy, target, designs); err != nil {
		return time.Time{}, err
	}
	in, err := l.input(policy, designs, target, c.now())
	if err != nil {
		return time.Time{}, err
	}
	d, next, err := selection.Decide(in)
	if err != nil {
		return time.Time{}, fmt.Errorf("select releases for %s: %w", target, err)
	}
	was, is := in.State.Batch, next.Batch
	if was != nil && (is == nil || is.ID != was.ID) {
		// Every member already has a receipt of its own.
		if kept := l.batch(l.batchID(target, was.ID)); kept != nil && kept.State == batchActive {
			kept.State = batchReleased
		}
	}
	if is != nil && (was == nil || was.ID != is.ID) {
		l.freeze(target, is, designs)
	}
	return d.Wake, l.remember(target, next)
}

func (l *lane) remember(target string, next selection.State) error {
	data, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("encode shipping selection: %w", err)
	}
	if l.Selections == nil {
		l.Selections = map[string][]byte{}
	}
	l.Selections[target] = data
	return nil
}

func (l *lane) batchID(target, batch string) string {
	return batchPrefix + identity(l.Repository, target) + "-" + batch
}

func (l *lane) freeze(target string, b *selection.Batch, designs []*state) {
	next := &v1.ShippingBatch{
		Id: l.batchID(target, b.ID), Destination: target, Why: b.Why, Frozen: millis(b.FrozenAt),
		State: batchActive,
	}
	for _, m := range b.Members {
		for _, covered := range m.Covers {
			member := &v1.ShippingMember{
				Design: covered.Design, Candidate: covered.Candidate, Changes: covered.Changes, Revision: m.Revision,
			}
			if s := find(designs, covered.Design); s != nil {
				member.Generation = s.Generation
				next.Destinations = s.destinations(s.candidate(covered.Candidate))
			}
			next.Members = append(next.Members, member)
		}
	}
	l.Batches = append(l.Batches, next)
}

func find(designs []*state, id string) *state {
	for _, s := range designs {
		if s.id == id {
			return s
		}
	}
	return nil
}

// settle ends the frozen batch of a target when its Release is complete, or
// when a member is no longer the work that was frozen and nothing uncertain
// was written for it.
func (c *Controller) settle(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) error {
	var kept selection.State
	if data := l.Selections[target]; len(data) > 0 {
		if err := json.Unmarshal(data, &kept); err != nil {
			return fmt.Errorf("decode shipping selection: %w", err)
		}
	}
	if kept.Batch == nil {
		return nil
	}
	b := l.batch(l.batchID(target, kept.Batch.ID))
	if b == nil {
		return nil
	}
	moved, err := c.moved(ctx, l, policy, b, designs)
	if err != nil {
		return err
	}
	outcome := selection.Released
	switch r := hosted(designs, b); {
	case completed(r) && linked(designs, b):
		b.State, b.Revision = batchReleased, r.Revision
	case r != nil && !settled(r):
		return nil
	case r.GetFailure() == restored:
		b.State, b.Detail, outcome = batchDissolved, "the earlier software was restored", selection.Dissolved
	case !frozen(designs, b):
		b.State, b.Detail, outcome = batchDissolved, "a member is no longer the accepted work", selection.Dissolved
	case moved != "" && len(r.GetAttempts()) == 0:
		// The same members are combined with the new base and accepted again.
		b.State, b.Detail, outcome = batchDissolved, "the target moved to "+moved, selection.Dissolved
	default:
		return nil
	}
	next, err := selection.Finish(kept, kept.Batch.ID, outcome)
	if err != nil {
		return fmt.Errorf("finish shipping batch: %w", err)
	}
	return l.remember(target, next)
}

// moved returns the target's base when a batch no longer contains it.
func (c *Controller) moved(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	designs []*state,
) (string, error) {
	base, err := l.targetBase(ctx, policy, b.Destination)
	if err != nil || base == "" || base == b.Base {
		return "", err
	}
	revision := b.Revision
	if host := find(designs, b.Host); host != nil && host.combination() != nil && len(host.Candidates) > 0 {
		revision = host.Candidates[len(host.Candidates)-1].Revision
	}
	if revision == "" {
		return base, nil
	}
	contained, err := workspace.Contains(ctx, l.Repository, revision, base)
	if err != nil {
		return "", fmt.Errorf("compare with the target's base: %w", err)
	}
	if contained {
		return "", nil
	}
	return base, nil
}

// hosted returns the Release that carries out a batch, or nil before it has one.
func hosted(designs []*state, b *v1.ShippingBatch) *v1.Release {
	host := find(designs, b.Host)
	if host == nil {
		return nil
	}
	for _, r := range slices.Backward(host.Releases) {
		if r.Batch == b.Id && r.Host == "" {
			return r
		}
	}
	return nil
}

// linked reports whether every member Design has the shared receipt.
func linked(designs []*state, b *v1.ShippingBatch) bool {
	return !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return s != nil && !s.closed() && !s.release(m.Candidate).GetReleased()
	})
}

// settled reports whether every write of a Release has a known outcome.
func settled(r *v1.Release) bool {
	latest := map[string]*v1.Effect{}
	for _, e := range r.Attempts {
		latest[e.Destination] = e
	}
	for _, e := range latest {
		if !e.Confirmed {
			return false
		}
	}
	return true
}

func frozen(designs []*state, b *v1.ShippingBatch) bool {
	return !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		if s == nil {
			return false
		}
		if s.Delivered != nil {
			// Fulfillment ends its authority for anything not published yet.
			return !s.release(m.Candidate).GetReleased()
		}
		k := s.candidate(m.Candidate)
		return s.closed() || k == nil || k.Revision != m.Revision || !s.accepted(k)
	})
}

// targetBase is the commit that a revision must contain to replace what the
// target has. The policy names a ref, or else the last Release from here
// stands in for it. It is empty when neither is known.
func (l *lane) targetBase(ctx context.Context, policy *shippingPolicy, target string) (string, error) {
	if policy == nil {
		return "", nil
	}
	if policy.Base != "" {
		base, err := workspace.Reference(ctx, l.Repository, policy.Base)
		if err != nil {
			return "", fmt.Errorf("read the target's base: %w", err)
		}
		return base, nil
	}
	for _, b := range slices.Backward(l.Batches) {
		if b.State == batchReleased && b.Destination == target {
			return b.Revision, nil
		}
	}
	return "", nil
}

// place decides which record ships a batch. A revision that is accepted as it
// stands ships unchanged from its own Design. Anything else is a new
// combination with an acceptance of its own.
func (c *Controller) place(ctx context.Context, l *lane, policy *shippingPolicy, b *v1.ShippingBatch) error {
	base, err := l.targetBase(ctx, policy, b.Destination)
	if err != nil {
		return err
	}
	first := b.Members[0]
	combine := slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool { return m.Revision != first.Revision })
	if !combine && base != "" {
		current, e := workspace.Contains(ctx, l.Repository, first.Revision, base)
		if e != nil {
			return fmt.Errorf("compare with the target's base: %w", e)
		}
		combine = !current
	}
	b.Base, b.Host, b.Candidate, b.Revision = base, first.Design, first.Candidate, first.Revision
	if combine {
		b.Host, b.Candidate, b.Revision = b.Id, "", ""
	}
	return nil
}
