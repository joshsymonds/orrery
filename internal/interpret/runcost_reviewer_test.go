package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// runCostHistorySeconds returns the seconds of TestSlow in each history run runCostSeed records, oldest first.
func runCostHistorySeconds() []int {
	return []int{8, 12, 9, 11, 10, 8, 12, 9, 11, 10}
}

// costReviewerSetup seeds the test epic with the runs the run-cost tests compare, in a repository whose candidate adds a file to
// package p and whose project file lowers the gate floor to 5 seconds, so the gate is listed beside TestSlow. It returns the
// store, the epic as the store holds it with the contract's intent and one task in package p, the candidate and the seeded runs.
func costReviewerSetup(t *testing.T) (*store.Store, store.ChangeRow, string, runCostSeeded) {
	t.Helper()
	s := openRunStore(t)
	repo, base, _ := runCostRepo(t, "[run_cost]\ngate_floor = 5\n")
	nodeWrite(t, repo, "p/feature.txt", "candidate\n")
	nodeGit(t, repo, "add", "p/feature.txt")
	nodeGit(t, repo, "commit", "-q", "-m", "candidate in p")
	candidate := nodeGit(t, repo, "rev-parse", "HEAD")
	runCostSetup(t, s, repo, base, candidate)
	seeded := runCostSeed(t, s, repo)
	reviewWorkPrepare(t, s)
	epic := epicOf(t, s)
	epic.Intent = "Keep the test gate cheap as it grows."
	epic.Tasks = []store.ChangeTask{{Seq: 3, Title: "Add the p feature", Files: []string{"p/feature.txt"}}}
	return s, epic, candidate, seeded
}

// costReviewerStartOf returns the cost reviewer's step for epic at revision, from a runner over s, and fails the test on error.
func costReviewerStartOf(t *testing.T, s *store.Store, epic store.ChangeRow, revision string) enginehost.StepStart {
	t.Helper()
	runner := reviewWorkRunner(s, nil, &reviewWorkReviewers{}, nil)
	start, err := runner.costReviewerStart(context.Background(), epic, revision)
	if err != nil {
		t.Fatalf("costReviewerStart: %v", err)
	}
	return start
}

// TestRunCostReviewerJoinsOnlyWhenSlowdownsListed: the cost reviewer joins the epic's reviewers, with verify off, only when the
// review stored slowdowns that decode to at least one. A review with none keeps the epic's reviewers as they are.
func TestRunCostReviewerJoinsOnlyWhenSlowdownsListed(t *testing.T) {
	t.Parallel()
	own := []kinds.Reviewer{{Name: "security", Verify: true}, {Name: "tests", Verify: false}}
	listed, err := runcost.Encode([]runcost.Slowdown{
		{Gate: "lint", Package: "p", Test: "TestSlow", Added: 20 * time.Second},
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	joined := []kinds.Reviewer{own[0], own[1], {Name: runcost.ReviewerName, Verify: false}}
	cases := []struct {
		name      string
		slowdowns string
		want      []kinds.Reviewer
		wantErr   bool
	}{
		{name: "no slowdowns stored", slowdowns: "", want: own},
		{name: "an empty list stored", slowdowns: "[]", want: own},
		{name: "slowdowns listed", slowdowns: listed, want: joined},
		{name: "a malformed list", slowdowns: "{", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := reviewersWithCost(own, store.Review{Slowdowns: tc.slowdowns})
			if tc.wantErr {
				if err == nil {
					t.Errorf("reviewersWithCost = %+v, want an error for %q", got, tc.slowdowns)
				}
				return
			}
			if err != nil {
				t.Fatalf("reviewersWithCost: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("reviewers = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestRunCostReviewerPromptHoldsHistoryDiffCommandsAndIntent: the cost reviewer's step, started as the review's unit for it, has a
// prompt that holds the contract's intent, the newest costHistoryShown history samples of each slowdown with how many ran and
// their mean load, the seconds added, the base run, and the task whose files cover the slowdown's package with the line that
// points to its files and diff command, and no file list and no diff line. The unit is started through the cost reviewer, not
// through the reviewers.
func TestRunCostReviewerPromptHoldsHistoryDiffCommandsAndIntent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, epic, candidate, seeded := costReviewerSetup(t)
	fake := &reviewWorkReviewers{}
	runner := reviewWorkRunner(s, nil, fake, nil)
	unit := kinds.Unit{ID: "cost-unit", Part: "reviewer 1", Reviewer: runcost.ReviewerName}
	act := Action{Run: runAt(t, s, reviewNodeKind)}
	start, err := runner.reviewUnitStart(ctx, epic, act, unit)
	if err != nil {
		t.Fatalf("reviewUnitStart: %v", err)
	}
	if !start.ReadOnly || start.Workspace != epic.Repository || start.Revision != candidate {
		t.Fatalf("cost reviewer started at %q in %q (read-only %v), want read-only at %q in %q",
			start.Revision, start.Workspace, start.ReadOnly, candidate, epic.Repository)
	}
	if len(fake.calls) != 0 {
		t.Errorf("the reviewers started %+v, want the cost reviewer started on its own", fake.calls)
	}
	prompt := start.Prompt
	if !strings.Contains(prompt, epic.Intent) {
		t.Errorf("prompt lacks the intent %q:\n%s", epic.Intent, prompt)
	}
	ran := len(seeded.history)
	label := fmt.Sprintf("History, newest %d of %d (the mean, the deviation and the mean load cover all %d):",
		costHistoryShown, ran, ran)
	blocks := strings.Split(prompt, label)
	if len(blocks) < 2 {
		t.Fatalf("prompt lacks the history label %q:\n%s", label, prompt)
	}
	for _, block := range blocks[1:] {
		history, _, _ := strings.Cut(block, "\nMean ")
		if n := strings.Count(history, "\n- run "); n != costHistoryShown {
			t.Errorf("a block gives %d history samples, want the newest %d:\n%s", n, costHistoryShown, history)
		}
		if !strings.Contains(history, "\nHistory mean load: load not recorded") {
			t.Errorf("a block lacks the history's mean load:\n%s", history)
		}
	}
	shown := 0
	for i, id := range seeded.history {
		if strings.Contains(
			prompt,
			fmt.Sprintf("- run %d: %d.0 s, load not recorded", id, runCostHistorySeconds()[i]),
		) {
			shown++
		}
	}
	if shown != costHistoryShown {
		t.Errorf("prompt gives %d of the %d seeded history samples, want the newest %d", shown, ran, costHistoryShown)
	}
	for _, want := range []string{
		fmt.Sprintf("Candidate run %d: 30.0 s, load not recorded", seeded.candidate),
		fmt.Sprintf("Base run %d: 10.0 s, load not recorded", seeded.base),
		"Seconds added: 20.0 s.",
		"- task 3 \"Add the p feature\"\n" + costTasksPointer(epic.ID, epic.Base, candidate),
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "p/feature.txt") {
		t.Errorf("prompt lists task 3's file, want only the pointer to it:\n%s", prompt)
	}
	if strings.Index(prompt, "- task 3") < strings.LastIndex(prompt, "Tasks that touch it") {
		t.Errorf("prompt gives task 3 before the blocks end, want its files after them:\n%s", prompt)
	}
	for _, diffLine := range []string{"+++ b/p/feature.txt", "+candidate"} {
		if strings.Contains(prompt, diffLine) {
			t.Errorf("prompt holds the diff line %q, want no diff:\n%s", diffLine, prompt)
		}
	}
}

// TestRunCostReviewerGateHasOneMustNotPerSlowdown: the cost reviewer's gate is the reviewer's agent gate on the cost role's inline
// agent, with the limit of a reviewer and no must, and it holds one must_not per slowdown the epic lists at the revision: the
// gate's own run and TestSlow.
func TestRunCostReviewerGateHasOneMustNotPerSlowdown(t *testing.T) {
	t.Parallel()
	s, epic, candidate, _ := costReviewerSetup(t)
	start := costReviewerStartOf(t, s, epic, candidate)
	if start.AgentGate == nil {
		t.Fatal("start has no agent gate")
	}
	gate := start.AgentGate
	if gate.Agent != "orrery-reviewer-"+runcost.ReviewerName {
		t.Errorf("gate agent = %q, want the orrery reviewer agent of %s", gate.Agent, runcost.ReviewerName)
	}
	if gate.Limit != 1800*time.Second {
		t.Errorf("gate limit = %v, want 1800s", gate.Limit)
	}
	var agents map[string]map[string]any
	if err := json.Unmarshal([]byte(start.Agents), &agents); err != nil {
		t.Fatalf("agents %q is not JSON: %v", start.Agents, err)
	}
	if model := agents[gate.Agent]["model"]; model != costReviewerModel {
		t.Errorf("agent model = %v, want %s", model, costReviewerModel)
	}
	var musts, mustNots []string
	for _, assertion := range gate.Assertions {
		if assertion.Kind == gates.KindMust {
			musts = append(musts, assertion.Text)
		} else {
			mustNots = append(mustNots, assertion.Text)
		}
	}
	wantMustNots := []string{
		"The 20.0 s that lint (`make lint` on vermissian) adds over its history are not justified.",
		"The 20.0 s that TestSlow in p, run by lint (`make lint` on vermissian), " +
			"adds over its history are not justified.",
	}
	if len(musts) != 0 {
		t.Errorf("gate musts = %q, want none", musts)
	}
	if !reflect.DeepEqual(mustNots, wantMustNots) {
		t.Errorf("gate must_nots = %q, want %q", mustNots, wantMustNots)
	}
}

// TestRunCostReviewerRoleHoldsTheCriteria: the cost role names each cause that is not a justified slowdown, the rule for a justified
// one, the lean toward no, and the rule that it never edits.
func TestRunCostReviewerRoleHoldsTheCriteria(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Lean toward no",
		"sleeps or real-clock waits",
		"fixtures or setup heavier than the test needs",
		"setup repeated per test that could be shared",
		"a test duplicating coverage that already exists",
		"serial work that could run in parallel",
		"anything the diff does not explain",
		"A slowdown is justified only when it buys something the contract asked for",
		"no cheaper way gets that thing",
		"A slowdown that is not justified fails its must_not",
		"This reviewer never edits",
		"test_runner_requests",
	} {
		if !strings.Contains(runcost.Role, want) {
			t.Errorf("runcost.Role lacks %q", want)
		}
	}
}
