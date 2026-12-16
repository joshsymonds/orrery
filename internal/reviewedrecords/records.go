// Package reviewedrecords is the small codec for the reviewed records stream: a
// sequence of named, uncompressed payloads that one reviewed member carries.
//
// Each record is a 10-byte header followed by the name and the payload:
//
//	uint16 big endian  name length
//	uint64 big endian  payload length
//	name bytes         one safe UTF-8 file name
//	payload bytes      raw, uncompressed
//
// The stream is the concatenation of its records. An empty stream is valid.
// Nothing is extracted and no archive is interpreted.
package reviewedrecords

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode"
	"unicode/utf8"
)

// Name is the member file name the reviewed records stream is delivered under.
const Name = "reviewed-records-v1"

// ErrMalformed reports a stream or a name the codec refuses. Every framing
// refusal from Walk and every name refusal from Append or Walk wraps it.
var ErrMalformed = errors.New("malformed reviewed records")

const (
	headerSize   = 2 + 8
	maxNameBytes = 255
)

// reservedNames are file names a record may never take: the reviewed result
// file, the diagnostic dump and the stream's own name.
var reservedNames = map[string]bool{
	"result":          true,
	"diagnostic.dump": true,
	Name:              true,
}

// Append writes one record to w. The name must be a safe single file name; the
// payload is written exactly as given.
func Append(w io.Writer, name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	var header [headerSize]byte
	binary.BigEndian.PutUint16(header[0:2], uint16(len(name)))
	binary.BigEndian.PutUint64(header[2:10], uint64(len(data)))
	if _, err := w.Write(header[:]); err != nil {
		return fmt.Errorf("write record header: %w", err)
	}
	if _, err := io.WriteString(w, name); err != nil {
		return fmt.Errorf("write record name: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("write record payload: %w", err)
	}
	return nil
}

// Walk checks the whole stream's framing and names before it visits anything.
// A stream that is truncated, has trailing bytes, a duplicate name or an unsafe
// name is refused with no visit. Otherwise visit is called once per record, in
// stream order, and the first error it returns stops the walk and is returned.
// Each payload aliases data and must not be retained beyond the visit.
func Walk(data []byte, visit func(name string, payload []byte) error) error {
	records, err := parse(data)
	if err != nil {
		return err
	}
	for _, record := range records {
		if err := visit(record.name, record.payload); err != nil {
			return err
		}
	}
	return nil
}

type record struct {
	name    string
	payload []byte
}

// parse reads every record. Every length is compared with the bytes actually
// present before anything is sliced or converted, so a declared length never
// sizes an allocation.
func parse(data []byte) ([]record, error) {
	var records []record
	seen := make(map[string]bool)
	rest := data
	for len(rest) > 0 {
		if len(rest) < headerSize {
			return nil, fmt.Errorf("%w: truncated header or trailing bytes", ErrMalformed)
		}
		nameLen := uint64(binary.BigEndian.Uint16(rest[0:2]))
		payloadLen := binary.BigEndian.Uint64(rest[2:10])
		rest = rest[headerSize:]
		if nameLen > uint64(len(rest)) {
			return nil, fmt.Errorf("%w: truncated name", ErrMalformed)
		}
		name := string(rest[:nameLen])
		rest = rest[nameLen:]
		if err := checkName(name); err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: duplicate record %q", ErrMalformed, name)
		}
		seen[name] = true
		if payloadLen > uint64(len(rest)) {
			return nil, fmt.Errorf("%w: truncated payload of %q", ErrMalformed, name)
		}
		records = append(records, record{name: name, payload: rest[:payloadLen]})
		rest = rest[payloadLen:]
	}
	return records, nil
}

// checkName requires one non-empty UTF-8 file name of at most 255 bytes with no
// control or invisible format characters, line or paragraph separators, slash,
// backslash, and not one of the reserved names.
func checkName(name string) error {
	if name == "" || len(name) > maxNameBytes {
		return fmt.Errorf("%w: name length %d outside 1..%d", ErrMalformed, len(name), maxNameBytes)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: name is not UTF-8", ErrMalformed)
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return fmt.Errorf("%w: unsafe character %U in name", ErrMalformed, r)
		}
	}
	if name == "." || name == ".." || reservedNames[name] {
		return fmt.Errorf("%w: reserved name %q", ErrMalformed, name)
	}
	return nil
}
