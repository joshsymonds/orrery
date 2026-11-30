package server

import (
	"net/http"

	"connectrpc.com/connect"

	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// pinsServer answers orrery.v1.Pins. No pin rpc is served yet, so the embedded Unimplemented handler answers each of them
// CodeUnimplemented, naming the rpc.
type pinsServer struct {
	orreryv1connect.UnimplementedPinsHandler
}

// newPinsHandler returns the path and handler of the Pins service, as pinsServer does. Each request reads at most
// maxControlBody bytes.
func newPinsHandler(opts ...connect.HandlerOption) (string, http.Handler) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewPinsHandler(pinsServer{}, options...)
}
