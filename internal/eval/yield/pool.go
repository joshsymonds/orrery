package yield

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const (
	yes     = "yes"
	no      = "no"
	unknown = "unknown"
)

func decision(s string) bool {
	return s == yes || s == no || s == unknown
}

func validID(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

type reference struct {
	Issue
	contributors map[string]bool // Profiles across all specialties.
	hits         map[string]bool // Reviews assigned to the issue's axis.
}

type pool map[string]*reference

func newPool(s Study) (pool, error) {
	if !decision(s.Clean) {
		return nil, errors.New("invalid clean decision")
	}
	if s.Clean == yes && len(s.Issues) != 0 {
		return nil, errors.New("clean case contains validated issues")
	}
	p := make(pool, len(s.Issues))
	for i, issue := range s.Issues {
		if !validID(issue.ID) || p[issue.ID] != nil {
			return nil, fmt.Errorf("issue %d: invalid or duplicate ID", i+1)
		}
		if !slices.Contains(bench.Axes, issue.Axis) || !decision(issue.Material) ||
			strings.TrimSpace(issue.Evidence) == "" {
			return nil, fmt.Errorf("issue %d: invalid axis, materiality or evidence", i+1)
		}
		p[issue.ID] = &reference{Issue: issue, contributors: make(map[string]bool), hits: make(map[string]bool)}
	}
	return p, nil
}

func (p pool) collect(reviews []Review) ([]Row, error) {
	type assignment struct{ profile, axis string }
	ids := make(map[string]bool)
	seen := make(map[assignment]bool)
	rows := make([]Row, len(reviews))
	for i, r := range reviews {
		if !validID(r.ID) || ids[r.ID] {
			return nil, fmt.Errorf("review %d: invalid or duplicate ID", i+1)
		}
		ids[r.ID] = true
		key := assignment{r.Profile, r.Axis}
		if !validID(r.Profile) || !slices.Contains(bench.Axes, r.Axis) || seen[key] {
			return nil, fmt.Errorf("review %d: invalid or repeated profile and axis", i+1)
		}
		seen[key] = true
		if !r.validSummary() {
			return nil, fmt.Errorf("review %d: invalid summary demand or missing evidence", i+1)
		}
		cost := r.RoutedUSD
		if r.WallMS < 0 || cost != nil && (*cost < 0 || math.IsNaN(*cost) || math.IsInf(*cost, 0)) {
			return nil, fmt.Errorf("review %d: invalid time or cost", i+1)
		}
		row := Row{ID: r.ID, Profile: r.Profile, Axis: r.Axis, SummaryDemand: r.SummaryDemand, WallMS: r.WallMS}
		if cost != nil {
			row.RoutedUSD = new(*cost)
		}
		if err := p.findings(&row, r.Findings); err != nil {
			return nil, fmt.Errorf("review %d: %w", i+1, err)
		}
		rows[i] = row
	}
	return rows, nil
}

func (r Review) validSummary() bool {
	return decision(r.SummaryDemand) && (r.SummaryDemand == unknown || strings.TrimSpace(r.SummaryEvidence) != "")
}

func (p pool) validateFindings(findings []Finding) error {
	// Index every ID before checking links so a copy can precede its canonical report.
	canonicalUnsupported := make(map[string]bool, len(findings))
	for i, f := range findings {
		if _, exists := canonicalUnsupported[f.ID]; !validID(f.ID) || exists {
			return fmt.Errorf("finding %d: invalid or duplicate ID", i+1)
		}
		if err := f.validate(p[f.Issue]); err != nil {
			return fmt.Errorf("finding %d: %w", i+1, err)
		}
		canonicalUnsupported[f.ID] = f.Supported == no && f.DuplicateOf == ""
	}
	for i, f := range findings {
		if f.DuplicateOf != "" && (f.Supported != no || !canonicalUnsupported[f.DuplicateOf]) {
			return fmt.Errorf("finding %d: duplicate must link directly to an unsupported original", i+1)
		}
	}
	return nil
}

func (p pool) findings(row *Row, findings []Finding) error {
	if err := p.validateFindings(findings); err != nil {
		return err
	}
	seen := make(map[string]bool)
	row.Submitted = len(findings)
	row.demand(row.SummaryDemand)
	for _, f := range findings {
		row.observe(f)
		if f.DuplicateOf != "" {
			row.Duplicates++
		}
		ref := p[f.Issue]
		if ref == nil {
			continue
		}
		if ref.Axis != row.Axis {
			row.OtherAxis++
		}
		if seen[f.Issue] {
			row.Duplicates++
			continue
		}
		seen[f.Issue] = true
		ref.contributors[row.Profile] = true
		if ref.Axis == row.Axis {
			ref.hits[row.ID] = true
		}
	}
	row.Precision = ratio(len(seen), row.Supported+row.Unsupported-row.Duplicates)
	return nil
}

func (f Finding) validate(ref *reference) error {
	if !decision(f.Supported) || !decision(f.Material) || !decision(f.Actionable) || !decision(f.Demand) ||
		strings.TrimSpace(f.Evidence) == "" {
		return errors.New("invalid decision or missing evidence")
	}
	if f.Supported == yes {
		if ref == nil || ref.Material != f.Material {
			return errors.New("missing issue or inconsistent materiality")
		}
	} else if f.Issue != "" {
		return errors.New("only supported findings may name an issue")
	}
	return nil
}
