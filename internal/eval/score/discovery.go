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

func discovery(evidence, findings []bench.Finding, grades Grades) (map[string]float64, error) {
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
	issues := make(map[string]Verdict)
	unresolved := 0
	for _, verdict := range reports {
		if verdict.Outcome == outcomeUnresolved {
			unresolved++
			continue
		}
		if prev, ok := issues[verdict.ID]; ok && prev != verdict {
			return nil, errors.New("conflicting verdicts for canonical issue")
		}
		issues[verdict.ID] = verdict
	}
	metrics := map[string]float64{
		"duplicates": float64(len(findings) - len(issues) - unresolved),
		"unresolved": float64(unresolved),
	}
	for _, a := range bench.Axes {
		index.count(issues, a).rates(metrics, "_"+a)
	}
	total := index.count(issues, "")
	total.rates(metrics, "")
	metrics["novel"] = total.novel
	metrics["false_positives"] = total.invalid
	metrics["omissions"] = total.known - total.matched
	if grades.Clean && unresolved == 0 && total.novel == 0 {
		metrics["clean_pass"] = 1
		if total.invalid > 0 {
			metrics["clean_pass"] = 0
		}
	}
	return metrics, nil
}

func (k key) resolveReports(findings []bench.Finding, grades Grades) (map[reportKey]Verdict, error) {
	seen := make(map[string]bool)
	reports := make(map[reportKey]Verdict)
	for _, finding := range findings {
		if strings.TrimSpace(finding.ID) == "" || seen[finding.ID] {
			return nil, errors.New("missing or repeated response finding ID")
		}
		seen[finding.ID] = true
		verdict, err := k.resolve(grades.Findings[finding.ID], grades.Thresholds)
		if err != nil {
			return nil, err
		}
		report := identity(finding)
		if prev, ok := reports[report]; ok && prev.Outcome != outcomeUnresolved {
			if verdict.Outcome != outcomeUnresolved && verdict != prev {
				return nil, errors.New("conflicting verdicts for identical reports")
			}
			continue
		}
		reports[report] = verdict
	}
	for id := range grades.Findings {
		if !seen[id] {
			return nil, errors.New("grade for unknown response finding")
		}
	}
	return reports, nil
}

type counts struct {
	known, matched, novel, invalid float64
}

// An empty axis selects all issues, so overall rates use pooled counts.
func (k key) count(issues map[string]Verdict, axis string) counts {
	var total counts
	for _, a := range k.known {
		if axis == "" || a == axis {
			total.known++
		}
	}
	for _, verdict := range issues {
		if axis != "" && verdict.Axis != axis {
			continue
		}
		switch verdict.Outcome {
		case outcomeMatch:
			total.matched++
		case outcomeNovel:
			total.novel++
		case outcomeInvalid:
			total.invalid++
		}
	}
	return total
}

func (c counts) rates(metrics map[string]float64, suffix string) {
	if c.known > 0 {
		metrics["recall"+suffix] = c.matched / c.known
	}
	valid := c.matched + c.novel
	if valid+c.invalid > 0 {
		metrics["precision"+suffix] = valid / (valid + c.invalid)
	}
}
