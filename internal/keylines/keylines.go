// Package keylines picks the key lines out of a gate's output as it streams: the first lines of each stream, which a
// runner that wraps a gate tends to fill with where and how the gate runs, and the lines that say how the gate failed.
// A gate's output is kept only as its newest bytes, and these lines often come before that cut, so they are kept apart
// from it, capped, for whoever judges why the gate failed.
package keylines

import (
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// The caps on the key lines kept of one output. At most MaxLines lines are kept, holding at most MaxBytes bytes in all,
// with a newline counted after each line. Of each stream, its first HeadLines lines that are not blank are kept,
// whatever they say: a wrapper prints where it runs the gate, and the load there, before the gate's own output, after
// a few lines of waiting or setup at most. The head lines of all streams hold at most HeadBytes of the room, shared
// evenly by the streams, so long first lines never crowd out the lines that say how the gate failed, nor one stream's
// the head of another. A line that opens a block, a Go panic or a fatal error, and each line after it up to a blank
// line, are kept in order from the start of the block, ahead of the failure lines, so a later flood of failure lines
// cannot push them out. The rest of the room goes to the newest failure lines that fit. A line longer than LineMax
// keeps its start and its end around cutMark (see cut).
const (
	MaxLines  = 64
	MaxBytes  = 8 << 10
	LineMax   = 512
	HeadLines = 8
	HeadBytes = MaxBytes / 2
	cutMark   = " ... "
	// cutHalf is the most bytes a cut line keeps of each of its start and its end, so that a cut line, cutMark
	// included, is at most LineMax bytes.
	cutHalf = (LineMax - len(cutMark)) / 2
	// panicOpen matches a line that opens a block: a Go panic or a fatal runtime error, whose block runs to the next
	// blank line.
	panicOpen = `^(?:panic|fatal error): `
)

var (
	// failure matches a line that says a gate failed, or why: a failing Go test, its failure message, a failing Go
	// package or a script's failing check, a Go panic or runtime crash, a compiler's or linter's finding at a file, line
	// and column, golangci-lint's own error, such as its timeout, a test run past its time budget, a just recipe that
	// failed, Gradle's failed task, build or test, a Kotlin or TypeScript compiler error, a failing node:test test, a
	// full disk, a lack of memory, and a killed process.
	failure = regexp.MustCompile(strings.Join([]string{
		`^\s*--- FAIL: `,
		`^\s+\S+_test\.go:\d+: `,
		`^FAIL(?:\s|:|$)`,
		panicOpen,
		`^\S+\.\w+:\d+:\d+: `,
		`level=error`,
		`\bexceeded\b.*\bbudget\b`,
		`^error: recipe `,
		`\bFAILED\b`,
		`^FAILURE: `,
		`Execution failed for task`,
		`^e: `,
		`\berror TS\d+: `,
		`^\s*✖ `,
		`(?i:no space left on device|out of memory|cannot allocate memory)`,
		`\bKilled\b|signal: killed`,
	}, "|"))
	opener = regexp.MustCompile(panicOpen)
	// terminalEscape matches an escape sequence a terminal reads: a control sequence such as a color, an operating
	// system command, or a two-byte escape.
	terminalEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
)

// Plain returns text with each escape sequence a terminal reads taken out, such as the colors a tool prints.
func Plain(text string) string {
	return terminalEscape.ReplaceAllString(text, "")
}

// Failure reports whether line is a failure line: one that says a gate failed, or why, in any of the shapes the tools
// a gate runs print, such as a failing test, a compiler's or linter's finding at a file and line, a failed Gradle task,
// a panic, a full disk or a killed process. The line is read as Plain reads it, and each part of it a carriage return
// ends is read as a line of its own, as a terminal shows it.
func Failure(line string) bool {
	for part := range strings.SplitSeq(Plain(line), "\r") {
		if failure.MatchString(part) {
			return true
		}
	}
	return false
}

// blank reports whether line holds nothing but white space once read as Plain reads it.
func blank(line string) bool {
	return strings.TrimSpace(Plain(line)) == ""
}

// kept is a key line as a Collector keeps it: its text, cut as cut cuts it, and its place among the lines the
// Collector was given.
type kept struct {
	text   string
	seq    int
	stream int
}

// size returns the bytes line counts toward MaxBytes: its text and the newline after it.
func (line kept) size() int {
	return len(line.text) + 1
}

// Collector keeps the key lines of one gate's output, capped (see MaxLines): the first HeadLines lines of each stream
// that are not blank, whatever they say, the lines of any block a panic or fatal error opened, and the newest failure
// lines of the rest that fit in what room is left. A failure line equal to an earlier failure line counts once, at its
// newest place. Its zero value keeps nothing yet and is ready for use, and it is safe for concurrent use, so each
// stream of the output writes to it through a Writer of its own.
type Collector struct {
	mu       sync.Mutex
	seq      int
	streams  int
	head     []kept
	blocks   []kept
	failures []kept
}

// keyKind is the place a key line is kept in: among the head lines of its stream, among the lines of a block, or among
// the failure lines.
type keyKind int

const (
	kindHead keyKind = iota
	kindBlock
	kindFailure
)

// Writer returns a writer that splits what one stream of the output writes into lines and adds to c its first
// HeadLines lines that are not blank, the lines of each block, and each failure line after them. Each Writer is a
// stream of its own, whose head lines take their share of HeadBytes.
func (c *Collector) Writer() *Writer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.streams++
	return &Writer{collector: c, stream: c.streams}
}

// add keeps line, cut as cut cuts it, as a line of kind of stream, within the caps. A block line is kept only while
// fewer than MaxLines block lines are held, since fit keeps block lines in order from the start.
func (c *Collector) add(line string, kind keyKind, stream int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	line = cut(line)
	add := kept{text: line, seq: c.seq, stream: stream}
	switch kind {
	case kindHead:
		c.head = append(c.head, add)
	case kindBlock:
		if len(c.blocks) < MaxLines {
			c.blocks = append(c.blocks, add)
		}
	default:
		c.failures = slices.DeleteFunc(c.failures, func(had kept) bool { return had.text == line })
		c.failures = newestOf(append(c.failures, add), MaxLines)
	}
}

// newestOf returns the last n of lines, in a slice of its own once lines holds more, so a long run of adds keeps no more
// than n lines.
func newestOf(lines []kept, n int) []kept {
	if len(lines) <= n {
		return lines
	}
	return slices.Clone(lines[len(lines)-n:])
}

// Lines returns the key lines c keeps, in the order they were added, within MaxLines lines and MaxBytes bytes in all
// (fit): the head lines of each stream, the lines of its blocks, and then as many of the newest failure lines as fit.
// A newer failure line that does not fit leaves out every older one too, so the failure lines kept run on to the last
// one added. It returns nil when c keeps none.
func (c *Collector) Lines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fit(c.head, c.blocks, c.failures)
}

// fit returns the texts of first, the head lines, then of block, the lines of a block in order, and then of the newest
// of rest, in the order of their places, as many as fit within MaxLines lines and MaxBytes bytes in all. HeadBytes is
// shared evenly by the streams first holds lines of, and each stream's head lines are kept in order while they fit in
// its share, so one stream's long first lines never take another's room. Block lines are kept from the start while
// they fit, and a block line that does not fit leaves out every later one, so a block keeps its opening lines ahead of
// the failure lines. Each of rest is then kept from the newest while it fits, so a line of rest that does not fit
// leaves out every older one too. It returns nil when it keeps none.
func fit(first, block, rest []kept) []string {
	var lines []kept
	used := 0
	streams := map[int]int{}
	for _, line := range first {
		streams[line.stream] = 0
	}
	share := HeadBytes / max(len(streams), 1)
	full := map[int]bool{}
	for _, line := range first {
		if full[line.stream] || len(lines) >= MaxLines || streams[line.stream]+line.size() > share {
			full[line.stream] = true
			continue
		}
		streams[line.stream] += line.size()
		used += line.size()
		lines = append(lines, line)
	}
	for _, line := range block {
		if len(lines) >= MaxLines || used+line.size() > MaxBytes {
			break
		}
		used += line.size()
		lines = append(lines, line)
	}
	for i := len(rest) - 1; i >= 0; i-- {
		if len(lines) >= MaxLines || used+rest[i].size() > MaxBytes {
			break
		}
		used += rest[i].size()
		lines = append(lines, rest[i])
	}
	if len(lines) == 0 {
		return nil
	}
	slices.SortFunc(lines, func(a, b kept) int { return a.seq - b.seq })
	texts := make([]string, len(lines))
	for i, line := range lines {
		texts[i] = line.text
	}
	return texts
}

// Cap returns lines held to the caps a Collector keeps its lines within: each line cut as cut cuts it, a line that
// holds newlines counted as the lines they end and a blank line left out, and then the first HeadLines lines and the
// newest of the rest that fit, in their order (fit). Lines within the caps are all kept, so Cap of the lines a Collector
// returns returns them as they are. It returns nil for no lines.
func Cap(lines []string) []string {
	var parts []kept
	for _, line := range lines {
		for part := range strings.SplitSeq(line, "\n") {
			if strings.TrimSpace(part) != "" {
				parts = append(parts, kept{text: cut(part), seq: len(parts)})
			}
		}
	}
	head := min(HeadLines, len(parts))
	return fit(parts[:head], nil, parts[head:])
}

// cut returns line when it is at most LineMax bytes. A longer line keeps at most cutHalf bytes of its start and of its
// end, around cutMark, and loses the word that runs into the cut on either side, so no word of it, such as a
// credential, is kept in part. A start or end that is one word with no space keeps what it has of that word, and a
// rune the cut splits is left out.
func cut(line string) string {
	if len(line) <= LineMax {
		return line
	}
	return cutParts(line[:cutHalf], line[len(line)-cutHalf:])
}

// cutParts returns head and tail, the start and the end of a line longer than LineMax, joined around cutMark as cut
// joins them.
func cutParts(head, tail string) string {
	for end := len(head) - 1; end >= 0 && end >= len(head)-utf8.UTFMax; end-- {
		if utf8.RuneStart(head[end]) {
			if !utf8.FullRuneInString(head[end:]) {
				head = head[:end]
			}
			break
		}
	}
	for tail != "" && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	if i := strings.LastIndexAny(head, " \t"); i >= 0 {
		head = head[:i]
	}
	if i := strings.IndexAny(tail, " \t"); i >= 0 {
		tail = tail[i+1:]
	}
	return head + cutMark + tail
}

// Writer is one stream of a gate's output as its Collector reads it: what is written to it is split into lines at each
// newline, with a carriage return before the newline taken off. A line that opens a block (a panic or fatal error), and
// each line after it up to a blank line, are added to the Collector as block lines. The stream's first HeadLines lines
// that are not blank are added as its head, and each failure line (Failure) after them as a failure line.
// A line may come in any number of writes. A line longer than LineMax is held only as the start and end that cut
// keeps of it, so a stream with no newline holds no more than LineMax bytes. Flush adds the line the stream ended on
// without a newline. A Writer is used by one goroutine at a time.
type Writer struct {
	collector *Collector
	// stream names the stream among its Collector's, for the share of HeadBytes its head lines take.
	stream int
	// head holds the first LineMax bytes of the line being read, and tail its last cutHalf bytes once it is longer.
	head, tail []byte
	size       int
	// headed is the number of the stream's non-blank lines so far, up to HeadLines; the first HeadLines of them are its
	// head.
	headed int
	// block is set while the lines read belong to a block a panic or fatal error opened, up to a blank line.
	block bool
}

// A Writer is an io.Writer, so a stream is copied into it as into any writer.
var _ io.Writer = (*Writer)(nil)

// Write splits data into lines as Writer says, and adds each line it ends to the Collector. It never fails, and reports
// the whole of data written.
func (w *Writer) Write(data []byte) (int, error) {
	written := len(data)
	for len(data) > 0 {
		i := slices.Index(data, '\n')
		if i < 0 {
			w.part(data)
			break
		}
		w.part(data[:i])
		w.end()
		data = data[i+1:]
	}
	return written, nil
}

// Flush adds the line the stream ended on to the Collector when the stream did not end with a newline.
func (w *Writer) Flush() {
	if w.size > 0 {
		w.end()
	}
}

// part reads chunk, a part of the line being read that holds no newline.
func (w *Writer) part(chunk []byte) {
	before := w.size
	w.size += len(chunk)
	if room := LineMax - len(w.head); room > 0 {
		w.head = append(w.head, chunk[:min(room, len(chunk))]...)
	}
	if w.size <= LineMax {
		return
	}
	if len(chunk) >= cutHalf {
		w.tail = append(w.tail[:0], chunk[len(chunk)-cutHalf:]...)
		return
	}
	if before <= LineMax {
		// The line passes LineMax in chunk, so every byte of it before chunk is in head.
		w.tail = append(w.tail[:0], w.head[:before]...)
	}
	w.tail = append(w.tail, chunk...)
	if over := len(w.tail) - cutHalf; over > 0 {
		w.tail = append(w.tail[:0], w.tail[over:]...)
	}
}

// end adds the line being read to the Collector, as cut cuts it: a blank line ends any block; a line in a block, or one
// that opens a block, is a block line; of the others, one among the stream's first HeadLines non-blank lines is a head
// line, and a failure line (Failure) after them a failure line. It then starts the next line.
func (w *Writer) end() {
	line := string(w.head)
	if w.size > LineMax {
		line = cutParts(string(w.head[:cutHalf]), string(w.tail))
	}
	line = strings.TrimSuffix(line, "\r")
	w.head, w.tail, w.size = w.head[:0], w.tail[:0], 0
	if blank(line) {
		w.block = false
		return
	}
	head := w.headed < HeadLines
	w.headed = min(w.headed+1, HeadLines)
	switch {
	case w.block || opensBlock(line):
		w.block = true
		w.collector.add(line, kindBlock, w.stream)
	case head:
		w.collector.add(line, kindHead, w.stream)
	case Failure(line):
		w.collector.add(line, kindFailure, w.stream)
	}
}

// opensBlock reports whether line opens a block: a panic or fatal error, read as Failure reads it.
func opensBlock(line string) bool {
	for part := range strings.SplitSeq(Plain(line), "\r") {
		if opener.MatchString(part) {
			return true
		}
	}
	return false
}
