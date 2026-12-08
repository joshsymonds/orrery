package enginehost

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientsend"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The client names a device's requests carry as X-Orrery-Client: the prompt and the pane send of a client message carry
// the name of the device that sent it.
const (
	clientWeb     = "orrery web"
	clientAndroid = "orrery-android"
)

// The fixed messages a message is refused with when serve has no stage for it.
const (
	designStageUnavailableMessage   = "design stage service unavailable"
	contractStageUnavailableMessage = "contract stage service unavailable"
)

// paneNoHostMessage is the message a pane send that names no host is refused with.
const paneNoHostMessage = "pane call names no host"

// PaneKeeper is the Keeper that ClientCarrier sends pane messages through, and reads the hosts of, such as
// *fleetctl.Keeper. Hosts lists the hosts the Keeper knows, SendMessage queues a pane message's Work for its host, and
// OpenTake reports whether a host holds an open Take.
type PaneKeeper interface {
	Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error)
	SendMessage(
		ctx context.Context, message, client, host string, work *fleetv1.Work,
	) (int64, bool, error)
	OpenTake(host string) bool
}

// SessionHoster names the host a session runs on, such as *store.Store. It returns false when no session has the id.
type SessionHoster interface {
	SessionHost(ctx context.Context, id string) (string, bool, error)
}

// ClientCarrier carries each client message out through the path today's call of its kind reaches: the Engine service's
// Say and Answer, the Epics service's AnswerEpic, the Stage handler's Answer, AnswerDecision and Say, and the Keeper's
// SendMessage for a pane message. Its services are those of cfg, the ServeConfig the session socket serves. It is a
// clientsend.Carrier.
type ClientCarrier struct {
	cfg      ServeConfig
	keeper   PaneKeeper
	sessions SessionHoster
	registry clientinbox.Registry
}

var _ clientsend.Carrier = (*ClientCarrier)(nil)

// NewClientCarrier returns the carrier of the services cfg serves. keeper sends the pane messages and lists the hosts,
// and a nil keeper refuses each pane send as unavailable. sessions names the host of each session, and registry names the
// client each device's requests carry.
func NewClientCarrier(
	cfg ServeConfig, keeper PaneKeeper, sessions SessionHoster, registry clientinbox.Registry,
) *ClientCarrier {
	return &ClientCarrier{cfg: cfg, keeper: keeper, sessions: sessions, registry: registry}
}

// Queued reports whether the host the message is about holds no open Take as msg is stored. A pane message is about its
// host, and a session's say or answer about the host its session runs on. A message about no host is not queued.
func (c *ClientCarrier) Queued(ctx context.Context, msg store.ClientMessage) (bool, error) {
	body, err := decodeMessage(msg)
	if err != nil {
		return false, err
	}
	host, err := c.hostOf(ctx, body)
	if err != nil {
		return false, err
	}
	if host == "" {
		return false, nil
	}
	return !c.openTake(host), nil
}

// Carry carries msg out once through the path of its kind, and returns the Outcome of the call. A call that returns nil
// is delivered, and a refusal is failed with the code and the message the call gives. A pane message is sent: its Work is
// queued and the Outcome carries its id, and its Result settles it later (see ResultOutcome).
func (c *ClientCarrier) Carry(ctx context.Context, msg store.ClientMessage) clientsend.Outcome {
	body, err := decodeMessage(msg)
	if err != nil {
		return internalOutcome(err)
	}
	client, err := c.clientOf(ctx, msg.Device)
	if err != nil {
		return internalOutcome(err)
	}
	switch kind := body.GetBody().(type) {
	case *orreryv1.ClientMessage_Say:
		return carryOutcome(c.say(ctx, msg.ID, client, kind.Say))
	case *orreryv1.ClientMessage_Answer:
		return carryOutcome(c.answer(ctx, kind.Answer))
	case *orreryv1.ClientMessage_EpicAnswer:
		return carryOutcome(c.epicAnswer(ctx, msg.ID, kind.EpicAnswer))
	case *orreryv1.ClientMessage_DesignAnswer:
		return carryOutcome(c.designAnswer(ctx, kind.DesignAnswer))
	case *orreryv1.ClientMessage_DesignSay:
		return carryOutcome(c.designSay(ctx, kind.DesignSay))
	case *orreryv1.ClientMessage_ContractAnswer:
		return carryOutcome(c.contractAnswer(ctx, kind.ContractAnswer))
	case *orreryv1.ClientMessage_SendText:
		work := &fleetv1.Work{Kind: &fleetv1.Work_SendText{SendText: kind.SendText}}
		return c.sendPane(ctx, msg.ID, client, kind.SendText.GetHost(), work)
	case *orreryv1.ClientMessage_SendKeys:
		work := &fleetv1.Work{Kind: &fleetv1.Work_SendKeys{SendKeys: kind.SendKeys}}
		return c.sendPane(ctx, msg.ID, client, kind.SendKeys.GetHost(), work)
	default:
		return failure(connect.CodeInternal, fmt.Sprintf("message %s has no body", msg.ID))
	}
}

// say sends the prompt of a session say through the Engine service's Say, with the message's id as its prompt id.
func (c *ClientCarrier) say(ctx context.Context, msgID, client string, say *orreryv1.SayRequest) error {
	_, err := c.engine().Say(ctx, connect.NewRequest(&v1.SayRequest{
		Id: say.GetId(), Text: say.GetText(), PromptId: msgID, Client: client,
	}))
	return err
}

// answer answers a session's open request through the Engine service's Answer.
func (c *ClientCarrier) answer(ctx context.Context, answer *orreryv1.AnswerRequest) error {
	_, err := c.engine().Answer(ctx, connect.NewRequest(&v1.AnswerRequest{
		Id: answer.GetId(), RequestId: answer.GetRequestId(), Answer: answer.GetAnswer(),
	}))
	return err
}

// epicAnswer answers an epic's question or notes an answer through the Epics service's AnswerEpic. An empty decision id
// is the message's id.
func (c *ClientCarrier) epicAnswer(ctx context.Context, msgID string, answer *orreryv1.EpicsAnswerRequest) error {
	id := answer.GetId()
	if id == "" {
		id = msgID
	}
	// AnswerEpic reads only the epic commands, and the caller's headers, which the carrier has none of.
	epics := &epicService{epics: c.cfg.Epics}
	_, err := epics.AnswerEpic(ctx, connect.NewRequest(&v1.AnswerEpicRequest{
		EpicId: answer.GetEpicId(), Id: id, Text: answer.GetText(),
		Question: answer.GetQuestion(), Choice: answer.GetChoice(),
	}))
	return err
}

// designAnswer answers a design's question through the Stage handler's Answer, made by the owner through serve.
func (c *ClientCarrier) designAnswer(ctx context.Context, answer *orreryv1.DesignsAnswerRequest) error {
	if c.cfg.Stage == nil {
		return refuseCarry(connect.CodeUnavailable, designStageUnavailableMessage)
	}
	_, err := c.cfg.Stage.Answer(ctx, connect.NewRequest(&v1.StageAnswerRequest{
		Design: answer.GetDesign(), Question: answer.GetQuestion(), Answer: answer.GetAnswer(),
		Accept: answer.GetAccept(), Place: answer.GetPlace(), Maker: serveMaker(),
	}))
	return wrapStage("answer design "+answer.GetDesign(), err)
}

// designSay says words in a design question's thread through the Stage handler's Say.
func (c *ClientCarrier) designSay(ctx context.Context, say *orreryv1.DesignsSayRequest) error {
	if c.cfg.Stage == nil {
		return refuseCarry(connect.CodeUnavailable, designStageUnavailableMessage)
	}
	_, err := c.cfg.Stage.Say(ctx, connect.NewRequest(&v1.StageSayRequest{
		Design: say.GetDesign(), Question: say.GetQuestion(), Words: say.GetWords(), Place: say.GetPlace(),
	}))
	return wrapStage("say to design "+say.GetDesign(), err)
}

// contractAnswer answers a contract's decision through the Stage handler's AnswerDecision, made by the owner through
// serve.
func (c *ClientCarrier) contractAnswer(ctx context.Context, answer *orreryv1.ContractsAnswerRequest) error {
	if c.cfg.Stage == nil {
		return refuseCarry(connect.CodeUnavailable, contractStageUnavailableMessage)
	}
	_, err := c.cfg.Stage.AnswerDecision(ctx, connect.NewRequest(&v1.AnswerDecisionRequest{
		Contract: answer.GetId(), Decision: answer.GetDecision(), Answer: answer.GetAnswer(),
		Accept: answer.GetAccept(), Maker: serveMaker(),
	}))
	return wrapStage("answer decision of contract "+answer.GetId(), err)
}

// sendPane queues the pane message's Work for host through the Keeper's SendMessage, and answers the Outcome sent with
// the id of the Work it queued. A message that names no host is refused as invalid, a host the Keeper does not list as
// not found, and no Keeper as unavailable.
func (c *ClientCarrier) sendPane(
	ctx context.Context, msgID, client, host string, work *fleetv1.Work,
) clientsend.Outcome {
	if host == "" {
		return failure(connect.CodeInvalidArgument, paneNoHostMessage)
	}
	if c.keeper == nil {
		return failure(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	listed, err := c.listed(ctx, host)
	if err != nil {
		return internalOutcome(err)
	}
	if !listed {
		return failure(connect.CodeNotFound, "no agent for host "+host)
	}
	id, _, err := c.keeper.SendMessage(ctx, msgID, client, host, work)
	if err != nil {
		return errorOutcome(err)
	}
	return clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_SENT, Work: id}
}

// listed reports whether the Keeper lists host.
func (c *ClientCarrier) listed(ctx context.Context, host string) (bool, error) {
	records, err := c.keeper.Hosts(ctx)
	if err != nil {
		return false, fmt.Errorf("list hosts: %w", err)
	}
	for _, record := range records {
		if record.GetName() == host {
			return true, nil
		}
	}
	return false, nil
}

// openTake reports whether host holds an open Take. With no Keeper, no host holds one.
func (c *ClientCarrier) openTake(host string) bool {
	return c.keeper != nil && c.keeper.OpenTake(host)
}

// hostOf returns the host the message body is about: the host of a pane send, or the host the message's session runs
// on for a say or an answer. It returns "" for a message about no host, or about a session no row has.
func (c *ClientCarrier) hostOf(ctx context.Context, body *orreryv1.ClientMessage) (string, error) {
	var session string
	switch kind := body.GetBody().(type) {
	case *orreryv1.ClientMessage_SendText:
		return kind.SendText.GetHost(), nil
	case *orreryv1.ClientMessage_SendKeys:
		return kind.SendKeys.GetHost(), nil
	case *orreryv1.ClientMessage_Say:
		session = kind.Say.GetId()
	case *orreryv1.ClientMessage_Answer:
		session = kind.Answer.GetId()
	default:
		return "", nil
	}
	if c.sessions == nil {
		return "", nil
	}
	host, ok, err := c.sessions.SessionHost(ctx, session)
	if err != nil {
		return "", fmt.Errorf("host of session %s: %w", session, err)
	}
	if !ok {
		return "", nil
	}
	return host, nil
}

// clientOf returns the client name a request from device carries, from the kind of the device the registry holds. A
// device of a kind with no name has none.
func (c *ClientCarrier) clientOf(ctx context.Context, device string) (string, error) {
	user, err := c.registry.User(ctx, device)
	if err != nil {
		return "", fmt.Errorf("user of device %s: %w", device, err)
	}
	devices, err := c.registry.Devices(ctx, user)
	if err != nil {
		return "", fmt.Errorf("devices of user %s: %w", user, err)
	}
	for _, d := range devices {
		if d.GetId() == device {
			return clientNameOf(d.GetKind()), nil
		}
	}
	return "", nil
}

// clientNameOf returns the client name of a device of kind, or "" for a kind with none.
func clientNameOf(kind orreryv1.DeviceKind) string {
	switch kind {
	case orreryv1.DeviceKind_DEVICE_KIND_WEB:
		return clientWeb
	case orreryv1.DeviceKind_DEVICE_KIND_ANDROID:
		return clientAndroid
	default:
		return ""
	}
}

// engine returns the Engine service over the carrier's commands, which answers as serve's Engine service does.
func (c *ClientCarrier) engine() *service {
	return &service{commands: c.cfg.Commands, steps: c.cfg.Steps}
}

// serveMaker returns the maker of a call made by the owner through serve, which the stage stores as the maker of each
// answer it takes.
func serveMaker() *v1.StageMaker {
	return &v1.StageMaker{Kind: store.StageMakerOwnerServe}
}

// decodeMessage returns the ClientMessage the device sent, read from msg's stored body.
func decodeMessage(msg store.ClientMessage) (*orreryv1.ClientMessage, error) {
	var body orreryv1.ClientMessage
	if err := proto.Unmarshal(msg.Body, &body); err != nil {
		return nil, fmt.Errorf("read the body of message %s: %w", msg.ID, err)
	}
	return &body, nil
}

// wrapStage returns err wrapped with the operation op that the stage was asked for, or nil when err is nil.
func wrapStage(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}

// refuseCarry returns the error a call the carrier makes itself is refused with: code and message, as a Connect error.
func refuseCarry(code connect.Code, message string) error {
	return errors.Join(connect.NewError(code, errors.New(message)))
}

// carryOutcome returns the Outcome of a call that returned err: delivered when it returned nil, and failed with the
// call's error otherwise.
func carryOutcome(err error) clientsend.Outcome {
	if err != nil {
		return errorOutcome(err)
	}
	return clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED}
}

// errorOutcome returns the failed Outcome of err. A Connect error gives its code and message, and any other error is
// unknown with its text as the message.
func errorOutcome(err error) clientsend.Outcome {
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		return failure(connectErr.Code(), connectErr.Message())
	}
	return failure(connect.CodeUnknown, err.Error())
}

// failure returns the failed Outcome with the Connect code and the message.
func failure(code connect.Code, message string) clientsend.Outcome {
	return clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_FAILED, Code: code.String(), Reason: message}
}

// internalOutcome returns the failed Outcome of an error the carrier met reading its own state, which is internal.
func internalOutcome(err error) clientsend.Outcome {
	return failure(connect.CodeInternal, err.Error())
}

// ResultOutcome returns the Outcome that a Result settles a pane message's Work with: delivered when the host answered
// ok, and failed with the Connect code its result_code names and its detail otherwise, as serve's resultError maps them.
// A result_code that names no Connect code is unknown.
func ResultOutcome(result *fleetv1.Result) clientsend.Outcome {
	if result.GetOk() {
		return clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED}
	}
	return failure(connectCodeOfResult(result.GetResultCode()), result.GetDetail())
}

// connectCodeOfResult returns the Connect code a failed Result's result_code names, which is unknown for a code that
// names none. An interrupted Result is aborted, as the Connect code aborted names it.
func connectCodeOfResult(code fleetv1.ResultCode) connect.Code {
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

// resultConnectCodePairs returns the pair of each result_code with the Connect code it names, as serve's resultError
// maps them.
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
