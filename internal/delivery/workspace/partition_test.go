package workspace

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Match a hub with many leaves. A hierarchy with one level per caller
// spends quadratic space recreating the same graph. Check allocations
// relative to graph size without depending on the speed of the host.
func TestReviewFanout(t *testing.T) {
	for _, weight := range []int64{10, 2400} {
		allocations := func(n int) float64 {
			nodes := make([]*unit, n)
			for j := range nodes {
				nodes[j] = &unit{
					group:     -1,
					ref:       &v1.SourceRange{End: weight * bytesPerToken},
					neighbors: map[*unit]int{},
				}
				if j > 0 {
					nodes[j].neighbors[nodes[0]] = 20
					nodes[0].neighbors[nodes[j]] = 20
				}
			}
			return testing.AllocsPerRun(1, func() {
				loads := partition(nodes, 64000)
				var total int64
				for _, load := range loads {
					total += load
				}
				if total != int64(n)*weight {
					t.Fatal("lost primary source")
				}
			})
		}
		small, large := allocations(32), allocations(96)
		if large > 6*max(1, small) {
			t.Errorf("source tripled, allocations %.0f to %.0f", small, large)
		}
	}
}
