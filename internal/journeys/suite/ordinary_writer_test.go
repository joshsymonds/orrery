package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// ordinaryCaptureLine is how the ordinary brief names ordinaryCapture (build.OrdinaryBrief, shell words).
const ordinaryCaptureLine = "Capture: /usr/bin/env go test -count=1 -v -run '^" + workflow.TestName + "$' ."

var (
	ordinaryTaskBase = regexp.MustCompile(`whose task base is ([0-9a-f]{40})\.`)
	ordinaryReceipt  = regexp.MustCompile(`(?m)^Baseline receipt ([0-9a-f]{32}) at ([0-9a-f]{40}): exit (\d+)$`)
)

const ordinaryFailLine = "--- FAIL: " + workflow.TestName

// ordinaryWriterBrief is what the writer reads of its prompt: the task base and the engine's baseline receipt at it.
type ordinaryWriterBrief struct {
	base, receipt string
}

// readOrdinaryBrief reads prompt, an ordinary implementer brief. It needs the task base, the task's capture, and a
// baseline receipt at that base that failed with the task's test failing, which the writer starts from.
func readOrdinaryBrief(prompt string) (ordinaryWriterBrief, error) {
	base := ordinaryTaskBase.FindStringSubmatch(prompt)
	if base == nil {
		return ordinaryWriterBrief{}, errors.New("the brief names no task base")
	}
	if !strings.Contains(prompt, ordinaryCaptureLine) {
		return ordinaryWriterBrief{}, fmt.Errorf("the brief does not name the capture %q", ordinaryCaptureLine)
	}
	receipt := ordinaryReceipt.FindStringSubmatch(prompt)
	switch {
	case receipt == nil:
		return ordinaryWriterBrief{}, errors.New("the brief carries no baseline receipt")
	case receipt[2] != base[1]:
		return ordinaryWriterBrief{}, fmt.Errorf(
			"the baseline receipt ran at %s, not at the task base %s",
			receipt[2],
			base[1],
		)
	case receipt[3] == "0":
		return ordinaryWriterBrief{}, fmt.Errorf("the baseline receipt %s passed at the base", receipt[1])
	case !strings.Contains(prompt, ordinaryFailLine):
		return ordinaryWriterBrief{}, fmt.Errorf("the baseline receipt %s does not show %s failing", receipt[1],
			workflow.TestName)
	}
	return ordinaryWriterBrief{base: base[1], receipt: receipt[1]}, nil
}

// The engineer reads the failed baseline before editing. The controller owns the candidate check.
func ordinaryWrite(ctx context.Context, t *turn, write workflow.Call) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil {
		return nil, fmt.Errorf("ordinary writer: %w", err)
	}
	head, err := t.run("git", "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("ordinary writer: read HEAD: %w", err)
	}
	if got := strings.TrimSpace(string(head)); got != brief.base {
		return nil, fmt.Errorf("ordinary writer: the worktree is at %s, not at the task base %s", got, brief.base)
	}
	raw, err := workflow.Write(write, project.Fixed)
	if err != nil {
		return nil, fmt.Errorf("ordinary writer: %w", err)
	}
	var ret map[string]any
	if err = json.Unmarshal(raw, &ret); err != nil {
		return nil, fmt.Errorf("ordinary writer: read the writer return: %w", err)
	}
	ret["summary"] = fmt.Sprintf(
		"%v Baseline receipt %s shows %s failing at %s. Candidate check pending. Doubts: none.",
		ret["summary"],
		brief.receipt,
		workflow.TestName,
		brief.base,
	)
	out, err := json.Marshal(ret)
	if err != nil {
		return nil, fmt.Errorf("ordinary writer: encode the writer return: %w", err)
	}
	return out, nil
}

// TestReadOrdinaryBrief checks that the ordinary writer starts only from a brief that names its task base, the task's
// capture and a baseline receipt at that base that shows the task's test failing.
func TestReadOrdinaryBrief(t *testing.T) {
	t.Parallel()
	const (
		base    = "b68d2a24e4bfc11691be94b7acdce4340bce6cac"
		other   = "c0ffee24e4bfc11691be94b7acdce4340bce6cac"
		receipt = "0123456789abcdef0123456789abcdef"
	)
	brief := func(at, exit, output string) string {
		return "You implement task T1 of epic e (Greeting) in this worktree, whose task base is " + base + ".\n" +
			"Claim: TestGreeting passes\n" + ordinaryCaptureLine + " (limit 300s)\n" +
			"Baseline receipt " + receipt + " at " + at + ": exit " + exit + "\n" +
			"Its stdout ends:\n```\n" + output + "\n```\n"
	}
	failing := "=== RUN   TestGreeting\n--- FAIL: TestGreeting (0.00s)\nFAIL"
	got, err := readOrdinaryBrief(brief(base, "1", failing))
	if err != nil || got != (ordinaryWriterBrief{base: base, receipt: receipt}) {
		t.Errorf("readOrdinaryBrief = %+v, %v; want base %s and receipt %s", got, err, base, receipt)
	}
	for name, prompt := range map[string]string{
		"no receipt":         strings.Split(brief(base, "1", failing), "Baseline")[0],
		"receipt elsewhere":  brief(other, "1", failing),
		"passing receipt":    brief(base, "0", "--- PASS: TestGreeting"),
		"no failing test":    brief(base, "2", "build failed"),
		"another capture":    strings.ReplaceAll(brief(base, "1", failing), "-count=1 ", ""),
		"no task base named": strings.ReplaceAll(brief(base, "1", failing), "whose task base is", "at"),
	} {
		if _, err := readOrdinaryBrief(prompt); err == nil {
			t.Errorf("%s: readOrdinaryBrief accepted the brief", name)
		}
	}
}
