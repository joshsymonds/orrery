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

// ordinaryCaptureLine is the named greeting command as rendered in the implementer brief.
const ordinaryCaptureLine = "Capture: /usr/bin/env go test -count=1 -v -run '^" + workflow.TestName + "$' ."

var (
	ordinaryTaskBase = regexp.MustCompile(`whose task base is ([0-9a-f]{40})\.`)
	ordinaryReceipt  = regexp.MustCompile(`(?m)^Baseline receipt ([0-9a-f]{32}) at ([0-9a-f]{40}): exit (\d+)$`)
)

// ordinaryWriterBrief is what the writer reads of its prompt: the task base and the engine's baseline receipt at it.
type ordinaryWriterBrief struct {
	base, receipt string
}

// readOrdinaryBrief reads prompt, an ordinary implementer brief. It needs the task base, the task's capture, and a
// baseline receipt at that base that failed with the task's test failing, which the writer starts from.
func readOrdinaryBrief(prompt string) (ordinaryWriterBrief, error) {
	return readCaptureBrief(prompt, ordinaryCaptureLine, workflow.TestName)
}

func readCaptureBrief(prompt, capture, test string) (ordinaryWriterBrief, error) {
	base := ordinaryTaskBase.FindStringSubmatch(prompt)
	if base == nil {
		return ordinaryWriterBrief{}, errors.New("the brief names no task base")
	}
	receipt := ordinaryReceipt.FindStringSubmatch(prompt)
	switch {
	case receipt == nil:
		return ordinaryWriterBrief{}, errors.New("the brief carries no baseline receipt")
	case !strings.Contains(prompt, "\n"+capture+" (limit 300s)\n"+receipt[0]) &&
		!strings.Contains(prompt, "\n"+capture+" (limit 60s)\n"+receipt[0]):
		return ordinaryWriterBrief{}, fmt.Errorf("the receipt does not follow the capture %q", capture)
	case receipt[2] != base[1]:
		return ordinaryWriterBrief{}, fmt.Errorf(
			"the baseline receipt ran at %s, not at the task base %s",
			receipt[2],
			base[1],
		)
	case receipt[3] != "1":
		return ordinaryWriterBrief{}, fmt.Errorf("the baseline receipt %s did not exit 1 at the base", receipt[1])
	case !failedCapture(prompt, receipt[0], test):
		return ordinaryWriterBrief{}, fmt.Errorf("the baseline receipt %s does not show %s failing", receipt[1],
			test)
	}
	return ordinaryWriterBrief{base: base[1], receipt: receipt[1]}, nil
}

// Only the baseline's own stdout can show the named test failure.
func failedCapture(prompt, receipt, test string) bool {
	_, rest, _ := strings.Cut(prompt, receipt)
	stdout, ok := strings.CutPrefix(rest, "\nIts stdout ends:\n```\n")
	report, _, closed := strings.Cut(stdout, "\n```")
	return ok && closed && strings.Contains("\n"+report, "\n--- FAIL: "+test+" (")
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
	for _, limit := range []string{"300s", "60s"} {
		prompt := strings.Replace(briefAt(briefBase, "1", failingGreeting), "300s", limit, 1)
		got, err := readOrdinaryBrief(prompt)
		if err != nil || got != (ordinaryWriterBrief{base: briefBase, receipt: briefReceipt}) {
			t.Errorf(
				"limit %s: readOrdinaryBrief = %+v, %v; want base %s and receipt %s",
				limit,
				got,
				err,
				briefBase,
				briefReceipt,
			)
		}
	}
}

const (
	briefBase    = "b68d2a24e4bfc11691be94b7acdce4340bce6cac"
	briefOther   = "c0ffee24e4bfc11691be94b7acdce4340bce6cac"
	briefReceipt = "0123456789abcdef0123456789abcdef"
)

func briefAt(at, exit, output string) string {
	return "You implement task T1 of epic e (Greeting) in this worktree, whose task base is " + briefBase + ".\n" +
		"Claim: TestGreeting passes\n" + ordinaryCaptureLine + " (limit 300s)\n" +
		"Baseline receipt " + briefReceipt + " at " + at + ": exit " + exit + "\n" +
		"Its stdout ends:\n```\n" + output + "\n```\n"
}

const failingGreeting = "=== RUN   TestGreeting\n--- FAIL: TestGreeting (0.00s)\nFAIL"

func TestCaptureUsesOnlyMatchingFinishedProof(t *testing.T) {
	t.Parallel()
	const base, other, failing = briefBase, briefOther, failingGreeting
	for name, prompt := range map[string]string{
		"timed out":                   strings.Replace(briefAt(base, "1", failing), "exit 1", "timed out", 1),
		"lost receipt":                strings.Replace(briefAt(base, "1", failing), "exit 1", "not captured: refused", 1),
		"another proof":               strings.Replace(briefAt(base, "1", failing), "Baseline receipt", "Capture: another command (limit 300s)\nBaseline receipt", 1),
		"another argv":                strings.Replace(briefAt(base, "1", failing), ordinaryCaptureLine, ordinaryCaptureLine+" -failfast", 1),
		"another test failed":         briefAt(base, "1", strings.ReplaceAll(failing, "TestGreeting", "TestGreetingOther")),
		"failure outside the receipt": failing + "\n" + briefAt(base, "1", "build failed"),
		"no receipt":                  strings.Split(briefAt(base, "1", failing), "Baseline")[0],
		"receipt elsewhere":           briefAt(other, "1", failing),
		"passing receipt":             briefAt(base, "0", "--- PASS: TestGreeting"),
		"no failing test":             briefAt(base, "2", "build failed"),
		"another capture":             strings.ReplaceAll(briefAt(base, "1", failing), "-count=1 ", ""),
		"no task base named":          strings.ReplaceAll(briefAt(base, "1", failing), "whose task base is", "at"),
	} {
		if _, err := readOrdinaryBrief(prompt); err == nil {
			t.Errorf("%s: readOrdinaryBrief accepted the brief", name)
		}
	}
}
