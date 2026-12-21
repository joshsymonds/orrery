package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

func TestBlueprintCorrection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-blueprint-correction", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("blueprint-correction: %v", err)
	}
	sc := cases[0]
	for _, name := range slices.Concat(findingRequired(), []string{
		"publication", "retained-finding", "delivery-work", "verification-work", "assessment-reads",
	}) {
		if !slices.Contains(sc.Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

// init runs before both Example and captureTerminal redirect stdout. Let the
// task reviewer see the whole program through the mandatory project gate.
func blueprintCorrection() journeys.Scenario {
	d := findingDelivery()
	terminalProject(d, "hello")
	d.files[".orrery/project.toml"] += "gate_output = true\n"
	d.files["scripts/check"] = strings.Replace(
		d.files["scripts/check"],
		"exec go test -count=1 ./...",
		`go test -count=1 ./...
echo "Greeting at $(git rev-parse HEAD):"
go run .
echo "End greeting"`,
		1,
	)
	f := &findingPlay{d: d}
	d.participant = f.terminalCorrection
	d.finish = f.readCorrection
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad = "blueprint-correction", false, true
	sc.Required = slices.Concat(sc.Required, findingRequired(), []string{
		"retained-finding", "delivery-work", "verification-work", "assessment-reads",
	})
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(slices.Concat(check(events), findingChecks(events)),
			journeys.Check{Name: "retained-finding", Pass: retainedTerminalFinding(events)},
			journeys.Check{Name: "delivery-work", Pass: terminalCorrectionWork(events)},
			// gate_output adds the base sample to both task attempts and integration.
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 4)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
		)
	}
	return sc
}

func (f *findingPlay) terminalCorrection(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == findingReviewer, t.role == findingWriter, findingHeldTo(t, build.VerifierSchema),
		findingHeldTo(t, build.OrchestratorSchema):
		if err := f.d.noPublication(ctx); err != nil {
			return "", err
		}
		expected, err := f.d.terminalReference(t)
		if err != nil {
			return "", err
		}
		if t.role == findingReviewer {
			return reviewTerminalStartup(t, expected)
		}
		if findingHeldTo(t, build.VerifierSchema) {
			f.mu.Lock()
			first := f.seeded
			f.mu.Unlock()
			if !strings.Contains(t.Prompt, terminalDifference(first.Commit, expected, first.Output)) {
				return "", errors.New("verifier did not receive the discrepancy observed at the rejected commit")
			}
		}
		return f.play(ctx, t)
	case t.role == ordinaryVerifier:
		p, err := parseOrdinaryReview(t.Prompt)
		if err != nil {
			return "", err
		}
		f.mu.Lock()
		baseline, fixed := f.baseline, f.fixed
		f.mu.Unlock()
		if !findingReceipts(p.brief.BeforeAfter, baseline, fixed.Commit) {
			return "", errors.New("release review lacks original baseline and corrected capture")
		}
	}
	return f.d.terminalTurn(ctx, t)
}

// Read back the failed review and the independent confirmation after the
// owner can already see the fulfilled delivery and its replacement proof.
func (f *findingPlay) readCorrection(ctx context.Context, rec journeys.Recorder) error {
	if err := f.finish(ctx, rec); err != nil {
		return err
	}
	resp, err := f.d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 1 || tasks[0].GetId() != "T1" {
		return errors.New("missing corrected task")
	}
	reviews := tasks[0].GetReviews()
	if len(reviews) != 2 || reviews[0].GetVerdict() != "fails" || reviews[1].GetVerdict() != "holds" ||
		reviews[0].GetAttempt() >= reviews[1].GetAttempt() || len(reviews[0].GetFindings()) != 1 {
		return fmt.Errorf("expected failed and corrected task reviews, got %v", reviews)
	}
	finding := reviews[0].GetFindings()[0]
	if finding.GetId() != findingPrintsBefore || finding.GetResult() != "confirmed" || finding.GetStep() == "" {
		return errors.New("owner cannot read confirmed startup finding")
	}
	rec.Emit(
		journeys.Event{
			Source: "owner",
			Kind:   journeys.Protocol,
			Name:   "retained-finding",
			Data:   []byte(finding.GetClaim()),
		},
	)
	return nil
}

func retainedTerminalFinding(events []journeys.Event) bool {
	replaced := jointOne(events, jointNamed(findingReplaced))
	read := jointOne(events, jointNamed("retained-finding"))
	if replaced < 0 || read <= replaced {
		return false
	}
	e := events[read]
	var rep findingReplacement
	if e.Source != "owner" || e.Kind != journeys.Protocol || json.Unmarshal(events[replaced].Data, &rep) != nil {
		return false
	}
	return rep.Seeded != "" && string(e.Data) == terminalDifference(rep.Seeded, findingHello, findingDefectOutput)
}

func terminalDifference(commit, expected, observed string) string {
	return fmt.Sprintf("terminal@1 print expects %q. At %s the program printed %q.", expected, commit, observed)
}

// Accept output only from this candidate's gate stdout, never from the
// baseline, diagnostics or the writer's account.
func terminalStartup(prompt, commit string) (string, error) {
	_, streams, ok := strings.Cut(prompt, "\ncandidate run: gate\nstdout:\n")
	stdout, _, ended := strings.Cut(streams, "\nstderr:")
	_, greeting, started := strings.Cut(stdout, "\nGreeting at "+commit+":\n")
	output, complete := strings.CutSuffix(greeting, "End greeting")
	if !ok || !ended || !started || !complete || output == "" {
		return "", errors.New("missing candidate CLI output")
	}
	return output, nil
}

func reviewTerminalStartup(t *turn, expected string) (string, error) {
	base, commit, count, err := t.reviewRange()
	if err != nil || count != 1 || !findingHeldTo(t, gates.VerdictSchema) ||
		!strings.Contains(t.Prompt, "\n1. must: "+findingAssertion+"\n") {
		return "", errors.New("missing CLI review assignment")
	}
	observed, err := terminalStartup(t.Prompt, commit)
	if err != nil {
		return "", err
	}
	if observed == expected {
		return findingReviewCLI(t)
	}
	line, err := findingPrints(t, commit)
	if err != nil || line == 0 {
		return "", errors.New("cannot attribute startup output to init")
	}
	diff, err := findingGit(t, "diff", "--no-color", base, commit, "--", "greeting.go")
	if err != nil {
		return "", err
	}
	claim := terminalDifference(commit, expected, observed)
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "findings": []map[string]string{{
			"claim": claim, "citation": "#1",
			"location": fmt.Sprintf("greeting.go:%d", line), "evidence": diff,
			"verify_by": "Compare the complete startup output at " + commit + " with design/terminal.txt.",
		}},
		"observations": []any{}, "missing_evidence": []string{}, "test_runner_requests": []any{},
		"results": []map[string]string{{"result": "fails", "evidence": claim}},
	})
	if err != nil {
		return "", err
	}
	err = routeEmit(t.rec, journeys.Event{
		Source: "reviewer", Kind: journeys.Ruling, Name: findingReview, Phase: "end", Outcome: "fails",
		Role: t.role, Attempt: t.Attempt, Host: t.Host,
	}, findingVerdict{Base: base, Commit: commit, Finding: findingPrintsBefore})
	return string(t.Structured), err
}

func terminalCorrectionWork(events []journeys.Event) bool {
	b := blueprintCommands(events)
	// The orchestrator sends the same task to its writer for one new commit.
	for _, role := range []string{"planner", findingWriter} {
		b["start/"+role]++
		b["prompt/"+role]++
		b[role+"/orrery"] += 2
	}
	b["implementer/git"] += 6 // Includes the first independently observed task HEAD.
	b["implementer/tee"]++
	// Both specialists and the confirming verifier read the scenario and pin.
	b["start/"+findingReviewer], b["prompt/"+findingReviewer] = 2, 2
	b[findingReviewer+"/orrery"] = 4
	b[findingReviewer+"/git"] = 2 + 6
	b["ruling/finding/fails"], b["ruling/finding/holds"] = 1, 1
	b["start/verifier"]++
	b["prompt/finding"], b["finding/git"], b["finding/orrery"] = 1, 1, 2
	return repairWork(events, b)
}

func TestBlueprintCorrectionEvidence(t *testing.T) {
	t.Parallel()
	const sample = "ok\nGreeting at " + findingSeededRev + ":\n" + findingDefectOutput + "End greeting\n"
	prompt := func(stdout, stderr string) string {
		return strings.Join(reviewers.GateOutputSection(
			[]reviewers.GateRun{{Label: "gate", Stdout: stdout, Stderr: stderr}},
			[]reviewers.GateRun{{Label: "base", Stdout: sample}},
		), "\n")
	}
	got, err := terminalStartup(prompt(sample, ""), findingSeededRev)
	if err != nil || got != findingDefectOutput {
		t.Fatalf("startup = %q, %v", got, err)
	}
	for _, bad := range []string{
		prompt("", ""), prompt("ok", sample), prompt(strings.Replace(sample, findingSeededRev, findingFixedRev, 1), ""),
	} {
		if _, err := terminalStartup(bad, findingSeededRev); err == nil {
			t.Errorf("accepted unrelated output in %q", bad)
		}
	}

	trace := findingTrace(t)
	read := journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "retained-finding",
		Data: []byte(terminalDifference(findingSeededRev, findingHello, findingDefectOutput))}
	if !retainedTerminalFinding(append(trace, read)) ||
		retainedTerminalFinding(append([]journeys.Event{read}, trace...)) {
		t.Fatal("expected original finding only after fulfillment")
	}
	read.Data = []byte(terminalDifference(findingFixedRev, findingHello, findingDefectOutput))
	if retainedTerminalFinding(append(trace, read)) {
		t.Fatal("accepted original finding attributed to the correction")
	}
}
