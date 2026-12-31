package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/assurance"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/delivery/selection"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	// claimsID is the row that serializes writes to each resource.
	claimsID = "effects/claims"
	// operationOrigin marks a durable command of a guarded transition.
	operationOrigin = "operation"
	// guardedPublisher stands for a transition where selection asks how a target is published.
	guardedPublisher = "guarded-transition"
)

// The states of a transition as people and roles see them.
const (
	transitionPlanned   = "planned"
	transitionWaiting   = "waiting"
	transitionUncertain = "uncertain"
	transitionStopped   = "stopped"
	transitionReplaced  = "replaced"
	transitionDone      = "done"
)

// guarded returns the recorded transitions of a Candidate's Release. Without
// any it is empty and has no version.
func (s *state) guarded(candidate string) (rollout.Ledger, error) {
	l := rollout.Ledger{Release: s.id + "/" + candidate}
	if r := s.release(candidate); r != nil && r.Batch != "" {
		// Several Candidates can have a Release in one batch, and one Candidate
		// several. Each plan has operations of its own.
		l.Release, l.Series = r.Batch, candidate
	}
	if n := s.shelved(candidate); n > 0 {
		l.Series = fmt.Sprintf("%s@%d", candidate, n)
	}
	data := s.record.Ledgers[candidate]
	if len(data) == 0 {
		return l, nil
	}
	if err := json.Unmarshal(data, &l); err != nil {
		return l, fmt.Errorf("decode guarded transitions: %w", err)
	}
	return l, nil
}

// shelved counts the plans of a Candidate's earlier Releases.
func (s *state) shelved(candidate string) int {
	count := 0
	for key := range s.record.Ledgers {
		if strings.HasPrefix(key, candidate+"@") {
			count++
		}
	}
	return count
}

// proposeTransition freezes one planned operation of a Release. It fills in
// everything that an approval decides: the definition of each binding, its
// files and its environment. The caller names bindings by ID only. A plan
// needs no grant. The operation then waits until somebody permits its effects.
func (c *Controller) proposeTransition(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	t rollout.Transition,
) (rollout.Ledger, error) {
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return l, err
	}
	if r.Host != "" {
		return l, stale("this Release is carried out by " + r.Host + "; propose there")
	}
	if held := l.Find(t.ID); held != nil {
		// A repeated proposal keeps what was filled in when it was frozen.
		t.Policy, t.Subject = held.Transition.Policy, cmp.Or(t.Subject, held.Transition.Subject)
		adopt(&t, &held.Transition)
	} else if c.operating(s, r) {
		return l, stale(operationRuns + "; propose when it ends")
	} else {
		if failure := c.freeze(ctx, s, k, &t); failure != nil {
			return l, failure
		}
		if !t.Undoes() {
			// A new plan decides about what it changes. A repeated one decides nothing.
			for _, change := range t.Changes {
				reassessed(r, change.Key())
			}
		}
	}
	next, err := c.dispatcher(s, r, k).Propose(ctx, l, t)
	if err != nil {
		return l, invalid(err.Error())
	}
	return next, nil
}

// adopt takes the frozen bindings into a proposal that names the same ones.
func adopt(t, held *rollout.Transition) {
	known := map[string]rollout.Binding{}
	for _, call := range held.Calls() {
		known[call.Binding.ID] = call.Binding
	}
	for _, call := range editable(t) {
		if b, ok := known[call.Binding.ID]; ok {
			call.Binding = b
		}
	}
}

// editable returns the calls of a transition for a change in place. What the
// transition shared with the caller's plan is copied first.
func editable(t *rollout.Transition) []*rollout.Call {
	var calls []*rollout.Call
	if t.Apply != nil {
		apply := *t.Apply
		t.Apply = &apply
		calls = append(calls, t.Apply)
	}
	t.Changes, t.Probes = slices.Clone(t.Changes), slices.Clone(t.Probes)
	for n := range t.Changes {
		calls = append(calls, &t.Changes[n].Read.Call)
	}
	for n := range t.Probes {
		calls = append(calls, &t.Probes[n].Call)
	}
	if t.Told != nil {
		told := *t.Told
		t.Told = &told
		calls = append(calls, t.Told)
	}
	if t.Recovery != nil {
		recovery := *t.Recovery
		t.Recovery = &recovery
		calls = append(calls, &recovery.Health.Call)
		if recovery.Restore != nil {
			restore := *recovery.Restore
			recovery.Restore = &restore
			calls = append(calls, &restore)
		}
		if recovery.Compatible != nil {
			compatible := *recovery.Compatible
			recovery.Compatible = &compatible
			calls = append(calls, &compatible.Call)
		}
	}
	return calls
}

func (c *Controller) freeze(ctx context.Context, s *state, k *v1.Candidate, t *rollout.Transition) error {
	if t.Subject = cmp.Or(t.Subject, k.Revision); t.Subject != k.Revision &&
		t.Subject != k.Submission.GetPackage().GetDigest() {
		return invalid("the subject of a transition is the accepted revision or package")
	}
	for _, id := range t.Evidence {
		if !slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == id }) {
			return invalid("evidence " + id + " is not an Observation of this Design")
		}
	}
	a, err := c.approvals(ctx, s)
	if err != nil {
		return err
	}
	if a.policy != nil {
		t.Policy = a.policy.version
	}
	for _, call := range editable(t) {
		b, known := a.binding(call.Binding.ID)
		if !known {
			return invalid("nobody has approved a binding " + call.Binding.ID +
				"; the project's agreed policy or an owner instruction defines one")
		}
		if b.Host == c.host {
			b.Host = ""
		}
		if b.Host != "" {
			if _, unknown := c.target(b.Host); unknown != nil {
				return invalid("binding " + b.ID + " runs on a host that is not configured")
			}
		}
		b.Environment = s.Environment.GetVersion()
		call.Binding = b
	}
	if a.policy != nil {
		c.startHosted(s, s.release(k.Submission.Id), k, a.policy)
	}
	return nil
}

// approvals is everything the owner and the agreed policy allow now.
type approvals struct {
	lane     *lane
	policy   *shippingPolicy
	designs  []*state
	revision string
	// standing are the instructions that nobody has withdrawn and that apply now.
	standing []*v1.ShippingInstruction
	// own are the Designs whose instructions define commands for this record.
	own []string
}

func (c *Controller) approvals(ctx context.Context, s *state) (*approvals, error) {
	l, policy, err := c.laneOf(ctx, s)
	if err != nil {
		return nil, err
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return nil, err
	}
	a := &approvals{
		lane: l, policy: policy, designs: designs, revision: cmp.Or(l.PolicyRevision, s.agreement().Base),
	}
	all := l.Instructions
	for _, d := range designs {
		all = merge(all, d.Instructions)
	}
	standing := inEffect(all)
	for _, i := range all {
		if slices.Contains(standing, i.Id) && inForce(i, c.now()) {
			a.standing = append(a.standing, i)
		}
	}
	slices.SortStableFunc(
		a.standing,
		func(x, y *v1.ShippingInstruction) int { return cmp.Compare(x.Recorded, y.Recorded) },
	)
	a.own = []string{s.id}
	if b := s.combination(); b != nil {
		for _, m := range b.Members {
			a.own = append(a.own, m.Design)
		}
	}
	return a, nil
}

// binding returns the definition that is approved now. The latest instruction
// of the owner goes before the policy.
func (a *approvals) binding(id string) (rollout.Binding, bool) {
	for _, i := range slices.Backward(a.standing) {
		if b := i.Binding; b != nil && !i.Hold && b.Id == id && a.defines(i) {
			out := instructed(b)
			out.Source, out.Revision = i.Id, cmp.Or(b.Revision, a.revision)
			return out, true
		}
	}
	if a.policy == nil {
		return rollout.Binding{}, false
	}
	for _, b := range a.policy.Bindings {
		if b.ID == id {
			b.Source, b.Revision = a.policy.version, a.revision
			return b, true
		}
	}
	return rollout.Binding{}, false
}

// defines reports whether an instruction approves its command for this record.
func (a *approvals) defines(i *v1.ShippingInstruction) bool {
	return i.Design == "" || slices.Contains(a.own, i.Design)
}

func instructed(b *v1.CommandBinding) rollout.Binding {
	out := rollout.Binding{
		ID: b.Id, Command: b.Command, Host: b.Host, Enforces: b.Enforces, Synchronous: b.Synchronous,
		Repeatable: b.Repeatable,
	}
	for _, w := range b.Writes {
		reach := rollout.Reach{Kind: w.Kind, ID: w.Id, Action: w.Action, Optional: w.Optional}
		for _, e := range w.Exposes {
			reach.Exposes = append(reach.Exposes, rollout.Exposure{Resource: e.Resource, How: e.How})
		}
		out.Writes = append(out.Writes, reach)
	}
	return out
}

// names reports whether an instruction covers one effect. The star of a
// permission stays within one part of a path. That of a hold does not, so that
// a hold of everything holds everything.
func names(i *v1.ShippingInstruction, change rollout.Change) bool {
	flat := func(id string) string {
		if i.Hold {
			return strings.ReplaceAll(id, "/", "\x00")
		}
		return id
	}
	return slices.ContainsFunc(i.Effects, func(g *v1.EffectGrant) bool {
		matched, err := filepath.Match(flat(g.Id), flat(change.ID))
		if !i.Hold && i.Destination != "" && i.Destination != change.Key() {
			return false
		}
		return g.Kind == change.Kind && g.Action == change.Action && (g.Id == change.ID || err == nil && matched)
	})
}

func appliesTo(i *v1.ShippingInstruction, m *v1.ShippingMember) bool {
	return (i.Design == "" || i.Design == m.Design) && (i.Change == "" || slices.Contains(m.Changes, i.Change))
}

// grants names the instructions that permit one effect for every Change of
// the members, and when the first gap opens.
func (a *approvals) grants(members []*v1.ShippingMember, change rollout.Change) ([]string, int64, bool) {
	var valid []*v1.ShippingInstruction
	var ids []string
	for _, i := range a.standing {
		if !i.Hold && names(i, change) && slices.ContainsFunc(members, func(m *v1.ShippingMember) bool {
			return appliesTo(i, m)
		}) {
			// The coverage of members is that of a named approval.
			valid = append(valid, &v1.ShippingInstruction{
				Approve: []string{change.Authority()}, Design: i.Design, Change: i.Change, Until: i.Until,
			})
			ids = append(ids, i.Id)
		}
	}
	until, complete := approved(valid, members, change.Authority())
	return ids, until, complete && len(members) > 0
}

// concerned leaves the members that a change is made for. One whose audience
// defers or excludes the resource is not, and its owner need not permit it. A
// restoration concerns every member served by the original effect.
func (a *approvals) concerned(
	members []*v1.ShippingMember,
	change rollout.Change,
	restoring bool,
) []*v1.ShippingMember {
	// A delivery destination belongs to its named members. Intermediate
	// effects such as publishing a pin still need every applicable grant.
	dest := change.Key()
	named := slices.ContainsFunc(
		members,
		func(m *v1.ShippingMember) bool { return slices.Contains(m.Destinations, dest) },
	)
	return slices.DeleteFunc(slices.Clone(members), func(m *v1.ShippingMember) bool {
		s := find(a.designs, m.Design)
		return named && !servesDestination(m, dest) || !restoring && s != nil && s.declines(dest)
	})
}

// missing lists the effects that nobody has permitted, so that one answer can settle them all.
func (a *approvals) missing(members []*v1.ShippingMember, q rollout.Authority) []string {
	var out []string
	for _, change := range q.Changes {
		if _, _, granted := a.grants(a.concerned(members, change, q.Restoring), change); !granted {
			out = append(out, change.Authority())
		}
	}
	return out
}

// permitTransition establishes, immediately before a dispatch, that every
// record it rests on still allows each of its effects.
func (c *Controller) permitTransition(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	q rollout.Authority,
) (rollout.Permit, error) {
	refuse := func(reason string) (rollout.Permit, error) {
		return rollout.Permit{}, &rollout.RefusalError{Reason: reason}
	}
	if s.closed() || s.Execution != active || !s.agreement().AuthorizeWork {
		return refuse("the Release's record is not active")
	}
	a, err := c.approvals(ctx, s)
	if err != nil {
		return refuse(err.Error())
	}
	for _, call := range q.Transition.Calls() {
		if b, known := a.binding(call.Binding.ID); !known || !a.approvedAs(b, call.Binding, c.host) {
			return rollout.Permit{}, &rollout.RefusalError{
				Reason:   "binding " + call.Binding.ID + " is no longer approved as it was planned",
				Obsolete: true,
			}
		}
	}
	if paused := pausedAt(r, &q.Transition); len(paused) > 0 && !q.Restoring {
		return refuse("the delivery instructions changed; the Shipper has to resume or replace this for " +
			strings.Join(paused, ", "))
	}
	members := a.lane.members(s, r, k)
	for _, change := range q.Changes {
		if len(a.concerned(members, change, q.Restoring)) == 0 {
			return refuse("no Design wants a change of " + change.Key() + " any more")
		}
	}
	if missing := a.missing(members, q); len(missing) > 0 {
		return rollout.Permit{}, &rollout.RefusalError{
			Reason: "nobody has permitted to " + strings.Join(missing, ", ") + " for every Change of this Release",
			Needs:  missing,
		}
	}
	given, err := a.permit(r, members, q, c.now())
	if err != nil || q.Restoring {
		return given, err
	}
	return given, c.current(ctx, s, r, k, a)
}

// Use the same current policy snapshot as selection. A pre-existing file
// grant or guarded binding cannot override a later project restriction.
func (a *approvals) checkRepository(members []*v1.ShippingMember, destination string) error {
	p := a.lane.defaults
	for _, member := range members {
		s := find(a.designs, member.Design)
		if s == nil {
			return denied("cannot verify project limits for " + member.Design)
		}
		if err := s.checkPublicationPolicy(p); err != nil {
			return err
		}
	}
	if !permitsDestination(&v1.DeliveryBounds{Destinations: p.Destinations, Exclusions: p.Exclusions}, destination) {
		return denied("repository no longer authorizes delivery to " + destination)
	}
	return nil
}

// permit gathers what allows every change of one command now, and until when.
func (a *approvals) permit(
	r *v1.Release,
	members []*v1.ShippingMember,
	q rollout.Authority,
	now time.Time,
) (rollout.Permit, error) {
	var given rollout.Permit
	for _, change := range q.Changes {
		concerned := a.concerned(members, change, q.Restoring)
		if !q.Restoring {
			if err := a.checkRepository(concerned, change.Key()); err != nil {
				return rollout.Permit{}, &rollout.RefusalError{Reason: err.Error()}
			}
		}
		ids, until, _ := a.grants(concerned, change)
		if awaited := assurance.AwaitedBy(r, change.Key(), q.Transition.Step); len(awaited) > 0 && !q.Restoring {
			why := "the plan holds " + change.Key() + " until its claims are met: " + strings.Join(awaited, ", ")
			if q.Transition.Step == "" && assurance.Repeated(r, change.Key()) {
				why += ". Several steps change it; propose this again with the step that it carries out"
			}
			return rollout.Permit{}, &rollout.RefusalError{Reason: why}
		}
		if failure := a.held(concerned, change, q.Restoring, now); failure != nil {
			return rollout.Permit{}, failure
		}
		given.Approvals = append(given.Approvals, change.Authority())
		given.Grants = append(given.Grants, ids...)
		if until != 0 && (given.Expires.IsZero() || moment(until).Before(given.Expires)) {
			given.Expires = moment(until)
		}
	}
	slices.Sort(given.Grants)
	given.Grants = slices.Compact(given.Grants)
	return given, nil
}

// approvedAs compares what is approved now with what was planned. When the
// owner withdrew the approval of the plan, the files of its commit went with it.
func (a *approvals) approvedAs(now, planned rollout.Binding, local string) bool {
	if now.Host == local {
		now.Host = ""
	}
	byOwner := strings.Contains(planned.Source, "/")
	withdrawn := byOwner && !slices.ContainsFunc(a.standing, func(i *v1.ShippingInstruction) bool {
		return i.Id == planned.Source
	})
	return now.Same(planned) && (!withdrawn || now.Revision == planned.Revision)
}

// current asks whether the Release may still go forward.
func (c *Controller) current(ctx context.Context, s *state, r *v1.Release, k *v1.Candidate, a *approvals) error {
	if !s.publishable(k) {
		return &rollout.RefusalError{Reason: r.Candidate + " is no longer the accepted work"}
	}
	if r.Batch == "" {
		// A standalone Shipper can predate the queue. Once the Candidate
		// joins a batch, only that batch may publish it.
		m := &v1.ShippingMember{Design: s.id, Candidate: r.Candidate}
		if b := a.lane.latest(m); b != nil && unfinished(b) {
			return &rollout.RefusalError{Reason: "wait for admission to " + b.Id}
		}
		// Nothing else asks for them where no batch admits the Release.
		if a.policy != nil && s.nextShippingCheck(k, a.policy.Local) != len(a.policy.Local) {
			return &rollout.RefusalError{Reason: "the project's local checks have not all passed for " + k.Revision}
		}
		return nil
	}
	b := a.lane.batch(r.Batch)
	if b == nil {
		return &rollout.RefusalError{Reason: "batch " + r.Batch + " is not in the shipping lane"}
	}
	if err := c.timing(ctx, a.lane, a.policy, b, k, a.designs); err != nil {
		return err
	}
	if err := c.authorizeCombination(ctx, s, k); err != nil {
		return &rollout.RefusalError{Reason: err.Error()}
	}
	return nil
}

// members are the Candidates whose work a Release would put into effect.
func (l *lane) members(s *state, r *v1.Release, k *v1.Candidate) []*v1.ShippingMember {
	if b := l.batch(r.Batch); b != nil {
		return b.Members
	}
	return []*v1.ShippingMember{{Design: s.id, Candidate: r.Candidate, Changes: k.Submission.Changes}}
}

// held asks about holds and windows of the resource and of the exact effect. A
// hold of another destination does not concern it. A restoration ignores windows.
func (a *approvals) held(
	members []*v1.ShippingMember,
	change rollout.Change,
	restoring bool,
	now time.Time,
) error {
	for _, i := range a.standing {
		if i.Hold && names(i, change) && slices.ContainsFunc(members, func(m *v1.ShippingMember) bool {
			return appliesTo(i, m)
		}) {
			return &rollout.RefusalError{
				Reason: change.Key() + " is held: " + i.Text + " (" + i.Id + ")",
				Next:   moment(i.Until),
			}
		}
	}
	in := a.lane.terms(a.policy, a.designs, change.Key(), now)
	// Effect permission does not override a revoked or expired destination grant.
	in.Policies[0].Publisher = guardedPublisher
	_, err := selection.Check(in, covers(members), restoring)
	return refusedBy(err)
}

// claims edits the one row that says which operation may change a resource.
// Its version refuses a second controller.
func (c *Controller) claims(ctx context.Context, change func(map[string]*v1.ResourceClaim) error) error {
	gate := c.gate(claimsID)
	gate.Lock()
	defer gate.Unlock()
	row, found, err := c.db.Delivery(ctx, claimsID)
	if err != nil {
		return fmt.Errorf("read resource claims: %w", err)
	}
	record := &v1.DeliveryRecord{}
	if found {
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return fmt.Errorf("decode resource claims: %w", err)
		}
	}
	if record.Claims == nil {
		record.Claims = map[string]*v1.ResourceClaim{}
	}
	before := proto.CloneOf(record)
	if err = change(record.Claims); err != nil || proto.Equal(before, record) {
		return err
	}
	data, err := proto.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode resource claims: %w", err)
	}
	next := store.DeliveryRecord{ID: claimsID, Version: row.Version + 1, Data: data}
	if err = c.db.SaveDeliveryVersion(ctx, next, nil, nil); err != nil {
		return fmt.Errorf("commit resource claims: %w", err)
	}
	return nil
}

// Claim takes the resources for one operation. A claim that was never
// committed belongs to an operation that has dispatched nothing, and passes on.
func (h *operations) Claim(ctx context.Context, operation string, resources []rollout.Resource) error {
	return h.c.claims(ctx, func(held map[string]*v1.ResourceClaim) error {
		for _, resource := range resources {
			if by := held[resource.Key()]; by.GetCommitted() && by.Operation != operation {
				return &rollout.RefusalError{
					Reason: resource.Key() + " is being changed by " + by.Operation + " of " + by.Release + " in " + by.Design,
				}
			}
		}
		for _, resource := range resources {
			if held[resource.Key()].GetOperation() == operation {
				continue
			}
			held[resource.Key()] = &v1.ResourceClaim{
				Operation: operation, Design: h.s.id, Release: h.r.Candidate, Since: h.c.now().UnixMilli(),
			}
		}
		return nil
	})
}

// Commit makes the claims of an operation final before its dispatch.
func (h *operations) Commit(ctx context.Context, operation string, resources []rollout.Resource) error {
	return h.c.claims(ctx, func(held map[string]*v1.ResourceClaim) error {
		for _, resource := range resources {
			by := held[resource.Key()]
			if by.GetOperation() != operation {
				return &rollout.RefusalError{Reason: "another operation has taken " + resource.Key() + " over"}
			}
			by.Committed = true
		}
		return nil
	})
}

// Free ends the claims of an operation.
func (h *operations) Free(ctx context.Context, operation string) error {
	return h.c.freeClaim(ctx, operation)
}

func (c *Controller) freeClaim(ctx context.Context, operation string) error {
	return c.claims(ctx, func(held map[string]*v1.ResourceClaim) error {
		for key, by := range held {
			if by.Operation == operation {
				delete(held, key)
			}
		}
		return nil
	})
}

// retireClaims runs under the Design gate. If either save fails, the
// original ledger still names the exact claim to free on the next pass.
// No Release or grant is needed after the withdrawal commits.
func (c *Controller) retireClaims(ctx context.Context, s *state) error {
	for _, key := range s.retiring {
		l, err := s.guarded(key)
		if err != nil {
			return err
		}
		changed, err := l.ReleaseClaims(ctx, c.freeClaim)
		if err != nil {
			return fmt.Errorf("retire claims of %s: %w", key, err)
		}
		if changed {
			l.Version++
			data, failure := json.Marshal(l)
			if failure != nil {
				return fmt.Errorf("encode retired ledger: %w", failure)
			}
			s.record.Ledgers[key] = data
		}
	}
	s.retiring = nil
	return nil
}

// operating reports whether a transition of a Release is carried out now.
func (c *Controller) operating(s *state, r *v1.Release) bool {
	_, running := c.underway.Load(operatingKey(s.id, r.Candidate))
	return running
}

// operationRuns is why a Release takes no decision about its operations now.
const operationRuns = "a guarded operation of this Release runs now"

// decisionPatience is how long a decision waits for a pass over the
// operations, which usually only reads.
const decisionPatience = 30 * time.Second

// between has a Shipper's decision about guarded operations wait until none is
// under way. A Shipper can so propose several in a row. One that lasts longer
// refuses the decision, and says so.
func (c *Controller) between(ctx context.Context, m *v1.ActRequest, actor string, decide func() error) error {
	if m.GetTransition() == nil && m.GetRollout().GetTransition() == "" {
		return decide()
	}
	limited, cancel := clock.WithTimeout(ctx, c.intervals, decisionPatience)
	defer cancel()
	for {
		err := decide()
		if err == nil || !strings.Contains(err.Error(), operationRuns) {
			return err
		}
		s, loadErr := c.snapshot(ctx, m.DesignId)
		if loadErr != nil {
			return loadErr
		}
		// A Shipper's rollout that names no Candidate is for the Release it is sent by.
		candidate := m.GetRollout().GetCandidate()
		if candidate == "" || m.GetTransition() != nil {
			candidate = s.invocation(actor).GetSubject().GetId()
		}
		running, _ := c.underway.Load(operatingKey(s.id, candidate))
		if over, waits := running.(chan struct{}); waits {
			select {
			case <-over:
			case <-limited.Done():
			}
		}
		if limited.Err() != nil {
			return err
		}
	}
}

func operatingKey(id, candidate string) string { return id + "/" + candidate + "/" + operationOrigin }

// operate carries the transitions of a Release on, beside the other work of
// its record. A command can take as long as its deadline allows.
func (c *Controller) operate(ctx context.Context, s *state, candidate string) error {
	r := s.release(candidate)
	if r == nil || r.Host != "" || len(s.record.Ledgers[candidate]) == 0 {
		return nil
	}
	l, err := s.guarded(candidate)
	if err != nil || s.pursues(&l) == rests {
		return err
	}
	id, key := s.id, operatingKey(s.id, candidate)
	over := make(chan struct{})
	if _, busy := c.underway.LoadOrStore(key, over); busy {
		return nil
	}
	c.wg.Go(func() {
		gate := c.gate(id)
		gate.Lock()
		defer gate.Unlock()
		defer close(over)
		defer c.underway.Delete(key)
		if failure := c.advanceTransitions(ctx, id, candidate); failure != nil && ctx.Err() == nil {
			c.recoverLater(ctx, id, failure)
		}
	})
	return nil
}

// pursues says what a record may do for its transitions.
func (s *state) pursues(l *rollout.Ledger) course {
	switch {
	case !s.closed() && s.Execution == active && s.agreement().AuthorizeWork && l.Active():
		return carriesOn
	case l.Uncertain():
		return readsBack
	}
	return rests
}

// advanceTransitions runs under the record's gate, which it gives up for each
// command.
func (c *Controller) advanceTransitions(ctx context.Context, id, candidate string) error {
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	r := s.release(candidate)
	l, err := s.guarded(candidate)
	if err != nil || r == nil {
		return err
	}
	d := c.dispatcher(s, r, s.candidate(candidate))
	switch s.pursues(&l) {
	case carriesOn:
		_, err = d.Advance(ctx, l)
	case readsBack:
		_, err = d.ReadBack(ctx, l)
	case rests:
	}
	if err == nil {
		c.armRollouts(s)
	}
	return errors.Join(err)
}

// operationLook is when the transitions should be looked at again, or zero.
func (c *Controller) operationLook(s *state, r *v1.Release) int64 {
	l, err := s.guarded(r.Candidate)
	if err != nil || r.Host != "" || s.pursues(&l) == rests {
		return 0
	}
	later := c.now().Add(lookAgain)
	for n := range l.Transitions {
		if w := l.Transitions[n].Wait; w != nil && w.Until.After(c.now()) && w.Until.Before(later) {
			later = w.Until
		}
	}
	return millis(later)
}

// decideTransition answers a transition that stopped.
func (c *Controller) decideTransition(ctx context.Context, s *state, actor, op string, d *v1.RolloutDecision) error {
	r, k := s.release(d.Candidate), s.candidate(d.Candidate)
	if len(d.Rollback) > 0 {
		return invalid("a transition is undone by a separate one that restores it")
	}
	if c.operating(s, r) {
		return stale(operationRuns + "; decide when it ends")
	}
	l, err := s.guarded(d.Candidate)
	if err != nil {
		return err
	}
	if d.Settled != "" {
		if failure := s.settles(&l, d); failure != nil {
			return failure
		}
	}
	if d.Incident != "" {
		if failure := s.stillStopped(d, l.Find(d.Transition)); failure != nil {
			return failure
		}
	}
	if _, err = c.dispatcher(s, r, k).Decide(ctx, l, d.Transition, rollout.Decision{
		ID: op, Actor: actor, Reason: capture.Summary(d.Reason), Verify: d.Verify, Settled: d.Settled,
	}); err != nil {
		return stale(err.Error())
	}
	return nil
}

// settles accepts only an Observation that was made after the command.
func (s *state) settles(l *rollout.Ledger, d *v1.RolloutDecision) error {
	p := l.Find(d.Transition)
	if p == nil || len(p.Attempts) == 0 {
		return invalid("no command of transition " + d.Transition + " was dispatched")
	}
	a := p.Attempts[len(p.Attempts)-1]
	after := a.At.UnixMilli()
	if done := a.Recovered; done != nil && done.Outcome == rollout.RestorationPending {
		// Both the host's write and the controller learning of it must precede the evidence.
		after = max(after, done.At.UnixMilli())
		if p.Stop != nil {
			after = max(after, p.Stop.At.UnixMilli())
		}
	}
	for _, o := range s.Observations {
		if o.Id == d.Settled && o.UnixMillis > after {
			return nil
		}
	}
	return invalid("name an Observation, made after the command, that shows it can have no further effect")
}

// mirrorTransitions copies what other readers use to the Release.
func (s *state) mirrorTransitions(r *v1.Release, l *rollout.Ledger) error {
	recorded, err := s.rollout(r.Candidate)
	if err != nil {
		return err
	}
	own := func(e *v1.Effect) bool {
		return slices.ContainsFunc(l.Transitions, func(p rollout.Progress) bool { return p.Operation == e.OperationId })
	}
	r.Transitions = nil
	var waiting []string
	for n := range l.Transitions {
		view := transitionView(&l.Transitions[n])
		r.Transitions = append(r.Transitions, view)
		if view.State != transitionDone && view.State != transitionReplaced && view.Detail != "" {
			waiting = append(waiting, view.Id+": "+view.Detail)
		}
	}
	// What a Shipper published by itself stays beside them.
	written := slices.DeleteFunc(slices.Clone(r.Attempts), own)
	r.Health = string(s.operationHealth(l))
	if recorded != nil {
		written = attempts(*recorded)
		r.Health = string(recorded.Status().Health)
		if h := s.operationHealth(l); h != "" {
			r.Health = string(rollout.Worse(recorded.Status().Health, h))
		}
		if text := waits(*recorded); text != "" {
			waiting = append([]string{text}, waiting...)
		}
	}
	r.Attempts = slices.Concat(written, effects(l))
	r.Waiting = capture.Summary(strings.Join(waiting, "; "))
	return nil
}

// operationHealth is that of the guarded operations. One that wrote nothing, at
// resources that the audience has taken off since, has none.
func (s *state) operationHealth(l *rollout.Ledger) rollout.Outcome {
	return l.HealthWithout(func(p *rollout.Progress) bool {
		return len(p.Receipts) == 0 && !p.Uncertain() &&
			!slices.ContainsFunc(p.Transition.Changes, func(c rollout.Change) bool { return !s.declines(c.Key()) })
	})
}

// effects lists the writes that happened or could have. One that is over and is
// known to have changed nothing is neither.
func effects(l *rollout.Ledger) []*v1.Effect {
	var out []*v1.Effect
	for n := range l.Transitions {
		p := &l.Transitions[n]
		restores, health := p.Transition.Undoes(), ""
		if len(p.Transition.Probes) > 0 && (len(p.ReplacedBy) == 0 || p.Confirmed()) {
			// The probes of what completes it judge the parts that it did.
			health = string(p.Health())
		}
		for _, receipt := range p.Receipts {
			out = append(out, &v1.Effect{
				Destination: receipt.Resource.Key(),
				Digest:      receipt.Identity,
				Confirmed:   true,
				OperationId: receipt.Operation,
				UnixMillis:  receipt.At.UnixMilli(),
				Changed:     receipt.Changed,
				Rollback:    restores,
				Health:      health,
			})
		}
		out = append(out, restoredEffects(p, health)...)
		if !p.Uncertain() {
			continue
		}
		last := p.Attempts[len(p.Attempts)-1]
		for _, change := range p.Transition.Changes {
			if p.Receipt(change.Resource) == nil && !p.Missed(change) {
				out = append(out, &v1.Effect{
					Destination: change.Key(), Digest: change.Desired, OperationId: p.Operation, Rollback: restores,
					UnixMillis: last.At.UnixMilli(), Uncertainty: cmp.Or(last.Detail, "awaiting confirmation"),
				})
			}
		}
	}
	return out
}

// restoredEffects covers only the writes of the approved restoring command.
func restoredEffects(p *rollout.Progress, health string) []*v1.Effect {
	back := p.Reverted()
	if back == nil {
		return nil
	}
	var out []*v1.Effect
	for _, change := range p.Transition.Restoration() {
		if receipt := p.Receipt(change.Resource); receipt != nil {
			out = append(
				out,
				&v1.Effect{
					Destination: receipt.Resource.Key(),
					Digest:      receipt.Before,
					Confirmed:   true,
					Changed:     true,
					OperationId: receipt.Operation,
					UnixMillis:  millis(back.At),
					Rollback:    true,
					Health:      health,
				},
			)
		}
	}
	return out
}

func transitionView(p *rollout.Progress) *v1.ReleaseTransition {
	t := &p.Transition
	out := &v1.ReleaseTransition{
		Id:          t.ID,
		Step:        t.Step,
		OperationId: p.Operation,
		Reason:      t.Reason,
		Subject:     t.Subject,
		Policy:      t.Policy,
		Evidence:    t.Evidence,
		After:       t.After,
		Replaces:    t.Replaces,
		Restores:    t.Restores,
		Reverses:    t.Reverses,
		ReplacedBy:  p.ReplacedBy,
		State:       transitionPlanned,
	}
	if t.Apply != nil {
		out.Binding, out.Source, out.Host = t.Apply.Binding.ID, t.Apply.Binding.Source, t.Apply.Binding.Host
	}
	if len(p.Attempts) > 0 {
		last := p.Attempts[len(p.Attempts)-1]
		out.Grants, out.Execution = last.Grants, last.Execution
	}
	for _, change := range t.Changes {
		out.Changes = append(out.Changes, changeView(p, change))
	}
	if len(t.Probes) > 0 {
		out.Health = string(p.Health())
	}
	switch {
	case len(p.ReplacedBy) > 0:
		out.State = transitionReplaced
	case p.Done():
		out.State = transitionDone
	case p.Stop != nil:
		out.State, out.Detail, out.Next = transitionStopped, p.Stop.Reason, p.Choices()
	case p.Wait != nil:
		out.State, out.Detail, out.Needs = transitionWaiting, p.Wait.Reason, p.Wait.Needs
		if !p.Wait.Until.IsZero() {
			out.Detail += " (next at " + p.Wait.Until.UTC().Format(time.RFC3339) + ")"
		}
	case p.Uncertain():
		out.State = transitionUncertain
	}
	return out
}

func changeView(p *rollout.Progress, change rollout.Change) *v1.ReleaseChange {
	out := &v1.ReleaseChange{
		Kind: change.Kind, Id: change.ID, Action: change.Action, Expected: change.Expect, Desired: change.Desired,
		Indirect: change.Indirect,
	}
	for _, seen := range p.Observed {
		if seen.Resource == change.Resource {
			out.Observed, out.ObservedAt, out.Unread = seen.Identity, seen.At.UnixMilli(), seen.Detail
		}
	}
	if receipt := p.Receipt(change.Resource); receipt != nil {
		out.Confirmed, out.Changed, out.Reconciled = true, receipt.Changed, receipt.Reconciled
		out.Evidence = receipt.ID
	}
	return out
}

// dropSpool removes the record of an observation once its result is copied.
func (c *Controller) dropSpool(a *v1.CommandAttempt) {
	if err := os.RemoveAll(c.spool(a)); err != nil {
		c.log.Warn("retained command record", "execution", a.Execution, "error", err)
	}
}
