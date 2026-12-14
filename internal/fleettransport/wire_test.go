package fleettransport

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR7_Protocol(t *testing.T) {
	t.Run("round-trip/identity-source-and-grant", protocolManifest)
	t.Run("round-trip/streams-receipt-ack-and-cleanup", protocolReturn)
	t.Run("round-trip/absent-versus-zero", protocolPresence)
	t.Run("invalid-frame", protocolInvalid)
}

func protocolFence() *wire.Fence {
	return &wire.Fence{
		RequestId: "request-a", BoardId: "board-b", BoardGeneration: proto.Uint64(23), RulingId: "ruling-c",
		GrantId: "grant-d", LeaseId: "lease-e", HolderId: "holder-f", AttemptId: "attempt-g",
		Machine:        &fleetv1.FleetMachine{MachineId: "worker-h", Incarnation: "boot-i"},
		ManifestSha256: strings.Repeat("a", 64),
	}
}

func protocolPayload(t *testing.T, frame proto.Message) []byte {
	t.Helper()
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(frame)
	if err != nil {
		t.Fatal("could not encode fixture")
	}
	return data
}

func protocolPacket(data []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...)
}

// Check the actual byte boundary independently of our reader, then feed the
// concatenated stream back one byte at a time as on fragmented stdio.
func protocolRoundTrip(t *testing.T, frames ...*wire.Frame) []*wire.Frame {
	t.Helper()
	var stream bytes.Buffer
	for i, frame := range frames {
		start := stream.Len()
		if err := WriteFrame(&stream, frame); err != nil {
			t.Fatalf("write frame %d: %v", i, err)
		}
		if !bytes.Equal(stream.Bytes()[start:], protocolPacket(protocolPayload(t, frame))) {
			t.Fatalf("frame %d: prefix or deterministic body mismatch", i)
		}
	}
	size := stream.Len()
	src := iotest.OneByteReader(&stream)
	decoded := make([]*wire.Frame, 0, len(frames))
	for i, want := range frames {
		got, err := ReadFrame(src)
		if err != nil || !proto.Equal(got, want) {
			t.Fatalf("frame %d: identity or payload mismatch, read error: %v", i, err)
		}
		decoded = append(decoded, got)
	}
	if _, err := ReadFrame(src); !errors.Is(err, io.EOF) {
		t.Fatal("missing clean end of stream")
	}
	t.Logf("%d frames, %d bytes: lengths, identities and typed fields match", len(frames), size)
	return decoded
}

func protocolManifest(t *testing.T) {
	fence := protocolFence()
	challenge := []byte("invented-challenge")
	tool := &fleetv1.FleetComponent{Version: "r1", Sha256: strings.Repeat("b", 64)}
	blob := &wire.Blob{Sha256: strings.Repeat("c", 64), SizeBytes: 4}
	file := &wire.File{Path: "tool.lock", Mode: 0o100644, Content: blob, GitOid: "object-a"}
	manifest := &wire.Manifest{
		Pins: &fleetv1.FleetPins{
			CodeRevision: &fleetv1.FleetRevision{Commit: "head", Tree: "code", Sha256: "source"},
			Declaration: &fleetv1.FleetRevision{
				Commit: "decl",
				Tree:   "tree",
				Blob:   "decl-blob",
				Sha256: "decl-digest",
			},
			Source:             fleetv1.FleetSource_FLEET_SOURCE_INSTALLED,
			DeclarationVersion: 1,
			Profile:            "portable",
			LockPath:           file.Path,
			LockSha256:         blob.Sha256,
			ToolEntry:          "test",
			Runner:             tool,
			Policy:             &fleetv1.FleetComponent{Version: "p1"},
			Capabilities:       &fleetv1.FleetComponent{Version: "c1"},
		},
		Origin: &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "first"},
		Argv:   []string{"test", "two words", "*"}, Tree: ".", Code: []*wire.File{file},
		Comparison: &wire.Comparison{
			Base:            &fleetv1.FleetRevision{Commit: "base", Tree: "earlier"},
			MergeBaseCommit: "ancestor",
			BaseFiles: []*wire.File{
				file,
			},
			Objects: []*wire.GitObject{{Kind: wire.GitKind_GIT_KIND_TREE, Oid: "tree", Content: blob}},
		},
		Edits: []*wire.Edit{
			{Path: "gone", Change: &wire.Edit_Delete{Delete: &wire.Delete{}}},
			{Path: "run", Change: &wire.Edit_Write{Write: &wire.File{Path: "run", Mode: 0o100755, Content: blob}}},
		},
		PortableInputs: []*wire.File{{Path: "sample", Content: blob}}, InstalledTreeSha256: "installed",
		Tool: &wire.Tool{ClosureSha256: "expected", Cache: wire.Cache_CACHE_ATTEMPT},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(100),
			Files:    wire.Delivery_DELIVERY_RETURN,
			Dumps:    wire.Delivery_DELIVERY_DENY,
			Outputs:  []*wire.Output{{Path: "report", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN}},
		},
		DeviceIds: []string{"device-q"}, LeaseExpires: &timestamppb.Timestamp{Seconds: 111},
	}
	fence.ManifestSha256 = fmt.Sprintf("%x", sha256.Sum256(protocolPayload(t, manifest)))
	protocolRoundTrip(
		t,
		&wire.Frame{Version: 1, Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: challenge}}},
		&wire.Frame{
			Version: 1,
			Operation: &wire.Frame_Ready{
				Ready: &wire.Ready{Challenge: challenge, Machine: fence.Machine, Helper: tool, Runner: tool},
			},
		},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Prepare{Prepare: manifest}},
		&wire.Frame{
			Version:   1,
			Fence:     fence,
			Operation: &wire.Frame_Upload{Upload: &wire.Chunk{Sha256: blob.Sha256, Data: []byte("data")}},
		},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Launch{Launch: &wire.Launch{}}},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}}},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Cancel{Cancel: &wire.Cancel{}}},
	)
}

func protocolReturn(t *testing.T) {
	fence := protocolFence()
	cursor := &wire.Cursor{StdoutOffset: 7, StderrOffset: 12, DiagnosticOffset: 4}
	readings := &fleetv1.FleetReadings{
		AttemptId:      fence.AttemptId,
		Machine:        fence.Machine,
		Actual:         &fleetv1.FleetDimensions{RamBytes: proto.Int64(4096), VramBytes: proto.Int64(8192)},
		WallUsec:       proto.Int64(100),
		CpuUsec:        proto.Int64(300),
		GpuUtilization: proto.Float64(0.4),
		DeviceIds:      []string{"device-q"},
	}
	evidence := &fleetv1.FleetEvidence{ArtifactId: "report-j", SizeBytes: 4, Sha256: strings.Repeat("d", 64)}
	receipt := &wire.Receipt{
		Result: &fleetv1.FleetResult{AttemptId: fence.AttemptId, LeaseId: fence.LeaseId, Machine: fence.Machine,
			Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED, ExitStatus: proto.Int32(75)},
		Readings:            readings,
		InstalledTreeSha256: "tree",
		ClosureSha256:       "closure",
		Base:                &fleetv1.FleetRevision{Commit: "base"},
		Artifacts: []*wire.Artifact{
			{Output: &wire.Output{Path: "report", Delivery: wire.Delivery_DELIVERY_RETURN}, Evidence: evidence},
		},
		Stdout:     &wire.Blob{Sha256: "stdout", SizeBytes: 10},
		Stderr:     &wire.Blob{Sha256: "stderr", SizeBytes: 12},
		Diagnostic: &wire.Blob{Sha256: "diagnostic", SizeBytes: 4},
	}
	sealed := &wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Receipt{Receipt: receipt}}
	digest, err := ReceiptSHA256(fence, receipt)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(protocolPayload(t, sealed))) {
		t.Fatal("collection digest does not match fenced receipt bytes")
	}
	ack := &wire.CollectionAck{
		ReceiptSha256: digest,
		Disposition:   &wire.CollectionAck_CommittedResultId{CommittedResultId: "result-k"},
	}
	cleanup := &wire.CleanupReceipt{CleanupId: "cleanup-l", Collection: ack, ScopeEmpty: true, WorkspaceRemoved: true,
		SpoolRemoved: true, BusyReleased: true, Completed: &timestamppb.Timestamp{Seconds: 99}}
	protocolRoundTrip(
		t,
		&wire.Frame{
			Version:   1,
			Fence:     fence,
			Operation: &wire.Frame_Status{Status: &wire.Status{Phase: wire.Phase_PHASE_RUNNING, Available: cursor}},
		},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Resume{Resume: cursor}},
		&wire.Frame{
			Version: 1,
			Fence:   fence,
			Operation: &wire.Frame_Progress{
				Progress: &wire.Progress{Channel: wire.Channel_CHANNEL_STDOUT, Offset: 7, Redacted: []byte("ok\n")},
			},
		},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Pulse{Pulse: readings}},
		sealed,
		&wire.Frame{
			Version: 1,
			Fence:   fence,
			Operation: &wire.Frame_Collect{
				Collect: &wire.Collect{ReceiptSha256: ack.ReceiptSha256, Sha256: evidence.Sha256, Offset: 2},
			},
		},
		&wire.Frame{
			Version: 1,
			Fence:   fence,
			Operation: &wire.Frame_Download{
				Download: &wire.Chunk{Sha256: evidence.Sha256, Offset: 2, Data: []byte{0, 255}},
			},
		},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Acknowledge{Acknowledge: ack}},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Collected{Collected: ack}},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Cleanup{Cleanup: &wire.Cleanup{}}},
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Cleaned{Cleaned: cleanup}},
	)
}

func protocolPresence(t *testing.T) {
	fence := protocolFence()
	fence.BoardGeneration = proto.Uint64(0)
	frames := protocolRoundTrip(
		t,
		&wire.Frame{Version: 1, Fence: fence, Operation: &wire.Frame_Receipt{Receipt: &wire.Receipt{
			Result: &fleetv1.FleetResult{ExitStatus: proto.Int32(0)},
			Readings: &fleetv1.FleetReadings{
				CpuUsec: proto.Int64(0),
				Actual:  &fleetv1.FleetDimensions{GpuCount: proto.Int64(0)},
			},
		}}},
		&wire.Frame{
			Version:   1,
			Fence:     fence,
			Operation: &wire.Frame_Receipt{Receipt: &wire.Receipt{Result: &fleetv1.FleetResult{EffectUncertain: true}}},
		},
	)
	first, second := frames[0].GetReceipt(), frames[1].GetReceipt()
	if first.Result.ExitStatus == nil || second.Result.ExitStatus != nil || first.Readings.CpuUsec == nil ||
		first.Readings.WallUsec != nil || first.Readings.Actual.GpuCount == nil || first.Readings.Actual.VramBytes != nil {
		t.Fatal("missing and measured zero became indistinguishable")
	}
	t.Log("zero exit, CPU and GPU count preserved; missing exit, wall time and VRAM remain absent")
}

func protocolInvalid(t *testing.T) {
	valid := &wire.Frame{Version: 1, Fence: protocolFence(), Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}}}
	payload := protocolPayload(t, valid)
	unknown := protowire.AppendBytes(protowire.AppendTag(nil, 99, protowire.BytesType), nil)
	duplicate := protowire.AppendBytes(protowire.AppendTag(nil, 10, protowire.BytesType), nil)
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"missing-frame", nil, io.EOF},
		{"zero-length", make([]byte, 4), ErrLength},
		{"oversized", binary.BigEndian.AppendUint32(nil, MaxFrameBytes+1), ErrLength},
		{"max-uint32", bytes.Repeat([]byte{255}, 4), ErrLength},
		{"truncated-header", []byte{0, 0, 1}, io.ErrUnexpectedEOF},
		{"missing-body", []byte{0, 0, 0, 1}, io.ErrUnexpectedEOF},
		{"truncated-body", protocolPacket(payload)[:len(payload)+3], io.ErrUnexpectedEOF},
		{"malformed-protobuf-length", protocolPacket([]byte{8, 1, 18, 255, 255, 255, 255, 15}), ErrFrame},
		{"unknown-operation", protocolPacket(append([]byte{8, 1}, unknown...)), ErrFrame},
		{"unknown-alongside-known", protocolPacket(slices.Concat(payload, unknown)), ErrFrame},
		{"multiple-operations", protocolPacket(slices.Concat(payload, duplicate)), ErrFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ReadFrame(bytes.NewReader(tc.data)); got != nil || !errors.Is(err, tc.want) {
				t.Fatalf("expected rejection %v, got error %v", tc.want, err)
			}
		})
	}
	for _, tc := range []struct {
		name  string
		alter func(*wire.Frame)
		want  error
	}{
		{"missing-version", func(f *wire.Frame) { f.Version = 0 }, ErrVersion},
		{"unsupported-version", func(f *wire.Frame) { f.Version = 2 }, ErrVersion},
		{"missing-operation", func(f *wire.Frame) { f.Operation = nil }, ErrFrame},
		{"preflight-with-attempt", func(f *wire.Frame) {
			f.Operation = &wire.Frame_Hello{Hello: &wire.Hello{Challenge: []byte("invented")}}
		}, ErrFrame},
		{"missing-helper-identity", func(f *wire.Frame) {
			f.Operation = &wire.Frame_Ready{Ready: &wire.Ready{
				Challenge: []byte("invented"), Machine: f.Fence.Machine,
				Runner: &fleetv1.FleetComponent{Version: "r1", Sha256: strings.Repeat("c", 64)},
				Helper: &fleetv1.FleetComponent{Version: "h1"},
			}}
			f.Fence = nil
		}, ErrFrame},
		{"missing-fence", func(f *wire.Frame) { f.Fence = nil }, ErrFrame},
		{"manifest-mismatch", func(f *wire.Frame) {
			f.Operation = &wire.Frame_Prepare{Prepare: &wire.Manifest{Pins: &fleetv1.FleetPins{Profile: "changed"}}}
		}, ErrFrame},
		{"missing-generation", func(f *wire.Frame) { f.Fence.BoardGeneration = nil }, ErrFrame},
		{"missing-incarnation", func(f *wire.Frame) { f.Fence.Machine.Incarnation = "" }, ErrFrame},
		{"unknown-nested", func(f *wire.Frame) { f.Fence.Machine.ProtoReflect().SetUnknown(unknown) }, ErrFrame},
		{"unknown-enum", func(f *wire.Frame) { f.Operation = &wire.Frame_Refused{Refused: &wire.Refusal{Reason: 99}} }, ErrFrame},
		{"oversized-write", func(f *wire.Frame) {
			f.Operation = &wire.Frame_Upload{Upload: &wire.Chunk{Data: make([]byte, MaxFrameBytes)}}
		}, ErrLength},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := proto.CloneOf(valid)
			tc.alter(bad)
			var dst bytes.Buffer
			if err := WriteFrame(&dst, bad); !errors.Is(err, tc.want) || dst.Len() != 0 {
				t.Fatalf("invalid write: bytes=%d err=%v", dst.Len(), err)
			}
			if got, err := ReadFrame(
				bytes.NewReader(protocolPacket(protocolPayload(t, bad))),
			); !errors.Is(err, tc.want) ||
				got != nil {
				t.Fatalf("invalid read: error=%v", err)
			}
		})
	}
	t.Run("nil-operation-body", func(t *testing.T) {
		bad := proto.CloneOf(valid)
		bad.Operation = &wire.Frame_Inspect{}
		if err := WriteFrame(io.Discard, bad); !errors.Is(err, ErrFrame) {
			t.Fatal("missing operation body accepted")
		}
	})
}
