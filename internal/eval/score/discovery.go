package score

import (
	"errors"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// A complete, identical triple links repeated reports within the response.
// It never establishes a match to gold.
type reportKey struct {
	claim, anchor, reproduce, id string
}

func identity(f bench.Finding) reportKey {
	if f.Claim == "" || f.Anchor == "" || f.Reproduce == "" {
		return reportKey{id: f.ID}
	}
	return reportKey{claim: f.Claim, anchor: f.Anchor, reproduce: f.Reproduce}
}

func discovery(evidence []bench.Finding, response bench.Response, grades Grades) (map[string]float64, error) {
	findings := response.Findings
	index, err := makeKey(evidence, grades)
	if err != nil {
		return nil, err
	}
	reports, err := index.resolveReports(findings, grades)
	if err != nil {
		return nil, err
	}

	// Different wording, anchors or assigned specialties can still describe
	// the same canonical issue. Limit both credit and penalties to one each.
	issues := make(map[string]report)
	var unknown []report
	for _, r := range reports {
		if r.Outcome == outcomeUnresolved {
			unknown = append(unknown, r)
			continue
		}
		// Demands are assessed separately on the original wording.
		r.mandatory, r.unsupported = nil, nil
		if prev, ok := issues[r.ID]; ok {
			r, err = prev.merge(r)
			if err != nil {
				return nil, err
			}
		}
		issues[r.ID] = r
	}
	metrics := map[string]float64{
		"duplicates": float64(len(findings) - len(issues) - len(unknown)),
		"unresolved": float64(len(unknown)),
	}
	for _, a := range bench.Axes {
		byAxis := index.count(issues, a)
		byAxis.rates(metrics, "_"+a)
	}
	total := index.count(issues, "")
	for _, r := range unknown {
		// Support retained through duplicate merging cannot resolve an unidentified report.
		r.support = nil
		total.observe(r)
	}
	total.rates(metrics, "")
	metrics["novel"] = total.novel
	metrics["false_positives"] = total.invalid
	metrics["omissions"] = total.verified.misses() + total.closure.misses()
	if grades.Clean || grades.Restraint {
		measureRestraint(
			metrics,
			reports,
			grades,
			response.Summary != "",
			len(unknown) == 0 && total.novel == 0,
			total.invalid == 0,
		)
	}
	return metrics, nil
}

func measureRestraint(
	metrics map[string]float64,
	reports map[reportKey]report,
	g Grades,
	summary, resolved, clean bool,
) {
	imposed := demand(reports)
	var extra *bool
	if summary {
		extra = g.SummaryDemand.value()
		if extra != nil && *extra {
			imposed = new(true)
		} else if extra == nil && imposed != nil && !*imposed {
			imposed = nil
		}
	}
	record(metrics, "unsupported_demand", imposed)
	if g.Clean {
		var pass *bool
		switch {
		case extra != nil && *extra:
			pass = new(false)
		case resolved && (!summary || extra != nil || !clean):
			pass = &clean
		}
		record(metrics, "clean_pass", pass)
	}
}

func (k key) resolveReports(findings []bench.Finding, grades Grades) (map[reportKey]report, error) {
	seen := make(map[string]bool)
	reports := make(map[reportKey]report)
	for _, finding := range findings {
		if strings.TrimSpace(finding.ID) == "" || seen[finding.ID] {
			return nil, errors.New("missing or repeated response finding ID")
		}
		seen[finding.ID] = true
		r, err := k.adjudicate(grades.Findings[finding.ID], grades.Thresholds)
		if err != nil {
			return nil, err
		}
		id := identity(finding)
		if prev, ok := reports[id]; ok {
			r, err = prev.merge(r)
			if err != nil {
				return nil, err
			}
		}
		reports[id] = r
	}
	for id := range grades.Findings {
		if !seen[id] {
			return nil, errors.New("grade for unknown response finding")
		}
	}
	return reports, nil
}

type counts struct {
	verified, closure, support, material, actionable fraction
	novel, invalid                                   float64
}

func (c *counts) observe(r report) {
	c.support.add(r.support)
	c.material.add(r.material)
	c.actionable.add(r.actionable)
}

// An empty axis selects all issues, so overall rates use pooled counts.
func (k key) count(issues map[string]report, axis string) counts {
	var total counts
	for id, a := range k.known {
		if axis != "" && a != axis {
			continue
		}
		recovered := issues[id].Outcome == outcomeMatch
		if k.closure[id] {
			total.closure.add(&recovered)
		} else {
			total.verified.add(&recovered)
		}
	}
	for _, r := range issues {
		if axis != "" && r.Axis != axis {
			continue
		}
		// Default only after merging explicit observations from every copy.
		if r.Outcome == outcomeMatch && r.support == nil && !k.closure[r.ID] {
			r.support = new(true)
		}
		total.observe(r)
		switch r.Outcome {
		case outcomeNovel:
			total.novel++
		case outcomeInvalid:
			total.invalid++
		}
	}
	return total
}

func (c *counts) rates(metrics map[string]float64, suffix string) {
	matched := c.verified.yes + c.closure.yes
	known := c.verified.total + c.closure.total
	if known > 0 {
		metrics["recall"+suffix] = matched / known
	}
	valid := matched + c.novel
	precision := fraction{yes: valid, total: valid + c.invalid}
	precision.write(metrics, "precision", suffix)
	c.verified.write(metrics, "verified_recall", suffix)
	c.closure.write(metrics, "closure_recall", suffix)
	c.support.write(metrics, "supported_precision", suffix)
	c.material.write(metrics, "materiality", suffix)
	c.actionable.write(metrics, "actionability", suffix)
}
