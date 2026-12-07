package alertinbox

import (
	"context"
)

// decide decides the push of a: whether the phone is pushed now, after the device's delivered ack, or not at all. settled
// is called once the push is decided. Not built yet, so it decides no push and settles at once.
func (in *Inbox) decide(_ context.Context, _ Alert, settled func()) {
	settled()
}

// delivered records that device received the alert with id, which ends the wait of a push for the device's ack. Not
// built yet, so it does nothing.
func (in *Inbox) delivered(_ string, _ string) {}

// resume carries on the pushes and clears that an earlier run left unfinished. Not built yet.
func (in *Inbox) resume(_ context.Context) error {
	return notBuilt("resume")
}

// listenRegistry listens for the client inbox's registry changes, and returns the stop that ends the listening. Not
// built yet, so it listens for nothing.
func (in *Inbox) listenRegistry() (stop func()) {
	return func() {}
}
