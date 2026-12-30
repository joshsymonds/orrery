package capture

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

const (
	// maxRaw bounds the output kept in memory until a command ends. It is well above maxText, so that credentials are
	// found in whole text and the retained ends are cut afterwards.
	maxRaw = 1 << 20
	// maxEnd is the part of maxRaw kept from each end of the output.
	maxEnd = maxRaw / 2
)

// output reads what a command's processes write to one pipe.
type output struct {
	file *os.File
	text collector
	// ended is closed once the reading has stopped, and err is why when that was not the end of the output.
	ended chan struct{}
	err   error
}

// follow starts reading file.
func follow(file *os.File) *output { return followOutput(file, Environment{}) }
func followOutput(file *os.File, e Environment) *output {
	o := &output{file: file, ended: make(chan struct{})}
	o.text.env = e
	go func() {
		defer close(o.ended)
		_, o.err = io.Copy(&o.text, file)
	}()
	return o
}

// finish stops the reading and takes the bytes already in the pipe. It does not wait for the end of the output, which
// a process that escaped the run could hold back.
func (o *output) finish() error {
	// A deadline that has passed ends a read that is waiting, and changes nothing once the output has ended.
	if err := o.file.SetReadDeadline(time.Unix(1, 0)); err != nil {
		return fmt.Errorf("capture: stop reading the output: %w", err)
	}
	<-o.ended
	if o.err == nil {
		return nil
	}
	if !errors.Is(o.err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("capture: read the output: %w", o.err)
	}
	if err := o.file.SetReadDeadline(time.Time{}); err != nil {
		return fmt.Errorf("capture: read the rest of the output: %w", err)
	}
	waiting, err := o.waiting()
	if err != nil {
		return err
	}
	if _, err = io.CopyN(&o.text, o.file, int64(waiting)); err != nil {
		return fmt.Errorf("capture: read the rest of the output: %w", err)
	}
	return nil
}

// waiting returns how many bytes the pipe holds.
func (o *output) waiting() (int, error) {
	conn, err := o.file.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("capture: open the output pipe: %w", err)
	}
	var n int
	var sizeErr error
	err = conn.Control(func(fd uintptr) { n, sizeErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ) })
	if err = errors.Join(err, sizeErr); err != nil {
		return 0, fmt.Errorf("capture: size the output left in the pipe: %w", err)
	}
	return n, nil
}

// collector keeps the first and the last maxEnd bytes written to it and drops those between.
type collector struct {
	head, tail []byte
	dropped    bool
	env        Environment
	reported   int
}

// Write keeps what p adds to either end. It never fails, so the command is never held up by its own output.
func (c *collector) Write(p []byte) (int, error) {
	n := len(p)
	room := min(maxEnd-len(c.head), len(p))
	c.head = append(c.head, p[:room]...)
	c.tail = append(c.tail, p[room:]...)
	// The tail is trimmed at twice its size, so each byte is moved at most once.
	if len(c.tail) >= 2*maxEnd {
		c.trim()
	}
	c.progress()
	return n, nil
}

// Offer complete lines only, within the permanently retained prefix.
// Limit write amplification even for commands printing byte by byte.
func (c *collector) progress() {
	const limit = 16 << 10
	if c.env.Progress == nil || len(c.head) > limit || len(c.head) < 2*c.reported {
		return
	}
	end := bytes.LastIndexByte(c.head, '\n') + 1
	if end <= c.reported {
		return
	}
	c.reported = end
	preview := collector{head: c.head[:end]}
	r := preview.result(c.env.Private...)
	if len(r.Text) <= limit && !r.Truncated {
		c.env.Progress(r)
	}
}

// trim drops all but the last maxEnd bytes of the tail.
func (c *collector) trim() {
	if extra := len(c.tail) - maxEnd; extra > 0 {
		c.dropped = true
		c.tail = append(c.tail[:0], c.tail[extra:]...)
	}
}

// result returns the collected output fit to retain. The line at each edge of the dropped bytes is dropped too, since
// it may hold part of a credential.
func (c *collector) result(private ...string) Result {
	private = slices.Clone(private)
	slices.SortFunc(private, func(a, b string) int { return len(b) - len(a) })
	hide := func(text string) (string, bool) {
		changed := false
		for _, value := range private {
			if value != "" && strings.Contains(text, value) {
				clean := redactBinding(text, value)
				changed = changed || clean != text
				text = clean
			}
		}
		cleaned, redacted := Mask(text)
		return cleaned, changed || redacted
	}
	c.trim()
	if !c.dropped {
		return bounded(hide(string(c.head) + string(c.tail)))
	}
	head, tail := string(c.head), string(c.tail)
	head = head[:strings.LastIndexByte(head, '\n')+1]
	_, tail, _ = strings.Cut(tail, "\n")
	head, headRedacted := hide(head)
	tail, tailRedacted := hide(tail)
	return Result{Text: ends(head, tail), Truncated: true, Redacted: headRedacted || tailRedacted}
}

// Short flags and tool names are common inside unrelated words. Mask them
// as complete tokens. Always remove longer bindings even inside a word.
func redactBinding(text, value string) string {
	const short = 3
	if len(value) > short {
		return strings.ReplaceAll(text, value, masked)
	}
	word := func(b byte) bool { return b == '_' || unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b)) }
	var result strings.Builder
	for offset := 0; offset < len(text); {
		n := strings.Index(text[offset:], value)
		if n < 0 {
			result.WriteString(text[offset:])
			break
		}
		start := offset + n
		end := start + len(value)
		result.WriteString(text[offset:start])
		if (start == 0 || !word(text[start-1])) && (end == len(text) || !word(text[end])) {
			result.WriteString(masked)
		} else {
			result.WriteString(value)
		}
		offset = end
	}
	return result.String()
}

// A slow progress sink can keep the reader busy after the last writer has
// closed. Check before stopping descendants so a killed writer never counts
// as a complete observation. finish still drains any buffered output.
func (o *output) writersClosed() bool {
	conn, err := o.file.SyscallConn()
	if err != nil {
		return false
	}
	var closed bool
	err = conn.Control(func(fd uintptr) {
		if fd > math.MaxInt32 {
			return
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, pollErr := unix.Poll(fds, 0)
		closed = pollErr == nil && n == 1 && fds[0].Revents&unix.POLLHUP != 0
	})
	return err == nil && closed
}
