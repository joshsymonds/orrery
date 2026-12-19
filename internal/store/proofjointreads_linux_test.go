package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/proof"
)

// blobOpens returns how many times each file in the evidence blob directory of s was opened while fn ran. The kernel
// queues an event for each open and close of a file in the watched directory during the call that makes it, in order,
// so the events before the test's own open of a sentinel after fn returns are exactly those of fn. Closes are watched
// too: each open of a file follows the close of the one before it, so the kernel never folds two opens into one event.
func blobOpens(t *testing.T, s *Store, fn func()) map[string]int {
	t.Helper()
	dir := s.proofReads.blobs
	const sentinel = "opens-counted"
	if err := os.WriteFile(filepath.Join(dir, sentinel), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	watch, err := inotify.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := watch.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err = watch.Add(dir, unix.IN_OPEN|unix.IN_CLOSE_NOWRITE); err != nil {
		t.Fatal(err)
	}
	fn()
	end, err := os.Open(filepath.Join(dir, sentinel))
	if err != nil {
		t.Fatal(err)
	}
	if err = end.Close(); err != nil {
		t.Fatal(err)
	}
	opens := make(map[string]int)
	for {
		events, readErr := watch.Read()
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, event := range events {
			if event.Mask&unix.IN_Q_OVERFLOW != 0 {
				t.Fatal("the blob watch overflowed and lost opens")
			}
			if event.Mask&unix.IN_OPEN == 0 || event.Mask&unix.IN_ISDIR != 0 {
				continue
			}
			if event.Name == sentinel {
				return opens
			}
			opens[event.Name]++
		}
	}
}

// One write that files an application with its review checks the applied result once for each of its records: the
// application's request, decision and result, and the review's request, decision and result. Each check asks the
// policy about every output the observation cites. Within that one transaction every check names the same blobs, so
// the write reads the bytes of each output once. A later transaction reads them again and refuses changed bytes.
func TestProofJointWriteReadsEachOutputOnce(t *testing.T) {
	const cited = 3
	f, in := manyOutputFixture(t, cited)
	e := prepareApplication(t, f, in)
	review := f.review(f.primary, e.Observation.Id, traceOK)
	review[0].GetRequest().GetReview().ApplicabilityId = in.Records[2].Id
	in.Records = append(in.Records, review...)
	outputs := observationOutputs(e.Observation.GetObservation())
	if len(outputs) != cited {
		t.Fatalf("observation cites %d outputs, want %d", len(outputs), cited)
	}
	// manyOutputs keeps the bytes of each output in the blob named by its digest.
	blob := func(out *proofOutput) string { return out.GetSha256() + ".json" }
	policy := new(outputPolicy)
	access := proof.Access{Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: policy}

	// The final byte check must veto the whole write. Repairing the file
	// then permits the very same batch to commit for the first time.
	changed := filepath.Join(f.store.proofReads.blobs, blob(outputs[1]))
	data, err := os.ReadFile(changed)
	if err != nil {
		t.Fatal(err)
	}
	upper := bytes.ToUpper(data)
	if bytes.Equal(upper, data) {
		t.Fatalf("blob %s has no letters to change: %q", changed, data)
	}
	if err = os.WriteFile(changed, upper, 0o600); err != nil {
		t.Fatal(err)
	}
	// A later missing blob must not mask the first corrupt output or
	// change the failure the controller reports between identical calls.
	missing := filepath.Join(f.store.proofReads.blobs, blob(outputs[2]))
	if err = os.Rename(missing, missing+".aside"); err != nil {
		t.Fatal(err)
	}
	_, err = f.store.AppendAuthorizedProofs(t.Context(), new(traceAccess).access(), in)
	if !errors.Is(err, proof.ErrIntegrity) || !strings.Contains(err.Error(), e.Observation.Id) ||
		!strings.Contains(err.Error(), outputs[1].GetName()) {
		t.Fatalf("expected the first damaged observation output, got %v", err)
	}
	if err = os.Rename(missing+".aside", missing); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(changed, data, 0o600); err != nil {
		t.Fatal(err)
	}

	written := blobOpens(t, f.store, func() {
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); err != nil {
			t.Fatal(err)
		}
	})
	asked := make(map[string]int)
	for _, name := range policy.names {
		asked[name]++
	}
	t.Logf("joint write of %d records: blob opens %v, output questions %v", len(in.Records), written, asked)
	for _, out := range outputs {
		if got := asked[out.GetName()]; got != len(in.Records) {
			t.Errorf("output %s authorized %d times in the write, want once for each of its %d records",
				out.GetName(), got, len(in.Records))
		}
		if got := written[blob(out)]; got != 1 {
			t.Errorf("bytes of output %s read %d times in one write, want 1", out.GetName(), got)
		}
	}
	if len(written) != cited {
		t.Errorf("write opened %d blobs, want the %d cited: %v", len(written), cited, written)
	}

	check := func() error {
		return f.store.CheckProofApplication(t.Context(), access, "writer", in.Records[2].Id, f.primary)
	}
	later := blobOpens(t, f.store, func() {
		if err := check(); err != nil {
			t.Fatal(err)
		}
	})
	for _, out := range outputs {
		if got := later[blob(out)]; got != 1 {
			t.Errorf("a later transaction read the bytes of output %s %d times, want 1", out.GetName(), got)
		}
	}

	if err = os.WriteFile(changed, upper, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = check(); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("bytes changed after the write were accepted by a later check: %v", err)
	}
}
