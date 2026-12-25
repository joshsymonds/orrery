package workspace

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

type unit struct {
	ref       *v1.SourceRange
	group     int
	neighbors map[*unit]int
	counted   map[contact]bool
}
type reference struct {
	from, to *document
	use, def int
	symbol   string
}
type dependency struct {
	caller, target *unit
	use, def       *v1.SourceRange
	symbol         string
}

func (d *document) owner(pos int) *unit {
	n, _ := slices.BinarySearchFunc(d.units, pos, func(u *unit, off int) int {
		if u.ref.End <= int64(off) {
			return -1
		}
		if u.ref.Start > int64(off) {
			return 1
		}
		return 0
	})
	if n < len(d.units) && d.units[n].ref.Start <= int64(pos) {
		return d.units[n]
	}
	return nil
}

func (d *document) line(pos int) *v1.SourceRange {
	lo := strings.LastIndexByte(d.body[:pos], '\n') + 1
	hi := pos + afterLines(d.body[pos:], 1)
	r := span(d.ref, lo, hi)
	if d.owner(pos) == nil && r.Change != deleted {
		r.Change = unchanged
	}
	return r
}

func (x *reviewIndex) connect(r reference) {
	a, b := r.from.owner(r.use), r.to.owner(r.def)
	if a == b {
		return
	}
	use, def := r.from.line(r.use), r.to.line(r.def)
	if a != nil && b != nil {
		// Weight a crossing by source that would have to travel with it.
		a.weigh(b, def)
		b.weigh(a, use)
	}
	x.links = append(x.links, dependency{a, b, use, def, r.symbol})
}

type contact struct {
	peer  *unit
	start int64
}

func (u *unit) weigh(v *unit, r *v1.SourceRange) {
	key := contact{v, r.Start}
	if u.counted == nil {
		u.counted = map[contact]bool{}
	}
	if !u.counted[key] {
		u.counted[key] = true
		u.neighbors[v] += int(tokens(r))
	}
}

func linkOrder(a, b dependency) int {
	return cmp.Or(
		strings.Compare(a.def.Path, b.def.Path),
		cmp.Compare(a.def.Start, b.def.Start),
		strings.Compare(a.use.Path, b.use.Path),
		cmp.Compare(a.use.Start, b.use.Start),
		strings.Compare(a.symbol, b.symbol),
	)
}

func (x *reviewIndex) pack(overlap int) {
	// Large declarations first. For every feasible group prefer resolved
	// neighbors, then the smallest load. Refine by reducing crossing uses.
	slices.SortStableFunc(x.units, func(a, b *unit) int { return cmp.Compare(tokens(b.ref), tokens(a.ref)) })
	size := int64(x.target)
	loads := partition(x.units, size)
	slots := map[int]int{}
	for n, w := range loads {
		if w == 0 && len(loads) > 1 {
			continue
		}
		slots[n] = len(x.plan.Groups)
		x.plan.Groups = append(x.plan.Groups, &v1.ReviewGroup{PrimaryTokens: w})
	}
	for _, u := range x.units {
		u.group = slots[u.group]
		g := x.plan.Groups[u.group]
		g.Primary = append(g.Primary, u.ref)
	}
	x.boundaries(int64(overlap))
}

func (u *unit) choose(loads []int64, size int64) int {
	weights := map[int]int{}
	for v, n := range u.neighbors {
		weights[v.group] += n
	}
	best := u.group
	for n, w := range loads {
		if n == u.group || w+tokens(u.ref) > size {
			continue
		}
		if best < 0 || weights[n] > weights[best] || u.group < 0 && weights[n] == weights[best] && w < loads[best] {
			best = n
		}
	}
	if best < 0 {
		return len(loads)
	}
	return best
}

func (x *reviewIndex) boundaries(overlap int64) {
	pairs := map[[2]int]*v1.ReviewPair{}
	seen := map[fragment]bool{}
	slices.SortStableFunc(x.links, linkOrder)
	// Cover both changed endpoints first. Neighbors that did not change
	// may supply evidence, but never create additional primary groups.
	for _, both := range []bool{true, false} {
		for _, l := range x.links {
			if (l.caller != nil && l.target != nil) != both {
				continue
			}
			if both {
				a, b := l.caller.group, l.target.group
				if a == b {
					continue
				}
				x.trace(pairs, [2]int{min(a, b), max(a, b)}, l)
			}
			x.share(l.caller, l.def, overlap, seen)
			x.share(l.target, l.use, overlap, seen)
		}
	}
}

type fragment struct {
	group      int
	blob, path string
	start      int64
}

func (x *reviewIndex) share(u *unit, r *v1.SourceRange, overlap int64, seen map[fragment]bool) {
	if u == nil {
		return
	}
	key := fragment{u.group, r.Blob, r.Path, r.Start}
	if seen[key] {
		return
	}
	seen[key] = true
	g := x.plan.Groups[u.group]
	if g.SharedTokens+tokens(r) > int64(x.target)*overlap/percent {
		x.gap(fmt.Sprintf("group %d overlap exhausted, inspect referenced source", u.group))
		return
	}
	g.SharedTokens += tokens(r)
	g.Shared = append(g.Shared, r)
}

func (x *reviewIndex) trace(pairs map[[2]int]*v1.ReviewPair, key [2]int, l dependency) {
	pair := pairs[key]
	if pair == nil {
		//nolint:gosec // group indices fit within the retained map
		pair = &v1.ReviewPair{Left: uint32(key[0]), Right: uint32(key[1])}
		pairs[key] = pair
		x.plan.Pairs = append(x.plan.Pairs, pair)
	}
	const traceBytes = 4096
	if len(pair.References) >= traceBytes {
		x.gap("crossing index truncated, inspect source")
		return
	}
	pair.References += fmt.Sprintf("%s@%d -> %s@%d %s\n", l.use.Path, l.use.Start, l.def.Path, l.def.Start, l.symbol)
}

// Repeatedly match strongly connected neighbors, assign the resulting
// clusters together, then refine at each finer level. The uncoarsened
// solution remains a candidate since every extra group needs all specialists.
func partition(units []*unit, size int64) []int64 {
	var total int64
	for _, u := range units {
		total += tokens(u.ref)
	}
	count := max(1, (total+size-1)/size)
	if count == 1 {
		for _, u := range units {
			u.group = 0
		}
		return []int64{total}
	}
	levels := [][]*unit{units}
	var parents []map[*unit]*unit
	for int64(len(units)) > count {
		next, parent := coarsen(units, size)
		// Require geometric shrinkage. In particular a hub can otherwise
		// absorb a single caller per level, retaining a quadratic hierarchy.
		const minReductionPercent = 1
		if (len(units)-len(next))*percent < len(units)*minReductionPercent {
			break
		}
		levels = append(levels, next)
		parents = append(parents, parent)
		units = next
	}
	var best []int64
	var assignment []int
	var cost int
	for level := range levels {
		loads := trial(levels, parents, level, count, size)
		cut := crossings(levels[0])
		if best == nil || len(loads) < len(best) || len(loads) == len(best) && cut < cost {
			best, cost = loads, cut
			assignment = make([]int, 0, len(levels[0]))
			for _, u := range levels[0] {
				assignment = append(assignment, u.group)
			}
		}
	}
	for j, u := range levels[0] {
		u.group = assignment[j]
	}
	return best
}

func refine(units []*unit, loads []int64, size int64) {
	for _, u := range units {
		next := u.choose(loads, size)
		loads[u.group] -= tokens(u.ref)
		loads[next] += tokens(u.ref)
		u.group = next
	}
}

func crossings(units []*unit) int {
	cut := 0
	for _, u := range units {
		for v, w := range u.neighbors {
			if u.group != v.group {
				cut += w
			}
		}
	}
	return cut
}

func coarsen(units []*unit, size int64) ([]*unit, map[*unit]*unit) {
	parent := map[*unit]*unit{}
	rank := map[*unit]int{}
	for i, u := range units {
		rank[u] = i
	}
	var result []*unit
	for _, u := range units {
		if parent[u] != nil {
			continue
		}
		other := matchNeighbor(u, parent, rank, size)
		n := tokens(u.ref)
		cluster := &unit{group: -1, neighbors: map[*unit]int{}}
		parent[u] = cluster
		if other != nil {
			parent[other] = cluster
			n += tokens(other.ref)
		}
		cluster.ref = &v1.SourceRange{End: n * bytesPerToken}
		result = append(result, cluster)
	}
	for _, u := range units {
		for v, w := range u.neighbors {
			if parent[u] != parent[v] {
				parent[u].neighbors[parent[v]] += w
			}
		}
	}
	slices.SortStableFunc(result, func(a, b *unit) int { return cmp.Compare(tokens(b.ref), tokens(a.ref)) })
	return result, parent
}

func trial(levels [][]*unit, parents []map[*unit]*unit, level int, count, size int64) []int64 {
	var loads []int64
	for range count {
		loads = append(loads, 0)
	}
	for _, u := range levels[level] {
		u.group = -1
	}
	for _, u := range levels[level] {
		u.group = u.choose(loads, size)
		if u.group == len(loads) {
			loads = append(loads, 0)
		}
		loads[u.group] += tokens(u.ref)
	}
	for j := level; j >= 0; j-- {
		if j < level {
			for _, u := range levels[j] {
				u.group = parents[j][u].group
			}
		}
		refine(levels[j], loads, size)
	}

	return loads
}

func matchNeighbor(u *unit, parent map[*unit]*unit, rank map[*unit]int, size int64) *unit {
	var other *unit
	weight := int64(0)
	n := tokens(u.ref)
	for v, w := range u.neighbors {
		combined := n + tokens(v.ref)
		if parent[v] != nil || combined > size || combined == 0 {
			continue
		}
		// Prefer dense, cohesive components over generic high-fanout hubs.
		score := int64(w+v.neighbors[u]) * size / combined
		if other == nil || score > weight || score == weight && rank[v] < rank[other] {
			other, weight = v, score
		}
	}

	return other
}
