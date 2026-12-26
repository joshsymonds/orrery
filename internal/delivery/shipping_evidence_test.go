package delivery

import (
	"os"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ran counts how often commands appended a line to a file.
func (y *yard) ran(name string) int {
	y.t.Helper()
	data, err := os.ReadFile(y.target(name))
	if err != nil && !os.IsNotExist(err) {
		y.t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// waking counts the executions that a record has started or queued for a cause.
func (y *yard) waking(id, cause string) int {
	y.t.Helper()
	n := 0
	for _, i := range y.state(id).Invocations {
		if strings.HasPrefix(i.Cause, cause) {
			n++
		}
	}
	return n
}

// Hosted CI can test only what was published. It starts once, when the first
// write is confirmed, however long the Release waited for its Shipper before
// and whichever controller continues it.
func TestHostedChecksFollowPublication(t *testing.T) {
	y := newYard(t)
	y.policy["hosted"] = []any{map[string]string{"id": "ci", "command": "echo ran >> " + y.target("hosted")}}
	y.singleton(shippedList, "app")
	if y.state("list").release("list-candidate").GetExecution() == "" {
		t.Fatal("the Release has no Shipper to wait for")
	}
	if view := y.view("list"); y.ran("hosted") != 0 || len(view.Hosted) != 1 || view.Hosted[0].State != pending {
		t.Fatalf("hosted CI ran %d times before anything was published: %v", y.ran("hosted"), view.Hosted)
	}
	y.Controller = y.restarted()
	y.publish("list")
	y.settle()
	y.Controller = y.restarted()
	y.settle()
	if view := y.view("list"); y.ran("hosted") != 1 || view.Hosted[0].State != passed {
		t.Fatalf("hosted CI ran %d times after publication: %v", y.ran("hosted"), view.Hosted)
	}
}

// restarted is a new controller over the same records.
func (y *yard) restarted() *Controller {
	next := New(y.db, nil, y.dir, "local", y.log, nil)
	next.now = y.Controller.now
	return next
}

// A combination's late hosted failure goes to one Engineer whose Design is
// still open. Once every Design is Delivered it is history and wakes nobody.
func TestLateHostedFailureFindsAnOpenDesign(t *testing.T) {
	y := newYard(t)
	first, second := y.target("first"), y.target("second")
	wait := func(gate string) string { return "until test -e " + gate + "; do sleep 0.01; done; exit 1" }
	release := func(gate string) {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { release(first); release(second); y.Wait() })
	y.policy["hosted"] = []any{
		map[string]string{"id": "first", "command": wait(first)},
		map[string]string{"id": "second", "command": wait(second)},
	}
	id := y.pair()
	y.accept(id)
	// The hosted commands run on, so nothing here can wait for quiet.
	turn := func() {
		for range 6 {
			for _, record := range []string{id, "list", "notes", laneID(y.repo)} {
				y.pass(record)
			}
		}
	}
	for y.state(id).release(id+"-1").GetExecution() == "" {
		turn()
	}
	y.publish(id)
	turn()
	members := y.lane().Batches[0].Members
	open, last := members[0].Design, members[1].Design
	deliver := func(design string) {
		y.edit(design, func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "It works"} })
	}
	ended := func(name string) bool {
		return y.state(id).attempt(hostedOrigin+"/"+id+"-1/"+name).GetEnded() != 0
	}
	const cause = "hosted check failed"
	deliver(last)
	release(first)
	for !ended("first") {
		turn()
	}
	turn()
	if y.waking(open, cause) != 1 || y.waking(last, cause) != 0 {
		t.Fatalf("want the open Design's Engineer: %d there, %d at the Delivered one",
			y.waking(open, cause), y.waking(last, cause))
	}
	deliver(open)
	release(second)
	for !ended("second") {
		turn()
	}
	turn()
	if y.waking(open, cause) != 1 || y.waking(last, cause) != 0 {
		t.Fatal("a failure after closure woke a Delivered Design")
	}
	kept := 0
	for _, design := range []string{open, last} {
		for _, o := range y.state(design).Observations {
			if o.Origin == hostedOrigin && o.GetExitCode() == 1 {
				kept++
			}
		}
	}
	if kept != 2 {
		t.Fatalf("want each late result kept once, got %d", kept)
	}
}
