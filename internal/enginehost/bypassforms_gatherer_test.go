package enginehost

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestBypassFormsGoneInGathererText gathers for an invented brief over an invented epic, with judged runs and captures
// at its commit, and checks the text the gatherer renders for it: the prompt, the brief's block and the judge bar that
// names the brief while it has no capture. None of them names an `orrery evidence` form. The prompt names each evidence
// tool it uses and the `orrery tool NAME` form that reaches it, and the bar names evidence_leave and its `orrery tool`
// form. The brief's block uses no tool.
func TestBypassFormsGoneInGathererText(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{
		".orrery/project.toml": captureTestProject, "runner.sh": captureTestRunnerScript,
	})
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestHistory(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	g := gathererTestRunner(t, st, &gathererTestSteps{}, &captureTestDeliveries{}, gathererTestRoles)
	ctx := t.Context()
	row, err := st.Epic(ctx, gathererTestEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	run, err := st.EvidenceRun(ctx, "brief-1")
	if err != nil {
		t.Fatalf("EvidenceRun: %v", err)
	}
	judged, err := g.judgedRuns(ctx, row.ID)
	if err != nil {
		t.Fatalf("judgedRuns: %v", err)
	}
	block, err := g.block(ctx, row, run, judged)
	if err != nil {
		t.Fatalf("block: %v", err)
	}
	prompt, err := g.prompt(ctx, row, []store.EvidenceRun{run}, nil)
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	bar := strings.Join(gathererBarLines([]store.EvidenceRun{run}), "\n")

	for _, text := range []struct {
		name, body string
		tools      []string
		reach      string
	}{
		{
			name: "prompt", body: prompt, reach: "`orrery tool NAME`",
			tools: []string{"evidence_capture", "evidence_captures", "evidence_attach", "evidence_leave", "evidence_get"},
		},
		{name: "brief block", body: block},
		{name: "judge bar", body: bar, reach: "`orrery tool evidence_leave`", tools: []string{"evidence_leave"}},
	} {
		if strings.Contains(text.body, "orrery evidence") {
			t.Errorf("%s names a removed `orrery evidence` form:\n%s", text.name, text.body)
		}
		for _, tool := range text.tools {
			if !strings.Contains(text.body, tool) {
				t.Errorf("%s does not name the evidence tool %s:\n%s", text.name, tool, text.body)
			}
		}
		if text.reach != "" && !strings.Contains(text.body, text.reach) {
			t.Errorf("%s does not name %s:\n%s", text.name, text.reach, text.body)
		}
	}
}
