package obligation

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ErrFrozen refuses a second resolution of an audience without the owner.
var ErrFrozen = errors.New("the audience is resolved and its membership is frozen")

// Record appends a decision about the audience. byOwner says that the owner made or instructed it. A role resolves the
// owner's words once. After that only the owner changes who is owed the outcome.
func Record(d *v1.Design, e *v1.AudienceDecision, byOwner bool) error {
	if !Owed(d) {
		return errors.New("agree that publication is required before resolving its audience")
	}
	before := Members(d)
	if len(before) > 0 && !byOwner {
		return ErrFrozen
	}
	if strings.TrimSpace(e.Source) == "" {
		return errors.New("say what established the membership, or why it changes")
	}
	if err := valid(e, before); err != nil {
		return err
	}
	if e.Observed == 0 && len(before) == 0 {
		e.Observed = e.Recorded
	}
	if e.Observed > e.Recorded {
		return errors.New("the membership cannot be observed in the future")
	}
	d.Audience = append(d.Audience, e)
	if !slices.ContainsFunc(Members(d), func(m *v1.AudienceMember) bool { return m.State != excluded }) {
		d.Audience = d.Audience[:len(d.Audience)-1]
		return errors.New("that leaves nobody to publish to; have the owner agree an acceptance-only Design instead")
	}
	return nil
}

func valid(e *v1.AudienceDecision, before []*v1.AudienceMember) error {
	if len(e.Members) == 0 {
		return errors.New("name the members of the audience")
	}
	for n, m := range e.Members {
		if m.Target == "" || position(e.Members[:n], m.Target) >= 0 {
			return errors.New("name each member once")
		}
		if m.State != required && m.State != deferred && m.State != excluded {
			return fmt.Errorf("say whether %s is required, deferred or excluded", m.Target)
		}
		if m.State != required && strings.TrimSpace(m.Reason) == "" {
			return fmt.Errorf("say why %s is not required now", m.Target)
		}
		if slices.Contains(m.Destinations, "") {
			return fmt.Errorf("name the destinations of %s", m.Target)
		}
	}
	return apart(e.Members, before)
}

// apart refuses two members that share a destination, because an exclusion could not say then what it stops.
func apart(named, before []*v1.AudienceMember) error {
	var all []*v1.AudienceMember
	for _, m := range before {
		if position(named, m.Target) < 0 {
			all = append(all, m)
		}
	}
	for _, m := range named {
		if n := position(before, m.Target); n >= 0 {
			m = amended(before[n], m)
		}
		all = append(all, m)
	}
	reached := map[string]string{}
	for _, m := range all {
		for _, destination := range Destinations(m) {
			if other := reached[destination]; other != "" {
				return fmt.Errorf("%s and %s share the destination %s", other, m.Target, destination)
			}
			reached[destination] = m.Target
		}
	}
	return nil
}
