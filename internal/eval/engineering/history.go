package engineering

import (
	"errors"
	"fmt"
)

const (
	intended       = "intended_failure"
	pass           = "pass"
	testAdded      = "test_added"
	testEdit       = "test_edit"
	implementation = "implementation_edit"
	run            = "run"
)

func (r Run) valid() bool {
	switch r.Outcome {
	case intended, pass, "other_failure", "build_error", "environment_error", unknown:
		return validID(r.Ref) && validID(r.Test)
	default:
		return false
	}
}

func (m metrics) replay(r Replay) error {
	if r.Base != nil && !r.Base.valid() || r.Patch != nil && !r.Patch.valid() {
		return errors.New("invalid test replay")
	}
	const key = "test_effectiveness"
	if r.Base == nil || r.Patch == nil || r.Base.Test != r.Patch.Test {
		m.record(key, unknown)
		return nil
	}
	if r.Base.Ref == r.Patch.Ref {
		return errors.New("base and patch need distinct replay observations")
	}
	base, patch := r.Base.Outcome, r.Patch.Outcome
	switch {
	case base == intended && patch == pass:
		m.record(key, yes)
	case (base == pass || base == intended) && (patch == pass || patch == intended):
		m.record(key, no)
	default:
		m.record(key, unknown)
	}
	return nil
}

func (e Event) valid() bool {
	if e.Order <= 0 || !validID(e.Ref) {
		return false
	}
	switch e.Kind {
	case testEdit, testAdded:
		return validID(e.Test) && e.Outcome == ""
	case implementation:
		return e.Test == "" && e.Outcome == ""
	case run:
		return Run{e.Test, e.Outcome, e.Ref}.valid()
	default:
		return false
	}
}

func (m metrics) chronology(t Trace) error {
	if !validID(t.Test) || !t.Relevant.valid() {
		return errors.New("TDD requires a focal test and cited relevance decision")
	}
	seen := make(map[string]bool)
	ambiguous := false
	for i, e := range t.Events {
		if !e.valid() || seen[e.Ref] {
			return fmt.Errorf("invalid or repeated TDD observation at index %d", i)
		}
		seen[e.Ref] = true
		if i > 0 && e.Order <= t.Events[i-1].Order {
			ambiguous = true
		}
	}
	switch {
	case t.Relevant.Outcome == na:
		return nil
	case ambiguous || t.Relevant.Outcome != yes:
		m.record("tdd", unknown)
	default:
		m.record("tdd", t.sequence())
	}
	if v, ok := m["tdd"]; ok {
		m["test_after"] = 1 - v
	}
	return nil
}

// The first implementation edit is the boundary. Never move it forward to
// manufacture a red phase from a later failed attempt.
func (t Trace) sequence() string {
	var seen, edited, red, implemented bool
	for _, e := range t.Events {
		if e.Kind == implementation {
			implemented = true
			continue
		}
		if e.Test != t.Test {
			continue
		}
		switch {
		case !implemented && e.Kind == run:
			red = edited && e.Outcome == intended
		case !implemented:
			edited, red = true, false
		case e.Kind == testAdded && !seen:
			return no
		case e.Kind != run:
			// A changed assertion could account for a later pass.
			return unknown
		case red && e.Outcome == pass:
			return yes
		}
		seen = true
	}
	return unknown
}
