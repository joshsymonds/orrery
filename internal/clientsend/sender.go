package clientsend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The states a client message is stored in, as client_messages.state holds them.
const (
	stateSent      = "sent"
	stateDelivered = "delivered"
	stateFailed    = "failed"
)

// The code and reason of a message that a restart found begun, when its kind is not carried out twice: it is failed,
// not carried out again.
const (
	abortedCode   = "aborted"
	abortedReason = "orreryd restarted while it was being applied and it was not applied again"
)

// Sender is the sender of Inbox.Send. It stores each message a device sends, answers its receipt once stored, and
// carries each target's messages out one at a time, in stored order. Its methods are safe for concurrent use.
type Sender struct {
	cfg Config
	// mu guards the writes in progress. Each write closes its channel when it releases both keys.
	mu            sync.Mutex
	writingTarget map[string]chan struct{}
	writingID     map[string]chan struct{}
	// dmu guards targets, closed and the sender's wait for its dispatchers.
	dmu     sync.Mutex
	targets map[string]*dispatcher
	closed  bool
	wg      sync.WaitGroup
}

var _ clientinbox.Receipts = (*Sender)(nil)

// New returns the Sender of cfg. It carries nothing until Start is called and a message is sent.
func New(cfg Config) *Sender {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Sender{
		cfg:           cfg,
		targets:       map[string]*dispatcher{},
		writingTarget: make(map[string]chan struct{}),
		writingID:     make(map[string]chan struct{}),
	}
}

// Part returns the part of Inbox.Send: it stores the message its caller sends, answers its receipt, and carries it out.
func (s *Sender) Part() clientinbox.SendPart {
	return func(
		ctx context.Context,
		caller clientinbox.Caller,
		req *orreryv1.InboxSendRequest,
	) (*orreryv1.InboxSendResponse, error) {
		return s.send(ctx, caller, req.GetMessage())
	}
}

// send refuses msg, storing nothing, when its caller's device is not its login's or the message is not valid. Otherwise
// it stores msg, or reads back the stored message of its id, and answers the stored receipt. A message stored now is
// handed to its target's dispatcher, which carries it out after the answer.
func (s *Sender) send(
	ctx context.Context,
	caller clientinbox.Caller,
	msg *orreryv1.ClientMessage,
) (*orreryv1.InboxSendResponse, error) {
	if err := s.checkDevice(ctx, caller); err != nil {
		return nil, err
	}
	kind, target, err := bodyOf(msg)
	if err != nil {
		return nil, refusal(connect.CodeInvalidArgument, err)
	}
	service, err := s.serviceTarget(ctx, msg.GetSay().GetId())
	if err != nil {
		return nil, s.internal(ctx, err)
	}
	if kind == KindSay && service {
		if s.cfg.OwnerPeer == nil || !s.cfg.OwnerPeer(ctx) {
			return nil, refusal(connect.CodePermissionDenied, errors.New("send service messages from an owner client"))
		}
		kind = store.ServiceSay
	}
	if msg.GetId() == "" {
		return nil, refusal(connect.CodeInvalidArgument, errors.New("the message's id is empty"))
	}
	if msg.GetDeviceSeq() < 1 {
		return nil, refusal(
			connect.CodeInvalidArgument,
			fmt.Errorf("the message's device_seq %d is below 1", msg.GetDeviceSeq()),
		)
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		return nil, s.internal(ctx, fmt.Errorf("marshal message %s: %w", msg.GetId(), err))
	}
	now := s.cfg.Now().Unix()
	row := store.ClientMessage{
		ID:        msg.GetId(),
		Device:    caller.Device,
		DeviceSeq: msg.GetDeviceSeq(),
		Kind:      string(kind),
		Target:    target,
		Body:      body,
		Received:  now,
		State:     stateSent,
		StateAt:   now,
		Told:      true,
	}
	row.Queued, err = s.cfg.Carrier.Queued(ctx, row)
	if err != nil {
		return nil, s.internal(ctx, fmt.Errorf("queued mark of message %s: %w", row.ID, err))
	}
	stored, err := s.storeMessage(ctx, row)
	if err != nil {
		return nil, err
	}
	receipt, err := receiptOf(stored)
	if err != nil {
		return nil, s.internal(ctx, err)
	}
	return &orreryv1.InboxSendResponse{Receipt: receipt}, nil
}

// serviceTarget preserves engine and step sessions created before the prefix was
// reserved. Stores without engine rows still require owner admission for the prefix.
func (s *Sender) serviceTarget(ctx context.Context, id string) (bool, error) {
	if !protocol.ServiceThread(id) {
		return false, nil
	}
	reader, ok := s.cfg.Store.(interface {
		EngineSession(context.Context, string) (store.EngineRow, error)
	})
	if !ok {
		return true, nil
	}
	_, err := reader.EngineSession(ctx, id)
	if errors.Is(err, store.ErrNoEngineSession) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read send target %s: %w", id, err)
	}
	return false, nil
}

// checkDevice refuses a caller whose device no registry knows, which is failed_precondition, or whose device belongs to
// another login, which is permission_denied.
func (s *Sender) checkDevice(ctx context.Context, caller clientinbox.Caller) error {
	user, err := s.cfg.Registry.User(ctx, caller.Device)
	switch {
	case errors.Is(err, clientinbox.ErrNoDevice):
		return refusal(
			connect.CodeFailedPrecondition,
			fmt.Errorf("device %s is not registered: register it with Devices.Register first", caller.Device),
		)
	case err != nil:
		return s.internal(ctx, fmt.Errorf("user of device %s: %w", caller.Device, err))
	case user != caller.Login:
		return refusal(
			connect.CodePermissionDenied,
			fmt.Errorf("device %s belongs to another login", caller.Device),
		)
	}
	return nil
}

// lockMessage keeps storage and dispatch in order per target, and serializes settlement with retries of the same
// id, even when a retry names another target. Wait without holding either key so unrelated messages can proceed.
func (s *Sender) lockMessage(target, id string) func() {
	s.mu.Lock()
	for {
		wait := cmp.Or(s.writingTarget[target], s.writingID[id])
		if wait == nil {
			break
		}
		s.mu.Unlock()
		<-wait
		s.mu.Lock()
	}
	done := make(chan struct{})
	s.writingTarget[target], s.writingID[id] = done, done
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.writingTarget, target)
		delete(s.writingID, id)
		close(done)
		s.mu.Unlock()
	}
}

// storeMessage stores row in one write and hands it to its target's dispatcher when the write stores it. It
// refuses with already_exists a message whose id another device stored, or whose device_seq another message of its
// device holds, and stores nothing then. It stores nothing for a repeat of an id its own device stored either: that
// repeat answers the stored message and is carried by nothing.
func (s *Sender) storeMessage(
	ctx context.Context,
	row store.ClientMessage,
) (store.ClientMessage, error) {
	defer s.lockMessage(row.Target, row.ID)()
	stored, existed, err := s.cfg.Store.StoreClientMessage(ctx, row)
	switch {
	case errors.Is(err, store.ErrClientMessageTaken):
		return store.ClientMessage{}, refusal(
			connect.CodeAlreadyExists,
			fmt.Errorf(
				"message %s with device_seq %d is refused: another message holds its id or its device_seq",
				row.ID, row.DeviceSeq,
			),
		)
	case err != nil:
		return store.ClientMessage{}, s.internal(ctx, fmt.Errorf("store message %s: %w", row.ID, err))
	case existed && (stored.Kind == store.ServiceSay || row.Kind == store.ServiceSay) && !sameServiceSay(stored, row):
		return store.ClientMessage{}, refusal(
			connect.CodeAlreadyExists,
			errors.New("message ID already used for a different message"),
		)
	case !existed:
		s.dispatch(ctx, stored)
	}
	return stored, nil
}

// A reconnect can recompose the timestamp or recover a new device
// sequence. Keep the stored receipt and compare the actual owner intent.
func sameServiceSay(stored, row store.ClientMessage) bool {
	if stored.Kind != row.Kind || stored.Target != row.Target {
		return false
	}
	a, b := new(orreryv1.ClientMessage), new(orreryv1.ClientMessage)
	return proto.Unmarshal(stored.Body, a) == nil && proto.Unmarshal(row.Body, b) == nil &&
		a.GetSay() != nil && proto.Equal(a.GetSay(), b.GetSay())
}

// Start resumes the stored client messages after a restart, in stored order. It queues the receipt of each change of
// state no queue has taken yet. It hands each pending message that may be carried again to its target's dispatcher: a
// Repeatable message with no Work, or whose Work has not settled, and a message of another kind that no carry-out has
// begun. It ends each pending message of another kind whose carry-out began as aborted. It settles each pending message
// whose Work's Result is stored. The carries themselves run on the dispatchers, after Start returns.
func (s *Sender) Start(ctx context.Context) error {
	untold, err := s.cfg.Store.UntoldClientMessages(ctx)
	if err != nil {
		return fmt.Errorf("list untold client messages: %w", err)
	}
	for _, msg := range untold {
		err = s.queueReceipt(ctx, msg)
		if err != nil {
			return err
		}
	}
	pending, err := s.cfg.Store.PendingClientMessages(ctx)
	if err != nil {
		return fmt.Errorf("list pending client messages: %w", err)
	}
	for _, msg := range pending {
		err = s.resume(ctx, msg)
		if err != nil {
			return err
		}
	}
	return nil
}

// resume settles or hands out one pending message on a restart, as Start describes.
func (s *Sender) resume(ctx context.Context, msg store.ClientMessage) error {
	if msg.Work != 0 && msg.Result != nil {
		out, err := outcomeOfResult(msg.Result)
		if err != nil {
			return fmt.Errorf("settle message %s from its stored result: %w", msg.ID, err)
		}
		return s.settle(ctx, msg, out)
	}
	if Repeatable(Kind(msg.Kind)) || !msg.Begun {
		s.dispatch(ctx, msg)
		return nil
	}
	return s.settle(ctx, msg, Outcome{
		State:  orreryv1.ReceiptState_RECEIPT_STATE_FAILED,
		Code:   abortedCode,
		Reason: abortedReason,
	})
}

// Settled records out, the outcome of the host Work work, which holds a client message. A delivered or failed outcome
// ends the message as settle describes. A sent outcome changes nothing, since the carry-out that queued the Work has
// recorded it on the message.
func (s *Sender) Settled(ctx context.Context, work int64, out Outcome) error {
	msg, err := s.cfg.Store.ClientMessageByWork(ctx, work)
	if err != nil {
		return fmt.Errorf("read the message of work %d: %w", work, err)
	}
	return s.settle(ctx, msg, out)
}

// settle writes out as the change of state of msg when out is delivered or failed, then queues the message's
// receipt to its device and marks the change told. A message that already changed, or an outcome of any other state,
// changes nothing.
func (s *Sender) settle(ctx context.Context, msg store.ClientMessage, out Outcome) error {
	var state string
	switch out.State {
	case orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED:
		state = stateDelivered
	case orreryv1.ReceiptState_RECEIPT_STATE_FAILED:
		state = stateFailed
	default:
		return nil
	}
	id := msg.ID
	defer s.lockMessage(msg.Target, id)()
	msg, err := s.cfg.Store.ClientMessage(ctx, id)
	if err != nil {
		return fmt.Errorf("read message %s: %w", id, err)
	}
	if msg.State != stateSent {
		return nil
	}
	code, reason := "", ""
	if out.State == orreryv1.ReceiptState_RECEIPT_STATE_FAILED {
		code, reason = out.Code, out.Reason
	}
	if err = s.cfg.Store.ChangeClientMessage(ctx, id, state, code, reason, s.cfg.Now().Unix()); err != nil {
		return fmt.Errorf("change message %s to %s: %w", id, state, err)
	}
	return s.queueReceiptLocked(ctx, msg)
}

// queueReceipt queues the receipt of msg to its device and marks it told.
func (s *Sender) queueReceipt(ctx context.Context, msg store.ClientMessage) error {
	defer s.lockMessage(msg.Target, msg.ID)()
	return s.queueReceiptLocked(ctx, msg)
}

// queueReceiptLocked queues the receipt item of msg to the device that sent it alone, and then marks msg told. The
// caller holds the message's target and id.
func (s *Sender) queueReceiptLocked(ctx context.Context, msg store.ClientMessage) error {
	if _, err := s.cfg.Queue.Queue(ctx, msg.Device, clientinbox.ItemReceipt, msg.ID); err != nil {
		return fmt.Errorf("queue the receipt of message %s: %w", msg.ID, err)
	}
	if err := s.cfg.Store.ToldClientMessage(ctx, msg.ID); err != nil {
		return fmt.Errorf("mark message %s told: %w", msg.ID, err)
	}
	return nil
}

// ReceiptRenderer reads the latest state at delivery, including for receipts queued before a restart.
// A device can only receive the receipts of its own messages.
func ReceiptRenderer(st Store) func(context.Context, clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
	return func(ctx context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		msg, err := st.ClientMessage(ctx, item.Item)
		if err != nil {
			return nil, fmt.Errorf("read receipt message: %w", err)
		}
		if msg.Device != item.Device {
			return nil, errors.New("receipt belongs to another device")
		}
		receipt, err := receiptOf(msg)
		if err != nil {
			return nil, err
		}
		return &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Receipt{Receipt: receipt}}, nil
	}
}

// Receipt returns the current receipt of the client message id.
func (s *Sender) Receipt(ctx context.Context, id string) (*orreryv1.MessageReceipt, error) {
	msg, err := s.cfg.Store.ClientMessage(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read message %s: %w", id, err)
	}
	return receiptOf(msg)
}

// Close stops the dispatchers and waits for them. A carry that is out when Close is called is not recorded, so a
// message that may be carried again is carried again by the next Start, and one that may not is ended as aborted.
func (s *Sender) Close() {
	s.dmu.Lock()
	s.closed = true
	for _, d := range s.targets {
		d.cancel()
	}
	s.dmu.Unlock()
	s.wg.Wait()
}

// internal logs err and returns the internal error a client sees for a failure of the sender's own work.
func (s *Sender) internal(ctx context.Context, err error) *connect.Error {
	s.cfg.Logger.ErrorContext(ctx, "clientsend: send failed", "error", err)
	return refusal(connect.CodeInternal, errors.New("internal server error"))
}

// refusal returns the Connect error that a call answers with when it is refused with code, for err.
func refusal(code connect.Code, err error) *connect.Error {
	return connect.NewError(code, err)
}

// receiptOf renders the receipt of msg as it is stored.
func receiptOf(msg store.ClientMessage) (*orreryv1.MessageReceipt, error) {
	state, ok := receiptStateOf(msg.State)
	if !ok {
		return nil, fmt.Errorf("message %s is in unknown state %q", msg.ID, msg.State)
	}
	return &orreryv1.MessageReceipt{
		Id:     msg.ID,
		State:  state,
		At:     msg.StateAt,
		Code:   msg.Code,
		Reason: msg.Reason,
		Queued: msg.Queued,
	}, nil
}

// receiptStateOf returns the receipt state that the stored state names, and whether it names one.
func receiptStateOf(state string) (orreryv1.ReceiptState, bool) {
	switch state {
	case stateSent:
		return orreryv1.ReceiptState_RECEIPT_STATE_SENT, true
	case stateDelivered:
		return orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, true
	case stateFailed:
		return orreryv1.ReceiptState_RECEIPT_STATE_FAILED, true
	default:
		return orreryv1.ReceiptState_RECEIPT_STATE_UNSPECIFIED, false
	}
}

// outcomeOfResult returns the Outcome that the stored fleet Result raw settles its message with, as ResultOutcome gives
// it for the Result.
func outcomeOfResult(raw []byte) (Outcome, error) {
	var result fleetv1.Result
	if err := proto.Unmarshal(raw, &result); err != nil {
		return Outcome{}, fmt.Errorf("read the stored result: %w", err)
	}
	return ResultOutcome(&result), nil
}

// ResultOutcome returns the Outcome that a Result settles a pane message's Work with: delivered when the host answered
// ok, and failed with the Connect code its result_code names and its detail otherwise. Each Connect code has the
// result_code of the same name, and an interrupted Result is aborted. A result_code that names no Connect code is
// unknown. The live carry and the restart of a stored Result both use it, so a Result gives the same Outcome either way.
func ResultOutcome(result *fleetv1.Result) Outcome {
	if result.GetOk() {
		return Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED}
	}
	return Outcome{
		State:  orreryv1.ReceiptState_RECEIPT_STATE_FAILED,
		Code:   connectCodeOf(result.GetResultCode()).String(),
		Reason: result.GetDetail(),
	}
}

// ResultError returns the Connect error that a failed Result answers with: the Connect code its result_code names, as
// ResultOutcome reads it, and its detail as the message. serve's pane calls and the Hosts Watch both answer with it, so
// one table maps a host's failure to a client's code.
func ResultError(result *fleetv1.Result) *connect.Error {
	return connect.NewError(connectCodeOf(result.GetResultCode()), errors.New(result.GetDetail()))
}

// connectCodeOf returns the Connect code a failed Result's result_code names, which is unknown for a code that names
// none. An interrupted Result is aborted, as the Connect code aborted names it.
func connectCodeOf(code fleetv1.ResultCode) connect.Code {
	for _, pair := range resultConnectCodePairs() {
		if pair.code == code {
			return pair.want
		}
	}
	return connect.CodeUnknown
}

// resultConnectCodePair pairs a result_code with the Connect code it names.
type resultConnectCodePair struct {
	code fleetv1.ResultCode
	want connect.Code
}

// resultConnectCodePairs returns the pair of each result_code with the Connect code it names, which connectCodeOf looks
// up.
func resultConnectCodePairs() []resultConnectCodePair {
	return []resultConnectCodePair{
		{fleetv1.ResultCode_RESULT_CODE_CANCELED, connect.CodeCanceled},
		{fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT, connect.CodeInvalidArgument},
		{fleetv1.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED, connect.CodeDeadlineExceeded},
		{fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, connect.CodeNotFound},
		{fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED, connect.CodeUnimplemented},
		{fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE, connect.CodeUnavailable},
		{fleetv1.ResultCode_RESULT_CODE_ALREADY_EXISTS, connect.CodeAlreadyExists},
		{fleetv1.ResultCode_RESULT_CODE_PERMISSION_DENIED, connect.CodePermissionDenied},
		{fleetv1.ResultCode_RESULT_CODE_RESOURCE_EXHAUSTED, connect.CodeResourceExhausted},
		{fleetv1.ResultCode_RESULT_CODE_FAILED_PRECONDITION, connect.CodeFailedPrecondition},
		{fleetv1.ResultCode_RESULT_CODE_ABORTED, connect.CodeAborted},
		{fleetv1.ResultCode_RESULT_CODE_INTERRUPTED, connect.CodeAborted},
		{fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE, connect.CodeOutOfRange},
		{fleetv1.ResultCode_RESULT_CODE_INTERNAL, connect.CodeInternal},
		{fleetv1.ResultCode_RESULT_CODE_DATA_LOSS, connect.CodeDataLoss},
		{fleetv1.ResultCode_RESULT_CODE_UNAUTHENTICATED, connect.CodeUnauthenticated},
	}
}
