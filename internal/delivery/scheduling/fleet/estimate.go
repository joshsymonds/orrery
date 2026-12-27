package fleet

import (
	"cmp"
	"maps"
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

// demand is what to reserve for a request: its declared need, or the measured memory and storage peak if higher. A peak
// can include memory that the run did not need, such as cached files. The host that finished the run had room for it, so
// a peak never asks for more than that host offers.
func (s *state) demand(q Request) Resources {
	need := q.Need
	need.Storage = max(need.Storage, q.SetupStorage)
	for _, x := range s.Samples[q.Workload] {
		peak := x.Peak
		if m := s.Hosts[x.Host]; m != nil {
			peak = combine(peak, m.Host.Capacity.minus(m.Host.Protected), func(a, b int64) int64 { return min(a, b) })
		}
		need = need.most(Resources{Memory: peak.Memory, Storage: peak.Storage})
	}
	return need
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
			e.high = slowest + slowest/margin
		}
	}
	if e.expected <= 0 {
		e.expected = q.Limit
	}
	move := s.transferTime(q, m)
	e.expected = min(e.expected+move, q.Limit)
	e.high = min(max(e.high+move, e.expected), q.Limit)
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
	return time.Duration(float64(m.missing(q)) / float64(rate) * float64(time.Second))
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
