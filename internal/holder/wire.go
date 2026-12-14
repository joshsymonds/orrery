// Package holder runs one child process for any controller: it spools the child's stdout to disk, keeps a stderr
// tail, holds the session's lock and serves a versioned socket.
package holder

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	holderv1 "github.com/joshsymonds/orrery/internal/gen/orrery/holder/v1"
)

// WireVersion is the protocol version this holder speaks. It is raised only by an incompatible change. Version 2 is the
// protobuf wire of orrery.holder.v1: a holder of version 1 speaks JSON lines, which no frame of this version is sent to.
const WireVersion = 2

// legacyWireVersion is the wire version of the JSON wire, which a holder speaks before it writes its wire file and before
// protobuf. No frame of this build is sent to a holder of it.
const legacyWireVersion = 1

// A uvarint carries its value seven bits to a byte, least significant group first, and a byte whose high bit is set is
// followed by another. A 64-bit value takes at most ten bytes, the last of which may hold only one bit.
const (
	uvarintPayloadBits = 7
	uvarintPayloadMask = 0x7f
	uvarintMoreBit     = 0x80
	uvarintMaxShift    = 63
)

// wireFileMode is the mode of the wire file: only the holder's user may open it.
const wireFileMode os.FileMode = 0o600

const (
	// MaxFrameBytes bounds one frame: its length prefix and its marshaled Frame together.
	MaxFrameBytes = 32 << 20

	// ChunkBytes bounds the stdout bytes in one out frame.
	ChunkBytes = 64 << 10
)

// Frame types. A controller sends hello, attach, ack, write and stop. A holder sends hello, attached, out,
// written, stopped, exit and error.
const (
	TypeHello    = "hello"
	TypeStop     = "stop"
	TypeStopped  = "stopped"
	TypeAttach   = "attach"
	TypeAttached = "attached"
	TypeOut      = "out"
	TypeAck      = "ack"
	TypeWrite    = "write"
	TypeWritten  = "written"
	TypeExit     = "exit"
	TypeError    = "error"
)

// Reasons an Exit record gives for the child's end.
const (
	// ReasonExited means the child ended on its own.
	ReasonExited = "exited"
	// ReasonStopped means a controller's stop, or a signal to the holder, stopped the child.
	ReasonStopped = "stopped"
	// ReasonLimit means a gate child ran past its gate limit, so the holder stopped it.
	ReasonLimit = "limit"
)

var (
	// ErrFrameTooLong marks a frame larger than MaxFrameBytes, its length prefix included.
	ErrFrameTooLong = errors.New("holder: frame exceeds limit")

	// ErrBadFrame marks input that is not a frame: a length that does not hold a marshaled holder/v1 Frame, a frame
	// with no message, or a frame whose stream ends before its length.
	ErrBadFrame = errors.New("holder: bad frame")
)

// Frame is one protocol message. Type is always present. Every other field is zero unless the frame's type carries
// it, and each field's comment names the frame types that carry it.
type Frame struct {
	// Type is one of the Type constants. Every frame carries it.
	Type string
	// Version is the WireVersion the sender speaks. hello carries it, both ways.
	Version int
	// Session names the holder's session. The holder's hello carries it.
	Session string
	// ReplayFrom is a stdout offset. attach carries the offset its out frames start at; ack carries the offset
	// below which the controller needs no output again, so the holder may delete segments wholly below it; attached
	// carries the spool's replay-from offset, the floor a re-attaching controller acks at or above.
	ReplayFrom int64
	// Consumed is the stdout offset the controller has consumed. ack carries it, and attached carries the spool's
	// consumed offset. The holder reads the child's stdout no further than the cap above it.
	Consumed int64
	// Start is the first stdout offset the spool still holds. attached carries it.
	Start int64
	// End is the stdout offset just past the last byte the spool holds. attached carries it.
	End int64
	// Written lists the IDs of writes already applied to the child's stdin and not yet settled, in the order they were
	// written. attached carries it, so the controller does not resend them.
	Written []string
	// Settled lists the IDs of stdin writes the controller has settled. ack carries them, and the holder forgets each one.
	Settled []string
	// Offset is the stdout offset of Data's first byte. out carries it.
	Offset int64
	// Data is the payload. out carries stdout bytes and write carries stdin bytes.
	Data []byte
	// ID names a stdin write. write carries the controller's ID; written and error echo it.
	ID string
	// Duplicate is true when written answers a write whose ID was already applied, so nothing was written again.
	Duplicate bool
	// Exit is the exit record. exit carries it.
	Exit *Exit
	// Message is the reason for an error frame. error carries it.
	Message string
}

// GateCost is what a gate cost its holder's scope while it ran: the CPU time the scope used, the most memory it
// reached, what its processes used of the GPUs, the longest stall of its run and the time its CPU pressure counted as
// full.
type GateCost struct {
	Execution *fleetv1.FleetReadings
	// CPUUsec is the scope's CPU time in microseconds, from the usage_usec of its cpu.stat.
	CPUUsec int64
	// PeakBytes is the most memory the scope reached in bytes, from its memory.peak.
	PeakBytes int64
	// GPU is what the scope's processes used of the GPUs while the gate ran, as the holder sampled it. It is nil when no
	// GPU was sampled: no nvidia-smi ran, or no sample of one succeeded.
	GPU *GPUUse
	// LongestStallUsec is the longest stall of the gate's run in microseconds. It is nil when the holder sampled no stall.
	LongestStallUsec *int64
	// HeldUsec is the time the scope's cpu.pressure counts as full, in microseconds. It is nil when it was not read.
	HeldUsec *int64
}

// GPUUse is what a gate's scope's processes used of the GPUs while the gate ran, as the holder sampled it.
type GPUUse struct {
	// GPUUsec is the GPU time in microseconds: each sample's SM percent of the scope's processes times the sample's
	// interval, summed over the samples.
	GPUUsec int64
	// PeakVRAMBytes is the most video memory the scope's processes held at once, in bytes: the largest sum, over the
	// samples, of the video memory of the processes in each.
	PeakVRAMBytes int64
}

// Exit records how the child ended. The holder writes it to the exit file and sends it in the exit frame.
type Exit struct {
	// Reason is one of the Reason constants.
	Reason string
	// Code is the child's exit status, or -1 when a signal ended it.
	Code int
	// Signal names the signal that ended the child, and is empty otherwise.
	Signal string
	// StdoutEnd is the stdout offset just past the last byte the spool holds.
	StdoutEnd int64
	// Stdout is the tail of the child's stdout, kept apart from Stderr. Only a gate keeps one.
	Stdout string
	// StdoutBytes is the total number of bytes the child wrote to its stdout, of which Stdout holds the newest. Only a gate
	// keeps a stdout tail, so a child that is no gate reads zero, and so does a record that holds none, as an older
	// holder's does.
	StdoutBytes int64
	// Stderr is the tail of the child's stderr. When the scope's memory cap killed a process while the child ran, its
	// last line names the cap and MemoryKills.
	Stderr string
	// StderrBytes is the total number of bytes the child wrote to its stderr, of which Stderr holds the newest. It counts
	// the child's own output only, not a fault the holder appends to Stderr, and a record that holds none reads zero.
	StderrBytes int64
	// KeyLines are the key lines of the child's stdout and stderr, read from the whole of each stream before its tail
	// is cut, in the order the child wrote them, as a keylines.Collector keeps them. Only a gate keeps them, and a
	// record that holds none, as an older holder's does, has none.
	KeyLines []string
	// MemoryKills is the number of processes of the holder's scope the kernel killed at the scope's memory cap while the
	// child ran, from the scope's memory.events. It is zero for a holder that runs in no scope.
	MemoryKills int
	// Cost is what the gate cost its holder's scope, read as the child ends. It is set for a gate whose scope's files could
	// be read. A record with neither Cost nor CostUnread, as an older holder wrote, reads as not measured.
	Cost *GateCost
	// CostUnread says why Cost could not be read for a gate: the holder runs in no holder scope, or a file of its scope is
	// missing or malformed. It is empty when Cost is set, and a holder with no gate limit records neither.
	CostUnread string
}

// The frame on a holder's socket is a uvarint, the length of the marshaled frame in bytes, written least significant
// group first as encoding/binary.AppendUvarint writes it, followed by the marshaled orrery.holder.v1 Frame. The length
// and the marshaled frame are at most MaxFrameBytes together. A reader refuses a length past that bound before it reads
// the frame.

// WriteFrame writes frame as its length prefix and its marshaled holder/v1 Frame, with a single Write call. It refuses a
// frame with no Type (ErrBadFrame), a frame of a type this wire does not know (ErrBadFrame), and a frame whose length
// prefix and marshaled Frame together exceed MaxFrameBytes (ErrFrameTooLong).
func WriteFrame(writer io.Writer, frame Frame) error {
	if frame.Type == "" {
		return fmt.Errorf("%w: empty type", ErrBadFrame)
	}
	msg, err := frameMessage(frame)
	if err != nil {
		return err
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("holder: encode frame: %w", err)
	}
	wire := binary.AppendUvarint(nil, uint64(len(body)))
	if len(wire)+len(body) > MaxFrameBytes {
		return ErrFrameTooLong
	}
	wire = append(wire, body...)
	if _, err = writer.Write(wire); err != nil {
		return fmt.Errorf("holder: write frame: %w", err)
	}
	return nil
}

// FrameReader reads frames from a stream.
type FrameReader struct {
	reader *bufio.Reader
}

// NewFrameReader returns a FrameReader over r.
func NewFrameReader(r io.Reader) *FrameReader {
	return &FrameReader{reader: bufio.NewReader(r)}
}

// Read returns the next frame. It returns io.EOF at a clean end of stream, ErrFrameTooLong for a frame past
// MaxFrameBytes, refused before any of it is read, and ErrBadFrame, wrapping the cause where there is one, for input
// that is not a frame.
func (r *FrameReader) Read() (Frame, error) {
	size, err := r.readLength()
	if err != nil {
		return Frame{}, err
	}
	body := make([]byte, size)
	if _, err = io.ReadFull(r.reader, body); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return Frame{}, fmt.Errorf("%w: stream ends before the frame's %d bytes", ErrBadFrame, size)
		}
		return Frame{}, fmt.Errorf("holder: read frame: %w", err)
	}
	var msg holderv1.Frame
	if err = proto.Unmarshal(body, &msg); err != nil {
		return Frame{}, fmt.Errorf("%w: %w", ErrBadFrame, err)
	}
	return frameFromMessage(&msg)
}

// readLength returns the length of the next frame's marshaled holder/v1 Frame. It returns io.EOF at a clean end of
// stream. A length whose frame, prefix included, is past MaxFrameBytes is ErrFrameTooLong, and so is a prefix too long
// to be a uvarint of a 64-bit length.
func (r *FrameReader) readLength() (uint64, error) {
	var size uint64
	for shift := uint(0); ; shift += uvarintPayloadBits {
		octet, err := r.reader.ReadByte()
		if err != nil {
			switch {
			case errors.Is(err, io.EOF) && shift == 0:
				return 0, io.EOF
			case errors.Is(err, io.EOF):
				return 0, fmt.Errorf("%w: frame length ends early", ErrBadFrame)
			default:
				return 0, fmt.Errorf("holder: read frame: %w", err)
			}
		}
		if shift == uvarintMaxShift && octet > 1 {
			return 0, fmt.Errorf("%w: frame length overflows", ErrBadFrame)
		}
		size |= uint64(octet&uvarintPayloadMask) << shift
		if octet < uvarintMoreBit {
			break
		}
	}
	if size > MaxFrameBytes || size+uint64(len(binary.AppendUvarint(nil, size))) > MaxFrameBytes {
		return 0, ErrFrameTooLong
	}
	return size, nil
}

// frameMessage returns the holder/v1 message frame carries. It refuses a frame of a type this wire does not know.
func frameMessage(frame Frame) (*holderv1.Frame, error) {
	var msg holderv1.Frame
	switch frame.Type {
	case TypeHello:
		if frame.Version < math.MinInt32 || frame.Version > math.MaxInt32 {
			return nil, fmt.Errorf("%w: hello version %d is out of range", ErrBadFrame, frame.Version)
		}
		msg.Frame = &holderv1.Frame_Hello{Hello: &holderv1.Hello{Version: int32(frame.Version), Session: frame.Session}}
	case TypeStop:
		msg.Frame = &holderv1.Frame_Stop{Stop: &holderv1.Stop{}}
	case TypeStopped:
		msg.Frame = &holderv1.Frame_Stopped{Stopped: &holderv1.Stopped{}}
	case TypeAttach:
		msg.Frame = &holderv1.Frame_Attach{Attach: &holderv1.Attach{ReplayFrom: frame.ReplayFrom}}
	case TypeAttached:
		msg.Frame = &holderv1.Frame_Attached{Attached: &holderv1.Attached{
			ReplayFrom: frame.ReplayFrom,
			Consumed:   frame.Consumed,
			Start:      frame.Start,
			End:        frame.End,
			Written:    frame.Written,
		}}
	case TypeOut:
		msg.Frame = &holderv1.Frame_Out{Out: &holderv1.Out{Offset: frame.Offset, Data: frame.Data}}
	case TypeAck:
		msg.Frame = &holderv1.Frame_Ack{Ack: &holderv1.Ack{
			Consumed:   frame.Consumed,
			ReplayFrom: frame.ReplayFrom,
			Settled:    frame.Settled,
		}}
	case TypeWrite:
		msg.Frame = &holderv1.Frame_Write{Write: &holderv1.Write{Id: frame.ID, Data: frame.Data}}
	case TypeWritten:
		msg.Frame = &holderv1.Frame_Written{Written: &holderv1.Written{Id: frame.ID, Duplicate: frame.Duplicate}}
	case TypeExit:
		msg.Frame = &holderv1.Frame_Exit{Exit: &holderv1.ExitFrame{Exit: exitMessage(frame.Exit)}}
	case TypeError:
		msg.Frame = &holderv1.Frame_Error{Error: &holderv1.Error{Id: frame.ID, Message: frame.Message}}
	default:
		return nil, fmt.Errorf("%w: unknown type %q", ErrBadFrame, frame.Type)
	}
	return &msg, nil
}

// frameFromMessage returns the Frame that msg holds. A message with no frame set is ErrBadFrame, as a frame with no
// type is.
func frameFromMessage(msg *holderv1.Frame) (Frame, error) {
	switch body := msg.GetFrame().(type) {
	case *holderv1.Frame_Hello:
		return Frame{Type: TypeHello, Version: int(body.Hello.GetVersion()), Session: body.Hello.GetSession()}, nil
	case *holderv1.Frame_Stop:
		return Frame{Type: TypeStop}, nil
	case *holderv1.Frame_Stopped:
		return Frame{Type: TypeStopped}, nil
	case *holderv1.Frame_Attach:
		return Frame{Type: TypeAttach, ReplayFrom: body.Attach.GetReplayFrom()}, nil
	case *holderv1.Frame_Attached:
		return Frame{
			Type:       TypeAttached,
			ReplayFrom: body.Attached.GetReplayFrom(),
			Consumed:   body.Attached.GetConsumed(),
			Start:      body.Attached.GetStart(),
			End:        body.Attached.GetEnd(),
			Written:    body.Attached.GetWritten(),
		}, nil
	case *holderv1.Frame_Out:
		return Frame{Type: TypeOut, Offset: body.Out.GetOffset(), Data: body.Out.GetData()}, nil
	case *holderv1.Frame_Ack:
		return Frame{
			Type:       TypeAck,
			Consumed:   body.Ack.GetConsumed(),
			ReplayFrom: body.Ack.GetReplayFrom(),
			Settled:    body.Ack.GetSettled(),
		}, nil
	case *holderv1.Frame_Write:
		return Frame{Type: TypeWrite, ID: body.Write.GetId(), Data: body.Write.GetData()}, nil
	case *holderv1.Frame_Written:
		return Frame{Type: TypeWritten, ID: body.Written.GetId(), Duplicate: body.Written.GetDuplicate()}, nil
	case *holderv1.Frame_Exit:
		return Frame{Type: TypeExit, Exit: exitFromMessage(body.Exit.GetExit())}, nil
	case *holderv1.Frame_Error:
		return Frame{Type: TypeError, ID: body.Error.GetId(), Message: body.Error.GetMessage()}, nil
	case nil:
		return Frame{}, fmt.Errorf("%w: empty type", ErrBadFrame)
	default:
		return Frame{}, fmt.Errorf("%w: unknown frame %T", ErrBadFrame, body)
	}
}

// exitMessage returns the holder/v1 Exit that exit is, or nil for no exit record.
func exitMessage(exit *Exit) *holderv1.Exit {
	if exit == nil {
		return nil
	}
	msg := &holderv1.Exit{
		Reason:      exit.Reason,
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		StdoutBytes: exit.StdoutBytes,
		Stderr:      exit.Stderr,
		StderrBytes: exit.StderrBytes,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		msg.Cost = &holderv1.GateCost{
			Execution:        exit.Cost.Execution,
			CpuUsec:          exit.Cost.CPUUsec,
			PeakBytes:        exit.Cost.PeakBytes,
			Gpu:              gpuUseMessage(exit.Cost.GPU),
			LongestStallUsec: exit.Cost.LongestStallUsec,
			HeldUsec:         exit.Cost.HeldUsec,
		}
	}
	return msg
}

// gpuUseMessage returns the holder/v1 GPUUse that use is, or nil for no GPU use.
func gpuUseMessage(use *GPUUse) *holderv1.GPUUse {
	if use == nil {
		return nil
	}
	return &holderv1.GPUUse{GpuUsec: use.GPUUsec, PeakVramBytes: use.PeakVRAMBytes}
}

// gpuUseFromMessage returns the GPUUse that msg holds, or nil for no message.
func gpuUseFromMessage(msg *holderv1.GPUUse) *GPUUse {
	if msg == nil {
		return nil
	}
	return &GPUUse{GPUUsec: msg.GetGpuUsec(), PeakVRAMBytes: msg.GetPeakVramBytes()}
}

// exitFromMessage returns the Exit that msg holds, or nil for no message.
func exitFromMessage(msg *holderv1.Exit) *Exit {
	if msg == nil {
		return nil
	}
	exit := &Exit{
		Reason:      msg.GetReason(),
		Code:        int(msg.GetCode()),
		Signal:      msg.GetSignal(),
		StdoutEnd:   msg.GetStdoutEnd(),
		Stdout:      msg.GetStdout(),
		StdoutBytes: msg.GetStdoutBytes(),
		Stderr:      msg.GetStderr(),
		StderrBytes: msg.GetStderrBytes(),
		KeyLines:    msg.GetKeyLines(),
		MemoryKills: int(msg.GetMemoryKills()),
		CostUnread:  msg.GetCostUnread(),
	}
	if cost := msg.GetCost(); cost != nil {
		exit.Cost = &GateCost{
			Execution:        cost.GetExecution(),
			CPUUsec:          cost.GetCpuUsec(),
			PeakBytes:        cost.GetPeakBytes(),
			GPU:              gpuUseFromMessage(cost.GetGpu()),
			LongestStallUsec: cost.LongestStallUsec,
			HeldUsec:         cost.HeldUsec,
		}
	}
	return exit
}

// writeWire records version as the wire version of the holder whose directory is dir. The holder writes it under its
// session lock, before it listens.
func writeWire(dir string, version int) error {
	path := filepath.Join(dir, WireName)
	if err := os.WriteFile(path, []byte(strconv.Itoa(version)), wireFileMode); err != nil {
		return fmt.Errorf("holder: write wire file %s: %w", path, err)
	}
	return nil
}

// readWire returns the wire version of the holder whose directory is dir, as its wire file names it. A directory with
// no wire file holds a holder of legacyWireVersion, which wrote none. A file whose content is no version is an error.
func readWire(dir string) (int, error) {
	path := filepath.Join(dir, WireName)
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return legacyWireVersion, nil
	}
	if err != nil {
		return 0, fmt.Errorf("holder: read wire file %s: %w", path, err)
	}
	version, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("holder: wire file %s names no version: %w", path, err)
	}
	return version, nil
}
