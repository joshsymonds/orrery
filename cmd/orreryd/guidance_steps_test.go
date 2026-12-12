package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// guidanceDaemonText is the owner's guidance file of the daemon test.
const guidanceDaemonText = "Prefer small, reviewed changes.\n"

// guidanceDaemonRepo returns a repository on main whose .orrery/guidance.md holds guidanceDaemonText, with origin's
// default branch recorded: refs/remotes/origin/main is at its HEAD, and refs/remotes/origin/HEAD names that ref.
func guidanceDaemonRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	buildWiringGit(t, dir, "init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, ".orrery"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".orrery", "guidance.md")
	if err := os.WriteFile(file, []byte(guidanceDaemonText), 0o644); err != nil {
		t.Fatal(err)
	}
	buildWiringGit(t, dir, "add", ".orrery/guidance.md")
	buildWiringGit(t, dir, "commit", "-q", "-m", "guidance")
	buildWiringGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	buildWiringGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return dir
}

// TestOwnerGuidance_DaemonSteps starts a judging step through the Steps orreryd builds, in a repository whose origin's
// default branch holds the owner's guidance, and checks the prompt the step stores ends with the guidance section.
func TestOwnerGuidance_DaemonSteps(t *testing.T) {
	t.Parallel()
	st, getenv, path := openEventWakeStore(t)
	repo := guidanceDaemonRepo(t)
	host := startFlowWakeStepsHost(t, st, getenv, path)

	id, err := host.steps.Start(t.Context(), enginehost.StepStart{
		Role:      "planner",
		Agent:     flowWakeStepsAgent,
		Agents:    flowWakeStepsAgents,
		Prompt:    flowWakeStepsPrompt,
		Schema:    flowWakeStepsSchema,
		Workspace: repo,
		ReadOnly:  true,
	})
	if err != nil {
		t.Fatalf("start judging step: %v", err)
	}
	if err := host.steps.Stop(t.Context(), id); err != nil {
		t.Fatalf("stop step %s: %v", id, err)
	}

	row, err := st.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("read step %s: %v", id, err)
	}
	if !strings.HasPrefix(row.Prompt, flowWakeStepsPrompt+"\n\n## Your owner's priorities\n") {
		t.Errorf("stored prompt does not open its guidance section after the step's prompt: %q", row.Prompt)
	}
	if !strings.HasSuffix(row.Prompt, "\n\n"+guidanceDaemonText) {
		t.Errorf("stored prompt does not end with the owner's guidance: %q", row.Prompt)
	}
}
