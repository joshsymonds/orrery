package fleet_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func project(id string) func(*fleet.Request) {
	return func(q *fleet.Request) { q.Project, q.Design = id, q.ID }
}

func TestNewProjectUsesEnrolledFleet(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	b := hostB()
	b.Projects = nil
	y.join(hostA(), b)
	y.enqueue(job("public", size(4, 8, 0), project("new"), pinnedTo("a")),
		job("ordinary", size(4, 8, 0), project("new"), pinnedTo("b")))
	wantPlaced(t, y.round(), map[string]string{"ordinary": "b", "public": "a"})
}
