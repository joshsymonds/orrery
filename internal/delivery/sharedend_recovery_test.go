package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func recoveryClaim(t *testing.T, c *Controller, design, id string) (reuse.Reader, reuse.Result) {
	t.Helper()
	q := reuse.Request{Attempt: id, Principal: "project/design", Consumer: design + "/" + id + "/" + id}
	q.Inputs.Outputs = []reuse.Output{{Path: "report"}}
	if _, err := c.shared.Claim(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	return reuse.Reader{
		Principal: q.Principal,
		Consumer:  q.Consumer,
	}, reuse.Result{
		Attempt:   id,
		Launch:    1,
		Outcome:   reuse.Passed,
		Evidence:  reuse.Evidence{Execution: id, Text: "output", Ended: c.now()},
		Artifacts: uploads(c.flightDir(id), []reuse.Artifact{{Path: "report", Digest: pinned(digestBytes(nil))}}),
	}
}

func TestOfflineReplayRecovery(t *testing.T) {
	ctx := t.Context()
	f := claimedPair(t)
	reader, early := recoveryClaim(t, f.Controller, f.state(t).id, "early")
	dir := f.flightDir(early.Attempt)
	if err := os.MkdirAll(filepath.Join(dir, outputsDir), dirMode); err != nil {
		t.Fatal(err)
	}
	if err := mark(filepath.Join(dir, outputsDir), "report"); err != nil {
		t.Fatal(err)
	}
	if err := mark(dir, orderFile); err != nil {
		t.Fatal(err)
	}
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	request, err := readRecord[reuse.Request](f.spool(a), sharedFile)
	if err != nil {
		t.Fatal(err)
	}
	f.closeSharing(ctx)
	f.shared = nil
	if err = mark(dir, sharedFile); err != nil {
		t.Fatal(err)
	}
	if err = f.endShared(ctx, early); err != nil {
		t.Fatal(err)
	}
	if err = f.writeReceipt(dir, &receipt{Execution: early.Attempt}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, landedFile)
	if err = os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(".", path); err != nil {
		t.Fatal(err)
	}
	fl := &flight{}
	fl.Target.Host = "local"
	if err = persist(filepath.Join(f.spool(a), flightFile), fl); err != nil {
		t.Fatal(err)
	}
	result := reuse.Result{
		Attempt:  a.Execution,
		Launch:   1,
		Outcome:  reuse.Passed,
		Realized: request.Inputs,
		Evidence: reuse.Evidence{
			Execution:   a.Execution,
			Host:        "local",
			Observation: a.Id,
			Ended:       f.now(),
			Text:        "retained",
		},
	}
	if err = f.endShared(ctx, result); err != nil {
		t.Fatal(err)
	}
	if err = f.writeReceipt(f.spool(a), &receipt{Execution: a.Execution}); err != nil {
		t.Fatal(err)
	}
	// The first upload is unreadable until after startup. The later Join and
	// the producer's outstanding acknowledgment must still make progress.
	a.Ended = f.now().UnixMilli()
	if err = f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.Controller = f.restarted()
	timer := recoveryClock{delays: make(chan time.Duration, 2), fire: make(chan time.Time, 1)}
	f.intervals = timer
	retryCtx, cancel := context.WithCancel(ctx)
	defer func() { cancel(); f.wg.Wait() }()
	f.openSharing(retryCtx)
	got, err := f.shared.Receipt(ctx, reuse.Reader{Consumer: consumerOf(s.id, b), Principal: request.Principal})
	if err != nil || got.Kind != reuse.Join || got.Evidence.Text != "retained" || got.Outcome != reuse.Passed {
		t.Errorf("later Join: %+v %v", got, err)
	}
	if !exists(f.spool(a), collectedMark) || !exists(dir, landedFile) {
		t.Error("lost acknowledgment or pending upload")
	}
	if err = os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-guard:
		t.Fatal("no retry scheduled")
	case <-timer.delays:
	}
	timer.fire <- f.now()
	done := make(chan struct{})
	go func() { f.wg.Wait(); close(done) }()
	select {
	case <-guard:
		t.Fatal("replay stalled")
	case <-timer.delays:
		t.Fatal("replay failed again after restoring the upload")
	case <-done:
	}
	got, err = f.shared.Receipt(ctx, reader)
	if err != nil || got.Outcome != reuse.Passed || len(got.Artifacts) != 1 {
		t.Fatal(got, err)
	}
	if live, failure := f.shared.Live(); failure != nil || len(live) != 0 {
		t.Fatal(live, failure)
	}
}

type stagingFault struct{ fault error }

func (s stagingFault) Read([]byte) (int, error) { return 0, s.fault }

func TestResultStagingSpace(t *testing.T) {
	for _, fault := range []syscall.Errno{syscall.ENOSPC, syscall.EDQUOT, syscall.EIO} {
		t.Run(fault.Error(), func(t *testing.T) {
			ctx := t.Context()
			f := New(nil, nil, t.TempDir(), "local", slog.New(slog.DiscardHandler), nil)
			f.openSharing(ctx)
			defer f.closeSharing(ctx)
			reader, r := recoveryClaim(t, f, "design", "run")
			r.Artifacts[0].Open = func() (io.ReadCloser, error) {
				return io.NopCloser(stagingFault{&os.PathError{Op: "write", Path: "report", Err: fault}}), nil
			}
			err := f.tellResult(ctx, r)
			if fault == syscall.EIO {
				if !errors.Is(err, fault) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.shared.Receipt(ctx, reader)
			if err != nil || got.Outcome != reuse.Uncertain || got.Evidence.ExitCode != capture.NoExit ||
				got.Evidence.Limitation == "" ||
				len(got.Artifacts) != 0 {
				t.Fatal(got, err)
			}
		})
	}
}

type retrySource struct {
	hostexec.Host
	dir string
}

func (s retrySource) ReadRooted(context.Context, string, string) ([]byte, error) {
	if exists(s.dir, outputsDir) {
		return nil, syscall.ENOSPC
	}
	return []byte("data"), nil
}

func TestOutputRetryFitsOneCopy(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, outputsDir), dirMode); err != nil {
		t.Fatal(err)
	}
	a := &wire.CommandArtifact{Path: "report", Digest: digestBytes([]byte("data")), Size: 4}
	r := &receipt{Artifacts: []*wire.CommandArtifact{a}}
	o := &order{Outputs: []string{a.Path}}
	target := commandTarget{Host: retrySource{dir: dir}}
	if err := copyArtifacts(t.Context(), t.TempDir(), dir, "", o, target, r); err != nil {
		t.Fatal(err)
	}
	if r.Result.ExitCode != 0 || !exists(filepath.Join(dir, outputsDir), a.Path) {
		t.Fatal("lost original output")
	}
}
