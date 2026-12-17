package clientinbox_test

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	alice      = "alice@example.com"
	bob        = "bob@example.com"
	laptop     = "Laptop"
	webDevice  = "web-1"
	registryAt = 1_700_000_000
)

// registryFixture is a DeviceRegistry over a counting store of a store that holds no rows, with a fake clock at
// registryAt. raw reads the rows the store's methods do not return.
type registryFixture struct {
	st       *store.Store
	raw      *sql.DB
	counting *clientinboxtest.CountingStore
	clock    *clientinboxtest.Clock
	registry *clientinbox.DeviceRegistry
}

// newRegistryFixture opens a store at a path of its own, and closes it, and the registry, when the test ends.
func newRegistryFixture(t *testing.T) registryFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	raw, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open raw handle: %v", err)
	}
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	counting := clientinboxtest.NewCountingStore(st)
	clock := clientinboxtest.NewClock(time.Unix(registryAt, 0))
	registry := clientinbox.NewRegistry(counting, clock)
	t.Cleanup(registry.Close)
	return registryFixture{st: st, raw: raw, counting: counting, clock: clock, registry: registry}
}

// rowCount returns the one integer query selects from the raw handle, with args.
func (f registryFixture) rowCount(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := f.raw.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// register registers the device id of alice, as a web page named laptop, and fails the test on an error.
func (f registryFixture) register(t *testing.T, id string) {
	t.Helper()
	req := &orreryv1.DevicesRegisterRequest{Id: id, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: laptop}
	if _, err := f.registry.Register(t.Context(), clientinbox.Caller{Login: alice}, req); err != nil {
		t.Fatalf("Register %s: %v", id, err)
	}
}

// report makes a presence report of the web device, for alice, that says whether it is in the foreground, and fails the
// test on an error.
func (f registryFixture) report(t *testing.T, foreground bool) {
	t.Helper()
	caller := clientinbox.Caller{Login: alice, Device: webDevice}
	req := &orreryv1.PresenceReportRequest{Foreground: foreground}
	if err := f.registry.Report(t.Context(), caller, req); err != nil {
		t.Fatalf("Report %s: %v", webDevice, err)
	}
}

// listenEvents collects the events the registry tells its listener, on a channel that holds them until they are taken.
func listenEvents(t *testing.T, registry *clientinbox.DeviceRegistry) <-chan clientinbox.RegistryEvent {
	t.Helper()
	events := make(chan clientinbox.RegistryEvent, 64)
	stop := registry.Listen(func(event clientinbox.RegistryEvent) { events <- event })
	t.Cleanup(stop)
	return events
}

// takeEvent returns the next event. A change made by a call tells its listeners before the call returns, so the event
// must be there already.
func takeEvent(t *testing.T, events <-chan clientinbox.RegistryEvent) clientinbox.RegistryEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	default:
		t.Fatal("the registry told no event, want one")
		return clientinbox.RegistryEvent{}
	}
}

// assertNoEvent fails the test when the registry has told a listener an event that has not been taken.
func assertNoEvent(t *testing.T, events <-chan clientinbox.RegistryEvent) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("the registry told %+v, want no event", event)
	default:
	}
}

// assertCode fails the test unless err is an error with the connect code want.
func assertCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want code %v", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("error %v has code %v, want %v", err, got, want)
	}
}

// assertForeground fails the test unless the web device's foreground is want.
func assertForeground(t *testing.T, f registryFixture, want bool) {
	t.Helper()
	got, err := f.registry.Foreground(t.Context(), webDevice)
	if err != nil {
		t.Fatalf("Foreground %s: %v", webDevice, err)
	}
	if got != want {
		t.Fatalf("Foreground %s = %v, want %v", webDevice, got, want)
	}
}

func TestDeviceRegister(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRegistryFixture(t)
	req := &orreryv1.DevicesRegisterRequest{Id: webDevice, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: laptop}

	first, err := f.registry.Register(ctx, clientinbox.Caller{Login: alice}, req)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	want := &orreryv1.Device{
		Id: webDevice, User: alice, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: laptop,
		Created: registryAt, LastSeen: registryAt,
	}
	if got := first.GetDevice(); got.GetId() != want.GetId() || got.GetUser() != want.GetUser() ||
		got.GetKind() != want.GetKind() || got.GetName() != want.GetName() ||
		got.GetCreated() != want.GetCreated() || got.GetLastSeen() != want.GetLastSeen() {
		t.Fatalf("Register returned %+v, want %+v", got, want)
	}

	f.clock.Advance(time.Minute)
	if _, err := f.registry.Register(ctx, clientinbox.Caller{Login: alice}, req); err != nil {
		t.Fatalf("repeated Register: %v", err)
	}
	devices, err := f.registry.Devices(ctx, alice)
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	web := orreryv1.DeviceKind_DEVICE_KIND_WEB
	if len(devices) != 1 || devices[0].GetKind() != web || devices[0].GetName() != laptop {
		t.Fatalf("Devices after a repeat = %+v, want one web device named %s", devices, laptop)
	}
	if n := f.rowCount(t, `SELECT count(*) FROM devices`); n != 1 {
		t.Errorf("devices rows after a repeat = %d, want 1", n)
	}

	user, err := f.registry.User(ctx, webDevice)
	if err != nil || user != alice {
		t.Fatalf("User = %q, %v, want %q", user, err, alice)
	}
	assertForeground(t, f, false)
	if _, err := f.registry.User(ctx, "no-such-device"); !errors.Is(err, clientinbox.ErrNoDevice) {
		t.Errorf("User of an unknown device = %v, want ErrNoDevice", err)
	}
	if _, err := f.registry.Foreground(ctx, "no-such-device"); !errors.Is(err, clientinbox.ErrNoDevice) {
		t.Errorf("Foreground of an unknown device = %v, want ErrNoDevice", err)
	}

	noID := &orreryv1.DevicesRegisterRequest{Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: laptop}
	_, err = f.registry.Register(ctx, clientinbox.Caller{Login: alice}, noID)
	assertCode(t, err, connect.CodeInvalidArgument)
	noKind := &orreryv1.DevicesRegisterRequest{Id: "web-2", Name: laptop}
	_, err = f.registry.Register(ctx, clientinbox.Caller{Login: alice}, noKind)
	assertCode(t, err, connect.CodeInvalidArgument)
}

func TestDeviceOfAnotherLoginRegisterRefused(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRegistryFixture(t)
	f.register(t, webDevice)
	if _, err := f.st.QueueDeviceItem(ctx, webDevice, "alert", "alert-1", f.clock.Now()); err != nil {
		t.Fatalf("QueueDeviceItem: %v", err)
	}
	ended := f.registry.StreamOpened(ctx, webDevice)
	t.Cleanup(ended)
	events := listenEvents(t, f.registry)

	stolen := &orreryv1.DevicesRegisterRequest{
		Id: webDevice, Kind: orreryv1.DeviceKind_DEVICE_KIND_ANDROID, Name: "Phone",
	}
	_, err := f.registry.Register(ctx, clientinbox.Caller{Login: bob}, stolen)
	assertCode(t, err, connect.CodePermissionDenied)

	row, err := f.st.Device(ctx, webDevice)
	if err != nil {
		t.Fatalf("Device: %v", err)
	}
	if row.User != alice || row.Kind != "web" || row.Name != laptop {
		t.Errorf("device after a refused Register = %+v, want alice's web device named %s", row, laptop)
	}
	items, err := f.st.DeviceItems(ctx, webDevice, 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems: %v", err)
	}
	if len(items) != 1 {
		t.Errorf("items after a refused Register = %d, want 1", len(items))
	}

	err = f.registry.Report(ctx, clientinbox.Caller{Login: bob, Device: webDevice},
		&orreryv1.PresenceReportRequest{Foreground: true})
	assertCode(t, err, connect.CodePermissionDenied)
	assertForeground(t, f, false)
	assertNoEvent(t, events)
}

func TestDeviceLastSeenCoalesced(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRegistryFixture(t)
	f.register(t, webDevice)
	ended := f.registry.StreamOpened(ctx, webDevice)
	caller := clientinbox.Caller{Login: alice, Device: webDevice}

	for range 50 {
		if _, err := f.registry.User(ctx, webDevice); err != nil {
			t.Fatalf("User: %v", err)
		}
		if _, err := f.registry.Foreground(ctx, webDevice); err != nil {
			t.Fatalf("Foreground: %v", err)
		}
		if err := f.registry.Report(ctx, caller, &orreryv1.PresenceReportRequest{Foreground: true}); err != nil {
			t.Fatalf("Report: %v", err)
		}
	}
	assertForeground(t, f, true)
	if n := f.counting.Calls().TouchDevice; n != 0 {
		t.Fatalf("TouchDevice calls after reads and reports = %d, want 0", n)
	}

	ended()
	if n := f.counting.Calls().TouchDevice; n != 1 {
		t.Errorf("TouchDevice calls after the stream ended = %d, want 1", n)
	}
}

func TestDeviceForgotten(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRegistryFixture(t)
	const gone, open, live = "gone", "open", "live"
	// One more row than a batch holds, so each set of rows takes two batches.
	const rowsOverBatch = clientinbox.TidyBatch + 1
	start := f.clock.Now()

	f.register(t, gone)
	for i := range rowsOverBatch {
		if _, err := f.st.QueueDeviceItem(ctx, gone, "alert", fmt.Sprintf("gone-%d", i), start); err != nil {
			t.Fatalf("QueueDeviceItem: %v", err)
		}
	}
	f.register(t, open)
	ended := f.registry.StreamOpened(ctx, open)
	t.Cleanup(ended)

	f.register(t, live)
	var lastAcked int64
	for i := range rowsOverBatch {
		seq, err := f.st.QueueDeviceItem(ctx, live, "alert", fmt.Sprintf("acked-%d", i), start)
		if err != nil {
			t.Fatalf("QueueDeviceItem: %v", err)
		}
		lastAcked = seq
	}
	if _, err := f.st.AckDeviceItems(ctx, live, lastAcked, start); err != nil {
		t.Fatalf("AckDeviceItems: %v", err)
	}
	if _, err := f.st.QueueDeviceItem(ctx, live, "alert", "unacked", start); err != nil {
		t.Fatalf("QueueDeviceItem: %v", err)
	}

	// Fourteen days and an hour on, the three devices are past the retention, but live has come back.
	f.clock.Advance(store.EventRetention + time.Hour)
	f.register(t, live)
	if err := f.registry.Tidy(ctx); err != nil {
		t.Fatalf("Tidy: %v", err)
	}

	// The gone device's items take two batches, its row one more call, and the call that deletes nothing ends the loop.
	const forgetBatches = 2
	if n := f.counting.Calls().ForgetDevices; n != forgetBatches+2 {
		t.Errorf("ForgetDevices calls = %d, want %d", n, forgetBatches+2)
	}
	// The acked items take two batches, and the call that deletes nothing ends the loop.
	const pruneBatches = 2
	if n := f.counting.Calls().PruneAckedDeviceItems; n != pruneBatches+1 {
		t.Errorf("PruneAckedDeviceItems calls = %d, want %d", n, pruneBatches+1)
	}
	if _, err := f.st.Device(ctx, gone); !errors.Is(err, store.ErrDeviceNotFound) {
		t.Errorf("Device of the forgotten device = %v, want ErrDeviceNotFound", err)
	}
	if n := f.rowCount(t, `SELECT count(*) FROM device_inbox WHERE device = $1`, gone); n != 0 {
		t.Errorf("items of the forgotten device = %d, want 0", n)
	}
	if _, err := f.st.Device(ctx, open); err != nil {
		t.Errorf("Device of the device with a stream open = %v, want it kept", err)
	}
	if _, err := f.st.Device(ctx, live); err != nil {
		t.Errorf("Device of the live device = %v, want it kept", err)
	}
	if n := f.rowCount(t, `SELECT count(*) FROM device_inbox WHERE device = $1`, live); n != 1 {
		t.Errorf("items of the live device = %d, want its one unacked item", n)
	}

	f.register(t, gone)
	items, err := f.st.DeviceItems(ctx, gone, 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("items of a device that registered again = %d, want an empty inbox", len(items))
	}
}

func TestDeviceInboxTakeForeground(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRegistryFixture(t)
	f.register(t, webDevice)
	events := listenEvents(t, f.registry)

	// A report that says there, with no stream open, puts nothing in the foreground.
	f.report(t, true)
	assertNoEvent(t, events)
	assertForeground(t, f, false)

	// A stream open under that report puts the device in the foreground.
	ended := f.registry.StreamOpened(ctx, webDevice)
	if got := takeEvent(t, events); got != (clientinbox.RegistryEvent{
		Device: webDevice, Foreground: true, ForegroundChanged: true,
	}) {
		t.Fatalf("event on the stream opened = %+v, want the device in the foreground", got)
	}
	assertForeground(t, f, true)

	// A report that says not there takes it out, and the listeners are told.
	f.report(t, false)
	if got := takeEvent(t, events); got != (clientinbox.RegistryEvent{Device: webDevice, ForegroundChanged: true}) {
		t.Fatalf("event on a not-there report = %+v, want the device out of the foreground", got)
	}
	assertForeground(t, f, false)
	f.report(t, true)
	takeEvent(t, events)

	// The stream's end takes it out, after the listeners are told the stream ended.
	ended()
	if got := takeEvent(t, events); got != (clientinbox.RegistryEvent{Device: webDevice, StreamEnded: true}) {
		t.Fatalf("event on the stream's end = %+v, want StreamEnded", got)
	}
	if got := takeEvent(t, events); got != (clientinbox.RegistryEvent{Device: webDevice, ForegroundChanged: true}) {
		t.Fatalf("event after the stream's end = %+v, want the device out of the foreground", got)
	}
	assertForeground(t, f, false)

	// A stream opened while the newest report is in its window is in the foreground again.
	f.registry.StreamOpened(ctx, webDevice)
	takeEvent(t, events)
	assertForeground(t, f, true)

	// The newest report starts the window over: the first report's window passes with no change, and the device
	// leaves the foreground PresenceWindow after the second.
	f.clock.Advance(clientinbox.PresenceWindow / 2)
	f.report(t, true)
	assertNoEvent(t, events)
	f.clock.Advance(clientinbox.PresenceWindow / 2)
	assertNoEvent(t, events)
	assertForeground(t, f, true)

	f.clock.Advance(clientinbox.PresenceWindow / 2)
	// The window ends on the registry's timer goroutine, so this waits on its signal.
	if got := <-events; got != (clientinbox.RegistryEvent{Device: webDevice, ForegroundChanged: true}) {
		t.Fatalf("event at PresenceWindow after the newest report = %+v, want the device out of the foreground", got)
	}
	assertForeground(t, f, false)
}
