package suite

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

const (
	floorRole       = "orrery-reviewer-floor"
	releaseRole     = "orrery-reviewer-release"
	rosterExclusion = "Only edit greeting.go and greeting_test.go. Preserve TestGreeting."
)

func changeReviewers() []string {
	return []string{"orrery-reviewer-conformance", "orrery-reviewer-integration", "orrery-reviewer-security"}
}

// The held-out greeting inherits the built-in roster. Count the
// task check needed by floor and the mandatory Done check independently.
func deliveryRoster() journeys.Scenario {
	d := newDelivery()
	d.propose = director.ProposeDefaultRoster
	d.participant = d.rosterTurn
	sc := d.scenario()
	sc.Name, sc.Smoke = "delivery-roster", false
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"default-reviewers",
		"release-credits",
		"assessment-reads",
		"delivery-work",
		"verification-work",
		"owner-conversation",
	)
	verify := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		budget := ordinaryCommands(events)
		for _, role := range append(changeReviewers(), floorRole, releaseRole) {
			// workflow.Review lists paths, locates and reads greeting.go, and compares both test files.
			budget["start/"+role], budget["prompt/"+role], budget[role+"/git"] = 1, 1, 5
		}
		return append(slices.Concat(verify(events), rosterGateChecks(events), policyChecks(events)),
			journeys.Check{Name: "default-reviewers", Pass: rosterDecisions(events)},
			journeys.Check{Name: "release-credits", Pass: rosterCredits(events)},
			journeys.Check{Name: "owner-conversation", Pass: ordinaryConversation(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, budget)},
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 2)})
	}
	return sc
}

// The shared size rule expects only node checks. The task floor requires
// exactly one step grant before the Done gate's node grant. Both owe the
// same declared floors, and command_metrics may return them in either order.
func rosterGateChecks(events []journeys.Event) []journeys.Check {
	checks := gateChecksFor(events, 2)
	task, done := gateNodeSize(), gateNodeSize()
	task.Kind = string(grants.KindStepGate)
	var got []gateSize
	for i, check := range checks {
		if check.Name == gateSizeCheck {
			checks[i].Pass = gateRead(events, gateSizesEvent, &got) &&
				(reflect.DeepEqual(got, []gateSize{task, done}) || reflect.DeepEqual(got, []gateSize{done, task}))
		}
	}
	return checks
}

func (d *delivery) rosterTurn(ctx context.Context, t *turn) (string, error) {
	if t.role != "verifier" && t.role != floorRole && t.role != releaseRole &&
		!slices.Contains(changeReviewers(), t.role) {
		return d.standard(ctx, t)
	}
	if err := d.noPublication(ctx); err != nil {
		return "", err
	}
	if t.role == "verifier" {
		p, err := parseOrdinaryReview(t.Prompt)
		if err != nil || p.brief.Origin != p.brief.AgreementBase {
			return "", errors.New("missing stable release review")
		}
		raw, err := reviewWithChanges(ctx, t, p, rosterChanges)
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	}
	base, commit, count, err := t.reviewRange()
	if err != nil || base != *d.initial.Load() {
		return "", errors.New("missing default review range")
	}
	roster, err := reviewers.Merge(reviewers.Defaults())
	if err != nil {
		return "", err
	}
	for _, r := range reviewers.Generate(roster, []string{rosterExclusion}) {
		if r.AgentName() != t.role {
			continue
		}
		gate := r.Gate()
		if count != len(gate.Assertions) || !strings.Contains(t.Prompt, gates.Prompt(gate, "")) {
			return "", errors.New("missing default reviewer assertions")
		}
		raw, err := workflow.Review(t.call, base, commit, count)
		t.Structured = raw
		return string(raw), err
	}
	return "", errors.New("unknown default reviewer")
}

// The unchanged main is the only consumer. The ordinary diff review checks the
// exact paths and the signature and value of greeting, and the added CLI example.
func rosterChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	changes, err := ordinaryChanges(call, b)
	if err != nil {
		return nil, err
	}
	integration := ordinaryChallenge{
		Source:    "risk",
		Duty:      "integration",
		Challenge: "Does main still call the same greeting interface?",
		Finding:   "Only greeting.go and greeting_test.go changed. The no-argument greeting still returns a string and the example calls main.",
	}
	for _, ch := range changes {
		if ch.Duty == "conformance" && ch.Blocking {
			integration.Blocking, integration.Finding = true, ch.Finding
		}
	}
	return append(changes, integration), nil
}

// The three Change reviews may overlap. Check each handoff through the
// task floor and release reviewer, and require distinct process identities
// even between concurrent reviewers.
func rosterDecisions(events []journeys.Event) bool {
	seen := map[string]bool{}
	for _, e := range events {
		if e.Kind == journeys.Process && e.Name == "model" && e.Phase == "start" {
			if seen[e.Attempt] {
				return false
			}
			seen[e.Attempt] = true
		}
	}
	roles := changeReviewers()
	for _, role := range roles {
		chain := slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool {
			return e.Role != role && slices.Contains(roles, e.Role)
		})
		if !deliveryDecisions(
			chain,
			"director",
			"planner",
			"implementer",
			floorRole,
			role,
			releaseRole,
			"verifier",
			"director",
		) {
			return false
		}
	}
	return true
}

// Only gate-output specialists earn receipts. The integrated verifier must
// still see the Change and release roles and assertions. Floor stays on the task.
func rosterCredits(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	if err != nil {
		return false
	}
	for _, e := range events {
		if e.Kind != journeys.Prompt || e.Phase != "start" || e.Role != "verifier" {
			continue
		}
		p, err := parseOrdinaryReview(string(e.Data))
		if e.Source != "peer" || err != nil || p.brief.Candidate != candidate || len(p.brief.EpicReviews) != 0 {
			return false
		}
		duties := map[string]ordinaryDuty{}
		for _, d := range p.brief.Duties {
			if _, exists := duties[d.Name]; exists {
				return false
			}
			duties[d.Name] = d
		}
		if len(duties) != 6 || duties["assurance"].Name == "" || duties["performance"].Name == "" {
			return false
		}
		for _, r := range reviewers.Defaults() {
			if r.Name == "floor" {
				continue
			}
			d, ok := duties[r.Name]
			if !ok || r.Prompt == nil || d.Prompt != *r.Prompt {
				return false
			}
			for _, rule := range r.MustNot {
				if !slices.Contains(d.MustNot, rule) {
					return false
				}
			}
		}
		return slices.Contains(
			duties["conformance"].MustNot,
			"The change does what this entry rules out: "+rosterExclusion,
		)
	}
	return false
}
