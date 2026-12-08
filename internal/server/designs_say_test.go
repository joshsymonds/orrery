package server_test

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/store"
)

// sayTime is the unix second the Say tests start their clock at. The owner's words and the conversation's reply the
// tests give are sayWords, sayReply and sayAgain.
const (
	sayTime  int64 = 1_700_000_400
	sayWords       = "Keep it, but ask me about the cost first."
	sayReply       = "I will ask about the cost before the scout runs."
	sayAgain       = "Ask after the scout reports."
)

// sayClock is the clock the Say tests' stage service stamps its records with. A test sets its unix second between
// calls, and the stage service reads it on the engine's goroutine, so the second is held atomically.
type sayClock struct {
	unix atomic.Int64
}

// set sets the unix second the clock reads.
func (c *sayClock) set(unix int64) {
	c.unix.Store(unix)
}

// now returns the time the clock reads.
func (c *sayClock) now() time.Time {
	return time.Unix(c.unix.Load(), 0)
}

// serveSayStageEngine serves orreryd's Stage service over st on a loopback listener until the test ends, stamping its
// records with clock. It returns a generated Stage client for the listener.
func serveSayStageEngine(t *testing.T, st *store.Store, clock *sayClock) enginev1connect.StageClient {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stages := stage.NewService(stage.Config{Store: st, Now: clock.now})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Stage: stages}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})
	return enginev1connect.NewStageClient(http.DefaultClient, "http://"+ln.Addr().String())
}

func TestStageQuestionThreadAsksBackServeGetServesThreadInOrder(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignQuestion(t, st)
	seedContractSession(t, st, designSession)
	clock := &sayClock{}
	stages := serveSayStageEngine(t, st, clock)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), stages))

	clock.set(sayTime)
	if _, err := stages.Say(t.Context(), connect.NewRequest(&enginev1.StageSayRequest{
		Design: designAnswerDesign, Question: 1, Words: sayWords,
	})); err != nil {
		t.Fatalf("first Say: %v", err)
	}
	clock.set(sayTime + 60)
	reply := connect.NewRequest(&enginev1.StageReplyRequest{
		Design: designAnswerDesign, Question: 1, Words: sayReply,
	})
	reply.Header().Set(protocol.HeaderSession, designSession)
	if _, err := stages.Reply(t.Context(), reply); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	clock.set(sayTime + 120)
	if _, err := stages.Say(t.Context(), connect.NewRequest(&enginev1.StageSayRequest{
		Design: designAnswerDesign, Question: 1, Words: sayAgain,
	})); err != nil {
		t.Fatalf("second Say: %v", err)
	}

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designAnswerDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.DesignLogLine{
		{
			Seq: 1, Time: sayTime, Maker: &orreryv1.RecordMaker{Kind: store.LogMakerOwner}, What: "said",
			Ids: []string{"Q1"}, Words: sayWords,
		},
		{
			Seq: 2, Time: sayTime + 60, Maker: &orreryv1.RecordMaker{Kind: store.LogMakerConversation},
			Session: designSession, What: "replied", Ids: []string{"Q1"}, Words: sayReply,
		},
		{
			Seq: 3, Time: sayTime + 120, Maker: &orreryv1.RecordMaker{Kind: store.LogMakerOwner}, What: "said",
			Ids: []string{"Q1"}, Words: sayAgain,
		},
	}
	if !proto.Equal(&orreryv1.DesignsGetResponse{Log: get.Msg.GetLog()}, &orreryv1.DesignsGetResponse{Log: want}) {
		t.Fatalf("Get log = %v, want the thread in order %v", get.Msg.GetLog(), want)
	}
}
