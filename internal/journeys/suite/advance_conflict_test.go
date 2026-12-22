package suite

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Main extracts a constant on the same line the writer is fixing.
func extractedGreeting(value string) string {
	return strings.Replace(project.Fixed, `return "hello"`, "return defaultGreeting", 1) +
		"\nconst defaultGreeting = \"" + value + "\"\n"
}

func upstreamConflict(restart bool) journeys.Scenario {
	u := upstreamDelivery(neighborChange{workflow.GreetingFile, extractedGreeting("before")})
	sc := u.withHistory()
	sc.Name = upstreamCase + "-conflict"
	if restart {
		return withAdvanceRestart(sc, u.rt, batchCut)
	}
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

func upstreamResolved(events []journeys.Event) bool {
	const name = "upstream-resolved"
	i := jointOne(events, jointNamed(name))
	candidate := movedHead(events, upstreamCandidate)
	return i >= 0 && events[i].Role == "integrator" && events[i].Attempt != "" &&
		candidate != "" && movedHead(events, name) == candidate
}

func (u *upstream) conflicting() bool { return u.neighbor.file == workflow.GreetingFile }

func (u *upstream) resolvedChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	return u.checkContribution(call, b, b.Candidate, extractedGreeting("hello"))
}

// Resolve only an actual three-way conflict in the integrator's assigned checkout.
// Git stage 2 must hold the upstream refactor and stage 3 the writer's retained fix.
func (u *upstream) resolveUpstream(t *turn) ([]byte, error) {
	m := fanoutMergeMessage.FindStringSubmatch(t.Prompt)
	dir := fanoutMergeWorktree.FindStringSubmatch(t.Prompt)
	if !u.conflicting() || !fanoutSchema(t, "Task integrator return") || m == nil || m[2] != "T1" || dir == nil {
		return nil, errors.New("unexpected upstream integration")
	}
	git := func(args ...string) (string, error) { return fanoutGit(t, append([]string{"-C", dir[1]}, args...)...) }
	const file = workflow.GreetingFile
	for _, stage := range []struct{ prefix, want string }{
		{":1:", u.files[file]}, {":2:", u.neighbor.content}, {":3:", project.Fixed},
	} {
		got, err := git("show", stage.prefix+file)
		if err != nil || got != strings.TrimSpace(stage.want) {
			return nil, errors.New("unexpected merge input " + stage.prefix + file)
		}
	}
	resolved := extractedGreeting("hello")
	if _, err := t.call([]byte(resolved), "tee", "--", filepath.Join(dir[1], file)); err != nil {
		return nil, err
	}
	if _, err := git("add", "--", file); err != nil {
		return nil, err
	}
	if _, err := git("commit", "--quiet", "--message", m[1]); err != nil {
		return nil, err
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	got, err := git("show", "HEAD:"+file)
	if err != nil || got != strings.TrimSpace(resolved) {
		return nil, errors.New("merge lost a contribution")
	}
	moveFact(t, "upstream-resolved", head)
	return json.Marshal(
		map[string]string{
			"status":      "done",
			"explanation": "greeting.go keeps main's extracted constant and the writer's corrected value.",
		},
	)
}
