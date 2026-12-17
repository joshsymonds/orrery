package enginehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type batchProofHost struct {
	hostexec.Host
	batches, singles int
	tamper, legacy   bool
}

func (h *batchProofHost) ReadRootedChunk(ctx context.Context, root, path string, off, size int64) ([]byte, error) {
	h.singles++
	return h.Host.ReadRootedChunk(ctx, root, path, off, size)
}

func (h *batchProofHost) ReadRootedBatch(
	ctx context.Context,
	root string,
	files []hostexec.RootedFile,
) ([][]byte, error) {
	h.batches++
	if h.legacy && h.batches == 1 {
		return nil, nil
	}
	var result [][]byte
	for _, f := range files {
		data, err := h.Host.ReadRootedChunk(ctx, root, f.Name, 0, f.Size)
		if err != nil {
			return nil, err
		}
		result = append(result, data)
	}
	if h.tamper {
		result[0], result[1] = result[1], result[0]
	}
	return result, nil
}

func TestProofBatchTransfer(t *testing.T) {
	root := t.TempDir()
	report := new(v1.ProofRecord_Observation)
	for i := range 48 {
		name := fmt.Sprintf("file-%02d", i)
		b := []byte(name)
		if i == 2 {
			b = nil
		}
		if err := os.WriteFile(filepath.Join(root, name), b, 0600); err != nil {
			t.Fatal(err)
		}
		size := int64(len(b))
		report.Outputs = append(
			report.Outputs,
			&v1.ProofRecord_Output{
				Name:      name,
				Size:      &size,
				Sha256:    fmt.Sprintf("%x", sha256.Sum256(b)),
				Integrity: proofIntact,
			},
		)
	}
	for _, mode := range []string{"batch", "legacy", "tamper"} {
		t.Run(mode, func(t *testing.T) {
			h := &batchProofHost{Host: hostexec.NewLocal(), legacy: mode == "legacy", tamper: mode == "tamper"}
			check := physicalCheck{saved: ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "attempt"}},
				spec:    ProofCheck{exchange: &projectExchange{req: proof.RecipeRequest{Artifacts: root}}},
				capture: evidenceCapture{host: h, blobs: evidenceBlobs{dir: t.TempDir()}},
			}
			obs := &v1.ProofRecord_Observation{Coverage: &v1.ProofRecord_Coverage{}}
			err := check.keepProjectOutputs(t.Context(), report, obs, store.EvidenceArtifact{Path: "result"})
			if h.batches != 1 || (!h.legacy && h.singles != 0) {
				t.Errorf("%d batch reads, %d individual transfers for 48 small files", h.batches, h.singles)
			}
			if h.tamper {
				if err == nil || len(obs.Outputs) != 0 {
					t.Fatal("accepted reordered files")
				}
				return
			}
			if err != nil || len(check.kept.Artifacts) != 49 {
				t.Fatalf("kept %d: %v", len(check.kept.Artifacts), err)
			}
			for i, out := range report.Outputs {
				a := check.kept.Artifacts[i]
				if a.Path != out.Name || a.Hash != out.Sha256 || a.Size != out.GetSize() {
					t.Fatalf("wrong output %d", i)
				}
			}
		})
	}
}

// An agent can update after an old reply while a large report is collected.
// The next window should use its new capability without restarting the report.
func TestProofBatchTransferUpgrade(t *testing.T) {
	root := t.TempDir()
	payload := make([]byte, hostexec.RootedChunkSize/3)
	size := int64(len(payload))
	names := []string{"one", "two", "three", "four"}
	outputs := make([]*v1.ProofRecord_Output, 0, len(names))
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), payload, 0600); err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, &v1.ProofRecord_Output{
			Name: name, Size: &size, Sha256: fmt.Sprintf("%x", sha256.Sum256(payload)), Integrity: proofIntact,
		})
	}
	h := &batchProofHost{Host: hostexec.NewLocal(), legacy: true}
	check := physicalCheck{capture: evidenceCapture{host: h, blobs: evidenceBlobs{dir: t.TempDir()}}}
	if err := check.retainOutputs(t.Context(), root, outputs, new(v1.ProofRecord_Observation)); err != nil {
		t.Fatal(err)
	}
	if h.batches != 2 || h.singles != 2 || len(check.kept.Artifacts) != 4 {
		t.Fatalf("got %d batches, %d single reads and %d artifacts", h.batches, h.singles, len(check.kept.Artifacts))
	}
}
