// Package device is a registered synthetic owner device for journeys: a thin client of serve's public Connect
// services, reached only on a loopback address. It exposes the generated clients so an actor builds every request
// itself, and so can disconnect a stream and replay an exact message id or cursor. It never retries.
package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

const (
	// Login is the synthetic owner every request names in serve's login header.
	Login = "owner@example.invalid"
	// ClientName is the X-Orrery-Client every request carries. It is not the CLI's value, so serve's device check
	// applies to every call.
	ClientName = "orrery journeys"
)

// errClosed ends the calls and streams of a closed client.
var errClosed = errors.New("device client is closed")

// Client is one device of Login. Every call through its clients carries the device's guard headers and ends when
// the client is closed.
type Client struct {
	Control  orreryv1connect.ControlClient
	Inbox    orreryv1connect.InboxClient
	Sessions orreryv1connect.SessionsClient
	Delivery orreryv1connect.DeliveryClient
	Epics    orreryv1connect.EpicsClient
	Steps    orreryv1connect.StepsClient
	Devices  orreryv1connect.DevicesClient

	t *transport
}

// New returns a client of the serve at baseURL as device id. baseURL must be plain http to a loopback IP address,
// so no name is resolved, and the client's transport uses no proxy and follows no redirect.
func New(baseURL, id string) (*Client, error) {
	if id == "" {
		return nil, errors.New("device id is empty")
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse base URL: %w", err)
	}
	if u.Scheme != "http" || u.User != nil {
		return nil, fmt.Errorf("base URL %q is not plain http", baseURL)
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("base URL %q is not a loopback IP address", baseURL)
	}
	t := &transport{
		base: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{}).DialContext},
		id:   id,
		done: make(chan struct{}),
	}
	hc := &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Client{
		Control:  orreryv1connect.NewControlClient(hc, baseURL),
		Inbox:    orreryv1connect.NewInboxClient(hc, baseURL),
		Sessions: orreryv1connect.NewSessionsClient(hc, baseURL),
		Delivery: orreryv1connect.NewDeliveryClient(hc, baseURL),
		Epics:    orreryv1connect.NewEpicsClient(hc, baseURL),
		Steps:    orreryv1connect.NewStepsClient(hc, baseURL),
		Devices:  orreryv1connect.NewDevicesClient(hc, baseURL),
		t:        t,
	}, nil
}

// Register records the device for Login through Devices.Register. It returns the server's refusal, and fails when
// the answer names another device or login.
func (c *Client) Register(ctx context.Context) error {
	res, err := c.Devices.Register(ctx, connect.NewRequest(&orreryv1.DevicesRegisterRequest{
		Id: c.t.id, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: ClientName,
	}))
	if err != nil {
		return fmt.Errorf("register device %s: %w", c.t.id, err)
	}
	if got := res.Msg.GetDevice(); got.GetId() != c.t.id || got.GetUser() != Login {
		return fmt.Errorf("register device %s: the answer is device %q of %q", c.t.id, got.GetId(), got.GetUser())
	}
	return nil
}

// Close ends every open call and stream, and refuses later calls before they reach the server.
func (c *Client) Close() {
	c.t.once.Do(func() { close(c.t.done) })
	c.t.base.CloseIdleConnections()
}

// transport sets the guard headers on each request and cancels it when the client closes.
type transport struct {
	base *http.Transport
	id   string
	once sync.Once
	done chan struct{}
}

// RoundTrip sends a copy of req with the guard headers, bound to the client's lifetime until its body is closed.
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case <-t.done:
		return nil, errClosed
	default:
	}
	ctx, cancel := context.WithCancelCause(req.Context())
	go func() {
		select {
		case <-t.done:
			cancel(errClosed)
		case <-ctx.Done():
		}
	}()
	out := req.Clone(ctx)
	out.Header.Set(server.HeaderLogin, Login)
	out.Header.Set(server.HeaderClient, ClientName)
	out.Header.Set(clientinbox.HeaderDevice, t.id)
	res, err := t.base.RoundTrip(out)
	if err != nil {
		cancel(nil)
		return nil, fmt.Errorf("device %s: %w", t.id, err)
	}
	res.Body = body{ReadCloser: res.Body, cancel: cancel}
	return res, nil
}

// body releases its request's lifetime binding when closed.
type body struct {
	io.ReadCloser
	cancel context.CancelCauseFunc
}

// Close closes the response body and ends the request's context.
func (b body) Close() error {
	err := b.ReadCloser.Close()
	b.cancel(nil)
	if err != nil {
		return fmt.Errorf("close response: %w", err)
	}
	return nil
}
