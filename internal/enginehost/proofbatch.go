package enginehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Batch only adjacent complete outputs. Reports, large streams, gaps and
// nested paths retain the existing individual collection path.
func outputBatch(outputs []*v1.ProofRecord_Output) []hostexec.RootedFile {
	var files []hostexec.RootedFile
	left := int64(hostexec.RootedChunkSize)
	for _, out := range outputs {
		if out.Size == nil || out.Sha256 == "" {
			break
		}
		f := hostexec.RootedFile{Name: out.Name, Size: out.GetSize()}
		left -= f.Charge()
		if left < 0 {
			break
		}
		files = append(files, f)
	}
	return files
}

func (check *physicalCheck) retainOutputs(
	ctx context.Context,
	root string,
	outputs []*v1.ProofRecord_Output,
	obs *v1.ProofRecord_Observation,
) error {
	reader, supported := check.capture.host.(hostexec.RootedBatchReader)
	for len(outputs) > 0 {
		var files []hostexec.RootedFile
		if supported {
			files = outputBatch(outputs)
		}
		n := max(1, len(files))
		window := outputs[:n]
		outputs = outputs[n:]
		if len(files) > 1 {
			batch, err := reader.ReadRootedBatch(ctx, root, files)
			if err != nil {
				return fmt.Errorf("project artifacts: %w", err)
			}
			if batch != nil {
				if keepErr := check.retainBatch(ctx, window, batch); keepErr != nil {
					return keepErr
				}
				continue
			}
		}
		// An older agent can be replaced during collection. Fall back
		// only for this window so the next one can use its replacement.
		if err := check.retainIndividually(ctx, root, window, obs); err != nil {
			return err
		}
	}
	return nil
}

func (check *physicalCheck) retainIndividually(
	ctx context.Context,
	root string,
	outputs []*v1.ProofRecord_Output,
	obs *v1.ProofRecord_Observation,
) error {
	for _, out := range outputs {
		if out.Integrity == proofMissing && out.Sha256 == "" {
			obs.Coverage.Gaps = append(obs.Coverage.Gaps, "missing artifact: "+out.Name)
			continue
		}
		kept, err := check.capture.keepProjectFile(ctx, root, out.Name, out, nil)
		if err != nil {
			return fmt.Errorf("project artifact: %w", err)
		}
		check.kept.Artifacts = append(check.kept.Artifacts, kept)
	}
	return nil
}

// Check the entire reply against the reviewed report before publishing.
// The blob store verifies preexisting bytes again on reattachment.
func (check *physicalCheck) retainBatch(ctx context.Context, outputs []*v1.ProofRecord_Output, data [][]byte) error {
	if len(data) != len(outputs) {
		return fmt.Errorf("%w: incomplete artifact batch", proof.ErrIntegrity)
	}
	for i, out := range outputs {
		if int64(len(data[i])) != out.GetSize() || fmt.Sprintf("%x", sha256.Sum256(data[i])) != out.Sha256 {
			return fmt.Errorf("%w: artifact %s size or digest mismatch", proof.ErrIntegrity, out.Name)
		}
	}
	for i, out := range outputs {
		hash, name, err := check.capture.blobs.putStream(
			evidenceExt(out.Name),
			out.GetSize(),
			func(tmp io.ReadWriteSeeker) (string, error) {
				if cancelErr := ctx.Err(); cancelErr != nil {
					return "", fmt.Errorf("publish: %w", cancelErr)
				}
				if _, writeErr := tmp.Write(data[i]); writeErr != nil {
					return "", fmt.Errorf("stage artifact: %w", writeErr)
				}
				return out.Sha256, nil
			},
		)
		if err != nil {
			return fmt.Errorf("stage %s: %w", out.Name, err)
		}
		check.kept.Artifacts = append(
			check.kept.Artifacts,
			store.EvidenceArtifact{Path: out.Name, State: artifactKept, Hash: hash, Blob: name, Size: out.GetSize()},
		)
	}
	return nil
}
