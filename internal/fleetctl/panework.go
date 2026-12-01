package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// CallTimeout is how long a Call or a Send waits for its host to answer. A Call that waits this long fails with an
// UnavailableError; a Send that waits this long answers queued, and its Work waits in the host's inbox to land.
const CallTimeout = 15 * time.Second

// UnavailableError is the error a Call answers with when its host is not connected or does not answer within
// CallTimeout. Host is the host's orrery name, and Heard is when the host was last heard from, or the zero time when it
// has never been heard. Keeper.Call answers with a *UnavailableError.
type UnavailableError struct {
	Host  string
	Heard time.Time
}

// Error names the host and when it was last heard, or says that it has never been heard.
func (e *UnavailableError) Error() string {
	if e.Heard.IsZero() {
		return fmt.Sprintf("host %s is unavailable: it has never been heard", e.Host)
	}
	return fmt.Sprintf("host %s is unavailable: it was last heard at %s", e.Host, e.Heard.Format(time.RFC3339))
}

// ErrNoWatch is the error a PaneDelta answers with when it names no open watch: the watch it belongs to is not one the
// controller has open, so there is no stream to send it to.
var ErrNoWatch = errors.New("no open watch for the pane delta")

// Call runs work on host and answers with the Result the host gives it. It waits up to CallTimeout for the host to
// answer; when the host is not connected or does not answer in time, it fails with an *UnavailableError that names
// the host and when it was last heard.
func (k *Keeper) Call(_ context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	return nil, errors.New("call is not implemented yet")
}

// Send queues work in host's inbox and answers with the item's id. It waits up to CallTimeout for the host to answer
// the Work with a Result, which it answers with and leaves queued false. When the host is not connected or does not
// answer in time, Send answers queued true with no result: the Work was accepted and waits in the host's inbox to land.
// If the Work later lands with a failed Result, Config.Undelivered receives it.
func (k *Keeper) Send(
	_ context.Context,
	_ string,
	_ *fleetv1.Work,
) (id string, queued bool, result *fleetv1.Result, err error) {
	return "", false, nil, errors.New("send is not implemented yet")
}

// Watch streams the deltas of req for a pane on host to send, one delta at a time, in the order the host reads them.
// It holds the watch open until ctx ends, the host's stream ends, or send fails, and answers with send's error when
// send fails.
func (k *Keeper) Watch(
	_ context.Context,
	_ string,
	_ *orreryv1.WatchConversationRequest,
	_ func(*orreryv1.WatchConversationResponse) error,
) error {
	return errors.New("watch is not implemented yet")
}
