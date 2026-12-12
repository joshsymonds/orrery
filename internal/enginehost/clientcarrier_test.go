package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The names of the devices, the login and the pane host a carrier test sends from.
const (
	// carrierPane is the pane of every pane message a carrier test sends.
	carrierPane     = "%1"
	carrierUser     = "owner"
	carrierPhone    = "phone"
	carrierLaptop   = "laptop"
	carrierPaneHost = "pane-host"
)

// carrierUndelivery is one call of the Keeper's Undelivered in a carrier test.
type carrierUndelivery struct {
	host   string
	work   *fleetv1.Work
	result *fleetv1.Result
}

// epicAnswerCall is one answer a fakeEpics takes.
type epicAnswerCall struct {
	epic, id, text, choice string
	question               int64
}

// fakeEpics is the Epics commands a carrier test answers epics with. Each AnswerQuestionWaiting it takes is recorded, and
// returns err, which the test sets. The other commands are not called by the carrier, and the nil embedded interface
// panics if one is.
type fakeEpics struct {
	EpicCommands
	mu    sync.Mutex
	err   error
	calls []epicAnswerCall
}

var _ EpicCommands = (*fakeEpics)(nil)

// CallerMaker makes every caller the owner, since the carrier's calls carry no caller headers.
func (f *fakeEpics) CallerMaker(context.Context, store.EpicCaller) (store.Maker, error) {
	return store.Maker{By: store.MakerOwner}, nil
}

// AnswerQuestionWaiting records the answer and returns the error the test set.
func (f *fakeEpics) AnswerQuestionWaiting(
	_ context.Context, epic, id, text string, question int64, choice string, _ store.WaitTimes, _ store.Maker,
	_ time.Time,
) (store.EpicDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, epicAnswerCall{epic: epic, id: id, text: text, choice: choice, question: question})
	return store.EpicDecision{}, f.err
}

// setErr sets the error AnswerQuestionWaiting returns.
func (f *fakeEpics) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// lastCall returns the last answer the fake took.
func (f *fakeEpics) lastCall() epicAnswerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

// fakeStage is the Stage handler a carrier test answers designs and contracts with. Each Answer, AnswerDecision and Say it
// takes is recorded, and returns the error the test set. The other RPCs are not called by the carrier.
type fakeStage struct {
	enginev1connect.UnimplementedStageHandler
	mu        sync.Mutex
	err       error
	answers   []*enginev1.StageAnswerRequest
	decisions []*enginev1.AnswerDecisionRequest
	says      []*enginev1.StageSayRequest
}

var _ enginev1connect.StageHandler = (*fakeStage)(nil)

// Answer records req and returns the error the test set.
func (f *fakeStage) Answer(
	_ context.Context, req *connect.Request[enginev1.StageAnswerRequest],
) (*connect.Response[enginev1.StageAnswerResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&enginev1.StageAnswerResponse{}), nil
}

// AnswerDecision records req and returns the error the test set.
func (f *fakeStage) AnswerDecision(
	_ context.Context, req *connect.Request[enginev1.AnswerDecisionRequest],
) (*connect.Response[enginev1.AnswerDecisionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decisions = append(f.decisions, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&enginev1.AnswerDecisionResponse{}), nil
}

// Say records req and returns the error the test set.
func (f *fakeStage) Say(
	_ context.Context, req *connect.Request[enginev1.StageSayRequest],
) (*connect.Response[enginev1.StageSayResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.says = append(f.says, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&enginev1.StageSayResponse{}), nil
}

// answered returns the Answer requests the fake took, in call order.
func (f *fakeStage) answered() []*enginev1.StageAnswerRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*enginev1.StageAnswerRequest(nil), f.answers...)
}

// decided returns the AnswerDecision requests the fake took, in call order.
func (f *fakeStage) decided() []*enginev1.AnswerDecisionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*enginev1.AnswerDecisionRequest(nil), f.decisions...)
}

// said returns the Say requests the fake took, in call order.
func (f *fakeStage) said() []*enginev1.StageSayRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*enginev1.StageSayRequest(nil), f.says...)
}

// setErr sets the error every Stage call returns.
func (f *fakeStage) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// carrierRig is the path a client message takes in a carrier test: a real clientsend.Sender over the rig's store, the
// ClientCarrier over the services of a ServeConfig, a Manager on the fake claude, and a fleetctl Keeper over the same
// store. The Keeper's PaneResult settles the message of each Result it reports, and its Undelivered is recorded.
type carrierRig struct {
	st          *store.Store
	path        string
	manager     *Manager
	keeper      *fleetctl.Keeper
	sender      *clientsend.Sender
	queue       *clientinboxtest.Queue
	stage       *fakeStage
	epics       *fakeEpics
	undelivered chan carrierUndelivery
	seq         int64
}

// newCarrierRig returns a carrierRig whose carrier sends pane messages through its Keeper when withKeeper is set, and
// refuses them as unavailable when it is not.
func newCarrierRig(t *testing.T, withKeeper bool) *carrierRig {
	t.Helper()
	st, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: st})
	startRun(t, writer)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := newHostedManager(t, Config{
		Shell:   sh,
		Claude:  fakeClaudePath(t),
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Writer:  writer,
		Now:     fixedClock,
		Store:   st,
	})
	t.Cleanup(m.Close)

	rig := &carrierRig{
		st:          st,
		path:        path,
		manager:     m,
		queue:       clientinboxtest.NewQueue(),
		stage:       &fakeStage{},
		epics:       &fakeEpics{},
		undelivered: make(chan carrierUndelivery, 16),
	}
	rig.keeper = fleetctl.New(fleetctl.Config{
		Store:  st,
		Hosts:  []string{carrierPaneHost, testHostName},
		Now:    fixedClock,
		Logger: slog.New(slog.DiscardHandler),
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			rig.undelivered <- carrierUndelivery{host: host, work: work, result: result}
		},
		PaneResult: func(_ string, id int64, result *fleetv1.Result) {
			if err := rig.sender.Settled(t.Context(), id, ResultOutcome(result)); err != nil {
				t.Errorf("settle the message of item %d: %v", id, err)
			}
		},
	})

	registry := clientinboxtest.NewRegistry()
	registry.SetDevice(
		&orreryv1.Device{Id: carrierPhone, User: carrierUser, Kind: orreryv1.DeviceKind_DEVICE_KIND_ANDROID},
	)
	registry.SetDevice(
		&orreryv1.Device{Id: carrierLaptop, User: carrierUser, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB},
	)
	var keeper PaneKeeper
	if withKeeper {
		keeper = rig.keeper
	}
	carrier := NewClientCarrier(
		ServeConfig{Commands: m, Epics: rig.epics, Stage: rig.stage}, keeper, st, registry,
	)
	rig.sender = clientsend.New(clientsend.Config{
		Store: st, Registry: registry, Queue: rig.queue, Carrier: carrier, Now: fixedClock,
	})
	if err := rig.sender.Start(t.Context()); err != nil {
		t.Fatalf("Start of the sender: %v", err)
	}
	// The sender closes before the manager, so no carry is left running against a closed manager.
	t.Cleanup(rig.sender.Close)
	return rig
}

// nextSeq returns the next device sequence number of the phone, which each message of a test takes once.
func (r *carrierRig) nextSeq() int64 {
	r.seq++
	return r.seq
}

// send sends msg from device through the sender, as Inbox.Send does, and returns the receipt it answers.
func (r *carrierRig) send(t *testing.T, device string, msg *orreryv1.ClientMessage) *orreryv1.MessageReceipt {
	t.Helper()
	resp, err := r.sender.Part()(
		t.Context(),
		clientinbox.Caller{Login: carrierUser, Device: device},
		&orreryv1.InboxSendRequest{Message: msg},
	)
	if err != nil {
		t.Fatalf("Send of message %s: %v", msg.GetId(), err)
	}
	return resp.GetReceipt()
}

// settled waits until the receipt of the message id is no longer sent, and returns it. The carry of the message settles
// it, so the wait ends on the carry's record of the change.
func (r *carrierRig) settled(t *testing.T, id string) *orreryv1.MessageReceipt {
	t.Helper()
	var receipt *orreryv1.MessageReceipt
	waittest.Until(t, nil, "the receipt of message "+id+" leaves sent", func() bool {
		got, err := r.sender.Receipt(t.Context(), id)
		if err != nil {
			t.Fatalf("Receipt of message %s: %v", id, err)
		}
		receipt = got
		return got.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_SENT
	})
	return receipt
}

// openTake runs a Take of host on the rig's Keeper until the test ends, and returns the Works it sends in order. It returns
// once the Keeper holds the Take open.
func (r *carrierRig) openTake(t *testing.T, host string) <-chan *fleetv1.Work {
	t.Helper()
	works := make(chan *fleetv1.Work, 16)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- r.keeper.Take(ctx, host, func(resp *fleetv1.TakeResponse) error {
			select {
			case works <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Take of %s returned %v, want nil", host, err)
		}
	})
	waittest.Until(t, nil, "the Take of "+host+" opens", func() bool { return r.keeper.OpenTake(host) })
	return works
}

// takeWork receives the next Work the Take sends, and waits for it.
func takeWork(t *testing.T, works <-chan *fleetv1.Work) *fleetv1.Work {
	t.Helper()
	return <-works
}

// reportResult reports result from the pane host to the rig's Keeper, which settles the item the result names.
func (r *carrierRig) reportResult(t *testing.T, result *fleetv1.Result) {
	t.Helper()
	if _, err := r.keeper.Report(t.Context(), carrierPaneHost, &fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_Result{Result: result},
	}); err != nil {
		t.Fatalf("Report from %s: %v", carrierPaneHost, err)
	}
}

// undeliveredOf returns the one call of Undelivered the test expects, and fails the test when there is none.
func (r *carrierRig) undeliveredOf(t *testing.T) carrierUndelivery {
	t.Helper()
	select {
	case got := <-r.undelivered:
		return got
	default:
	}
	t.Fatal("Undelivered was not called")
	return carrierUndelivery{}
}

// clientOfPrompt returns the client the engine_prompt event of promptID in history carries, and whether history holds
// that prompt.
func clientOfPrompt(t *testing.T, history store.EngineHistory, promptID string) (string, bool) {
	t.Helper()
	for _, event := range history.Events {
		if event.Kind != store.EventEnginePrompt {
			continue
		}
		var prompt struct {
			PromptID string `json:"promptId"`
			Client   string `json:"client"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &prompt); err != nil {
			t.Fatalf("decode prompt payload %q: %v", event.Payload, err)
		}
		if prompt.PromptID == promptID {
			return prompt.Client, true
		}
	}
	return "", false
}

// paneSendClient returns the client of the pane send of the client message message to the pane %1 of carrierPaneHost.
func paneSendClient(t *testing.T, rig *carrierRig, message string) string {
	t.Helper()
	sends, err := store.NewReader(rig.path).PaneSends(t.Context(), carrierPaneHost, carrierPane, 0, 1<<40)
	if err != nil {
		t.Fatalf("PaneSends: %v", err)
	}
	for _, send := range sends {
		if send.Message == message {
			return send.Client
		}
	}
	t.Fatalf("no pane send of message %s", message)
	return ""
}

// promptStates returns the state of each prompt of session id in the store, by its prompt id.
func (r *carrierRig) promptStates(t *testing.T, id string) map[string]string {
	t.Helper()
	states, err := r.st.PromptStates(t.Context(), id)
	if err != nil {
		t.Fatalf("PromptStates of %s: %v", id, err)
	}
	out := make(map[string]string, len(states))
	for _, state := range states {
		out[state.PromptID] = state.State
	}
	return out
}

// waitPromptState waits until prompt promptID of session id is in state, as the store records it.
func (r *carrierRig) waitPromptState(t *testing.T, id, promptID, state string) {
	t.Helper()
	waitUntil(t, engineOf(r.manager), "prompt "+promptID+" recorded "+state, func() bool {
		return r.promptStates(t, id)[promptID] == state
	})
}

// Message builders. Each takes the message's id and its device sequence number.

func sayMessage(id string, seq int64, session, text string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_Say{
		Say: &orreryv1.SayRequest{Id: session, Text: text},
	}}
}

func answerMessage(id string, seq int64, session, requestID, answer string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_Answer{
		Answer: &orreryv1.AnswerRequest{Id: session, RequestId: requestID, Answer: answer},
	}}
}

func sendTextMessage(id string, seq int64, host, text string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_SendText{
		SendText: &orreryv1.SendTextRequest{Pane: carrierPane, Text: text, Host: host},
	}}
}

func sendKeysMessage(id string, seq int64, host string, keys []string, question string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_SendKeys{
		SendKeys: &orreryv1.SendKeysRequest{
			Pane: carrierPane, Keys: keys, ExpectQuestion: proto.String(question), Host: host,
		},
	}}
}

func epicAnswerMessage(id string, seq int64, epic, decision, question, choice, text string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_EpicAnswer{
		EpicAnswer: &orreryv1.EpicsAnswerRequest{
			EpicId: epic, Id: decision, Question: question, Choice: choice, Text: text,
		},
	}}
}

func designAnswerMessage(id string, seq int64, design string, question int64, answer string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_DesignAnswer{
		DesignAnswer: &orreryv1.DesignsAnswerRequest{
			Design:   design,
			Question: question,
			Answer:   answer,
			Place:    "phone",
		},
	}}
}

func designSayMessage(id string, seq int64, design string, question int64, words string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_DesignSay{
		DesignSay: &orreryv1.DesignsSayRequest{Design: design, Question: question, Words: words, Place: "phone"},
	}}
}

func contractAnswerMessage(
	id string,
	seq int64,
	contract, decision, answer string,
	accept bool,
) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: id, DeviceSeq: seq, Body: &orreryv1.ClientMessage_ContractAnswer{
		ContractAnswer: &orreryv1.ContractsAnswerRequest{
			Id:       contract,
			Decision: decision,
			Answer:   answer,
			Accept:   accept,
		},
	}}
}

// wantReceipt fails the test unless receipt is in state with the code and reason, and is queued as queued says.
func wantReceipt(
	t *testing.T, what string, receipt *orreryv1.MessageReceipt,
	state orreryv1.ReceiptState, code, reason string, queued bool,
) {
	t.Helper()
	if receipt.GetState() != state || receipt.GetCode() != code || receipt.GetReason() != reason ||
		receipt.GetQueued() != queued {
		t.Fatalf("%s: receipt = state %v code %q reason %q queued %v, want state %v code %q reason %q queued %v",
			what, receipt.GetState(), receipt.GetCode(), receipt.GetReason(), receipt.GetQueued(),
			state, code, reason, queued)
	}
}

// refusal returns the Connect error a fake returns for a refused call: code with message.
func refusal(code connect.Code, message string) error {
	return connect.NewError(code, errors.New(message))
}

// TestReceiptMeaningPerKind checks that each of the eight kinds of client message answers its receipt at the point its
// call applies it: a session's say at the holder's write, an answer, an epic, a design or a contract at the call's
// return, and a pane message or its keys at the host's Result. A refusal is failed with the code and the reason the call
// gives, and a pane message's refusal is also the Keeper's undelivered notice.
func TestReceiptMeaningPerKind(t *testing.T) {
	t.Parallel()

	t.Run("say", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		session, err := rig.manager.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "first"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(rig.manager), rig.path, session, "the first reply", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
		rig.openTake(t, testHostName)

		rig.send(t, carrierPhone, sayMessage("say-ok", rig.nextSeq(), session, "second"))
		wantReceipt(t, "say written to claude", rig.settled(t, "say-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		// The prompt carries the client of the Android device that sent it.
		history := waitHistory(t, engineOf(rig.manager), rig.path, session, "the prompt of say-ok",
			func(h store.EngineHistory) bool {
				_, ok := clientOfPrompt(t, h, "say-ok")
				return ok
			})
		if got, _ := clientOfPrompt(t, history, "say-ok"); got != clientAndroid {
			t.Fatalf("client of prompt say-ok = %q, want %q", got, clientAndroid)
		}

		rig.send(t, carrierPhone, sayMessage("say-refused", rig.nextSeq(), "no-such-session", "hello"))
		wantReceipt(t, "say to an unknown session", rig.settled(t, "say-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "not_found",
			"say to session no-such-session: no such session: engine session no-such-session: no engine session", false)
	})

	t.Run("answer", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		session, err := rig.manager.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "ASK"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		history := waitHistory(t, engineOf(rig.manager), rig.path, session, "the open question",
			func(h store.EngineHistory) bool { return h.State == string(protocol.StateWaiting) })
		requestID := requestIDOf(t, history)
		rig.openTake(t, testHostName)

		rig.send(t, carrierPhone, answerMessage("answer-ok", rig.nextSeq(), session, requestID, "red"))
		wantReceipt(t, "answer to the open question", rig.settled(t, "answer-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)

		// The question is answered, so the same request id is no longer open.
		rig.send(t, carrierPhone, answerMessage("answer-refused", rig.nextSeq(), session, requestID, "red"))
		wantReceipt(t, "answer to a closed question", rig.settled(t, "answer-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "not_found",
			"answer session "+session+": session: no open request with that id", false)
	})

	t.Run("change_answer", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		rig.openTake(t, testHostName)

		// An empty decision id is the message's id.
		rig.send(t, carrierPhone, epicAnswerMessage("epic-ok", rig.nextSeq(), "epic-1", "", "Q1", "yes", "go"))
		wantReceipt(t, "answer to an epic question", rig.settled(t, "epic-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		if got := rig.epics.lastCall(); got.id != "epic-ok" || got.question != 1 || got.choice != "yes" {
			t.Fatalf("AnswerQuestionWaiting got %+v, want decision epic-ok on question 1 with choice yes", got)
		}

		rig.epics.setErr(store.ErrQuestionClosed)
		rig.send(t, carrierPhone, epicAnswerMessage("epic-refused", rig.nextSeq(), "epic-1", "", "Q1", "yes", "go"))
		wantReceipt(t, "answer to a closed epic question", rig.settled(t, "epic-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "failed_precondition", "question: Q1 is closed", false)
	})

	t.Run("design_answer", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		rig.openTake(t, testHostName)

		rig.send(t, carrierPhone, designAnswerMessage("design-ok", rig.nextSeq(), "d1", 3, "use the cache"))
		wantReceipt(t, "answer to a design question", rig.settled(t, "design-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		if got := rig.stage.answered(); len(got) != 1 || got[0].GetDesign() != "d1" || got[0].GetQuestion() != 3 ||
			got[0].GetMaker().GetKind() != store.StageMakerOwnerServe {
			t.Fatalf("Stage Answer got %v, want design d1 question 3 made by the owner through serve", got)
		}

		rig.stage.setErr(refusal(connect.CodeFailedPrecondition, "question 3 of design d1 is not open"))
		rig.send(t, carrierPhone, designAnswerMessage("design-refused", rig.nextSeq(), "d1", 3, "again"))
		wantReceipt(t, "answer to a closed design question", rig.settled(t, "design-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "failed_precondition",
			"question 3 of design d1 is not open", false)
	})

	t.Run("contract_answer", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		rig.openTake(t, testHostName)

		rig.send(t, carrierPhone, contractAnswerMessage("contract-ok", rig.nextSeq(), "c1", "dec-1", "", true))
		wantReceipt(t, "answer to a contract decision", rig.settled(t, "contract-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		if got := rig.stage.decided(); len(got) != 1 || got[0].GetContract() != "c1" || !got[0].GetAccept() ||
			got[0].GetMaker().GetKind() != store.StageMakerOwnerServe {
			t.Fatalf("Stage AnswerDecision got %v, want the accepted decision of contract c1 by the owner", got)
		}

		rig.stage.setErr(refusal(connect.CodeFailedPrecondition, "state: not proposed"))
		rig.send(
			t,
			carrierPhone,
			contractAnswerMessage("contract-refused", rig.nextSeq(), "c1", "dec-1", "words", false),
		)
		wantReceipt(t, "answer to a contract not proposed", rig.settled(t, "contract-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "failed_precondition", "state: not proposed", false)
	})

	t.Run("design_say", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		rig.openTake(t, testHostName)

		rig.send(t, carrierPhone, designSayMessage("design-say-ok", rig.nextSeq(), "d1", 3, "think about it"))
		wantReceipt(t, "words said in a design question", rig.settled(t, "design-say-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		if got := rig.stage.said(); len(got) != 1 || got[0].GetWords() != "think about it" ||
			got[0].GetPlace() != "phone" {
			t.Fatalf("Stage Say got %v, want the words of design d1 question 3", got)
		}

		rig.stage.setErr(refusal(connect.CodeNotFound, "design d1 not found"))
		rig.send(t, carrierPhone, designSayMessage("design-say-refused", rig.nextSeq(), "d1", 3, "again"))
		wantReceipt(t, "words said in a design that is gone", rig.settled(t, "design-say-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "not_found", "design d1 not found", false)
	})

	t.Run("send_text", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		works := rig.openTake(t, carrierPaneHost)

		receipt := rig.send(t, carrierLaptop, sendTextMessage("text-ok", rig.nextSeq(), carrierPaneHost, "hello"))
		wantReceipt(t, "text sent to a host with a stream", receipt,
			orreryv1.ReceiptState_RECEIPT_STATE_SENT, "", "", false)
		work := takeWork(t, works)
		if work.GetSendText().GetText() != "hello" {
			t.Fatalf("Take sent %v, want the text hello", work)
		}
		rig.reportResult(t, &fleetv1.Result{Id: work.GetId(), Ok: true})
		wantReceipt(t, "text typed in the pane", rig.settled(t, "text-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		// The pane send carries the client of the web device that sent it.
		if got := paneSendClient(t, rig, "text-ok"); got != clientWeb {
			t.Fatalf("client of the pane send of text-ok = %q, want %q", got, clientWeb)
		}

		rig.send(t, carrierLaptop, sendTextMessage("text-refused", rig.nextSeq(), carrierPaneHost, "again"))
		work = takeWork(t, works)
		rig.reportResult(t, &fleetv1.Result{
			Id: work.GetId(), ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, Detail: "pane %1 is gone",
		})
		wantReceipt(t, "text to a pane that is gone", rig.settled(t, "text-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "not_found", "pane %1 is gone", false)
		if got := rig.undeliveredOf(t); got.host != carrierPaneHost || got.work.GetId() != work.GetId() {
			t.Fatalf("Undelivered got host %s work %v, want host %s work %s",
				got.host, got.work, carrierPaneHost, work.GetId())
		}
	})

	t.Run("send_keys", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		works := rig.openTake(t, carrierPaneHost)
		keys := []string{"y", "Enter"}

		rig.send(t, carrierPhone, sendKeysMessage("keys-ok", rig.nextSeq(), carrierPaneHost, keys, "Proceed?"))
		work := takeWork(t, works)
		if got := work.GetSendKeys().GetExpectQuestion(); got != "Proceed?" {
			t.Fatalf("Take sent keys expecting %q, want Proceed?", got)
		}
		rig.reportResult(t, &fleetv1.Result{Id: work.GetId(), Ok: true})
		wantReceipt(t, "keys typed in the pane", rig.settled(t, "keys-ok"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)

		// The question is gone, so the host refuses the keys, and the pane is not sent them.
		rig.send(
			t,
			carrierPhone,
			sendKeysMessage("keys-refused", rig.nextSeq(), carrierPaneHost, keys, "Proceed?"),
		)
		work = takeWork(t, works)
		rig.reportResult(t, &fleetv1.Result{
			Id:         work.GetId(),
			ResultCode: fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN,
			Detail:     "question not open",
		})
		wantReceipt(t, "keys to a pane whose question is gone", rig.settled(t, "keys-refused"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "unknown", "question not open", false)
	})

	t.Run("queued_pane_without_stream", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)

		// No Take is open for the host, so the Work waits in its inbox and the receipt says so.
		receipt := rig.send(t, carrierPhone, sendTextMessage("queued-text", rig.nextSeq(), carrierPaneHost, "x"))
		wantReceipt(t, "text to a host with no stream", receipt,
			orreryv1.ReceiptState_RECEIPT_STATE_SENT, "", "", true)
	})

	t.Run("pane_refused_before_queueing", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)

		rig.send(t, carrierPhone, sendTextMessage("no-host", rig.nextSeq(), "", "x"))
		wantReceipt(t, "text that names no host", rig.settled(t, "no-host"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "invalid_argument", "pane call names no host", false)

		rig.send(t, carrierPhone, sendKeysMessage("unlisted", rig.nextSeq(), "nowhere", []string{"y"}, "Q?"))
		wantReceipt(t, "keys to a host the Keeper does not list", rig.settled(t, "unlisted"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "not_found", "no agent for host nowhere", true)

		noKeeper := newCarrierRig(t, false)
		noKeeper.send(t, carrierPhone, sendTextMessage("no-keeper", noKeeper.nextSeq(), carrierPaneHost, "x"))
		wantReceipt(t, "text with no Keeper", noKeeper.settled(t, "no-keeper"),
			orreryv1.ReceiptState_RECEIPT_STATE_FAILED, "unavailable", keeperUnavailableMessage, true)
	})

	t.Run("session_message_while_it_waits_for_a_turn", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		// A HANG turn holds the session's turn open, so every message the owner sends after it waits for a turn.
		session, err := rig.manager.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "HANG"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(rig.manager), rig.path, session, "the hanging reply", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake hanging 1")
		})

		// With no Take open for the session's host, the message is queued.
		rig.send(t, carrierPhone, sayMessage("say-no-stream", rig.nextSeq(), session, "no stream"))
		wantReceipt(t, "say to a session whose host has no stream", rig.settled(t, "say-no-stream"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", true)
		rig.waitPromptState(t, session, "say-no-stream", store.PromptQueued)

		rig.openTake(t, testHostName)
		rig.send(t, carrierPhone, sayMessage("say-waiting", rig.nextSeq(), session, "waits for the turn"))
		wantReceipt(t, "say waiting for a turn", rig.settled(t, "say-waiting"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		rig.waitPromptState(t, session, "say-waiting", store.PromptQueued)

		// Withdrawn from the queue, it is still delivered, and the queued set tells it is canceled.
		if _, err := rig.manager.Withdraw(t.Context(), session, "say-waiting"); err != nil {
			t.Fatalf("Withdraw: %v", err)
		}
		rig.waitPromptState(t, session, "say-waiting", store.PromptCancelled)
		if got, err := rig.sender.Receipt(t.Context(), "say-waiting"); err != nil ||
			got.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
			t.Fatalf("receipt after the withdrawal = %v, %v, want delivered", got, err)
		}

		// Discarded when the session stops before claude starts it, it is still delivered, and the queued set tells it
		// is discarded.
		rig.send(t, carrierPhone, sayMessage("say-discarded", rig.nextSeq(), session, "discarded"))
		wantReceipt(t, "say that stops in the queue", rig.settled(t, "say-discarded"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		rig.waitPromptState(t, session, "say-discarded", store.PromptQueued)
		if err := rig.manager.Stop(t.Context(), session); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		rig.waitPromptState(t, session, "say-discarded", store.PromptDiscarded)
		if got, err := rig.sender.Receipt(t.Context(), "say-discarded"); err != nil ||
			got.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
			t.Fatalf("receipt after the discard = %v, %v, want delivered", got, err)
		}
	})
}

// TestSendFailedKeepsText checks that a refused message keeps its text: the body the store holds for a failed message
// still reads as the message the device sent.
func TestSendFailedKeepsText(t *testing.T) {
	t.Parallel()

	t.Run("pane", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		works := rig.openTake(t, carrierPaneHost)
		rig.send(t, carrierPhone, sendTextMessage("kept-text", rig.nextSeq(), carrierPaneHost, "text kept"))
		work := takeWork(t, works)
		rig.reportResult(t, &fleetv1.Result{
			Id: work.GetId(), ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, Detail: "pane %1 is gone",
		})
		if got := rig.settled(t, "kept-text"); got.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED {
			t.Fatalf("receipt = %v, want failed", got)
		}
		assertStoredText(t, rig, "kept-text", "text kept")
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		rig.send(t, carrierPhone, sayMessage("kept-say", rig.nextSeq(), "no-such-session", "say kept"))
		if got := rig.settled(t, "kept-say"); got.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED {
			t.Fatalf("receipt = %v, want failed", got)
		}
		assertStoredText(t, rig, "kept-say", "say kept")
	})
}

// assertStoredText fails the test unless the stored body of the message id reads as a message whose text is text.
func assertStoredText(t *testing.T, rig *carrierRig, id, text string) {
	t.Helper()
	stored, err := rig.st.ClientMessage(t.Context(), id)
	if err != nil {
		t.Fatalf("ClientMessage %s: %v", id, err)
	}
	var msg orreryv1.ClientMessage
	if err := proto.Unmarshal(stored.Body, &msg); err != nil {
		t.Fatalf("decode the stored body of %s: %v", id, err)
	}
	got := msg.GetSendText().GetText() + msg.GetSay().GetText()
	if got != text {
		t.Fatalf("stored text of %s = %q, want %q", id, got, text)
	}
}
