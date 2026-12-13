package holder

import (
	"bufio"
	"bytes"
	"errors"
	"io"

	"github.com/joshsymonds/orrery/internal/engine/transport"
)

// CodexMetadataEnv is a launch-only offer, ignored by older holder binaries.
// No controller, including a remote one, ever sends an account request.
const CodexMetadataEnv = "ORRERY_HOLDER_CODEX_METADATA"

// CodexMetadata is installed by the holder command only on native launches.
// Initialize sees the first stdin frame. Filter sees complete stdout frames
// including the delimiter and must never pass through private account data.
type CodexMetadata interface {
	Initialize(frame []byte) []byte
	Filter(frame []byte) (safe, request []byte)
}

// codexOutput sits upstream of the ordinary room-limited spool pump. It reads
// at most one protocol frame plus scanner buffering ahead, even if a peer stops
// consuming. Only the sanitized stream defines offsets, including after exit.
type codexOutput struct {
	filter    CodexMetadata
	scanner   *bufio.Scanner
	remaining []byte
	requests  chan []byte
	finished  chan struct{}
}

func newCodexOutput(filter CodexMetadata, stdout io.Reader, stdin io.Writer) *codexOutput {
	out := &codexOutput{
		filter: filter, scanner: bufio.NewScanner(stdout),
		requests: make(chan []byte, 1), finished: make(chan struct{}),
	}
	out.scanner.Buffer(make([]byte, ChunkBytes), transport.MaxLineBytes+1)
	out.scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if end := bytes.IndexByte(data, '\n') + 1; end > 0 {
			return end, data[:end], nil
		}
		if atEOF && len(data) > 0 {
			return 0, nil, transport.ErrUnterminatedLine
		}
		return 0, nil, nil
	})
	go out.sendRequests(stdin)
	return out
}

// Never wait for a request or response in the stdout pump. The child's stdin
// is an os.File pipe, which serializes whole Write calls with Child.Write.
// Losing this optional channel leaves the generation unverified.
func (out *codexOutput) sendRequests(stdin io.Writer) {
	defer close(out.finished)
	for request := range out.requests {
		if n, err := stdin.Write(request); err != nil || n != len(request) {
			return
		}
	}
}

func (out *codexOutput) Read(buf []byte) (int, error) {
	for len(out.remaining) == 0 {
		if !out.scanner.Scan() {
			if err := out.scanner.Err(); err != nil {
				return 0, errors.New("invalid Codex output framing")
			}
			return 0, io.EOF
		}
		safe, request := out.filter.Filter(out.scanner.Bytes())
		if request != nil {
			// A newer generation supersedes any unsent lookup.
			select {
			case <-out.requests:
			default:
			}
			out.requests <- request
		}
		out.remaining = safe
	}
	n := copy(buf, out.remaining)
	out.remaining = out.remaining[n:]
	return n, nil
}
