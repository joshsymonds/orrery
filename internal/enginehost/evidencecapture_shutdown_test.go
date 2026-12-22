package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// shutdownCaptureID is the id of the capture each shutdown test runs. Its argv logs one line, writes out.txt, which it
// keeps, and exits 0.
const shutdownCaptureID = "C1"

// captureShutdown is a repository with one stored capture at commit, over which a test builds a Captures for each host.
type captureShutdown struct {
	st           captureTestStore
	rig          captureTestRig
	clock        *turnsClock
	repo, commit string
	log          string
}

func newCaptureShutdown(t *testing.T) captureShutdown {
	t.Helper()
	repo := stepGitTestRepo(t)
	commit := stepGitTestCommit(t, repo, map[string]string{"marker": "head\n"})
	st := captureTestStore{Store: epicTestStore(t)}
	captureTestSeed(t, st, repo, commit)
	return captureShutdown{
		st: st, rig: captureTestNewRig(t, st, fakeSystemdRunPath(t)), clock: &turnsClock{at: resumeTestAt(0)},
		repo: repo, commit: commit, log: filepath.Join(t.TempDir(), "log"),
	}
}

// argv is the command of the shutdown tests' capture.
func (s captureShutdown) argv() []string {
	return []string{"/bin/sh", "-c", "echo ran >> " + s.log + "; echo kept > out.txt; echo logged"}
}

// on returns a Captures over the capture's store and directories whose every host is host, as a restarted orreryd has.
func (s captureShutdown) on(t *testing.T, host hostexec.Host) *Captures {
	t.Helper()
	c := NewCaptures(CapturesConfig{
		Store: s.st, Steps: s.rig.steps, Hosts: oneHost{host: host}, Pools: s.rig.pools, Environ: s.rig.environ,
		StateDir: s.rig.stateDir, GateStateDir: s.rig.gateRoot, GateScope: s.rig.scope, Now: s.clock.now,
		NewTimer: turnsTimer,
	})
	t.Cleanup(c.Close)
	return c
}

// requireKept fails the test unless the stored capture kept its log and out.txt.
func (s captureShutdown) requireKept(t *testing.T) store.Capture {
	t.Helper()
	got := captureTestStored(t, s.st, shutdownCaptureID)
	if got.State != "ended" || got.Exit != 0 || got.LogHash == "" || len(got.Artifacts) != 1 ||
		got.Artifacts[0].State != artifactKept {
		t.Fatalf("stored capture = %+v, want ended with exit 0, its log and out.txt kept", got)
	}
	return got
}

// TestCapturesCloseEndsTheRetirementOfAWorktree closes the captures while a host that does not answer is asked to remove
// the worktree of a capture that ended. Close returns, what the capture kept is stored, and its pending work stays open, so
// a restart whose host answers removes the worktree and then records that work's end, without running the capture again.
func TestCapturesCloseEndsTheRetirementOfAWorktree(t *testing.T) {
	t.Parallel()
	s := newCaptureShutdown(t)
	resumeTestRow(t, s.st, shutdownCaptureID, s.repo, s.commit, resumeTestAt(1), s.argv(), []string{"out.txt"})
	host := newCloseSilentHost(callWorktreeRemove)
	c := s.on(t, host)
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked

	c.Close()

	ended := s.requireKept(t)
	if ended.NotCaptured != "" {
		t.Errorf("not captured = %q, want the capture kept as it ended", ended.NotCaptured)
	}
	if captureEndRecorded(t.Context(), s.st, shutdownCaptureID) {
		t.Error("the capture's work ended with its worktree not retired, so no restart would retire it")
	}
	worktree := captureWorktreePath(c.captures.worktrees, s.repo, s.commit)
	if _, err := os.Lstat(worktree); err != nil {
		t.Fatalf("worktree the host never removed: %v, want it left", err)
	}
	granted := len(s.rig.pools.requested())

	c = s.on(t, hostexec.NewLocal())
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	captureTestIdle(t, c)
	if !captureEndRecorded(t.Context(), s.st, shutdownCaptureID) {
		t.Error("the capture's work has no end after the restart")
	}
	if _, err := os.Lstat(worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree after the restart: %v, want it removed", err)
	}
	if n := len(s.rig.pools.requested()); n != granted {
		t.Errorf("grant requests after the restart = %d, want the %d made before it", n, granted)
	}
	if n := evidenceReadoptLines(t, s.log); n != 1 {
		t.Errorf("the capture ran %d times, want once", n)
	}
	if again := s.requireKept(t); again.LogHash != ended.LogHash || again.Artifacts[0].Hash != ended.Artifacts[0].Hash {
		t.Errorf("capture after the restart = %+v, want what it kept before, %+v", again, ended)
	}
}

// TestCapturesCloseEndsTheClearOfAnUnlaunchedWorktree closes the captures while a host that does not answer is asked to
// clear the worktree an earlier build left under the id of a capture with no grant. Close returns with the capture still
// running, and a restart whose host answers clears the worktree and runs the capture once.
func TestCapturesCloseEndsTheClearOfAnUnlaunchedWorktree(t *testing.T) {
	t.Parallel()
	s := newCaptureShutdown(t)
	resumeTestRow(t, s.st, shutdownCaptureID, s.repo, s.commit, resumeTestAt(1), s.argv(), []string{"out.txt"})
	host := newCloseSilentHost(callWorktreeRemove)
	c := s.on(t, host)
	own := filepath.Join(c.captures.worktrees, shutdownCaptureID)
	if err := addStepWorktree(t.Context(), hostexec.NewLocal(), s.repo, own, s.commit); err != nil {
		t.Fatalf("add the worktree an earlier build left: %v", err)
	}
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked

	c.Close()

	if got := captureTestStored(t, s.st, shutdownCaptureID); got.State != "running" || got.Grant != "" {
		t.Fatalf("stored capture after Close = %+v, want it running with no grant", got)
	}
	if n := len(s.rig.pools.requested()); n != 0 {
		t.Fatalf("grant requests after Close = %d, want none", n)
	}

	c = s.on(t, hostexec.NewLocal())
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	captureTestIdle(t, c)
	s.requireKept(t)
	if n := evidenceReadoptLines(t, s.log); n != 1 {
		t.Errorf("the capture ran %d times, want once", n)
	}
	if _, err := os.Lstat(own); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree of the earlier build after the restart: %v, want it removed", err)
	}
}

// TestCapturesCloseEndsTheRemovalOfACapturesOwnWorktree closes the captures while a host that does not answer is asked to
// remove the worktree of its own that an earlier build ran a capture in. Close returns. The removal failed, so the capture
// is stored not captured and says why, as any failed removal of that worktree is, with the log and artifact it kept.
func TestCapturesCloseEndsTheRemovalOfACapturesOwnWorktree(t *testing.T) {
	t.Parallel()
	s := newCaptureShutdown(t)
	release := filepath.Join(t.TempDir(), "release")
	turnsFIFO(t, release)
	argv := []string{
		"/bin/sh",
		"-c",
		"echo kept > out.txt; echo logged; echo start-" + shutdownCaptureID + " >> " + s.log +
			"; read _ < " + release,
	}
	files := []string{"out.txt"}
	resumeTestRow(t, s.st, shutdownCaptureID, s.repo, s.commit, resumeTestAt(1), argv, files)
	seed := s.on(t, hostexec.NewLocal())
	row, local, err := seed.epicOn(t.Context(), captureTestEpic)
	if err != nil {
		t.Fatalf("epic %s: %v", captureTestEpic, err)
	}
	own := filepath.Join(seed.captures.worktrees, shutdownCaptureID)
	evidenceCloseEndHolder(t, s.rig.gateRoot, shutdownCaptureID)
	resumeTestDetach(t, s.st, s.clock, shutdownCaptureID, s.log, func(
		ctx context.Context, started func(context.Context, string, string) error,
	) (store.EvidenceCapture, error) {
		if addErr := addStepWorktree(ctx, local, s.repo, own, s.commit); addErr != nil {
			return store.EvidenceCapture{}, addErr
		}
		on := seed.captures.onHost(row.Host, local)
		item := evidence.Item{Capture: argv, Limit: 60, Artifacts: files}
		req, reqErr := on.captureGrantRequest(ctx, own, shutdownCaptureID, item)
		if reqErr != nil {
			return store.EvidenceCapture{}, reqErr
		}
		_, runErr := runGrantedGate(ctx, on.pools, req, on.captureGate(own, shutdownCaptureID, item, started))
		return store.EvidenceCapture{}, runErr
	})
	turnsRelease(t, release)

	host := newCloseSilentHost(callWorktreeRemove)
	c := s.on(t, host)
	if err = c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked

	c.Close()

	if got := s.requireKept(t); !strings.Contains(got.NotCaptured, "could not finish: remove step worktree "+own) {
		t.Errorf("not captured = %q, want the removal of %s that did not finish", got.NotCaptured, own)
	}
	if _, err = os.Lstat(filepath.Join(own, "out.txt")); err != nil {
		t.Errorf("own worktree the host never removed: %v, want it left whole", err)
	}
}

// worktreeAsk is the key of the ctx value that marks the calls WorktreeAt makes for a gatherer.
type worktreeAsk struct{}

// gathererAsksHost is a closeSilentHost that sends on resolved once it has resolved a commit under a ctx worktreeAsk
// marks, which WorktreeAt does right before it asks for the checkout.
type gathererAsksHost struct {
	*closeSilentHost

	resolved chan struct{}
}

func (h gathererAsksHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if ctx.Value(worktreeAsk{}) != nil && slices.Contains(call.Args, "rev-parse") {
		defer func() { h.resolved <- struct{}{} }()
	}
	return h.closeSilentHost.Git(ctx, call)
}

// TestGatherersCloseBehindAnEndedRetirement closes the gatherers, and then the captures, while a host that does not answer
// is asked to remove an ended capture's worktree and a gatherer waits behind that removal for a worktree to probe its
// runners in. Once EndRetirements is called, both return, and the capture's work stays open for a restart.
func TestGatherersCloseBehindAnEndedRetirement(t *testing.T) {
	t.Parallel()
	s, c, _ := closeGatherersBehindCapture(t, callWorktreeRemove)
	c.Close()

	s.requireKept(t)
	if captureEndRecorded(t.Context(), s.st, shutdownCaptureID) {
		t.Error("the capture's work ended with its worktree not retired, so no restart would retire it")
	}
}

// The capture's checkout exists but its host has not acknowledged the add. The gatherer must leave the queue on
// shutdown without cancelling the capture that owns the checkout. Once its reply arrives, only that capture runs.
func TestGatherersCloseBehindAnUnansweredAdd(t *testing.T) {
	t.Parallel()
	s, c, host := closeGatherersBehindCapture(t, callWorktreeAdd)
	close(host.answers)
	captureTestIdle(t, c)
	s.requireKept(t)
	if n := evidenceReadoptLines(t, s.log); n != 1 {
		t.Errorf("the capture ran %d times, want once", n)
	}
}

func closeGatherersBehindCapture(t *testing.T, operation string) (captureShutdown, *Captures, *closeSilentHost) {
	t.Helper()
	s := newCaptureShutdown(t)
	resumeTestRow(t, s.st, shutdownCaptureID, s.repo, s.commit, resumeTestAt(1), s.argv(), []string{"out.txt"})
	base := stepGitTestCommit(t, s.repo, map[string]string{".orrery/project.toml": stateTestUpProject})
	gathererTestEpicIn(t, s.st.Store, s.repo, base)
	gathererTestAddBrief(t, s.st.Store, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	silent := newCloseSilentHost(operation)
	host := gathererAsksHost{closeSilentHost: silent, resolved: make(chan struct{}, 16)}
	c := s.on(t, host)
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-silent.asked
	g := NewGatherers(GatherersConfig{
		Store: s.st.Store, Steps: &gathererTestSteps{}, Deliver: (&captureTestDeliveries{}).deliver,
		Hosts: oneHost{host: host}, Getenv: gathererTestGetenv(t, gathererTestRoles),
		Worktree: func(ctx context.Context, epic, commit string) (string, func(), error) {
			return c.WorktreeAt(context.WithValue(ctx, worktreeAsk{}, true), epic, commit)
		},
	})
	t.Cleanup(g.Close)
	g.Wake(t.Context(), gathererTestEpic)
	<-host.resolved

	c.EndRetirements()
	g.Close()
	return s, c, silent
}

// TestCapturesRunOnPastEndRetirements ends the retirements while a capture's gate runs. The gate runs to its end, and what
// the capture kept is stored. Its worktree is left and its work stays open, so a restart removes the worktree and then
// records that work's end, without running the capture again.
func TestCapturesRunOnPastEndRetirements(t *testing.T) {
	t.Parallel()
	s := newCaptureShutdown(t)
	fifo := filepath.Join(t.TempDir(), "release")
	turnsFIFO(t, fifo)
	argv := s.argv()
	argv[2] += "; read _ < " + fifo
	resumeTestRow(t, s.st, shutdownCaptureID, s.repo, s.commit, resumeTestAt(1), argv, []string{"out.txt"})
	c := s.on(t, hostexec.NewLocal())
	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	// The open returns once the gate has opened the fifo to read, so the gate is running.
	gate, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open fifo %s: %v", fifo, err)
	}

	c.EndRetirements()
	if _, err = gate.WriteString("release\n"); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	if err = gate.Close(); err != nil {
		t.Fatalf("close fifo %s: %v", fifo, err)
	}
	captureTestIdle(t, c)

	if got := s.requireKept(t); got.NotCaptured != "" {
		t.Errorf("not captured = %q, want the capture kept as it ended", got.NotCaptured)
	}
	if captureEndRecorded(t.Context(), s.st, shutdownCaptureID) {
		t.Error("the capture's work ended with its worktree not retired, so no restart would retire it")
	}
	worktree := captureWorktreePath(c.captures.worktrees, s.repo, s.commit)
	if _, err = os.Lstat(worktree); err != nil {
		t.Fatalf("worktree after its retirement was ended: %v, want it left", err)
	}

	c.Close()
	c = s.on(t, hostexec.NewLocal())
	if err = c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume after the restart: %v", err)
	}
	captureTestIdle(t, c)
	if !captureEndRecorded(t.Context(), s.st, shutdownCaptureID) {
		t.Error("the capture's work has no end after the restart")
	}
	if _, err = os.Lstat(worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree after the restart: %v, want it removed", err)
	}
	if n := evidenceReadoptLines(t, s.log); n != 1 {
		t.Errorf("the capture ran %d times, want once", n)
	}
}

// TestWorktreeAtReleaseEndsWithItsHolder ends the ctx a worktree was held under while a host that does not answer is asked
// to remove it, as the gatherers' Close does. The release returns and gives the hold up, so the next one that finds the
// host answering removes the worktree.
func TestWorktreeAtReleaseEndsWithItsHolder(t *testing.T) {
	t.Parallel()
	s := newCaptureShutdown(t)
	host := newCloseSilentHost(callWorktreeRemove)
	c := s.on(t, host)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	path, release, err := c.WorktreeAt(ctx, captureTestEpic, s.commit)
	if err != nil {
		t.Fatalf("WorktreeAt: %v", err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		release()
	}()
	if askedErr := <-host.asked; askedErr != nil {
		t.Errorf("the removal's ctx = %v, want it live while the holder's is", askedErr)
	}
	cancel()
	<-released
	if _, err = os.Lstat(path); err != nil {
		t.Fatalf("worktree the host never removed: %v, want it left", err)
	}

	close(host.answers)
	if _, release, err = c.WorktreeAt(t.Context(), captureTestEpic, s.commit); err != nil {
		t.Fatalf("second WorktreeAt: %v", err)
	}
	release()
	if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree after the second release: %v, want it removed", err)
	}
}
