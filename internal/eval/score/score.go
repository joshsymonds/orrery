// Package score reduces private, offline judgments to numeric trial metrics.
// It never runs an oracle or sends a response to a judge.
package score

import (
	"errors"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Grades is supplied by the evaluator, never by the candidate. Nil grades
// represent missing observations, including checks that could not run.
type Grades struct {
	// Discovery. Aliases maps alternate evidence IDs directly to canonical IDs.
	Aliases        map[string]string
	Clean          bool
	Restraint      bool // Also evaluate unsupported demands on this non-clean case.
	Counterfactual *Counterfactual
	SummaryDemand  *Observation // Any unsupported mandatory requirement in the worker summaries.
	Thresholds     *Thresholds
	Findings       map[string]Judgment // keyed by blinded response finding ID

	// Engineering. Checks are independent of the three [0,1] rubric grades.
	Behavior, Preservation        *bool
	Maintainability, Scope, Tests *float64
}

// Thresholds must be frozen on calibration data before scoring probabilities.
type Thresholds struct {
	Reject, Accept float64
}

// Judgment contains per-evidence probabilities and optional blind overrides.
// A nil probability means the comparison is missing.
type Judgment struct {
	Probabilities          map[string]*float64
	Supported              *bool // Independent confirmation of the report, required for probability matches.
	Astra, Manual          *Verdict
	Material, Actionable   *Observation
	Mandatory, Unsupported *Observation // Force and lack of authority for the same proposed obligation.
}

const (
	outcomeMatch      = "match"
	outcomeNovel      = "novel"
	outcomeInvalid    = "invalid"
	outcomeUnresolved = "unresolved"
)

// Verdict identifies a known match or an independently adjudicated issue.
// See docs/eval-review.md for the ID namespaces and required fields.
type Verdict struct {
	Outcome string // match, novel, invalid, unresolved
	ID      string
	Axis    string
}

// Score scores one complete answer. Missing rate denominators are omitted.
func Score(item bench.Case, response bench.Response, grades Grades) (map[string]float64, error) {
	switch item.Input.Kind {
	case "discovery":
		return reviewScore(item, response, grades)
	case "engineering":
		if grades.Clean || grades.Restraint || grades.Counterfactual != nil || grades.SummaryDemand != nil ||
			grades.Thresholds != nil ||
			len(grades.Aliases) != 0 ||
			len(grades.Findings) != 0 {
			return nil, errors.New("discovery grades on engineering case")
		}
		return engineering(grades)
	default:
		return nil, errors.New("unknown case kind")
	}
}

func inRange(v float64) bool { return 0 <= v && v <= 1 }

func engineering(grades Grades) (map[string]float64, error) {
	metrics := make(map[string]float64)
	for key, pass := range map[string]*bool{"behavior": grades.Behavior, "preservation": grades.Preservation} {
		if pass != nil {
			metrics[key] = 0
			if *pass {
				metrics[key] = 1
			}
		}
	}
	if grades.Behavior != nil && grades.Preservation != nil {
		metrics["success"] = metrics["behavior"] * metrics["preservation"]
	}
	for key, grade := range map[string]*float64{
		"maintainability": grades.Maintainability,
		"scope":           grades.Scope,
		"tests":           grades.Tests,
	} {
		if grade != nil {
			if !inRange(*grade) {
				return nil, errors.New("invalid rubric grade")
			}
			metrics[key] = *grade
		}
	}
	return metrics, nil
}

func reviewScore(item bench.Case, response bench.Response, grades Grades) (map[string]float64, error) {
	if grades.Behavior != nil || grades.Preservation != nil ||
		grades.Maintainability != nil || grades.Scope != nil || grades.Tests != nil {
		return nil, errors.New("engineering grades on discovery case")
	}
	if err := grades.Counterfactual.validate(); err != nil {
		return nil, err
	}
	if err := grades.SummaryDemand.validate(); err != nil {
		return nil, err
	}
	if grades.SummaryDemand != nil && (response.Summary == "" || !grades.Clean && !grades.Restraint) {
		return nil, errors.New("summary demand requires a recorded summary and a restraint opportunity")
	}
	return discovery(item.Gold.Evidence, response, grades)
}
