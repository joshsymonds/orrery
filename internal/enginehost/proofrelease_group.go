package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// releaseGroupKey carries a releaseLaunchScope on the contexts of the launches one Drive or restart scoped to its group.
type releaseGroupKey struct{}

// releaseGroup collects the joint assessments of one release Drive, or of one restart's held release runs, so a
// single integrated review judges them together. Member runs are driven concurrently. Each launch context carries the
// group, and each receiving assessment that reaches judgment on it waits until every member has either arrived or
// left. A member leaves when its own delivery returns without arriving, when its launch returns or joins another
// drive's delivery, when Drive seals the inventory without launching it, or when its own context ends.
// A claim that cannot join, because it is unknown, repeated or late, is reviewed on its own by the caller. Nothing
// here decides a verdict. Every answer comes from the review itself.
type releaseGroup struct {
	key     proof.StageKey
	run     func([]ReleaseClaim) ([]ReleaseVerdict, error)
	mu      sync.Mutex
	members map[string]*releaseMember
	arrived []*releaseCall
	fired   bool
	steps   sync.WaitGroup
}

type releaseMember struct{ launched, arrived, left bool }

type releaseCall struct {
	obligation string
	claim      ReleaseClaim
	answer     chan ReleaseVerdict
}

func newReleaseGroup(
	key proof.StageKey,
	obligations []string,
	run func([]ReleaseClaim) ([]ReleaseVerdict, error),
) *releaseGroup {
	g := &releaseGroup{key: key, run: run, members: make(map[string]*releaseMember, len(obligations))}
	for _, id := range obligations {
		g.members[id] = new(releaseMember)
	}
	return g
}

// releaseLaunchScope is what a launch context carries: its group and the obligations the launch was scoped for.
type releaseLaunchScope struct {
	group       *releaseGroup
	obligations []string
}

// scope marks the obligations launched and returns ctx carrying the group and those obligations. A nil group returns
// ctx unchanged.
func (g *releaseGroup) scope(ctx context.Context, obligations []string) context.Context {
	if g == nil {
		return ctx
	}
	g.mu.Lock()
	for _, id := range obligations {
		if m := g.members[id]; m != nil {
			m.launched = true
		}
	}
	g.mu.Unlock()
	return context.WithValue(
		ctx,
		releaseGroupKey{},
		releaseLaunchScope{group: g, obligations: slices.Clone(obligations)},
	)
}

// leaveReleaseScope records that the launch ctx was scoped for delivers none of its claims itself: another drive
// already delivers its run. Claims that already arrived are unaffected.
func leaveReleaseScope(ctx context.Context) {
	s, ok := ctx.Value(releaseGroupKey{}).(releaseLaunchScope)
	if !ok {
		return
	}
	s.group.leave(s.obligations)
}

// leave records that the launch of obligations returned. Any of them that never arrived can no longer arrive.
func (g *releaseGroup) leave(obligations []string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range obligations {
		if m := g.members[id]; m != nil && !m.arrived {
			m.left = true
		}
	}
	g.fireLocked()
}

// seal records that Drive launches nothing more. Every member it never launched leaves.
func (g *releaseGroup) seal() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, m := range g.members {
		if !m.launched && !m.arrived {
			m.left = true
		}
	}
	g.fireLocked()
}

// wait returns once the group's review, if any, has answered every claim it carried.
func (g *releaseGroup) wait() {
	if g != nil {
		g.steps.Wait()
	}
}

// join adds claim to the group's review and waits for its verdict. joined is false when the claim cannot join: the
// caller must review it alone. A caller whose context ends before the review starts leaves, and its claim is never
// sent. After the review starts the caller still gets its context error, and the review continues for the others.
func (g *releaseGroup) join(ctx context.Context, claim ReleaseClaim) (ReleaseVerdict, bool) {
	id := claim.Judgment.Request.GetRequest().GetReceiver().GetObligation()
	call := &releaseCall{obligation: id, claim: claim, answer: make(chan ReleaseVerdict, 1)}
	g.mu.Lock()
	m := g.members[id]
	if g.fired || m == nil || m.arrived || m.left {
		g.mu.Unlock()
		return ReleaseVerdict{}, false
	}
	m.arrived = true
	g.arrived = append(g.arrived, call)
	g.fireLocked()
	g.mu.Unlock()
	select {
	case v := <-call.answer:
		return v, true
	case <-ctx.Done():
	}
	g.mu.Lock()
	if !g.fired {
		g.arrived = slices.DeleteFunc(g.arrived, func(c *releaseCall) bool { return c == call })
		m.arrived, m.left = false, true
		g.fireLocked()
	}
	g.mu.Unlock()
	return ReleaseVerdict{Err: fmt.Errorf("await release review: %w", ctx.Err())}, true
}

// fireLocked starts the review once no member can still arrive. The caller holds mu.
func (g *releaseGroup) fireLocked() {
	if g.fired {
		return
	}
	for _, m := range g.members {
		if !m.arrived && !m.left {
			return
		}
	}
	g.fired = true
	if len(g.arrived) == 0 {
		return
	}
	calls := slices.Clone(g.arrived)
	// Present the claims in a stable order, whatever order their executions finished in.
	slices.SortFunc(calls, func(a, b *releaseCall) int { return strings.Compare(a.obligation, b.obligation) })
	g.steps.Add(1)
	go func() {
		defer g.steps.Done()
		g.deliver(calls)
	}()
}

// deliver runs the review and answers every waiting claim. A failed review, or one that does not answer every claim,
// fails all of them.
func (g *releaseGroup) deliver(calls []*releaseCall) {
	claims := make([]ReleaseClaim, len(calls))
	for i, c := range calls {
		claims[i] = c.claim
	}
	out, err := g.run(claims)
	if err == nil && len(out) != len(calls) {
		err = fmt.Errorf("release review answered %d of %d claims: %w", len(out), len(calls), proof.ErrInvalid)
	}
	for i, c := range calls {
		v := ReleaseVerdict{Err: err}
		if err == nil {
			v = out[i]
		}
		c.answer <- v
	}
}

// releaseGroupOf returns the release group ctx carries, or nil.
func releaseGroupOf(ctx context.Context) *releaseGroup {
	s, ok := ctx.Value(releaseGroupKey{}).(releaseLaunchScope)
	if !ok {
		return nil
	}
	return s.group
}

// ReleaseReviewed reports whether the installed integrated release review judges the claims of stage key.
func (h *ProofCoordinator) ReleaseReviewed(key proof.StageKey) bool {
	return h != nil && h.Release != nil && key.Stage == releaseStage && key.Key() != ""
}

// reviewGroup returns a group for a release inventory when an integrated release review is installed, and nil for
// every other stage or host. The group's review runs under Drive's own context and authority.
func (h *ProofCoordinator) reviewGroup(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
) *releaseGroup {
	if !h.ReleaseReviewed(key) {
		return nil
	}
	ids := make([]string, 0, len(in.Members))
	for _, m := range in.Members {
		ids = append(ids, m.Set.Inputs.Receiver.GetObligation())
	}
	return h.judgedGroup(ctx, auth, key, ids)
}

// heldGroup returns one group over the receiving obligations of every held run when the integrated release review
// judges auth's stage, and nil otherwise. Its review runs under ctx and auth, as Drive's does.
func (h *ProofCoordinator) heldGroup(ctx context.Context, auth proof.RunAuthority, held []heldRun) *releaseGroup {
	key := auth.Access.Stage
	if !h.ReleaseReviewed(key) || len(held) == 0 {
		return nil
	}
	ids := make([]string, 0, len(held))
	for _, run := range held {
		ids = append(ids, ownerObligations(run.work)...)
	}
	return h.judgedGroup(ctx, auth, key, ids)
}

// judgedGroup returns a group over obligations whose review the installed integrated release review runs under ctx
// and auth.
func (h *ProofCoordinator) judgedGroup(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	obligations []string,
) *releaseGroup {
	return newReleaseGroup(key, obligations, func(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
		return h.Release.JudgeRelease(ctx, auth, claims)
	})
}

// ownerObligations lists the receiving obligation of each owner of work.
func ownerObligations(work proof.RunWork) []string {
	ids := make([]string, 0, len(work.Owners))
	for _, owner := range work.Owners {
		ids = append(ids, owner.Receiver.GetObligation())
	}
	return ids
}

// Startup and the live runner can discover the same reservations. Serialize
// their ownership reads for this stage and principal. A waiter must list
// the remaining work again after the earlier group finishes.
type releaseRecovery struct {
	stage     proof.StageKey
	principal string
}

func (h *ProofCoordinator) beginReleaseRecovery(ctx context.Context, key releaseRecovery) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("wait for release recovery: %w", err)
		}
		h.drivers.Lock()
		if h.recovering == nil {
			h.recovering = make(map[releaseRecovery]chan struct{})
		}
		if active := h.recovering[key]; active != nil {
			h.drivers.Unlock()
			select {
			case <-active:
			case <-ctx.Done():
			}
			continue
		}
		done := make(chan struct{})
		h.recovering[key] = done
		h.drivers.Unlock()
		return func() {
			h.drivers.Lock()
			delete(h.recovering, key)
			close(done)
			h.drivers.Unlock()
		}, nil
	}
}

// ResumeRelease resumes every reservation in held, as Resume does for each, and sends the release claims they deliver
// to one integrated review, as one Drive does: a restart starts one review for the stage, never one per claim. held
// must share one release stage that the installed integrated review judges, and one principal. Every held run is
// listed before any is driven, so the group knows all its members before the first can arrive. A run listed under two
// authorities is driven once.
func (h *ProofCoordinator) ResumeRelease(ctx context.Context, held []proof.RunAuthority) error {
	if len(held) == 0 {
		return nil
	}
	auth := held[0]
	if !h.ReleaseReviewed(auth.Access.Stage) {
		return fmt.Errorf("resume release without its integrated review: %w", proof.ErrInvalid)
	}
	for _, a := range held {
		if a.Access.Stage != auth.Access.Stage || a.Access.Principal.ID != auth.Access.Principal.ID {
			return fmt.Errorf("resume release across stages or principals: %w", proof.ErrInvalid)
		}
	}
	finish, waitErr := h.beginReleaseRecovery(ctx, releaseRecovery{auth.Access.Stage, auth.Access.Principal.ID})
	if waitErr != nil {
		return waitErr
	}
	defer finish()
	var runs []heldRun
	var errs []error
	seen := make(map[proof.Fence]bool)
	for _, a := range held {
		works, err := h.Services.Ownership.Recoverable(ctx, a)
		if err != nil {
			errs = append(errs, fmt.Errorf("resume ownership: %w", err))
			continue
		}
		for _, work := range works {
			if !seen[work.Fence] {
				seen[work.Fence] = true
				runs = append(runs, heldRun{auth: a, work: work})
			}
		}
	}
	return errors.Join(append(errs, h.driveHeld(ctx, auth, runs, false))...)
}

// assessRelease sends one release claim to the integrated review: with its siblings when its launch belongs to a
// group for this exact stage and it can still join, and alone otherwise.
func (h *ProofCoordinator) assessRelease(
	ctx context.Context,
	auth proof.RunAuthority,
	claim ReleaseClaim,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if g := releaseGroupOf(ctx); g != nil && g.key == auth.Access.Stage {
		if v, joined := g.join(ctx, claim); joined {
			return v.Decision, v.Verdicts, v.Err
		}
	}
	out, err := h.Release.JudgeRelease(ctx, auth, []ReleaseClaim{claim})
	if err != nil {
		return nil, nil, fmt.Errorf("release review: %w", err)
	}
	if len(out) != 1 {
		return nil, nil, proof.ErrInvalid
	}
	return out[0].Decision, out[0].Verdicts, out[0].Err
}

// releaseAssessor answers a joint assessment through the integrated release review.
type releaseAssessor struct{ driver *runDriver }

func (r releaseAssessor) AssessProof(
	ctx context.Context,
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	return r.driver.host.assessRelease(ctx, r.driver.auth, ReleaseClaim{Judgment: j, Expectation: expectation})
}

// integratedRelease reports whether this driver's release claims belong to the installed integrated review.
func (driver *runDriver) integratedRelease() bool {
	return driver.host.ReleaseReviewed(driver.auth.Access.Stage)
}
