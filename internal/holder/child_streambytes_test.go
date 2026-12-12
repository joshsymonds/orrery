package holder

import (
	"testing"
	"time"
)

// TestGateStreamBytesCountEveryByteOfEachStream checks that a gate child which writes more than its tail to each stream reports
// each stream's whole byte count in its exit record and in its live output, with the count in the live file's JSON, and that it
// spools nothing, so its StdoutEnd stays 0.
func TestGateStreamBytesCountEveryByteOfEachStream(t *testing.T) {
	t.Parallel()

	// 20 KiB of each stream, then a line: the default tail keeps only the newest 8 KiB of each stream.
	script := `head -c 20480 /dev/zero | tr '\000' a; echo stdout-end; ` +
		`head -c 20480 /dev/zero | tr '\000' b >&2; echo stderr-end >&2`
	child, spool := startGateChild(t, script, newFakeClock())
	awaitChildDone(t, child)
	exit := child.Exit(ReasonExited)

	wantStdout := int64(20480 + len(gateTestStdoutEnd))
	wantStderr := int64(20480 + len(gateTestStderrEnd))
	if exit.StdoutBytes != wantStdout {
		t.Errorf("exit StdoutBytes = %d, want all %d stdout bytes", exit.StdoutBytes, wantStdout)
	}
	if exit.StderrBytes != wantStderr {
		t.Errorf("exit StderrBytes = %d, want all %d stderr bytes", exit.StderrBytes, wantStderr)
	}
	if exit.StdoutEnd != 0 || spool.End() != 0 {
		t.Errorf("StdoutEnd = %d and spool holds %d bytes, want nothing spooled", exit.StdoutEnd, spool.End())
	}

	dir := t.TempDir()
	if err := writeLive(dir, child.live(time.Time{})); err != nil {
		t.Fatalf("writeLive: %v", err)
	}
	live, ok := readLive(t, dir)
	if !ok {
		t.Fatalf("no %s after writeLive", LiveFileName)
	}
	if live.StdoutBytes != wantStdout {
		t.Errorf("live StdoutBytes = %d, want all %d stdout bytes", live.StdoutBytes, wantStdout)
	}
	if live.StderrBytes != wantStderr {
		t.Errorf("live StderrBytes = %d, want all %d stderr bytes", live.StderrBytes, wantStderr)
	}
}
