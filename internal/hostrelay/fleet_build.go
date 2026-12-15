package hostrelay

import (
	"context"
	"encoding/binary"
	"errors"
	"io"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// BuildClient shares the recovered worker session. Each operation has an
// independent stream and must finish on the same authenticated connection.
func (r *Relay) BuildClient(pin FixedPeer, release fleetinstall.RuntimeReader) fleetinstall.BuildClient {
	client := r.Worker(pin)
	return fleetinstall.BuildClient{
		Builder: client.peer.Binding,
		Runtime: release,
		Exchange: func(ctx context.Context, call fleetinstall.BuildCall) (fleetinstall.BuildReply, error) {
			var reply fleetinstall.BuildReply
			req := call.Request
			wire := workerRequest{
				Tools:         call.Operation,
				Request:       req.Scope.Request,
				Fence:         req.Fence,
				Commit:        req.Scope.Commit,
				BindingSHA256: req.Scope.BindingSHA256,
				Class:         req.Route.Class,
				Route:         req.Route.Name,
			}
			var transfer func(io.ReadWriter) error
			if call.Operation == "deliver" {
				if call.Open == nil {
					return reply, errFixed
				}
				transfer = func(source io.ReadWriter) error {
					return call.Open(func(dest io.ReadWriter) error { return bridgeExport(source, dest) })
				}
			}
			if err := client.call(ctx, "/tools", wire, &reply, transfer); err != nil {
				return fleetinstall.BuildReply{}, err
			}
			return reply, nil
		},
	}
}

func (s WorkerService) buildOperation(
	ctx context.Context,
	path string,
	call workerRequest,
	pins fleet.ExecutionPins,
	body io.ReadWriter,
) (any, error) {
	if call.Request == nil {
		return nil, errFixed
	}
	request := fleetinstall.BuildRequest{
		Scope: fleetinstall.BuildScope{
			Builder:       s.binding,
			Request:       call.Request,
			Commit:        call.Commit,
			BindingSHA256: call.BindingSHA256,
			Pins:          pins,
		},
		Fence: call.Fence,
		Route: fleet.Route{Class: call.Class, Name: call.Route},
	}
	if path == "/tools" && s.Tools != nil {
		op := fleetinstall.BuildCall{Operation: call.Tools, Request: request}
		if call.Tools != "deliver" {
			return s.Tools(ctx, op)
		}
		op.Stream = exportPipe{body}
		reply, err := s.Tools(ctx, op)
		if err != nil || binary.Write(body, binary.BigEndian, int64(0)) != nil {
			return nil, errFixed
		}
		return reply, nil
	}
	if path == "/build" && s.Build != nil && call.Fence != nil {
		return s.Build(ctx, request)
	}
	return nil, errFixed
}

// The owner speaks first. Frame each builder read (negative length) and
// write (positive length) so neither leg needs to wait for a socket EOF.
// Zero ends the exchange before the independent service reply and trailer.
type exportPipe struct{ stream io.ReadWriter }

func (p exportPipe) Read(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	var size int64
	if binary.Write(p.stream, binary.BigEndian, -int64(len(data))) != nil ||
		binary.Read(p.stream, binary.BigEndian, &size) != nil ||
		size <= 0 ||
		size > int64(len(data)) {
		return 0, errFixed
	}
	count, err := io.ReadFull(p.stream, data[:size])
	if err != nil {
		return count, errFixed
	}
	return count, nil
}

func (p exportPipe) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	if binary.Write(p.stream, binary.BigEndian, int64(len(data))) != nil {
		return 0, errFixed
	}
	size, err := p.stream.Write(data)
	if err != nil {
		return size, errFixed
	}
	return size, nil
}

func bridgeExport(source, dest io.ReadWriter) error {
	var buf [32 * 1024]byte
	for {
		var size int64
		if binary.Read(source, binary.BigEndian, &size) != nil {
			return errFixed
		}
		switch {
		case size == 0:
			return nil
		case size > 0:
			if _, err := io.CopyN(dest, source, size); err != nil {
				return errFixed
			}
		case size < -ft.MaxFrameBytes:
			return errFixed
		default:
			count, err := dest.Read(buf[:min(-size, int64(len(buf)))])
			if (err != nil && !errors.Is(err, io.EOF)) || count == 0 ||
				binary.Write(source, binary.BigEndian, int64(count)) != nil {
				return errFixed
			}
			if wrote, writeErr := source.Write(buf[:count]); writeErr != nil || wrote != count {
				return errFixed
			}
		}
	}
}
