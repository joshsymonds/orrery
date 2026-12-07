package clientinbox

import (
	"context"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// DeviceRegistry is the client inbox's Registry. It keeps the devices that sign in, the user each belongs to and
// whether each is in the foreground, in the store, and it tracks the streams each device has open as a StreamTracker.
type DeviceRegistry struct {
	st    Store
	clock Clock
}

var (
	_ Registry      = (*DeviceRegistry)(nil)
	_ StreamTracker = (*DeviceRegistry)(nil)
)

// NewRegistry returns a DeviceRegistry that keeps its devices in st and reads the time from clock.
func NewRegistry(st Store, clock Clock) *DeviceRegistry {
	return &DeviceRegistry{st: st, clock: clock}
}

// Devices returns the devices of user. It is not built yet.
func (r *DeviceRegistry) Devices(_ context.Context, _ string) ([]*orreryv1.Device, error) {
	return nil, errNotBuilt
}

// User returns the user of device. It is not built yet.
func (r *DeviceRegistry) User(_ context.Context, _ string) (string, error) {
	return "", errNotBuilt
}

// Foreground reports whether device is in the foreground. It is not built yet.
func (r *DeviceRegistry) Foreground(_ context.Context, _ string) (bool, error) {
	return false, errNotBuilt
}

// Listen returns a stop that does nothing. It is not built yet.
func (r *DeviceRegistry) Listen(_ func(RegistryEvent)) (stop func()) {
	return func() {}
}

// StreamOpened records that a stream of device is open, and returns the function that ends it. It is not built yet.
func (r *DeviceRegistry) StreamOpened(_ context.Context, _ string) (ended func()) {
	return func() {}
}

// Register records a device that signs in to the inbox, for its caller, and returns the device as stored. It is a
// RegisterPart. It is not built yet.
func (r *DeviceRegistry) Register(
	_ context.Context,
	_ Caller,
	_ *orreryv1.DevicesRegisterRequest,
) (*orreryv1.DevicesRegisterResponse, error) {
	return nil, errNotBuilt
}

// Report records a device's presence report for its caller. It is a ReportPart. It is not built yet.
func (r *DeviceRegistry) Report(_ context.Context, _ Caller, _ *orreryv1.PresenceReportRequest) error {
	return errNotBuilt
}

// Tidy deletes the stored rows of devices that are gone, in batches of TidyBatch. It is not built yet.
func (r *DeviceRegistry) Tidy(_ context.Context) error {
	return errNotBuilt
}

// Close stops the registry's background work. It is not built yet.
func (r *DeviceRegistry) Close() {}
