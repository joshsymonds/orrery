package delivery

import (
	"maps"
	"slices"
	"time"
)

const (
	// ownUse is the processor time that Orrery's own connections and probes may take on a host between two samples.
	// They are too short to be told apart from other work.
	ownUse = 250 * time.Millisecond
	// forget is how long a sample is kept for a run that ended without saying what it used.
	forget = time.Minute
	// unknownUse stands for the processor time of a run that did not report it.
	unknownUse time.Duration = -1
)

type seenSample struct {
	Host hostSample `json:"host"`
	At   time.Time  `json:"at"`
}

// hostWatch compares each look at a host with an earlier one, so that use in between counts even if it is over by the
// time of the next look. The time between two looks depends on the machine and on how long runs take.
type hostWatch struct {
	samples map[string]seenSample
	// ended holds the processor time of runs that ended since a host's sample, by fence.
	ended map[string]map[int64]time.Duration
	// settled holds the runs that ended before a host's sample, for as long as the ledger has them. Their use is part of
	// that sample already.
	settled map[string]map[int64]bool
}

func newHostWatch() hostWatch {
	return hostWatch{
		samples: map[string]seenSample{},
		ended:   map[string]map[int64]time.Duration{},
		settled: map[string]map[int64]bool{},
	}
}

// finish says what a run used in all, once its worker has reported it. It can be repeated.
func (w hostWatch) finish(host string, fence int64, used time.Duration) {
	if w.settled[host][fence] {
		return
	}
	if w.ended[host] == nil {
		w.ended[host] = map[int64]time.Duration{}
	}
	w.ended[host][fence] = used
}

// resume starts from a sample that another controller took.
func (w hostWatch) resume(host string, s seenSample) {
	if have, ok := w.samples[host]; !ok || have.At.After(s.At) {
		w.samples[host] = s
	}
}

// add returns the processor use, in thousandths of a CPU, that no run accounts for. live lists the runs that the ledger
// has launched on the host. While the use of one is unknown the earlier sample stays, so the time until its report is
// judged once that arrives, and the answer covers only the present moment.
func (w hostWatch) add(host string, now hostSample, at time.Time, live []int64) int64 {
	before, seen := w.samples[host]
	if seen && at.Before(before.At) {
		return now.Rate
	}
	same := seen && before.Host.Boot == now.Boot && now.Busy >= before.Host.Busy
	passed := at.Sub(before.At)
	settled := w.settled[host]
	maps.DeleteFunc(settled, func(fence int64, _ bool) bool { return !slices.Contains(live, fence) })
	live = slices.DeleteFunc(slices.Clone(live), func(fence int64) bool { return settled[fence] })
	if same && !accounted(before.Host, now, w.ended[host], live) {
		if passed < forget {
			before.Host.StorageCPU += now.StorageCPU
			w.samples[host] = before
		} else {
			w.replace(host, now, at)
		}
		return now.Rate
	}
	rate := now.Rate
	if same && passed > 0 {
		// The allowance for probes applies only to the interval estimate.
		rate = max(rate, unmanaged(before.Host, now, w.ended[host], passed))
	}
	w.replace(host, now, at)
	return rate
}

// runs returns the processor use of each live run, in thousandths of a CPU, since the last sample that add kept.
func (w hostWatch) runs(host string, now hostSample, at time.Time) map[int64]int64 {
	before, seen := w.samples[host]
	use := map[int64]int64{}
	if !seen || before.Host.Boot != now.Boot {
		return use
	}
	for fence, placed := range now.Placed {
		use[fence] = perMille(placed.CPU-before.Host.Placed[fence].CPU, at.Sub(before.At))
	}
	return use
}

func (w hostWatch) replace(host string, now hostSample, at time.Time) {
	w.samples[host] = seenSample{Host: now, At: at}
	if w.settled[host] == nil {
		w.settled[host] = map[int64]bool{}
	}
	for fence := range w.ended[host] {
		w.settled[host][fence] = true
	}
	delete(w.ended, host)
}

// accounted reports whether the use of every run between two samples is known.
func accounted(before, now hostSample, ended map[int64]time.Duration, live []int64) bool {
	known := func(fence int64) bool {
		if _, running := now.Placed[fence]; running {
			return true
		}
		used, reported := ended[fence]
		return reported && used != unknownUse
	}
	for fence := range before.Placed {
		if !known(fence) {
			return false
		}
	}
	for _, fence := range live {
		if !known(fence) {
			return false
		}
	}
	return true
}

// unmanaged averages the use that is left over once every run and Orrery itself are taken off.
func unmanaged(before, now hostSample, ended map[int64]time.Duration, passed time.Duration) int64 {
	use := maps.Clone(ended)
	if use == nil {
		use = map[int64]time.Duration{}
	}
	for fence, placed := range now.Placed {
		use[fence] = placed.CPU
	}
	other := now.Busy - before.Busy - ownUse - before.StorageCPU
	for fence, spent := range use {
		other -= max(spent-before.Placed[fence].CPU, 0)
	}
	return perMille(other, passed)
}
