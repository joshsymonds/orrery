package gateway

import (
	"errors"
	"net/http"
)

// DefaultCapacity is how many requests the gateway serves at once when its Config names no Capacity: 34, the two
// completion workers and the 32-slot completion queue of the pipeline that patchbay, the gateway this one replaced,
// sized its bound with. The gateway itself has no such pipeline: each admitted request is forwarded at once, so the bound
// only caps how many upstream calls are open together. A request past the bound is refused before it is routed. Every
// Claude process whose settings send it through the gateway shares the bound, the steps orreryd runs and their monitor
// and judge calls among them, so a host that runs more of them at once sets a larger Capacity (`orrery gateway
// --capacity N`).
const DefaultCapacity = 34

// errOverloaded is what a request refused at the admission bound is answered with.
var errOverloaded = errors.New("gateway: request capacity exhausted")

// tryAdmission takes a permit for one request, and reports false when every permit is taken.
func (g *Gateway) tryAdmission() bool {
	select {
	case g.admission <- struct{}{}:
		return true
	default:
		return false
	}
}

// releaseAdmission returns the permit a request took when it was admitted.
func (g *Gateway) releaseAdmission() {
	<-g.admission
}

// refuseOverload answers a request refused at the admission bound. It routes nothing and contacts no upstream.
func (g *Gateway) refuseOverload(w http.ResponseWriter, r *http.Request) {
	g.abort(r.Context(), w, http.StatusServiceUnavailable, errorTypeAPI, msgCapacityExhausted, errOverloaded)
}
