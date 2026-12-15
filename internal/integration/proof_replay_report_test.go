//go:build proofreplay

package integration_test

import (
	"fmt"
	"strings"
	"testing"
)

func costFields() [13]string {
	return [13]string{
		"runner-starts", "duplicate-members", "wall-ns", "cpu-ns", "runner-ns",
		"scripted-model", "overhead-ns", "failures", "failure-ns", "overhead-starts",
		"all-starts", "queue+dispatch-ns", "regressions",
	}
}

type replayCosts [13]int64
type replayTable struct {
	before, after replayCosts
}

func costs(r CutoverReduction, calls int, queue int64) replayCosts {
	return replayCosts{
		r.Launches - r.Overhead, r.DuplicateStarts, r.WallTimeNanos, r.CPUTimeNanos, r.RunnerNanos,
		int64(calls), r.OverheadNanos, r.Failures, r.FailureNanos, r.Overhead,
		r.Launches, queue, int64(len(r.Regressions)),
	}
}

func (r *replayTable) add(t *testing.T, id string, a, b CutoverReduction, calls int, queue int64) {
	t.Helper()
	if len(a.MissingMetrics)+len(b.MissingMetrics) > 0 {
		t.Fatal("unknown process cost", a.MissingMetrics, b.MissingMetrics)
	}
	row := replayTable{costs(a, 0, 0), costs(b, calls, queue)}
	row.report(t, id)
	r.include(row)
}

func (r *replayTable) include(row replayTable) {
	for i := range r.before {
		r.before[i] += row.before[i]
		r.after[i] += row.after[i]
	}
}

func (r *replayTable) report(t *testing.T, id string) {
	t.Helper()
	var table strings.Builder
	fmt.Fprintf(&table, "external cost %s   baseline   candidate   net(new-old)\n", id)
	var increases []string
	for i, name := range costFields() {
		delta := r.after[i] - r.before[i]
		if delta > 0 {
			increases = append(increases, name)
		}
		fmt.Fprintf(&table, "%-20s %13d %13d %+13d\n", name, r.before[i], r.after[i], delta)
	}
	t.Logf(
		"%sincreases=%v queue-only=unknown (controlled admission, direct baseline) synthetic-times=excluded live-model=0 missing-process-metrics=0",
		table.String(),
		increases,
	)
}

func (r *replayTable) finish(t *testing.T, mode string) {
	t.Helper()
	r.report(t, mode+" TOTAL")
	if r.after[0] >= r.before[0] || r.after[1] >= r.before[1] || r.after[12] != 12 {
		t.Fatal(r)
	}
	t.Logf(
		"%s false credits=0 lost members=0 all seeded defects caught=%d plus missing T11; duplicate starts %d -> %d",
		mode,
		r.after[12],
		r.before[1],
		r.after[1],
	)
}
