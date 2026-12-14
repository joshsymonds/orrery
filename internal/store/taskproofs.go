package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TaskProofRuns holds the current runs of one additional item, in AdditionalEvidence order.
type TaskProofRuns struct {
	Red, Green *EvidenceRun
}

// ProofRed returns the red run the current proof's reproduction is judged against.
func (task ChangeTask) ProofRed() *EvidenceRun {
	pos := task.Build.ProofPos
	if pos == 0 {
		return task.Red
	}
	if pos > int64(len(task.AdditionalRuns)) {
		return nil
	}
	return task.AdditionalRuns[pos-1].Red
}

// KeepProof records the run just decided. ProofRuns is the extra reds and greens, each a comma-separated list of
// hex ids (empty for a deferred proof), separated by '/'. Runs arrive in proof order; a new primary starts that phase's list over.
func (build *TaskBuild) KeepProof(id string) {
	reds, greens, _ := strings.Cut(build.ProofRuns, "/")
	if build.Stage == evidence.PhaseRed {
		if build.ProofPos == 0 {
			build.RedRun = id
			build.ProofRuns = ""
			return
		}
		reds = appendProof(reds, id, build.ProofPos)
	} else {
		if build.ProofPos == 0 {
			build.GreenRun = id
			greens = ""
		} else {
			greens = appendProof(greens, id, build.ProofPos)
		}
	}
	build.ProofRuns = strings.TrimSuffix(reds+"/"+greens, "/")
}

func appendProof(ids, id string, pos int64) string {
	if pos == 1 {
		return id
	}
	return ids + "," + id
}

// ClearGreenProofs begins a new attempt at the primary item, retaining the red runs at the base.
func (build *TaskBuild) ClearGreenProofs() {
	build.ProofPos = 0
	build.GreenRun = ""
	build.ProofRuns, _, _ = strings.Cut(build.ProofRuns, "/")
}

// loadProofRuns loads current primary and additional results against each proof's spec.
func loadProofRuns(ctx context.Context, queries *sqlcgen.Queries, task *ChangeTask) error {
	if task.Build.RedRun != "" {
		run, runErr := taskRunOf(ctx, queries, task.Build.RedRun)
		if runErr != nil {
			return fmt.Errorf("task %d red run: %w", task.Seq, runErr)
		}
		if evidence.Current(run.Spec, task.Evidence) {
			task.Red = &run
		}
	}
	if task.Build.GreenRun != "" {
		run, runErr := taskRunOf(ctx, queries, task.Build.GreenRun)
		if runErr != nil {
			return fmt.Errorf("task %d green run: %w", task.Seq, runErr)
		}
		if evidence.Current(run.Spec, task.Evidence) {
			task.Green = &run
		}
	}
	count := len(task.AdditionalEvidence)
	if task.Build.ProofPos < 0 || task.Build.ProofPos > int64(count) {
		return fmt.Errorf("task %d: proof position %d outside 0..%d", task.Seq, task.Build.ProofPos, count)
	}
	if count > 0 {
		task.AdditionalRuns = make([]TaskProofRuns, count)
	}
	reds, greens, _ := strings.Cut(task.Build.ProofRuns, "/")
	if err := task.loadProofPhase(ctx, queries, evidence.PhaseRed, reds); err != nil {
		return err
	}
	return task.loadProofPhase(ctx, queries, evidence.PhaseGreen, greens)
}

func (task ChangeTask) loadProofPhase(ctx context.Context, queries *sqlcgen.Queries, phase, ids string) error {
	if ids == "" {
		return nil
	}
	for pos, id := range strings.Split(ids, ",") {
		if pos >= len(task.AdditionalEvidence) {
			return fmt.Errorf("task %d: run %s has no additional proof", task.Seq, id)
		}
		if id == "" && task.AdditionalEvidence[pos].AfterRelease {
			continue
		}
		run, err := taskRunOf(ctx, queries, id)
		if err != nil {
			return fmt.Errorf("task %d additional %s run: %w", task.Seq, phase, err)
		}
		if run.Phase != phase || !evidence.Current(run.Spec, task.AdditionalEvidence[pos]) {
			continue
		}
		if phase == evidence.PhaseRed {
			task.AdditionalRuns[pos].Red = &run
		} else {
			task.AdditionalRuns[pos].Green = &run
		}
	}
	return nil
}

// UnitScope keeps reopened tasks independent of earlier generations.
func (task ChangeTask) UnitScope(epic string) string {
	if task.Generation == 0 {
		return epic
	}
	return fmt.Sprintf("%s/reopen-%d", epic, task.Generation)
}

// ProofScope anchors additional proofs to the primary red observation.
func (build *TaskBuild) ProofScope(scope string) string {
	if build.ProofPos == 0 {
		return scope
	}
	return fmt.Sprintf("%s/proof-%d/%s", scope, build.ProofPos, build.RedRun)
}

// ProofRunID is shared by the runner and the store before Decide links a run.
// The stored attempt participates even when the receiver already names try one.
func (task ChangeTask) ProofRunID(scope, phase string, attempt, rerun int64) string {
	item := task.RunItem(phase)
	data, err := json.Marshal(item)
	if err != nil {
		data = fmt.Appendf(nil, "%#v", item)
	}
	identity := fmt.Sprintf("orrery-build\x00%s\x00T%d\x00%s\x00%d\x00%d\x00%s",
		task.Build.ProofScope(scope), task.Seq, phase, attempt, rerun, proofHash(data))
	return proofHash([]byte(identity))[:32]
}
