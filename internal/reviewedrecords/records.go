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
	"math"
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

// Append writes one record to w. The name must be a safe single file name; the
// payload is written exactly as given.
func Append(w io.Writer, name string, data []byte) error {
	nameLen := len(name)
	if nameLen > math.MaxUint16 {
		return fmt.Errorf("%w: name length %d exceeds the 16-bit wire field", ErrMalformed, nameLen)
	}
	if err := checkName(name); err != nil {
		return err
	}
	var header [headerSize]byte
	binary.BigEndian.PutUint16(header[0:2], uint16(nameLen))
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
	if err := validate(data); err != nil {
		return err
	}
	return scan(data, func(name, payload []byte) error {
		return visit(string(name), payload)
	})
}

// validate checks the framing of every record, every name and the uniqueness of
// the names. It visits nothing and keeps only the names, never a payload.
func validate(data []byte) error {
	seen := make(map[string]bool)
	return scan(data, func(raw, _ []byte) error {
		name := string(raw)
		if err := checkName(name); err != nil {
			return err
		}
		if seen[name] {
			return fmt.Errorf("%w: duplicate record %q", ErrMalformed, name)
		}
		seen[name] = true
		return nil
	})
}

// scan calls fn with the raw name and payload of each record in stream order. A
// framing error stops the scan before fn sees the broken record; an error from fn
// stops it and is returned unchanged.
func scan(data []byte, fn func(name, payload []byte) error) error {
	rest := data
	for len(rest) > 0 {
		var name, payload []byte
		var err error
		name, payload, rest, err = nextRecord(rest)
		if err != nil {
			return err
		}
		if fnErr := fn(name, payload); fnErr != nil {
			return fnErr
		}
	}
	return nil
}

// nextRecord splits the first record from rest. Every length is compared with the
// bytes actually present before anything is sliced, so a declared length never
// sizes an allocation. The name is not checked here.
func nextRecord(rest []byte) (name, payload, remaining []byte, err error) {
	if len(rest) < headerSize {
		return nil, nil, nil, fmt.Errorf("%w: truncated header or trailing bytes", ErrMalformed)
	}
	nameLen := uint64(binary.BigEndian.Uint16(rest[0:2]))
	payloadLen := binary.BigEndian.Uint64(rest[2:10])
	rest = rest[headerSize:]
	if nameLen > uint64(len(rest)) {
		return nil, nil, nil, fmt.Errorf("%w: truncated name", ErrMalformed)
	}
	name, rest = rest[:nameLen], rest[nameLen:]
	if payloadLen > uint64(len(rest)) {
		return nil, nil, nil, fmt.Errorf("%w: truncated payload", ErrMalformed)
	}
	return name, rest[:payloadLen], rest[payloadLen:], nil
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
	if name == "." || name == ".." || isReservedName(name) {
		return fmt.Errorf("%w: reserved name %q", ErrMalformed, name)
	}
	return nil
}

// isReservedName reports the file names a record may never take: the reviewed
// result file, the diagnostic dump and the stream's own name.
func isReservedName(name string) bool {
	switch name {
	case "result", "diagnostic.dump", Name:
		return true
	}
	return false
}
