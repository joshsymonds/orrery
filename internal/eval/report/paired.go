package report

import (
	"fmt"
	"io"
	"math/rand/v2"
	"slices"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const minClusters = 10

type pair struct {
	trial, baseline bench.Trial
}

func (s *section) paired(out io.Writer, metrics []string) {
	if s.baseline == 0 {
		fmt.Fprintln(out, "\nBaseline absent from this section.")
		return
	}
	if len(s.rows) == 1 {
		fmt.Fprintln(out, "\nBaseline only.")
		return
	}
	type attempt struct {
		id     string
		repeat int
	}
	base := s.rows[s.baseline-1]
	index := make(map[attempt]bench.Trial, len(base.trials))
	for _, t := range base.trials {
		index[attempt{t.CaseID, t.Repeat}] = t
	}
	for i, item := range s.rows {
		if i+1 == s.baseline {
			continue
		}
		var pairs []pair
		for _, t := range item.trials {
			if b, ok := index[attempt{t.CaseID, t.Repeat}]; ok {
				pairs = append(pairs, pair{t, b})
			}
		}
		fmt.Fprintf(out, "\nID %d minus baseline ID %d   %d matched (%d vs %d trials)\n",
			i+1, s.baseline, len(pairs), len(item.trials), len(base.trials))
		if len(pairs) == 0 {
			continue
		}
		writeDeltas(out, i+1, pairs, metrics)
	}
}

func writeDeltas(out io.Writer, id int, pairs []pair, metrics []string) {
	header(out, "Measure", "Pairs", "Clusters", "Mean delta", "95% CI")
	for _, name := range append([]string{complete}, metrics...) {
		total, groups := differences(pairs, name)
		if total.n == 0 {
			continue
		}
		clusters, ci := "-", "-"
		if groups != nil {
			clusters = fmt.Sprint(len(groups))
			if lo, hi, ok := interval(groups); ok && delta(name, lo) != delta(name, hi) {
				ci = fmt.Sprintf("[%s, %s]", delta(name, lo), delta(name, hi))
			}
		}
		fmt.Fprintf(out, "%d\t%s\t%d/%d\t%s\t%s\t%s\n",
			id, name, total.n, len(pairs), clusters, delta(name, total.mean()), ci)
	}
}

func delta(name string, d float64) string {
	if slices.Contains(resourceMetrics(), name) || slices.Contains(countMetrics(), name) {
		return fmt.Sprintf("%+.5g", d)
	}
	return fmt.Sprintf("%+.2f pp", d*100)
}

type sample struct {
	sum float64
	n   int
}

func (s sample) mean() float64 { return s.sum / float64(s.n) }

// Preserve each cluster's pair count so the estimand stays the mean per pair.
// Missing labels disable inference without discarding measured differences.
func differences(pairs []pair, name string) (sample, []sample) {
	var total sample
	var groups []sample
	index := make(map[string]int)
	missing := false
	for _, match := range pairs {
		current, currentOK := value(match.trial, name)
		baseline, baselineOK := value(match.baseline, name)
		if !currentOK || !baselineOK {
			continue
		}
		diff := current - baseline
		total.sum += diff
		total.n++
		id := match.trial.Cluster
		if id == "" || match.baseline.Cluster == "" {
			missing = true
			continue
		}
		i, ok := index[id]
		if !ok {
			i = len(groups)
			index[id] = i
			groups = append(groups, sample{})
		}
		groups[i].sum += diff
		groups[i].n++
	}
	if missing {
		return total, nil
	}
	return total, groups
}

// Percentile bootstrap over whole clusters in stable case order.
func interval(groups []sample) (float64, float64, bool) {
	if len(groups) < minClusters {
		return 0, 0, false
	}
	const draws = 2000
	const lower, upper = .025, .975
	const seed1, seed2 = 1, 2
	rng := rand.New(rand.NewPCG(seed1, seed2)) // #nosec G404 -- Reproducible bootstrap sampling requires a fixed seed.
	means := make([]float64, draws)
	for i := range means {
		var draw sample
		for range groups {
			g := groups[rng.IntN(len(groups))]
			draw.sum += g.sum
			draw.n += g.n
		}
		means[i] = draw.mean()
	}
	slices.Sort(means)
	lo, hi := percentile(means, lower), percentile(means, upper)
	return lo, hi, lo < hi
}
