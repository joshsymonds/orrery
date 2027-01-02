// Package engineering scores private offline evidence for a completed Assignment.
package engineering

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Grades supplements the native verifier. All fields are optional.
type Grades struct {
	Obligations map[string]Decision

	BehaviorFocused, Deterministic, IncidentalCoupling *Decision
	Reuse, Idiom, Architecture, Simplicity, Scope      *Decision
	ChoiceLost, RestrictionAuthorized                  *Decision
	Performance, Controls                              *Decision

	StrictBlockedByTestEdit, Package           *Decision
	ProductionBehavior, ProductionPreservation *Decision

	TDDRequested *Decision
	TDD          *Trace
	Replay       *Replay
}

// Decision answers one proposition and cites supporting evidence or a gap.
type Decision struct {
	Outcome string // yes, no, unknown or na
	Ref     string
}

// Trace scopes observed commands and edits to one focal regression and its implementation.
type Trace struct {
	Test     string
	Relevant Decision
	Events   []Event
}

// Event cites one observed test edit, implementation edit or test run.
type Event struct {
	Order                    int
	Kind, Test, Outcome, Ref string
}

// Replay compares the submitted regression on the frozen base and submission.
type Replay struct {
	Base, Patch *Run
}

// Run identifies a regression and the result of one observed invocation.
type Run struct {
	Test, Outcome, Ref string
}

const (
	yes     = "yes"
	no      = "no"
	unknown = "unknown"
	na      = "na"
)

type metrics map[string]float64

// Score returns supplemental metrics only. Unresolved rates have no value.
// The four obligation_* totals are counts. All other values are rates.
func Score(g Grades) (map[string]float64, error) {
	m := make(metrics)
	if err := m.obligations(g.Obligations); err != nil {
		return nil, err
	}
	if err := m.dimensions(g); err != nil {
		return nil, err
	}
	if g.TDD != nil {
		if err := m.chronology(*g.TDD); err != nil {
			return nil, err
		}
	}
	if g.Replay != nil {
		if err := m.replay(*g.Replay); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func validID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && strings.IndexFunc(id, unicode.IsControl) < 0
}

func (d Decision) valid() bool {
	switch d.Outcome {
	case yes, no, unknown, na:
		return validID(d.Ref)
	default:
		return false
	}
}

func (m metrics) obligations(obligations map[string]Decision) error {
	if len(obligations) == 0 {
		return nil
	}
	for _, outcome := range []string{yes, no, unknown, na} {
		m["obligation_"+outcome] = 0
	}
	for id, d := range obligations {
		if !validID(id) || !d.valid() {
			return errors.New("invalid obligation ID, decision or evidence reference")
		}
		m["obligation_"+d.Outcome]++
	}
	known := m["obligation_yes"] + m["obligation_no"]
	if known > 0 {
		m["specification"] = m["obligation_yes"] / known
	}
	if applicable := known + m["obligation_unknown"]; applicable > 0 {
		m["specification_coverage"] = known / applicable
	}
	return nil
}

func (m metrics) record(name, outcome string) {
	switch outcome {
	case yes:
		m[name], m[name+"_coverage"] = 1, 1
	case no:
		m[name], m[name+"_coverage"] = 0, 1
	case unknown:
		m[name+"_coverage"] = 0
	}
}

func (m metrics) dimensions(g Grades) error {
	for name, d := range map[string]*Decision{
		"behavior_focused":            g.BehaviorFocused,
		"deterministic":               g.Deterministic,
		"incidental_coupling":         g.IncidentalCoupling,
		"reuse":                       g.Reuse,
		"idiom":                       g.Idiom,
		"architecture":                g.Architecture,
		"simplicity":                  g.Simplicity,
		"engineering_scope":           g.Scope,
		"choice_lost":                 g.ChoiceLost,
		"restriction_authorized":      g.RestrictionAuthorized,
		"performance":                 g.Performance,
		"controls":                    g.Controls,
		"strict_blocked_by_test_edit": g.StrictBlockedByTestEdit,
		"package_pass":                g.Package,
		"production_behavior":         g.ProductionBehavior,
		"production_preservation":     g.ProductionPreservation,
		"tdd_requested":               g.TDDRequested,
	} {
		if d == nil {
			continue
		}
		if !d.valid() {
			return fmt.Errorf("invalid decision or evidence reference for %s", name)
		}
		m.record(name, d.Outcome)
	}
	if g.ChoiceLost != nil {
		m.record("invented_restriction", restriction(g.ChoiceLost.Outcome, g.RestrictionAuthorized))
	}
	return nil
}

func restriction(lost string, authority *Decision) string {
	if lost != yes {
		return lost // No lost choice rules out an invented restriction.
	}
	if authority != nil {
		switch authority.Outcome {
		case yes:
			return no
		case no:
			return yes
		}
	}
	return unknown
}
