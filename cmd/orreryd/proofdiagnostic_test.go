package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type failedLintPlacement struct{ *siblingPlacement }

const lintFinding = "example.go:32:6: unused variable"

func (p failedLintPlacement) Observe(
	ctx context.Context,
	a proof.RunAuthority,
	work proof.RunWork,
	retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if work.Source.Inputs.Receiver.Obligation != "lintDebug" {
		return p.siblingPlacement.Observe(ctx, a, work, retain)
	}
	// The wrapper exited zero. Its inner command failed and the mixed
	// observation was retained without a corresponding progress row.
	attempt := work.Attempt
	data := []byte("Authorization: Bearer EXAMPLEBEARERTOKEN\n" + lintFinding + "\n")
	size := int64(len(data))
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	artifact := store.EvidenceArtifact{
		Path:  "000001-stdout",
		State: "kept",
		Hash:  hash,
		Blob:  hash + ".log",
		Size:  size,
	}
	path, pathErr := store.Path(p.getenv)
	if pathErr != nil {
		return nil, pathErr
	}
	if err := os.WriteFile(
		filepath.Join(filepath.Dir(path), "evidence", "blobs", artifact.Blob),
		data,
		0600,
	); err != nil {
		return nil, err
	}
	end := store.EvidenceCapture{At: routingNow(), Artifacts: []store.EvidenceArtifact{artifact}}
	if err := p.st.KeepProofCapture(
		ctx,
		work.Fence,
		[]byte("placement"),
		attempt.Capture,
		work.WardenRequest,
		end,
	); err != nil {
		return nil, err
	}
	out := &v1.ProofRecord_Output{
		Run:       attempt.Run,
		Kind:      "artifact",
		Name:      artifact.Path,
		Sha256:    hash,
		Size:      &size,
		Integrity: v1.ProofRecord_OUTCOME_SUCCEEDED,
	}
	member := &v1.ProofRecord_Member{
		Name:    "lintDebug",
		Witness: "lintDebug",
		State:   v1.ProofRecord_OUTCOME_FAILED,
		Reason:  "exit status 1",
		Outputs: []*v1.ProofRecord_Output{out},
	}
	obs := &v1.ProofRecord_Observation{
		AttemptId:  attempt.AttemptId,
		ManifestId: attempt.ManifestId,
		Integrity:  v1.ProofRecord_OUTCOME_MIXED,
		ExitCode:   new(int32),
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "reported",
			Basis:   attempt.AttemptId,
			Members: []string{member.Name},
			Gaps:    []string{"recipe exit 1"},
		},
		Members: []*v1.ProofRecord_Member{member},
		Outputs: member.Outputs,
		Digest:  hash,
	}
	rec := &proof.Record{
		Version:   proof.Version,
		Id:        "mixed-lint",
		RequestId: work.Source.RequestID,
		Scope:     work.Source.Inputs.Receiver.Scope,
		State:     v1.ProofRecord_OUTCOME_FAILED,
		Reason:    "controlled lint",
		Payload:   &v1.ProofRecord_Observation_{Observation: obs},
	}
	if err := retain(rec); err != nil {
		return nil, err
	}
	return &v1.ProofRecord_Executed{Attempt: attempt, ObservationIds: []string{rec.Id}}, nil
}

func TestWriterMissingProgressSurfacesRetainedLint(t *testing.T) {
	b, gate, plan, sibling := writerTaskGate(t, nil)
	sibling.hold = ""
	b.driver.Runs.Services.Executor = failedLintPlacement{sibling}
	// A step label without a live session cannot acquire the actor's access.
	if _, err := b.build.stages.RequireTaskProof(
		t.Context(),
		gate,
		plan,
	); !errors.Is(err, proof.ErrMissingProgress) ||
		strings.Contains(err.Error(), lintFinding) {
		t.Fatalf("unregistered writer: %v", err)
	}
	session := store.EngineAdd{ID: gate.Step, Dir: plan.Spec.Repository, Kind: store.KindStep}
	if err := b.st.ApplyEngine(t.Context(), []store.EngineOp{session}, routingNow()); err != nil {
		t.Fatal(err)
	}
	for pass := range 2 {
		key, err := b.build.stages.RequireTaskProof(t.Context(), gate, plan)
		if key == "" || !errors.Is(err, proof.ErrMissingProgress) {
			t.Fatalf("pass %d: expected missing progress: %v", pass, err)
		}
		for _, want := range []string{"lintDebug", "mixed-lint", "000001-stdout", lintFinding} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("pass %d: missing %q in %v", pass, want, err)
			}
		}
		if strings.Contains(err.Error(), "EXAMPLEBEARERTOKEN") || strings.Contains(err.Error(), "no lint findings") ||
			sibling.offered["lintDebug"] != 1 {
			t.Fatalf("wrong scope or repeated launch: %v, %v", err, sibling.offered)
		}
	}
}
