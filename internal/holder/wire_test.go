package holder

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	holderv1 "github.com/joshsymonds/orrery/internal/gen/orrery/holder/v1"
)

// endlessLine yields 'x' bytes with no line end until limit bytes have been read; read counts them.
type endlessLine struct {
	limit int
	read  int
}

func (s *endlessLine) Read(p []byte) (int, error) {
	if s.read >= s.limit {
		return 0, io.EOF
	}
	n := min(len(p), s.limit-s.read)
	for i := range p[:n] {
		p[i] = 'x'
	}
	s.read += n
	return n, nil
}

// recordingWriter keeps the payload of each Write call.
type recordingWriter struct {
	payloads [][]byte
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.payloads = append(w.payloads, bytes.Clone(p))
	return len(p), nil
}

// keyLinesField is the number of the exit record's key_lines field.
const keyLinesField protowire.Number = 7

// lengthPrefixed returns body with its uvarint length in front, as a frame on the wire carries it.
func lengthPrefixed(body []byte) []byte {
	return append(binary.AppendUvarint(nil, uint64(len(body))), body...)
}

// frameField returns the marshaled Frame whose one message is field num, holding inner.
func frameField(num protowire.Number, inner []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), inner)
}

// marshaledFrame returns the frame's bytes on the wire, length prefix included.
func marshaledFrame(t *testing.T, frame Frame) []byte {
	t.Helper()
	msg, err := frameMessage(frame)
	if err != nil {
		t.Fatalf("frameMessage() error = %v", err)
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("proto.Marshal() error = %v", err)
	}
	return lengthPrefixed(body)
}

// encodedLen returns the number of bytes frame takes on the wire, length prefix included.
func encodedLen(t *testing.T, frame Frame) int {
	t.Helper()
	msg, err := frameMessage(frame)
	if err != nil {
		t.Fatalf("frameMessage() error = %v", err)
	}
	body := proto.Size(msg)
	return len(binary.AppendUvarint(nil, uint64(body))) + body
}

// messageFrame returns an error frame whose encoded size, length prefix included, is exactly size bytes.
func messageFrame(t *testing.T, size int) Frame {
	t.Helper()
	n := size - encodedLen(t, Frame{Type: TypeError})
	for range 64 {
		frame := Frame{Type: TypeError, Message: strings.Repeat("x", n)}
		got := encodedLen(t, frame)
		if got == size {
			return frame
		}
		n -= got - size
	}
	t.Fatalf("no error frame encodes to %d bytes", size)
	return Frame{}
}

// fieldNumbers returns the numbers of the fields that the marshaled message raw holds, in order.
func fieldNumbers(t *testing.T, raw []byte) []protowire.Number {
	t.Helper()
	var nums []protowire.Number
	for len(raw) > 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			t.Fatalf("read a tag: %v", protowire.ParseError(n))
		}
		raw = raw[n:]
		m := protowire.ConsumeFieldValue(num, typ, raw)
		if m < 0 {
			t.Fatalf("read field %d: %v", num, protowire.ParseError(m))
		}
		nums = append(nums, num)
		raw = raw[m:]
	}
	return nums
}

func TestFrameRoundTripKeepsEveryField(t *testing.T) {
	t.Parallel()

	data := []byte{0x00, 0xff, 'a', '\n', 0x7f}
	frames := []Frame{
		{Type: TypeHello, Version: WireVersion, Session: "session-1"},
		{Type: TypeStop},
		{Type: TypeStopped},
		{Type: TypeAttach, ReplayFrom: 1 << 40},
		{
			Type:       TypeAttached,
			ReplayFrom: 1 << 40,
			Consumed:   2 << 40,
			Start:      3,
			End:        7,
			Written:    []string{"write-1", "write-2"},
		},
		{Type: TypeOut, Offset: 9, Data: data},
		{Type: TypeAck, Consumed: 2 << 40, ReplayFrom: 1 << 40},
		{Type: TypeWrite, ID: "write-3", Data: data},
		{Type: TypeWritten, ID: "write-3", Duplicate: true},
		{
			Type: TypeExit,
			Exit: &Exit{
				Reason:      ReasonExited,
				Code:        -1,
				Signal:      "SIGKILL",
				StdoutEnd:   11,
				Stdout:      "out",
				Stderr:      "tail \"quoted\"\n",
				KeyLines:    []string{"--- FAIL: TestX (0.10s)", "FAIL\tgithub.com/x/y"},
				MemoryKills: 2,
				Cost:        &GateCost{CPUUsec: 5, PeakBytes: 6},
			},
		},
		{Type: TypeError, ID: "write-3", Message: "message"},
	}
	for _, want := range frames {
		t.Run(want.Type, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			if err := WriteFrame(&buf, want); err != nil {
				t.Fatalf("WriteFrame() error = %v", err)
			}
			got, err := NewFrameReader(&buf).Read()
			if err != nil {
				t.Fatalf("Read() error = %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Read() = %+v, want %+v", got, want)
			}
		})
	}
}

// TestExitKeyLinesAreOmittedWhenNone: an exit record with no key lines carries no key_lines field, and a record with no
// such field, as an older holder writes it, reads as one with no key lines.
func TestExitKeyLinesAreOmittedWhenNone(t *testing.T) {
	t.Parallel()

	line, err := proto.Marshal(exitMessage(&Exit{Reason: ReasonExited, Code: 1, Stdout: "out", Stderr: "err"}))
	if err != nil {
		t.Fatalf("proto.Marshal() error = %v", err)
	}
	if slices.Contains(fieldNumbers(t, line), keyLinesField) {
		t.Errorf("record with no key lines = %x, want no key_lines field", line)
	}
	var older holderv1.Exit
	if err = proto.Unmarshal(line, &older); err != nil {
		t.Fatalf("proto.Unmarshal() error = %v", err)
	}
	read := exitFromMessage(&older)
	if read.KeyLines != nil || read.Code != 1 || read.Stderr != "err" {
		t.Errorf("older holder's record = %+v, want it read with no key lines", read)
	}

	withLines, err := proto.Marshal(exitMessage(&Exit{Reason: ReasonExited, KeyLines: []string{"FAIL"}}))
	if err != nil {
		t.Fatalf("proto.Marshal() error = %v", err)
	}
	if !slices.Contains(fieldNumbers(t, withLines), keyLinesField) {
		t.Errorf("record with key lines = %x, want a key_lines field", withLines)
	}
}

// TestHelloAndStopKeepTheirFrozenShape: hello, stop and stopped keep the field numbers they had, so a controller of any
// version reads them.
func TestHelloAndStopKeepTheirFrozenShape(t *testing.T) {
	t.Parallel()

	hello := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), WireVersion)
	hello = protowire.AppendString(protowire.AppendTag(hello, 2, protowire.BytesType), "s")
	cases := []struct {
		name  string
		frame Frame
		want  []byte
	}{
		{
			name:  "hello",
			frame: Frame{Type: TypeHello, Version: WireVersion, Session: "s"},
			want:  lengthPrefixed(frameField(1, hello)),
		},
		{
			name:  "stop",
			frame: Frame{Type: TypeStop},
			want:  lengthPrefixed(frameField(2, nil)),
		},
		{
			name:  "stopped",
			frame: Frame{Type: TypeStopped},
			want:  lengthPrefixed(frameField(3, nil)),
		},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		if err := WriteFrame(&buf, tc.frame); err != nil {
			t.Fatalf("%s: WriteFrame() error = %v", tc.name, err)
		}
		if !bytes.Equal(buf.Bytes(), tc.want) {
			t.Fatalf("%s: WriteFrame() wrote %x, want %x", tc.name, buf.Bytes(), tc.want)
		}
	}
}

func TestWriteFrameIssuesOneWriteCarryingTheLine(t *testing.T) {
	t.Parallel()

	writer := &recordingWriter{}
	if err := WriteFrame(writer, Frame{Type: TypeAck, Consumed: 5}); err != nil {
		t.Fatalf("WriteFrame() error = %v", err)
	}
	// An ack frame of consumed 5: length 4, then field 7 of length 2 holding field 1 of value 5.
	want := []byte{0x04, 0x3a, 0x02, 0x08, 0x05}
	if len(writer.payloads) != 1 || !bytes.Equal(writer.payloads[0], want) {
		t.Fatalf("WriteFrame() issued %x, want one Write of %x", writer.payloads, want)
	}
}

func TestFrameReaderIgnoresUnknownFields(t *testing.T) {
	t.Parallel()

	ack := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 7)
	ack = protowire.AppendVarint(protowire.AppendTag(ack, 1000, protowire.VarintType), 1)
	body := frameField(7, ack)
	body = protowire.AppendBytes(protowire.AppendTag(body, 1001, protowire.BytesType), []byte("future"))
	got, err := NewFrameReader(bytes.NewReader(lengthPrefixed(body))).Read()
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	want := Frame{Type: TypeAck, Consumed: 7}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Read() = %+v, want %+v", got, want)
	}
}

func TestFrameReaderRejectsBadFrames(t *testing.T) {
	t.Parallel()

	unknownOnly := protowire.AppendVarint(protowire.AppendTag(nil, 1000, protowire.VarintType), 1)
	wrongWireType := protowire.AppendVarint(protowire.AppendTag(nil, 2, protowire.VarintType), 1)
	unterminated := marshaledFrame(t, Frame{Type: TypeAck, Consumed: 5})
	cases := map[string][]byte{
		"empty frame":      {0x00},
		"missing type":     lengthPrefixed(unknownOnly),
		"wrong wire type":  lengthPrefixed(wrongWireType),
		"invalid protobuf": {0x02, 0xff, 0xff},
		"short length":     []byte("\n"),
		"unterminated":     unterminated[:len(unterminated)-1],
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := NewFrameReader(bytes.NewReader(input)).Read()
			if !errors.Is(err, ErrBadFrame) {
				t.Fatalf("Read() error = %v, want ErrBadFrame", err)
			}
		})
	}
}

func TestFrameReaderReturnsEOFAtCleanEnd(t *testing.T) {
	t.Parallel()

	if _, err := NewFrameReader(strings.NewReader("")).Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() of empty stream error = %v, want io.EOF", err)
	}

	reader := NewFrameReader(bytes.NewReader(lengthPrefixed(frameField(2, nil))))
	if _, err := reader.Read(); err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if _, err := reader.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after last frame error = %v, want io.EOF", err)
	}
}

func TestWriteFrameRefusesEmptyType(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	err := WriteFrame(&buf, Frame{Message: "no type"})
	if !errors.Is(err, ErrBadFrame) {
		t.Fatalf("WriteFrame() error = %v, want ErrBadFrame", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("WriteFrame() wrote %d bytes for a refused frame", buf.Len())
	}
}

func TestFrameLimitIncludesLFOnBothSides(t *testing.T) {
	t.Parallel()

	atLimit := messageFrame(t, MaxFrameBytes)
	var buf bytes.Buffer
	if err := WriteFrame(&buf, atLimit); err != nil {
		t.Fatalf("WriteFrame(frame of MaxFrameBytes) error = %v", err)
	}
	if buf.Len() != MaxFrameBytes {
		t.Fatalf("WriteFrame(frame of MaxFrameBytes) wrote %d bytes, want %d", buf.Len(), MaxFrameBytes)
	}
	got, err := NewFrameReader(&buf).Read()
	if err != nil {
		t.Fatalf("Read(frame of MaxFrameBytes) error = %v", err)
	}
	if len(got.Message) != len(atLimit.Message) {
		t.Fatalf("Read() message length = %d, want %d", len(got.Message), len(atLimit.Message))
	}

	overLimit := messageFrame(t, MaxFrameBytes+1)
	if err := WriteFrame(&buf, overLimit); !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("WriteFrame(frame of MaxFrameBytes+1) error = %v, want ErrFrameTooLong", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("WriteFrame(frame of MaxFrameBytes+1) wrote %d bytes", buf.Len())
	}

	_, err = NewFrameReader(bytes.NewReader(marshaledFrame(t, overLimit))).Read()
	if !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("Read(frame of MaxFrameBytes+1) error = %v, want ErrFrameTooLong", err)
	}
}

func TestFrameReaderStopsAtLimitWithoutLineEnd(t *testing.T) {
	t.Parallel()

	// A length of MaxFrameBytes+1 is refused on its own, so the reader never reads the endless body behind it.
	source := &endlessLine{limit: 2 * MaxFrameBytes}
	prefix := binary.AppendUvarint(nil, MaxFrameBytes+1)
	_, err := NewFrameReader(io.MultiReader(bytes.NewReader(prefix), source)).Read()
	if !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("Read() error = %v, want ErrFrameTooLong", err)
	}
	if source.read > MaxFrameBytes+ChunkBytes {
		t.Fatalf("Read() consumed %d bytes of an endless frame, want at most %d", source.read, MaxFrameBytes+ChunkBytes)
	}
}
