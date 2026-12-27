package fleet

import (
	"fmt"
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"
)

const (
	ppm            = 1_000_000
	secondsPerHour = 3600
	milliPerCPU    = 1000
	mebibyte       = 1 << 20
)

// combine applies fn to every dimension of a and b. Absent devices count as zero, and zero results are dropped.
func combine(a, b Resources, fn func(x, y int64) int64) Resources {
	out := Resources{
		MilliCPU: fn(a.MilliCPU, b.MilliCPU), Memory: fn(a.Memory, b.Memory), Storage: fn(a.Storage, b.Storage),
	}
	for _, kind := range deviceKinds(a, b) {
		if n := fn(a.Devices[kind], b.Devices[kind]); n != 0 {
			if out.Devices == nil {
				out.Devices = map[string]int64{}
			}
			out.Devices[kind] = n
		}
	}
	return out
}

func deviceKinds(all ...Resources) []string {
	kinds := map[string]bool{}
	for _, r := range all {
		for kind := range r.Devices {
			kinds[kind] = true
		}
	}
	return slices.Sorted(maps.Keys(kinds))
}

func (r Resources) plus(o Resources) Resources {
	return combine(r, o, func(x, y int64) int64 { return x + y })
}

func (r Resources) minus(o Resources) Resources {
	return combine(r, o, func(x, y int64) int64 { return x - y })
}

func (r Resources) most(o Resources) Resources {
	return combine(r, o, func(x, y int64) int64 { return max(x, y) })
}

func (r Resources) equal(o Resources) bool {
	diff := r.minus(o)
	return diff.MilliCPU == 0 && diff.Memory == 0 && diff.Storage == 0 && len(diff.Devices) == 0
}

func (r Resources) valid() bool {
	for _, n := range r.Devices {
		if n < 0 {
			return false
		}
	}
	return r.MilliCPU >= 0 && r.Memory >= 0 && r.Storage >= 0
}

// shortfall describes the dimensions in which r exceeds free. It is empty when r fits.
func (r Resources) shortfall(free Resources) string {
	var parts []string
	if r.MilliCPU > free.MilliCPU {
		parts = append(parts, fmt.Sprintf("needs %s CPU, %s free", cpus(r.MilliCPU), cpus(free.MilliCPU)))
	}
	if r.Memory > free.Memory {
		parts = append(parts, fmt.Sprintf("needs %d MiB memory, %d free", r.Memory/mebibyte, free.Memory/mebibyte))
	}
	if r.Storage > free.Storage {
		parts = append(parts, fmt.Sprintf("needs %d MiB storage, %d free", r.Storage/mebibyte, free.Storage/mebibyte))
	}
	for _, kind := range deviceKinds(r) {
		if need, have := r.Devices[kind], free.Devices[kind]; need > have {
			parts = append(parts, fmt.Sprintf("needs %d %s, %d free", need, kind, have))
		}
	}
	return strings.Join(parts, "; ")
}

func cpus(milli int64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", float64(milli)/milliPerCPU), "0"), ".")
}

// share is the largest fraction of capacity that r uses in any dimension, in parts per million.
func (r Resources) share(capacity Resources) int64 {
	part := func(n, of int64) int64 {
		if of <= 0 || n >= of {
			return min(n, 1) * ppm
		}
		return int64(float64(n) / float64(of) * ppm)
	}
	most := max(part(r.MilliCPU, capacity.MilliCPU), part(r.Memory, capacity.Memory), part(r.Storage, capacity.Storage))
	for kind, n := range r.Devices {
		most = max(most, part(n, capacity.Devices[kind]))
	}
	return min(most, ppm)
}

func ceilDiv(n, by int64) int64 {
	if n == 0 {
		return 0
	}
	return 1 + (n-1)/by
}

// mulDivCeil rounds a nonnegative product up after division, even when the
// intermediate product needs more than 64 bits. Unrepresentable costs saturate.
func mulDivCeil(a, b, by int64) int64 {
	if a < 0 || b < 0 || by <= 0 {
		return math.MaxInt64
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi >= uint64(by) {
		return math.MaxInt64
	}
	q, r := bits.Div64(hi, lo, uint64(by))
	if q >= math.MaxInt64 {
		return math.MaxInt64
	}
	if r != 0 {
		q++
	}
	return int64(q)
}

func addCost(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}
