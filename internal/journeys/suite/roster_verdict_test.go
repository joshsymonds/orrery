package suite

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

func TestDeliveryRosterReleaseCredits(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-roster", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("select delivery-roster: %v", err)
	}
	var brief ordinaryBrief
	if err := json.Unmarshal([]byte(ordinaryTestBrief), &brief); err != nil {
		t.Fatal(err)
	}
	brief.Duties = append(brief.Duties, ordinaryDuty{Name: "integration"})
	for i := range brief.Duties {
		d := &brief.Duties[i]
		for _, r := range reviewers.Defaults() {
			if d.Name == r.Name {
				d.Prompt = *r.Prompt
				d.MustNot = slices.Clone(r.MustNot)
			}
		}
	}
	brief.Duties[0].MustNot = append(brief.Duties[0].MustNot,
		"The change does what this entry rules out: Only edit greeting.go and greeting_test.go. Preserve TestGreeting.")
	passes := func(b ordinaryBrief) bool {
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		prompt := ordinaryTestPrompt(t, string(raw), ordinaryObligations()...)
		events := []journeys.Event{
			{Source: "peer", Kind: journeys.Prompt, Name: "turn", Role: "verifier", Attempt: "check", Phase: "start",
				Data: []byte(strings.ReplaceAll(prompt, `"tip"`, `"`+wakeCandidate+`"`))},
			wakeReview("check", wakeCandidate, "obs"),
		}
		return slices.ContainsFunc(cases[0].Verdict(events), func(c journeys.Check) bool {
			return c.Name == "release-credits" && c.Pass
		})
	}
	if !passes(brief) {
		t.Fatal("rejected the default release duties")
	}
	for name, edit := range map[string]func(*ordinaryBrief){
		"missing integration":            func(b *ordinaryBrief) { b.Duties = b.Duties[:5] },
		"duplicate security":             func(b *ordinaryBrief) { b.Duties = append(b.Duties, b.Duties[2]) },
		"wrong release role":             func(b *ordinaryBrief) { b.Duties[4].Prompt = b.Duties[2].Prompt },
		"lost exclusion":                 func(b *ordinaryBrief) { b.Duties[0].MustNot = b.Duties[0].MustNot[:2] },
		"missing integration obligation": func(b *ordinaryBrief) { b.Duties[5].MustNot = nil },
		"unearned receipt":               func(b *ordinaryBrief) { b.EpicReviews = []specialistReceipt{{Name: "integration", Verdict: "holds"}} },
	} {
		other := brief
		other.Duties = slices.Clone(brief.Duties)
		edit(&other)
		if passes(other) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryRosterStarts(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-roster", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("select delivery-roster: %v", err)
	}
	var events []journeys.Event
	for _, role := range []string{"director", "planner", "implementer", "orrery-reviewer-floor", "orrery-reviewer-security",
		"orrery-reviewer-integration", "orrery-reviewer-conformance", "orrery-reviewer-release", "verifier", "director"} {
		e := journeys.Event{
			Source:  "peer",
			Kind:    journeys.Process,
			Name:    "model",
			Phase:   "start",
			Role:    role,
			Attempt: role,
		}
		if role != "director" || len(events) == 0 {
			events = append(events, e)
		}
		e.Kind, e.Name, e.ID = journeys.Prompt, "turn", role+"-turn"
		if role == "director" && len(events) > 1 {
			e.ID = "judgment"
		}
		events = append(events, e)
		e.Phase, e.Outcome, e.Cause, e.ID = "end", "ok", e.ID, ""
		events = append(events, e)
	}
	passes := func(trace []journeys.Event) bool {
		return slices.ContainsFunc(cases[0].Verdict(trace), func(c journeys.Check) bool {
			return c.Name == "default-reviewers" && c.Pass
		})
	}
	if !passes(events) {
		t.Fatal("rejected default reviewer starts")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"substituted floor":         func(e []journeys.Event) { e[9].Role = "orrery-reviewer-release" },
		"reused writer":             func(e []journeys.Event) { e[9].Attempt = e[6].Attempt },
		"unstarted security review": func(e []journeys.Event) { e[12].Name = "other" },
		"failed integration":        func(e []journeys.Event) { e[17].Outcome = "failed" },
		"misdirected conformance":   func(e []journeys.Event) { e[20].Cause = e[17].Cause },
		"unstarted release":         func(e []journeys.Event) { e[21].Name = "other" },
	} {
		other := slices.Clone(events)
		edit(other)
		if passes(other) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryRosterGateSizes(t *testing.T) {
	t.Parallel()
	sc := deliveryRoster()
	passes := func(sizes ...gateSize) bool {
		events := []journeys.Event{gateEvent(t, gateSizesEvent, sizes)}
		return slices.ContainsFunc(sc.Verdict(events), func(c journeys.Check) bool {
			return c.Name == gateSizeCheck && c.Pass
		})
	}
	task, done := gateNodeSize(), gateNodeSize()
	task.Kind = string(grants.KindStepGate)
	if !passes(task, done) || !passes(done, task) {
		t.Fatal("expected one task gate and one Done gate")
	}
	if passes(done) || passes(task, task) || passes(done, done) || passes(task, done, task) {
		t.Fatal("accepted a missing, repeated or substituted gate")
	}
	for _, edit := range []func(*gateSize){
		func(s *gateSize) { s.Granted = false },
		func(s *gateSize) { s.Ruled = true },
		func(s *gateSize) { s.Cores = nil },
		func(s *gateSize) { s.Memory = new(gateNodeMemory - 1) },
	} {
		a, b := task, done
		edit(&a)
		edit(&b)
		if passes(a, done) || passes(task, b) {
			t.Error("accepted a gate without the required grant and sizing")
		}
	}
}
