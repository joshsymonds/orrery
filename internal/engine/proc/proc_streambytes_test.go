package proc

import (
	"strings"
	"testing"
)

func TestTailStreamBytesCountsEveryWriteAndKeepsNewest(t *testing.T) {
	t.Parallel()
	tail := newTail(4)
	// "cdefgh" is longer than the capacity on its own, so it alone leaves the tail as its newest four bytes.
	for _, chunk := range []string{"ab", "cdefgh", "ij"} {
		if _, err := tail.Write([]byte(chunk)); err != nil {
			t.Fatalf("Write(%q) error = %v", chunk, err)
		}
	}
	kept, total := tail.Counted()
	if want := "ghij"; kept != want {
		t.Errorf("Counted() kept = %q, want the newest %d bytes %q", kept, 4, want)
	}
	if want := int64(len("abcdefghij")); total != want {
		t.Errorf("Counted() total = %d, want every byte written, %d", total, want)
	}
}

func TestProcStreamBytesCountsWholeStreamsPastTheirTails(t *testing.T) {
	t.Parallel()
	stdout := "BEGIN" + strings.Repeat("-", 1000) + "stdout-end"
	stderr := "stderr-begin" + strings.Repeat("=", 500) + "stderr-end"
	stdoutFile := writeFile(t, "stdout.txt", stdout)
	stderrFile := writeFile(t, "stderr.txt", stderr)
	body := "cat \"$1\"\ncat \"$2\" >&2\n"
	p := startWith(t, Config{StdoutCapacity: 16, StderrCapacity: 8}, body, stdoutFile, stderrFile)
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	gotOut, outBytes := p.StdoutTailCounted()
	if want := stdout[len(stdout)-16:]; gotOut != want {
		t.Errorf("StdoutTailCounted() tail = %q, want the newest 16 stdout bytes %q", gotOut, want)
	}
	if want := int64(len(stdout)); outBytes != want {
		t.Errorf("StdoutTailCounted() bytes = %d, want all %d stdout bytes", outBytes, want)
	}
	gotErr, errBytes := p.StderrCounted()
	if want := stderr[len(stderr)-8:]; gotErr != want {
		t.Errorf("StderrCounted() tail = %q, want the newest 8 stderr bytes %q", gotErr, want)
	}
	if want := int64(len(stderr)); errBytes != want {
		t.Errorf("StderrCounted() bytes = %d, want all %d stderr bytes", errBytes, want)
	}
}
