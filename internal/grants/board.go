package grants

import "errors"

// ErrNotWaiting reports that the request Reorder was asked to move is not waiting for the host, so it has no place in
// that host's queue to move.
var ErrNotWaiting = errors.New("request is not waiting")

// Board returns the board of host at the time of the call: the requests running on the host, the requests waiting for it
// in queue order, and the host's last sample.
func (b *Broker) Board(_ string) Board {
	return Board{}
}

// Reorder sets the queue order of the waiting requests of host to requests, which names request ids in their new order.
// A request that is not waiting for host gives ErrNotWaiting.
func (b *Broker) Reorder(_ string, _ []string) error {
	return errors.ErrUnsupported
}
