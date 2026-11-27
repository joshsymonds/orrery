package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errSizeRefused is the error sizeFailingHost's size reads fail with.
var errSizeRefused = errors.New("size read refused")

// sizeFailingHost is the local host, except that its first fails reads of a blob's size (git cat-file -s) fail with
// errSizeRefused, so a supplied read cannot keep its file until they are spent. A negative fails fails every size read.
type sizeFailingHost struct {
	hostexec.Host

	mu    *sync.Mutex
	fails *int
}

// Git fails a size read while fails are left, and runs every other call on the local host.
func (h sizeFailingHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if slices.Contains(call.Args, "-s") && slices.Contains(call.Args, "cat-file") {
		h.mu.Lock()
		failing := *h.fails != 0
		if *h.fails > 0 {
			*h.fails--
		}
		h.mu.Unlock()
		if failing {
			return nil, errSizeRefused
		}
	}
	return h.Host.Git(ctx, call)
}

// sizeFailingHosts resolves every host name to one host.
type sizeFailingHosts struct {
	host hostexec.Host
}

// Host returns the one host, whatever name it is asked for.
func (h sizeFailingHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// sizeErrorsHost is the local host, except that its size reads (git cat-file -s) fail with the errors of errs in turn,
// and run once errs is spent.
type sizeErrorsHost struct {
	hostexec.Host

	mu   *sync.Mutex
	errs *[]error
}

// Git fails a size read with the next error left, and runs every other call on the local host.
func (h sizeErrorsHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if slices.Contains(call.Args, "-s") && slices.Contains(call.Args, "cat-file") {
		h.mu.Lock()
		var err error
		if len(*h.errs) > 0 {
			err, *h.errs = (*h.errs)[0], (*h.errs)[1:]
		}
		h.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	return h.Host.Git(ctx, call)
}

// suppliedRetryRig is a supplied run of R1 that keeps out.txt, under an Evidence whose host fails its first size reads
// as fails gives and whose waits the test ends: the store, the Evidence, its waits, the repository and the stored run.
type suppliedRetryRig struct {
	st    *store.Store
	ev    *Evidence
	waits *evidenceRunWaits
	repo  string
	run   store.EvidenceRun
}

// suppliedRetrySetup returns the rig of a supplied green run whose host fails its first fails size reads, and whose
// judge holds.
func suppliedRetrySetup(t *testing.T, fails int) suppliedRetryRig {
	t.Helper()
	return suppliedRetrySetupOn(t, sizeFailingHost{Host: hostexec.NewLocal(), mu: &sync.Mutex{}, fails: &fails})
}

// suppliedRetrySetupOn returns the rig of a supplied green run read through host, whose judge holds.
func suppliedRetrySetupOn(t *testing.T, host hostexec.Host) suppliedRetryRig {
	t.Helper()
	repo := stepGitTestRepo(t)
	head := stepGitTestCommit(t, repo, map[string]string{"out.txt": "kept\n"})
	st := epicTestStore(t)
	supplied := evidence.Item{Supplied: []string{"out.txt"}, Conclusion: "the build passes", Judge: "reviewer"}
	evidenceRunSeed(t, st, repo, supplied, supplied)
	evidenceReadoptAdd(t, st, evidenceRecordRun, head, evidence.PhaseGreen, supplied)
	waits := newEvidenceRunWaits()
	ev := NewEvidence(EvidenceConfig{
		Store:    st,
		Steps:    &evidenceRunSteps{judges: []evidenceRunJudge{evidenceRunHolds()}},
		Hosts:    sizeFailingHosts{host: host},
		StateDir: t.TempDir(),
		After:    waits.after,
		Briefs:   st,
	})
	t.Cleanup(ev.Close)
	return suppliedRetryRig{st: st, ev: ev, waits: waits, repo: repo, run: evidenceRecordStored(t, st)}
}

// awaitWait waits until the drive whose end done signals begins a wait, and fails at once when the drive returns first.
func (r suppliedRetryRig) awaitWait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-r.waits.announced:
	case <-done:
		t.Fatal("the drive returned before it waited to read the files again")
	}
}

// drive drives the rig's run in the background and returns a channel closed once the drive returns.
func (r suppliedRetryRig) drive(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ev.drive(ctx, r.repo, r.run)
	}()
	return done
}

// TestEvidenceSuppliedReadFailureIsReadAgainAfterAWait drives a supplied run whose first read cannot keep its file. The
// run is not ended by it: it stays waiting with nothing recorded while the read waits, and once the wait ends the file
// is read again, kept and judged, so a read the machinery failed spends nothing.
func TestEvidenceSuppliedReadFailureIsReadAgainAfterAWait(t *testing.T) {
	t.Parallel()
	rig := suppliedRetrySetup(t, 1)

	done := rig.drive(t.Context())
	rig.awaitWait(t, done)
	waiting := evidenceRecordStored(t, rig.st)
	if waiting.State != store.RunWaiting || waiting.NotCaptured != "" || len(waiting.Artifacts) != 0 {
		t.Fatalf("run during the wait = state %q not captured %q artifacts %d, want waiting with nothing recorded",
			waiting.State, waiting.NotCaptured, len(waiting.Artifacts))
	}
	rig.waits.ticks <- time.Time{}
	<-done

	got := evidenceRecordStored(t, rig.st)
	if got.NotCaptured != "" || !evidenceRecordKeptOut(got) || got.Verdict != evidence.VerdictHolds || !got.Passed {
		t.Fatalf("run after the read again = not captured %q artifacts %+v verdict %q passed %t, "+
			"want out.txt kept, judged holds and passed", got.NotCaptured, got.Artifacts, got.Verdict, got.Passed)
	}
}

// TestEvidenceSuppliedReadFailingTheSameWayAgainEndsNotCaptured drives a supplied run whose every read cannot keep its
// file for the same reason. The second read after a wait fails the same way, so the run ends not captured with that
// reason and the fact that it failed as an earlier read did, and no judge starts.
func TestEvidenceSuppliedReadFailingTheSameWayAgainEndsNotCaptured(t *testing.T) {
	t.Parallel()
	rig := suppliedRetrySetup(t, -1)

	done := rig.drive(t.Context())
	rig.awaitWait(t, done)
	rig.waits.ticks <- time.Time{}
	<-done

	got := evidenceRecordStored(t, rig.st)
	if got.State != "ended" || !strings.HasPrefix(got.NotCaptured, "could not keep out.txt: ") ||
		!strings.Contains(got.NotCaptured, errSizeRefused.Error()) ||
		!strings.Contains(got.NotCaptured, "failed as an earlier read did") || got.Verdict != "" {
		t.Fatalf("run = state %q not captured %q verdict %q, want ended not captured with the repeated reason "+
			"and no verdict", got.State, got.NotCaptured, got.Verdict)
	}
	if len(rig.waits.announced) != 0 {
		t.Fatalf("%d more waits began, want the read to stop after the repeat", len(rig.waits.announced))
	}
}

// TestEvidenceSuppliedReadFailingAsAnEarlierReadEndsNotCaptured drives a supplied run whose reads fail three times: the
// first and the third the same way but for their waits and request ids, and the second otherwise. The second differs
// from every read before it, so it is read again; the third repeats the first, a read before the one before it, so the
// run ends not captured with the third's reason and that fact, and no third wait begins.
func TestEvidenceSuppliedReadFailingAsAnEarlierReadEndsNotCaptured(t *testing.T) {
	t.Parallel()
	errs := []error{
		errors.New("size read refused after 12s (request 0f8e2c1a-77b4-4c2e-9a51-3d1e0b6f9a10)"),
		errors.New("the object store is down"),
		errors.New("size read refused after 1m2.5s (request 9a0b1c2d-3e4f-4a5b-8c6d-7e8f9a0b1c2d)"),
	}
	rig := suppliedRetrySetupOn(t, sizeErrorsHost{Host: hostexec.NewLocal(), mu: &sync.Mutex{}, errs: &errs})

	done := rig.drive(t.Context())
	for range 2 {
		rig.awaitWait(t, done)
		rig.waits.ticks <- time.Time{}
	}
	<-done

	got := evidenceRecordStored(t, rig.st)
	if got.State != "ended" || !strings.Contains(got.NotCaptured, "size read refused after 1m2.5s") ||
		!strings.HasSuffix(got.NotCaptured, "; read again after a wait, it failed as an earlier read did, so orrery "+
			"reads it no more") || got.Verdict != "" {
		t.Fatalf("run = state %q not captured %q verdict %q, want ended not captured with the third reason, the "+
			"repeat, and no verdict", got.State, got.NotCaptured, got.Verdict)
	}
	if len(rig.waits.announced) != 0 {
		t.Fatalf("%d more waits began, want the read to stop after the repeat", len(rig.waits.announced))
	}
}
