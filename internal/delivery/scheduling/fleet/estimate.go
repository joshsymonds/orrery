package fleet

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"
)

// confident is how many measurements replace the Limit as the pessimistic estimate.
const confident = 3

// estimate predicts one execution on one host, including setup.
type estimate struct {
	expected time.Duration
	high     time.Duration
	samples  int
}

// measure keeps the peaks of every finished execution, and the runtime of successful, undisturbed ones.
func (s *state) measure(r *Reservation) {
	key := r.Request.Workload
	if key == "" {
		return
	}
	m := sample{Host: r.Host, At: r.FinishedAt, Peak: r.Peak}
	if r.Outcome == OutcomeSucceeded && r.Interference == nil {
		m.Took = r.Receipt.Setup + r.Receipt.Runtime
	}
	s.Samples[key] = append(s.Samples[key], m)
	s.Samples[key] = s.Samples[key][max(0, len(s.Samples[key])-samplesKept):]
	if len(s.Samples) > workloadsKept {
		last := func(k string) time.Time { return s.Samples[k][len(s.Samples[k])-1].At }
		oldest := slices.MinFunc(slices.Sorted(maps.Keys(s.Samples)), func(a, b string) int {
			return last(a).Compare(last(b))
		})
		delete(s.Samples, oldest)
	}
}

// demand uses measured peaks from this host when available. Combining peaks
// from differently sized hosts can exceed every host that ran the workload.
// Keep the cross-host estimate for a host without measurements.
func (s *state) demand(q Request, m *member) Resources {
	need := q.Need
	need.Storage = max(need.Storage, q.SetupStorage)
	var here, anywhere Resources
	local := false
	for _, x := range s.Samples[q.Workload] {
		peak := x.Peak
		if h := s.Hosts[x.Host]; h != nil {
			peak.Memory = min(peak.Memory, h.Host.Capacity.Memory-h.Host.Protected.Memory)
			peak.Storage = min(peak.Storage, h.Host.Capacity.Storage-h.Host.Protected.Storage)
		}
		dest := &anywhere
		if x.Host == m.Host.ID {
			local = true
			dest = &here
		}
		dest.Memory = max(dest.Memory, peak.Memory)
		dest.Storage = max(dest.Storage, peak.Storage)
	}
	if local {
		anywhere = here
	}
	need.Memory = max(need.Memory, anywhere.Memory)
	need.Storage = max(need.Storage, anywhere.Storage)
	return need
}

func addDuration(a, b time.Duration) time.Duration {
	return min(a, math.MaxInt64-b) + b
}

// predict uses measurements from the host itself when there are any, then those from any host, then the requester's
// estimate, then the limit.
func (s *state) predict(q Request, m *member) estimate {
	var here, anywhere []time.Duration
	for _, x := range s.Samples[q.Workload] {
		if x.Took <= 0 {
			continue
		}
		anywhere = append(anywhere, x.Took)
		if x.Host == m.Host.ID {
			here = append(here, x.Took)
		}
	}
	took := here
	if len(took) == 0 {
		took = anywhere
	}
	e := estimate{expected: q.Expected, high: q.Limit, samples: len(took)}
	if len(took) > 0 {
		slices.Sort(took)
		e.expected = took[len(took)/2]
		if len(took) >= confident {
			slowest := took[len(took)-1]
			const margin = 4
			e.high = addDuration(slowest, slowest/margin)
		}
	}
	if e.expected <= 0 {
		e.expected = q.Limit
	}
	move := s.transferTime(q, m)
	e.expected = min(addDuration(e.expected, move), q.Limit)
	e.high = min(max(addDuration(e.high, move), e.expected), q.Limit)
	return e
}

// transferTime is how long the inputs that the host lacks take to reach it. A host whose rate is not known is taken to be
// as slow as the slowest measured one, so that it never looks faster for not having been measured.
func (s *state) transferTime(q Request, m *member) time.Duration {
	rate := m.Host.BytesPerSecond
	if rate <= 0 {
		for _, other := range s.Hosts {
			if r := other.Host.BytesPerSecond; r > 0 && (rate <= 0 || r < rate) {
				rate = r
			}
		}
	}
	if rate <= 0 {
		return 0
	}
	nanos := float64(m.missing(q)) / float64(rate) * float64(time.Second)
	if nanos >= math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(nanos)
}

// missing is how many input bytes the host lacks. Cached is sorted.
func (m *member) missing(q Request) int64 {
	var bytes int64
	for _, in := range q.Inputs {
		if _, ok := slices.BinarySearch(m.Cached, in.Digest); !ok {
			bytes += in.Bytes
		}
	}
	return bytes
}

// ends predicts when a live reservation returns its capacity. Once an estimate has passed, the next bound replaces it.
func (s *state) ends(r *holding, now time.Time) time.Time {
	q := r.Request
	var bounds []time.Time
	switch r.Phase {
	case Reserved:
		bounds = []time.Time{now.Add(s.predict(q, s.Hosts[r.Host]).expected)}
	case Launched, Running:
		bounds = []time.Time{
			r.LaunchedAt.Add(s.predict(q, s.Hosts[r.Host]).expected), r.LaunchedAt.Add(q.Limit + q.Cleanup),
		}
	case Cleaning, Released, Interrupted:
		bounds = []time.Time{r.FinishedAt.Add(q.Cleanup)}
	}
	for _, at := range bounds {
		if at.After(now) {
			return at
		}
	}
	return now.Add(recheck)
}

func compareBool(a, b bool) int {
	n := func(v bool) int {
		if v {
			return 0
		}
		return 1
	}
	return cmp.Compare(n(a), n(b))
}
