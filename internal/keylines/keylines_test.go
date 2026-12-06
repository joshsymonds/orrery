package keylines

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// headLine is a line a runner that wraps a gate prints as it starts the gate, with where it runs and the load there.
const headLine = "runner: running just check here (no box; load 139.20 121.48 131.33, nproc 32)"

// collect returns the key lines c keeps once each of writes has been written to one Writer of c in turn and the
// Writer flushed.
func collect(writes ...string) []string {
	var c Collector
	w := c.Writer()
	for _, write := range writes {
		if _, err := w.Write([]byte(write)); err != nil {
			panic(err)
		}
	}
	w.Flush()
	return c.Lines()
}

// TestFailureNamesTheFailureLines: each shape of failure line, of Go, Gradle and Kotlin, TypeScript, node:test, just
// and the system, is a failure line, read without its terminal escapes and with each part a carriage return ends read
// as a line, and the other lines of a gate's output, a wrapper's lines about where it runs included, are not.
func TestFailureNamesTheFailureLines(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"--- FAIL: TestX (0.10s)",
		"    --- FAIL: TestX/sub (0.00s)",
		"    b_test.go:12: got 1, want 2",
		"FAIL",
		"FAIL\tgithub.com/joshsymonds/orrery/internal/store\t0.058s",
		"FAIL\tgithub.com/joshsymonds/orrery/internal/store [build failed]",
		"FAIL: a run that could not be collected never ended",
		"panic: test timed out after 10m0s",
		"fatal error: concurrent map writes",
		"internal/store/x.go:12:3: ineffectual assignment to err (ineffassign)",
		"internal/build/taskversion_test.go:61:51: undefined: versionWith",
		`level=error msg="Timeout exceeded: try increasing it by passing --timeout option"`,
		"tests exceeded 360s budget",
		"error: recipe `cover` failed with exit code 124",
		"> Task :app:testDebugUnitTest FAILED",
		"BUILD FAILED in 1m 15s",
		"FAILURE: Build failed with an exception.",
		"Execution failed for task ':app:testDebugUnitTest'.",
		"e: file:///w/android/app/src/test/kotlin/X.kt:38:9 No parameter with name 'x' found.",
		"web/src/loadepics.test.ts(194,54): error TS2339: Property 'held' does not exist.",
		"✖ failing tests:",
		"write /tmp/x: no space left on device",
		"runtime: out of memory",
		"bash: line 1: 12345 Killed                  go test ./...",
		"\x1b[31m--- FAIL: TestColored (0.01s)\x1b[0m",
		"building 3/9\r--- FAIL: TestAfterProgress (0.02s)",
	} {
		if !Failure(line) {
			t.Errorf("Failure(%q) = false, want a failure line", line)
		}
	}
	for _, line := range []string{
		"",
		"ok  \tgithub.com/joshsymonds/orrery/internal/store\t47.378s\tcoverage: 14.7% of statements",
		headLine,
		"gate-remote: running just check on orrery@orrery-gate-khw (load 3.10 2.00 1.50, nproc 64)",
		"gate-remote: just check exited 124 after 647s here",
		"golangci-lint run",
		"=== RUN   TestX",
		"FAILURES are counted below",
		"✓ Building devenv-shell in 129ms",
		"the gate was killed by its limit",
	} {
		if Failure(line) {
			t.Errorf("Failure(%q) = true, want no failure line", line)
		}
	}
}

// TestWriterSplitsLinesAcrossWrites: a line may come in several writes, a carriage return before its newline is taken
// off, and the line a stream ends on without a newline is added once the Writer is flushed, and not before.
func TestWriterSplitsLinesAcrossWrites(t *testing.T) {
	t.Parallel()
	var c Collector
	w := c.Writer()
	for _, write := range []string{"ok  \tpkg\t1s\n--- FA", "IL: TestX (0.1", "0s)\r\nok\n", "FAIL\tpkg"} {
		if n, err := w.Write([]byte(write)); n != len(write) || err != nil {
			t.Fatalf("Write(%q) = %d, %v; want %d, nil", write, n, err, len(write))
		}
	}
	before := []string{"ok  \tpkg\t1s", "--- FAIL: TestX (0.10s)", "ok"}
	if got := c.Lines(); !slices.Equal(got, before) {
		t.Errorf("Lines() before Flush = %q, want %q: the unterminated line waits for its end", got, before)
	}
	w.Flush()
	if got, want := c.Lines(), append(slices.Clone(before), "FAIL\tpkg"); !slices.Equal(got, want) {
		t.Errorf("Lines() after Flush = %q, want %q", got, want)
	}
	w.Flush()
	if got := c.Lines(); len(got) != 4 {
		t.Errorf("Lines() after a second Flush = %q, want the same four lines", got)
	}
}

// TestLongLineKeepsItsStartAndEnd: a line longer than LineMax keeps its start and its end around the cut mark, in at
// most LineMax bytes, however it was written, so a wrapper's line keeps both its command and its load. The word that
// runs into the cut on either side is left out whole.
func TestLongLineKeepsItsStartAndEnd(t *testing.T) {
	t.Parallel()
	start := "runner: running just check here (no gate box could come up:"
	// The token starts 6 bytes before the end of the start the line keeps, so the cut runs into it.
	line := start + " " + strings.Repeat("w", cutHalf-8-len(start)) + " ghp_EXAMPLE0123456789abcdefABCDEF0123" +
		strings.Repeat(" more", 400) + "; load 16.56 28.07 22.10, nproc 32)"
	if !strings.Contains(line[cutHalf-6:cutHalf+6], "ghp_EXAMPLE") {
		t.Fatalf("the token does not cross the cut at %d: %q", cutHalf, line[cutHalf-6:cutHalf+6])
	}
	whole := collect(line)
	bytewise := make([]string, 0, len(line)+1)
	for i := range len(line) {
		bytewise = append(bytewise, line[i:i+1])
	}
	byByte := collect(append(bytewise, "\n")...)
	if len(whole) != 1 || !slices.Equal(whole, byByte) {
		t.Fatalf("lines = %q written whole and %q written a byte at a time, want the same one line", whole, byByte)
	}
	got := whole[0]
	if len(got) > LineMax || !strings.HasPrefix(got, start) || !strings.Contains(got, cutMark) ||
		!strings.HasSuffix(got, "; load 16.56 28.07 22.10, nproc 32)") {
		t.Errorf("kept line (%d bytes) = %q, want at most %d bytes with its start, the cut mark and its end", len(got),
			got, LineMax)
	}
	if strings.Contains(got, "EXAMPLE") || strings.Contains(got, "ghp_") {
		t.Errorf("kept line %q holds part of the token the cut ran into", got)
	}
}

// TestLongLineCutKeepsWholeRunes: a long line of one word, with no space to cut at, keeps what it has of the word on
// each side of the cut, and no rune the cut split.
func TestLongLineCutKeepsWholeRunes(t *testing.T) {
	t.Parallel()
	got := collect("FAIL: " + strings.Repeat("é", 2000) + "\n")
	if len(got) != 1 || !utf8.ValidString(got[0]) || len(got[0]) > LineMax || !strings.Contains(got[0], cutMark) {
		t.Fatalf("lines = %q, want one cut line of whole runes", got)
	}
}

// TestCollectorKeepsTheHeadOfEachStream: of each stream, the first HeadLines lines that are not blank are kept whatever
// they say, and after them only failure lines, so a wrapper's line about where the gate runs is kept from either stream.
func TestCollectorKeepsTheHeadOfEachStream(t *testing.T) {
	t.Parallel()
	var c Collector
	stderr, stdout := c.Writer(), c.Writer()
	write := func(w *Writer, text string) {
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	write(stderr, "\n   \n"+headLine+"\n")
	for i := 2; i <= 10; i++ {
		write(stderr, fmt.Sprintf("setup %d\n", i))
	}
	write(stderr, "--- FAIL: TestLate (0.01s)\n")
	for i := 1; i <= 9; i++ {
		write(stdout, fmt.Sprintf("out %d\n", i))
	}
	var want []string
	want = append(want, headLine)
	for i := 2; i <= HeadLines; i++ {
		want = append(want, fmt.Sprintf("setup %d", i))
	}
	want = append(want, "--- FAIL: TestLate (0.01s)")
	for i := 1; i <= HeadLines; i++ {
		want = append(want, fmt.Sprintf("out %d", i))
	}
	if got := c.Lines(); !slices.Equal(got, want) {
		t.Errorf("Lines() = %q, want %q: each stream's first %d lines that are not blank, then its failures",
			got, want, HeadLines)
	}
}

// TestCollectorKeepsTheNewestFailureLinesThatFit: failure lines fill the room the head lines leave, newest first, up
// to MaxLines lines and MaxBytes bytes, so a long output keeps both its head and its newest failures.
func TestCollectorKeepsTheNewestFailureLinesThatFit(t *testing.T) {
	t.Parallel()
	writes := []string{headLine + "\n"}
	for i := range 100 {
		writes = append(writes, fmt.Sprintf("FAIL: check %03d\n", i))
	}
	got := collect(writes...)
	// The head is the first line and checks 000 to 006; the newest failures fill the other 56 lines, 044 to 099.
	if len(got) != MaxLines || got[0] != headLine || got[HeadLines-1] != "FAIL: check 006" ||
		got[HeadLines] != "FAIL: check 044" || got[MaxLines-1] != "FAIL: check 099" {
		t.Errorf("Lines() = %d lines %q, want %d: the head line, checks 000 to 006, then checks 044 to 099", len(got),
			got, MaxLines)
	}

	long := strings.Repeat("x", 490)
	writes = writes[:1]
	for i := range 40 {
		writes = append(writes, fmt.Sprintf("FAIL: %02d %s\n", i, long))
	}
	got = collect(writes...)
	used := 0
	for _, line := range got {
		used += len(line) + 1
	}
	// Each long failure line takes 500 bytes. The head takes the head line and lines 00 to 06, and the newest of the
	// rest fill what room is left.
	lineSize := len(fmt.Sprintf("FAIL: %02d %s", 0, long)) + 1
	room := MaxBytes - (len(headLine) + 1) - (HeadLines-1)*lineSize
	oldest := 40 - room/lineSize
	if used > MaxBytes || got[0] != headLine || !strings.HasPrefix(got[HeadLines-1], "FAIL: 06 ") ||
		!strings.HasPrefix(got[HeadLines], fmt.Sprintf("FAIL: %02d ", oldest)) ||
		!strings.HasPrefix(got[len(got)-1], "FAIL: 39 ") {
		t.Errorf("Lines() = %d lines holding %d bytes, from %.12q, %.12q, %.12q to %.12q; want at most %d bytes: the "+
			"head line, 00 to 06, then the newest that fit, %02d to 39", len(got), used, got[0], got[HeadLines-1],
			got[HeadLines], got[len(got)-1], MaxBytes, oldest)
	}
}

// TestHeadLinesLeaveRoomForTheFailureLines: two streams each begin with eight lines of LineMax bytes, so their heads
// alone would take more than MaxBytes. The head lines stop at HeadBytes, and the newest failure lines still fill the
// rest of the room.
func TestHeadLinesLeaveRoomForTheFailureLines(t *testing.T) {
	t.Parallel()
	var c Collector
	long := strings.Repeat("h", LineMax-2)
	for _, stream := range []string{"o", "e"} {
		w := c.Writer()
		for i := range HeadLines {
			fmt.Fprintf(w, "%s%d%s\n", stream, i, long[:len(long)-1])
		}
		for i := range 4 {
			fmt.Fprintf(w, "FAIL: %s check %d\n", stream, i)
		}
		w.Flush()
	}
	got := c.Lines()
	head, failures := 0, 0
	for _, line := range got {
		if strings.HasPrefix(line, "FAIL: ") {
			failures++
			continue
		}
		head += len(line) + 1
	}
	if head > HeadBytes || failures != 8 {
		t.Errorf("Lines() keep %d bytes of head lines and %d failure lines, want at most %d bytes of head and all 8 "+
			"failure lines", head, failures, HeadBytes)
	}
}

// TestEachStreamsHeadKeepsItsShare: the first stream begins with eight lines of LineMax bytes, enough to fill HeadBytes
// alone, and the second with one short line. The second stream's head line is still kept, since each stream's head
// takes no more than its share.
func TestEachStreamsHeadKeepsItsShare(t *testing.T) {
	t.Parallel()
	var c Collector
	first, second := c.Writer(), c.Writer()
	long := strings.Repeat("h", LineMax-3)
	for i := range HeadLines {
		fmt.Fprintf(first, "o%d%s\n", i, long)
	}
	fmt.Fprintf(second, "gate-runner: running on box-1 (load 3.2, nproc 64)\n")
	first.Flush()
	second.Flush()
	got := c.Lines()
	if !slices.Contains(got, "gate-runner: running on box-1 (load 3.2, nproc 64)") {
		t.Errorf("Lines() = %d lines, without the second stream's head line", len(got))
	}
	firstBytes := 0
	for _, line := range got {
		if strings.HasPrefix(line, "o") {
			firstBytes += len(line) + 1
		}
	}
	if firstBytes > HeadBytes/2 {
		t.Errorf("the first stream's head keeps %d bytes, want at most its share %d", firstBytes, HeadBytes/2)
	}
}

// TestCollectorCountsARepeatedFailureLineOnce: a failure line after the head equal to one kept already is kept once, at
// its newest place, and an output of blank lines keeps nothing.
func TestCollectorCountsARepeatedFailureLineOnce(t *testing.T) {
	t.Parallel()
	writes := make([]string, 0, HeadLines+4)
	want := make([]string, 0, HeadLines+2)
	for i := range HeadLines {
		writes = append(writes, fmt.Sprintf("setup %d\n", i))
		want = append(want, fmt.Sprintf("setup %d", i))
	}
	got := collect(append(writes, "FAIL\n", "ok\n", "--- FAIL: TestA (0.00s)\n", "FAIL\n")...)
	if want := append(want, "--- FAIL: TestA (0.00s)", "FAIL"); !slices.Equal(got, want) {
		t.Errorf("Lines() = %q, want %q", got, want)
	}
	if got := collect("\n", "  \t\n", "\x1b[0m\n"); got != nil {
		t.Errorf("Lines() of an output of blank lines = %q, want nil", got)
	}
}

// TestCollectorTakesStreamsAtOnce: two streams written at once through Writers of their own keep each of their lines
// whole.
func TestCollectorTakesStreamsAtOnce(t *testing.T) {
	t.Parallel()
	var c Collector
	var writers sync.WaitGroup
	for _, stream := range []string{"stdout", "stderr"} {
		w := c.Writer()
		writers.Go(func() {
			for i := range 20 {
				line := fmt.Sprintf("FAIL: %s %02d\n", stream, i)
				for _, half := range []string{line[:5], line[5:]} {
					if _, err := w.Write([]byte(half)); err != nil {
						t.Errorf("Write: %v", err)
					}
				}
			}
			w.Flush()
		})
	}
	writers.Wait()
	got := c.Lines()
	for _, stream := range []string{"stdout", "stderr"} {
		for i := range 20 {
			if want := fmt.Sprintf("FAIL: %s %02d", stream, i); !slices.Contains(got, want) {
				t.Errorf("Lines() lacks %q: %q", want, got)
			}
		}
	}
}

// TestCapHoldsLinesToTheCaps: Cap returns a Collector's lines as they are, keeps every other line within the same caps,
// its first HeadLines lines as the head and the newest of the rest that fit, cuts a long line, reads a line with
// newlines as the lines they end, and leaves a blank line out.
func TestCapHoldsLinesToTheCaps(t *testing.T) {
	t.Parallel()
	writes := make([]string, 0, 82)
	writes = append(writes, headLine+"\n", "--- FAIL: TestX (0.10s)\n")
	for i := range 80 {
		writes = append(writes, fmt.Sprintf("FAIL: check %03d\n", i))
	}
	lines := collect(writes...)
	if got := Cap(lines); !slices.Equal(got, lines) {
		t.Errorf("Cap(Lines()) = %q, want the lines as they are: %q", got, lines)
	}
	if got := Cap(nil); got != nil {
		t.Errorf("Cap(nil) = %q, want nil", got)
	}
	got := Cap([]string{"plain one\nplain two\n", " ", strings.Repeat("y", 2*LineMax)})
	if len(got) != 3 || got[0] != "plain one" || got[1] != "plain two" || len(got[2]) > LineMax {
		t.Errorf("Cap() = %q, want the two plain lines and the long one cut, and no blank line", got)
	}
	many := make([]string, 0, 100)
	for i := range 100 {
		many = append(many, fmt.Sprintf("line %03d", i))
	}
	if got := Cap(many); len(got) != MaxLines || got[0] != "line 000" || got[HeadLines-1] != "line 007" ||
		got[HeadLines] != "line 044" || got[MaxLines-1] != "line 099" {
		t.Errorf("Cap() of 100 lines = %d lines %q, want the first %d and then the newest, 044 to 099", len(got), got,
			HeadLines)
	}
}

// TestPlainTakesOutTerminalEscapes: Plain takes a color, an operating system command and a two-byte escape out of a
// line, and leaves the rest as it was.
func TestPlainTakesOutTerminalEscapes(t *testing.T) {
	t.Parallel()
	in := "\x1b[35;1mwarning:\x1b[0m title\x1b]0;tab\x07 and\x1bM done"
	if got, want := Plain(in), "warning: title and done"; got != want {
		t.Errorf("Plain(%q) = %q, want %q", in, got, want)
	}
}

// TestKeyLinesPanicBlockKeepsRunningTests: a Go test timeout dump opens a block with its panic line, and its running
// tests lines are kept in order even when more than MaxBytes of goroutine dump follows the block and then a flood of
// failure lines, so the block is kept ahead of the failure lines.
func TestKeyLinesPanicBlockKeepsRunningTests(t *testing.T) {
	t.Parallel()
	dump := strings.Repeat("\tgithub.com/joshsymonds/orrery/internal/keylines.TestHung.func1()\n"+
		"\t\t/w/keylines_test.go:41 +0x3c\n", 200)
	if len(dump) <= MaxBytes {
		t.Fatalf("goroutine dump is %d bytes, want more than MaxBytes %d", len(dump), MaxBytes)
	}
	writes := make([]string, 0, HeadLines+6+100)
	head := make([]string, 0, HeadLines)
	for i := range HeadLines {
		writes = append(writes, fmt.Sprintf("setup %d\n", i))
		head = append(head, fmt.Sprintf("setup %d", i))
	}
	writes = append(writes,
		"panic: test timed out after 20m0s\n",
		"running tests:\n",
		"\t\tTestHung (19m59s)\n",
		"\n",
		"goroutine 7 [chan receive, 19 minutes]:\n",
		dump,
	)
	for i := range 100 {
		writes = append(writes, fmt.Sprintf("FAIL: check %03d\n", i))
	}
	got := collect(writes...)
	block := []string{"panic: test timed out after 20m0s", "running tests:", "\t\tTestHung (19m59s)"}
	want := append(slices.Clone(head), block...)
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("Lines() = %q, want the %d head lines and then the timeout block %q, TestHung included, ahead of the "+
			"failure lines after it", got, HeadLines, block)
	}
	if len(got) == 0 || got[len(got)-1] != "FAIL: check 099" {
		t.Errorf("Lines() = %q, want the newest failure line kept last", got)
	}
}

// TestKeyLinesPanicBlockEndsAtBlankLine: a block runs to the next blank line, and a line after that blank line is not
// part of it, so it is kept only as the head or a failure line would be, which here it is not.
func TestKeyLinesPanicBlockEndsAtBlankLine(t *testing.T) {
	t.Parallel()
	writes := make([]string, 0, HeadLines+5)
	want := make([]string, 0, HeadLines+3)
	for i := range HeadLines {
		writes = append(writes, fmt.Sprintf("setup %d\n", i))
		want = append(want, fmt.Sprintf("setup %d", i))
	}
	writes = append(writes, "panic: boom\n", "running tests:\n", "\tTestA (1s)\n", "\n", "\tTestB (2s)\n")
	want = append(want, "panic: boom", "running tests:", "\tTestA (1s)")
	if got := collect(writes...); !slices.Equal(got, want) {
		t.Errorf("Lines() = %q, want %q: the block ends at the blank line, so TestB is not kept", got, want)
	}
}
