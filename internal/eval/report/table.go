package report

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Write prints deterministic tables for each split and kind. A non-nil baseline
// requests within-section paired comparisons against that exact profile.
func Write(dst io.Writer, trials []bench.Trial, baseline *Profile) error {
	sections, err := group(trials, baseline)
	if err != nil {
		return err
	}
	// Blank lines separate the column groups in a single tabwriter.
	const padding = 2
	var buf bytes.Buffer
	out := tabwriter.NewWriter(&buf, 0, 0, padding, ' ', 0)
	fmt.Fprintln(
		out,
		"Coverage (observed/trials)   - unknown   Rates averaged per trial   Counts and USD are known totals",
	)
	if baseline != nil {
		fmt.Fprintln(
			out,
			"Paired means use observations known on both sides. Rate differences are in percentage points (pp).",
		)
		fmt.Fprintf(out, "95%% intervals require %d+ known clusters and variation.\n", minClusters)
	}
	for _, part := range sections {
		fmt.Fprintf(out, "\n%s / %s\n", part.split, part.kind)
		part.summary(out)
		tables := part.metrics()
		for _, metrics := range tables {
			part.measures(out, metrics)
		}
		if baseline != nil {
			part.paired(out, slices.Concat(tables...))
		}
	}
	if err = out.Flush(); err != nil {
		return fmt.Errorf("format report: %w", err)
	}
	if _, err = buf.WriteTo(dst); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func header(out io.Writer, headers ...string) {
	fmt.Fprintln(out, "\nID\t"+strings.Join(headers, "\t"))
}

func (s *section) summary(out io.Writer) {
	header(out, "Model", "Effort", "Harness", "Route", "Pipeline", "Cases", "Clusters", "Complete/Trials")
	anyFailed := false
	for i, item := range s.rows {
		cases := make(map[string]bool)
		clusters := make(map[string]bool)
		for _, t := range item.trials {
			cases[t.CaseID] = true
			clusters[t.Cluster] = true
		}
		clusterCount := fmt.Sprint(len(clusters))
		if clusters[""] {
			clusterCount = "-"
		}
		anyFailed = anyFailed || item.status[complete] < len(item.trials)
		fmt.Fprintf(
			out,
			"%d\t%s\t%s\t%s\t%s\t%s\t%d\t%s\t%d/%d\n",
			i+1,
			item.Model,
			cmp.Or(item.Effort, "-"),
			cmp.Or(item.Harness, "-"),
			cmp.Or(item.Route, "-"),
			item.Pipeline,
			len(cases),
			clusterCount,
			item.status[complete],
			len(item.trials),
		)
	}
	if !anyFailed {
		return
	}
	failures := failureStatuses()
	header(out, failures...)
	for i, item := range s.rows {
		fmt.Fprint(out, i+1)
		for _, name := range failures {
			fmt.Fprintf(out, "\t%d", item.status[name])
		}
		fmt.Fprintln(out)
	}
}

func (s *section) metrics() [][]string {
	tables := [][]string{resourceMetrics()}
	if s.kind == "engineering" {
		engineering := []string{"behavior", "preservation", "success", "maintainability", "scope", "tests"}
		tables = append(tables, engineering)
	} else {
		discovery := []string{"recall", "precision", "clean_pass"}
		axes := make([]string, 0, len(bench.Axes))
		for _, axis := range bench.Axes {
			axes = append(axes, "recall_"+axis)
		}
		tables = append(tables, discovery, countMetrics(), axes)
	}
	// Keep additional scored axes visible, including per-axis precision.
	known := slices.Concat(tables...)
	var extra []string
	for _, r := range s.rows {
		for _, t := range r.trials {
			for name := range t.Metrics {
				if !slices.Contains(known, name) && !slices.Contains(extra, name) {
					extra = append(extra, name)
				}
			}
		}
	}
	if len(extra) != 0 {
		slices.Sort(extra)
		// Group additional metrics so a large rubric remains readable in a terminal.
		const maxColumns = 5
		for columns := range slices.Chunk(extra, maxColumns) {
			tables = append(tables, columns)
		}
	}
	return tables
}

func value(entry bench.Trial, name string) (float64, bool) {
	var cost *float64
	switch name {
	case complete:
		if entry.Status == complete {
			return 1, true
		}
		return 0, true
	case wallMS:
		return float64(entry.WallMS), entry.WallMS > 0
	case "ObservedTokens":
		if entry.ObservedTokens != nil {
			return float64(*entry.ObservedTokens), true
		}
		return 0, false
	case "RoutedUSD":
		cost = entry.RoutedUSD
	case "ListUSD":
		cost = entry.ListUSD
	case "JudgeUSD":
		cost = entry.JudgeUSD
	default:
		v, ok := entry.Metrics[name]
		return v, ok
	}
	if cost == nil {
		return 0, false
	}
	return *cost, true
}

func (s *section) measures(out io.Writer, metrics []string) {
	headers := slices.Clone(metrics)
	for i, name := range headers {
		if name == wallMS {
			headers[i] += " p50/p90"
		}
	}
	header(out, headers...)
	for i, item := range s.rows {
		fmt.Fprint(out, i+1)
		for _, name := range metrics {
			var values []float64
			for _, t := range item.trials {
				if v, ok := value(t, name); ok {
					values = append(values, v)
				}
			}
			fmt.Fprintf(out, "\t%s (%d/%d)", summarize(name, values), len(values), len(item.trials))
		}
		fmt.Fprintln(out)
	}
}

func summarize(name string, values []float64) string {
	if len(values) == 0 {
		return "-"
	}
	if name == wallMS {
		const p50, p90 = .5, .9
		slices.Sort(values)
		return fmt.Sprintf("%.1f/%.1f", percentile(values, p50), percentile(values, p90))
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	switch {
	case slices.Contains(resourceMetrics(), name):
		return fmt.Sprintf("%.6g", sum)
	case isCount(name):
		return fmt.Sprintf("%.0f", sum)
	default:
		return fmt.Sprintf("%.1f%%", 100*sum/float64(len(values)))
	}
}

// percentile linearly interpolates between adjacent sorted observations.
func percentile(sorted []float64, p float64) float64 {
	x := float64(len(sorted)-1) * p
	lo, hi := int(x), int(math.Ceil(x))
	return sorted[lo] + (x-float64(lo))*(sorted[hi]-sorted[lo])
}
