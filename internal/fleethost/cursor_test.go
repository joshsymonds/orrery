package fleethost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// reattachLines is the number of lines the child of TestSessionOutputPushedReattachBelowConsumed writes. Each line is eight
// bytes, so the child's output is more than the holder's stdout cap.
const reattachLines = 9_000_000

// reattachChildScript returns the child of TestSessionOutputPushedReattachBelowConsumed. It reads the initialize line, the
// prompt, and the release that the test writes once its first process is attached. It then writes the lines of seq, numbered
// and seven digits wide, and waits on its stdin until the test stops it.
func reattachChildScript() string {
	return fmt.Sprintf(`#!/bin/sh
read -r _
read -r _
read -r _
seq -w 1 %d
while IFS= read -r _; do :; done
`, reattachLines)
}

// reattachFleet starts a fleet of the one agent b, whose sessions run the child of reattachChildScript under the sh on PATH.
func reattachFleet(t *testing.T) *fleettest.Fleet {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(reattachChildScript()), 0o700)
	return fleettest.StartWith(t, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
	}, "b")
}

// detachAtCleanup detaches process when the test ends. Detach is idempotent, so a test that has detached process already is
// not harmed.
func detachAtCleanup(t *testing.T, process holderhost.Process) {
	t.Helper()
	t.Cleanup(func() {
		if err := process.Detach(); err != nil {
			t.Errorf("Detach a reattached process: %v", err)
		}
	})
}

// appendSeqLine appends the line that the child writes for n: n zero-padded to seven digits, and a newline.
func appendSeqLine(out []byte, n int) []byte {
	const digits = "0123456789"
	var line [8]byte
	for i := 6; i >= 0; i-- {
		line[i] = digits[n%10]
		n /= 10
	}
	line[7] = '\n'
	return append(out, line[:]...)
}

// requireSeqLines reads the lines from first to last of the child's output from r, and fails the test unless they are exactly
// those lines, in order and each once. It reads them in blocks, so no test holds the whole output.
func requireSeqLines(t *testing.T, r io.Reader, first, last int) int64 {
	t.Helper()
	return requireSeqLinesStoring(t, r, first, last, nil)
}

// requireSeqLinesStoring is requireSeqLines, which also calls stored after each block with the offset the reads have reached. A
// Writer flush stores the offset of the output its reads return, so a test that reads past the holder's stdout cap stores it the
// same way, or the holder stops the child at the cap. A nil stored stores nothing.
func requireSeqLinesStoring(t *testing.T, r io.Reader, first, last int, stored func(offset int64)) int64 {
	t.Helper()
	const blockLines = 4096
	var total int64
	for n := first; n <= last; n += blockLines {
		end := min(n+blockLines-1, last)
		var want []byte
		for m := n; m <= end; m++ {
			want = appendSeqLine(want, m)
		}
		got := make([]byte, len(want))
		if _, err := io.ReadFull(r, got); err != nil {
			t.Fatalf("read the lines from %d after %d bytes: %v", n, total, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("the output from line %d after %d bytes is %q, want %q", n, total, got, want)
		}
		total += int64(len(want))
		if stored != nil {
			stored(total)
		}
	}
	return total
}

// TestSessionOutputPushedReattachBelowConsumed checks that a process reattached at offset 0 reads all of a child's output, which
// is more than the holder's stdout cap, once and in order. An earlier process has read part of the output and its cursor has been
// acked to the holder, so the holder has recorded a consumed offset above the reattached process's. The reattached process's acks
// start at 0, so each one must still be taken, or the holder stops the child at its cap.
func TestSessionOutputPushedReattachBelowConsumed(t *testing.T) {
	t.Parallel()
	const total = reattachLines * 8
	if total <= holder.DefaultCapBytes {
		t.Fatalf(
			"the child writes %d bytes, which is not more than the holder's cap of %d",
			total,
			holder.DefaultCapBytes,
		)
	}
	fleet := reattachFleet(t)
	const id = "reattach"
	host := fleet.Holders["b"]
	sess, err := host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	t.Cleanup(func() {
		if err := host.Stop(context.WithoutCancel(t.Context()), id); err != nil && !errors.Is(err, holder.ErrGone) {
			t.Errorf("stop session %s: %v", id, err)
		}
	})
	prompt(t, sess, 1)
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	first, _, err := host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	detachAtCleanup(t, first)
	// The child writes nothing until the release, so the output is read from its start.
	if _, err = first.Stdin().Write([]byte("release\n")); err != nil {
		t.Fatalf("release the child: %v", err)
	}
	const part = 1 << 20
	requireSeqLines(t, first.Stdout(), 1, part/8)
	// A Writer flush stores the offset of the bytes read once the output they lead to is stored, so the cursor of the read is stored
	// the same way, and its ack reaches the holder.
	first.(storedConsumer).StoreConsumed(part, 0)
	// Every cursor is answered once its ack has gone to the holder. The sync write is answered only after the holder has taken the
	// frames sent before it, so the holder has recorded the acks of those cursors before the write returns.
	fleet.AwaitCursorsAnswered(t, "b")
	if _, err = first.Stdin().Write([]byte("sync\n")); err != nil {
		t.Fatalf("sync with the holder: %v", err)
	}
	if err = first.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	second, _, err := host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at offset 0: %v", err)
	}
	detachAtCleanup(t, second)
	// The reattached process's reads are stored as they go, as the Writer flushes store them, so the holder's consumed offset
	// keeps up with them and the child is not stopped at the cap.
	secondStored := second.(storedConsumer)
	if got := requireSeqLinesStoring(t, second.Stdout(), 1, reattachLines, func(offset int64) {
		secondStored.StoreConsumed(offset, 0)
	}); got != total {
		t.Fatalf("read %d bytes of the child's output, want %d", got, total)
	}
	// The reattached process joins the live follow rather than queueing another. Its cursor's ack is not refused, so the follow
	// does not fail and is not queued again.
	if got := fleet.FollowDeliveries(t, "b", id); got != 1 {
		t.Fatalf(
			"the follow of the session was queued %d times, want once: the reattached process's follow failed and was "+
				"queued again",
			got,
		)
	}
}
