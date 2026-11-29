package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// turnsClock is the fake clock of the turns test. Each read is a second after the last, so the captures it stamps are stored
// in the order they were asked for.
type turnsClock struct {
	mu sync.Mutex
	at time.Time
}

// now returns the next second on the clock.
func (c *turnsClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(time.Second)
	return c.at
}

// turnsSettler is the CaptureBriefs of the turns test. It settles the briefs of an ended capture as the Evidence settles them:
// it attaches the capture to each brief it answers, so none of those briefs is waiting any more.
type turnsSettler struct {
	st    captureTestStore
	clock *turnsClock
}

// Settle attaches capture to each brief it answers.
func (s turnsSettler) Settle(ctx context.Context, capture store.Capture) error {
	_, err := s.st.AttachCapture(ctx, capture.ID, capture.Briefs, s.clock.now())
	return err
}

// turnsTimer is the NewTimer of the turns test. Each timer has fired as it is armed, so no retry waits for the wall clock.
func turnsTimer(time.Duration) (<-chan time.Time, func() bool) {
	ticks := make(chan time.Time, 1)
	ticks <- time.Time{}
	return ticks, func() bool { return true }
}

// turnsScript returns the argv of capture n of the turns test. It logs its start and what it finds in its worktree, then
// changes a tracked file, leaves an untracked file, writes the artifact build/kept.txt and the ignored build/out.o, and reads
// from the fifo at release before it logs its end. The artifact is ignored, so only its removal before a capture starts clears
// it. Reading the fifo waits on no clock: the gate blocks until the test releases it.
func turnsScript(log, release, n string) []string {
	return []string{"/bin/sh", "-c", strings.Join([]string{
		"echo start-" + n + " >> " + log,
		"seen=$(cat marker)",
		"[ -e untracked.txt ] && seen=\"$seen untracked\"",
		"[ -e build/kept.txt ] && seen=\"$seen kept\"",
		"[ -e build/out.o ] && seen=\"$seen ignored\"",
		"echo seen-" + n + " $seen >> " + log,
		"echo changed > marker",
		"echo left > untracked.txt",
		"mkdir -p build && echo kept-" + n + " > build/kept.txt",
		"echo ignored > build/out.o",
		"read _ < " + release,
		"echo end-" + n + " >> " + log,
	}, "\n")}
}

// turnsFIFO makes the fifo at path, which a gate reads to wait for its release.
func turnsFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("make fifo %s: %v", path, err)
	}
}

// turnsRelease lets the gate that reads fifo end. Opening the fifo for writing returns once that gate has opened it to read.
func turnsRelease(t *testing.T, fifo string) {
	t.Helper()
	f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open fifo %s: %v", fifo, err)
	}
	if _, err = f.WriteString("release\n"); err != nil {
		t.Fatalf("write fifo %s: %v", fifo, err)
	}
	if err = f.Close(); err != nil {
		t.Fatalf("close fifo %s: %v", fifo, err)
	}
}

// turnsLog returns the lines the captures of the turns test have logged, in order.
func turnsLog(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read log %s: %v", log, err)
	}
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

// turnsLogHas reports whether the log holds line.
func turnsLogHas(t *testing.T, log, line string) bool {
	t.Helper()
	return slices.Contains(turnsLog(t, log), line)
}

// turnsWaiting returns how many captures are queued at key behind the one that holds the turn.
func turnsWaiting(c *Captures, key captureTurnKey) int {
	c.turns.mu.Lock()
	defer c.turns.mu.Unlock()
	lane := c.turns.lanes[key]
	if lane == nil {
		return 0
	}
	return len(lane.queue)
}

// turnsDelivered waits until the end of the capture with promptID is delivered to the step that asked for it.
func turnsDelivered(t *testing.T, c *Captures, d *captureTestDeliveries, promptID string) {
	t.Helper()
	waittest.UntilIdle(t, c.workFinished, "the end of "+promptID+" is delivered", func() bool {
		return slices.ContainsFunc(d.requests(), func(req DeliverRequest) bool { return req.PromptID == promptID })
	})
}

// TestCaptureWorktreePerCommit runs three captures at one commit and one at another, in a real repository, with a stubbed gate
// pool and fake clocks. The three at the first commit share its worktree. Each takes the turn once the one before it has ended,
// in stored order, and a queued capture holds no gate pool member. The capture at the second commit runs beside them, in its own
// worktree. Each capture starts on the tree the one before it left, reset to its commit: a tracked file it changed is restored,
// an untracked file it left and the artifact it wrote are gone, and an ignored file it wrote is still there. Each keeps its own
// artifact. The shared worktree is removed once the third capture has ended and its brief is settled. WorktreeAt adds it again,
// and its release removes it once nothing else needs it.
func TestCaptureWorktreePerCommit(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	first := stepGitTestCommit(t, repo, map[string]string{"marker": "head\n", ".gitignore": "build/\n"})
	second := stepGitTestCommit(t, repo, map[string]string{"marker": "second\n"})
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, first, 60, 60, 60)
	created := time.Unix(1700000000, 0)
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: "brief-4", Epic: captureTestEpic, Item: "R1", Revision: second, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, State: store.RunWaiting,
		Spec: evidence.Item{Capture: []string{"/bin/sh", "-c", "true"}, Limit: 60}, Created: created,
	}); err != nil {
		t.Fatalf("AddEvidenceRun brief-4: %v", err)
	}
	rig := captureTestNewRig(t, st, "")
	clock := &turnsClock{at: created}
	c := NewCaptures(CapturesConfig{
		Store: st, Steps: rig.steps, Briefs: turnsSettler{st: st, clock: clock}, Deliver: rig.deliveries.deliver,
		Pools: rig.pools, Environ: rig.environ, StateDir: rig.stateDir, GateStateDir: rig.gateRoot,
		Now: clock.now, NewTimer: turnsTimer,
	})
	t.Cleanup(c.Close)
	hostName, err := st.EpicHost(t.Context(), captureTestEpic)
	if err != nil {
		t.Fatalf("EpicHost: %v", err)
	}
	firstKey := captureTurnKey{host: hostName, repository: repo, commit: first}
	worktrees := filepath.Join(rig.stateDir, "evidence-worktrees")
	repoSum := sha256.Sum256([]byte(repo))
	worktree := captureWorktreePath(worktrees, repo, first)
	if want := filepath.Join(worktrees, hex.EncodeToString(repoSum[:])[:12]+"-"+first); worktree != want {
		t.Fatalf("worktree of commit %s = %s, want %s", first, worktree, want)
	}

	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	fifoFor := func(n string) string {
		path := filepath.Join(dir, "release-"+n)
		turnsFIFO(t, path)
		return path
	}

	// The first capture starts. It logs what it found in the worktree, then waits for its release.
	rel1 := fifoFor("1")
	capture1, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: first, Argv: turnsScript(log, rel1, "1"), Files: []string{"build/kept.txt"}, Briefs: briefs[:1],
	})
	if err != nil {
		t.Fatalf("Capture 1: %v", err)
	}
	waittest.UntilIdle(t, c.workFinished, "capture 1 starts in the worktree of its commit", func() bool {
		return turnsLogHas(t, log, "seen-1 head")
	})

	// The second and third captures queue behind the first, and hold no gate pool member while they wait.
	rel2 := fifoFor("2")
	capture2, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: first, Argv: turnsScript(log, rel2, "2"), Files: []string{"build/kept.txt"}, Briefs: briefs[1:2],
	})
	if err != nil {
		t.Fatalf("Capture 2: %v", err)
	}
	waittest.UntilIdle(t, c.workFinished, "capture 2 queues behind capture 1", func() bool {
		return turnsWaiting(c, firstKey) == 1
	})
	rel3 := fifoFor("3")
	capture3, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: first, Argv: turnsScript(log, rel3, "3"), Files: []string{"build/kept.txt"}, Briefs: briefs[2:3],
	})
	if err != nil {
		t.Fatalf("Capture 3: %v", err)
	}
	waittest.UntilIdle(t, c.workFinished, "capture 3 queues behind capture 2", func() bool {
		return turnsWaiting(c, firstKey) == 2
	})
	if n := len(rig.pools.requested()); n != 1 {
		t.Fatalf("%d gate pool requests while captures 2 and 3 are queued, want capture 1's alone", n)
	}

	// The capture at the second commit runs beside the first, in its own worktree.
	rel4 := fifoFor("4")
	capture4, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: second, Argv: turnsScript(log, rel4, "4"), Briefs: []string{"brief-4"},
	})
	if err != nil {
		t.Fatalf("Capture 4: %v", err)
	}
	waittest.UntilIdle(t, c.workFinished, "capture 4 starts beside capture 1", func() bool {
		return turnsLogHas(t, log, "seen-4 second")
	})
	if n, queued := len(rig.pools.requested()), turnsWaiting(c, firstKey); n != 2 || queued != 2 {
		t.Fatalf("with captures 1 and 4 running, %d gate pool requests and %d queued, want 2 and 2", n, queued)
	}

	// Capture 1 ends, and capture 2 takes the turn. The worktree stays for the captures still queued.
	turnsRelease(t, rel1)
	waittest.UntilIdle(t, c.workFinished, "capture 2 starts once capture 1 ends", func() bool {
		return turnsLogHas(t, log, "start-2")
	})
	if _, err = os.Lstat(worktree); err != nil {
		t.Fatalf("worktree while capture 2 runs: %v, want it kept for the captures still queued", err)
	}
	turnsRelease(t, rel2)
	waittest.UntilIdle(t, c.workFinished, "capture 3 starts once capture 2 ends", func() bool {
		return turnsLogHas(t, log, "start-3")
	})

	// Capture 3 ends, and its brief is settled. Nothing else needs the worktree, so it is removed before the step is told.
	turnsRelease(t, rel3)
	turnsDelivered(t, c, rig.deliveries, "capture:"+capture3.ID)
	settled, err := st.EvidenceRun(t.Context(), briefs[2])
	if err != nil || settled.State != "judging" {
		t.Fatalf("brief %s after capture 3 ended = %q, %v, want it settled to judging", briefs[2], settled.State, err)
	}
	if _, err = os.Lstat(worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree after capture 3 ended: %v, want it removed", err)
	}

	turnsRelease(t, rel4)
	turnsDelivered(t, c, rig.deliveries, "capture:"+capture4.ID)

	want := []string{
		"start-1", "seen-1 head", "start-4", "seen-4 second", "end-1",
		"start-2", "seen-2 head ignored", "end-2",
		"start-3", "seen-3 head ignored", "end-3",
		"end-4",
	}
	if got := turnsLog(t, log); !slices.Equal(got, want) {
		t.Fatalf("log = %q, want %q", got, want)
	}
	for _, kept := range []struct{ id, content string }{
		{capture1.ID, "kept-1\n"}, {capture2.ID, "kept-2\n"}, {capture3.ID, "kept-3\n"},
	} {
		stored := captureTestStored(t, st, kept.id)
		if len(stored.Artifacts) != 1 || stored.Artifacts[0].State != artifactKept {
			t.Fatalf("capture %s artifacts = %+v, want kept.txt kept", kept.id, stored.Artifacts)
		}
		data, readErr := rig.blobs().read(stored.Artifacts[0].Blob)
		if readErr != nil {
			t.Fatalf("read kept.txt of capture %s: %v", kept.id, readErr)
		}
		if string(data) != kept.content {
			t.Fatalf("capture %s kept %q, want its own %q", kept.id, data, kept.content)
		}
	}

	// WorktreeAt adds the worktree at the commit, and the hold keeps it until its release, which removes it.
	path, unhold, err := c.WorktreeAt(t.Context(), captureTestEpic, first)
	if err != nil {
		t.Fatalf("WorktreeAt: %v", err)
	}
	if path != worktree {
		t.Fatalf("WorktreeAt = %s, want the worktree of the commit %s", path, worktree)
	}
	if _, err = os.Lstat(worktree); err != nil {
		t.Fatalf("worktree while held: %v, want it added", err)
	}
	unhold()
	if _, err = os.Lstat(worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree after the hold ends: %v, want it removed", err)
	}
}
