package score

import (
	"errors"
	"strings"
)

// Observation records one blind decision. Nil Value means unknown.
type Observation struct {
	Value    *bool
	Evidence string
}

func (o *Observation) validate() error {
	if o != nil && o.Value != nil && strings.TrimSpace(o.Evidence) == "" {
		return errors.New("review decision requires evidence")
	}
	return nil
}

func (o *Observation) value() *bool {
	if o == nil {
		return nil
	}
	return o.Value
}

type report struct {
	Verdict
	material, actionable, mandatory, unsupported, support *bool
}

func (k key) adjudicate(j Judgment, thresholds *Thresholds) (report, error) {
	v, err := k.resolve(j, thresholds)
	if err != nil {
		return report{}, err
	}
	for _, o := range []*Observation{j.Material, j.Actionable, j.Mandatory, j.Unsupported} {
		if validationErr := o.validate(); validationErr != nil {
			return report{}, validationErr
		}
	}
	r := report{
		Verdict: v, material: j.Material.value(), actionable: j.Actionable.value(),
		mandatory: j.Mandatory.value(), unsupported: j.Unsupported.value(),
	}
	switch v.Outcome {
	case outcomeMatch, outcomeUnresolved:
		r.support = j.Supported
	case outcomeNovel:
		r.support = new(true)
	case outcomeInvalid:
		r.support = new(false)
	}
	return r, nil
}

// An ungraded copy contributes no vote. Independent grades cannot establish
// identity, and contradictory grades must be settled before counting.
func (r report) merge(other report) (report, error) {
	if r.Outcome == outcomeUnresolved {
		r.Verdict = other.Verdict
	}
	if other.Outcome != outcomeUnresolved && r.Verdict != other.Verdict {
		return report{}, errors.New("conflicting verdicts for duplicate reports")
	}
	for _, field := range []struct {
		target **bool
		value  *bool
	}{
		{&r.material, other.material}, {&r.actionable, other.actionable}, {&r.support, other.support},
		{&r.mandatory, other.mandatory}, {&r.unsupported, other.unsupported},
	} {
		if field.value == nil {
			continue
		}
		if prev := *field.target; prev != nil && *prev != *field.value {
			return report{}, errors.New("conflicting Review decisions for duplicate reports")
		}
		*field.target = field.value
	}
	return r, nil
}

// Assess the proposed obligation in each distinct wording before pooling
// canonical issues. One proven demand establishes the case even with gaps.
func demand(reports map[reportKey]report) *bool {
	result := new(false)
	for _, r := range reports {
		switch {
		case r.mandatory != nil && !*r.mandatory:
		case r.mandatory == nil || r.unsupported == nil:
			result = nil
		case *r.unsupported:
			return new(true)
		}
	}
	return result
}
