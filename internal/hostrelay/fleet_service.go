package hostrelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

const servicePurpose = "services"

// WorkerService serves only on the worker-initiated authenticated control
// socket. Each HTTP/2 stream is independent of journal reads and other calls.
type WorkerService struct {
	Receipts     func(fleetinstall.FixedBinding) *fleetproof.ReceiptReceiver
	Approve      func(context.Context, fleetinstall.FixedBinding, fleetinstall.OccurrenceEvidence, *wire.Fence) error
	binding      fleetinstall.FixedBinding
	Installation func(context.Context, hostexec.CommandCall) ([]byte, error)
	Destination  func() *fleetinstall.Destination
	Receive      fleetinstall.ReceiveTools
	Build        fleetinstall.ProduceTools
	Tools        fleetinstall.BuildExchange
}

// Open opens a new authenticated control link and independent journal streams.
func (s WorkerService) Open(cfg ForwardConfig, who node.WhoIs, pin FixedPeer) fleetinstall.OpenController {
	s.binding = pin.snapshot().Binding
	return openController(cfg, who, pin, &s)
}

type serviceSocket struct {
	net.Conn
	reader *bufio.Reader
	stop   context.CancelFunc
}

func (c serviceSocket) Close() error {
	c.stop()
	if err := c.Conn.Close(); err != nil {
		return fmt.Errorf("close control socket: %w", err)
	}
	return nil
}

func (c serviceSocket) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if err != nil {
		c.stop()
		if errors.Is(err, io.EOF) {
			return n, io.EOF
		}
		return n, fmt.Errorf("read control socket: %w", err)
	}
	return n, nil
}

func serviceProtocols() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}

// Adapt the one already authenticated outbound socket to net/http. No
// network address is bound and no other connection can enter this server.
type controlSocket struct {
	serviceSocket
	done  <-chan struct{}
	taken bool
}

func (c *controlSocket) Accept() (net.Conn, error) {
	if c.taken {
		<-c.done
		return nil, net.ErrClosed
	}
	c.taken = true
	return c.serviceSocket, nil
}

func (c *controlSocket) Addr() net.Addr { return c.LocalAddr() }

type workerSession struct {
	client  *http.ClientConn
	binding fleetinstall.FixedBinding
	check   func(context.Context) bool
}

func (r *Relay) acceptWorker(
	ctx context.Context,
	cancel context.CancelFunc,
	pin FixedPeer,
	conn net.Conn,
	reader *bufio.Reader,
	check func(context.Context) bool,
) {
	defer closeFixed(conn)
	transport := &http.Transport{
		Protocols: serviceProtocols(),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return serviceSocket{conn, reader, cancel}, nil
		},
	}
	client, err := transport.NewClientConn(ctx, "http", "worker:80")
	if err != nil {
		return
	}
	defer func() {
		if closeErr := client.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			r.logger.WarnContext(ctx, "close worker session", "err", closeErr)
		}
	}()
	session := &workerSession{client, pin.Binding, check}
	name := pin.Binding.Worker.Name
	r.workers.Store(name, session)
	defer r.workers.CompareAndDelete(name, session)
	if hook, ok := r.receiptHooks.Load(name); ok {
		recoverView, valid := hook.(func(context.Context) error)
		if !valid || recoverView(ctx) != nil {
			r.logger.WarnContext(ctx, "verification view unavailable")
		}
	}
	<-ctx.Done()
}

type workerRequest struct {
	Publication   *receiptFrame    `json:"publication,omitempty"`
	Tools         string           `json:"tools,omitempty"`
	Probe         string           `json:"probe,omitempty"`
	Fence         *wire.Fence      `json:"fence,omitempty"`
	Marker        string           `json:"marker,omitempty"`
	Request       *fv.FleetRequest `json:"request,omitempty"`
	Commit        string           `json:"commit,omitempty"`
	BindingSHA256 string           `json:"bindingSha256,omitempty"`
	Class         string           `json:"class,omitempty"`
	Route         string           `json:"route,omitempty"`

	Approval *approvalMessage `json:"approval,omitempty"`
}

// Restrictions omits private paths, credentials, redactions and source data.
type Restrictions struct {
	Entry, LockSHA256, ClosureSHA256, Project, TrustDomain string
	Outputs                                                fleet.Outputs
}

func (s WorkerService) serve(lifetime context.Context, control *fixedStream, reader *bufio.Reader) {
	defer control.abort()
	var receiptLink receiptSession
	defer receiptLink.close(context.WithoutCancel(lifetime))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleWorkerRequest(control, &receiptLink, w, r)
	})
	server := http.Server{
		ReadHeaderTimeout: headerTimeout,
		Protocols:         serviceProtocols(),
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return lifetime },
	}
	socket := serviceSocket{control.conn, reader, control.abort}
	if err := server.Serve(
		&controlSocket{serviceSocket: socket, done: control.done},
	); err != nil &&
		!errors.Is(err, net.ErrClosed) {
		slog.Default().WarnContext(lifetime, "serve worker stream", "err", err)
	}
}

func (s WorkerService) handleWorkerRequest(
	control *fixedStream, receiptLink *receiptSession, w http.ResponseWriter, r *http.Request,
) {
	ctx := r.Context()
	if !control.check(ctx) || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == receiptPath {
		if receiptLink.receive(ctx, s, r.Body) != nil || !control.check(ctx) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Trailer", "Orrery-Accepted")
		w.WriteHeader(http.StatusOK)
		w.Header().Set("Orrery-Accepted", "yes")
		return
	}
	if s.Destination == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	destination := s.Destination()
	var call workerRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, ft.MaxFrameBytes))
	decoder.DisallowUnknownFields()
	if destination == nil || decoder.Decode(&call) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Trailer", "Orrery-Accepted")
	body := io.MultiReader(decoder.Buffered(), r.Body)
	stream := &serviceBody{Reader: body, out: w}
	result, err := s.dispatch(ctx, destination, r.URL.Path, call, stream)
	if err != nil || !control.check(ctx) {
		if !stream.started {
			w.WriteHeader(http.StatusForbidden)
		}
		return
	}
	if r.URL.Path != "/export" && json.NewEncoder(w).Encode(result) != nil {
		return
	}
	w.Header().Set("Orrery-Accepted", "yes")
}

type serviceBody struct {
	io.Reader
	out     http.ResponseWriter
	started bool
}

func (b *serviceBody) Write(p []byte) (int, error) {
	b.started = true
	n, err := b.out.Write(p)
	if err == nil {
		err = http.NewResponseController(b.out).Flush()
	}
	if err != nil {
		return n, fmt.Errorf("send export: %w", err)
	}
	return n, nil
}

func (s WorkerService) dispatch(
	ctx context.Context,
	destination *fleetinstall.Destination,
	path string,
	call workerRequest,
	body io.ReadWriter,
) (any, error) {
	_, _, status, err := destination.Status(ctx)
	if err != nil {
		return nil, errFixed
	}
	switch path {
	case "/approval-version":
		if s.Approve != nil {
			return fleetinstall.ApprovalProtocol, nil
		}
	case "/approval":
		return s.acceptApproval(ctx, call)
	case "/owner":
		return status, nil
	case "/measure":
		return s.measure(ctx, destination, call.Probe)
	case "/acquire", "/release":
		cfg, bindErr := destination.BindOwner(ctx, ft.ExecutorConfig{})
		if bindErr != nil || call.Fence == nil {
			return nil, errFixed
		}
		if path == "/acquire" {
			err = cfg.BootstrapBusy.Acquire(ctx, call.Fence, call.Marker)
		} else {
			err = cfg.BootstrapBusy.Release(ctx, call.Fence, call.Marker)
		}
		if err == nil {
			return true, nil
		}
	case "/site", "/export":
		return s.stage(ctx, destination, path, call.Fence, body)
	case "/tools", "/build":
		return s.buildOperation(ctx, path, call, status.Installed, body)
	}
	return nil, errFixed
}

func (s WorkerService) measure(
	ctx context.Context,
	destination *fleetinstall.Destination,
	mode string,
) ([]byte, error) {
	probe, ok := fleetinventory.FixedProbe(mode)
	if !ok {
		return nil, errFixed
	}
	run := destination.Owner.Command
	if mode == "installation" {
		run = s.Installation
	}
	if run == nil {
		return nil, errFixed
	}
	data, err := run(ctx, probe)
	if err != nil {
		return nil, errFixed
	}
	return data, nil
}

func (s WorkerService) stage(
	ctx context.Context,
	destination *fleetinstall.Destination,
	path string,
	fence *wire.Fence,
	body io.ReadWriter,
) (any, error) {
	execution, access, stageErr := destination.StageExecution(ctx, fence)
	if stageErr != nil {
		return nil, errFixed
	}
	if path == "/site" {
		tool := access.Policy.Tool
		return Restrictions{
			tool.Entry,
			tool.LockSHA256,
			tool.ClosureSHA256,
			tool.Project,
			tool.TrustDomain,
			access.Policy.Outputs,
		}, nil
	}
	if s.Receive != nil {
		if receiveErr := s.Receive(ctx, execution, body); receiveErr != nil {
			return nil, errFixed
		}
		_, _, err := destination.StageExecution(ctx, fence)
		if err == nil {
			return true, nil
		}
	}
	return nil, errFixed
}

// WorkerClient follows authenticated reconnects for one configured peer.
// Never retry a request, even if the connection ends without a reply.
type WorkerClient struct {
	relay *Relay
	peer  FixedPeer
}

// Worker selects a configured peer without dialing or granting reach.
func (r *Relay) Worker(pin FixedPeer) WorkerClient { return WorkerClient{r, pin.snapshot()} }

func (c WorkerClient) session(ctx context.Context) *workerSession {
	value, _ := c.relay.workers.Load(c.peer.Binding.Worker.Name)
	s, ok := value.(*workerSession)
	if !ok || !c.peer.valid(ctx) || !c.peer.Binding.Matches(s.binding) || !s.check(ctx) || s.client.Err() != nil {
		return nil
	}
	return s
}

// Approvals pins negotiation and disclosure to one live service session.
// A reconnect requires fresh negotiation and a new grant check.
func (c WorkerClient) Approvals(ctx context.Context) ApprovalSession {
	return ApprovalSession{c, c.session(ctx)}
}

// ApprovalSession keeps one negotiated connection through acknowledgement.
type ApprovalSession struct {
	client WorkerClient
	link   *workerSession
}

// Current negotiates approval support on the captured session.
func (a ApprovalSession) Current(ctx context.Context) (fleetinstall.FixedBinding, string, error) {
	var version string
	if a.link == nil || a.client.exchange(ctx, a.link, "/approval-version", workerRequest{}, &version, nil) != nil {
		return fleetinstall.FixedBinding{}, "", fleetinstall.ErrApprovalPeer
	}
	return a.link.binding, version, nil
}

// Deliver checks the acknowledgement against the exact evidence and fence.
func (a ApprovalSession) Deliver(
	ctx context.Context,
	evidence fleetinstall.OccurrenceEvidence,
	fence *wire.Fence,
) error {
	want, err := evidence.Digest(fence)
	if err != nil {
		return fmt.Errorf("pin approval: %w", err)
	}
	var ack string
	data, err := MarshalApproval(evidence, fence)
	if err != nil {
		return err
	}
	if err = a.client.exchangeBytes(ctx, a.link, "/approval", data, &ack, nil); err != nil {
		return fmt.Errorf("approval acknowledgement unavailable: %w", err)
	}
	if ack != want {
		return fleetinstall.ErrApprovalStale
	}
	return nil
}

// Peer reports the live binding of the configured worker.
func (c WorkerClient) Peer() (fleet.Authority, bool) {
	if c.session(context.Background()) == nil {
		return fleet.Authority{}, false
	}
	return c.peer.Binding.Worker.Snapshot(), true
}

// Owner reads status from the exclusively recovered worker.
func (c WorkerClient) Owner(ctx context.Context) (fleet.OwnerStatus, error) {
	var result fleet.OwnerStatus
	if err := c.call(
		ctx,
		"/owner",
		workerRequest{},
		&result,
		nil,
	); err != nil ||
		!fleetinventory.SameBinding(c.peer.Binding.Worker, result.Authority) {
		return fleet.OwnerStatus{}, errFixed
	}
	return result, nil
}

// Command accepts only literal inventory probes.
func (c WorkerClient) Command(ctx context.Context, probe hostexec.CommandCall) ([]byte, error) {
	var data []byte
	if !fleetinventory.ProbeRequest(probe) {
		return nil, errFixed
	}
	if err := c.call(ctx, "/measure", workerRequest{Probe: probe.Argv[len(probe.Argv)-1]}, &data, nil); err != nil {
		return nil, err
	}
	return data, nil
}

// ServiceRead checks the private installation probe independently of live observation.
func (c WorkerClient) ServiceRead(ctx context.Context, probe hostexec.CommandCall) ([]byte, error) {
	want, ok := fleetinventory.FixedProbe("installation")
	if !ok || probe.Dir != want.Dir || !slices.Equal(probe.Argv, want.Argv) {
		return nil, errFixed
	}
	var data []byte
	if err := c.call(ctx, "/measure", workerRequest{Probe: "installation"}, &data, nil); err != nil {
		return nil, err
	}
	return data, nil
}

// Acquire protects a single bootstrap before transfer.
func (c WorkerClient) Acquire(ctx context.Context, fence *wire.Fence, id string) error {
	return c.call(ctx, "/acquire", workerRequest{Fence: fence, Marker: id}, nil, nil)
}

// Release retires the marker after verified cleanup.
func (c WorkerClient) Release(ctx context.Context, fence *wire.Fence, id string) error {
	return c.call(ctx, "/release", workerRequest{Fence: fence, Marker: id}, nil, nil)
}

// Restrictions reads the selected destination limits for an active grant.
func (c WorkerClient) Restrictions(ctx context.Context, fence *wire.Fence) (Restrictions, error) {
	var result Restrictions
	if err := c.call(ctx, "/site", workerRequest{Fence: fence}, &result, nil); err != nil {
		return Restrictions{}, err
	}
	return result, nil
}

// Export pairs one transfer with the selected owner.
func (c WorkerClient) Export(ctx context.Context, fence *wire.Fence, transfer func(io.ReadWriter) error) error {
	if transfer == nil {
		return errFixed
	}
	return c.call(ctx, "/export", workerRequest{Fence: fence}, nil, transfer)
}

// Build calls the installed build handler, if available.
func (c WorkerClient) Build(ctx context.Context, req fleetinstall.BuildRequest) (fleetinstall.BuildReceipt, error) {
	scope := req.Scope
	if !c.peer.Binding.Matches(scope.Builder) || req.Fence == nil ||
		!proto.Equal(req.Fence.Machine, scope.Builder.Worker.Machine) ||
		req.Fence.RequestId != scope.Request.GetRequestId() {
		return fleetinstall.BuildReceipt{}, errFixed
	}
	call := workerRequest{
		Request:       scope.Request,
		Fence:         req.Fence,
		Commit:        scope.Commit,
		BindingSHA256: scope.BindingSHA256,
		Class:         req.Route.Class,
		Route:         req.Route.Name,
	}
	var receipt fleetinstall.BuildReceipt
	if err := c.call(ctx, "/build", call, &receipt, nil); err != nil {
		return fleetinstall.BuildReceipt{}, err
	}
	return receipt, nil
}

func workerRequestLimit(path string) int {
	if path == receiptPath {
		return receiptLimit
	}
	return ft.MaxFrameBytes
}

func (c WorkerClient) call(
	ctx context.Context,
	path string,
	call workerRequest,
	result any,
	transfer func(io.ReadWriter) error,
) (retErr error) {
	return c.exchange(ctx, c.session(ctx), path, call, result, transfer)
}

func (c WorkerClient) activeSession(ctx context.Context, session *workerSession) bool {
	return session != nil && c.session(ctx) == session
}

func (c WorkerClient) exchange(
	ctx context.Context,
	session *workerSession,
	path string,
	call workerRequest,
	result any,
	transfer func(io.ReadWriter) error,
) (retErr error) {
	data, err := json.Marshal(call)
	if err != nil {
		return errFixed
	}
	return c.exchangeBytes(ctx, session, path, data, result, transfer)
}

func (c WorkerClient) exchangeBytes(
	ctx context.Context,
	session *workerSession,
	path string,
	data []byte,
	result any,
	transfer func(io.ReadWriter) error,
) (retErr error) {
	if !c.activeSession(ctx, session) || len(data) > workerRequestLimit(path) {
		return errFixed
	}
	reader, writer := io.Pipe()
	defer func() { retErr = errors.Join(retErr, reader.Close(), writer.Close()) }()
	if transfer == nil {
		if err := writer.Close(); err != nil {
			return errFixed
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://worker"+path, struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(data), reader), reader})
	if err != nil {
		return errFixed
	}
	stop := context.AfterFunc(ctx, func() {
		if closeErr := reader.CloseWithError(ctx.Err()); closeErr != nil {
			c.relay.logger.WarnContext(ctx, "interrupt service", "err", closeErr)
		}
	})
	defer stop()
	resp, err := session.client.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("worker service: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK || c.session(ctx) != session {
		return errFixed
	}
	if replyErr := readWorkerReply(resp, writer, result, transfer); replyErr != nil {
		return replyErr
	}
	if _, err = io.Copy(
		io.Discard,
		resp.Body,
	); err != nil || resp.Trailer.Get("Orrery-Accepted") != "yes" ||
		c.session(ctx) != session {
		return errFixed
	}
	return nil
}

func readWorkerReply(resp *http.Response, writer *io.PipeWriter, result any, transfer func(io.ReadWriter) error) error {
	if transfer != nil {
		if err := transfer(struct {
			io.Reader
			io.Writer
		}{resp.Body, writer}); err != nil {
			return fmt.Errorf("transfer export: %w", err)
		}
		if err := writer.Close(); err != nil {
			return errFixed
		}
	}
	if result != nil && json.NewDecoder(io.LimitReader(resp.Body, ft.MaxFrameBytes)).Decode(result) != nil {
		return errFixed
	}
	return nil
}

const (
	receiptPath = "/receipt-view"
	// One base64 encoded 64 MiB receipt and its reference.
	receiptLimit = 90 << 20
)

// OnReceiptConnect restores the protected read view only. No command or
// operator effect is registered on this reconnect path.
func (c WorkerClient) OnReceiptConnect(recoverView func(context.Context) error) {
	c.relay.receiptHooks.Store(c.peer.Binding.Worker.Name, recoverView)
}

type receiptFrame struct {
	Generation uint64 `json:"generation"`
	Sequence   uint64 `json:"sequence,omitempty"`
	Scenario   string `json:"scenario,omitempty"`
	Projection []byte `json:"projection,omitempty"`
	Digest     string `json:"digest,omitempty"`
	ID         string `json:"id,omitempty"`
	Sealed     []byte `json:"sealed,omitempty"`
}

func (frame receiptFrame) validEntry(generation uint64) bool {
	return frame.Generation == generation && frame.Sequence != 0 && frame.Scenario == "" && frame.Projection == nil &&
		frame.Digest != "" && fleetproof.ValidReceiptID(frame.ID)
}

type receiptSession struct {
	mu         sync.Mutex
	sink       *fleetproof.ReceiptReceiver
	generation uint64
	closed     bool
}

func (link *receiptSession) close(ctx context.Context) {
	link.mu.Lock()
	defer link.mu.Unlock()
	link.closed = true
	if link.sink != nil && link.sink.Disconnect(ctx, link.generation) != nil {
		slog.Default().WarnContext(ctx, "could not retire verification pins")
	}
}

func (link *receiptSession) receive(ctx context.Context, service WorkerService, body io.Reader) error {
	if service.Receipts == nil {
		return errFixed
	}
	sink := service.Receipts(service.binding)
	if sink == nil {
		return errFixed
	}
	data, err := io.ReadAll(io.LimitReader(body, receiptLimit+1))
	var req workerRequest
	if err != nil || len(data) > receiptLimit || json.Unmarshal(data, &req) != nil || req.Publication == nil {
		return errFixed
	}
	frame := req.Publication
	canonical, err := json.Marshal(workerRequest{Publication: frame})
	if err != nil || !bytes.Equal(data, canonical) || frame.Generation == 0 {
		return errFixed
	}
	return link.apply(ctx, sink, frame)
}

func (link *receiptSession) apply(ctx context.Context, sink *fleetproof.ReceiptReceiver, frame *receiptFrame) error {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.closed || ctx.Err() != nil {
		return errFixed
	}
	if frame.Sealed != nil {
		if !frame.validEntry(link.generation) {
			return errFixed
		}
		sealed := fleetproof.Receipt{
			Ref:   &v1.FleetReceiptRef{Version: fleetproof.Version, ReceiptId: frame.ID, Sha256: frame.Digest},
			Bytes: frame.Sealed,
		}
		if sink.Publish(ctx, frame.Generation, frame.Sequence, sealed) != nil {
			return errFixed
		}
		return nil
	}
	if frame.ID != "" || frame.Sequence != 0 || !fleetproof.ValidReceiptID(frame.Scenario) {
		return errFixed
	}
	ref := &v1.FleetScenarioRef{Version: fleetproof.Version, ScenarioId: frame.Scenario}
	if frame.Projection == nil && frame.Digest == "" {
		if sink.Invalidate(ctx, frame.Generation, ref) != nil {
			return errFixed
		}
		link.generation, link.sink = frame.Generation, sink
		return nil
	}
	return link.project(ctx, sink, ref, frame)
}

func (link *receiptSession) project(
	ctx context.Context,
	sink *fleetproof.ReceiptReceiver,
	ref *v1.FleetScenarioRef,
	frame *receiptFrame,
) error {
	tuple := new(v1.ProofTuple)
	if frame.Generation != link.generation || frame.Digest != fmt.Sprintf("%x", sha256.Sum256(frame.Projection)) ||
		proto.Unmarshal(frame.Projection, tuple) != nil {
		return errFixed
	}
	if sink.Project(ctx, frame.Generation, ref, tuple) != nil {
		return errFixed
	}
	return nil
}

func (c WorkerClient) sendReceipt(ctx context.Context, frame receiptFrame) error {
	return c.call(ctx, receiptPath, workerRequest{Publication: &frame}, nil, nil)
}

// Invalidate retires the verification projection before rotation.
func (c WorkerClient) Invalidate(ctx context.Context, generation uint64, ref *v1.FleetScenarioRef) error {
	if ref.GetVersion() != fleetproof.Version {
		return errFixed
	}
	return c.sendReceipt(ctx, receiptFrame{Generation: generation, Scenario: ref.ScenarioId})
}

// Project commits the redacted deployment on the fixed service.
func (c WorkerClient) Project(
	ctx context.Context,
	generation uint64,
	ref *v1.FleetScenarioRef,
	pins *v1.ProofTuple,
) error {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(pins)
	if err != nil || ref.GetVersion() != fleetproof.Version {
		return errFixed
	}
	return c.sendReceipt(
		ctx,
		receiptFrame{
			Generation: generation,
			Scenario:   ref.ScenarioId,
			Projection: data,
			Digest:     fmt.Sprintf("%x", sha256.Sum256(data)),
		},
	)
}

// Publish sends one immutable catalog entry.
func (c WorkerClient) Publish(ctx context.Context, generation, seq uint64, sealed fleetproof.Receipt) error {
	if sealed.Ref.GetVersion() != fleetproof.Version {
		return errFixed
	}
	return c.sendReceipt(
		ctx,
		receiptFrame{
			Generation: generation,
			Sequence:   seq,
			ID:         sealed.Ref.ReceiptId,
			Digest:     sealed.Ref.Sha256,
			Sealed:     sealed.Bytes,
		},
	)
}

// Keep the negotiated approval payload independent of private policy types.
type approvalMessage struct {
	Projection    json.RawMessage    `json:"projection,omitempty"`
	BindingSHA256 string             `json:"bindingSha256"`
	Files         []string           `json:"files"`
	Tools         []string           `json:"tools"`
	Comparison    string             `json:"comparison"`
	Minimum       approvalMinimum    `json:"minimum"`
	Edits         []approvalEdit     `json:"edits"`
	Protocol      string             `json:"protocol"`
	Deployment    approvalDeployment `json:"deployment"`
	Owner         approvalIdentity   `json:"owner"`
	Journal       approvalIdentity   `json:"journal"`
	RequestID     string             `json:"requestId"`
	RequestSHA256 string             `json:"requestSha256"`
	JobSHA256     string             `json:"jobSha256"`
	Route         approvalRoute      `json:"route"`
	Builder       string             `json:"builder"`
	Scope         approvalScope      `json:"scope"`
}
type approvalMinimum struct {
	CPUCores  *float64 `json:"cpuCores"`
	RAMBytes  *int64   `json:"ramBytes"`
	GPUCount  *int64   `json:"gpuCount"`
	VRAMBytes *int64   `json:"vramBytes"`
}
type approvalEdit struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Deleted bool   `json:"deleted"`
}
type approvalDeployment struct {
	Commit           string `json:"commit"`
	DescriptorSHA256 string `json:"descriptorSha256"`
	PolicySHA256     string `json:"policySha256"`
	Generation       string `json:"generation"`
}
type approvalIdentity struct {
	Principal string `json:"principal"`
	Process   string `json:"process"`
	Revision  string `json:"revision"`
	Protocol  string `json:"protocol"`
}
type approvalRoute struct {
	Class string `json:"class"`
	Name  string `json:"name"`
}
type approvalScope struct {
	Objects []approvalPin   `json:"objects"`
	Outputs approvalOutputs `json:"outputs"`
	Devices []string        `json:"devices"`
}
type approvalOutputs struct {
	Paths    []string       `json:"paths"`
	MaxBytes int64          `json:"maxBytes"`
	Return   fleet.Delivery `json:"return"`
	Dump     fleet.Delivery `json:"dump"`
}
type approvalPin struct {
	Use    ft.MaterialUse `json:"use"`
	Commit string         `json:"commit"`
	Path   string         `json:"path"`
	OID    string         `json:"oid"`
	Kind   string         `json:"kind"`
	SHA256 string         `json:"sha256"`
	Mode   uint32         `json:"mode"`
}

// MarshalApproval encodes the restricted exchange payload. The canonical projection
// already carries every object, so send the large object list only once.
func MarshalApproval(evidence fleetinstall.OccurrenceEvidence, fence *wire.Fence) ([]byte, error) {
	if len(evidence.Projection) != 0 {
		evidence.Scope.Objects = nil
	}
	data, err := json.Marshal(workerRequest{Approval: approvalFor(evidence), Fence: fence})
	if err != nil {
		return nil, fmt.Errorf("encode approval: %w", err)
	}
	return data, nil
}

func approvalFor(evidence fleetinstall.OccurrenceEvidence) *approvalMessage {
	return &approvalMessage{
		Projection:    evidence.Projection,
		BindingSHA256: evidence.BindingSHA256,
		Files:         evidence.Files,
		Tools:         evidence.Tools,
		Comparison:    evidence.Comparison,
		Minimum: approvalMinimum(
			evidence.Minimum,
		),
		Edits:         mapApproval(evidence.Edits, func(edit fleet.Edit) approvalEdit { return approvalEdit(edit) }),
		Protocol:      evidence.Protocol,
		Deployment:    approvalDeployment(evidence.Deployment),
		Owner:         approvalIdentity(evidence.Owner),
		Journal:       approvalIdentity(evidence.Journal),
		RequestID:     evidence.RequestID,
		RequestSHA256: evidence.RequestSHA256,
		JobSHA256:     evidence.JobSHA256,
		Route:         approvalRoute(evidence.Route),
		Builder:       evidence.Builder,
		Scope: approvalScope{
			Objects: mapApproval(
				evidence.Scope.Objects,
				func(pin fleetinstall.ObjectPin) approvalPin { return approvalPin(pin) },
			),
			Outputs: approvalOutputs(evidence.Scope.Outputs),
			Devices: evidence.Scope.Devices,
		},
	}
}
func (msg approvalMessage) evidence() fleetinstall.OccurrenceEvidence {
	return fleetinstall.OccurrenceEvidence{
		Projection:    msg.Projection,
		BindingSHA256: msg.BindingSHA256,
		Files:         msg.Files,
		Tools:         msg.Tools,
		Comparison:    msg.Comparison,
		Minimum: fleet.Dimensions(
			msg.Minimum,
		),
		Edits:         mapApproval(msg.Edits, func(edit approvalEdit) fleet.Edit { return fleet.Edit(edit) }),
		Protocol:      msg.Protocol,
		Deployment:    fleetinstall.DeploymentID(msg.Deployment),
		Owner:         ft.ServiceIdentity(msg.Owner),
		Journal:       ft.ServiceIdentity(msg.Journal),
		RequestID:     msg.RequestID,
		RequestSHA256: msg.RequestSHA256,
		JobSHA256:     msg.JobSHA256,
		Route:         fleet.Route(msg.Route),
		Builder:       msg.Builder,
		Scope: fleetinstall.Scope{
			Objects: mapApproval(
				msg.Scope.Objects,
				func(pin approvalPin) fleetinstall.ObjectPin { return fleetinstall.ObjectPin(pin) },
			),
			Outputs: fleet.Outputs(msg.Scope.Outputs),
			Devices: msg.Scope.Devices,
		},
	}
}

// Preserve nil versus empty slices in the journal digest.
func mapApproval[A, B any](values []A, convert func(A) B) []B {
	if values == nil {
		return nil
	}
	result := make([]B, len(values))
	for i, value := range values {
		result[i] = convert(value)
	}
	return result
}

func (s WorkerService) acceptApproval(ctx context.Context, call workerRequest) (any, error) {
	if s.Approve == nil || call.Approval == nil || call.Fence == nil {
		return nil, errFixed
	}
	evidence := call.Approval.evidence()
	if len(evidence.Projection) != 0 {
		projection, err := fleetinstall.ApprovalCommand(evidence.Projection)
		if err != nil || evidence.Scope.Objects != nil {
			return nil, errFixed
		}
		evidence.Scope.Objects = projection.Scope.Objects
	}
	if err := s.Approve(ctx, s.binding, evidence, call.Fence); err != nil {
		return nil, errFixed
	}
	digest, err := evidence.Digest(call.Fence)
	if err != nil {
		return nil, fmt.Errorf("digest approval: %w", err)
	}
	return digest, nil
}

const spotPurpose = "spot-"

// spotEquipmentPurpose names the equipment-only exchange. It also starts with
// spotPurpose, so existing routing still admits it; the origin reads this
// prefix to restrict the session. Rand text never contains a dash.
const spotEquipmentPurpose = "spot-equipment-"

type spotTicket struct{ host, purpose string }

type originSocket struct {
	net.Conn
	reader *bufio.Reader
	close  func() error
}

func (s *originSocket) Read(p []byte) (int, error) {
	n, err := s.reader.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("read origin SSH: %w", err)
	}
	return n, nil
}
func (s *originSocket) Close() error { return s.close() }

func connectedOrigin(
	ctx context.Context,
	conn net.Conn,
	reader *bufio.Reader,
	cancel context.CancelFunc,
) *originSocket {
	closeConn := sync.OnceValue(func() error {
		cancel()
		return conn.Close()
	})
	context.AfterFunc(ctx, func() {
		if err := closeConn(); err != nil && !errors.Is(err, net.ErrClosed) {
			slog.Default().WarnContext(ctx, "closing origin SSH stream", "error", err)
		}
	})
	return &originSocket{conn, reader, closeConn}
}

// OpenSpot admits one response to one authenticated inbox operation. Both
// sockets are checked against the configured pair. The ticket is correlation
// only. Neither peer accepts a destination or a relay address from the node.
func (r *Relay) OpenSpot(
	ctx context.Context,
	controller, name string,
	host hostexec.Host,
	dir string,
	request ft.SSHRequest,
) (io.ReadWriteCloser, error) {
	return r.openSpot(ctx, controller, name, host, dir, request, spotPurpose)
}

// OpenSpotEquipment is OpenSpot for the equipment-only exchange. The origin
// refuses every command except the literal equipment probes.
func (r *Relay) OpenSpotEquipment(
	ctx context.Context,
	controller, name string,
	host hostexec.Host,
	dir string,
	request ft.SSHRequest,
) (io.ReadWriteCloser, error) {
	return r.openSpot(ctx, controller, name, host, dir, request, spotEquipmentPurpose)
}

func (r *Relay) openSpot(
	ctx context.Context,
	controller, name string,
	host hostexec.Host,
	dir string,
	request ft.SSHRequest,
	purpose string,
) (io.ReadWriteCloser, error) {
	pair, err := r.InstallationPair(ctx, controller, name)
	if err != nil || r.secret == "" || host == nil {
		return nil, errFixed
	}
	ticket := spotTicket{name, purpose + rand.Text()}
	life, cancel := context.WithCancel(ctx)
	connected := make(chan *originSocket)
	handle := r.spotHandler(life, cancel, pair, ticket, request, connected)
	r.install.Store(ticket, handle)
	defer r.install.Delete(ticket)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if _, e := host.Command(
			life,
			hostexec.CommandCall{Dir: dir, Argv: []string{"orrery-spot-origin", ticket.purpose}},
		); e != nil &&
			life.Err() == nil {
			r.logger.WarnContext(life, "origin SSH exchange lost", "host", name)
		}
	}()
	select {
	case socket := <-connected:
		return socket, nil
	case <-finished:
		cancel()
		return nil, errFixed
	case <-life.Done():
		cancel()
		return nil, errFixed
	}
}

// ServeSpotOrigin reuses only the node's configured outbound relay. A fresh
// mutual challenge precedes every read of a scoped SSH request.
func ServeSpotOrigin(ctx context.Context, cfg ForwardConfig, who node.WhoIs, ticket, dir, executable string) error {
	if !strings.HasPrefix(ticket, spotPurpose) || cfg.Secret == "" || who == nil {
		return errFixed
	}
	endpoint, err := InstallationEndpoint(ctx, who, "controller", cfg.Address)
	if err != nil {
		return errFixed
	}
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", cfg.Address)
	if err != nil {
		return errFixed
	}
	life, cancel := context.WithCancel(ctx)
	socket := connectedOrigin(life, conn, bufio.NewReader(conn), cancel)
	defer closeFixed(socket)
	login, err := ownLogin(life, who, conn.LocalAddr().String())
	if err != nil || !endpoint.matches(life, who, conn.RemoteAddr().String(), login) ||
		!samePort(conn.RemoteAddr().String(), cfg.Address) {
		return errFixed
	}
	if requestErr := openOriginRequest(life, cfg, who, endpoint, login, ticket, socket); requestErr != nil {
		return requestErr
	}
	var request ft.SSHRequest
	if json.NewDecoder(socket).Decode(&request) != nil {
		return errFixed
	}
	run := fleetinstall.RunOriginSSH
	if strings.HasPrefix(ticket, spotEquipmentPurpose) {
		run = fleetinstall.RunEquipmentOriginSSH
	}
	if err = run(life, dir, executable, request, socket); err != nil {
		return fmt.Errorf("run origin SSH: %w", err)
	}
	return nil
}

func (r *Relay) spotHandler(
	life context.Context,
	cancel context.CancelFunc,
	pair InstallLocal,
	ticket spotTicket,
	request ft.SSHRequest,
	connected chan<- *originSocket,
) fixedHandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request, peer *peerConn) {
		check := pair.checkSockets(r.whoIs, peer.RemoteAddr().String(), peer.LocalAddr().String(), r.login)
		if !check(life) || peer.host != ticket.host || string(peer.stable) != pair.Worker.Principal {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		socket := connectedOrigin(life, conn, rw.Reader, cancel)
		if _, err = io.WriteString(
			conn,
			fixedReady,
		); err != nil || !(FixedPeer{}).authenticate(conn, rw.Reader, r.secret, ticket.purpose, true) ||
			!check(life) ||
			json.NewEncoder(conn).Encode(request) != nil {
			closeFixed(socket)
			return
		}
		ack, err := rw.Reader.ReadByte()
		if err != nil || ack != 'S' || !check(life) {
			closeFixed(socket)
			return
		}
		select {
		case connected <- socket:
		case <-life.Done():
			closeFixed(socket)
		}
	}
}

func openOriginRequest(
	life context.Context,
	cfg ForwardConfig,
	who node.WhoIs,
	endpoint InstallEndpoint,
	login, ticket string,
	socket *originSocket,
) error {
	conn := socket.Conn
	req, err := http.NewRequestWithContext(life, fixedMethod, "http://"+cfg.Address+fixedPath+"?"+ticket, nil)
	if err != nil || req.URL.RawQuery != ticket {
		return errFixed
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "orrery-owner")
	if req.Write(conn) != nil || !ready(socket.reader) ||
		!(FixedPeer{}).authenticate(conn, socket.reader, cfg.Secret, ticket, false) ||
		!endpoint.matches(life, who, conn.RemoteAddr().String(), login) {
		return errFixed
	}
	return nil
}
