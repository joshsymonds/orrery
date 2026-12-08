package server_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// The devices the guard tests name. guardRegisteredDevice belongs to allowedLogin, guardOtherDevice to otherLogin, and
// guardUnknownDevice to no login at all.
const (
	guardRegisteredDevice = "guard-device-allowed"
	guardOtherDevice      = "guard-device-other"
	guardUnknownDevice    = "guard-device-unknown"
)

// The words of the device guard's refusals. A client reads them to learn what to do.
const (
	updateWords     = "must be updated"
	registerWords   = "must register with Devices.Register"
	otherLoginWords = "belongs to another login"
)

// fakeDevices is a DeviceLookup that holds the devices it is given, keyed by id.
type fakeDevices map[string]store.Device

// Device returns the device with id, and an error that matches store.ErrDeviceNotFound when none has it.
func (f fakeDevices) Device(_ context.Context, id string) (store.Device, error) {
	device, ok := f[id]
	if !ok {
		return store.Device{}, fmt.Errorf("device %s: %w", id, store.ErrDeviceNotFound)
	}
	return device, nil
}

// deviceGuardTransport sends each request with the login and client headers the guard requires, for login.
type deviceGuardTransport struct {
	base  http.RoundTripper
	login string
}

// RoundTrip sends a copy of req with the login and client headers set.
func (t deviceGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(server.HeaderLogin, t.login)
	clone.Header.Set(server.HeaderClient, client)
	return t.base.RoundTrip(clone)
}

// newDeviceGuardServer serves a guarded handler whose Devices holds guardRegisteredDevice for allowedLogin and
// guardOtherDevice for otherLogin, and returns its URL. The guarded calls have no Engine, Notices or Sessions behind
// them, so each admitted call answers from its own handler.
func newDeviceGuardServer(t *testing.T) string {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Devices: fakeDevices{
			guardRegisteredDevice: {ID: guardRegisteredDevice, User: allowedLogin},
			guardOtherDevice:      {ID: guardOtherDevice, User: otherLogin},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// guardClient returns an HTTP client that sends login's guard headers.
func guardClient(login string) *http.Client {
	return &http.Client{Transport: deviceGuardTransport{base: http.DefaultTransport, login: login}}
}

// withDevice returns a Connect request for msg that names device in HeaderDevice, or names none when device is empty.
func withDevice[T any](msg *T, device string) *connect.Request[T] {
	req := connect.NewRequest(msg)
	if device != "" {
		req.Header().Set(clientinbox.HeaderDevice, device)
	}
	return req
}

// deviceCall is one call the device guard covers. call sends it from hc to base, naming device in HeaderDevice.
type deviceCall struct {
	name string
	call func(ctx context.Context, hc *http.Client, base, device string) error
}

// guardedCalls returns the calls the device guard checks: Panes.SendText, Control.Say, Notices.List, Push.Register and
// Events.Watch.
func guardedCalls() []deviceCall {
	return []deviceCall{
		{name: "Panes.SendText", call: func(ctx context.Context, hc *http.Client, base, device string) error {
			_, err := orreryv1connect.NewPanesClient(hc, base).SendText(ctx,
				withDevice(&orreryv1.SendTextRequest{Pane: "%1", Text: "guard"}, device))
			return err
		}},
		{name: "Control.Say", call: func(ctx context.Context, hc *http.Client, base, device string) error {
			_, err := orreryv1connect.NewControlClient(hc, base).Say(ctx,
				withDevice(&orreryv1.SayRequest{Id: "guard-session", Text: "guard"}, device))
			return err
		}},
		{name: "Notices.List", call: func(ctx context.Context, hc *http.Client, base, device string) error {
			_, err := orreryv1connect.NewNoticesClient(hc, base).List(ctx,
				withDevice(&orreryv1.NoticesListRequest{}, device))
			return err
		}},
		{name: "Push.Register", call: func(ctx context.Context, hc *http.Client, base, device string) error {
			_, err := orreryv1connect.NewPushClient(hc, base).Register(ctx,
				withDevice(&orreryv1.RegisterRequest{}, device))
			return err
		}},
		{name: "Events.Watch", call: func(ctx context.Context, hc *http.Client, base, device string) error {
			stream, err := orreryv1connect.NewEventsClient(hc, base).Watch(ctx,
				withDevice(&orreryv1.WatchRequest{}, device))
			if err != nil {
				return err
			}
			// The first receive ends at once when the guard refuses the call, or when the stream has no events to send.
			stream.Receive()
			return stream.Err()
		}},
	}
}

// refusedByGuard reports whether err carries one of the device guard's refusal messages.
func refusedByGuard(err error) bool {
	if err == nil {
		return false
	}
	for _, words := range []string{updateWords, registerWords, otherLoginWords} {
		if strings.Contains(err.Error(), words) {
			return true
		}
	}
	return false
}

// TestDevicelessCallRefused checks each guarded call against the three ways a device can fail to admit it: no device at
// all is failed_precondition naming the update, an unregistered device is unauthenticated naming the register, and a
// device the login holds is admitted. Devices.Register is admitted with no device.
func TestDevicelessCallRefused(t *testing.T) {
	t.Parallel()
	base := newDeviceGuardServer(t)
	for _, c := range guardedCalls() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			hc := guardClient(allowedLogin)
			err := c.call(t.Context(), hc, base, "")
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), updateWords) {
				t.Fatalf("no device: err = %v, want failed_precondition naming %q", err, updateWords)
			}
			err = c.call(t.Context(), hc, base, guardUnknownDevice)
			if connect.CodeOf(err) != connect.CodeUnauthenticated || !strings.Contains(err.Error(), registerWords) {
				t.Fatalf("unregistered device: err = %v, want unauthenticated naming %q", err, registerWords)
			}
			if err = c.call(t.Context(), hc, base, guardRegisteredDevice); refusedByGuard(err) {
				t.Fatalf("registered device: err = %v, want the call admitted", err)
			}
		})
	}

	t.Run("Devices.Register", func(t *testing.T) {
		t.Parallel()
		_, err := orreryv1connect.NewDevicesClient(guardClient(allowedLogin), base).Register(t.Context(),
			withDevice(&orreryv1.DevicesRegisterRequest{Id: guardUnknownDevice}, ""))
		if refusedByGuard(err) {
			t.Fatalf("Devices.Register with no device: err = %v, want the call admitted", err)
		}
	})
}

// TestDeviceOfAnotherLoginGuard checks that each guarded call naming a device another login holds is refused
// permission_denied.
func TestDeviceOfAnotherLoginGuard(t *testing.T) {
	t.Parallel()
	base := newDeviceGuardServer(t)
	for _, c := range guardedCalls() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := c.call(t.Context(), guardClient(allowedLogin), base, guardOtherDevice)
			if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), otherLoginWords) {
				t.Fatalf("another login's device: err = %v, want permission_denied naming %q", err, otherLoginWords)
			}
		})
	}
}
