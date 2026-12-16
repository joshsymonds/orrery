package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Refuse unbounded host replies. The result and the member must both use
// the proof path, while ordinary evidence keeps its original limit.
type boundedProjectHost struct{ hostexec.Host }

func (boundedProjectHost) ReadRooted(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("unbounded file RPC")
}

func TestReviewedOutputLarge(t *testing.T) {
	t.Run("whole", func(t *testing.T) {
		testLargeExchange(t, "go-whole", "check", "coverage.out", "coverage-profile", "profile")
	})
	t.Run("selected", func(t *testing.T) {
		testLargeExchange(t, "go-selected", "check-changed", "selected-race.jsonl", "selected-race", "stdout")
	})
}

func testLargeExchange(t *testing.T, recipe, phase, name, member, kind string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	root := filepath.Join(dir, "outputs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}

	raw := make([]byte, evidenceCaptureArtifactCap+17)
	raw[len(raw)-1] = 42
	if err := os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	size := int64(len(raw))
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	output := &v1.ProofRecord_Output{
		Run:       "attempt",
		Name:      name,
		Kind:      kind,
		Sha256:    hash,
		Size:      &size,
		Integrity: proofIntact,
	}
	x := &projectExchange{req: proof.RecipeRequest{
		AttemptID: "attempt",
		Base:      "base",
		Phase:     phase,
		Artifacts: root,
		Manifest: &v1.ProofRecord_Manifest{
			Recipe: recipe, Digest: "digest",
		},
		Expected: []proof.RecipeExpected{{Member: member, Witness: member}},
	}}
	report := &v1.ProofRecord_Observation{
		AttemptId:  "attempt",
		ManifestId: "digest",
		Integrity:  proofMixed,
		Truncated:  true,
		Coverage:   &v1.ProofRecord_Coverage{Basis: "base", Kind: phase, Gaps: []string{"failed test"}},
		Outputs:    []*v1.ProofRecord_Output{output},
		Members: []*v1.ProofRecord_Member{
			{
				Name:    member,
				Witness: member,
				State:   v1.ProofRecord_OUTCOME_FAILED,
				Outputs: []*v1.ProofRecord_Output{output},
			},
		},
	}
	result, err := json.Marshal(
		proof.RecipeResult{
			Version:     proof.Version,
			Phase:       x.req.Phase,
			Manifest:    x.req.Manifest,
			Expected:    x.req.Expected,
			Observation: report,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	result = append(result, make([]byte, evidenceCaptureArtifactCap)...)
	for i := len(result) - evidenceCaptureArtifactCap; i < len(result); i++ {
		result[i] = ' '
	}
	if err = os.WriteFile(filepath.Join(dir, "result"), result, 0600); err != nil {
		t.Fatal(err)
	}
	check := physicalCheck{
		spec:        ProofCheck{exchange: x},
		exchangeDir: dir,
		capture: evidenceCapture{
			host:  boundedProjectHost{hostexec.NewLocal()},
			blobs: evidenceBlobs{dir: t.TempDir()},
		},
		saved: ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "run"}},
	}
	ordinary, err := check.capture.keepArtifact(ctx, root, root, name)
	if err != nil || ordinary.State != artifactOverCap {
		t.Fatalf("ordinary capture %#v %v", ordinary, err)
	}
	obs := &v1.ProofRecord_Observation{AttemptId: "attempt", Coverage: &v1.ProofRecord_Coverage{}}
	if err = check.projectObservation(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if len(check.kept.Artifacts) != 2 || len(obs.Outputs) != 2 || !obs.Truncated || obs.Integrity != proofMixed ||
		len(obs.Members) != 1 ||
		obs.Members[0].Witness != member || obs.Members[0].State != v1.ProofRecord_OUTCOME_FAILED ||
		len(obs.Coverage.Gaps) != 1 {
		t.Fatal("lost report, gaps or failure")
	}
	for _, a := range check.kept.Artifacts {
		want := raw
		if a.Path == "result" {
			want = result
		}
		data, readErr := check.capture.blobs.read(a.Blob)
		if readErr != nil || a.State != artifactKept || a.Hash != fmt.Sprintf("%x", sha256.Sum256(want)) ||
			a.Size != int64(len(want)) ||
			sha256.Sum256(data) != sha256.Sum256(want) {
			t.Fatalf("artifact %v: %v", a, readErr)
		}
	}
	raw[0] = 99
	if err = os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = check.projectObservation(ctx, obs); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("tamper: %v", err)
	}
}

type interruptedProjectHost struct {
	hostexec.Host
	short bool
}

func (h interruptedProjectHost) ReadRootedChunk(
	ctx context.Context,
	root, path string,
	offset, size int64,
) ([]byte, error) {
	if offset == 0 {
		return h.Host.ReadRootedChunk(ctx, root, path, offset, size)
	}
	if h.short {
		return nil, nil
	}
	return nil, context.Canceled
}

func TestReviewedOutputInterrupted(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	data := make([]byte, hostexec.RootedChunkSize+1)
	size := int64(len(data))
	output := &v1.ProofRecord_Output{Size: &size, Sha256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err := os.WriteFile(filepath.Join(root, "profile"), data, 0600); err != nil {
		t.Fatal(err)
	}
	c := evidenceCapture{blobs: newTestBlobs(t)}
	for _, short := range []bool{true, false} {
		c.host = interruptedProjectHost{Host: hostexec.NewLocal(), short: short}
		want := context.Canceled
		if short {
			want = proof.ErrIntegrity
		}
		if _, err := c.keepProjectFile(ctx, root, "profile", output, nil); !errors.Is(err, want) {
			t.Fatalf("interrupted read: %v", err)
		}
		if files, err := os.ReadDir(c.blobs.dir); err != nil || len(files) != 0 {
			t.Fatalf("partial publication: %v %v", files, err)
		}
	}
	c.host = hostexec.NewLocal()
	first, err := c.keepProjectFile(ctx, root, "profile", output, nil)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := c.blobs.path(first.Blob)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.keepProjectFile(ctx, root, "profile", output, nil)
	if err != nil || first.Blob != again.Blob {
		t.Fatalf("reattach: %v %v", again, err)
	}
	if after, statErr := os.Stat(dest); statErr != nil || !os.SameFile(before, after) {
		t.Fatal("replaced evidence")
	}
	data[0] = 1
	if err = os.WriteFile(dest, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.keepProjectFile(ctx, root, "profile", output, nil); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("corrupt existing blob: %v", err)
	}
}

func TestReviewedOutputBounds(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "empty"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("empty", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	c := evidenceCapture{blobs: newTestBlobs(t), host: hostexec.NewLocal()}
	size := int64(0)
	output := &v1.ProofRecord_Output{Size: &size, Sha256: fmt.Sprintf("%x", sha256.Sum256(nil))}
	for _, name := range []string{"link", "../empty", "."} {
		if _, err := c.keepProjectFile(t.Context(), dir, name, output, nil); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := c.keepProjectFile(t.Context(), dir, "empty", output, nil); err != nil {
		t.Fatal(err)
	}
	size++
	if _, err := c.keepProjectFile(t.Context(), dir, "empty", output, nil); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("false size: %v", err)
	}
}
