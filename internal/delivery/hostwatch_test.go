package delivery

import (
	"testing"
	"time"
)

// quietLimit is the use of other work that a quiet run tolerates, as fleet.DefaultPolicy sets it.
const quietLimit = 250

// using is what a host reports while run 1 has used cpu.
func using(cpu time.Duration) map[int64]placedUse {
	return map[int64]placedUse{1: {CPU: cpu}}
}

// The time between two samples depends on the machine and the length of the run. Heavy use in between counts either way,
// although nothing runs any more at the second sample.
func TestUnmanagedUseCountsAtAnyInterval(t *testing.T) {
	t.Parallel()
	for _, passed := range []time.Duration{
		10 * time.Millisecond, 110 * time.Millisecond, time.Second - 1, time.Second, 5 * time.Second, 20 * time.Second,
	} {
		start := time.Now()
		judge := func(other time.Duration) int64 {
			w := newHostWatch()
			w.add("h", hostSample{Busy: time.Hour, Placed: using(time.Second)}, start, []int64{1})
			w.finish("h", 1, 2*time.Second)
			return w.add("h", hostSample{Busy: time.Hour + time.Second + other}, start.Add(passed), []int64{1})
		}
		if got := judge(10 * time.Second); got <= quietLimit {
			t.Errorf("10 CPU-seconds of other work in %s count as %d thousandths of a CPU", passed, got)
		}
		// Orrery's own connections run on the host too.
		if got := judge(ownUse); got > quietLimit {
			t.Errorf("a clean run of %s counts as %d thousandths of a CPU of other work", passed, got)
		}
	}
}

func TestHostWatch(t *testing.T) {
	t.Parallel()
	const s = time.Second
	type look struct {
		after  time.Duration
		sample hostSample
		live   []int64
		// ended is reported just before this look.
		ended map[int64]time.Duration
		want  int64
	}
	for name, looks := range map[string][]look{
		"other work between two samples": {
			{0, hostSample{Busy: 10 * s}, nil, nil, 0},
			{10 * s, hostSample{Busy: 30*s + ownUse}, nil, nil, 2000},
		},
		"the first sample has only the present moment": {{0, hostSample{Busy: 90 * s, Rate: 7}, nil, nil, 7}},
		"placed work is not other work": {
			{0, hostSample{Busy: 10 * s, Placed: using(5 * s)}, []int64{1}, nil, 0},
			{10 * s, hostSample{Busy: 30 * s, Placed: using(25 * s)}, []int64{1}, nil, 0},
		},
		"a run that started and ended in between is counted from its report": {
			{0, hostSample{Busy: 10 * s}, nil, nil, 0},
			{10 * s, hostSample{Busy: 30*s + ownUse}, []int64{1}, map[int64]time.Duration{1: 10 * s}, 1000},
		},
		// The host is looked at after the run ended and before its report arrived. That look must neither blame the run
		// nor lose what else happened before it.
		"a look at the end of a run loses nothing": {
			{0, hostSample{Busy: 10 * s, Placed: using(s)}, []int64{1}, nil, 0},
			{s, hostSample{Busy: 24*s + ownUse}, []int64{1}, nil, 0},
			{2 * s, hostSample{Busy: 24*s + ownUse}, []int64{1}, map[int64]time.Duration{1: 5 * s}, 5000},
		},
		"a run that is not there yet is not blamed": {
			{0, hostSample{Busy: 10 * s}, nil, nil, 0},
			{s, hostSample{Busy: 20 * s, Rate: 3}, []int64{1}, nil, 3},
		},
		"a run that never reports is given up": {
			{0, hostSample{Busy: 10 * s, Placed: using(s)}, []int64{1}, nil, 0},
			{forget, hostSample{Busy: 20 * s, Rate: 3}, nil, map[int64]time.Duration{1: unknownUse}, 3},
			{forget + 10*s, hostSample{Busy: 40*s + ownUse}, nil, nil, 2000},
		},
		// Cleanup can take several attempts. Each reports the same use again, and the run stays on the ledger until then.
		"a run is taken off once": {
			{0, hostSample{Busy: 10 * s, Placed: using(s)}, []int64{1}, nil, 0},
			{10 * s, hostSample{Busy: 24*s + ownUse}, []int64{1}, map[int64]time.Duration{1: 5 * s}, 1000},
			{20 * s, hostSample{Busy: 44*s + 2*ownUse}, []int64{1}, map[int64]time.Duration{1: 5 * s}, 2000},
			{30 * s, hostSample{Busy: 74*s + 3*ownUse}, []int64{1}, nil, 3000},
		},
		"another boot starts again": {
			{0, hostSample{Boot: "a", Busy: 10 * s}, nil, nil, 0},
			{s, hostSample{Boot: "b", Busy: 30 * s, Rate: 5}, nil, nil, 5},
		},
		"an answer that arrives late does not go back": {
			{10 * s, hostSample{Busy: 30 * s}, nil, nil, 0},
			{5 * s, hostSample{Busy: 20 * s, Rate: 4}, nil, nil, 4},
			{20 * s, hostSample{Busy: 40*s + ownUse}, nil, nil, 1000},
		},
	} {
		w, start := newHostWatch(), time.Now()
		for i, l := range looks {
			for fence, used := range l.ended {
				w.finish("h", fence, used)
			}
			if got := w.add("h", l.sample, start.Add(l.after), l.live); got != l.want {
				t.Errorf("%s: look %d says %d thousandths of a CPU, want %d", name, i+1, got, l.want)
			}
		}
	}
}

func TestHostWatchResumesFromTheEarlierSample(t *testing.T) {
	t.Parallel()
	w, start := newHostWatch(), time.Now()
	w.add("h", hostSample{Busy: 40 * time.Second}, start.Add(10*time.Second), nil)
	w.resume("h", seenSample{Host: hostSample{Busy: 10 * time.Second}, At: start})
	got := w.add("h", hostSample{Busy: 50*time.Second + ownUse}, start.Add(20*time.Second), nil)
	if got != 2000 {
		t.Errorf("%d thousandths of a CPU since the run was about to start, want 2000", got)
	}
}

func TestHostWatchKeepsMeasuredInterference(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		passed, busy time.Duration
		rate         int64
		ended        bool
	}{
		{500 * time.Millisecond, 260 * time.Millisecond, 500, false},
		{2 * time.Second, 1010 * time.Millisecond, 500, false},
		{2 * time.Second, 400 * time.Millisecond, 1000, true},
	} {
		w, start := newHostWatch(), time.Now()
		w.add("h", hostSample{Placed: using(time.Second)}, start, []int64{1})
		now := hostSample{Placed: using(time.Second), Busy: tc.busy, Rate: tc.rate}
		if tc.ended {
			w.finish("h", 1, time.Second)
			now.Placed = nil
		}
		if got := w.add("h", now, start.Add(tc.passed), []int64{1}); got < tc.rate {
			t.Errorf("after %s measured %d milliCPU, reported %d", tc.passed, tc.rate, got)
		}
	}
}

func TestHostWatchWorkerExitsDuringGlance(t *testing.T) {
	t.Parallel()
	const burst = 100 * time.Millisecond
	for _, external := range []time.Duration{0, burst} {
		w, start := newHostWatch(), time.Now()
		first := fullSample{hostSample: hostSample{Busy: time.Hour, Placed: using(time.Second)}}
		second := fullSample{
			hostSample: hostSample{Busy: first.Busy + burst + external},
			processes:  map[int]hostProcess{2: {name: "compiler", own: external, cpu: external}},
		}
		w.add("h", first.hostSample, start, []int64{1})
		now := glanceSample(first, second, glance)
		want := perMille(external, glance)
		if got := w.add("h", now, start.Add(glance), []int64{1}); got != want {
			t.Errorf("before receipt with %s external CPU got %d milliCPU, want %d", external, got, want)
		}
		w.finish("h", 1, time.Second+burst)
		if got := w.add("h", now, start.Add(2*glance), []int64{1}); got != want {
			t.Errorf("after receipt with %s external CPU got %d milliCPU, want %d", external, got, want)
		}
	}
}
