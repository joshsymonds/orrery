package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// tally is a project's tool that cannot examine one commit. It counts the
// questions asked about each revision. With drift, each failure also names the
// run it came from, as output that changes from one examination to the next.
type tally struct {
	signer
	fails string
	drift bool
	asked map[string]int
	runs  int
}

func (g *tally) Suitable(ctx context.Context, repository, policy, revision string) (bool, error) {
	if g.asked == nil {
		g.asked = map[string]int{}
	}
	g.asked[revision]++
	if revision == g.fails {
		g.runs++
		if g.drift {
			return false, fmt.Errorf("exit status 9 at run %d", g.runs)
		}
		return false, errors.New("exit status 9")
	}
	return g.signer.Suitable(ctx, repository, policy, revision)
}

// allowing examines only the commits that it has been told about. Any other
// commit is one that the tool cannot examine, such as a merge it never saw.
type allowing struct {
	signer
	ok map[string]bool
}

func (g *allowing) Suitable(ctx context.Context, repository, policy, revision string) (bool, error) {
	if !g.ok[revision] {
		return false, errors.New("exit status 2")
	}
	return g.signer.Suitable(ctx, repository, policy, revision)
}

// settleLoosely runs the records and the lane for a number of rounds. The
// controller logs a combination that cannot be assembled and tries again later,
// so the error of that record is not fatal here.
func (y *yard) settleLoosely(rounds int) {
	y.t.Helper()
	ctx := y.t.Context()
	for range rounds {
		ids, err := y.db.OpenDeliveryIDs(ctx)
		if err != nil {
			y.t.Fatal(err)
		}
		if lane := laneID(y.repo); !slices.Contains(ids, lane) {
			ids = append(ids, lane)
		}
		for _, id := range ids {
			if reserved(id) || strings.HasPrefix(id, lanePrefix) {
				y.pass(id)
				continue
			}
			gate := y.gate(id)
			gate.Lock()
			s, err := y.load(ctx, id)
			if err == nil {
				_ = errors.Join(y.shipments(ctx, s), y.commands(ctx, s))
			}
			gate.Unlock()
			if err != nil {
				y.t.Fatal(err)
			}
		}
		y.Wait()
	}
}

// dissolved counts the batches of the lane that ended without shipping.
func (y *yard) dissolved() (n int) {
	y.t.Helper()
	for _, b := range y.lane().Batches {
		if b.State == batchDissolved {
			n++
		}
	}
	return n
}

// One lane pass asks the project's tool about a commit once. A batch that
// gives up its place and takes it back in the same pass does not ask again.
func TestPassAsksTheToolOnce(t *testing.T) {
	y := newYard(t)
	tool := new(tally)
	y.Integrator = tool
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	tool.fails = first
	y.design("list", first, y.to("app"))
	y.settle()
	y.wantStates("active list")
	clear(tool.asked)
	y.pass(laneID(y.repo))
	if n := tool.asked[first]; n != 1 {
		t.Fatalf("one pass asked the tool %d times, want 1", n)
	}
}

// With a base in the policy, a commit that cannot be examined is set aside
// and told once. It is not dissolved and frozen again on every pass, and other
// work for the same target goes on.
func TestUnexaminedCommitWithBaseHoldsNobodyElse(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	tool := new(tally)
	y.Integrator = tool
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	tool.fails = first
	y.design("list", first, y.to("app"))
	y.settle()
	second := y.sign(y.git("rev-parse", y.commit(y.base, map[string]string{"notes": "two notes\n"})+"^{tree}"), y.base)
	y.design("notes", second, y.to("app"))
	y.settle()
	if e := y.publish("notes"); !e.Confirmed {
		t.Fatalf("the other work waits: %v", e)
	}
	for range 3 {
		y.skew += 2 * lookAgain
		y.settle()
	}
	if n := y.dissolved(); n != 0 {
		t.Fatalf("%d batches were dissolved and frozen again: %v", n, y.lane().Batches)
	}
}

// Each examination may print something new, such as a time or a path. That is
// detail. The owner is still told once about the same reason.
func TestDriftingFailureNoticesOnce(t *testing.T) {
	y := newYard(t)
	tool := &tally{drift: true}
	y.Integrator = tool
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	tool.fails = first
	y.design("list", first, y.to("app"))
	// The detail changes with each run, so the records never settle. Rounds
	// are counted instead.
	for range 3 {
		y.skew += 2 * lookAgain
		y.settleLoosely(4)
	}
	if tool.runs < 3 {
		t.Fatalf("the tool was asked %d times, want at least 3", tool.runs)
	}
	if n := y.notices("list", "batch not placed"); n != 1 {
		t.Fatalf("the owner was told %d times", n)
	}
}

// A combination whose merged commit the tool cannot examine is set aside, and
// its owner is told once. A Candidate that conflicts with neither still ships.
func TestUnexaminedCombinationLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.together()
	tool := &allowing{ok: map[string]bool{}}
	y.Integrator = tool
	y.agree()
	list := y.sign(y.git("rev-parse", y.commit(y.base, map[string]string{"list": shippedList})+"^{tree}"), y.base)
	notes := y.sign(y.git("rev-parse", y.commit(y.base, map[string]string{"notes": "two notes\n"})+"^{tree}"), y.base)
	tool.ok[list], tool.ok[notes] = true, true
	y.design("list", list, y.to("app"))
	y.design("notes", notes, y.to("app"))
	y.settleLoosely(4)
	var combined *v1.ShippingBatch
	for _, b := range y.lane().Batches {
		if b.Host == b.Id {
			combined = b
		}
	}
	if combined == nil {
		t.Fatalf("want a combination of two Designs: %v", y.lane().Batches)
	}
	third := y.sign(y.git("rev-parse", y.commit(y.base, map[string]string{"third": "3\n"})+"^{tree}"), y.base)
	tool.ok[third] = true
	y.design("third", third, y.to("app"))
	for range 2 {
		y.skew += 2 * lookAgain
		y.settleLoosely(4)
	}
	if n := y.notices(combined.Id, "combination not assembled"); n != 1 {
		t.Fatalf("the owner of the combination was told %d times", n)
	}
	if e := y.publish("third"); !e.Confirmed {
		t.Fatalf("the other work waits behind the combination: %v", e)
	}
}

// Output that the project's tool printed is detail, so its cause is the same
// whatever it printed. Another reason that Orrery words itself is a cause of its
// own, even when it shares the words before its first colon.
func TestCauseIgnoresOnlyToolOutput(t *testing.T) {
	examined := cannotExamine + ": exit status 1 at 10:00"
	if causeOf(examined) != causeOf(cannotExamine+": exit status 1 at 10:01") {
		t.Fatalf("tool output changes the cause: %q", causeOf(examined))
	}
	first := "not accepted: source list/c1: its review failed"
	second := "not accepted: source notes/c2: its check failed"
	if causeOf(first) == causeOf(second) {
		t.Fatalf("two reasons share the cause %q", causeOf(first))
	}
}
