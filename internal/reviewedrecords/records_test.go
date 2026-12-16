package reviewedrecords

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// frame builds one record by hand, without Append, so the tests can
// construct framing that Append itself refuses.
func frame(name string, nameLen uint16, payloadLen uint64, payload []byte) []byte {
	var out bytes.Buffer
	var header [10]byte
	binary.BigEndian.PutUint16(header[0:2], nameLen)
	binary.BigEndian.PutUint64(header[2:10], payloadLen)
	out.Write(header[:])
	out.WriteString(name)
	out.Write(payload)
	return out.Bytes()
}

type visited struct {
	name    string
	payload string
}

func collect(t *testing.T, data []byte) ([]visited, error) {
	t.Helper()
	var got []visited
	err := Walk(data, func(name string, payload []byte) error {
		got = append(got, visited{name: name, payload: string(payload)})
		return nil
	})
	return got, err
}

func appendAll(t *testing.T, records ...visited) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range records {
		if err := Append(&buf, r.name, []byte(r.payload)); err != nil {
			t.Fatalf("append %q: %v", r.name, err)
		}
	}
	return buf.Bytes()
}

func TestNameIsTheReviewedRecordsStreamName(t *testing.T) {
	if Name != "reviewed-records-v1" {
		t.Fatalf("Name = %q", Name)
	}
}

func TestRoundTripPreservesOrderNamesAndBytes(t *testing.T) {
	want := []visited{
		{name: "a.json", payload: `{"ok":true}`},
		{name: "empty", payload: ""},
		{name: "binary.bin", payload: "\x00\x01\xff\n"},
		{name: "ünïcode.txt", payload: "text"},
	}
	got, err := collect(t, appendAll(t, want...))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("visited %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWireFormatIsBigEndianLengthsNameThenRawPayload(t *testing.T) {
	var buf bytes.Buffer
	if err := Append(&buf, "x", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x00, 0x01, // name length, uint16 big endian
		0, 0, 0, 0, 0, 0, 0, 0x05, // payload length, uint64 big endian
		'x',
		'h', 'e', 'l', 'l', 'o',
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("encoded %x, want %x", buf.Bytes(), want)
	}
}

func TestEmptyStreamIsValidAndVisitsNothing(t *testing.T) {
	for _, data := range [][]byte{nil, {}} {
		got, err := collect(t, data)
		if err != nil {
			t.Fatalf("empty stream refused: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("empty stream visited %v", got)
		}
	}
}

func TestAppendNothingWritesNothing(t *testing.T) {
	var buf bytes.Buffer
	if err := Append(&buf, "a", nil); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 10+1 {
		t.Fatalf("empty payload wrote %d bytes", buf.Len())
	}
	got, err := collect(t, buf.Bytes())
	if err != nil || len(got) != 1 || got[0].payload != "" {
		t.Fatalf("empty payload did not round trip: %v %+v", err, got)
	}
}

func TestNamesThatAreNotSafeSingleFileNamesAreRefused(t *testing.T) {
	bad := map[string]string{
		"empty":            "",
		"dot":              ".",
		"dotdot":           "..",
		"slash":            "a/b",
		"leading-slash":    "/etc",
		"backslash":        `a\b`,
		"nul":              "a\x00b",
		"newline":          "a\nb",
		"tab":              "a\tb",
		"del":              "a\x7fb",
		"invalid-utf8":     "a\xffb",
		"result":           "result",
		"diagnostic":       "diagnostic.dump",
		"own-name":         Name,
		"too-long":         string(bytes.Repeat([]byte("a"), 256)),
		"c1-control":       "a\u0085b",
		"utf8-line-sep":    "a b",
		"nested-dotdot":    "a/../b",
		"trailing-newline": "name\n",
	}
	for label, name := range bad {
		t.Run(label, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Append(&buf, name, []byte("x")); err == nil {
				t.Fatalf("Append accepted %q", name)
			}
			if buf.Len() != 0 {
				t.Fatalf("Append wrote %d bytes for refused name", buf.Len())
			}
			if _, err := collect(t, frame(name, uint16(len(name)), 1, []byte("x"))); err == nil {
				t.Fatalf("Walk accepted hand-built name %q", name)
			}
		})
	}
}

func TestNameAtTheLimitIsAccepted(t *testing.T) {
	name := string(bytes.Repeat([]byte("a"), 255))
	got, err := collect(t, appendAll(t, visited{name: name, payload: "x"}))
	if err != nil || len(got) != 1 || got[0].name != name {
		t.Fatalf("255-byte name refused: %v", err)
	}
}

func TestDuplicateNamesAreRefused(t *testing.T) {
	data := appendAll(
		t,
		visited{name: "a", payload: "1"},
		visited{name: "b", payload: "2"},
		visited{name: "a", payload: "3"},
	)
	if _, err := collect(t, data); err == nil {
		t.Fatal("duplicate name accepted")
	}
}

func TestTruncationAtEveryInteriorPointIsRefused(t *testing.T) {
	first := appendAll(t, visited{name: "one", payload: "payload-one"})
	data := appendAll(t, visited{name: "one", payload: "payload-one"}, visited{name: "two", payload: "second"})
	boundary := len(first)
	for cut := 1; cut < len(data); cut++ {
		if cut == boundary {
			continue
		}
		if _, err := collect(t, data[:cut]); err == nil {
			t.Fatalf("truncation at byte %d accepted", cut)
		}
	}
}

func TestTruncatedRecordVisitsNothing(t *testing.T) {
	data := appendAll(t, visited{name: "ok", payload: "fine"})
	data = append(data, appendAll(t, visited{name: "cut", payload: "truncated"})[:12]...)
	visits := 0
	err := Walk(data, func(string, []byte) error { visits++; return nil })
	if err == nil {
		t.Fatal("truncated trailing record accepted")
	}
	if visits != 0 {
		t.Fatalf("visited %d records before refusing the stream", visits)
	}
}

func TestDeclaredPayloadLengthOverflowIsRefusedWithoutAllocation(t *testing.T) {
	for _, length := range []uint64{1 << 63, 1<<64 - 1, 1 << 32, 1 << 20} {
		data := frame("big", 3, length, []byte("tiny"))
		if _, err := collect(t, data); err == nil {
			t.Fatalf("declared payload length %d accepted", length)
		}
	}
}

func TestZeroLengthNameIsRefused(t *testing.T) {
	data := frame("", 0, 2, []byte("ab"))
	if _, err := collect(t, data); err == nil {
		t.Fatal("zero-length name accepted")
	}
}

func TestTrailingJunkIsRefused(t *testing.T) {
	valid := appendAll(t, visited{name: "a", payload: "x"})
	for _, junk := range [][]byte{{0}, {0, 1, 2}, bytes.Repeat([]byte{0xff}, 9)} {
		data := append(append([]byte{}, valid...), junk...)
		if _, err := collect(t, data); err == nil {
			t.Fatalf("trailing junk %x accepted", junk)
		}
	}
}

func TestInvalidRecordAfterValidOnesRefusesWholeStream(t *testing.T) {
	data := appendAll(t, visited{name: "good", payload: "ok"})
	data = append(data, frame("../escape", 9, 1, []byte("x"))...)
	visits := 0
	if err := Walk(data, func(string, []byte) error { visits++; return nil }); err == nil {
		t.Fatal("unsafe name after valid record accepted")
	}
	if visits != 0 {
		t.Fatalf("visited %d records of a refused stream", visits)
	}
}

func TestNestedStreamIsOpaquePayload(t *testing.T) {
	inner := appendAll(t, visited{name: "inner", payload: "deep"})
	got, err := collect(t, appendAll(t, visited{name: "outer", payload: string(inner)}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].payload != string(inner) {
		t.Fatalf("nested payload altered: %+v", got)
	}
}

func TestVisitErrorStopsWalkAndIsReturned(t *testing.T) {
	sentinel := errors.New("stop")
	data := appendAll(t, visited{name: "a", payload: "1"}, visited{name: "b", payload: "2"})
	visits := 0
	err := Walk(data, func(string, []byte) error {
		visits++
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("visit error not returned: %v", err)
	}
	if visits != 1 {
		t.Fatalf("visited %d records after the error", visits)
	}
}

func TestAppendReturnsWriterError(t *testing.T) {
	sentinel := errors.New("disk full")
	if err := Append(failingWriter{sentinel}, "a", []byte("x")); !errors.Is(err, sentinel) {
		t.Fatalf("writer error not returned: %v", err)
	}
}

func TestAppendRefusesNameBeyondTheWireFieldWithoutWriting(t *testing.T) {
	var buf bytes.Buffer
	name := string(bytes.Repeat([]byte("a"), math.MaxUint16+1))
	err := Append(&buf, name, []byte("x"))
	if !errors.Is(err, ErrMalformed) {
		t.Fatalf("oversize name error = %v, want ErrMalformed", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("Append wrote %d bytes for an oversize name", buf.Len())
	}
}

func TestNextRecordSplitsOneFrameAndRefusesTruncation(t *testing.T) {
	data := appendAll(t, visited{name: "a", payload: "xy"}, visited{name: "b", payload: "z"})
	name, payload, rest, err := nextRecord(data)
	if err != nil || string(name) != "a" || string(payload) != "xy" {
		t.Fatalf("first frame = %q %q, err %v", name, payload, err)
	}
	name, payload, rest, err = nextRecord(rest)
	if err != nil || string(name) != "b" || string(payload) != "z" || len(rest) != 0 {
		t.Fatalf("second frame = %q %q rest %d, err %v", name, payload, len(rest), err)
	}
	truncated := map[string][]byte{
		"short-header":    {0, 1, 'a'},
		"short-name":      frame("abc", 3, 0, nil)[:12],
		"short-payload":   frame("ab", 2, 9, []byte("x")),
		"header-overflow": frame("a", 1, 1<<63, []byte("x")),
	}
	for label, bad := range truncated {
		if _, _, _, err := nextRecord(bad); !errors.Is(err, ErrMalformed) {
			t.Fatalf("%s: nextRecord error = %v, want ErrMalformed", label, err)
		}
	}
}

func TestWalkPayloadsAliasTheStreamWithoutCopying(t *testing.T) {
	data := appendAll(t, visited{name: "a", payload: "first"}, visited{name: "b", payload: "second"})
	// Each payload starts after its 10-byte header and its name.
	wantStarts := []int{10 + 1, 16 + 10 + 1}
	var starts []*byte
	err := Walk(data, func(_ string, payload []byte) error {
		starts = append(starts, &payload[0])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, offset := range wantStarts {
		if starts[i] != &data[offset] {
			t.Fatalf("payload %d is a copy, not a view of the stream", i)
		}
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
