package score

import "github.com/joshsymonds/vada/internal/eval/bench"

type fraction struct {
	yes, total, unknown float64
}

func (f *fraction) add(decision *bool) {
	if decision == nil {
		f.unknown++
		return
	}
	f.total++
	if *decision {
		f.yes++
	}
}

func (f *fraction) misses() float64 { return f.total - f.yes }

func (f *fraction) write(metrics map[string]float64, name, suffix string) {
	if f.total > 0 {
		metrics[name+suffix] = f.yes / f.total
		metrics[name+"_numerator"+suffix] = f.yes
		metrics[name+"_denominator"+suffix] = f.total
	}
	if f.unknown > 0 {
		metrics[name+"_unknown"+suffix] = f.unknown
	}
}

func record(metrics map[string]float64, name string, decision *bool) {
	var f fraction
	f.add(decision)
	f.write(metrics, name, "")
}

// ReviewCounts lists the additional integer metrics for report validation
// and summation. Rates retain the ordinary [0,1] checks.
func ReviewCounts() []string {
	var names []string
	add := func(name, suffix string, unknown bool) {
		names = append(names, name+"_numerator"+suffix, name+"_denominator"+suffix)
		if unknown {
			names = append(names, name+"_unknown"+suffix)
		}
	}
	for _, name := range []string{"clean_pass", "unsupported_demand", "counterfactual"} {
		add(name, "", true)
	}
	for _, a := range append([]string{""}, bench.Axes...) {
		suffix := a
		if a != "" {
			suffix = "_" + a
		}
		for _, name := range []string{"verified_recall", "closure_recall", "precision"} {
			add(name, suffix, false)
		}
		for _, name := range []string{"supported_precision", "materiality", "actionability"} {
			add(name, suffix, true)
		}
	}
	return names
}
