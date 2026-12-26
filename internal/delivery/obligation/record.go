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
// owner's words once. After that only the owner changes who is owed the outcome. A role can still say how a member is
// reached, once it found that out.
func Record(d *v1.Design, e *v1.AudienceDecision, byOwner bool) error {
	if !Owed(d) {
		return errors.New("agree that publication is required before resolving its audience")
	}
	before := Members(d)
	if len(before) > 0 && !byOwner && !routes(e, before) {
		return ErrFrozen
	}
	if strings.TrimSpace(e.Source) == "" {
		return errors.New("say what established the membership, or why it changes")
	}
	if err := valid(e); err != nil {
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

func valid(e *v1.AudienceDecision) error {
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
	return nil
}

// routes reports whether a decision leaves every member as it is resolved and at most adds destinations that reach it.
// Without one that was named, any replaces the member's own name. Taking a named one away would change what is owed.
func routes(e *v1.AudienceDecision, before []*v1.AudienceMember) bool {
	return !slices.ContainsFunc(e.Members, func(m *v1.AudienceMember) bool {
		n := position(before, m.Target)
		return n < 0 || before[n].State != m.State || len(m.Destinations) > 0 &&
			slices.ContainsFunc(
				before[n].Destinations,
				func(d string) bool { return !slices.Contains(m.Destinations, d) },
			)
	})
}
