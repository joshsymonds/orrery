package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/engine/transport"
)

const (
	initializeID  = "codex:initialize"
	initializedID = "codex:initialized"
	threadID      = "codex:thread"
	threadParam   = "threadId"
)

// Driver owns one app-server connection and a single thread on it. The reader owns
// translation. Commands share the prompt and request ledgers with it under mu.
type Driver struct {
	output         *stepOutput
	cfg            Config
	process        session.Process
	stdin          io.WriteCloser
	stream         *transport.Transport
	lines          chan session.Line
	stop, finished chan struct{}
	once           sync.Once
	stopErr        error

	// RPCs use the holder's idempotency key, separate from the JSON-RPC id.
	writeMu       sync.Mutex
	written       map[string]bool
	initialized   bool
	thread, model string
	reroutedTurn  string // Reader-only attribution for a turn with an explicit model override.
	replaying     bool
	heldThread    bool
	history       historyScan

	mu               sync.Mutex
	open             map[string]string // write id to submission method; empty until the send starts
	owed             int
	active           string
	activePrompts    []string // append-only turn prefix published with active under mu
	interruptPending bool
	requests         map[string]request
	turns            map[string]*turn
}

var _ session.Driver = (*Driver)(nil)

type object = map[string]any

type envelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
	Scope  string          `json:"orreryQuota,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func attach(process session.Process, cfg Config, opts session.ReadoptOptions) *Driver {
	stdin := process.Stdin()
	driver := &Driver{
		output:   compileOutput(cfg),
		cfg:      cfg,
		process:  process,
		stdin:    stdin,
		stream:   transport.New(stdin, process.Stdout(), transport.WithRawLines()),
		lines:    make(chan session.Line),
		stop:     make(chan struct{}),
		finished: make(chan struct{}),
		written:  make(map[string]bool, len(opts.Written)),
		open:     make(map[string]string),
		owed:     opts.Owed,
		requests: make(map[string]request),
		turns:    make(map[string]*turn),
		model:    cfg.nativeModel(),
	}
	for _, id := range opts.Written {
		driver.written[id] = true
	}
	return driver
}

// New completes the handshake before the host can write its first prompt. The
// replies and intervening notifications still travel through Lines in byte order.
func New(ctx context.Context, process session.Process, cfg Config) (*Driver, error) {
	driver := attach(process, cfg, session.ReadoptOptions{})
	if err := driver.start(ctx, 0, false); err != nil {
		return nil, err
	}
	return driver, nil
}

// Readopt reconstructs the live turn from the consumed prefix, without sending a
// single request for a replayed line. After a trimmed turn the host owns the saved thread id.
func Readopt(
	ctx context.Context,
	process session.Process,
	cfg Config,
	opts session.ReadoptOptions,
) (*Driver, []session.Line, error) {
	driver := attach(process, cfg, opts)
	lines, err := driver.replay(ctx, opts)
	if err != nil {
		return nil, nil, errors.Join(err, driver.closeProcess(true))
	}
	if startErr := driver.start(ctx, opts.Consumed, true); startErr != nil {
		return nil, nil, startErr
	}
	return driver, lines, nil
}

func (d *Driver) replay(ctx context.Context, opts session.ReadoptOptions) ([]session.Line, error) {
	if opts.From < 0 || opts.From > opts.Consumed {
		return nil, fmt.Errorf("codex: invalid replay range [%d,%d)", opts.From, opts.Consumed)
	}
	// A remote holder can forget a settled write id. Every later write proves
	// its predecessors ran: in particular, Prompt is unavailable before boot.
	if opts.Owed > 0 {
		d.written[threadID] = true
	}
	if d.written[threadID] {
		d.heldThread = true
		d.written[initializedID] = true
	}
	if d.written[initializedID] {
		d.written[initializeID] = true
	}
	if opts.From > 0 || d.cfg.Drain {
		d.thread = d.cfg.Resume
		if d.thread == "" && !d.cfg.Drain {
			return nil, errors.New("codex: trimmed spool has no saved thread id")
		}
	}
	d.replaying = true
	defer func() { d.replaying = false }()
	var lines []session.Line
	for offset := opts.From; offset < opts.Consumed; {
		line, err := d.next(ctx, offset)
		if err != nil {
			return nil, err
		}
		if line.End > opts.Consumed {
			return nil, fmt.Errorf("codex: line ends at %d past consumed %d", line.End, opts.Consumed)
		}
		lines = append(lines, line)
		offset = line.End
	}
	return lines, nil
}

func (d *Driver) start(ctx context.Context, offset int64, detach bool) error {
	// A remote WriteWithID can wait on a disconnected host. End the follow on
	// cancellation even when setup is inside that write, not just between reads.
	closed := make(chan error, 1)
	disarm := context.AfterFunc(ctx, func() { closed <- d.closeProcess(detach) })
	buffered, err := d.setup(ctx, offset)
	if !disarm() {
		return errors.Join(fmt.Errorf("codex: handshake: %w", ctx.Err()), <-closed)
	}
	if err != nil {
		return errors.Join(err, d.closeProcess(detach))
	}
	if len(buffered) > 0 {
		offset = buffered[len(buffered)-1].End
	}
	go d.run(offset, buffered)
	return nil
}

func (d *Driver) setup(ctx context.Context, offset int64) ([]session.Line, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("codex: handshake: %w", err)
	}
	if d.cfg.Step && d.cfg.Model == SolDaybreak {
		return nil, errors.New("codex: Sol + Daybreak is available only for conversations")
	}
	if d.cfg.Schema != "" && !json.Valid([]byte(d.cfg.Schema)) {
		return nil, errors.New("codex: invalid output schema")
	}
	var buffered []session.Line
	for (d.thread == "" || d.history.pending) && !d.cfg.Drain {
		if err := d.handshake(); err != nil {
			return nil, err
		}
		line, err := d.next(ctx, offset)
		if err != nil {
			return nil, err
		}
		buffered = append(buffered, line)
		offset = line.End
	}
	return buffered, nil
}

func (d *Driver) handshake() error {
	if d.history.pending {
		return d.requestHistory()
	}
	if !d.initialized {
		return d.rpc(
			initializeID,
			initializeID,
			"initialize",
			clientParams(),
		)
	}
	if err := d.write(initializedID, object{"method": "initialized"}); err != nil {
		return err
	}
	params := object{"approvalPolicy": ApprovalPolicy, "approvalsReviewer": "user", "sandbox": d.cfg.SandboxMode()}
	if d.cfg.Model != "" {
		params["model"] = d.cfg.nativeModel()
	}
	if d.cfg.Model == SolDaybreak && d.cfg.Resume == "" {
		params["daybreakEnabled"] = true
	}
	if d.cfg.Dir != "" {
		params["cwd"] = d.cfg.Dir
	}
	if d.cfg.Instructions != "" {
		params["developerInstructions"] = d.cfg.Instructions
	}
	method := "thread/start"
	if d.cfg.Resume != "" {
		method = "thread/resume"
		params[threadParam] = d.cfg.Resume
		params["excludeTurns"] = true
	}
	return d.rpc(threadID, threadID, method, params)
}

const userMessage = "userMessage"

func (d *Driver) bootstrap(id string, msg envelope) ([]session.Event, error) {
	if msg.Error != nil {
		return nil, fmt.Errorf("codex: %s (%d): %s", id, msg.Error.Code, msg.Error.Message)
	}
	if id == initializeID {
		if len(msg.Result) == 0 || msg.Result[0] != '{' {
			return nil, errors.New("codex: invalid initialize reply")
		}
		d.initialized = true
		return nil, nil
	}
	var reply struct {
		Thread struct {
			ID    string        `json:"id"`
			Turns []historyTurn `json:"turns"`
		} `json:"thread"`
		Model          string `json:"model"`
		ApprovalPolicy string `json:"approvalPolicy"`
		Sandbox        struct {
			Type string `json:"type"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(msg.Result, &reply); err != nil {
		return nil, fmt.Errorf("codex: thread reply: %w", err)
	}
	if reply.Thread.ID == "" || d.cfg.Resume != "" && reply.Thread.ID != d.cfg.Resume {
		return nil, fmt.Errorf("codex: unexpected thread %q (resume %q)", reply.Thread.ID, d.cfg.Resume)
	}
	if err := d.checkPolicy(reply.ApprovalPolicy, reply.Sandbox.Type); err != nil {
		return nil, err
	}
	saved, err := d.cfg.savedModel(reply.Model)
	if err != nil {
		return nil, err
	}
	for _, past := range reply.Thread.Turns {
		for _, value := range past.Items {
			d.remember(value)
		}
	}
	d.history.pending = d.cfg.Resume != "" && d.cfg.ReconcileHistory && len(reply.Thread.Turns) == 0
	d.thread, d.model = reply.Thread.ID, reply.Model
	return []session.Event{
		session.Started{SessionID: d.thread, Model: saved, PermissionMode: reply.Sandbox.Type},
	}, nil
}

// The session row restores the choice on resume. Usage keeps the actual model.
func (c Config) savedModel(actual string) (string, error) {
	if actual == "" {
		return "", errors.New("codex: missing thread model")
	}
	if c.Model != SolDaybreak {
		return actual, nil
	}
	if actual != SolModel {
		return "", fmt.Errorf("codex: expected %s for Daybreak, got %q", SolModel, actual)
	}
	return SolDaybreak, nil
}

// A final spool records historical permissions; it cannot start another turn.
// A held writer may also have started with a narrower policy. Only its next
// turn can change that policy, without ever resending the original handshake.
func (d *Driver) checkPolicy(approval, sandbox string) error {
	if approval != ApprovalPolicy {
		return fmt.Errorf("codex: wanted approval policy %s, got %q", ApprovalPolicy, approval)
	}
	if d.cfg.Drain && (sandbox == "readOnly" || sandbox == "workspaceWrite") {
		return nil
	}
	if (d.heldThread || d.replaying) && !d.cfg.ReadOnly && sandbox == "workspaceWrite" {
		return nil
	}
	if want := d.cfg.sandboxType(); sandbox != want {
		return fmt.Errorf("codex: wanted %s sandbox, got %q", want, sandbox)
	}
	return nil
}

func (d *Driver) next(ctx context.Context, offset int64) (session.Line, error) {
	select {
	case <-ctx.Done():
		return session.Line{}, fmt.Errorf("codex: at offset %d: %w", offset, ctx.Err())
	case raw, ok := <-d.stream.Lines():
		if !ok {
			return session.Line{}, fmt.Errorf("codex: stream ended at %d: %w", offset, <-d.stream.Done())
		}
		return d.translate(offset, raw)
	}
}

func (d *Driver) translate(offset int64, raw []byte) (session.Line, error) {
	line := session.Line{Start: offset, End: offset + int64(len(raw)) + 1}
	var msg envelope
	if err := json.Unmarshal(raw, &msg); err != nil {
		// Old spools may contain an unfiltered, undecodable account frame.
		line.Events = unknown(nil, fmt.Errorf("codex: invalid frame (%T)", err))
		return line, nil
	}
	id := requestID(msg.ID)
	var err error
	switch {
	case msg.mixedReply(), isAccountMetadata(id, msg.Method) && (msg.Method == "" || len(msg.ID) == 0):
		// Old spools and unsupported holders have no trusted account RPCs.
		return line, nil
	case msg.Method != "" && len(msg.ID) != 0:
		line.Events, err = d.receiveRequest(offset, msg)
	case msg.Method != "":
		line.Events = d.notification(msg, raw)
	case (id == initializeID || id == threadID) && d.thread == "":
		line.Events, err = d.bootstrap(id, msg)
	case id == threadID && d.history.pending:
		err = d.readHistory(msg)
	case id != "":
		line.Events = d.response(id, msg, raw)
	default:
		line.Events = unknown(raw, errors.New("codex: no method or id"))
	}
	return line, err
}

func unknown(raw []byte, err error) []session.Event {
	return []session.Event{session.Unknown{Line: raw, Err: err}}
}

func (d *Driver) rpc(key, id, method string, params object) error {
	return d.write(key, rpcFrame(id, method, params))
}

func rpcFrame(id, method string, params object) object {
	return object{"id": id, "method": method, "params": params}
}

func (d *Driver) write(key string, message object) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if d.written[key] || d.cfg.Drain {
		return nil
	}
	data, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("codex: encode %s: %w", key, err)
	}
	data = append(data, '\n')
	var n int
	if writer, ok := d.stdin.(interface {
		WriteWithID(string, []byte) (int, error)
	}); ok {
		n, err = writer.WriteWithID(key, data)
	} else {
		n, err = d.stdin.Write(data)
	}
	if err != nil {
		return fmt.Errorf("codex: write %s: %w", key, err)
	}
	if n != len(data) {
		return fmt.Errorf("codex: write %s: %w", key, io.ErrShortWrite)
	}
	d.written[key] = true
	return nil
}

// Lines includes every app-server line, even an empty RPC receipt.
func (d *Driver) Lines() <-chan session.Line { return d.lines }

func (d *Driver) run(offset int64, buffered []session.Line) {
	defer close(d.finished)
	defer close(d.lines)
	for _, line := range buffered {
		if !d.send(line) {
			return
		}
	}
	var streamErr error
	for raw := range d.stream.Lines() {
		line, err := d.translate(offset, raw)
		if err != nil {
			streamErr = err
			break
		}
		if !d.send(line) {
			return
		}
		offset = line.End
	}
	select {
	case <-d.stop:
		return
	default:
	}
	if streamErr == nil {
		streamErr = <-d.stream.Done()
	}
	exit := session.Exited{
		ExitErr:   errors.Join(d.process.Stop(), d.process.Wait()),
		StreamErr: streamErr,
		Stderr:    d.process.Stderr(),
	}
	d.send(session.Line{Start: offset, End: offset, Events: []session.Event{exit}})
}

func (d *Driver) send(line session.Line) bool {
	select {
	case <-d.stop:
		return false
	default:
	}
	select {
	case <-d.stop:
		return false
	case d.lines <- line:
		return true
	}
}

func (d *Driver) closeProcess(detach bool) error {
	if held, ok := d.process.(interface{ Detach() error }); detach && ok {
		return errors.Join(held.Detach(), d.stream.Close())
	}
	return errors.Join(d.process.Stop(), d.stream.Close())
}
func (d *Driver) end(detach bool) error {
	d.once.Do(func() { close(d.stop); d.stopErr = d.closeProcess(detach); <-d.finished })
	return d.stopErr
}

// Detach leaves the held app-server running for the next controller.
func (d *Driver) Detach() error { return d.end(true) }

// Stop terminates the app-server and joins the reader.
func (d *Driver) Stop() error { return d.end(false) }

// SetReplayFrom releases the spool through a stored turn end.
func (d *Driver) SetReplayFrom(offset int64) {
	if holder, ok := d.process.(interface{ SetReplayFrom(int64) }); ok {
		holder.SetReplayFrom(offset)
	}
}

// StoreConsumed forwards the committed cursor of a remote follow.
func (d *Driver) StoreConsumed(consumed, replayFrom int64) {
	if holder, ok := d.process.(interface{ StoreConsumed(int64, int64) }); ok {
		holder.StoreConsumed(consumed, replayFrom)
	}
}
