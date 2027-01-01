// Package calibration fits and audits binary judge decisions offline.
package calibration

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/joshsymonds/vada/internal/eval/score"
)

type report struct {
	Policy      policy
	Groups      []group
	Comparisons []comparison
}

type group struct {
	Model, Criterion, Version string
	Thresholds                *score.Thresholds
	Validation                string
	Diagnostics               []string
	Calibration, Holdout      summary
	DevelopmentRows           int
}

// Run validates all JSON Lines before fitting and writes a single JSON report.
// Insufficient evidence produces a manual group and is not an input error.
func Run(in io.Reader, out io.Writer) error {
	return DefaultBudget().Run(in, out)
}

// Run reports the chosen limits and applies them to fitting and holdout alike.
func (b Budget) Run(in io.Reader, out io.Writer) error {
	if b.MinClustersPerDecision < 1 || !(b.MaxFalseAcceptRate >= 0 && b.MaxFalseAcceptRate <= 1) ||
		!(b.MaxFalseRejectRate >= 0 && b.MaxFalseRejectRate <= 1) {
		return errors.New("expected positive cluster minimum and error rates in [0,1]")
	}
	if in == nil || out == nil {
		return errors.New("missing calibration input or output")
	}
	rows, err := read(in)
	if err != nil {
		return err
	}
	result := b.analyzeRows(rows)
	encoded, err := json.Marshal(result, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode calibration report: %w", err)
	}
	encoded = append(encoded, '\n')
	n, err := out.Write(encoded)
	if err != nil {
		return fmt.Errorf("write calibration report: %w", err)
	}
	if n != len(encoded) {
		return io.ErrShortWrite
	}
	return nil
}

// Keep rows in case order for stable ID lists, cost sums and paired reports.
type partition struct {
	calibration, holdout []Row
	development          int
}

func splitGroup(rows []Row) (partition, []Row) {
	first := rows[0]
	var p partition
	for i, r := range rows {
		if r.Criterion != first.Criterion || r.Version != first.Version || r.Model != first.Model {
			return p, rows[i:]
		}
		switch r.Split {
		case calibration:
			p.calibration = append(p.calibration, r)
		case holdout:
			p.holdout = append(p.holdout, r)
		case development:
			p.development++
		}
	}
	return p, nil
}

func (b Budget) analyzeRows(rows []Row) report {
	slices.SortFunc(rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.Criterion, b.Criterion), cmp.Compare(a.Version, b.Version),
			cmp.Compare(a.Model, b.Model), cmp.Compare(a.ID, b.ID))
	})
	result := report{Policy: policy{Budget: b, GridStep: 1.0 / grid}}
	var partitions []partition
	for len(rows) > 0 {
		p, rest := splitGroup(rows)
		g := b.evaluate(rows[0], p)
		rows = rest
		// All earlier models for this proposition are adjacent.
		for i, a := range slices.Backward(result.Groups) {
			if a.Criterion != g.Criterion || a.Version != g.Version {
				break
			}
			result.Comparisons = append(result.Comparisons, compare(a, g, partitions[i], p))
		}
		result.Groups = append(result.Groups, g)
		partitions = append(partitions, p)
	}
	return result
}

func (b Budget) evaluate(first Row, p partition) group {
	t, gaps := b.fit(p.calibration)
	g := group{
		Model: first.Model, Criterion: first.Criterion, Version: first.Version, Thresholds: t, Diagnostics: gaps,
		Calibration: summarize(p.calibration, t), Holdout: summarize(p.holdout, t), DevelopmentRows: p.development,
	}
	if t == nil {
		g.Validation = "manual"
		return g
	}
	g.Validation = "within_budget"
	g.check("yes", g.Holdout.Yes, b.MinClustersPerDecision, b.MaxFalseAcceptRate)
	g.check("no", g.Holdout.No, b.MinClustersPerDecision, b.MaxFalseRejectRate)
	return g
}

func (g *group) check(name string, s side, minimum int, limit float64) {
	if s.Clusters < minimum {
		g.Diagnostics = append(g.Diagnostics, "holdout "+name+": insufficient clusters")
		if g.Validation == "within_budget" {
			g.Validation = "insufficient"
		}
	}
	if s.overBudget(limit) {
		g.Diagnostics = append(g.Diagnostics, "holdout "+name+": error budget exceeded")
		g.Validation = "over_budget"
	}
}
