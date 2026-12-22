package suite

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Main extracts a constant on the same line the writer is fixing.
func extractedGreeting(value string) string {
	return strings.Replace(project.Fixed, `return "hello"`, "return defaultGreeting", 1) +
		"\nconst defaultGreeting = \"" + value + "\"\n"
}

func upstreamConflict() journeys.Scenario {
	u := upstreamDelivery(neighborChange{workflow.GreetingFile, extractedGreeting("before")})
	sc := u.withHistory()
	sc.Name = upstreamCase + "-conflict"
	return sc
}

func TestAdvanceResolution(t *testing.T) {
	t.Parallel()
	events := upstreamTrace()
	if upstreamResolved(events) {
		t.Fatal("clean merge credited with resolving a conflict")
	}
	e := wakeFact("upstream-resolved", movedHead(events, upstreamCandidate))
	e.Role, e.Attempt = "integrator", "resolver"
	events = append(events, e)
	if !upstreamResolved(events) {
		t.Fatal("resolution of reviewed commit rejected")
	}
	if upstreamResolved(append(events, e)) {
		t.Fatal("duplicate resolution credited")
	}
	for _, bad := range []journeys.Event{
		{Role: "implementer", Attempt: e.Attempt, Data: e.Data},
		{Role: e.Role, Data: e.Data},
		{Role: e.Role, Attempt: e.Attempt, Data: []byte(movedHead(events, upstreamWritten))},
	} {
		bad.Name, bad.Source, bad.Outcome, bad.Kind = e.Name, e.Source, e.Outcome, e.Kind
		events[len(events)-1] = bad
		if upstreamResolved(events) {
			t.Error("misattributed resolution credited")
		}
	}
}

func upstreamResolved(events []journeys.Event) bool { return false }
