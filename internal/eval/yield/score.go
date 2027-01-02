// Package yield scores adjudicated specialist reviews against a shared offline issue pool.
package yield

import (
	"cmp"
	"fmt"
	"slices"
)

// Study covers one frozen scenario and split. Clean is a case-wide decision.
type Study struct {
	Issues  []Issue
	Reviews []Review
	Clean   string
}

// Issue is one independently validated reference, canonical across all specialties.
type Issue struct {
	ID, Axis, Material, Evidence string
	Historical                   bool
}

// Review is the sole answer for a profile and assigned specialty.
type Review struct {
	ID, Profile, Axis, SummaryDemand string
	SummaryEvidence                  string // Required for a yes or no summary decision.
	WallMS                           int64
	RoutedUSD                        *float64
	Findings                         []Finding
}

// Finding records independent decisions on one submission. Only supported findings link to issues.
type Finding struct {
	ID, Issue, Supported, Material, Actionable, Demand, Evidence string
	DuplicateOf                                                  string // Canonical unsupported finding ID in this review.
}

// Row reports submission counts, distinct assigned-axis recoveries and costs.
// Nil means undefined or unknown. See docs/eval-yield.md for denominators.
type Row struct {
	ID, Profile, Axis, Clean, SummaryDemand string

	Submitted, Supported, Unsupported, Unresolved            int
	Duplicates, OtherAxis                                    int
	Actionable, UnknownActionable, Material, UnknownMaterial int
	Demands, UnknownDemand                                   int
	Precision, Actionability                                 *float64
	CleanRestraint                                           *bool

	Hits, Issues, UniqueHits                        int
	MaterialHits, MaterialIssues                    int
	UnknownMaterialHits, UnknownMaterialIssues      int
	LeaveOneOutHits, LeaveOneOutIssues              int
	PooledRecall, MaterialRecall, LeaveOneOutRecall *float64

	WallMS                                                   int64
	RoutedUSD, WallMSPerMaterialHit, RoutedUSDPerMaterialHit *float64
}

// Score validates the whole study before returning rows sorted by review ID.
func Score(s Study) ([]Row, error) {
	p, err := newPool(s)
	if err != nil {
		return nil, err
	}
	rows, err := p.collect(s.Reviews)
	if err != nil {
		return nil, err
	}
	for i, issue := range s.Issues {
		ref := p[issue.ID]
		if !issue.Historical && len(ref.contributors) == 0 {
			return nil, fmt.Errorf("issue %d: no historical or supported evidence", i+1)
		}
		for j := range rows {
			if rows[j].Axis == issue.Axis {
				rows[j].count(ref)
			}
		}
	}
	for i := range rows {
		rows[i].finish(s.Clean)
	}
	slices.SortFunc(rows, func(a, b Row) int { return cmp.Compare(a.ID, b.ID) })
	return rows, nil
}

func (r *Row) demand(d string) {
	switch d {
	case yes:
		r.Demands++
	case unknown:
		r.UnknownDemand++
	}
}

func (r *Row) observe(f Finding) {
	switch f.Supported {
	case yes:
		r.Supported++
	case no:
		r.Unsupported++
	case unknown:
		r.Unresolved++
	}
	switch f.Actionable {
	case yes:
		r.Actionable++
	case unknown:
		r.UnknownActionable++
	}
	switch f.Material {
	case yes:
		r.Material++
	case unknown:
		r.UnknownMaterial++
	}
	r.demand(f.Demand)
}

func (r *Row) count(ref *reference) {
	r.Issues++
	hit := ref.hits[r.ID]
	if hit {
		r.Hits++
		if len(ref.hits) == 1 {
			r.UniqueHits++
		}
	}
	switch ref.Material {
	case yes:
		r.MaterialIssues++
		if hit {
			r.MaterialHits++
		}
	case unknown:
		r.UnknownMaterialIssues++
		if hit {
			r.UnknownMaterialHits++
		}
	}
	// Withdraw even a missed issue if only this profile's other specialties found it.
	if !ref.Historical && len(ref.contributors) == 1 && ref.contributors[r.Profile] {
		return
	}
	r.LeaveOneOutIssues++
	if hit {
		r.LeaveOneOutHits++
	}
}

func (r *Row) finish(clean string) {
	r.Clean = clean
	if clean == yes {
		switch {
		case r.Unsupported > 0 || r.Demands > 0:
			r.CleanRestraint = new(false)
		case r.Unresolved == 0 && r.UnknownDemand == 0:
			r.CleanRestraint = new(true)
		}
	}
	r.Actionability = ratio(r.Actionable, r.Submitted-r.UnknownActionable)
	r.PooledRecall = ratio(r.Hits, r.Issues)
	r.MaterialRecall = ratio(r.MaterialHits, r.MaterialIssues)
	r.LeaveOneOutRecall = ratio(r.LeaveOneOutHits, r.LeaveOneOutIssues)
	if r.MaterialHits > 0 {
		r.WallMSPerMaterialHit = new(float64(r.WallMS) / float64(r.MaterialHits))
		if r.RoutedUSD != nil {
			r.RoutedUSDPerMaterialHit = new(*r.RoutedUSD / float64(r.MaterialHits))
		}
	}
}

func ratio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	return new(float64(n) / float64(d))
}
