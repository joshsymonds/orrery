package enginehost

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/largeepictest"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestLargeEpicPromptsEvidenceGatherer starts the gatherer of the large epic: 20 open briefs at one commit, one of each
// of its Requirements, the 30 captures started at that commit, and three earlier judged runs of each brief's item at an
// earlier commit, each with a judge reason of the length real ones have. The prompt lists each capture and each brief
// once, and stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsEvidenceGatherer(t *testing.T) {
	t.Parallel()
	repo, earlier := captureTestRepo(t)
	head := stepGitTestCommit(t, repo, map[string]string{"marker": "large\n"})
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, earlier)
	for n := 1; n <= largeepictest.BriefCount; n++ {
		for k := 1; k <= largeepictest.JudgedPerItem; k++ {
			gathererTestAddJudged(t, st, repo, gathererTestJudgedRun{
				id: fmt.Sprintf("judged-%02d-%d", n, k), item: largeepictest.RequirementID(n),
				phase: evidence.PhaseRed, commit: earlier, argv: largeepictest.CaptureArgv(n), verdict: "fails",
				reason: largeepictest.JudgeReason(n, k), created: int64(10*n + k),
			})
		}
	}
	for n := 1; n <= largeepictest.BriefCount; n++ {
		if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
			ID: fmt.Sprintf("brief-%02d", n), Epic: gathererTestEpic, Item: largeepictest.RequirementID(n),
			Revision: head, Phase: evidence.PhaseRed, Source: evidence.SourceCaptured, State: store.RunWaiting,
			Spec: largeepictest.BriefItem(n), Created: time.Unix(1_700_001_000, 0),
		}); err != nil {
			t.Fatalf("AddEvidenceRun brief-%02d: %v", n, err)
		}
	}
	for n := 1; n <= largeepictest.CaptureCount; n++ {
		if err := st.AddCapture(t.Context(), store.Capture{
			ID: fmt.Sprintf("capture-%02d", n), Epic: gathererTestEpic, Repository: repo, Step: "step",
			Role: captureRoleStep, Runner: localRunnerName, Commit: head,
			Argv: largeepictest.CaptureArgv(1 + (n-1)%largeepictest.BriefCount), Limit: 1800,
			Created: time.Unix(1_700_002_000+int64(n), 0),
		}); err != nil {
			t.Fatalf("AddCapture capture-%02d: %v", n, err)
		}
	}

	prompt, _ := onceStartedPrompt(t, st, &captureTestDeliveries{})
	for n := 1; n <= largeepictest.BriefCount; n++ {
		if c := strings.Count(prompt, fmt.Sprintf("  Brief brief-%02d:\n", n)); c != 1 {
			t.Errorf("prompt lists brief-%02d %d times, want once", n, c)
		}
	}
	for n := 1; n <= largeepictest.CaptureCount; n++ {
		if c := strings.Count(prompt, fmt.Sprintf("    capture-%02d: ", n)); c != 1 {
			t.Errorf("prompt lists capture-%02d %d times, want once", n, c)
		}
	}
	largeepictest.CheckSize(t, "evidence gatherer", prompt)
}
