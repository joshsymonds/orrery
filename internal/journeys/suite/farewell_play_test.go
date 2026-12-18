package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// farewell plays the joint delivery's second Change, director.JointChangeID: its planner and gatherer, writer,
// reviewers, judge and verifiers. Its state is its own, so the first Change's delivery state never sees its turns.
type farewell struct {
	planned, closed atomic.Bool
}

func newFarewell() *farewell { return new(farewell) }

// participant plays every turn of the joint case: the Director's own, the later writer after its hold, the farewell
// Change's turns by j.later, and the greeting Change's by the delivery.
func (j *jointPlay) participant(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" {
		return j.direct(ctx, t)
	}
	if t.role == "implementer" {
		if err := j.holdLaterWriter(ctx, t.rec); err != nil {
			return "", err
		}
	}
	if farewellOwns(t.role, t.Prompt) {
		return j.later.play(ctx, j.d, t)
	}
	return j.d.standard(ctx, t)
}

// play answers one farewell turn. Its gatherer shares d.captured with the greeting's, so no brief is captured twice
// across Changes.
func (f *farewell) play(ctx context.Context, d *delivery, t *turn) (string, error) {
	var raw []byte
	var err error
	switch t.role {
	case "planner":
		if t.Policy != nil && strings.Contains(string(t.Policy.Schema), `"note"`) &&
			strings.Contains(t.Prompt, "evidence_capture") {
			return t.gatherFarewell(&d.captured)
		}
		raw, err = f.plan(t.Prompt)
	case "implementer":
		raw, err = workflow.WriteFarewell(t.call)
	case "judge":
		switch {
		case strings.HasPrefix(t.Prompt, "You choose the verification one commit"):
			raw, err = t.farewellChoice()
		case strings.Contains(t.Prompt, "Gate: evidence_judge"):
			return t.farewellVerdict()
		default:
			return "", errors.New("unexpected farewell judgment")
		}
	case "verifier":
		if stageReview(t.Prompt) {
			raw, err = witness.VerifySelected(ctx, t.call, t.Prompt)
		} else {
			raw, err = verifyTurn(ctx, t)
		}
	case "orrery-reviewer-floor",
		"orrery-reviewer-release",
		"orrery-reviewer-conformance",
		"orrery-reviewer-integration",
		"orrery-reviewer-security":
		raw, err = t.reviewFarewell()
	default:
		return "", errors.New("unexpected farewell participant")
	}
	t.Structured = raw
	return string(raw), err
}

var (
	// farewellEpic matches the head production prompts name their Change by: an implementer's "task T1 of epic ID (",
	// a task reviewer's "Task T1 of epic ID (", a release reviewer's "Release of epic ID (" and an epic-stage
	// reviewer's "Epic ID (".
	farewellEpic = regexp.MustCompile(`(?i)\bepic ` + regexp.QuoteMeta(director.JointChangeID) + ` \(`)
	// farewellCommand matches the capture command an evidence judge prompt names when it runs FarewellTest.
	farewellCommand = regexp.MustCompile(
		`(?m)^Command: \[.*"` + regexp.QuoteMeta("^"+workflow.FarewellTest+"$") + `"`,
	)
)

// farewellProofRoute is the proof route proof.Guide gives the farewell Change, which its planner and verification
// prompts carry.
const farewellProofRoute = "proof_get with change=" + director.JointChangeID + " and context=index"

// farewellOwns reports whether the production prompt of a role's turn serves the farewell Change: the planner's and
// the gatherer's by the Change they name, the judge's by its proof guide or its capture, a verifier's by the scope of
// its proof request, and every other role's by its epic head (farewellEpic).
func farewellOwns(role, prompt string) bool {
	switch role {
	case "planner":
		return strings.Contains(prompt, "evidence gatherer of epic "+director.JointChangeID+". ") ||
			strings.Contains(prompt, farewellProofRoute)
	case "judge":
		return strings.Contains(prompt, farewellProofRoute) || farewellCommand.MatchString(prompt)
	case "verifier":
		return requestedChange(prompt) == director.JointChangeID
	default:
		return farewellEpic.MatchString(prompt)
	}
}

// requestedChange returns the Change a ProofModel prompt's closing request is scoped to, or "" when it has none.
func requestedChange(prompt string) string {
	for _, line := range slices.Backward(strings.Split(strings.TrimRight(prompt, "\n"), "\n")) {
		if text, isRequest := strings.CutPrefix(line, "Request "); isRequest {
			req := new(v1.ProofRecord)
			if prototext.Unmarshal([]byte(text), req) != nil {
				return ""
			}
			return req.GetScope().GetChange()
		}
	}
	return ""
}

// plan answers a farewell planner turn: the one-task plan once, and the closing return once the task is integrated
// and R2 is green with no Requirement unclaimed. Any other planner turn is an error.
func (f *farewell) plan(prompt string) ([]byte, error) {
	if strings.Contains(prompt, "workflow node plan/S1/integrate passed: "+workflow.FarewellRequirement+" green") &&
		strings.Contains(prompt, "T1 [done]") && strings.Contains(prompt, "## Unclaimed requirements\nNone.") &&
		!f.closed.Swap(true) {
		return json.Marshal(map[string]any{
			"status": "done", "decisions": []string{"T1 integrated and proved " + workflow.FarewellRequirement + "."},
			"tasks": []any{}, "outline": "The farewell is integrated.", "questions": []any{}, "actions": []any{},
			"question_calls": "", "outcome": "complete", "unresolvable": "",
		})
	}
	if f.planned.Swap(true) {
		return nil, errors.New("unexpected farewell replan")
	}
	return workflow.FarewellPlanner()
}

// gatherFarewell captures, or attaches the finished capture of, the farewell brief its gatherer prompt holds.
func (t *turn) gatherFarewell(captured *sync.Map) (string, error) {
	plan, err := workflow.CaptureFarewell(t.Prompt)
	if err != nil {
		return "", err
	}
	return t.submit(captured, plan, "Submitted "+workflow.FarewellTest+" evidence at the requested revision.")
}

// farewellChoice is the farewell's integration verification: the check gate and R2's capture and reproduction, once
// the reviewed diff adds TestFarewell.
func (t *turn) farewellChoice() ([]byte, error) {
	return t.verificationChoice(workflow.FarewellRequirement, "+func "+workflow.FarewellTest+"(", [3]string{
		"The integrated farewell must run alongside TestGreeting and " + workflow.FarewellTest + ".",
		"The task changes the farewell.",
		"The candidate adds " + workflow.FarewellTest + ", which must fail at the released greeting's farewell.",
	}, workflow.FarewellFile, workflow.FarewellTestFile)
}

// farewellVerdict judges one farewell evidence run from the log its prompt names (farewellEvidence).
func (t *turn) farewellVerdict() (string, error) {
	out, err := t.evidenceLog()
	if err != nil {
		return "", err
	}
	if t.Structured, err = farewellEvidence(t.Prompt, string(out)); err != nil {
		return "", err
	}
	return string(t.Structured), nil
}

var (
	// farewellResult matches FarewellTest's own result line in go test -v output.
	farewellResult = regexp.MustCompile(`(?m)^--- (PASS|FAIL|SKIP): ` + workflow.FarewellTest + ` \(`)
	// farewellAlone matches FarewellTest's own assertion that farewell() said the greeting alone.
	farewellAlone = regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(workflow.FarewellTestFile) +
		`:\d+: farewell\(\) = "hello", want "hello, goodbye"$`)
	// evidenceExit matches the exit an evidence judge prompt names.
	evidenceExit = regexp.MustCompile(`(?m)^Exit: (-?\d+)$`)
)

// farewellEvidence judges a farewell evidence run from its judge prompt and its stdout log: it fails when TestFarewell
// was absent or failed its own assertion that farewell() said the greeting alone. It holds only if it passed and the run
// exited 0. Any other log, a build failure among them, is an error.
func farewellEvidence(prompt, log string) ([]byte, error) {
	results := farewellResult.FindAllStringSubmatch(log, -1)
	exit := evidenceExit.FindStringSubmatch(prompt)
	absent := len(results) == 0 && strings.Contains(log, "[no tests to run]") && exit != nil && exit[1] == "0"
	if !absent && (len(results) != 1 || exit == nil) {
		return nil, fmt.Errorf("%d results of %s and no single exit is no farewell verdict", len(results),
			workflow.FarewellTest)
	}
	findings := []map[string]string{}
	result := "holds"
	switch {
	case absent:
		result = "fails"
		findings = append(findings, map[string]string{
			"id": "test-absent", "claim": workflow.FarewellTest + " did not run at this revision.",
			"citation": "1", "location": workflow.FarewellFile, "evidence": log,
			"verify_by": "Run " + workflow.FarewellTest + ".",
		})
	case results[0][1] == "PASS" && exit[1] == "0":
	case results[0][1] == "FAIL" && exit[1] != "0" && farewellAlone.MatchString(log):
		result = "fails"
		findings = append(findings, map[string]string{
			"id":        "greeting-alone",
			"claim":     "farewell() returns the greeting alone.",
			"citation":  "1",
			"location":  workflow.FarewellFile + ":5",
			"evidence":  log,
			"verify_by": "Run " + workflow.FarewellTest + ".",
		})
	default:
		return nil, fmt.Errorf("%s ended %s and the run exited %s: no farewell verdict", workflow.FarewellTest,
			results[0][1], exit[1])
	}
	return json.Marshal(map[string]any{
		"status":               "done",
		"findings":             findings,
		"results":              []map[string]string{{"result": result, "evidence": log}},
		"observations":         []any{},
		"missing_evidence":     []any{},
		"test_runner_requests": []any{},
	})
}

// reviewFarewell is a farewell reviewer's turn on the range and assertions its prompt names.
func (t *turn) reviewFarewell() ([]byte, error) {
	base, commit, assertions, err := t.reviewRange()
	if err != nil {
		return nil, err
	}
	return workflow.ReviewFarewell(t.call, base, commit, assertions)
}
