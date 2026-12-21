package enginehost

import (
	"strings"
	"testing"
)

// TestGathererWeighsCost builds the prompt of a gatherer for invented briefs and runners. It checks that the prompt
// states the rules by which the gatherer weighs what a capture costs, shares captures, attaches to a capture already
// started and leaves a brief no command can show, and the tools that list captures, attach to them and leave briefs.
// It checks that the one-capture-per-distinct-command rule and the rule that a brief whose tests are not at its commit
// yet runs its capture argv as given are gone.
func TestGathererWeighsCost(t *testing.T) {
	t.Parallel()
	runners := []ProjectRunner{{
		Name: "fake", Argv: []string{"/bin/sh", "runner.sh"}, Note: "Runs the argv it is given.",
	}}
	blocks := []string{
		"Brief brief-a:\n  item: R3\n  phase: red\n  commit: 1a2b3c\n",
		"Brief brief-b:\n  item: R4\n  phase: green\n  commit: 4d5e6f\n",
	}
	prompt := gathererPrompt("weigh-epic", runners, nil, blocks)
	for _, want := range []string{
		"Estimate unfamiliar work in evidence_capture", "cores (fractional)", "memory and vram (peak bytes)", "gpus (whole devices)", "Revise from prior pairs", "actual minus submitted error and run_estimates",
		"  evidence_captures {\"commit\":\"SHA\"}: lists every capture at SHA, from every epic, " +
			"with its state (queued, running or ended) and the briefs it answers.",
		"  evidence_attach {\"capture\":\"CAPTURE\",\"briefs\":[\"RUN\",...]}: attaches a capture to the briefs it answers",
		"The capture may be queued or running as well as ended, such as an earlier one at a brief's commit: " +
			"a capture that has not ended joins its briefs, so it reaches them when it ends.",
		"  evidence_leave {\"briefs\":[\"RUN\",...],\"reason\":\"TEXT\"}: leaves each brief RUN without a capture, " +
			"with TEXT as the reason.",
		"  A command costs what it builds, not what it runs: a test-name filter still builds and links every package " +
			"its pattern names. Prefer a command scoped to the packages that hold the tests a conclusion names.",
		"  Briefs at one commit whose tests can run in one command may share one capture, such as `-run 'A|B'` over " +
			"their packages, since each brief is judged on its own tests.",
		"  Before starting a capture, look at the captures at the commit",
		"attach to one that shows the brief, queued or running, rather than start the same build again.",
		"  Captures at one commit take turns in one worktree.",
		"  A capture keeps only the newest 1 MiB of its stdout and of its stderr, so a shared command must keep " +
			"every brief's results within that.",
		"A brief whose item names artifacts needs a capture that keeps them, listed in its \"files\".",
		"  Choose a runner by its state as well as its note,",
		"When no command at the brief's commit can show it, leave the brief with evidence_leave, " +
			"and a reason that names the item and the judge's reason and says that the item's evidence needs amending.",
		"a capture may run any argv, not only the brief's capture argv.",
		"  When the tests a brief's conclusion names are not at its commit yet, as before its task is built or " +
			"before a later task adds them, the brief may take any capture that shows its tests are not there yet, " +
			"the cheapest the gatherer judges will show it, such as its capture argv narrowed to the packages it names.",
		"Such a brief is never left without a capture.",
		"Finish once every brief has a capture started, attached or joined, or is left with evidence_leave,",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, gone := range []string{
		"what you started, attached or joined",
		"one capture per distinct command",
		"run the brief's capture argv as given",
	} {
		if strings.Contains(prompt, gone) {
			t.Errorf("prompt holds the replaced rule %q:\n%s", gone, prompt)
		}
	}
}
