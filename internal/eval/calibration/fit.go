package calibration

import (
	"cmp"
	"slices"

	"github.com/joshsymonds/vada/internal/eval/score"
)

const (
	minClusters  = 20
	maxErrorRate = 0.05
	grid         = 100
	midpoint     = grid / 2
)

// Budget limits empirical errors separately for yes and no decisions.
type Budget struct {
	MaxFalseAcceptRate, MaxFalseRejectRate float64
	MinClustersPerDecision                 int
}

type policy struct {
	Budget
	GridStep float64
}

// DefaultBudget is an exploratory starting point. Freeze a budget before grading.
func DefaultBudget() Budget {
	return Budget{
		MaxFalseAcceptRate:     maxErrorRate,
		MaxFalseRejectRate:     maxErrorRate,
		MinClustersPerDecision: minClusters,
	}
}

// Each cluster counts once per side, and any error makes it a wrong cluster.
type evidence struct {
	Decisions, Wrong, Clusters, WrongClusters int
}

func (e *evidence) add(seen map[string]bool, r Row, yes bool) {
	wrong, found := seen[r.Cluster]
	if !found {
		e.Clusters++
	}
	if *r.Label != yes {
		e.Wrong++
		if !wrong {
			e.WrongClusters++
		}
		wrong = true
	}
	seen[r.Cluster] = wrong
	e.Decisions++
}

func (e *evidence) overBudget(limit float64) bool {
	return float64(e.Wrong) > limit*float64(e.Decisions) ||
		float64(e.WrongClusters) > limit*float64(e.Clusters)
}

func (b Budget) fit(rows []Row) (*score.Thresholds, []string) {
	known := make([]Row, 0, len(rows))
	for _, r := range rows {
		if r.Label != nil && r.Probability != nil {
			known = append(known, r)
		}
	}
	slices.SortFunc(known, func(a, b Row) int { return cmp.Compare(*a.Probability, *b.Probability) })
	low, noGap := b.cutoff(known, false, b.MaxFalseRejectRate)
	slices.Reverse(known)
	high, yesGap := b.cutoff(known, true, b.MaxFalseAcceptRate)
	var gaps []string
	if noGap != "" {
		gaps = append(gaps, "calibration no: "+noGap)
	}
	if yesGap != "" {
		gaps = append(gaps, "calibration yes: "+yesGap)
	}
	if len(gaps) > 0 {
		return nil, gaps
	}
	return &score.Thresholds{Reject: low, Accept: high}, nil
}

// Scan from the extreme towards 0.5. Only move a bound for strictly
// greater coverage. An initially infeasible prefix can become feasible.
func (b Budget) cutoff(rows []Row, yes bool, limit float64) (float64, string) {
	seen := make(map[string]bool)
	var e evidence
	var best float64
	var covered int
	for i := range midpoint {
		step := i
		if yes {
			step = grid - i
		}
		// The scorer requires a positive Reject.
		if step == 0 {
			continue
		}
		bound := float64(step) / grid
		for len(rows) > 0 {
			p := *rows[0].Probability
			if (yes && p < bound) || (!yes && p > bound) {
				break
			}
			e.add(seen, rows[0], yes)
			rows = rows[1:]
		}
		if e.Decisions > covered && e.Clusters >= b.MinClustersPerDecision && !e.overBudget(limit) {
			best, covered = bound, e.Decisions
		}
	}
	if covered > 0 {
		return best, ""
	}
	if e.Clusters < b.MinClustersPerDecision {
		return 0, "insufficient clusters"
	}
	return 0, "no cutoff within error budget"
}
