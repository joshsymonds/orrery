package proc

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/keylines"
)

// keyLinesHead is the line a wrapper prints on stderr as it starts the gate, with where it runs and the load there.
const keyLinesHead = "runner: running just check here (load 9.00 8.00 7.00, nproc 4)"

// keyLinesFill is each line of keyLinesFiller.
const keyLinesFill = "ok  \tgithub.com/x/filler\t0.01s"

// keyLinesScript writes keyLinesHead and then filler to stderr, and a failing test, filler and a failing package with
// no newline after it to stdout, with the files named by $1 and $2 as the filler of each.
const keyLinesScript = `printf '` + keyLinesHead + `\n' >&2
cat "$1" >&2
printf -- '--- FAIL: TestX (0.10s)\n'
cat "$2"
printf 'FAIL\tgithub.com/x/y'
`

// keyLinesFiller returns lines of plain output, more bytes in all than the tails the key line tests keep.
func keyLinesFiller(t *testing.T, name string) string {
	t.Helper()
	return writeFile(t, name, strings.Repeat(keyLinesFill+"\n", 200))
}

// TestKeyLinesComeFromTheWholeOfEachStream: with KeyLines, the key lines of stdout and stderr are kept from the whole of
// each stream, although the tails have cut them off: each stream's first keylines.HeadLines lines, which hold the
// wrapper's line on stderr and the failing test on stdout, and after them only the failure lines, the line a stream
// ends on without a newline included.
func TestKeyLinesComeFromTheWholeOfEachStream(t *testing.T) {
	const capacity = 64
	cfg := Config{StdoutCapacity: capacity, StderrCapacity: capacity, KeyLines: true}
	p := startWith(t, cfg, keyLinesScript, keyLinesFiller(t, "stderr.txt"), keyLinesFiller(t, "stdout.txt"))
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	got := p.KeyLines()
	for _, want := range []string{keyLinesHead, "--- FAIL: TestX (0.10s)", "FAIL\tgithub.com/x/y"} {
		if !slices.Contains(got, want) {
			t.Errorf("KeyLines() = %q, want it to hold %q", got, want)
		}
	}
	// Each stream's head is its first line and keylines.HeadLines-1 lines of its filler; no filler after it is kept.
	filler := 0
	for _, line := range got {
		if line == keyLinesFill {
			filler++
		}
	}
	if len(got) != 2*keylines.HeadLines+1 || filler != 2*(keylines.HeadLines-1) {
		t.Errorf("KeyLines() = %q, want each stream's first %d lines and the failing package", got,
			keylines.HeadLines)
	}
	if strings.Contains(p.Stderr(), "runner: ") || strings.Contains(p.StdoutTail(), "--- FAIL") {
		t.Errorf("tails %q and %q hold the early key lines, want them cut off", p.Stderr(), p.StdoutTail())
	}
	if i, j := slices.Index(got, "--- FAIL: TestX (0.10s)"), slices.Index(got, "FAIL\tgithub.com/x/y"); i > j {
		t.Errorf("KeyLines() = %q, want stdout's lines in the order they were written", got)
	}
}

// TestKeyLinesAreNilUnlessAskedFor: without KeyLines, no key line is kept, whatever the child writes.
func TestKeyLinesAreNilUnlessAskedFor(t *testing.T) {
	cfg := Config{StdoutCapacity: 1 << 10}
	p := startWith(t, cfg, keyLinesScript, keyLinesFiller(t, "stderr.txt"), keyLinesFiller(t, "stdout.txt"))
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if got := p.KeyLines(); got != nil {
		t.Errorf("KeyLines() without Config.KeyLines = %q, want nil", got)
	}
}
