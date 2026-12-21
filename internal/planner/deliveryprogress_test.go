package planner

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryProgressRecoveryPrompt(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	cfg := runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads))
	runner := runRunner(t, cfg)
	waitForStarts(t, steps, 1)
	steps.end("step-1", store.StepRow{End: "done", Result: validPlan})
	waitFor(t, &steps.changeNotice, "turn 1 succeeded", func() bool {
		return epicOf(t, s).Turns[0].State == "succeeded"
	})

	at := claimedAt().Add(22 * time.Hour)
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{ID: "repair", Epic: runnerEpicID, Role: "implementer", Task: "T1", Purpose: "Review T1"},
	}, at.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerQuestion(t.Context(), runnerEpicID, "answer", "use sqlite", 1,
		"sqlite", store.Maker{}, at); err != nil {
		t.Fatal(err)
	}
	runner.WaitTurns()
	cfg.Now = func() time.Time { return at }
	runRunner(t, cfg)
	waitForStarts(t, steps, 2)
	prompt := steps.started()[1].Prompt
	_, rest, ok := strings.Cut(prompt, "\n## Delivery progress\n")
	section, _, _ := strings.Cut(rest, "\n## ")
	if !ok || strings.Contains(prompt, "## Plan shape") || strings.Count(prompt, "## Delivery progress") != 1 {
		t.Fatal("recovery needs a single Delivery progress section replacing Plan shape")
	}
	for _, fact := range []string{"22h1m", "turn 1", "22h0m", "1 model step start", "implementer=1", "open=1"} {
		if !strings.Contains(section, fact) {
			t.Errorf("missing %q in %s", fact, section)
		}
	}
	if len(section) > 480 || len(steps.started()) != 2 {
		t.Fatalf("progress bytes %d, starts %d", len(section), len(steps.started()))
	}
}

func TestDeliveryProgressCompactAndActionable(t *testing.T) {
	t.Parallel()
	epic := promptSizeEpicAtTurn7()
	for i := range epic.Tasks {
		epic.Tasks[i].Status = taskOpen
		for j := range i {
			epic.Tasks[i].DependsOn = append(epic.Tasks[i].DependsOn, epic.Tasks[j].Seq)
		}
	}
	p, err := openRunnerStore(t).DeliveryProgress(t.Context(), epic, claimedAt())
	if err != nil {
		t.Fatal(err)
	}
	section := strings.Join(progressLines(p, epic.Tasks), "\n")
	if len(section) > 1024 || !strings.Contains(section, "change_get") {
		t.Errorf("dense graph needs a bounded index and lookup, got %d bytes", len(section))
	}
	for _, need := range []string{"Delivery progress", "owner can", "after_tasks", "plan_get", "retained",
		"revise_dependencies", `{"task":3,"depends_on":[6]}`, `"dependents":[{"task":2,"children":[1]}]`} {
		if !strings.Contains(fullPlannerRole(), need) {
			t.Errorf("missing progress guidance %q", need)
		}
	}
}
