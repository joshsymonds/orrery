package fleetagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/node"
)

// errNoPanes is the error every pane call and watch fails with on a host that has no Panes handler.
var errNoPanes = connect.NewError(connect.CodeUnimplemented, errors.New("this host serves no panes"))

// runner carries out the pane work of one Take loop, which the loop's streams share. panes is the client of the host's
// Panes handler, or nil when the loop's Config names no Panes. watching holds the ids of the watch_conversation Works
// that are running on the host, and mu guards it.
type runner struct {
	panes    vadav1connect.PanesClient
	mu       sync.Mutex
	watching map[string]bool
}

// newRunner returns the runner of the Take loop over cfg. The loop makes its Panes client once, from one Handler call,
// as the agent makes one handler for each connection of its Panes, so every pane call of the loop shares that handler.
func newRunner(cfg Config) *runner {
	r := &runner{watching: make(map[string]bool)}
	if cfg.Panes != nil {
		client := &http.Client{Transport: streamTransport{handler: cfg.Panes.Handler()}}
		r.panes = vadav1connect.NewPanesClient(client, panesBase)
	}
	return r
}

// watch records the watch that work asks for as started, and starts it on its own goroutine, which answers the Work once the
// watch ends, so the Take stream goes on past it. A Work whose watch is already running on the host starts no second watch:
// the running watch answers the Work when it ends. runs keeps the settled marks of the follows, as settle needs.
func (r *runner) watch(ctx context.Context, cfg Config, runs *hostRuns, work *fleetv1.Work) error {
	id := work.GetId()
	if !r.begin(id) {
		cfg.Logger.InfoContext(ctx, "fleetagent: watch already running", "id", id)
		return nil
	}
	if err := writeStarted(cfg.StateDir, work); err != nil {
		r.end(id)
		return err
	}
	go func() {
		defer r.end(id)
		if _, err := settle(ctx, cfg, runs, id, r.runWatch(ctx, cfg, work)); err != nil {
			cfg.Logger.WarnContext(ctx, "fleetagent: watch result not sent", "id", id, "error", err)
		}
	}()
	return nil
}

// begin records that the watch id is running, and reports false when it already was.
func (r *runner) begin(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.watching[id] {
		return false
	}
	r.watching[id] = true
	return true
}

// end records that the watch id is no longer running.
func (r *runner) end(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.watching, id)
}

// runWatch streams the deltas of the watch_conversation Work from the host's Panes handler, pushes each one to the
// controller as a PaneDelta of the Work's id, and returns the Result that answers the Work when the watch ends. The
// deltas of one run are numbered from 1 in the order the stream delivers them, as the PaneDelta's seq, so the controller
// passes them on in that order. The watch ends when the handler's stream ends, when the controller refuses a push, or
// when ctx ends. A watch that ends with its stream ended, or with a push refused, answers ok. A handler that fails the
// watch answers the Connect code and message it failed with.
func (r *runner) runWatch(ctx context.Context, cfg Config, work *fleetv1.Work) *fleetv1.Result {
	id := work.GetId()
	if r.panes == nil {
		return failedResult(id, cfg.Build, errNoPanes)
	}
	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := r.panes.WatchConversation(watchCtx, connect.NewRequest(work.GetWatchConversation()))
	if err != nil {
		return failedResult(id, cfg.Build, err)
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			cfg.Logger.DebugContext(ctx, "fleetagent: close the watch stream", "id", id, "error", closeErr)
		}
	}()
	var seq uint64
	for stream.Receive() {
		seq++
		if pushErr := pushDelta(ctx, cfg, id, seq, stream.Msg()); pushErr != nil {
			cfg.Logger.InfoContext(ctx, "fleetagent: watch ended by a refused push", "id", id, "error", pushErr)
			return okResult(id, cfg.Build)
		}
	}
	if err = stream.Err(); err != nil {
		return failedResult(id, cfg.Build, err)
	}
	return okResult(id, cfg.Build)
}

// pushDelta reports delta to the controller as the delta numbered seq of the watch id. It fails when the controller
// refuses it, as it does for a watch the controller no longer holds.
func pushDelta(
	ctx context.Context, cfg Config, id string, seq uint64, delta *vadav1.WatchConversationResponse,
) error {
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_PaneDelta{
		PaneDelta: &fleetv1.PaneDelta{Watch: id, Seq: seq, Delta: delta},
	}}
	if _, err := cfg.Fleet.Report(ctx, connect.NewRequest(req)); err != nil {
		return fmt.Errorf("fleetagent: push a delta of watch %s: %w", id, err)
	}
	return nil
}

// callPane calls one method of the host's Panes client with req, and returns the Result that answers the Work id. When
// the call succeeds, set puts its response into the Result. When the handler fails it, the Result carries the Connect
// code name and the message that the failure has. A host with no Panes client fails the call as unimplemented.
func callPane[Req, Resp any](
	ctx context.Context,
	cfg Config,
	run *runner,
	id string,
	req *Req,
	call func(vadav1connect.PanesClient, context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
	set func(*fleetv1.Result, *Resp),
) *fleetv1.Result {
	if run.panes == nil {
		return failedResult(id, cfg.Build, errNoPanes)
	}
	resp, err := call(run.panes, ctx, connect.NewRequest(req))
	if err != nil {
		return failedResult(id, cfg.Build, err)
	}
	result := okResult(id, cfg.Build)
	set(result, resp.Msg)
	return result
}

// setScreen sets the answer of a screen Work.
func setScreen(result *fleetv1.Result, msg *vadav1.ScreenResponse) {
	result.Answer = &fleetv1.Result_Screen{Screen: msg}
}

// setConversation sets the answer of a conversation Work.
func setConversation(result *fleetv1.Result, msg *vadav1.ConversationResponse) {
	result.Answer = &fleetv1.Result_Conversation{Conversation: msg}
}

// setSendText sets the answer of a send_text Work.
func setSendText(result *fleetv1.Result, msg *vadav1.SendTextResponse) {
	result.Answer = &fleetv1.Result_SendText{SendText: msg}
}

// setSendKeys sets the answer of a send_keys Work.
func setSendKeys(result *fleetv1.Result, msg *vadav1.SendKeysResponse) {
	result.Answer = &fleetv1.Result_SendKeys{SendKeys: msg}
}

// setMarkSeen sets the answer of a mark_seen Work.
func setMarkSeen(result *fleetv1.Result, msg *vadav1.MarkSeenResponse) {
	result.Answer = &fleetv1.Result_MarkSeen{MarkSeen: msg}
}

// setRename sets the answer of a rename Work.
func setRename(result *fleetv1.Result, msg *vadav1.PanesRenameResponse) {
	result.Answer = &fleetv1.Result_Rename{Rename: msg}
}

// setPullQueued sets the answer of a pull_queued Work.
func setPullQueued(result *fleetv1.Result, msg *vadav1.PullQueuedResponse) {
	result.Answer = &fleetv1.Result_PullQueued{PullQueued: msg}
}

// setOlder sets the answer of an older Work.
func setOlder(result *fleetv1.Result, msg *vadav1.OlderResponse) {
	answer := &fleetv1.Result_Older{}
	answer.Older = msg
	result.Answer = answer
}

// older carries out an older Work through the host's Panes client. It answers as callPane does: with the page in the
// answer when the handler succeeds, or with the Connect code and message the handler failed with. A host with no Panes
// client fails the call as unimplemented.
func (r *runner) older(ctx context.Context, cfg Config, id string, req *vadav1.OlderRequest) *fleetv1.Result {
	if r.panes == nil {
		return failedResult(id, cfg.Build, errNoPanes)
	}
	client := r.panes
	resp, err := client.Older(ctx, connect.NewRequest(req))
	if err != nil {
		return failedResult(id, cfg.Build, err)
	}
	result := okResult(id, cfg.Build)
	setOlder(result, resp.Msg)
	return result
}

// checkFolderResult returns the Result that answers the check_folder Work id with dir: the resolved folder, when
// node.CheckFolder admits dir under one of roots, or else a failed Result that carries the refusal as an invalid argument.
func checkFolderResult(id, build string, roots []string, check *fleetv1.CheckFolder) *fleetv1.Result {
	folder, err := node.CheckFolder(roots, check.GetDir())
	if err != nil {
		return &fleetv1.Result{
			Id:         id,
			Build:      build,
			ResultCode: fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT,
			Detail:     err.Error(),
		}
	}
	result := okResult(id, build)
	result.Folder = folder
	if check.GetIncludeCheckout() {
		node.VisitFolders(roots, []string{folder}, func(_, resolved, boundary string) {
			checkouts := map[string]string{}
			new(reporter).indexCheckout(checkouts, resolved, boundary)
			for path, root := range checkouts {
				result.CheckoutDir, result.CheckoutRoot = path, root
			}
		})
	}
	return result
}

// okResult returns the Result of a Work id that succeeded on a host of build.
func okResult(id, build string) *fleetv1.Result {
	return &fleetv1.Result{Id: id, Ok: true, Build: build}
}

// failedResult returns the Result that answers the Work id with err. Its result_code is the ResultCode of the Connect code
// that err carries, and its detail is the message of the Connect error, or the text of err when it is not one.
func failedResult(id, build string, err error) *fleetv1.Result {
	detail := err.Error()
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		detail = connectErr.Message()
	}
	return &fleetv1.Result{Id: id, Build: build, ResultCode: node.ResultCodeOf(connect.CodeOf(err)), Detail: detail}
}

// streamTransport is the http.RoundTripper of the host's Panes client. It runs the handler in this process, on a
// goroutine of its own, and answers each request with what the handler writes, so a server stream is read as the
// handler writes it. Ending the request's context, or closing the response body, ends the handler.
type streamTransport struct {
	handler http.Handler
}

// RoundTrip runs the handler on req, and returns the response once the handler has written its headers or has ended.
func (t streamTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	pr, pw := io.Pipe()
	writer := &pipeWriter{header: make(http.Header), pw: pw, ready: make(chan struct{})}
	go func() {
		t.handler.ServeHTTP(writer, req.WithContext(ctx))
		writer.finish(closeBody(req))
	}()
	select {
	case <-writer.ready:
	case <-req.Context().Done():
		cancel()
		return nil, errors.Join(req.Context().Err(), pr.Close())
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", writer.status, http.StatusText(writer.status)),
		StatusCode:    writer.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        writer.sent,
		Body:          &streamBody{PipeReader: pr, cancel: cancel},
		ContentLength: -1,
		Request:       req,
	}, nil
}

// closeBody closes the body of req, which the handler has read, and returns the error that closing it gives.
func closeBody(req *http.Request) error {
	if req.Body == nil {
		return nil
	}
	if err := req.Body.Close(); err != nil {
		return fmt.Errorf("fleetagent: close the request body: %w", err)
	}
	return nil
}

// pipeWriter is the http.ResponseWriter of streamTransport. Its first WriteHeader, Write or Flush closes ready, and the
// response headers are the ones it holds then. Its writes go to pw, so each waits until the response body reads it.
type pipeWriter struct {
	header http.Header
	pw     *io.PipeWriter
	ready  chan struct{}
	once   sync.Once
	status int
	sent   http.Header
}

// Header returns the headers the handler sets, which are sent once the headers are.
func (w *pipeWriter) Header() http.Header {
	return w.header
}

// WriteHeader sends the headers with status. Only the first call has an effect.
func (w *pipeWriter) WriteHeader(status int) {
	w.once.Do(func() {
		w.status = status
		w.sent = w.header.Clone()
		close(w.ready)
	})
}

// Write sends the headers, if they are not sent yet, and then writes p to the response body.
func (w *pipeWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	n, err := w.pw.Write(p)
	if err != nil {
		return n, fmt.Errorf("fleetagent: write the panes response: %w", err)
	}
	return n, nil
}

// Flush sends the headers, if they are not sent yet. Each write already reaches the response body as it is written.
func (w *pipeWriter) Flush() {
	w.WriteHeader(http.StatusOK)
}

// SetWriteDeadline accepts the deadline that a stream's send sets on the connection, which http.ResponseController
// reaches through this method, and enforces none. A write waits until the runner reads it, and the runner reads each
// delta and pushes it to the controller, whose own send deadline bounds that push. Closing the body ends a write that
// waits, so no write outlives its watch. Without this method a stream's send fails before it writes anything.
func (w *pipeWriter) SetWriteDeadline(time.Time) error {
	return nil
}

// finish ends the response body with err, or normally when err is nil, once the handler has returned. It sends the
// headers first if they are not sent yet.
func (w *pipeWriter) finish(err error) {
	w.WriteHeader(http.StatusOK)
	// CloseWithError always returns nil, so there is no error to report.
	_ = w.pw.CloseWithError(err)
}

// streamBody is the response body of streamTransport. Closing it ends the handler, and then the body.
type streamBody struct {
	*io.PipeReader
	cancel context.CancelFunc
}

// Close ends the handler's context and closes the body.
func (b *streamBody) Close() error {
	b.cancel()
	if err := b.PipeReader.Close(); err != nil {
		return fmt.Errorf("fleetagent: close the panes response: %w", err)
	}
	return nil
}
