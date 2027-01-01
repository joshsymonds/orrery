package report

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func trial() bench.Trial {
	return bench.Trial{
		Split: "holdout", Kind: "engineering", CaseID: "a", Cluster: "design",
		Model: "A", Harness: "local", Effort: "high", Route: "sim", Pipeline: "first",
		Status: "complete",
	}
}

func render(t *testing.T, trials []bench.Trial, base *Profile) string {
	t.Helper()
	var out bytes.Buffer
	if err := Write(&out, trials, base); err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func TestCostAndMetricCoverage(t *testing.T) {
	const data = `
{"CaseID":"a","Split":"dev","Kind":"discovery","Model":"A","Pipeline":"one","Status":"complete","WallMS":100,"ListUSD":9,"RoutedUSD":null,"JudgeUSD":0,"Metrics":{"recall":0,"precision":null,"novel":2}}
{"CaseID":"b","Split":"dev","Kind":"discovery","Model":"A","Pipeline":"one","Status":"complete","Metrics":{"recall":1,"precision":0,"novel":3}}
{"CaseID":"c","Split":"dev","Kind":"discovery","Model":"A","Pipeline":"one","Status":"timeout","WallMS":300,"RoutedUSD":0.01,"ListUSD":5}
`
	rows, err := Read(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	got := render(t, rows, nil)
	for _, want := range []string{
		"A - - - one 3 - 2/3",
		"200.0/280.0 (2/3) 0.01 (1/3) 14 (2/3) 0 (1/3)",
		"50.0% (2/3) 0.0% (1/3) - (0/3)",
		"5 (2/3)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestPairedMetricCoverage(t *testing.T) {
	base, candidate := trial(), trial()
	base.Kind, candidate.Kind = "discovery", "discovery"
	candidate.Model = "B"
	base.RoutedUSD, candidate.RoutedUSD = new(0.25), new(0.0)
	base.Metrics = map[string]float64{"clean_pass": 1, "duplicates": 3, "precision_controls": .25}
	candidate.Metrics = map[string]float64{"clean_pass": 0, "duplicates": 0, "precision_controls": .75}
	retry, timeout := base, candidate
	retry.Repeat, timeout.Repeat = 1, 1
	retry.RoutedUSD, retry.Metrics = nil, nil
	timeout.Status, timeout.Metrics = "timeout", map[string]float64{"duplicates": 2}
	baseline := profile(base)
	got := render(t, []bench.Trial{base, candidate, retry, timeout}, &baseline)
	for _, want := range []string{
		"complete 2/2 1 -50.00 pp",
		"RoutedUSD 1/2 1 -0.25 -",
		"clean_pass 1/2 1 -100.00 pp",
		"duplicates 1/2 1 -3 -",
		"precision_controls 1/2 1 +50.00 pp",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestProfileAndPartitionIdentity(t *testing.T) {
	a := trial()
	trials := slices.Repeat([]bench.Trial{a}, 8)
	trials[1].Effort = "low"
	trials[2].Harness = "other"
	trials[3].Route = "different"
	trials[4].Pipeline = "repair"
	trials[5].Model = "B"
	trials[6].Split = "calibration"
	trials[7].Kind = "discovery"
	base := profile(a)
	got := render(t, trials, &base)
	if strings.Count(got, "1 matched") != 5 || strings.Count(got, "Baseline only.") != 2 {
		t.Fatal(got)
	}
	if trials[0].Split != "holdout" {
		t.Fatal("sorted caller's input")
	}
}

func TestMatchedObservations(t *testing.T) {
	a, b := trial(), trial()
	a.Metrics = map[string]float64{"success": .75}
	b.Model = "B"
	b.Metrics = map[string]float64{"success": .5}
	a1, b1, b2, other := a, b, b, b
	a1.Repeat = 1
	b1.Repeat, b1.Status, b1.Metrics = 1, "infrastructure", nil
	b2.Repeat = 2
	other.CaseID = "b"
	base := profile(a)
	got := render(t, []bench.Trial{a, a1, b, b1, b2, other}, &base)
	for _, want := range []string{
		"2 matched (4 vs 2 trials)", "complete 2/2 1 -50.00 pp -", "success 1/2 1 -25.00 pp -",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	got = render(t, []bench.Trial{a, b2, other}, &base)
	if !strings.Contains(got, "0 matched") || strings.Contains(got, "Mean delta") {
		t.Fatal(got)
	}
}

func TestClusterIntervals(t *testing.T) {
	const clusters, attempts = 10, 4
	trials := make([]bench.Trial, 0, clusters*attempts*2)
	for i := range clusters {
		for repeat := range attempts {
			a := trial()
			a.Cluster = fmt.Sprint(i)
			a.CaseID = fmt.Sprintf("%d-%d", i, repeat/2)
			a.Repeat = repeat % 2
			a.Metrics = map[string]float64{"success": 0}
			b := a
			b.Model = "B"
			b.Metrics = map[string]float64{"success": float64(i % 2)}
			trials = append(trials, a, b)
		}
	}
	base := profile(trial())
	got := render(t, trials, &base)
	// The groups, not the 40 individual pairs, are the resampling units.
	if !strings.Contains(got, "success 40/40 10 +50.00 pp [+20.00 pp, +80.00 pp]") ||
		!strings.Contains(got, "complete 40/40 10 +0.00 pp -") {
		t.Fatal(got)
	}
	slices.Reverse(trials)
	if render(t, trials, &base) != got {
		t.Fatal("input order changed report")
	}
	trials[0].Cluster = ""
	if got := render(t, trials, &base); !strings.Contains(got, "success 40/40 - +50.00 pp -") {
		t.Fatal(got)
	}
	if got := render(t, trials[64:], &base); !strings.Contains(got, "success 8/8 2 +50.00 pp -") {
		t.Fatal(got)
	}
}

func TestDifferencesPreservePairWeights(t *testing.T) {
	a, b := trial(), trial()
	a.WallMS, b.WallMS = 12, 10
	c, d := a, b
	c.Cluster, d.Cluster, c.WallMS = "other", "other", 15
	total, groups := differences([]pair{{a, b}, {a, b}, {c, d}}, "WallMS")
	if total.mean() != 3 || !slices.Equal(groups, []sample{{4, 2}, {5, 1}}) {
		t.Fatalf("total %+v, groups %+v", total, groups)
	}
}

func TestInvalidInput(t *testing.T) {
	a := trial()
	conflict, badRate, badCount, badStatus := a, a, a, a
	conflict.Cluster, conflict.Model = "other", "B"
	badRate.Metrics = map[string]float64{"behavior": 2}
	badCount.Metrics = map[string]float64{"duplicates": 1.5}
	badStatus.Status = "ok"
	for want, rows := range map[string][]bench.Trial{
		"no trials": nil, "duplicate trial": {a, a}, "conflicting clusters": {a, conflict},
		"invalid rate": {badRate}, "invalid count": {badCount}, "invalid Status": {badStatus},
	} {
		if err := Write(io.Discard, rows, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	for _, data := range []string{"\n{", "\nnull", "\n{} {}"} {
		if _, err := Read(strings.NewReader(data)); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("wanted malformed line number, got %v", err)
		}
	}
	if err := Write(io.Discard, []bench.Trial{a}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Write(failingWriter{}, []bench.Trial{a}, nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost write failure: %v", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestPairedCostUsesOnlyMeasuredClusters(t *testing.T) {
	const pairs = 11
	rows := make([]bench.Trial, 0, 2*pairs)
	for i := range pairs {
		a := trial()
		a.CaseID = fmt.Sprint(i)
		a.Cluster = a.CaseID
		a.ListUSD = new(1.0)
		a.RoutedUSD = new(0.0)
		b := a
		b.Model = "B"
		b.RoutedUSD = new(float64(i % 2))
		if i == pairs-1 {
			// The missing label suppresses the list interval. This pair
			// has no routed delta, so its label cannot affect that interval.
			b.Cluster = ""
			b.RoutedUSD = nil
			b.ListUSD = new(12.0)
		}
		rows = append(rows, a, b)
	}
	base := profile(trial())
	got := render(t, rows, &base)
	for _, want := range []string{
		"RoutedUSD 10/11 10 +0.5 [+0.2, +0.8]",
		"ListUSD 11/11 - +1 -",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}
