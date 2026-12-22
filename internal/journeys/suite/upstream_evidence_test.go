package suite

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// upstreamRevisions are the independently observed commits the review's
// evidence must name.
type upstreamRevisions struct{ held, written, pushed, candidate string }

// upstreamOverlay requires beforeAfter to keep the writer's receipts on its
// own commits, apart from the reproduction of the candidate's test on main. It
// returns the commit that reproduction ran at.
func upstreamOverlay(beforeAfter string, want upstreamRevisions) (string, error) {
	if !ordinaryReceipts(beforeAfter) {
		return "", errors.New("the evidence lacks the named test's red, green or reproduction")
	}
	var overlay string
	for _, part := range []struct {
		name string
		line *regexp.Regexp
		want []string
	}{
		{"task", upstreamTaskLine, []string{want.held, want.written}},
		{"red receipt", upstreamRedLine, []string{want.held}},
		{"green receipt", upstreamGreenLine, []string{want.written}},
		{"reproduction", upstreamReproLine, []string{want.candidate, want.pushed}},
	} {
		found := part.line.FindAllStringSubmatch(beforeAfter, -1)
		if len(found) != 1 || !slices.Equal(found[0][1:len(part.want)+1], part.want) {
			return "", fmt.Errorf("the %s is not attributed to its own revisions", part.name)
		}
		if part.line == upstreamReproLine {
			overlay = found[0][len(found[0])-1]
		}
	}
	return overlay, nil
}

// Each line names the commits one observation ran on.
var (
	upstreamTaskLine  = regexp.MustCompile(`(?m)^Task base ([0-9a-f]{40}), candidate ([0-9a-f]{40})$`)
	upstreamRedLine   = regexp.MustCompile(`(?m)^red receipt \S+ at ([0-9a-f]{40}): exit 1, `)
	upstreamGreenLine = regexp.MustCompile(`(?m)^green receipt \S+ at ([0-9a-f]{40}): exit 0, `)
	upstreamReproLine = regexp.MustCompile(`(?m)^Reproduction \S+ at \S+ with tests from ([0-9a-f]{40}) ` +
		`on base ([0-9a-f]{40}) \(overlay ([0-9a-f]{40})\), argv .*, exit 1, stdout `)
)

// upstreamReproduced checks what the reviewer is told against Git. The brief's
// base is the Change's stored one, so only the overlay's parent shows where the
// reproduction really ran.
func (u *upstream) upstreamReproduced(ctx context.Context, b ordinaryBrief, events []journeys.Event) error {
	overlay, err := upstreamOverlay(b.BeforeAfter, upstreamRevisions{
		held: movedHead(events, upstreamHeld), written: movedHead(events, upstreamWritten),
		pushed: b.Origin, candidate: b.Candidate,
	})
	if err != nil {
		return err
	}
	parent, err := u.repoGit(ctx, "show", "-s", "--format=%P", overlay)
	if err != nil || parent != b.Origin {
		return errors.New("the reproduction did not run on the pushed revision")
	}
	paths, err := u.repoGit(ctx, "diff", "--name-only", b.Origin, overlay, "--")
	if err != nil || paths != workflow.TestFile {
		return errors.New("the reproduction changed more than main's test")
	}
	if _, err := u.repoGit(ctx, "diff", "--quiet", overlay, b.Candidate, "--", workflow.TestFile); err != nil {
		return errors.New("the reproduction did not run the candidate's test")
	}
	return nil
}

func TestUpstreamEvidenceAttribution(t *testing.T) {
	t.Parallel()
	want := upstreamRevisions{
		held: strings.Repeat("d", 40), written: strings.Repeat("e", 40),
		pushed: wakeNeighbor, candidate: wakeCandidate,
	}
	overlay := strings.Repeat("9", 40)
	failed, passed := "--- FAIL: "+workflow.TestName, "--- PASS: "+workflow.TestName
	good := fmt.Sprintf("Task base %s, candidate %s\n"+
		"red receipt r at %s: exit 1, ran then\nstdout ends:\n%s\n"+
		"green receipt g at %s: exit 0, ran then\nstdout ends:\n%s\n\n"+
		"Reproduction R1 at n with tests from %s on base %s (overlay %s), argv [\"go\"], exit 1, stdout %q, stderr \"\"\n",
		want.held, want.written, want.held, failed, want.written, passed,
		want.candidate, want.pushed, overlay, failed+"\n")
	if got, err := upstreamOverlay(good, want); err != nil || got != overlay {
		t.Fatalf("overlay %q, %v", got, err)
	}
	_, suffix, found := strings.Cut(good, "Reproduction ")
	if !found {
		t.Fatal("missing reproduction in control")
	}
	line := "Reproduction " + suffix
	for name, text := range map[string]string{
		"reproduction on the old base":   strings.Replace(good, "on base "+want.pushed, "on base "+want.held, 1),
		"tests from the writer's commit": strings.Replace(good, "from "+want.candidate, "from "+want.written, 1),
		"reproduction passed":            strings.Replace(good, "exit 1, stdout", "exit 0, stdout", 1),
		"another failure":                strings.Replace(good, line, strings.Replace(line, failed, "panic", 1), 1),
		"no reproduction":                strings.Replace(good, line, "", 1),
		"second reproduction":            good + line,
		"red receipt on main":            strings.Replace(good, "r at "+want.held, "r at "+want.pushed, 1),
		"green receipt on the candidate": strings.Replace(good, "g at "+want.written, "g at "+want.candidate, 1),
		"task rebased":                   strings.Replace(good, "Task base "+want.held, "Task base "+want.pushed, 1),
		"writer's commit replaced": strings.Replace(
			good, "candidate "+want.written, "candidate "+want.candidate, 1),
	} {
		if _, err := upstreamOverlay(text, want); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
