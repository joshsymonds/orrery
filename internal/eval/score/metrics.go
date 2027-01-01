package score

import (
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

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

// IsReviewCount distinguishes integer evidence totals from rates.
func IsReviewCount(name string) bool {
	axis := false
	for _, a := range bench.Axes {
		if base, found := strings.CutSuffix(name, "_"+a); found {
			name, axis = base, true
			break
		}
	}
	i := strings.LastIndexByte(name, '_')
	if i < 0 {
		return false
	}
	kind := name[i+1:]
	if kind != "numerator" && kind != "denominator" && kind != "unknown" {
		return false
	}
	switch name[:i] {
	case "clean_pass", "unsupported_demand", "counterfactual":
		return !axis
	case "verified_recall", "closure_recall", "precision":
		return kind != "unknown"
	case "supported_precision", "materiality", "actionability":
		return true
	default:
		return false
	}
}
