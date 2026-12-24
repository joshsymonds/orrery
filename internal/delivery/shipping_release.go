package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	// restored is the Failure of a Release whose every write was rolled back.
	restored = "restored"
	// grantApproval is the approval that every member Design's own publication grant gives.
	grantApproval = "grant"
	hostedOrigin  = "hosted"
	// lookAgain is the pause before a wait without a known end is looked at again.
	lookAgain = time.Minute
	// publicationRequested is the History cause of each decision to publish.
	publicationRequested = "publication requested"
	healthy              = string(rollout.Healthy)
)

// completed reports whether nothing of a Release is still under way.
func completed(r *v1.Release) bool {
	return r.GetReleased() && (r.Health == "" || r.Health != string(rollout.Pending))
}

// admitRelease starts the Release of an accepted Candidate once its batch is
// frozen. The Shipper follows when the executable to publish is established.
func (s *state) admitRelease(b *v1.ShippingBatch, k *v1.Candidate, destinations []string) {
	if s.release(k.Submission.Id) != nil {
		return
	}
	s.Releases = append(s.Releases, &v1.Release{
		Candidate: k.Submission.Id, Destinations: destinations, Batch: b.Id, Revision: k.Revision,
	})
}

// releases advances each Release this record carries out.
func (c *Controller) releases(ctx context.Context, s *state) error {
	if s.closed() || s.Execution != active || !s.agreement().AuthorizeWork {
		return nil
	}
	for _, r := range s.Releases {
		k := s.candidate(r.Candidate)
		if r.Batch == "" || r.Host != "" || r.Failure != "" || !s.publishable(k) {
			continue
		}
		if err := c.release(ctx, s, r, k); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) release(ctx context.Context, s *state, r *v1.Release, k *v1.Candidate) error {
	if r.Execution == "" {
		return c.prepareRelease(ctx, s, r, k)
	}
	if r.Released && s.invocation(r.Execution).State == ended && s.publicationOwed(k) {
		// The rollout went on after its Shipper had returned.
		s.publicationDone(k)
		if err := c.save(ctx, s); err != nil {
			return err
		}
	}
	recorded, err := s.rollout(r.Candidate)
	if err != nil || recorded == nil || recorded.Stop != nil || s.beginning(r, recorded) {
		return err
	}
	if next := due(recorded); !next.IsZero() && c.now().Before(next) {
		return nil
	}
	if len(recorded.Waits) == 0 && len(recorded.Unreported) == 0 && recorded.Status().Health != rollout.Pending {
		return nil
	}
	_, err = c.engine(s, r, k).Advance(ctx, *recorded)
	return errors.Join(err)
}

// beginning reports a rollout that waits for its Shipper's first decision.
func (s *state) beginning(r *v1.Release, state *rollout.State) bool {
	if len(state.Waits) > 0 {
		return false
	}
	return !slices.ContainsFunc(state.Effects, func(e rollout.Effect) bool { return len(e.Attempts) > 0 }) &&
		!slices.ContainsFunc(s.History, func(h *v1.HistoryEntry) bool {
			return h.Cause == publicationRequested && h.Subject.GetId() == r.Candidate
		})
}

// due is the earliest time at which a waiting rollout should look again.
func due(state *rollout.State) time.Time {
	var next time.Time
	for _, w := range state.Waits {
		if !w.Until.IsZero() && (next.IsZero() || w.Until.Before(next)) {
			next = w.Until
		}
	}
	return next
}

// nextLook is when a rollout that waits should look again, in Unix
// milliseconds. Nothing announces that a destination is back online, so a
// wait without a time of its own is looked at every so often.
func (c *Controller) nextLook(s *state, r *v1.Release) int64 {
	recorded, err := s.rollout(r.Candidate)
	if err != nil || recorded == nil || recorded.Stop != nil || len(recorded.Waits) == 0 || s.closed() {
		return 0
	}
	if at := due(recorded); !at.IsZero() {
		return millis(at)
	}
	return millis(c.now().Add(lookAgain))
}

func (s *state) rollout(candidate string) (*rollout.State, error) {
	data := s.record.Rollouts[candidate]
	if len(data) == 0 {
		return nil, nil //nolint:nilnil // A Release without a policy has no rollout.
	}
	recorded := new(rollout.State)
	if err := json.Unmarshal(data, recorded); err != nil {
		return nil, fmt.Errorf("decode rollout: %w", err)
	}
	return recorded, nil
}

// laneOf reads the current lane and policy that govern this record.
func (c *Controller) laneOf(ctx context.Context, s *state) (*lane, *shippingPolicy, error) {
	l, err := c.loadLane(ctx, laneID(s.agreement().Repository))
	if err != nil {
		return nil, nil, err
	}
	l.Repository = s.agreement().Repository
	revision := cmp.Or(l.PolicyRevision, s.agreement().Base)
	policy, err := readPolicy(ctx, l.Repository, revision)
	return l, policy, err
}

func (c *Controller) prepareRelease(ctx context.Context, s *state, r *v1.Release, k *v1.Candidate) error {
	_, policy, err := c.laneOf(ctx, s)
	if err != nil {
		return err
	}
	var refused *rollout.RefusalError
	if err = c.opening(ctx, s, r, k); errors.As(err, &refused) {
		// The lane wakes this record again when time or a decision allows it.
		return c.holdRelease(ctx, s, r, refusal(refused))
	} else if err != nil {
		return err
	}
	if policy != nil {
		ready, prepareErr := c.planRelease(ctx, s, r, k, policy)
		if prepareErr != nil || !ready {
			return prepareErr
		}
		c.startHosted(s, r, k, policy)
	}
	r.Waiting = ""
	r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, k.Submission.Id)).Id
	return c.save(ctx, s)
}

func refusal(r *rollout.RefusalError) string {
	if r.Next.IsZero() {
		return r.Reason
	}
	return r.Reason + " (next at " + r.Next.UTC().Format(time.RFC3339) + ")"
}

// opening asks whether timing would let a first write happen now. A Shipper
// starts only when it has something to do.
func (c *Controller) opening(ctx context.Context, s *state, r *v1.Release, k *v1.Candidate) error {
	l, policy, err := c.laneOf(ctx, s)
	if err != nil {
		return err
	}
	b := l.batch(r.Batch)
	if b == nil {
		return &rollout.RefusalError{Reason: "batch " + r.Batch + " is not in the shipping lane"}
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return err
	}
	in, err := l.input(policy, designs, b.Destination, c.now())
	if err != nil {
		return err
	}
	return c.timing(ctx, l, policy, b, k, in)
}

func (s *state) publicationOwed(k *v1.Candidate) bool {
	return slices.ContainsFunc(k.Submission.Changes, func(id string) bool {
		ch := s.change(id)
		return ch.Candidate == k.Submission.Id && ch.Phase != released
	})
}

func (s *state) publicationDone(k *v1.Candidate) {
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = released
	}
	s.handoff(k)
}

// planRelease establishes the bytes and the state of each destination, and
// freezes both. It returns false while something is still missing.
func (c *Controller) planRelease(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	policy *shippingPolicy,
) (bool, error) {
	if s.record.Rollouts[r.Candidate] != nil {
		return true, nil
	}
	artifact, why, err := c.executable(ctx, s, r, k, policy)
	if err != nil {
		return false, err
	}
	plan, planErr := policy.plan(r.Batch, r.Destinations)
	if planErr != nil && why == "" {
		why = planErr.Error()
	}
	if why == "" {
		why = observeTargets(&plan)
	}
	if why != "" {
		return false, c.blockRelease(ctx, s, r, why)
	}
	if artifact == nil {
		return false, c.holdRelease(ctx, s, r, "the executable is being prepared")
	}
	plan.Artifact = *artifact
	r.Digest = artifact.Digest
	if _, err = c.engine(s, r, k).Start(ctx, plan, nil); err != nil {
		return false, c.blockRelease(ctx, s, r, err.Error())
	}
	return true, nil
}

// blockRelease tells the owner, once per reason, that only a decision or a
// repair outside Orrery lets this Release go on.
func (c *Controller) blockRelease(ctx context.Context, s *state, r *v1.Release, why string) error {
	if r.Waiting != capture.Summary(why) {
		s.notify(owner, r.Candidate, "release blocked")
	}
	return c.holdRelease(ctx, s, r, why)
}

// holdRelease records why a Release cannot start, once per reason.
func (c *Controller) holdRelease(ctx context.Context, s *state, r *v1.Release, why string) error {
	why = capture.Summary(why)
	if r.Waiting == why {
		return nil
	}
	r.Waiting = why
	c.history(s, controllerActor, "", "release waits", why, subject(releaseKind, r.Candidate))
	return c.save(ctx, s)
}

// observeTargets pins what each destination holds before the first write.
func observeTargets(plan *rollout.Plan) string {
	for n := range plan.Stages {
		for m := range plan.Stages[n].Destinations {
			d := &plan.Stages[n].Destinations[m]
			held, err := publication.Look(d.Path)
			switch {
			case err == nil:
				d.Expect = held.Digest
			case errors.Is(err, publication.ErrOffline) && d.Optional:
				d.Expect = publication.Absent
			default:
				return "destination " + d.Path + " cannot be read: " + err.Error()
			}
		}
	}
	return ""
}

// executable establishes the accepted bytes. A tracked file is already
// accepted with its commit. Another package comes from trusted storage, or
// from one build that every request for the same source shares.
func (c *Controller) executable(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	policy *shippingPolicy,
) (*rollout.Artifact, string, error) {
	a := s.agreement()
	data, blob, err := workspace.File(ctx, a.Repository, k.Revision, a.Artifact)
	if err != nil {
		return nil, "", fmt.Errorf("read the accepted executable: %w", err)
	}
	if blob != "" {
		sum := sha256.Sum256(data)
		return &rollout.Artifact{
			Digest:  "sha256:" + hex.EncodeToString(sum[:]),
			Tracked: &rollout.Tracked{Repository: a.Repository, Revision: k.Revision, Path: a.Artifact},
		}, "", nil
	}
	return c.produced(ctx, s, r, k, policy)
}

// engine carries out rollouts for one Release while this record's gate is held.
func (c *Controller) engine(s *state, r *v1.Release, k *v1.Candidate) rollout.Engine {
	return rollout.Engine{
		Store: publication.Store{Dir: filepath.Join(c.root, "packages")},
		Clock: c.intervals,
		Hooks: &shipment{c: c, s: s, r: r, k: k},
	}
}

// shipment gives a rollout its persistence and its authority.
type shipment struct {
	c *Controller
	s *state
	r *v1.Release
	k *v1.Candidate
}

// Save commits the rollout with the record it belongs to.
func (h *shipment) Save(ctx context.Context, state rollout.State) error {
	if err := os.MkdirAll(filepath.Join(h.c.root, "packages"), 0o700); err != nil {
		return fmt.Errorf("prepare the package store: %w", err)
	}
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode rollout: %w", err)
	}
	if h.s.record.Rollouts == nil {
		h.s.record.Rollouts = map[string][]byte{}
	}
	h.s.record.Rollouts[h.r.Candidate] = data
	mirror(h.r, state)
	return h.c.save(ctx, h.s)
}

// Permit decides on one write from the records as they are now.
func (h *shipment) Permit(ctx context.Context, request rollout.Request) (rollout.Permit, error) {
	return h.c.permit(ctx, h.s, h.r, h.k, request.Destination.Path, request.Action == rollout.Rollback)
}

// Retrieve supplies an executable that Git does not track.
func (h *shipment) Retrieve(ctx context.Context, digest string, out io.Writer) error {
	return h.c.retrieve(ctx, h.s, h.k, digest, out)
}

// Report adds a rollout's event to the history in the save that follows. A
// stop also reaches whoever can decide about it.
func (h *shipment) Report(_ context.Context, event rollout.Event) error {
	sub := subject(releaseKind, h.r.Candidate)
	detail := strings.TrimSpace(event.Destination + " " + string(event.Outcome) + " " + event.Detail)
	h.c.history(h.s, controllerActor, "", "release "+string(event.Kind), capture.Summary(detail), sub)
	if event.Kind != rollout.StoppedEvent {
		return nil
	}
	if i := h.s.invocation(h.r.Execution); i.GetState() == ended && !h.s.closed() {
		if h.s.combination() == nil && h.r.Released {
			h.s.direct(event.ID, "release health "+string(event.Outcome), h.k.Revision)
		}
		h.s.notify(owner, event.ID, "rollout stopped")
	}
	return nil
}

// mirror copies the facts of a rollout that other readers and Designs use.
func mirror(r *v1.Release, state rollout.State) {
	status := state.Status()
	r.Released, r.Health = status.Released, string(status.Health)
	r.Digest = state.Plan.Artifact.Digest
	r.Attempts = nil
	for n := range state.Effects {
		e := &state.Effects[n]
		health := ""
		if len(e.Verifications) > 0 {
			health = string(e.Verifications[len(e.Verifications)-1].Outcome)
		}
		for _, a := range e.Attempts {
			if a.Outcome == rollout.NotApplied {
				continue
			}
			effect := &v1.Effect{
				Destination: path(state.Plan, e.Destination), Digest: e.Digest, OperationId: e.ID,
				Confirmed: a.Outcome == rollout.Confirmed, UnixMillis: a.At.UnixMilli(), Health: health,
				Rollback: e.Action == rollout.Rollback,
			}
			if !effect.Confirmed {
				effect.Uncertainty = cmp.Or(a.Detail, "awaiting confirmation")
			} else if e.Receipt != nil {
				effect.Changed = e.Receipt.Changed
			}
			r.Attempts = append(r.Attempts, effect)
		}
	}
	var waits []string
	if state.Stop != nil {
		waits = append(waits, "stopped at "+state.Stop.Destination+": "+state.Stop.Reason)
	}
	for _, w := range state.Waits {
		text := w.Destination + ": " + w.Reason
		if !w.Until.IsZero() {
			text += " (next at " + w.Until.UTC().Format(time.RFC3339) + ")"
		}
		waits = append(waits, text)
	}
	r.Waiting, r.Failure = capture.Summary(strings.Join(waits, "; ")), ""
	if len(status.Restored) > 0 && len(status.Restoring) == 0 {
		r.Failure = restored
	}
}

func destinationID(plan rollout.Plan, path string) string {
	for _, stage := range plan.Stages {
		for _, d := range stage.Destinations {
			if d.Path == path {
				return d.ID
			}
		}
	}
	return path
}

func path(plan rollout.Plan, id string) string {
	for _, stage := range plan.Stages {
		for _, d := range stage.Destinations {
			if d.ID == id {
				return d.Path
			}
		}
	}
	return id
}

// permit establishes, immediately before a write, that every record it rests
// on still allows it. It reads other records without their gates.
func (c *Controller) permit(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	dest string,
	rollback bool,
) (rollout.Permit, error) {
	refuse := func(reason string) (rollout.Permit, error) {
		return rollout.Permit{}, &rollout.RefusalError{Reason: reason}
	}
	if s.closed() || s.Execution != active {
		return refuse("the Release's record is not active")
	}
	l, policy, err := c.laneOf(ctx, s)
	if err != nil {
		return refuse(err.Error())
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return refuse(err.Error())
	}
	if r.Batch == "" {
		if failure := c.unbatched(l, policy, designs, s, r, k, dest); failure != nil {
			return rollout.Permit{}, failure
		}
		return rollout.Permit{Approvals: []string{grantApproval}}, nil
	}
	b := l.batch(r.Batch)
	if b == nil {
		return refuse("batch " + r.Batch + " is not in the shipping lane")
	}
	in, err := l.input(policy, designs, b.Destination, c.now())
	if err != nil {
		return refuse(err.Error())
	}
	given := l.approvals(designs, b, dest, c.now())
	if rollback {
		return given, nil
	}
	if !s.publishable(k) {
		return refuse(r.Candidate + " is no longer the accepted work")
	}
	if failure := c.timing(ctx, l, policy, b, k, in); failure != nil {
		return rollout.Permit{}, failure
	}
	if failure := holding(in, b.Members, dest); failure != nil {
		return rollout.Permit{}, failure
	}
	if policy != nil {
		if err = c.authorizeMembers(ctx, s, k, b); err != nil {
			return refuse(err.Error())
		}
	}
	given.Approvals = append(given.Approvals, grantApproval)
	return given, nil
}

// timing applies the grants, holds, windows and base of a batch.
func (c *Controller) timing(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	k *v1.Candidate,
	in selection.Input,
) error {
	if b.State == batchDissolved {
		return &rollout.RefusalError{Reason: b.Id + " was dissolved: " + b.Detail}
	}
	if b.State != batchActive || in.State.Batch == nil {
		return holding(in, b.Members, b.Destination)
	}
	base, err := l.targetBase(ctx, policy, b.Destination)
	if err != nil {
		return &rollout.RefusalError{Reason: err.Error()}
	}
	effect := selection.Effect{Batch: in.State.Batch.ID, AcceptedBase: base, ObservedBase: base}
	if base != "" {
		current, e := workspace.Contains(ctx, l.Repository, k.Revision, base)
		if e != nil {
			return &rollout.RefusalError{Reason: "compare with the target's base: " + e.Error()}
		}
		if !current {
			effect.AcceptedBase = cmp.Or(b.Base, k.Submission.Base)
			c.wakeDesign(l.id)
		}
	}
	return refusedBy(selection.Validate(in, effect))
}

// unbatched applies holds, windows and grants that arrived after a Release
// had already started without a batch.
func (c *Controller) unbatched(
	l *lane,
	policy *shippingPolicy,
	designs []*state,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	dest string,
) error {
	if !l.directed(designs) && !slices.ContainsFunc(s.Grants, func(g *v1.GrantRecord) bool {
		return g.Grant.Revoke || g.Grant.Expires != 0
	}) {
		return nil
	}
	in, err := l.input(policy, designs, policy.primary(r.Destinations), c.now())
	if err != nil {
		return &rollout.RefusalError{Reason: err.Error()}
	}
	in.State.Batch = &selection.Batch{ID: k.Submission.Id, Members: []selection.Member{{
		Revision: k.Revision,
		Covers: []selection.Covered{{
			Design: s.id, Candidate: k.Submission.Id, Changes: k.Submission.Changes,
		}},
	}}}
	if failure := refusedBy(selection.Validate(in, selection.Effect{Batch: k.Submission.Id})); failure != nil {
		return failure
	}
	return holding(in, []*v1.ShippingMember{{Design: s.id, Changes: k.Submission.Changes}}, dest)
}

// refusedBy keeps the time at which selection says to ask again.
func refusedBy(err error) error {
	var refused *selection.RefusedError
	switch {
	case errors.As(err, &refused):
		return &rollout.RefusalError{Reason: refused.Error(), Next: refused.Wake}
	case err != nil:
		return &rollout.RefusalError{Reason: err.Error()}
	}
	return nil
}

// holding applies the owner's holds to one destination. Selection covers only
// the destination that a batch competes for, and only until it is released.
func holding(in selection.Input, members []*v1.ShippingMember, dest string) error {
	for _, i := range in.Instructions {
		if !i.Hold || i.From.After(in.Now) || !i.Until.IsZero() && !in.Now.Before(i.Until) ||
			i.Scope.Destination != "" && i.Scope.Destination != dest {
			continue
		}
		if i.Scope.Design == "" || slices.ContainsFunc(members, func(m *v1.ShippingMember) bool {
			return m.Design == i.Scope.Design && (i.Scope.Change == "" || slices.Contains(m.Changes, i.Scope.Change))
		}) {
			return &rollout.RefusalError{Reason: "hold " + i.ID, Next: i.Until}
		}
	}
	return nil
}

// approvals lists what the owner approved for a destination and until when.
func (l *lane) approvals(designs []*state, b *v1.ShippingBatch, dest string, now time.Time) rollout.Permit {
	var given rollout.Permit
	all := slices.Clone(l.Instructions)
	for _, s := range designs {
		all = append(all, s.Instructions...)
	}
	withdrawn := map[string]bool{}
	for _, i := range all {
		withdrawn[i.Withdraw] = true
	}
	for _, i := range all {
		if withdrawn[i.Id] || !inForce(i, now) || i.Destination != "" && i.Destination != dest ||
			!concerns(i, b.Members) {
			continue
		}
		given.Approvals = append(given.Approvals, i.Approve...)
		if len(i.Approve) > 0 && i.Until != 0 && (given.Expires.IsZero() || moment(i.Until).Before(given.Expires)) {
			given.Expires = moment(i.Until)
		}
	}
	return given
}

func inForce(i *v1.ShippingInstruction, now time.Time) bool {
	return i.From <= now.UnixMilli() && (i.Until == 0 || i.Until > now.UnixMilli())
}

func concerns(i *v1.ShippingInstruction, members []*v1.ShippingMember) bool {
	return i.Design == "" || slices.ContainsFunc(members, func(m *v1.ShippingMember) bool {
		return m.Design == i.Design && (i.Change == "" || slices.Contains(m.Changes, i.Change))
	})
}

// publishRollout carries a planned Release as far as it can go now. The
// controller continues it when a wait ends, without another call.
func (c *Controller) publishRollout(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	recorded, err := s.rollout(r.Candidate)
	if err != nil {
		return err
	}
	c.history(s, r.Execution, m.OperationId, publicationRequested, m.GetPublish(), subject(releaseKind, r.Candidate))
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	if _, err = c.engine(s, r, k).Advance(ctx, *recorded); err != nil {
		return fmt.Errorf("carry out the Release: %w", err)
	}
	out.Effect = &v1.Effect{Destination: m.GetPublish(), Uncertainty: cmp.Or(r.Waiting, "not attempted yet")}
	for _, e := range slices.Backward(r.Attempts) {
		if e.Destination == m.GetPublish() && !e.Rollback {
			out.Effect = proto.CloneOf(e)
			break
		}
	}
	if out.Effect.Confirmed && r.Waiting != "" {
		out.Effect.Uncertainty = r.Waiting
	}
	return nil
}

// steer records a decision about a stopped rollout and carries it out.
func (c *Controller) steer(ctx context.Context, s *state, actor, op string, d *v1.RolloutDecision) error {
	r, k := s.release(d.Candidate), s.candidate(d.Candidate)
	if r == nil || k == nil {
		return invalid("select a Release of this record")
	}
	if r.Host != "" {
		return stale("this Release is carried out by " + r.Host + "; decide there")
	}
	recorded, err := s.rollout(d.Candidate)
	if err != nil {
		return err
	}
	if recorded == nil && len(d.Rollback) == 0 && r.Execution == "" && r.Builds > 0 {
		return c.rebuild(ctx, s, r, k)
	}
	if recorded == nil {
		return stale("the project's policy defines no staged rollout; publish again to reconcile a destination")
	}
	choice := rollout.Decision{ID: op, Actor: actor, Reason: capture.Summary(d.Reason)}
	for _, dest := range d.Rollback {
		choice.Rollback = append(choice.Rollback, destinationID(recorded.Plan, dest))
	}
	e := c.engine(s, r, k)
	decide := e.Retry
	if len(choice.Rollback) > 0 {
		decide = e.Rollback
	}
	next, err := decide(ctx, *recorded, choice)
	if err != nil {
		return stale(err.Error())
	}
	if _, err = e.Advance(ctx, next); err != nil {
		return fmt.Errorf("carry out the decision: %w", err)
	}
	return nil
}
