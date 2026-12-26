// Package assurance holds the rules by which a Shipper's plan and its judgements of evidence stand on a Release. A plan
// explains the route and can change. What it established cannot: every plan and every assessment stays on the Release.
// Nothing here grants authority or starts work.
package assurance

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The standings of a claim. One that nobody assessed is Unknown.
const (
	Met     = "met"
	Failed  = "failed"
	Unknown = "unknown"
)

const ownerActor = "owner"

// ErrRefused is wrapped by every refusal to record a plan or an assessment.
var ErrRefused = errors.New("not recorded")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// Claim is one criterion with what is established about it.
type Claim struct {
	*v1.ReleaseClaim

	Standing string
	// Latest is the last assessment, or nil.
	Latest *v1.ReleaseAssessment
	// Contrary are earlier assessments with another standing.
	Contrary []*v1.ReleaseAssessment
	// Carried is set for a claim that failed once and that the plan in force left out.
	Carried bool
}

// Current returns the plan in force, or nil.
func Current(r *v1.Release) *v1.ReleasePlan {
	if all := r.GetPlans(); len(all) > 0 {
		return all[len(all)-1]
	}
	return nil
}

// Step returns a step of the plan in force, or nil.
func Step(r *v1.Release, id string) *v1.PlanStep {
	for _, step := range Current(r).GetSteps() {
		if step.Id == id {
			return step
		}
	}
	return nil
}

// Claims returns the claims of the plan in force and every earlier one that ever failed. A later success answers a
// failure and does not remove it.
func Claims(r *v1.Release) []Claim {
	var out []Claim
	current := Current(r).GetClaims()
	for _, c := range current {
		out = append(out, judged(r, c))
	}
	for _, plan := range r.GetPlans() {
		for _, c := range plan.Claims {
			if slices.ContainsFunc(out, func(o Claim) bool { return o.Id == c.Id }) {
				continue
			}
			if !slices.ContainsFunc(r.GetAssessments(), func(a *v1.ReleaseAssessment) bool {
				return a.Claim == c.Id && a.Standing == Failed
			}) {
				continue
			}
			old := judged(r, c)
			old.Carried = true
			out = append(out, old)
		}
	}
	return out
}

func judged(r *v1.Release, c *v1.ReleaseClaim) Claim {
	out := Claim{ReleaseClaim: c, Standing: Unknown}
	for _, a := range slices.Backward(r.GetAssessments()) {
		switch {
		case a.Claim != c.Id:
		case out.Latest == nil:
			out.Latest, out.Standing = a, a.Standing
		case a.Standing != out.Standing:
			out.Contrary = append(out.Contrary, a)
		}
	}
	slices.Reverse(out.Contrary)
	return out
}

// failure returns the last failure of a claim that nothing met since, or nil. Calling it unknown later answers nothing.
func failure(r *v1.Release, id string) *v1.ReleaseAssessment {
	for _, a := range slices.Backward(r.GetAssessments()) {
		if a.Claim != id || a.Standing == Unknown {
			continue
		}
		if a.Standing == Failed {
			return a
		}
		return nil
	}
	return nil
}

// Standing summarizes the claims of a Release: Failed if one failed, Unknown if one is not established, and Met
// otherwise. It is empty for a Release without claims, which needs no more than its receipts.
func Standing(r *v1.Release) string {
	out := ""
	for _, c := range Claims(r) {
		switch {
		case c.Standing == Failed || out == Failed:
			out = Failed
		case c.Standing == Unknown || out == Unknown:
			out = Unknown
		default:
			out = Met
		}
	}
	return out
}

// Outstanding names the claims that are not met, each with its standing.
func Outstanding(r *v1.Release) []string {
	var out []string
	for _, c := range Claims(r) {
		if c.Standing != Met {
			out = append(out, c.Id+" "+c.Standing)
		}
	}
	return out
}

// Awaited names the claims that hold back a write to a resource when no step is named. See AwaitedBy.
func Awaited(r *v1.Release, resource string) []string {
	return AwaitedBy(r, resource, "")
}

// AwaitedBy names the claims that hold back a write to a resource. The write belongs to the step that carries it out,
// and that step's requirements hold it. Without a named step, the step is the first on the resource in the plan's
// order that is not yet confirmed. A resource that a later plan leaves out keeps the requirements of its last step,
// because the publisher may still reach it.
func AwaitedBy(r *v1.Release, resource, step string) []string {
	ids, found := requiredBy(r, resource, step)
	if !found {
		if step == "" {
			return nil
		}
		return []string{"step " + step + " is not in the plan"}
	}
	var out []string
	for _, id := range ids {
		if standing := judged(r, &v1.ReleaseClaim{Id: id}).Standing; standing != Met {
			out = append(out, id+" "+standing)
		}
	}
	return out
}

// requiredBy returns the claims that the named step requires, or for an unnamed step, those of the first step on the
// resource that is not yet confirmed. found is false when no step of the latest plan that names the resource exists.
func requiredBy(r *v1.Release, resource, step string) (ids []string, found bool) {
	if step != "" {
		for _, plan := range slices.Backward(r.GetPlans()) {
			for _, s := range plan.Steps {
				if s.Id == step && slices.Contains(s.Resources, resource) {
					return s.Requires, true
				}
			}
		}
		return nil, false
	}
	if confirmed(r, resource) {
		return nil, true
	}
	for _, plan := range slices.Backward(r.GetPlans()) {
		for _, s := range plan.Steps {
			if slices.Contains(s.Resources, resource) {
				return s.Requires, true
			}
		}
	}
	return nil, false
}

// confirmed reports whether the last publication of a resource is confirmed and not undone.
func confirmed(r *v1.Release, resource string) bool {
	for _, e := range slices.Backward(r.GetAttempts()) {
		if e.Destination == resource {
			return e.Confirmed && !e.Rollback
		}
	}
	return false
}

// Plan puts a new plan in force. Receipts, assessments and earlier plans stay as they are.
func Plan(r *v1.Release, given *v1.ReleasePlan, actor, op string, now time.Time) error {
	plan := proto.CloneOf(given)
	plan.Id, plan.Actor, plan.Recorded = op, actor, now.UnixMilli()
	plan.Outcome, _ = capture.Prose(strings.TrimSpace(plan.Outcome))
	plan.Reason, _ = capture.Prose(strings.TrimSpace(plan.Reason))
	if plan.Outcome == "" {
		return refuse("say what outcome is owed")
	}
	if len(r.Plans) > 0 && plan.Reason == "" {
		return refuse("say why the plan changed")
	}
	if err := checkClaims(r, plan); err != nil {
		return err
	}
	if err := checkSteps(r, plan); err != nil {
		return err
	}
	r.Plans = append(r.Plans, plan)
	return nil
}

func checkClaims(r *v1.Release, plan *v1.ReleasePlan) error {
	seen := map[string]bool{}
	for _, c := range plan.Claims {
		c.Expected, _ = capture.Prose(strings.TrimSpace(c.Expected))
		if c.Id == "" || c.Expected == "" || seen[c.Id] {
			return refuse("give each claim its own id and what is to be observed")
		}
		seen[c.Id] = true
		if old := recorded(r, c.Id); old != nil && old.Expected != c.Expected {
			return refuse("claim %s was recorded as %q; give a changed criterion its own id", c.Id, old.Expected)
		}
	}
	return nil
}

func checkSteps(r *v1.Release, plan *v1.ReleasePlan) error {
	seen := map[string]bool{}
	for _, step := range plan.Steps {
		step.Action, _ = capture.Prose(strings.TrimSpace(step.Action))
		if step.Id == "" || step.Action == "" || seen[step.Id] {
			return refuse("give each step its own id and its action")
		}
		seen[step.Id] = true
		for _, id := range step.Requires {
			if recorded(r, id) == nil &&
				!slices.ContainsFunc(plan.Claims, func(c *v1.ReleaseClaim) bool { return c.Id == id }) {
				return refuse("step %s requires %q, which is no claim of this Release", step.Id, id)
			}
		}
	}
	return nil
}

func recorded(r *v1.Release, id string) *v1.ReleaseClaim {
	for _, plan := range r.GetPlans() {
		for _, c := range plan.Claims {
			if c.Id == id {
				return c
			}
		}
	}
	return nil
}

// Assess records a judgement of one claim. The model judges whether the evidence answers the question. The evidence
// itself must be an observed execution or the owner's report, and a failure is answered only by evidence newer than
// what the failure cited. seen holds the observations that the actor can read, to date that cited evidence.
func Assess(
	r *v1.Release,
	given *v1.ReleaseAssessment,
	cited, seen []*v1.Observation,
	actor, op string,
	now time.Time,
) error {
	a := proto.CloneOf(given)
	a.Id, a.Actor, a.Recorded = op, actor, now.UnixMilli()
	a.Explanation, _ = capture.Prose(strings.TrimSpace(a.Explanation))
	if recorded(r, a.Claim) == nil {
		return refuse("%q is no claim of this Release; record it in a plan first", a.Claim)
	}
	if a.Explanation == "" {
		return refuse("explain what the evidence shows and what it leaves open")
	}
	switch a.Standing {
	case Unknown:
	case Failed:
		if len(cited) == 0 {
			return refuse("cite the observation of the failure, or record the claim as %s", Unknown)
		}
	case Met:
		if !slices.ContainsFunc(cited, observed) {
			return refuse("cite a captured result or the owner's report; without one the claim is %s", Unknown)
		}
		if old := failure(r, a.Claim); old != nil &&
			!slices.ContainsFunc(cited, func(o *v1.Observation) bool { return observed(o) && follows(o, old, seen) }) {
			return refuse("claim %s failed; cite evidence observed since then", a.Claim)
		}
	default:
		return refuse("give the standing %s, %s or %s", Met, Failed, Unknown)
	}
	r.Assessments = append(r.Assessments, a)
	return nil
}

// observed reports whether an Observation establishes a fact by itself. A role's own account does not.
func observed(o *v1.Observation) bool {
	return o.Actor == ownerActor || o.ExitCode != nil && o.GetExitCode() != capture.NoExit
}

// follows reports whether an Observation is newer than the evidence that a failure cited. When that evidence is not
// readable, the failure's own record time is the bound.
func follows(o *v1.Observation, failure *v1.ReleaseAssessment, seen []*v1.Observation) bool {
	bound, cited := int64(0), false
	for _, c := range seen {
		if slices.Contains(failure.Observations, c.Id) {
			bound, cited = max(bound, c.UnixMillis), true
		}
	}
	if !cited {
		bound = failure.Recorded
		return o.UnixMillis >= bound && !slices.Contains(failure.Observations, o.Id)
	}
	return o.UnixMillis > bound && !slices.Contains(failure.Observations, o.Id)
}

// Inherit gives a new Release of the same software the plans and the failures of an earlier one. A claim met there
// was met on another revision or on a Release that was undone, so it counts again only once somebody assesses it.
// A failure stands until newer evidence answers it.
func Inherit(to, from *v1.Release) {
	if from == nil || len(to.Plans)+len(to.Assessments) > 0 {
		return
	}
	copied := proto.CloneOf(from)
	to.Plans = copied.Plans
	to.Assessments = slices.DeleteFunc(copied.Assessments, func(a *v1.ReleaseAssessment) bool {
		return a.Standing != Failed
	})
}
