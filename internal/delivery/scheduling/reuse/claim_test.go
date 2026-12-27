package reuse_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
)

func TestSimultaneousClaimsLaunchOnceAndLaterClaimHits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const consumers = 24
	decisions := make([]reuse.Decision, consumers)
	var wg sync.WaitGroup
	for i := range consumers {
		wg.Go(func() {
			d, err := f.store.Claim(t.Context(), request(fmt.Sprint("c", i)))
			softErr(t, err)
			decisions[i] = d
		})
	}
	wg.Wait()
	var launch reuse.Decision
	runs := 0
	for _, d := range decisions {
		if d.Kind == reuse.Run {
			launch = d
			runs++
		}
	}
	equal(t, 1, runs, "one physical launch")
	for _, d := range decisions {
		equal(t, launch.Attempt, d.Attempt)
		equal(t, launch.Key, d.Key)
	}
	live := f.live()
	count(t, live, 1)
	count(t, live[0].Consumers, consumers)

	f.complete(f.passed(launch, inputs()))
	for i := range consumers {
		r := f.receipt(fmt.Sprint("c", i))
		equal(t, launch.Attempt, r.Attempt)
		equal(t, reuse.Passed, r.Outcome)
		equal(t, "ok "+launch.Attempt, r.Evidence.Text)
	}
	later := f.claim(request("later"))
	equal(t, reuse.Hit, later.Kind)
	equal(t, launch.Attempt, later.Attempt)
	empty(t, f.live(), "a hit launches nothing")
	r := f.receipt("later")
	equal(t, reuse.Hit, r.Kind)
	equal(t, "observation-"+launch.Attempt, r.Evidence.Observation, "the original evidence")
}

func TestRacingReplaysOfOneConsumerAgree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var wg sync.WaitGroup
	fresh := make([]bool, 16)
	for i := range fresh {
		wg.Go(func() {
			d, err := f.store.Claim(t.Context(), request("same"))
			softErr(t, err)
			yesRun(t, d)
			fresh[i] = !d.Replayed
		})
	}
	wg.Wait()
	first := 0
	for _, f := range fresh {
		if f {
			first++
		}
	}
	equal(t, 1, first, "exactly one caller is told to dispatch")
	equal(t, []string{"same"}, f.live()[0].Consumers)
}

func TestEveryMaterialInputInvalidatesIndependently(t *testing.T) {
	t.Parallel()
	changes := map[string]func(*reuse.Inputs){
		"repository":        func(i *reuse.Inputs) { i.Repository = "fork" },
		"revision":          func(i *reuse.Inputs) { i.Revision = strings.Repeat("c", 40) },
		"tree":              func(i *reuse.Inputs) { i.Tree = strings.Repeat("c", 40) },
		"edits":             func(i *reuse.Inputs) { i.Edits = digest("patch") },
		"directory":         func(i *reuse.Inputs) { i.Directory = "internal" },
		"argument":          func(i *reuse.Inputs) { i.Command = []string{"go", "test", "./internal/..."} },
		"argument split":    func(i *reuse.Inputs) { i.Command = []string{"go", "test ./..."} },
		"argument boundary": func(i *reuse.Inputs) { i.Command = []string{"got", "est", "./..."} },
		"argument order":    func(i *reuse.Inputs) { i.Command = []string{"test", "go", "./..."} },
		"argument bytes":    func(i *reuse.Inputs) { i.Command = []string{"go", "test", "./...", "\xff"} },
		"closure":           func(i *reuse.Inputs) { i.Closure = digest("other closure") },
		"platform":          func(i *reuse.Inputs) { i.Platform = "aarch64-linux" },
		"binding version":   func(i *reuse.Inputs) { i.Bindings = map[string]string{"TEST_REGION": "v2"} },
		"binding name":      func(i *reuse.Inputs) { i.Bindings = map[string]string{"REGION": "v1"} },
		"no bindings":       func(i *reuse.Inputs) { i.Bindings = map[string]string{} },
		"external content":  func(i *reuse.Inputs) { i.External = map[string]string{"corpus": digest("new")} },
		"no external":       func(i *reuse.Inputs) { i.External = map[string]string{} },
		"isolation":         func(i *reuse.Inputs) { i.Isolation = "workspace/2" },
		"timeout":           func(i *reuse.Inputs) { i.Limits.Timeout++ },
		"cpu":               func(i *reuse.Inputs) { i.Limits.MilliCPU++ },
		"memory":            func(i *reuse.Inputs) { i.Limits.MemoryBytes++ },
		"output limit":      func(i *reuse.Inputs) { i.Limits.OutputBytes++ },
		"output":            func(i *reuse.Inputs) { i.Outputs = []reuse.Output{{Path: "log"}} },
		"optional output":   func(i *reuse.Inputs) { i.Outputs = []reuse.Output{{Path: "log", Optional: true}} },
	}
	f := newFixture(t)
	keys := map[string]string{}
	original := f.finished(request("original"))
	keys[original.Key] = "original"
	for name, change := range changes {
		r := request(strings.ReplaceAll(name, " ", "-"))
		change(&r.Inputs)
		d := f.claim(r)
		equal(t, reuse.Run, d.Kind, name)
		present(t, d.Key, "%s stays shareable: %s", name, d.Reason)
		empty(t, keys[d.Key], "%s has a key of its own", name)
		keys[d.Key] = name
	}
	// The same declarations in another order are the same inputs.
	a, b := request("order-a"), request("order-b")
	a.Inputs.Outputs = []reuse.Output{{Path: "x"}, {Path: "y"}}
	b.Inputs.Outputs = []reuse.Output{{Path: "y"}, {Path: "x"}}
	equal(t, reuse.Run, f.claim(a).Kind)
	equal(t, reuse.Join, f.claim(b).Kind)
	equal(t, reuse.Hit, f.claim(request("control")).Kind)
}

func TestPolicyBoundaryAndVersionInvalidate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("original"))
	for name, change := range map[string]func(*reuse.Grant){
		"boundary": func(g *reuse.Grant) { g.Boundary = "elsewhere" },
		"version":  func(g *reuse.Grant) { g.Version = "p2" },
	} {
		var before reuse.Grant
		f.policy.set(func(p *policy) { before = p.grant; change(&p.grant) })
		equal(t, reuse.Run, f.claim(request(name)).Kind, name)
		f.policy.set(func(p *policy) { p.grant = before })
	}
	equal(t, reuse.Hit, f.claim(request("control")).Kind)
}

func TestIneligibleWorkRunsAloneAndIsNeverOffered(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*reuse.Request){
		"fresh":              func(r *reuse.Request) { r.Mode = reuse.Fresh },
		"unclassified":       func(r *reuse.Request) { r.Class = reuse.Unclassified },
		"external effect":    func(r *reuse.Request) { r.Class = reuse.External },
		"health":             func(r *reuse.Request) { r.Class = reuse.Health },
		"sample":             func(r *reuse.Request) { r.Class = reuse.Sample },
		"no repository":      func(r *reuse.Request) { r.Inputs.Repository = "" },
		"short revision":     func(r *reuse.Request) { r.Inputs.Revision = "main" },
		"no tree":            func(r *reuse.Request) { r.Inputs.Tree = "" },
		"unstated edits":     func(r *reuse.Request) { r.Inputs.Edits = "" },
		"absolute directory": func(r *reuse.Request) { r.Inputs.Directory = "/tmp" },
		"no command":         func(r *reuse.Request) { r.Inputs.Command = nil },
		"mutable closure":    func(r *reuse.Request) { r.Inputs.Closure = "latest" },
		"no platform":        func(r *reuse.Request) { r.Inputs.Platform = "" },
		"unstated bindings":  func(r *reuse.Request) { r.Inputs.Bindings = nil },
		"unversioned bind":   func(r *reuse.Request) { r.Inputs.Bindings = map[string]string{"A": ""} },
		"unstated external":  func(r *reuse.Request) { r.Inputs.External = nil },
		"mutable external":   func(r *reuse.Request) { r.Inputs.External = map[string]string{"api": "live"} },
		"no isolation":       func(r *reuse.Request) { r.Inputs.Isolation = "" },
		"no timeout":         func(r *reuse.Request) { r.Inputs.Limits.Timeout = 0 },
		"no cpu":             func(r *reuse.Request) { r.Inputs.Limits.MilliCPU = 0 },
		"no memory":          func(r *reuse.Request) { r.Inputs.Limits.MemoryBytes = 0 },
		"no output limit":    func(r *reuse.Request) { r.Inputs.Limits.OutputBytes = 0 },
		"unstated outputs":   func(r *reuse.Request) { r.Inputs.Outputs = nil },
		"known unknown":      func(r *reuse.Request) { r.Inputs.Unknown = []string{"host kernel"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			for _, consumer := range []string{"first", "second"} {
				r := request(consumer)
				change(&r)
				d := f.claim(r)
				equal(t, reuse.Run, d.Kind)
				equal(t, r.Attempt, d.Attempt)
				empty(t, d.Key)
				present(t, d.Reason)
			}
			count(t, f.live(), 2, "independent executions")
			equal(t, reuse.Run, f.claim(request("eligible")).Kind, "it joins nothing private")
			for _, l := range f.live()[:2] {
				f.complete(f.passed(reuse.Decision{Attempt: l.Attempt, Launch: l.Launch}, reuse.Inputs{}))
			}
			equal(t, reuse.Passed, f.receipt("first").Outcome, "its own consumer still reads it")
			r := request("third")
			change(&r)
			equal(t, reuse.Run, f.claim(r).Kind)
		})
	}
}

func TestFreshIgnoresAvailableResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("shared"))
	for _, consumer := range []string{"fresh-1", "fresh-2"} {
		r := request(consumer)
		r.Mode = reuse.Fresh
		equal(t, r.Attempt, f.claim(r).Attempt)
	}
	count(t, f.live(), 2)
}

func TestPolicyDisablesNewSharingOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	f.claim(request("b"))
	f.policy.set(func(p *policy) { p.grant = reuse.Grant{} })
	d := f.claim(request("c"))
	equal(t, reuse.Run, d.Kind)
	empty(t, d.Key)
	equal(t, reuse.Join, f.claim(request("b")).Kind, "recorded decisions survive")
	f.complete(f.passed(launch, inputs()))
	equal(t, reuse.Passed, f.receipt("b").Outcome, "work in flight finishes")
	equal(t, reuse.Run, f.claim(request("d")).Kind)
}

func TestIncompleteGrantDoesNotShare(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for name, grant := range map[string]reuse.Grant{
		"boundary": {Approved: true, Version: "p1"},
		"version":  {Approved: true, Boundary: "orrery"},
	} {
		f.policy.set(func(p *policy) { p.grant = grant })
		empty(t, f.claim(request(name)).Key)
	}
}

func TestPolicyFailureDecidesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	unavailable := errors.New("policy unavailable")
	f.policy.set(func(p *policy) { p.failure = unavailable })
	_, err := f.store.Claim(t.Context(), request("a"))
	isErr(t, err, unavailable)
	empty(t, f.live())
	f.policy.set(func(p *policy) { p.failure = nil })
	d := f.claim(request("a"))
	no(t, d.Replayed)
}

func TestCompletedResultAges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	f.advance(30 * time.Minute)
	strict := request("strict")
	strict.MaxAge = 29 * time.Minute
	d := f.claim(strict)
	equal(t, reuse.Run, d.Kind, "a consumer can ask for newer")
	_, err := f.store.Complete(t.Context(), reuse.Result{
		Attempt: d.Attempt, Launch: d.Launch, Outcome: reuse.Failed, Realized: inputs(),
		Evidence: reuse.Evidence{ExitCode: 1, Ended: f.clock()},
	})
	isNil(t, err)
	loose := request("loose")
	loose.MaxAge = 10 * maxAge
	f.advance(30 * time.Minute)
	equal(t, reuse.Hit, f.claim(loose).Kind, "exactly at the bound")
	f.advance(time.Nanosecond)
	loose.Consumer, loose.Attempt = "looser", "attempt-looser"
	equal(t, reuse.Run, f.claim(loose).Kind, "a consumer cannot relax the policy")
}

func TestResultAgeStartsWhenTheWorkEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.claim(request("a"))
	r := f.passed(d, inputs())
	r.Evidence.Started, r.Evidence.Ended = f.clock().Add(-3*maxAge), f.clock().Add(-2*maxAge)
	f.complete(r) // a receipt recovered late
	equal(t, reuse.Run, f.claim(request("b")).Kind)

	g := newFixture(t)
	d = g.claim(request("a"))
	r = g.passed(d, inputs())
	r.Evidence.Ended = g.clock().Add(100 * maxAge) // a worker clock running ahead
	g.complete(r)
	g.advance(maxAge)
	equal(t, reuse.Hit, g.claim(request("b")).Kind, "age counts from the recording")
	g.advance(time.Second)
	equal(t, reuse.Run, g.claim(request("c")).Kind)
}

func TestZeroMaxAgePermitsJoinsOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.policy.set(func(p *policy) { p.grant.MaxAge = 0 })
	launch := f.claim(request("a"))
	equal(t, reuse.Join, f.claim(request("b")).Kind)
	f.complete(f.passed(launch, inputs()))
	equal(t, reuse.Run, f.claim(request("c")).Kind)
}

func TestClaimIdentityRejectsDifferentContent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.claim(request("a"))
	for name, change := range map[string]func(*reuse.Request){
		"command":   func(r *reuse.Request) { r.Inputs.Command = []string{"true"} },
		"mode":      func(r *reuse.Request) { r.Mode = reuse.Fresh },
		"class":     func(r *reuse.Request) { r.Class = reuse.External },
		"age":       func(r *reuse.Request) { r.MaxAge = time.Minute },
		"principal": func(r *reuse.Request) { r.Principal = "other" },
		"unknown":   func(r *reuse.Request) { r.Inputs.Unknown = []string{"x"} },
		"undeclared": func(r *reuse.Request) {
			r.Inputs.Bindings = nil
		},
	} {
		r := request("a")
		change(&r)
		_, err := f.store.Claim(t.Context(), r)
		isErr(t, err, reuse.ErrConflict, name)
	}
	again := f.claim(request("a"))
	yes(t, again.Replayed)
	again.Replayed = false
	equal(t, first, again)

	stolen := request("b")
	stolen.Attempt = first.Attempt
	stolen.Mode = reuse.Fresh
	_, err := f.store.Claim(t.Context(), stolen)
	isErr(t, err, reuse.ErrConflict, "a physical ID names one launch")
	for _, broken := range []reuse.Request{{}, {Consumer: "x", Principal: "p"}, {Consumer: "x", Attempt: "y"}} {
		_, err = f.store.Claim(t.Context(), broken)
		isErr(t, err, reuse.ErrInvalid)
	}
}

func TestUnreadableResultIsAMissThatRevealsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	f.policy.set(func(p *policy) { p.denied["outsider"] = true })
	r := request("b")
	r.Principal = "outsider"
	d := f.claim(r)
	equal(t, reuse.Run, d.Kind)

	g := newFixture(t)
	nothing := g.claim(request("b"))
	equal(t, nothing.Reason, d.Reason, "indistinguishable from an empty store")
}

func TestDetachIsPerConsumerAndLastDetachClosesTheAttempt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	f.claim(request("b"))
	f.claim(request("c"))
	for _, consumer := range []string{"a", "b"} {
		l, err := f.store.Detach(t.Context(), consumer)
		isNil(t, err)
		no(t, l.Stop, "others still wait, even after the launching consumer leaves")
	}
	equal(t, []string{"c"}, f.live()[0].Consumers)
	l, err := f.store.Detach(t.Context(), "c")
	isNil(t, err)
	yes(t, l.Stop)
	equal(t, launch.Attempt, l.Attempt)
	equal(t, launch.Launch, l.Launch)

	f.restart()
	l, err = f.store.Detach(t.Context(), "c")
	isNil(t, err)
	yes(t, l.Stop, "the instruction to stop survives a crash before it was carried out")
	yes(t, f.live()[0].Stop)
	equal(t, reuse.Run, f.claim(request("d")).Kind, "nobody joins an attempt being stopped")
	_, err = f.store.Claim(t.Context(), request("a"))
	isErr(t, err, reuse.ErrDetached)
	f.refuses("a", reuse.ErrDetached)

	f.complete(f.passed(launch, inputs()))
	l, err = f.store.Detach(t.Context(), "c")
	isNil(t, err)
	no(t, l.Stop, "nothing is left to stop")
	_, err = f.store.Detach(t.Context(), "nobody")
	isErr(t, err, reuse.ErrUnknown)
}

func TestResultThatWonARaceWithItsStopIsNotOffered(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	_, err := f.store.Detach(t.Context(), "a")
	isNil(t, err)
	f.complete(f.passed(launch, inputs()))
	equal(t, reuse.Run, f.claim(request("b")).Kind)
}

func TestDetachRacingJoinNeverStrandsAConsumer(t *testing.T) {
	t.Parallel()
	for range 50 {
		f := newFixture(t)
		first := f.claim(request("a"))
		var stopped reuse.Live
		var joined reuse.Decision
		var wg sync.WaitGroup
		wg.Go(func() {
			var err error
			stopped, err = f.store.Detach(t.Context(), "a")
			softErr(t, err)
		})
		wg.Go(func() {
			var err error
			joined, err = f.store.Claim(t.Context(), request("b"))
			softErr(t, err)
		})
		wg.Wait()
		if stopped.Stop {
			differ(t, first.Attempt, joined.Attempt)
		} else {
			equal(t, first.Attempt, joined.Attempt)
		}
	}
}

func TestDrainKeepsSubscribersAndAdmitsNoMore(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	l, err := f.store.Drain(t.Context(), launch.Attempt)
	isNil(t, err)
	yes(t, l.Draining)
	no(t, l.Stop)
	equal(t, reuse.Run, f.claim(request("b")).Kind)
	f.complete(f.passed(launch, inputs()))
	equal(t, reuse.Passed, f.receipt("a").Outcome)
	_, err = f.store.Drain(t.Context(), "nothing")
	isErr(t, err, reuse.ErrUnknown)
}

func TestRelaunchFencesTheEarlierLaunch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	f.claim(request("b"))
	next, err := f.store.Relaunch(t.Context(), launch.Attempt, launch.Launch, true)
	isNil(t, err)
	equal(t, launch.Launch+1, next.Launch)
	equal(t, []string{"a", "b"}, next.Consumers)
	f.restart()
	again, err := f.store.Relaunch(t.Context(), launch.Attempt, launch.Launch, true)
	isNil(t, err)
	equal(t, next.Launch, again.Launch, "a replay adds no launch")
	_, err = f.store.Complete(t.Context(), f.passed(launch, inputs()))
	isErr(t, err, reuse.ErrStale, "a late completion")
	f.refuses("a", reuse.ErrPending)
	launch.Launch = next.Launch
	f.complete(f.passed(launch, inputs()))
	equal(t, 2, f.receipt("b").Launch)
	_, err = f.store.Relaunch(t.Context(), launch.Attempt, launch.Launch, true)
	isErr(t, err, reuse.ErrStale)
}

func TestRelaunchRefusesPossibleRepeatedEffects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := request("a")
	r.Class = reuse.External
	d := f.claim(r)
	_, err := f.store.Relaunch(t.Context(), d.Attempt, d.Launch, true)
	isErr(t, err, reuse.ErrInvalid)
	next, err := f.store.Relaunch(t.Context(), d.Attempt, d.Launch, false)
	isNil(t, err, "a launch that never started had no effect")
	equal(t, 2, next.Launch)
	_, err = f.store.Detach(t.Context(), "a")
	isNil(t, err)
	_, err = f.store.Relaunch(t.Context(), d.Attempt, 2, false)
	isErr(t, err, reuse.ErrDetached, "nobody wants it")
}
