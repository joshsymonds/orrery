// Package obligation says what one Design owes its audience: whether publication is owed at all, to whom, and what has
// reached them. It derives everything from the Design's own record. It grants nothing, and it never decides that the
// Design is fulfilled.
package obligation

import (
	"cmp"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	// Accepted is the target of a Change that is commissioned only through acceptance.
	Accepted = "Accepted"

	unstated       = v1.Publication_PUBLICATION_UNSPECIFIED
	publish        = v1.Publication_PUBLICATION_REQUIRED
	acceptanceOnly = v1.Publication_PUBLICATION_ACCEPTANCE_ONLY

	required = v1.AudienceState_AUDIENCE_STATE_REQUIRED
	deferred = v1.AudienceState_AUDIENCE_STATE_DEFERRED
	excluded = v1.AudienceState_AUDIENCE_STATE_EXCLUDED

	pending = "pending"

	// Unresolved says that nobody has established who the owner's words mean.
	Unresolved = "the audience is not resolved"
)

// Publishes reports whether a Change's accepted work is owed to an audience. The Design's stated decision governs.
// Without one, an explicit target does, and otherwise an artifact means that there is something to install, and the
// resource of a guarded operation that there is something to change.
func Publishes(a *v1.AgreeRequest, m *v1.Commission) bool {
	switch a.GetPublication() {
	case publish:
		return true
	case acceptanceOnly:
		return false
	case unstated:
	}
	return m.GetTarget() != Accepted && (m.GetTarget() != "" || a.GetArtifact() != "" ||
		slices.ContainsFunc(a.GetDestinations(), Guarded))
}

// Owed reports whether the Design states that publication is owed.
func Owed(d *v1.Design) bool { return agreement(d).GetPublication() == publish }

// Decision is the publication decision in force. A Design that states none owes publication when any of its current
// Changes does, or its first one would by default.
func Decision(d *v1.Design) v1.Publication {
	a := agreement(d)
	if a == nil || a.Publication != unstated {
		return a.GetPublication()
	}
	current := changes(d)
	if len(current) == 0 && Publishes(a, nil) ||
		slices.ContainsFunc(current, func(c *v1.Change) bool { return Publishes(a, c.Commission) }) {
		return publish
	}
	return acceptanceOnly
}

func agreement(d *v1.Design) *v1.AgreeRequest {
	if n := len(d.GetAgreements()); n > 0 {
		return d.Agreements[n-1]
	}
	return nil
}

// changes are the Changes that the agreement in force commissions.
func changes(d *v1.Design) []*v1.Change {
	var out []*v1.Change
	for _, c := range d.GetChanges() {
		if c.Generation == d.Generation {
			out = append(out, c)
		}
	}
	return out
}

// Decisions are the audience decisions in force, oldest first. They outlive an amendment that keeps the audience. One
// that names another audience, or ends publication, asks for a new resolution.
func Decisions(d *v1.Design) []*v1.AudienceDecision {
	if !Owed(d) {
		return nil
	}
	since, words := d.Generation, agreement(d).Audience
	for n, a := range slices.Backward(d.Agreements) {
		if a.Publication != publish || a.Audience != words {
			break
		}
		since = int64(n) + 1
	}
	var out []*v1.AudienceDecision
	for _, e := range d.Audience {
		if e.Generation >= since {
			out = append(out, e)
		}
	}
	return out
}

// Members is the resolved audience with every later decision applied, in the order in which members were named.
func Members(d *v1.Design) []*v1.AudienceMember {
	var out []*v1.AudienceMember
	decisions := Decisions(d)
	if len(decisions) == 0 {
		return nil
	}
	size := len(decisions[0].Members)
	positions := make(map[string]int, size)
	out = slices.Grow(out, size)
	for _, e := range decisions {
		for _, m := range e.Members {
			if n, ok := positions[m.Target]; ok {
				out[n] = amended(out[n], m)
			} else {
				positions[m.Target] = len(out)
				out = append(out, m)
			}
		}
	}
	return out
}

func position(all []*v1.AudienceMember, target string) int {
	return slices.IndexFunc(all, func(m *v1.AudienceMember) bool { return m.Target == target })
}

// amended keeps how a member is reached unless the decision says it again.
func amended(before, m *v1.AudienceMember) *v1.AudienceMember {
	if len(m.Destinations) > 0 {
		return m
	}
	return &v1.AudienceMember{
		Target: m.Target, State: m.State, Reason: m.Reason, Offline: m.Offline, Destinations: before.Destinations,
	}
}

// Destinations are the publication destinations that reach a member.
func Destinations(m *v1.AudienceMember) []string {
	if len(m.GetDestinations()) > 0 {
		return m.Destinations
	}
	return []string{m.GetTarget()}
}

// Guarded reports whether a destination names the resource of a guarded operation, such as "service:api", and no file.
func Guarded(destination string) bool {
	kind, id, found := strings.Cut(destination, ":")
	return found && id != "" && kind != "" && !strings.ContainsAny(kind, "/ \t\n")
}

// RequiredDestinations indexes the routes needed by at least one member.
// A nil index means the audience is unresolved and imposes no restriction.
func RequiredDestinations(members []*v1.AudienceMember) map[string]bool {
	if len(members) == 0 {
		return nil
	}
	routes := make(map[string]bool)
	for _, m := range members {
		if m.State == required {
			for _, dest := range Destinations(m) {
				routes[dest] = true
			}
		}
	}
	return routes
}

// Targets lists the routes owed by a Candidate in first mention order.
// An excluded member can name a route before a required member shares it.
func Targets(d *v1.Design, candidate string) []string {
	members := Members(d)
	needed := RequiredDestinations(members)
	work, _ := owing(d, nil)
	var out []string
	for _, m := range members {
		for _, dest := range Destinations(m) {
			if !needed[dest] {
				continue
			}
			delete(needed, dest)
			if meant(d, work, candidate, dest) {
				out = append(out, dest)
			}
		}
	}
	return out
}

// Needs reports whether the Design wants a publication attempted at a destination. Until an audience is resolved, only
// its grants limit where it publishes.
func Needs(d *v1.Design, destination string) bool {
	members := Members(d)
	return len(members) == 0 || slices.ContainsFunc(members, func(m *v1.AudienceMember) bool {
		return m.State == required && slices.Contains(Destinations(m), destination)
	})
}

// Of derives what the Design owes and what has been established.
func Of(d *v1.Design) *v1.DesignScope { return of(d, nil) }

// Outstanding says what keeps publication from being established, leaving out the Changes that somebody accounted for
// otherwise. Leaving out all of them establishes nothing.
func Outstanding(d *v1.Design, omitted ...string) []string { return of(d, omitted).Outstanding }

func of(d *v1.Design, omitted []string) *v1.DesignScope {
	a := agreement(d)
	out := &v1.DesignScope{
		Design:      a.GetDesignId(),
		Publication: Decision(d),
		Stated:      a.GetPublication() != unstated,
		Audience:    a.GetAudience(),
	}
	if out.Publication != publish {
		return out
	}
	// An owner's change is not an observation unless it says so.
	for _, e := range Decisions(d) {
		out.Decisions = append(out.Decisions, e.Id)
		out.Observed = max(out.Observed, e.Observed)
	}
	members := Members(d)
	out.Resolved = len(members) > 0
	if !out.Resolved {
		members = authorized(d)
	}
	work, unfinished := owing(d, omitted)
	out.Outstanding = unfinished
	if len(members) == 0 || !out.Resolved && out.Audience != "" {
		out.Outstanding = append(out.Outstanding, Unresolved)
	}
	for _, m := range members {
		next := member(d, m, work)
		out.Members = append(out.Members, next)
		if m.State == excluded {
			continue
		}
		out.Health = Worse(out.Health, next.Health)
		if !next.Confirmed {
			out.Outstanding = append(out.Outstanding, Lacks(next))
		}
	}
	out.Released = len(out.Outstanding) == 0
	return out
}

// authorized stands in for an audience that nobody described: older agreements and exact requests name their
// destinations, and a grant can add one.
func authorized(d *v1.Design) []*v1.AudienceMember {
	var out []*v1.AudienceMember
	add := func(all []string) {
		for _, one := range all {
			if one != "" && position(out, one) < 0 {
				out = append(out, &v1.AudienceMember{Target: one, State: required})
			}
		}
	}
	add(agreement(d).Destinations)
	for _, g := range d.Grants {
		if !g.Grant.Revoke {
			add(g.Grant.Destinations)
		}
	}
	return out
}

// owing lists the accepted Candidates that the audience must have, and the Changes that have none yet.
func owing(d *v1.Design, omitted []string) (work, unfinished []string) {
	for _, c := range changes(d) {
		if !Publishes(agreement(d), c.Commission) || slices.Contains(omitted, c.Commission.GetId()) {
			continue
		}
		if !accepted(d, c.Candidate) {
			unfinished = append(unfinished, "Change "+c.Commission.GetId()+" has no accepted work")
		} else if !slices.Contains(work, c.Candidate) {
			work = append(work, c.Candidate)
		}
	}
	if len(work) == 0 && len(unfinished) == 0 {
		unfinished = append(unfinished, "no work is accepted")
	}
	return work, unfinished
}

func accepted(d *v1.Design, id string) bool {
	for _, k := range d.Candidates {
		if id == "" || k.Submission.GetId() != id {
			continue
		}
		for _, r := range slices.Backward(d.Reviews) {
			if r.Candidate == id && r.Generation == k.Generation {
				return r.Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED
			}
		}
	}
	return false
}

func member(d *v1.Design, m *v1.AudienceMember, work []string) *v1.ScopeMember {
	out := &v1.ScopeMember{Member: m}
	for _, id := range work {
		for _, destination := range Destinations(m) {
			if !meant(d, work, id, destination) {
				continue
			}
			e := Holds(d, id, destination)
			if e == nil {
				if !slices.Contains(out.Awaits, id) {
					out.Awaits = append(out.Awaits, id)
				}
				continue
			}
			out.Health = Worse(out.Health, e.Health)
		}
	}
	out.Confirmed = len(work) > 0 && len(out.Awaits) == 0
	return out
}

// Owes reports whether the audience must have a Candidate's work at a destination.
func Owes(d *v1.Design, candidate, destination string) bool {
	work, _ := owing(d, nil)
	return Needs(d, destination) && meant(d, work, candidate, destination)
}

// meant reports whether a Candidate's work belongs at a destination. One that was submitted for some destinations only
// owes nothing elsewhere, as long as other work covers that place. A place that no work names lacks all of it.
func meant(d *v1.Design, work []string, id, destination string) bool {
	covers := func(id string) bool {
		n := slices.IndexFunc(d.Candidates, func(k *v1.Candidate) bool { return k.Submission.GetId() == id })
		if n < 0 {
			return false
		}
		named := d.Candidates[n].Submission.GetDestinations()
		return len(named) == 0 || slices.Contains(named, destination)
	}
	return covers(id) || !slices.ContainsFunc(work, covers)
}

// Holds returns the effect by which a destination has a Candidate's work, over every Release of it, or nil. A rollback
// takes it away again, and an attempt without a known result establishes nothing.
func Holds(d *v1.Design, candidate, destination string) *v1.Effect {
	var last *v1.Effect
	for _, r := range d.Releases {
		if r.Candidate != candidate {
			continue
		}
		for _, e := range r.Attempts {
			if e.Destination == destination {
				last = e
			}
		}
	}
	if last.GetConfirmed() && !last.Rollback {
		return last
	}
	return nil
}

// Lacks says why an owed member does not have the accepted work.
func Lacks(m *v1.ScopeMember) string {
	text := m.Member.Target
	switch {
	case m.Member.State == deferred:
		text += " is deferred: " + m.Member.Reason
	case m.Member.Offline:
		text += " was offline and does not have the accepted work"
	default:
		text += " does not have the accepted work"
	}
	return text
}

// Worse returns the outcome that says more against the result. An observation counts for more than none.
func Worse(a, b string) string {
	order := []string{"", "healthy", pending, "unknown", "failed"}
	return order[cmp.Or(max(slices.Index(order, a), slices.Index(order, b)), 0)]
}

// Delegated selects the briefing for this Release. A combination carries a
// summary only. Dispatch always reads the grants of the individual Designs.
func Delegated(d *v1.Design, project *v1.ShippingInstruction) bool {
	return Mandate(d, project) != nil || len(d.Sources) > 0 && agreement(d).GetDelegateDelivery()
}

// Mandate gives an explicit decision on this generation precedence over the
// project default, even after withdrawal. Dispatch also checks its clock.
func Mandate(d *v1.Design, project *v1.ShippingInstruction) *v1.ShippingInstruction {
	if !Owed(d) || !agreement(d).AuthorizeWork {
		return nil
	}
	for n, i := range slices.Backward(d.Instructions) {
		if i.Mandate && !i.Repository && i.Generation == d.Generation && i.Design == agreement(d).GetDesignId() {
			if slices.ContainsFunc(
				d.Instructions[n+1:],
				func(later *v1.ShippingInstruction) bool { return later.Withdraw == i.Id },
			) {
				return nil
			}
			return i
		}
	}
	return project
}
