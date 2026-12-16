package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/redact"
)

const (
	returnChunk = 64 << 10
	masked      = "[redacted]"
)

var (
	keyStart = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----`)
)

func (r *returnRules) clean(text string) string {
	clean := redact.Text(text)
	literal := text
	for _, secret := range r.secrets {
		literal = strings.ReplaceAll(literal, secret, masked)
		clean = strings.ReplaceAll(clean, secret, masked)
	}
	if literal != text && redact.Text(literal) != clean {
		// Intersecting matches may leave part of a credential uncovered.
		return masked
	}
	return clean
}

func (r *returnRules) diagnostic(text string) string {
	if r.private {
		return ""
	}
	return r.clean(text)
}

// A progress packet is not a redaction boundary. Hold the unfinished line,
// open PEM blocks and prefixes of literal multiline secrets in memory only.
// The durable cursor always points before any such lookahead.
func (r *returnRules) boundary(data []byte) int {
	for {
		end := pemBoundary(data)
		cut := r.literalBoundary(data[:end])
		if cut == end {
			return end
		}
		data = data[:cut]
	}
}

func pemBoundary(data []byte) int {
	end := bytes.LastIndexByte(data, '\n') + 1
	if end == 0 {
		return 0
	}
	for pos := 0; pos < end; {
		start := keyStart.FindIndex(data[pos:end])
		if start == nil {
			break
		}
		finish := keyEnd.FindIndex(data[pos+start[1] : end])
		if finish == nil {
			end = bytes.LastIndexByte(data[:pos+start[0]], '\n') + 1
			break
		}
		pos += start[1] + finish[1]
	}
	return end
}

func (r *returnRules) literalBoundary(data []byte) int {
	end := len(data)
	for _, secret := range r.secrets {
		// Use the longest matching prefix, including repeated lines.
		for index := min(len(secret), len(data)) - 1; index >= 0; index-- {
			if secret[index] == '\n' && bytes.HasSuffix(data, []byte(secret[:index+1])) {
				end = min(end, bytes.LastIndexByte(data[:len(data)-index-1], '\n')+1)
				break
			}
		}
	}
	return end
}

type guardedChannel struct {
	channel wire.Channel
	name    string
	pending []byte
	size    int64
	stamp   unix.Stat_t
}

func (c *guardedChannel) consume(store *returnSet, data []byte, final, receiving bool) ([]byte, error) {
	if store.private && len(data) != 0 {
		if receiving {
			return nil, errReturn
		}
		return nil, nil
	}
	c.pending = append(c.pending, data...)
	end := len(c.pending)
	if !final {
		end = store.boundary(c.pending)
	}
	if len(c.pending)-end > MaxFrameBytes {
		return nil, errReturn
	}
	if end == 0 {
		return nil, nil
	}
	text := string(c.pending[:end])
	clean := store.clean(text)
	if receiving && clean != text || store.clean(clean) != clean || int64(len(clean)) > math.MaxInt64-c.size {
		return nil, errReturn
	}
	if err := store.appendStream(c, []byte(clean)); err != nil {
		return nil, err
	}
	c.size += int64(len(clean))
	clear(c.pending[:end])
	c.pending = c.pending[end:]
	return []byte(clean), nil
}

// Streaming is not bounded by the artifact ceiling. Verify in bounded
// windows, including on restart, rather than rereading the entire log into
// memory for every progress poll. Only this lock holder can append.
func (c *guardedChannel) scan(store *returnSet, tail []byte) (*wire.Blob, error) {
	if int64(len(tail)) > math.MaxInt64-c.size {
		return nil, errReturn
	}
	hash := sha256.New()
	var pending []byte
	for offset := int64(0); offset < c.size; {
		data, err := c.window(store.dir, offset, c.size)
		if err != nil {
			return nil, err
		}
		if _, err = hash.Write(data); err != nil {
			return nil, errReturn
		}
		offset += int64(len(data))
		pending = append(pending, data...)
		end := store.boundary(pending)
		if len(pending)-end > MaxFrameBytes || store.diagnostic(string(pending[:end])) != string(pending[:end]) {
			return nil, errReturn
		}
		pending = pending[end:]
	}
	pending = append(pending, tail...)
	if store.diagnostic(string(pending)) != string(pending) {
		return nil, errReturn
	}
	if _, err := hash.Write(tail); err != nil {
		return nil, errReturn
	}
	return &wire.Blob{SizeBytes: c.size + int64(len(tail)), Sha256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (c *guardedChannel) window(dir outputDir, offset, end int64) ([]byte, error) {
	fd, err := unix.Openat(dir.fd(), c.name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errReturn
	}
	file := os.NewFile(uintptr(fd), c.name)
	defer file.Close()
	var info unix.Stat_t
	if unix.Fstat(fd, &info) != nil || !unchanged(c.stamp, info) {
		return nil, errReturn
	}
	data := make([]byte, min(end-offset, returnChunk))
	n, err := file.ReadAt(data, offset)
	if err != nil || n != len(data) || unix.Fstat(fd, &info) != nil || !unchanged(c.stamp, info) {
		return nil, errReturn
	}
	return data, nil
}

func (s *returnSet) cursor() *wire.Cursor {
	return &wire.Cursor{
		StdoutOffset:     s.channels[0].size,
		StderrOffset:     s.channels[1].size,
		DiagnosticOffset: s.channels[2].size,
	}
}

func (s *returnSet) streamHashes() ([]*wire.Blob, error) {
	var blobs []*wire.Blob
	for _, channel := range s.channels {
		blob, err := channel.scan(s, channel.pending)
		if err != nil {
			return nil, err
		}
		blobs = append(blobs, blob)
	}
	return blobs, nil
}

func (s *returnSet) verifyStreams(receipt *wire.Receipt) error {
	blobs, err := s.streamHashes()
	if err != nil || !proto.Equal(blobs[0], receipt.Stdout) || !proto.Equal(blobs[1], receipt.Stderr) ||
		!proto.Equal(blobs[2], receipt.Diagnostic) {
		return errReturn
	}
	return nil
}

type destinationEgress struct{}

// NewEgress creates a destination adapter with no ambient output permissions.
func NewEgress() Egress { return destinationEgress{} }

type guardedSpool struct {
	*returnSet
	workspace    string
	pulse        *fleetv1.FleetReadings
	dumpPath     string
	dumpBytes    []byte
	dumpOverflow bool
	dumpArmed    bool
	reviewed     *reviewedState
}

// Some runtimes produce a named report on QUIT, others write a stack to
// stderr. For a single unambiguous dump target quarantine that stream before
// signaling. Never turn a raw stack into live progress or an undeclared file.
func (s *guardedSpool) armDump(current *returnRules) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failed || s.receipt != nil || s.dumpArmed || !proto.Equal(s.Fence, current.Fence) {
		return false
	}
	var targets []string
	for path, out := range current.paths {
		if out.Dump && out.Delivery != denyFiles && proto.Equal(out, s.paths[path]) {
			targets = append(targets, path)
		}
	}
	if len(targets) == 0 || current.Manifest.Outputs.GetMaxBytes() == 0 {
		return false
	}
	s.dumpArmed = true
	// Never turn suppressed progress into a returning artifact or guess
	// which of several permitted paths should receive a captured stack.
	if !s.private && len(targets) == 1 {
		s.dumpPath = targets[0]
	}
	// Include the pending suffix in the same redaction domain: the signal
	// can interrupt a credential in the middle of a line.
	s.captureDump(s.channels[1].pending)
	s.channels[1].pending = nil
	return true
}

func (s *guardedSpool) captureDump(data []byte) {
	if s.dumpPath == "" || s.dumpOverflow ||
		int64(len(data)) > s.Manifest.Outputs.GetMaxBytes()-int64(len(s.dumpBytes)) {
		s.dumpOverflow = true
		s.dumpBytes = nil
		return
	}
	s.dumpBytes = append(s.dumpBytes, data...)
}

// A named report wins over captured stderr. Never displace a report or
// truncate a diagnostic to fit the remaining disclosure budget.
func (s *guardedSpool) includeDump(files map[string][]byte) {
	defer func() { s.dumpBytes = nil }()
	if _, present := files[s.dumpPath]; present || len(s.dumpBytes) == 0 {
		return
	}
	remaining := s.Manifest.Outputs.GetMaxBytes()
	for _, data := range files {
		remaining -= int64(len(data))
	}
	if int64(len(s.dumpBytes)) <= remaining && int64(len(s.clean(string(s.dumpBytes)))) <= remaining {
		files[s.dumpPath] = s.dumpBytes
	}
}

func (destinationEgress) Open(ctx context.Context, workspace Workspace, root string) (Spool, error) {
	if err := authorizeReviewed(workspace.Plan, workspace.Policy); err != nil {
		return nil, err
	}
	set, err := openReturn(ctx, root, workspace.Plan, workspace.Policy)
	if err != nil {
		return nil, err
	}
	spool := &guardedSpool{returnSet: set, workspace: workspace.Root}
	if workspace.Policy.Reviewed != nil {
		if spool.reviewed, err = openReviewedSpool(set, root, workspace); err != nil {
			return nil, errors.Join(err, set.Close())
		}
	}
	return spool, nil
}

type spoolWriter struct {
	spool   *guardedSpool
	channel *guardedChannel
}

func (w spoolWriter) Write(data []byte) (int, error) {
	spool := w.spool
	spool.mu.Lock()
	defer spool.mu.Unlock()
	if spool.closed || spool.failed || spool.receipt != nil {
		return 0, errReturn
	}
	if spool.dumpArmed && w.channel.channel == wire.Channel_CHANNEL_STDERR {
		spool.captureDump(data)
		return len(data), nil
	}
	for start := 0; start < len(data); start += returnChunk {
		if _, err := w.channel.consume(
			spool.returnSet,
			data[start:min(start+returnChunk, len(data))],
			false,
			false,
		); err != nil {
			spool.failed = true
			return start, err
		}
	}
	return len(data), nil
}

// Close releases the private sink before the receipt store, so no reviewed
// write can land after the attempt is closed.
func (s *guardedSpool) Close() error {
	s.mu.Lock()
	var sinkErr error
	if s.reviewed != nil && s.reviewed.sink != nil {
		sinkErr = s.reviewed.sink.Close()
		s.reviewed.sink = nil
	}
	s.mu.Unlock()
	return errors.Join(sinkErr, s.returnSet.Close())
}

func (s *guardedSpool) Streams() Streams {
	var stdout io.Writer = spoolWriter{s, s.channels[0]}
	if s.reviewed != nil {
		stdout = reviewedWriter{s}
	}
	return Streams{
		Stdout:     stdout,
		Stderr:     spoolWriter{s, s.channels[1]},
		Diagnostic: spoolWriter{s, s.channels[2]},
		Pulse: func(ctx context.Context, sample *fleetv1.FleetReadings) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() != nil || s.closed || s.receipt != nil || !s.readings(sample) {
				return errReturn
			}
			s.pulse = proto.CloneOf(sample)
			return nil
		},
	}
}

func sendProgress(
	ctx context.Context,
	out Observer,
	fence *wire.Fence,
	channel wire.Channel,
	offset int64,
	data []byte,
) error {
	for len(data) > 0 && out != nil {
		size := min(len(data), returnChunk)
		packet := &wire.Progress{Channel: channel, Offset: offset, Redacted: bytes.Clone(data[:size])}
		if ctx.Err() != nil || out.Progress(ctx, proto.CloneOf(fence), packet) != nil {
			return errReturn
		}
		data, offset = data[size:], offset+int64(size)
	}
	return nil
}

func (s *guardedSpool) Replay(ctx context.Context, cursor *wire.Cursor, out Observer) error {
	offsets := []int64{cursor.GetStdoutOffset(), cursor.GetStderrOffset(), cursor.GetDiagnosticOffset()}
	s.mu.Lock()
	if s.closed || s.failed || ctx.Err() != nil || out == nil {
		s.mu.Unlock()
		return errReturn
	}
	pulse := proto.CloneOf(s.pulse)
	ends := []int64{s.channels[0].size, s.channels[1].size, s.channels[2].size}
	s.mu.Unlock()
	for index, offset := range offsets {
		if offset < 0 || offset > ends[index] {
			return errReturn
		}
	}
	// Never hold the pipe writers behind a slow or disconnected subscriber.
	for index, channel := range s.channels {
		if err := s.replayChannel(ctx, channel, offsets[index], ends[index], out); err != nil {
			return err
		}
	}
	if pulse != nil && out.Pulse(ctx, proto.CloneOf(s.Fence), pulse) != nil {
		return errReturn
	}
	return nil
}

func (s *guardedSpool) replayChannel(
	ctx context.Context,
	channel *guardedChannel,
	offset, end int64,
	out Observer,
) error {
	for offset < end {
		s.mu.Lock()
		if s.closed || s.failed || ctx.Err() != nil {
			s.mu.Unlock()
			return errReturn
		}
		data, err := channel.window(s.dir, offset, end)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if sendProgress(ctx, out, s.Fence, channel.channel, offset, data) != nil {
			return errReturn
		}
		offset += int64(len(data))
	}
	return nil
}

func (s *guardedSpool) Finish(
	ctx context.Context,
	installed Installed,
	observation Observation,
) (*wire.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.closed || s.failed || !s.drained(installed, observation) {
		return nil, errReturn
	}
	result := proto.CloneOf(observation.Result)
	result.Explanation = s.diagnostic(result.Explanation)
	if s.receipt != nil {
		if !proto.Equal(s.receipt.Result, result) || !proto.Equal(s.receipt.Readings, observation.Readings) {
			return nil, errReturn
		}
		return proto.CloneOf(s.receipt), nil
	}
	for _, channel := range s.channels {
		if _, err := channel.consume(s.returnSet, nil, true, false); err != nil {
			return nil, err
		}
	}
	blobs, err := s.streamHashes()
	if err != nil {
		return nil, err
	}
	receipt := &wire.Receipt{
		TimedOut:            observation.TimedOut,
		Result:              result,
		Readings:            proto.CloneOf(observation.Readings),
		Base:                proto.CloneOf(s.Manifest.Comparison.GetBase()),
		InstalledTreeSha256: installed.TreeSHA256,
		ClosureSha256:       s.Manifest.Tool.ClosureSha256,
		Stdout:              blobs[0],
		Stderr:              blobs[1],
		Diagnostic:          blobs[2],
	}
	files, err := s.gatherFiles(ctx, installed)
	if err != nil {
		return nil, err
	}
	if publishErr := s.publish(files, receipt); publishErr != nil {
		return nil, publishErr
	}
	return proto.CloneOf(receipt), nil
}

// gatherFiles returns the outputs a finished attempt returns: the sealed
// approved files of a reviewed attempt, or the inspected reports otherwise.
func (s *guardedSpool) gatherFiles(ctx context.Context, installed Installed) (map[string][]byte, error) {
	if s.reviewed != nil {
		return s.reviewedFiles(installed)
	}
	files, err := s.inspect(ctx, installed.Reports)
	if err != nil {
		return nil, err
	}
	s.includeDump(files)
	return files, nil
}

// publish stages the outputs into the receipt and seals it.
func (s *guardedSpool) publish(files map[string][]byte, receipt *wire.Receipt) error {
	if err := s.stageFiles(files, receipt); err != nil {
		return err
	}
	return s.seal(receipt)
}

func (s *guardedSpool) Collect(ctx context.Context, request *wire.Collect, send func(*wire.Chunk) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil || s.receipt == nil || request.GetReceiptSha256() != s.digest || send == nil {
		return errReturn
	}
	ref := findBlob(s.receipt, request.Sha256)
	if ref == nil || request.Offset < 0 || request.Offset > ref.SizeBytes {
		return errReturn
	}
	data, err := s.verified(ref, s.receipt)
	if err != nil {
		return err
	}
	for offset := request.Offset; offset < ref.SizeBytes; {
		part := data[offset:][:min(returnChunk, ref.SizeBytes-offset)]
		chunk := &wire.Chunk{Sha256: ref.Sha256, Offset: offset, Data: part[:len(part):len(part)]}
		if ctx.Err() != nil || send(chunk) != nil {
			return errReturn
		}
		offset += int64(len(part))
	}
	return nil
}

// Both sides use the same private, fenced on-disk representation. The
// controller's copy has no connection to a caller-selected output path.
type returnSet struct {
	*returnRules
	mu             sync.Mutex
	dir            outputDir
	channels       []*guardedChannel
	receipt        *wire.Receipt
	digest         string
	closed, failed bool
}

func (s *returnSet) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		if s.dir.Close() != nil {
			return errReturn
		}
	}
	return nil
}

func (s *guardedSpool) drained(installed Installed, observation Observation) bool {
	workspace := installed.Workspace
	return observation.Empty && observation.State == ScopeExited && observation.Result != nil &&
		proto.Equal(observation.Scope.Fence, s.Fence) && proto.Equal(workspace.Plan.Fence, s.Fence) &&
		proto.Equal(workspace.Plan.Manifest, s.Manifest) && workspace.Root == s.workspace && s.workspace != "" &&
		strings.HasPrefix(installed.Reports, s.workspace+"/") && installed.TreeSHA256 == s.Manifest.InstalledTreeSha256
}
