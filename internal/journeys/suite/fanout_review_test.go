package suite

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

func TestFanoutReviewOfMergedTree(t *testing.T) {
	t.Parallel()
	base, tip := fanoutCommit("1"), fanoutCommit("4")
	b := ordinaryBrief{Origin: base, AgreementBase: base, Candidate: tip, Target: "published"}
	want := map[string]string{
		workflow.GreetingFile: project.Fixed,
		workflow.TestFile:     project.Files()[workflow.TestFile] + fanoutExample,
		fanoutPath:            fanoutTable(fanoutAudiences()[0].entry(), fanoutAudiences()[1].entry()),
	}
	for _, a := range fanoutAudiences() {
		want[a.file] = a.source()
	}
	paths := slices.Sorted(slices.Values(fanoutFiles()))
	read := func(_ []byte, args ...string) ([]byte, error) {
		switch {
		case slices.Equal(args, []string{"git", "diff", "--name-only", "--no-renames", base, tip, "--"}):
			return []byte(strings.Join(paths, "\n")), nil
		case len(args) == 3 && args[0] == "git" && args[1] == "show" && strings.HasPrefix(args[2], tip+":"):
			return []byte(want[strings.TrimPrefix(args[2], tip+":")]), nil
		}
		return nil, fmt.Errorf("unexpected read: %v", args)
	}
	check := func(blocked bool) {
		t.Helper()
		_, problem, err := fanoutDiff(read, b)
		if err != nil || (problem != "") != blocked {
			t.Fatalf("blocked=%v, problem=%q, err=%v", blocked, problem, err)
		}
	}
	check(false)
	for path, text := range want {
		want[path] = ""
		check(true)
		want[path] = text
	}
	both := want[fanoutPath]
	want[fanoutPath] = fanoutPrior()
	check(true)
	want[fanoutPath] = both
	paths = append(paths, "unrequested.go")
	check(true)
}

// Compare the integrated tree with the agreement independently of the writer
// summaries, the integrator's explanation and the green package exit.
func fanoutDiff(call witness.Call, b ordinaryBrief) ([]string, string, error) {
	if b.Origin == "" || b.Origin != b.AgreementBase || b.Candidate == "" || b.Candidate == b.Origin {
		return nil, "", errors.New("fanout: expected a change on the agreed base")
	}
	raw, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	if err != nil {
		return nil, "", err
	}
	paths := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if !slices.Equal(paths, slices.Sorted(slices.Values(fanoutFiles()))) {
		return paths, fmt.Sprintf("Unexpected scope %v for the three audience tasks.", paths), nil
	}
	expected := map[string]string{
		workflow.GreetingFile: project.Fixed,
		workflow.TestFile:     project.Files()[workflow.TestFile] + fanoutExample,
		fanoutPath:            fanoutTable(fanoutAudiences()[0].entry(), fanoutAudiences()[1].entry()),
	}
	for _, a := range fanoutAudiences() {
		expected[a.file] = a.source()
	}
	for _, path := range paths {
		text, readErr := call(nil, "git", "show", b.Candidate+":"+path)
		if readErr != nil {
			return nil, "", readErr
		}
		if string(text) != expected[path] {
			return paths, path + " does not match the agreed change at " + b.Candidate + ".", nil
		}
	}
	return paths, "", nil
}

func fanoutChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	paths, problem, err := fanoutDiff(call, b)
	if err != nil {
		return nil, err
	}
	agreement := ordinaryChallenge{Source: "agreement", Duty: "conformance",
		Challenge: "Does the merge deliver hello, both audiences and their tests?",
		Finding:   fmt.Sprintf("Checked %v at %s. Both entries and their assertions survived.", paths, b.Candidate)}
	if len(b.Requirements) != 1 || b.Requirements[0].ID != workflow.Requirement {
		problem = "The release brief does not carry the agreed greeting requirement."
	}
	if problem != "" {
		agreement.Finding, agreement.Blocking = problem, true
	}
	security := agreement
	security.Source, security.Duty, security.Challenge = "risk", "security", "Is the change confined to the greeting, table and tests?"
	cost := security
	cost.Duty, cost.Challenge = "performance", "Does this add work beyond two constant map entries?"
	receipts := ordinaryChallenge{Source: "before-after", Duty: "assurance",
		Challenge: "Did each named test fail at its task base and pass at its commit, with R1 reproduced?",
		Finding:   "The six distinct receipts and the reproduction show the expected tests."}
	if !fanoutReceipts(b.BeforeAfter) {
		receipts.Finding, receipts.Blocking = "Missing or mismatched task receipts or reproduction.", true
	}
	destination := ordinaryChallenge{Source: "destination", Duty: "release",
		Challenge: "Is the publication a fast-forward with a target and undo for each step?",
		Finding:   fmt.Sprintf("%s descends from %s and all publication steps are reversible.", b.Candidate, b.Origin)}
	_, ffErr := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate)
	destination.Blocking = ffErr != nil || b.Target == "" || len(b.Steps) == 0
	for _, step := range b.Steps {
		if step.Target == "" || step.Undo == "" {
			destination.Blocking = true
		}
	}
	if destination.Blocking {
		destination.Finding = "Cannot establish a reversible fast-forward to the target."
	}
	return append(
		[]ordinaryChallenge{agreement, security, cost, receipts, destination},
		ordinarySkips(paths, b)...), nil
}
