package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// releaseGroupKey carries a release group on the contexts of the launches one Drive scoped to it.
type releaseGroupKey struct{}

// releaseGroup collects the joint assessments of one release Drive so a single integrated review judges them
// together. Drive launches member runs concurrently. Each launch context carries the group, and each receiving
// assessment that reaches judgment on it waits until every member has either arrived or left. A member leaves when
// its launch returns without arriving, when Drive seals the inventory without launching it, or when its own context
// ends. The group never waits on Drive's own goroutine, so a selection, reuse review or failure there cannot hold a
// launched member. A claim that cannot join, because it is unknown, repeated or late, is reviewed on its own by the
// caller. Nothing here decides a verdict. Every answer comes from the review itself.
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

// scope marks the obligations launched and returns ctx carrying the group. A nil group returns ctx unchanged.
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
	return context.WithValue(ctx, releaseGroupKey{}, g)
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
	g, _ := ctx.Value(releaseGroupKey{}).(*releaseGroup)
	return g
}

// reviewGroup returns a group for a release inventory when an integrated release review is installed, and nil for
// every other stage or host. The group's review runs under Drive's own context and authority.
func (h *ProofCoordinator) reviewGroup(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
) *releaseGroup {
	if h == nil || h.Release == nil || key.Stage != releaseStage || key.Key() == "" {
		return nil
	}
	ids := make([]string, 0, len(in.Members))
	for _, m := range in.Members {
		ids = append(ids, m.Set.Inputs.Receiver.GetObligation())
	}
	return newReleaseGroup(key, ids, func(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
		return h.Release.JudgeRelease(ctx, auth, claims)
	})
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
	stage := driver.auth.Access.Stage
	return driver.host.Release != nil && stage.Stage == releaseStage && stage.Key() != ""
}
