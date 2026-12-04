package fleetagent_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// linkWorkID is the id of the attach Work that the link test delivers. A host-work id has the 'h' prefix.
const linkWorkID = "h5"

// linkMarker is what the fake controller writes on the link once it has answered the upgrade.
const linkMarker = "linked\n"

// linkHostWork is the HostWork of the link test. Link dials the link, reads the marker that the controller writes on it,
// and reports the marker on marks. Answer must not run for a link Work, so it fails the test if it does.
type linkHostWork struct {
	t     *testing.T
	marks chan<- string
}

// Answer fails the test, since a link Work is run by Link.
func (h linkHostWork) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	h.t.Errorf("Answer ran for work %s, which is a link Work", work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Detail: "Answer ran for a link Work"}
}

// Follow fails the test, since the link test delivers no follow Work.
func (h linkHostWork) Follow(
	_ context.Context, work *fleetv1.Work, _ func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	h.t.Errorf("Follow ran for work %s, which the link test does not deliver", work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Detail: "Follow ran for a link test Work"}
}

// Link dials the link through dial, reads the controller's marker from it, and answers ok.
func (h linkHostWork) Link(
	ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	id := work.GetId()
	conn, err := dial(ctx)
	if err != nil {
		return &fleetv1.Result{Id: id, ResultCode: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE, Detail: err.Error()}
	}
	defer func() { _ = conn.Close() }()
	mark := make([]byte, len(linkMarker))
	if _, err = io.ReadFull(conn, mark); err != nil {
		return &fleetv1.Result{Id: id, ResultCode: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE, Detail: err.Error()}
	}
	h.marks <- string(mark)
	return &fleetv1.Result{Id: id, Ok: true}
}

// upgradedConn is an upgraded connection. Its reads first return the bytes that the reader of the upgrade's response
// buffered, and then the connection's own.
type upgradedConn struct {
	net.Conn
	reader *bufio.Reader
}

// Read reads from the response reader, which holds the connection's bytes from the start.
func (c upgradedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

// newLinkController serves the fake controller's link path on a loopback listener until the test ends. It answers each
// upgrade that carries the holder link's headers with 101 Switching Protocols, writes linkMarker on the link, and closes
// it. Each upgraded path is sent on paths.
func newLinkController(t *testing.T) (string, <-chan string) {
	t.Helper()
	paths := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.Header.Get("Connection") != "Upgrade" ||
			req.Header.Get("Upgrade") != protocol.LinkUpgrade {
			http.Error(w, "not a holder link upgrade", http.StatusBadRequest)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack the upgrade of %s: %v", req.URL.Path, err)
			return
		}
		paths <- req.URL.Path
		answer := "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + protocol.LinkUpgrade +
			"\r\n\r\n" + linkMarker
		_, writeErr := io.WriteString(conn, answer)
		if err = errors.Join(writeErr, conn.Close()); err != nil {
			t.Errorf("write the upgrade answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), paths
}

// upgradeDial returns the LinkDial of a host whose controller listens at addr. It sends the upgrade of the link path of
// the Work id it is given, and returns the connection once the controller answers 101 Switching Protocols. Any other
// answer fails the dial.
func upgradeDial(addr string) func(context.Context, string) (net.Conn, error) {
	return func(ctx context.Context, id string) (net.Conn, error) {
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://controller"+protocol.LinkPath+id, nil)
		if err != nil {
			return nil, errors.Join(err, conn.Close())
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", protocol.LinkUpgrade)
		if err = req.Write(conn); err != nil {
			return nil, errors.Join(err, conn.Close())
		}
		reader := bufio.NewReader(conn)
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			return nil, errors.Join(err, conn.Close())
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, errors.Join(fmt.Errorf("upgrade answered %s", resp.Status), resp.Body.Close(), conn.Close())
		}
		return upgradedConn{Conn: conn, reader: reader}, nil
	}
}

// linkAttachWork is the attach Work of the link test, which the host dials the link of by its id.
func linkAttachWork() *fleetv1.Work {
	return &fleetv1.Work{Id: linkWorkID, Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{Session: "s1"}}}
}

// TestHostLinkDialsUpgrade takes an attach Work from a fake controller. The host dials the link of the Work's id by
// upgrading the controller's link path, and Link reads the controller's marker from the upgraded connection. The Result
// the host reports is ok, names the host's build, and is the answer of a link that the Work's id names.
func TestHostLinkDialsUpgrade(t *testing.T) {
	t.Parallel()
	addr, paths := newLinkController(t)
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{linkAttachWork()}, hold: true}
	marks := make(chan string, 1)
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    newFakeClock(),
		HostWork: linkHostWork{t: t, marks: marks},
		LinkDial: upgradeDial(addr),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()

	var got *fleetv1.Result
	select {
	case req := <-server.reports:
		got = req.GetResult()
	case err := <-done:
		t.Fatalf("Take ended before the report: %v", err)
	}
	want := &fleetv1.Result{Id: linkWorkID, Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Fatalf("report = %v, want %v", got, want)
	}
	// The Result is reported only once Link has read the marker, so the upgrade and the marker are both sent already.
	if path := <-paths; path != protocol.LinkPath+linkWorkID {
		t.Errorf("upgraded path %q, want %q", path, protocol.LinkPath+linkWorkID)
	}
	if mark := <-marks; mark != linkMarker {
		t.Errorf("marker on the link = %q, want %q", mark, linkMarker)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
}
