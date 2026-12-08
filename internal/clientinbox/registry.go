package clientinbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// DeviceRegistry is the client inbox's Registry. It keeps the devices that sign in, the user each belongs to and
// whether each is in the foreground, in the store, and it tracks the streams each device has open as a StreamTracker.
// The foreground and the reports it rests on are kept in memory: a device is in the foreground while one of its streams
// is open and its newest report said there, for PresenceWindow after that report.
type DeviceRegistry struct {
	st    Store
	clock Clock

	// emitMu holds each change from its first state change to its last listener call, so the listeners hear the
	// changes in the order they happened.
	emitMu sync.Mutex

	// mu guards the fields below.
	mu        sync.Mutex
	listeners map[int]func(RegistryEvent)
	nextID    int
	byDevice  map[string]*presence
}

var (
	_ Registry      = (*DeviceRegistry)(nil)
	_ StreamTracker = (*DeviceRegistry)(nil)
)

// presence is what the registry knows of one device's streams and reports.
type presence struct {
	open       int       // the streams of the device that are open
	there      bool      // whether the newest report said the device is in the foreground
	reportedAt time.Time // when the newest report came
	foreground bool      // whether the device is in the foreground now
	window     *window   // the timer that ends the there report after PresenceWindow, nil when none is armed
}

// window is a timer armed for a report. stop stops the timer, and closing cancel ends the goroutine that waits on it.
type window struct {
	stop   func() bool
	cancel chan struct{}
}

// NewRegistry returns a DeviceRegistry that keeps its devices in st and reads the time from clock.
func NewRegistry(st Store, clock Clock) *DeviceRegistry {
	return &DeviceRegistry{
		st:        st,
		clock:     clock,
		listeners: map[int]func(RegistryEvent){},
		byDevice:  map[string]*presence{},
	}
}

// Devices returns the devices of user, as the store keeps them.
func (r *DeviceRegistry) Devices(ctx context.Context, user string) ([]*orreryv1.Device, error) {
	rows, err := r.st.DevicesOf(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list devices of %s: %w", user, err)
	}
	devices := make([]*orreryv1.Device, 0, len(rows))
	for _, row := range rows {
		devices = append(devices, deviceProto(row))
	}
	return devices, nil
}

// User returns the user of device, and ErrNoDevice when the store has no such device.
func (r *DeviceRegistry) User(ctx context.Context, device string) (string, error) {
	row, err := r.deviceRow(ctx, device)
	if err != nil {
		return "", err
	}
	return row.User, nil
}

// Foreground reports whether device is in the foreground, and ErrNoDevice when the store has no such device.
func (r *DeviceRegistry) Foreground(ctx context.Context, device string) (bool, error) {
	if _, err := r.deviceRow(ctx, device); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.byDevice[device]
	return p != nil && p.foreground, nil
}

// Listen calls listener with each change of a device's stream or foreground, until stop is called. A listener must not
// call StreamOpened, a stream's ended func or Report, since each of them tells its listeners in turn.
func (r *DeviceRegistry) Listen(listener func(RegistryEvent)) (stop func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextID
	r.nextID++
	r.listeners[id] = listener
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.listeners, id)
	}
}

// StreamOpened records that a stream of device is open, and returns the function that ends it. Ending the stream writes
// the device's last seen once and tells the listeners the stream ended. The function does nothing after its first call.
func (r *DeviceRegistry) StreamOpened(ctx context.Context, device string) (ended func()) {
	// The stream's context ends with the stream, but its last seen is written when the stream ends, so the write keeps
	// the context's values and not its cancellation.
	ctx = context.WithoutCancel(ctx)
	r.change(func() []RegistryEvent {
		p := r.presenceLocked(device)
		p.open++
		return p.settle(device)
	})
	var once sync.Once
	return func() {
		once.Do(func() { r.streamEnded(ctx, device) })
	}
}

// Register records the device that req describes, for caller's login, and returns the device as stored. Its id must be
// set and its kind must be a kind of device. A repeat of an id its login holds keeps one device, and an id another
// login holds is refused with permission_denied, which changes nothing.
func (r *DeviceRegistry) Register(
	ctx context.Context,
	caller Caller,
	req *orreryv1.DevicesRegisterRequest,
) (*orreryv1.DevicesRegisterResponse, error) {
	if req.GetId() == "" {
		return nil, refused(connect.CodeInvalidArgument, errors.New("device id is empty"))
	}
	kind, ok := kindName(req.GetKind())
	if !ok {
		return nil, refused(connect.CodeInvalidArgument, errors.New("device kind is not set or not known"))
	}
	// The store takes the device id before the login, as its RegisterDevice says, whatever the Store interface's
	// parameter names give.
	row, err := r.st.RegisterDevice(ctx, req.GetId(), caller.Login, kind, req.GetName(), r.clock.Now())
	switch {
	case errors.Is(err, store.ErrDeviceOfAnotherLogin):
		return nil, refused(connect.CodePermissionDenied, err)
	case err != nil:
		return nil, fmt.Errorf("register device %s: %w", req.GetId(), err)
	}
	return &orreryv1.DevicesRegisterResponse{Device: deviceProto(row)}, nil
}

// Report records a device's presence report for its caller. A report that says the device is in the foreground keeps
// it there for PresenceWindow after the report, and a newer report replaces the older one. Report writes nothing to the
// store.
func (r *DeviceRegistry) Report(ctx context.Context, caller Caller, req *orreryv1.PresenceReportRequest) error {
	if err := r.checkOwner(ctx, caller); err != nil {
		return err
	}
	r.change(func() []RegistryEvent {
		pres := r.presenceLocked(caller.Device)
		pres.there = req.GetForeground()
		pres.reportedAt = r.clock.Now()
		pres.disarm()
		if pres.there {
			r.armLocked(caller.Device, pres)
		}
		return pres.settle(caller.Device)
	})
	return nil
}

// Tidy deletes the stored rows that are gone, in batches of TidyBatch, each batch its own write. It forgets each device
// not seen for the store's event retention with no stream open, with its inbox items, and then prunes the acknowledged
// items that are older than the retention. It runs until a batch deletes nothing. It leaves push subscriptions alone.
func (r *DeviceRegistry) Tidy(ctx context.Context) error {
	cutoff := r.clock.Now().Add(-store.EventRetention)
	open := r.openDevices()
	for {
		deleted, err := r.st.ForgetDevices(ctx, cutoff, open, TidyBatch)
		if err != nil {
			return fmt.Errorf("forget devices: %w", err)
		}
		if deleted == 0 {
			break
		}
	}
	for {
		deleted, err := r.st.PruneAckedDeviceItems(ctx, cutoff, TidyBatch)
		if err != nil {
			return fmt.Errorf("prune acked device items: %w", err)
		}
		if deleted == 0 {
			return nil
		}
	}
}

// Close stops the timers the registry has armed for its devices' reports.
func (r *DeviceRegistry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.byDevice {
		p.disarm()
	}
}

// change applies mutate, which changes the presence the registry keeps and returns the events of the change, and then
// tells the listeners of those events. It holds emitMu, so each change reaches the listeners in order.
func (r *DeviceRegistry) change(mutate func() []RegistryEvent) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.tell(r.locked(mutate))
}

// streamEnded closes one of device's streams. It writes the device's last seen once, after the stream's foreground is
// settled and before the listeners are told the stream ended.
func (r *DeviceRegistry) streamEnded(ctx context.Context, device string) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	events := r.locked(func() []RegistryEvent {
		p := r.presenceLocked(device)
		p.open--
		return p.settle(device)
	})
	if err := r.st.TouchDevice(ctx, device, r.clock.Now()); err != nil {
		slog.Default().ErrorContext(ctx, "client inbox: write last seen of ended stream", "device", device, "error", err)
	}
	r.tell(append([]RegistryEvent{{Device: device, StreamEnded: true}}, events...))
}

// locked runs mutate with mu held, and returns the events it returns.
func (r *DeviceRegistry) locked(mutate func() []RegistryEvent) []RegistryEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return mutate()
}

// tell calls each listener with each event, in order. The listeners are copied under mu, and called without it.
func (r *DeviceRegistry) tell(events []RegistryEvent) {
	if len(events) == 0 {
		return
	}
	r.mu.Lock()
	listeners := slices.Collect(maps.Values(r.listeners))
	r.mu.Unlock()
	for _, event := range events {
		for _, listener := range listeners {
			listener(event)
		}
	}
}

// presenceLocked returns the presence of device, which mu guards, and makes one when the registry has none.
func (r *DeviceRegistry) presenceLocked(device string) *presence {
	p := r.byDevice[device]
	if p == nil {
		p = &presence{}
		r.byDevice[device] = p
	}
	return p
}

// armLocked arms the timer that ends p's there report PresenceWindow after the report, and starts the goroutine that
// waits on it. mu must be held.
func (r *DeviceRegistry) armLocked(device string, p *presence) {
	ch, stop := r.clock.NewTimer(PresenceWindow)
	cancel := make(chan struct{})
	p.window = &window{stop: stop, cancel: cancel}
	go r.expireWhen(device, ch, cancel)
}

// expireWhen waits for the timer on ch, and ends the device's there report when it fires, unless cancel closes first.
func (r *DeviceRegistry) expireWhen(device string, ch <-chan time.Time, cancel <-chan struct{}) {
	select {
	case <-ch:
		r.expire(device)
	case <-cancel:
	}
}

// expire ends the device's there report once PresenceWindow has passed since the newest report. A timer that fires
// after a newer report has replaced its own changes nothing.
func (r *DeviceRegistry) expire(device string) {
	r.change(func() []RegistryEvent {
		pres := r.presenceLocked(device)
		if !pres.there || r.clock.Now().Before(pres.reportedAt.Add(PresenceWindow)) {
			return nil
		}
		pres.there = false
		pres.window = nil
		return pres.settle(device)
	})
}

// openDevices returns the ids of the devices with a stream open.
func (r *DeviceRegistry) openDevices() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	open := make([]string, 0, len(r.byDevice))
	for device, p := range r.byDevice {
		if p.open > 0 {
			open = append(open, device)
		}
	}
	return open
}

// deviceRow returns the store's row of device, and ErrNoDevice when the store has none.
func (r *DeviceRegistry) deviceRow(ctx context.Context, device string) (store.Device, error) {
	row, err := r.st.Device(ctx, device)
	switch {
	case errors.Is(err, store.ErrDeviceNotFound):
		return store.Device{}, ErrNoDevice
	case err != nil:
		return store.Device{}, fmt.Errorf("read device %s: %w", device, err)
	}
	return row, nil
}

// checkOwner returns nil when caller's device is one its login holds. It returns NotFound when no device has the id,
// and permission_denied when another login holds it.
func (r *DeviceRegistry) checkOwner(ctx context.Context, caller Caller) error {
	row, err := r.deviceRow(ctx, caller.Device)
	switch {
	case errors.Is(err, ErrNoDevice):
		return refused(connect.CodeNotFound, err)
	case err != nil:
		return err
	case row.User != caller.Login:
		return refused(connect.CodePermissionDenied, store.ErrDeviceOfAnotherLogin)
	}
	return nil
}

// disarm stops p's window timer, if one is armed, and ends the goroutine that waits on it. mu must be held.
func (p *presence) disarm() {
	if p.window == nil {
		return
	}
	p.window.stop()
	close(p.window.cancel)
	p.window = nil
}

// settle sets p's foreground to whether the device has a stream open and its newest report said there, and returns
// the event of a change. mu must be held.
func (p *presence) settle(device string) []RegistryEvent {
	foreground := p.open > 0 && p.there
	if foreground == p.foreground {
		return nil
	}
	p.foreground = foreground
	return []RegistryEvent{{Device: device, Foreground: foreground, ForegroundChanged: true}}
}

// kindName returns the name devices.kind stores for kind, and false when kind is not a kind of device the inbox takes.
func kindName(kind orreryv1.DeviceKind) (string, bool) {
	switch kind {
	case orreryv1.DeviceKind_DEVICE_KIND_WEB:
		return "web", true
	case orreryv1.DeviceKind_DEVICE_KIND_ANDROID:
		return "android", true
	case orreryv1.DeviceKind_DEVICE_KIND_UNSPECIFIED:
	}
	return "", false
}

// kindOf returns the DeviceKind that devices.kind stores as name, or DEVICE_KIND_UNSPECIFIED for a name it does not.
func kindOf(name string) orreryv1.DeviceKind {
	switch name {
	case "web":
		return orreryv1.DeviceKind_DEVICE_KIND_WEB
	case "android":
		return orreryv1.DeviceKind_DEVICE_KIND_ANDROID
	}
	return orreryv1.DeviceKind_DEVICE_KIND_UNSPECIFIED
}

// deviceProto returns device as the Device message holds it. The store keeps no push subscription, so it is not set.
func deviceProto(device store.Device) *orreryv1.Device {
	return &orreryv1.Device{
		Id:       device.ID,
		User:     device.User,
		Kind:     kindOf(device.Kind),
		Name:     device.Name,
		Created:  device.Created.Unix(),
		LastSeen: device.LastSeen.Unix(),
	}
}

// refused returns the connect error of code that carries err, which a Register or Report call answers with.
func refused(code connect.Code, err error) *connect.Error {
	return connect.NewError(code, err)
}
