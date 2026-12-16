package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// outputNamed returns the one referenced output with the given logical name.
func outputNamed(t *testing.T, obs *v1.ProofRecord_Observation, name string) *v1.ProofRecord_Output {
	t.Helper()
	var found *v1.ProofRecord_Output
	for _, ref := range obs.Outputs {
		if ref.Name == name {
			if found != nil {
				t.Fatalf("output %s referenced twice", name)
			}
			found = ref
		}
	}
	if found == nil {
		t.Fatalf("output %s not referenced", name)
	}
	return found
}

// TestGoOutputsPublishFlatNames pins the stable logical names of a go-selected run with its budget. Each name is a
// single file name directly under the attempt's Artifacts root, no name is referenced twice (the CPU record in
// particular), and the bytes there match the recorded size and digest.
func TestGoOutputsPublishFlatNames(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, "selected-race", "selected-budget", "selected-sockets")
	obs := fx.run(t)
	wantGo(t, obs, "selected-budget", goOK)
	want := []string{
		"reap-test-tmux", "reap-test-tmux.stderr",
		"reap-test-holders", "reap-test-holders.stderr",
		"selected-race.jsonl", "selected-race.jsonl.stderr",
		"selected-budget", "selected-budget.stderr",
		"test-budget.record", "test-budget.lines",
	}
	names := make([]string, 0, len(obs.Outputs))
	for _, ref := range obs.Outputs {
		names = append(names, ref.Name)
		if !flatMemberName(ref.Name) {
			t.Errorf("output %q is not a flat member file name", ref.Name)
		}
		data, err := os.ReadFile(filepath.Join(fx.req.Artifacts, ref.Name))
		if err != nil {
			t.Fatalf("%s: %v", ref.Name, err)
		}
		if ref.GetSize() != int64(len(data)) || ref.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Errorf("%s: recorded size and digest do not match its bytes", ref.Name)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("outputs %v, want %v", names, want)
	}
}

// TestGoBatchLeavesOnlyRetainedOutputs: after a batch, whether its command passed or failed, the attempt's Artifacts
// root holds only the flat files its observation references, each private, and no scratch directory. The fleet
// reads that root as a closed set, so anything else there is refused.
func TestGoBatchLeavesOnlyRetainedOutputs(t *testing.T) {
	for _, fail := range []bool{false, true} {
		fx := newBatchFixture(t, selectedRecipe, "selected-race", "selected-budget", "selected-sockets")
		fx.fail = fail
		obs := fx.run(t)
		referenced := map[string]bool{}
		for _, ref := range obs.Outputs {
			referenced[ref.Name] = true
		}
		entries, err := os.ReadDir(fx.req.Artifacts)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			if !entry.Type().IsRegular() || !referenced[entry.Name()] {
				t.Fatalf("fail=%v: %s left in the artifacts root", fail, entry.Name())
			}
			if info.Mode().Perm() != privateMode {
				t.Errorf(
					"fail=%v: %s published with mode %o, want %o",
					fail, entry.Name(), info.Mode().Perm(), privateMode,
				)
			}
			delete(referenced, entry.Name())
		}
		if len(referenced) != 0 {
			t.Fatalf("fail=%v: referenced outputs missing: %v", fail, referenced)
		}
	}
}

// TestGoOutputsRefuseExistingFile: an output name already held under the Artifacts root is never overwritten. The
// retained stream is refused as an error, its reference is not recorded as present, and the earlier bytes stay.
func TestGoOutputsRefuseExistingFile(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, "selected-race")
	fx.req.Artifacts = t.TempDir()
	const earlier = "earlier bytes"
	path := filepath.Join(fx.req.Artifacts, "selected-race.jsonl")
	if err := os.WriteFile(path, []byte(earlier), privateMode); err != nil {
		t.Fatal(err)
	}
	obs := fx.attempt(t)
	wantGo(t, obs, "selected-race", goFailed)
	if data, err := os.ReadFile(path); err != nil || string(data) != earlier {
		t.Fatalf("existing output changed to %q (%v)", data, err)
	}
	ref := outputNamed(t, obs, "selected-race.jsonl")
	if ref.Integrity == goOK || ref.Sha256 != "" || ref.Size != nil {
		t.Fatalf("refused output recorded as present: %v", ref)
	}
}

// TestGoOutputsDoNotFollowSymlinks: a symbolic link at an output name is never followed, whether its target exists
// or not, so no bytes reach the target and the link itself stays.
func TestGoOutputsDoNotFollowSymlinks(t *testing.T) {
	for _, existing := range []bool{true, false} {
		fx := newBatchFixture(t, selectedRecipe, "selected-race")
		fx.req.Artifacts = t.TempDir()
		target := filepath.Join(t.TempDir(), "outside")
		if existing {
			if err := os.WriteFile(target, []byte("outside"), privateMode); err != nil {
				t.Fatal(err)
			}
		}
		link := filepath.Join(fx.req.Artifacts, "selected-race.jsonl")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		obs := fx.attempt(t)
		wantGo(t, obs, "selected-race", goFailed)
		if data, err := os.ReadFile(target); existing && (err != nil || string(data) != "outside") {
			t.Fatalf("symlink target changed to %q (%v)", data, err)
		} else if !existing && err == nil {
			t.Fatalf("symlink target created with %q", data)
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink replaced: %v %v", info, err)
		}
		if ref := outputNamed(t, obs, "selected-race.jsonl"); ref.Integrity == goOK {
			t.Fatalf("symlinked output recorded as present: %v", ref)
		}
	}
}

// TestGoPublishCopyFailureLeavesNoPartial: a copy that fails after its exclusive create removes the partial file it made,
// so no truncated bytes stay under the logical name.
func TestGoPublishCopyFailureLeavesNoPartial(t *testing.T) {
	scratch, artifacts := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(scratch, "unreadable"), 0700); err != nil {
		t.Fatal(err)
	}
	files, err := os.OpenRoot(scratch)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	published, err := os.OpenRoot(artifacts)
	if err != nil {
		t.Fatal(err)
	}
	defer published.Close()
	b := goRun{files: files, published: published}
	if _, _, err := b.publish("unreadable"); err == nil {
		t.Fatal("copy of a directory published")
	}
	if _, err := os.Lstat(filepath.Join(artifacts, "unreadable")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial output left behind: %v", err)
	}
}
