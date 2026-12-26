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
	// restored is the Failure of a Release whose every write was rolled back,
	// and partlyRestored of one that some destination still has.
	restored       = "restored"
	partlyRestored = "partly restored"
	// grantApproval is the approval that every member Design's own publication grant gives.
	grantApproval = "grant"
	hostedOrigin  = "hosted"
	// noResult is the exit status of a hosted check that found nothing to
	// report, which sysexits.h calls a temporary failure.
	noResult = 75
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
	if r := s.release(k.Submission.Id); r != nil && r.Batch == b.Id {
		return
	}
	earlier := s.planned(k.Submission.Id)
	// An earlier Candidate of a combination can no longer ship.
	for _, r := range slices.Clone(s.Releases) {
		if r.Batch == b.Id && r.Host == "" && len(r.Attempts) == 0 {
			s.withdraw(r)
		}
	}
	next := &v1.Release{
		Candidate: k.Submission.Id, Destinations: destinations, Batch: b.Id, Revision: k.Revision,
	}
	resume(next, earlier)
	s.Releases = append(s.Releases, next)
}

// releases advances each Release this record carries out.
func (c *Controller) releases(ctx context.Context, s *state) error {
	// A long step inside one Release reads the record again.
	for _, k := range slices.Clone(s.Candidates) {
		id := k.Submission.Id
		if err := c.operate(ctx, s, id); err != nil {
			return err
		}
		if err := c.reportOperations(ctx, s, id); err != nil {
			return err
		}
		r := s.release(id)
		recorded, err := s.rollout(id)
		if err != nil {
			return err
		}
		if s.reshare(r, recorded) {
			err = c.save(ctx, s)
		}
		if err != nil {
			return err
		}
		switch s.course(r, recorded) {
		case carriesOn:
			err = c.release(ctx, s, r, s.candidate(id), recorded)
		case readsBack:
			_, err = c.engine(s, r, s.candidate(id)).ReadBack(ctx, *recorded)
		case rests:
		}
		if err != nil {
			return errors.Join(err)
		}
	}
	return nil
}

// course is what a record may still do for one of its Releases.
type course int

const (
	// rests leaves the Release as it is.
	rests course = iota
	// carriesOn advances it.
	carriesOn
	// readsBack only establishes what became of its last write.
	readsBack
)

// course decides whether a Release goes on. An accepted Candidate is
// published, and a rollback that was requested is finished whatever became of
// the Candidate since. A Release that may not go on still learns the result of
// a write that is unknown.
func (s *state) course(r *v1.Release, recorded *rollout.State) course {
	if r == nil || r.Batch == "" || r.Host != "" {
		return rests
	}
	restoring := recorded != nil && recorded.Restoring()
	goes := restoring || r.Failure == "" && s.publishable(s.candidate(r.Candidate))
	switch {
	case !s.closed() && goes:
		if s.Execution == active && s.agreement().AuthorizeWork {
			return carriesOn
		}
	case recorded != nil && recorded.Uncertain():
		return readsBack
	}
	return rests
}

// uncertain reports whether a planned write of this record has an unknown
// result, or one whose verification still binds its host and resources.
func (s *state) uncertain() bool {
	return slices.ContainsFunc(s.Releases, func(r *v1.Release) bool {
		recorded, err := s.rollout(r.Candidate)
		if err == nil && recorded != nil && recorded.Uncertain() && s.course(r, recorded) == readsBack {
			return true
		}
		l, err := s.guarded(r.Candidate)
		return err == nil && (l.Uncertain() || l.Unjudged())
	})
}

func (c *Controller) release(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	recorded *rollout.State,
) error {
	if r.Execution == "" {
		return c.prepareRelease(ctx, s, r, k)
	}
	if completed(r) && s.invocation(r.Execution).State == ended && s.publicationOwed(k) {
		// The rollout went on after its Shipper had returned.
		s.publicationDone(k)
		if err := c.save(ctx, s); err != nil {
			return err
		}
	}
	if !c.continues(s, r, recorded) {
		return nil
	}
	_, err := c.engine(s, r, k).Advance(ctx, *recorded)
	return errors.Join(err)
}

// continues reports whether a rollout has begun and has something left to do.
func (c *Controller) continues(s *state, r *v1.Release, recorded *rollout.State) bool {
	return recorded != nil && recorded.Active() && !s.beginning(r, recorded) && !c.busy(s, r)
}

// busy reports a rollout whose activation or health check runs now.
func (c *Controller) busy(s *state, r *v1.Release) bool {
	_, running := c.underway.Load(s.id + "/" + r.Candidate)
	return running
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

// nextLook is when this record should look at a Release again, in Unix
// milliseconds, or zero. Nothing announces that a destination is back online,
// so a wait without a time of its own is looked at every so often.
func (c *Controller) nextLook(s *state, r *v1.Release) int64 {
	recorded, err := s.rollout(r.Candidate)
	if err != nil || s.release(r.Candidate) != r {
		return 0
	}
	switch s.course(r, recorded) {
	case rests:
		return 0
	case carriesOn:
		if r.Execution == "" && r.Waiting == "" || r.Execution != "" && !c.continues(s, r, recorded) {
			return 0
		}
	case readsBack:
	}
	later := c.now().Add(lookAgain)
	if recorded != nil {
		if at := due(recorded); at.After(c.now()) && at.Before(later) {
			later = at
		}
	}
	return millis(later)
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
		if ctx.Err() != nil {
			return err
		}
		return c.holdRelease(ctx, s, r, err.Error(), nil)
	}
	// A Shipper starts only when it has something to do.
	var refused *rollout.RefusalError
	if _, err = c.permit(ctx, s, r, k, policy.primary(r.Destinations), false); err != nil &&
		!errors.As(err, &refused) {
		return err
	}
	if refused != nil && (policy == nil || !r.Blocked || operated(r)) {
		// The lane wakes this record again when time or a decision allows it.
		return c.holdRelease(ctx, s, r, refusal(refused), refused.Needs)
	}
	if policy != nil {
		// Its Shipper plans the operations of a Release that installs no file.
		if !operated(r) {
			ready, prepareErr := c.planRelease(ctx, s, r, k, policy, refused)
			if prepareErr != nil || !ready {
				return prepareErr
			}
		}
		c.startHosted(s, r, k, policy)
	}
	r.Waiting, r.Blocked, r.Needs = "", false, nil
	r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, k.Submission.Id)).Id
	return c.save(ctx, s)
}

func refusal(r *rollout.RefusalError) string {
	if r.Next.IsZero() {
		return r.Reason
	}
	return r.Reason + " (next at " + r.Next.UTC().Format(time.RFC3339) + ")"
}

func (s *state) publicationOwed(k *v1.Candidate) bool {
	return slices.ContainsFunc(k.Submission.Changes, func(id string) bool {
		ch := s.change(id)
		return ch.Candidate == k.Submission.Id && ch.Phase != released
	})
}

func (s *state) publicationDone(k *v1.Candidate) {
	for _, id := range k.Submission.Changes {
		if ch := s.change(id); ch.Candidate == k.Submission.Id {
			ch.Phase = released
		}
	}
	s.handoff(k)
}

// planRelease establishes the bytes and the state of each destination, and
// freezes both. It returns false while something is still missing. A blocked
// Release that may not write now only learns whether its repair was made, so
// that a batch that was set aside for it can come back.
func (c *Controller) planRelease(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	policy *shippingPolicy,
	refused *rollout.RefusalError,
) (bool, error) {
	if s.record.Rollouts[r.Candidate] != nil {
		return true, nil
	}
	artifact, why, err := c.executable(ctx, s, r, k, policy)
	var busy *rollout.RefusalError
	if errors.As(err, &busy) {
		return false, c.holdRelease(ctx, s, r, refusal(busy), nil)
	}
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
		return false, c.holdRelease(ctx, s, r, "the executable is being prepared", nil)
	}
	plan.Artifact = *artifact
	if err = plan.Validate(); err != nil {
		return false, c.blockRelease(ctx, s, r, err.Error())
	}
	if refused != nil {
		return false, c.holdRelease(ctx, s, r, refusal(refused), refused.Needs)
	}
	r.Digest = artifact.Digest
	if _, err = c.engine(s, r, k).Start(ctx, plan, nil); err != nil {
		return false, c.blockRelease(ctx, s, r, err.Error())
	}
	return true, nil
}

// blockRelease tells the owner, once per reason, that only a decision or a
// repair outside Orrery lets this Release go on.
func (c *Controller) blockRelease(ctx context.Context, s *state, r *v1.Release, why string) error {
	if !r.Blocked || r.Waiting != capture.Summary(why) {
		s.notify(owner, r.Candidate, "release blocked")
	}
	return c.waitRelease(ctx, s, r, why, true, nil)
}

// holdRelease records why a Release cannot start, once per reason.
// needs names the approvals that only a decision brings.
func (c *Controller) holdRelease(ctx context.Context, s *state, r *v1.Release, why string, needs []string) error {
	return c.waitRelease(ctx, s, r, why, false, needs)
}

func (c *Controller) waitRelease(
	ctx context.Context,
	s *state,
	r *v1.Release,
	why string,
	blocked bool,
	needs []string,
) error {
	why = capture.Summary(why)
	if r.Waiting == why && r.Blocked == blocked && slices.Equal(r.Needs, needs) {
		return nil
	}
	r.Waiting, r.Blocked, r.Needs = why, blocked, needs
	c.history(s, controllerActor, "", "release waits", why, subject(releaseKind, r.Candidate))
	return c.save(ctx, s)
}

// observeTargets pins what each destination holds before the first write. One
// that is away or busy is read when the rollout reaches it.
func observeTargets(plan *rollout.Plan) string {
	for n := range plan.Stages {
		for m := range plan.Stages[n].Destinations {
			d := &plan.Stages[n].Destinations[m]
			held, err := publication.Look(d.Path)
			switch {
			case err == nil:
				d.Expect = held.Digest
			case errors.Is(err, publication.ErrOffline), errors.Is(err, publication.ErrBusy):
				d.Expect = ""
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
	h := &shipment{c: c, s: s, r: r, k: k}
	return rollout.Engine{
		Store: publication.Store{Dir: filepath.Join(c.root, "packages")}, Clock: c.intervals, Hooks: h,
		Outside: h.outside,
	}
}

// shipment gives a rollout its persistence and its authority.
type shipment struct {
	c *Controller
	s *state
	r *v1.Release
	k *v1.Candidate
}

// outside gives up the record's gate for a step that can take as long as its
// deadline, so that a decision made meanwhile governs the next write. The
// caller has saved the record. It is read again before the rollout goes on, so
// a caller further out must look its Release up again.
func (h *shipment) outside(ctx context.Context, step func()) error {
	key := h.s.id + "/" + h.r.Candidate
	h.c.underway.Store(key, true)
	defer h.c.underway.Delete(key)
	func() {
		h.s.gate.Unlock()
		defer h.s.gate.Lock()
		step()
	}()
	return h.refresh(ctx, func(s *state) bool { return s.record.Rollouts[h.r.Candidate] != nil })
}

// refresh reads the record again after its gate was given up.
func (h *shipment) refresh(ctx context.Context, stands func(*state) bool) error {
	fresh, err := h.c.load(context.WithoutCancel(ctx), h.s.id)
	if err != nil {
		return err
	}
	fresh.publishProfile = h.s.publishProfile
	*h.s = *fresh
	r := h.s.release(h.r.Candidate)
	if r == nil || !stands(h.s) {
		return errors.New("the Release was withdrawn meanwhile")
	}
	h.r, h.k = r, h.s.candidate(r.Candidate)
	return nil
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
	if len(h.s.record.Ledgers[h.r.Candidate]) > 0 {
		l, ledgerErr := h.s.guarded(h.r.Candidate)
		if ledgerErr != nil {
			return ledgerErr
		}
		if failure := h.s.mirrorTransitions(h.r, &l); failure != nil {
			return failure
		}
	}
	h.r.Released, h.r.Health = h.s.share(h.r, &state)
	return h.c.save(ctx, h.s)
}

// Permit decides on one write from the records as they are now.
func (h *shipment) Permit(ctx context.Context, request rollout.Request) (rollout.Permit, error) {
	return h.c.permitWrite(ctx, h.s, h.r, h.k, request.Destination.Path, request.Action == rollout.Rollback)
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
	r.Attempts = attempts(state)
	r.Waiting, r.Failure, r.Dropped, r.Needs = waits(state), "", nil, nil
	for _, id := range state.Dropped {
		r.Dropped = append(r.Dropped, path(state.Plan, id))
	}
	for _, w := range state.Waits {
		r.Needs = append(r.Needs, w.Needs...)
	}
	if len(status.Restored) == 0 || len(status.Restoring) > 0 {
		return
	}
	r.Failure = restored
	for _, e := range state.Receipts() {
		if e.Action == rollout.Publish && e.Changed && !slices.Contains(status.Restored, e.Destination) {
			r.Failure = partlyRestored
		}
	}
}

// attempts lists every write of a rollout that could have happened.
func attempts(state rollout.State) []*v1.Effect {
	var out []*v1.Effect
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
			out = append(out, effect)
		}
	}
	return out
}

// waits says what holds a rollout back.
func waits(state rollout.State) string {
	var out []string
	if state.Stop != nil {
		out = append(out, "stopped at "+state.Stop.Destination+": "+state.Stop.Reason)
	}
	for _, w := range state.Waits {
		text := w.Destination + ": " + w.Reason
		if !w.Until.IsZero() {
			text += " (next at " + w.Until.UTC().Format(time.RFC3339) + ")"
		}
		out = append(out, text)
	}
	return capture.Summary(strings.Join(out, "; "))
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
	if reason := withheld(r, dest, rollback); reason != "" {
		return refuse(reason)
	}
	// The owner decides about each destination by itself, and for every
	// Candidate whose work the write would install.
	b := l.batch(r.Batch)
	members := installed(designs, s, k, b, dest, rollback)
	if len(members) == 0 {
		return refuse("no Design wants this at " + dest + " any more")
	}
	given := l.approvals(designs, members, dest, c.now())
	granted, checkErr := selection.Check(l.terms(policy, designs, dest, c.now()), covers(members), rollback)
	if failure := refusedBy(checkErr); failure != nil {
		return rollout.Permit{}, failure
	}
	if granted {
		given.Approvals = append(given.Approvals, grantApproval)
	}
	if rollback {
		return given, nil
	}
	if !s.publishable(k) {
		return refuse(r.Candidate + " is no longer the accepted work")
	}
	if r.Batch == "" {
		return given, nil
	}
	if b == nil {
		return refuse("batch " + r.Batch + " is not in the shipping lane")
	}
	if failure := c.timing(ctx, l, policy, b, k, designs); failure != nil {
		return rollout.Permit{}, failure
	}
	if err = c.authorizeCombination(ctx, s, k); err != nil {
		return refuse(err.Error())
	}
	return given, nil
}

// withheld says why the Release itself keeps a write from dest.
func withheld(r *v1.Release, dest string, rollback bool) string {
	switch {
	case dest == "":
		return "no destination is authorized"
	case !rollback && slices.Contains(r.Reassessing, dest):
		return "the delivery instructions changed; the Shipper publishes here again when it has reassessed this"
	}
	return ""
}

// installed lists whose work a write concerns and who still wants it there.
// Restoring earlier software concerns every member that it was installed for.
func installed(
	designs []*state,
	s *state,
	k *v1.Candidate,
	b *v1.ShippingBatch,
	dest string,
	rollback bool,
) []*v1.ShippingMember {
	members := []*v1.ShippingMember{{Design: s.id, Candidate: k.Submission.Id, Changes: k.Submission.Changes}}
	if b != nil {
		members = b.Members
	}
	if rollback {
		return members
	}
	return wanting(designs, members, dest)
}

func covers(members []*v1.ShippingMember) []selection.Covered {
	out := make([]selection.Covered, 0, len(members))
	for _, m := range members {
		out = append(out, selection.Covered{Design: m.Design, Candidate: m.Candidate, Changes: m.Changes})
	}
	return out
}

// timing asks whether a batch still has its place, its members and a revision
// that is built on what its destinations hold.
func (c *Controller) timing(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	k *v1.Candidate,
	designs []*state,
) error {
	switch b.State {
	case batchDissolved:
		return &rollout.RefusalError{Reason: b.Id + " was dissolved: " + b.Detail}
	case batchAside:
		return &rollout.RefusalError{Reason: b.Id + " is set aside while other work ships: " + b.Detail}
	}
	base, err := l.targetBase(ctx, policy, b)
	if err != nil {
		return &rollout.RefusalError{Reason: err.Error()}
	}
	effect := selection.Effect{AcceptedBase: base, ObservedBase: base}
	if base != "" {
		current, e := workspace.Contains(ctx, l.Repository, k.Revision, base)
		if e != nil {
			return &rollout.RefusalError{Reason: "compare with the target's base: " + e.Error()}
		}
		if !current {
			effect.AcceptedBase = cmp.Or(b.Base, k.Submission.Base)
			if told, _ := c.moves.Swap(b.Id, base); told != base {
				// The lane learns of a new base only here. Once is enough.
				c.wakeDesign(l.id)
			}
		}
	}
	in, err := c.input(ctx, l, policy, designs, b.Destination)
	if err != nil {
		return &rollout.RefusalError{Reason: err.Error()}
	}
	if b.State == batchActive && in.State.Batch != nil {
		effect.Batch = in.State.Batch.ID
		return refusedBy(selection.Validate(in, effect))
	}
	if effect.AcceptedBase != effect.ObservedBase {
		return &rollout.RefusalError{Reason: "the target moved to " + base + " after this Release was accepted"}
	}
	return nil
}

// needs lists what only a decision supplies to end the blockers.
func needs(blockers []selection.Blocker) []string {
	var out []string
	for _, b := range blockers {
		if need := b.Needs(); need != "" && !slices.Contains(out, need) {
			out = append(out, need)
		}
	}
	return out
}

// refusedBy keeps the time at which selection says to ask again.
func refusedBy(err error) error {
	var refused *selection.RefusedError
	switch {
	case errors.As(err, &refused):
		return &rollout.RefusalError{Reason: refused.Error(), Next: refused.Wake, Needs: needs(refused.Blockers)}
	case err != nil:
		return &rollout.RefusalError{Reason: err.Error()}
	}
	return nil
}

// approvals lists what the owner approved for a destination and until when. An
// approval counts only when it covers every Change that the write installs.
func (l *lane) approvals(
	designs []*state,
	members []*v1.ShippingMember,
	dest string,
	now time.Time,
) rollout.Permit {
	all := l.Instructions
	for _, s := range designs {
		all = merge(all, s.Instructions)
	}
	standing := inEffect(all)
	var valid []*v1.ShippingInstruction
	var names []string
	for _, i := range all {
		if slices.Contains(standing, i.Id) && inForce(i, now) && (i.Destination == "" || i.Destination == dest) {
			valid, names = append(valid, i), append(names, i.Approve...)
		}
	}
	slices.Sort(names)
	var given rollout.Permit
	for _, name := range slices.Compact(names) {
		until, complete := approved(valid, members, name)
		if !complete {
			continue
		}
		given.Approvals = append(given.Approvals, name)
		if until != 0 && (given.Expires.IsZero() || moment(until).Before(given.Expires)) {
			given.Expires = moment(until)
		}
	}
	return given
}

// approved reports whether instructions give one approval to every Change of
// the members, and when the first of them ends. Zero means that none does.
func approved(all []*v1.ShippingInstruction, members []*v1.ShippingMember, name string) (int64, bool) {
	var first int64
	for _, m := range members {
		for _, change := range m.Changes {
			last, covered := covering(all, m.Design, change, name)
			if !covered {
				return 0, false
			}
			if last != 0 && (first == 0 || last < first) {
				first = last
			}
		}
	}
	return first, true
}

// covering reports whether one Change has an approval, and when the last
// instruction that gives it ends.
func covering(all []*v1.ShippingInstruction, design, change, name string) (int64, bool) {
	covered, last := false, int64(0)
	for _, i := range all {
		if !slices.Contains(i.Approve, name) || i.Design != "" && i.Design != design ||
			i.Change != "" && i.Change != change {
			continue
		}
		if !covered || last != 0 && (i.Until == 0 || i.Until > last) {
			covered, last = true, i.Until
		}
	}
	return last, covered
}

func inForce(i *v1.ShippingInstruction, now time.Time) bool {
	return i.From <= now.UnixMilli() && (i.Until == 0 || i.Until > now.UnixMilli())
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
	if c.busy(s, r) {
		return stale("a health check or an activation of this Release runs now; ask again when it ends")
	}
	c.history(s, r.Execution, m.OperationId, publicationRequested, m.GetPublish(), subject(releaseKind, r.Candidate))
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	if _, err = c.engine(s, r, k).Advance(ctx, *recorded); err != nil {
		return fmt.Errorf("carry out the Release: %w", err)
	}
	r = s.release(r.Candidate)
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
	if d.Transition != "" {
		return c.decideTransition(ctx, s, actor, op, d)
	}
	if d.Settled != "" || d.Verify && len(d.Rollback) > 0 {
		return invalid("name a transition to settle, and verify or roll back, not both")
	}
	recorded, err := s.rollout(d.Candidate)
	if err != nil {
		return err
	}
	if d.Incident != "" {
		err = s.outstanding(d.Incident, d.Candidate, recorded)
	}
	if err != nil {
		return err
	}
	if recorded == nil {
		return c.steerBuild(ctx, s, r, k, d)
	}
	if c.busy(s, r) {
		return stale("a health check or an activation of this Release runs now; decide when it ends")
	}
	choice := rollout.Decision{ID: op, Actor: actor, Reason: capture.Summary(d.Reason), Verify: d.Verify}
	for _, dest := range d.Rollback {
		choice.Rollback = append(choice.Rollback, destinationID(recorded.Plan, dest))
	}
	return answerStop(ctx, c.engine(s, r, k), *recorded, choice)
}

// steerBuild answers a Release whose rollout was never planned.
func (c *Controller) steerBuild(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	d *v1.RolloutDecision,
) error {
	if len(d.Rollback) == 0 && r.Execution == "" && (r.Builds > 0 || k.Submission.Package != nil) {
		return c.rebuild(ctx, s, r, k)
	}
	return stale("the project's policy defines no staged rollout; publish again to reconcile a destination")
}

// answerStop has a rollout look again, or restore what the decision names.
func answerStop(ctx context.Context, e rollout.Engine, recorded rollout.State, choice rollout.Decision) error {
	decide := e.Retry
	if len(choice.Rollback) > 0 {
		decide = e.Rollback
	}
	next, err := decide(ctx, recorded, choice)
	if err != nil {
		return stale(err.Error())
	}
	if _, err = e.Advance(ctx, next); err != nil {
		return fmt.Errorf("carry out the decision: %w", err)
	}
	return nil
}

func (c *Controller) armRollouts(s *state) {
	var next int64
	for _, r := range s.Releases {
		for _, at := range []int64{c.nextLook(s, r), c.operationLook(s, r)} {
			if at != 0 && (next == 0 || at < next) {
				next = at
			}
		}
	}
	if at := s.nextWait(); at != 0 && (next == 0 || at < next) {
		next = at
	}
	var wake time.Time
	if next != 0 {
		wake = time.UnixMilli(next)
	}
	c.armLane(s.gate, s.id, wake)
}
