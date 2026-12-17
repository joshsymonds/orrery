package fleettransport

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ProtocolVersion is independent of node negotiation. Stream larger objects
// in chunks; the limit applies to the whole encoded frame excluding its prefix.
const (
	ProtocolVersion = 1
	MaxFrameBytes   = 4 << 20
)

// Framing errors never include bytes or details from the decoded message.
var (
	ErrFrame   = errors.New("invalid private attempt frame")
	ErrVersion = errors.New("unsupported private attempt protocol")
	ErrLength  = errors.New("invalid private attempt frame length")
)

// ReadFrame consumes exactly one frame. Only EOF before the first prefix byte
// is a clean end of stream. On any error abandon the link; never resynchronize.
func ReadFrame(src io.Reader) (*wire.Frame, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(src, prefix[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("read attempt frame length: %w", err)
	}
	size := binary.BigEndian.Uint32(prefix[:])
	if size == 0 || size > MaxFrameBytes {
		return nil, ErrLength
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(src, payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("read attempt frame: %w", err)
	}
	frame := new(wire.Frame)
	if err := proto.Unmarshal(payload, frame); err != nil {
		return nil, ErrFrame
	}
	if err := checkFrame(frame); err != nil {
		return nil, err
	}
	// Unmarshal alone accepts multiple operations (last wins), merged
	// singular fields and non-minimal lengths. v1 has a single encoding.
	canonical, err := proto.MarshalOptions{Deterministic: true}.Marshal(frame)
	if err != nil || !bytes.Equal(payload, canonical) {
		return nil, ErrFrame
	}
	return frame, nil
}

// WriteFrame validates before writing even the prefix. Serialize writers on a
// link; a short write is link failure, not permission to resend an operation.
func WriteFrame(dst io.Writer, frame *wire.Frame) error {
	if err := checkFrame(frame); err != nil {
		return err
	}
	size := proto.Size(frame)
	if size <= 0 || size > MaxFrameBytes {
		return ErrLength
	}
	buf := make([]byte, 4, 4+size)
	binary.BigEndian.PutUint32(buf, uint32(size))
	buf, err := proto.MarshalOptions{Deterministic: true}.MarshalAppend(buf, frame)
	if err != nil {
		return ErrFrame
	}
	n, err := dst.Write(buf)
	if err != nil {
		return fmt.Errorf("write attempt frame: %w", err)
	}
	if n != len(buf) {
		return io.ErrShortWrite
	}
	return nil
}

// ManifestSHA256 binds the exact transferable subset, independently of the
// repository-wide R1 digest. Both parties must still check disclosure policy.
func ManifestSHA256(manifest *wire.Manifest) (string, error) {
	if manifest.GetPins() == nil || !knownMessage(manifest.ProtoReflect()) {
		return "", ErrFrame
	}
	if err := checkReviewed(manifest.GetReviewed()); err != nil {
		return "", err
	}
	return messageDigest(manifest)
}

// ReceiptSHA256 includes the fence so collection cannot acknowledge a
// different attempt even when all returned bytes and measurements match.
func ReceiptSHA256(fence *wire.Fence, receipt *wire.Receipt) (string, error) {
	frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Receipt{Receipt: receipt}}
	if err := checkFrame(frame); err != nil {
		return "", err
	}
	return messageDigest(frame)
}

func messageDigest(message proto.Message) (string, error) {
	if proto.Size(message) > MaxFrameBytes {
		return "", ErrLength
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		return "", ErrFrame
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

// This checks framing, not the grant, operation order or payload semantics.
// Each adapter must still verify its inputs against independent local facts.
func checkFrame(frame *wire.Frame) error {
	if frame.GetVersion() != ProtocolVersion {
		return ErrVersion
	}
	message := frame.ProtoReflect()
	if message.WhichOneof(message.Descriptor().Oneofs().ByName("operation")) == nil || !knownMessage(message) {
		return ErrFrame
	}
	switch op := frame.Operation.(type) {
	case *wire.Frame_Hello:
		if frame.Fence != nil || len(op.Hello.Challenge) == 0 {
			return ErrFrame
		}
	case *wire.Frame_Ready:
		if frame.Fence != nil || !completeReady(op.Ready) {
			return ErrFrame
		}
	default:
		return checkFence(frame)
	}
	return nil
}

func checkFence(frame *wire.Frame) error {
	if !completeFence(frame.Fence) {
		return ErrFrame
	}
	if manifest := frame.GetPrepare(); manifest != nil {
		digest, err := ManifestSHA256(manifest)
		if err != nil {
			return err
		}
		if digest != frame.Fence.ManifestSha256 {
			return ErrFrame
		}
	}
	return nil
}

func completeReady(ready *wire.Ready) bool {
	return len(ready.GetChallenge()) != 0 && ready.Machine.GetMachineId() != "" &&
		ready.Machine.GetIncarnation() != "" && ready.Helper.GetVersion() != "" && validSHA256(ready.Helper.GetSha256()) &&
		ready.Runner.GetVersion() != "" && validSHA256(ready.Runner.GetSha256())
}

func validSHA256(value string) bool {
	return len(value) == sha256.Size*2 && strings.Trim(value, "0123456789abcdef") == ""
}

func completeFence(fence *wire.Fence) bool {
	if fence == nil || fence.BoardGeneration == nil || !validSHA256(fence.ManifestSha256) {
		return false
	}
	for _, id := range []string{fence.RequestId, fence.BoardId, fence.RulingId, fence.GrantId, fence.LeaseId,
		fence.HolderId, fence.AttemptId, fence.Machine.GetMachineId(), fence.Machine.GetIncarnation()} {
		if strings.TrimSpace(id) == "" {
			return false
		}
	}
	return true
}

// isSizingSources reports whether field is the only map v1 declares: FleetProvenance.sizing_sources, from FleetDimensions
// field names to their history, profile, requester or fallback source. It is matched by descriptor identity, so a map of
// the same shape anywhere else stays refused.
func isSizingSources(field protoreflect.FieldDescriptor) bool {
	return field == (&fleetv1.FleetProvenance{}).ProtoReflect().Descriptor().Fields().ByName("sizing_sources")
}

// Reject unknown fields recursively, including fields added to shared fleet types, and every map except
// sizing_sources. Unknown enum numbers are not in GetUnknown.
func knownMessage(message protoreflect.Message) bool {
	if !message.IsValid() || len(message.GetUnknown()) != 0 {
		return false
	}
	valid := true
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.IsList() {
			list := value.List()
			for i := range list.Len() {
				if !knownValue(field, list.Get(i)) {
					valid = false
					break
				}
			}
		} else {
			valid = knownValue(field, value)
		}
		return valid
	})
	return valid
}

func knownMap(field protoreflect.FieldDescriptor, entries protoreflect.Map) bool {
	valid := true
	entries.Range(func(_ protoreflect.MapKey, value protoreflect.Value) bool {
		valid = knownValue(field.MapValue(), value)
		return valid
	})
	return valid
}

func knownValue(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
	switch {
	case field.IsMap():
		return isSizingSources(field) && knownMap(field, value.Map())
	case field.Message() != nil:
		return knownMessage(value.Message())
	case field.Enum() != nil:
		return field.Enum().Values().ByNumber(value.Enum()) != nil
	default:
		return true
	}
}
