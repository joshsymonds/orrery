package interpret

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/largeepictest"
	"github.com/joshsymonds/orrery/internal/store"
)

// largeStepGateTail is how much of each stream of a failed step gate the step loop keeps for its triage, the newest 8
// KiB (enginehost.stepCheckTail).
const largeStepGateTail = 8 << 10

// newestBytes returns the newest n bytes of text, all of it when it is shorter.
func newestBytes(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return text[len(text)-n:]
}

// checkLargeLedgerSection fails the test unless prompt's Open ledger items section lists whole the first
// largeepictest.LedgerListed of the 20 open items the epic reported, none of the 200 of the failing package, and counts
// all the others.
func checkLargeLedgerSection(t *testing.T, prompt, repository string) {
	t.Helper()
	section := ledgerSection(t, prompt)
	listed := largeepictest.LedgerListed
	if n := strings.Count(section, "\n- item "); n != listed {
		t.Errorf("Open ledger items section lists %d items, want %d", n, listed)
	}
	others := fmt.Sprintf("%d other open items of the failure ledger of %s are not listed here.",
		largeepictest.LedgerOpen-listed, repository)
	if !strings.Contains(section, others) {
		t.Errorf("Open ledger items section lacks %q", others)
	}
}

// TestLargeEpicPromptsNodeCheckTriage triages a failed Done gate of the large epic's ledger: 1,000 open items of which
// 200 are in the package the gate fails in and 20 the epic reported, and a gate output longer than the tails and key
// lines keep. The triage's prompt lists the first largeepictest.LedgerListed of the 20 whole and stays under 256 KiB,
// counted in bytes.
func TestLargeEpicPromptsNodeCheckTriage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	largeepictest.RecordLedger(t, w.s, runEpic, repository)
	stdout, stderr, keyLines := largeepictest.GateOutput()
	endCheckWith(t, w.s, workID(t, w.s, integrateBatch, "done 1"), store.NodeCheckEnd{
		Exit: 1, Stdout: stdout, Stderr: stderr, KeyLines: keyLines,
	})
	w.pass()

	prompt := w.triageAt(candidate).Prompt
	checkLargeLedgerSection(t, prompt, repository)
	largeepictest.CheckSize(t, "node-check triage", prompt)
}

// TestLargeEpicPromptsStepGateTriage triages a failed step gate of the large epic's ledger, whose tails hold the newest
// 8 KiB the step loop keeps of each stream. The triage's prompt lists the first largeepictest.LedgerListed of the 20
// reported items whole and stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsStepGateTriage(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, fmt.Sprintf("triage = %q\n", triageAgent)), "done",
		`{"status":"done","verdict":"change","evidence":"","citation":"--- FAIL: TestHotReattach (31.02s)",`+
			`"reason":"the change hangs the holder"}`)
	largeepictest.RecordLedger(t, rig.s, stepGateEpic, rig.repo)
	stdout, stderr, keyLines := largeepictest.GateOutput()
	failure := rig.failure()
	failure.Check.Stdout = newestBytes(stdout, largeStepGateTail)
	failure.Check.Stderr = newestBytes(stderr, largeStepGateTail)
	failure.Check.KeyLines = keyLines
	if _, err := rig.triage.TriageStepGate(context.Background(), failure); err != nil {
		t.Fatalf("TriageStepGate: %v", err)
	}

	prompt := onlyStepGateStart(t, rig.steps).Prompt
	checkLargeLedgerSection(t, prompt, rig.repo)
	largeepictest.CheckSize(t, "step-gate triage", prompt)
}

// TestLargeEpicPromptsReleaseIntegrator renders the release integrator's prompt of the large epic: 300 decisions, 40
// turns, its Requirements and tasks. The prompt stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsReleaseIntegrator(t *testing.T) {
	t.Parallel()
	w := newCleanWorld(t, nodeRequirements()...)
	w.pass()
	ctx := context.Background()
	row, err := w.s.Epic(ctx, runEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	merge := integratorMerge{repo: w.repo, worktree: w.worktree(), tip: w.tip, origin: w.origin}
	prompt, err := w.runner.integratorPrompt(
		ctx, hostexec.NewLocal(), largeepictest.Grow(row), store.EpicFlow{}, merge, kinds.ReleaseResult{},
		integratorFacts{},
	)
	if err != nil {
		t.Fatalf("integratorPrompt: %v", err)
	}
	largeepictest.CheckSize(t, "release integrator", prompt)
}

// TestLargeEpicPromptsClosureVerifier renders the closure verifier's prompt of a finding of the large epic: 300
// decisions, 40 turns, its Requirements and tasks. The prompt stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsClosureVerifier(t *testing.T) {
	t.Parallel()
	epic := largeepictest.Grow(rpEpic())
	prompt := closureStart(epic, "frozen111", "rev222", rpFinding(), "step-9", "verifier").Prompt
	largeepictest.CheckSize(t, "closure verifier", prompt)
}
