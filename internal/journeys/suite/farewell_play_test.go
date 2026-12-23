package suite

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/proof"
)

type farewell struct{ planned atomic.Bool }

func newFarewell() *farewell { return new(farewell) }

func (j *jointPlay) participant(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" {
		return j.direct(ctx, t)
	}
	if !farewellOwns(t.role, t.Prompt) {
		return j.greeting(ctx, t)
	}
	var raw []byte
	var err error
	first := movedHead(t.rec.Snapshot(), "merge-checked")
	switch t.role {
	case "planner":
		raw, err = j.later.plan()
	case "implementer":
		if err := j.holdLaterWriter(ctx, t.rec); err != nil {
			return "", err
		}
		if !farewellBaseline(t.Prompt, first) {
			return "", errors.New("missing TestFarewell failure on released greeting")
		}
		head, readErr := t.run("git", "rev-parse", "HEAD")
		if readErr != nil || strings.TrimSpace(string(head)) != first {
			return "", errors.New("farewell writer lacks released greeting")
		}
		raw, err = workflow.WriteFarewell(t.call)
	case "verifier":
		if err := released.Published(ctx, findingHome, first); err != nil {
			return "", err
		}
		p, parseErr := parseOrdinaryReview(t.Prompt)
		if parseErr != nil || p.brief.Origin != first {
			return "", errors.New("farewell review lacks greeting destination")
		}
		raw, err = reviewWithChanges(ctx, t, p, farewellChanges)
	default:
		return "", errors.New("unexpected farewell participant")
	}
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

func farewellOwns(role, prompt string) bool { return changeOwns(director.JointChangeID, role, prompt) }

// changeOwns reports whether a participant's prompt assigns it to Change id.
func changeOwns(id, role, prompt string) bool {
	switch role {
	case "planner":
		return strings.Contains(prompt, proof.Guide(id))
	case "implementer":
		return strings.Contains(prompt, "task T1 of epic "+id+" (")
	case "verifier":
		p, err := parseOrdinaryReview(prompt)
		return err == nil && p.brief.Change == id
	}
	return false
}

func (f *farewell) plan() ([]byte, error) {
	if f.planned.Swap(true) {
		return nil, errors.New("unexpected farewell replan")
	}
	return workflow.FarewellPlanner()
}

var (
	farewellResult = regexp.MustCompile(`(?m)^--- (PASS|FAIL|SKIP): TestFarewell \(`)
	farewellAlone  = regexp.MustCompile(`(?m)^\s+farewell_test\.go:\d+: farewell\(\) = "hello", want "hello, goodbye"$`)
)

func farewellFailed(log string) bool {
	results := farewellResult.FindAllStringSubmatch(log, -1)
	return len(results) == 1 && results[0][1] == "FAIL" && farewellAlone.MatchString(log)
}

func farewellBaseline(prompt, first string) bool {
	const capture = "Capture: /usr/bin/env go test -overlay=farewell-overlay.json -count=1 -v -run '^TestFarewell$' ."
	base, receipt := ordinaryTaskBase.FindStringSubmatch(prompt), ordinaryReceipt.FindStringSubmatch(prompt)
	_, log, ok := strings.Cut(prompt, "Its stdout ends:")
	return ok && base != nil && base[1] == first && receipt != nil && receipt[2] == first && receipt[3] == "1" &&
		strings.Contains(prompt, capture) && farewellFailed(log)
}

// The reproduction is the agreed test on the base with the candidate's
// tests overlaid. Its stdout is Go quoted in the release brief.
func farewellReceipts(text string) bool {
	_, rest, redOK := strings.Cut(text, "red receipt ")
	red, rest, greenOK := strings.Cut(rest, "green receipt ")
	green, repro, reproOK := strings.Cut(rest, "Reproduction R2 ")
	_, redLog, _ := strings.Cut(red, "stdout ends:")
	_, greenLog, _ := strings.Cut(green, "stdout ends:")
	results := farewellResult.FindAllStringSubmatch(greenLog, -1)
	_, output, ok := strings.Cut(repro, ", exit 1, stdout ")
	quoted, err := strconv.QuotedPrefix(output)
	log, unquoteErr := strconv.Unquote(quoted)
	return redOK && greenOK && reproOK && ok && err == nil && unquoteErr == nil &&
		strings.Contains(red, "exit 1, ran") && farewellFailed(redLog) &&
		strings.Contains(green, "exit 0, ran") && len(results) == 1 && results[0][1] == "PASS" &&
		strings.Contains(repro, "(overlay ") && farewellFailed(log)
}

func farewellChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	finding, holds, err := workflow.ReviewFarewell(workflow.Call(call), b.Origin, b.Candidate)
	if err != nil {
		return nil, err
	}
	_, ffErr := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate)
	destination := ffErr == nil && b.Target != "" && len(b.Steps) > 0
	for _, step := range b.Steps {
		destination = destination && step.Target != "" && step.Undo != ""
	}
	agreed := slices.ContainsFunc(b.Requirements, func(r struct {
		ID    string `json:"id"`
		Claim string `json:"claim"`
	}) bool {
		return r.ID == workflow.FarewellRequirement && r.Claim != ""
	})
	return []ordinaryChallenge{
		{
			Source:    "agreement",
			Duty:      "conformance",
			Challenge: "Does the farewell use the released greeting for R2?",
			Finding:   finding,
			Blocking:  !holds || !agreed,
		},
		{
			Source:    "risk",
			Duty:      "security",
			Challenge: "Is the diff confined to the farewell expression and its test?",
			Finding:   finding,
			Blocking:  !holds,
		},
		{
			Source:    "risk",
			Duty:      "performance",
			Challenge: "Is the work limited to joining the greeting and a constant?",
			Finding:   finding,
			Blocking:  !holds,
		},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Can both destinations advance and be reverted?",
			Finding: fmt.Sprintf(
				"Fast-forward from %s to %s with undo steps: %t",
				b.Origin,
				b.Candidate,
				destination,
			),
			Blocking: !destination,
		},
		{
			Source:    "before-after",
			Duty:      "assurance",
			Challenge: "Does TestFarewell catch the original defect and pass after the fix?",
			Finding:   b.BeforeAfter,
			Blocking:  !farewellReceipts(b.BeforeAfter) || len(b.Skips) > 0,
		},
	}, nil
}
