package stage

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// threadWords are the owner's words in a question's thread, and threadReply is the conversation's reply to them.
const (
	threadWords = "Keep it, but ask me about the cost first."
	threadReply = "I will ask about the cost before the scout runs."
)

// sayInThread says the request msg in a question's thread through the service of fx, with no caller headers, as serve
// does. It returns the line Say replies with, or the error it returns.
func sayInThread(t *testing.T, fx stageResearchFixture, msg *v1.StageSayRequest) (*v1.StageLogLine, error) {
	t.Helper()
	reply, err := fx.service.Say(t.Context(), connect.NewRequest(msg))
	if err != nil {
		return nil, err
	}
	return reply.Msg.GetLine(), nil
}

// replyInThread replies the request msg in a question's thread through the service of fx, from the session header
// session, or from no session when session is "". It returns the line Reply replies with, or the error it returns.
func replyInThread(
	t *testing.T, fx stageResearchFixture, session string, msg *v1.StageReplyRequest,
) (*v1.StageLogLine, error) {
	t.Helper()
	req := connect.NewRequest(msg)
	if session != "" {
		req.Header().Set(protocol.HeaderSession, session)
	}
	reply, err := fx.service.Reply(t.Context(), req)
	if err != nil {
		return nil, err
	}
	return reply.Msg.GetLine(), nil
}

func TestStageQuestionThreadAsksBackSayStoresOwnerLineAndLeavesQuestionOpen(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	askQuestion(t, fx)
	// The question's asked line is seq 1, so the owner's line is seq 2.
	got, err := sayInThread(t, fx, &v1.StageSayRequest{
		Design: stageDesign, Question: 1, Words: threadWords, Place: store.PlacePhone,
	})
	if err != nil {
		t.Fatalf("Say: %v", err)
	}
	want := &v1.StageLogLine{
		Seq: 2, At: stageResearchNow().Unix(), Maker: &v1.StageMaker{Kind: store.LogMakerOwner}, What: "said",
		Ids: []string{"Q1"}, Words: threadWords, Place: store.PlacePhone,
	}
	if !proto.Equal(got, want) {
		t.Fatalf("Say line = %v, want %v", got, want)
	}

	if stored := storedQuestions(t, fx); len(stored) != 1 || !stored[0].Answered.IsZero() {
		t.Fatalf("stored questions = %+v, want the question still open", stored)
	}
	lines := storedLog(t, fx)
	if len(lines) != 2 || lines[1].What != "said" || lines[1].Maker != store.LogMakerOwner ||
		lines[1].Session != "" || lines[1].Words != threadWords || lines[1].Place != store.PlacePhone {
		t.Fatalf("stored log = %+v, want the owner's said line after the asked line", lines)
	}
}

func TestStageQuestionThreadAsksBackSayRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		settle bool
		mutate func(*v1.StageSayRequest)
		code   connect.Code
		text   string
	}{
		{
			name:   "blank words",
			mutate: func(req *v1.StageSayRequest) { req.Words = " " },
			code:   connect.CodeInvalidArgument,
			text:   "words",
		},
		{
			name:   "place not design, contract or phone",
			mutate: func(req *v1.StageSayRequest) { req.Place = "email" },
			code:   connect.CodeInvalidArgument,
			text:   "place",
		},
		{
			name:   "unknown design",
			mutate: func(req *v1.StageSayRequest) { req.Design = "no-such-design" },
			code:   connect.CodeNotFound,
		},
		{
			name:   "unknown question",
			mutate: func(req *v1.StageSayRequest) { req.Question = 9 },
			code:   connect.CodeNotFound,
		},
		{
			name:   "settled question",
			settle: true,
			mutate: func(*v1.StageSayRequest) {},
			code:   connect.CodeFailedPrecondition,
			text:   "Q1 is settled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newStageResearchFixture(t)
			askQuestion(t, fx)
			if tc.settle {
				if _, err := answer(t, fx, "", &v1.StageAnswerRequest{
					Question: 1, Answer: questionRecommendation, Maker: ownerServe(),
				}); err != nil {
					t.Fatalf("Answer: %v", err)
				}
			}
			before := len(storedLog(t, fx))
			req := &v1.StageSayRequest{Design: stageDesign, Question: 1, Words: threadWords}
			tc.mutate(req)
			_, err := sayInThread(t, fx, req)
			if code := connect.CodeOf(err); code != tc.code {
				t.Fatalf("Say code = %v, want %v (err %v)", code, tc.code, err)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("Say error = %v, want it to say %q", err, tc.text)
			}
			if after := len(storedLog(t, fx)); after != before {
				t.Fatalf("log has %d lines after a refused Say, want %d", after, before)
			}
		})
	}
}

func TestStageQuestionThreadAsksBackReplyStoresConversationLineAndLeavesQuestionOpen(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedQuestionSession(t, fx)
	askQuestion(t, fx)
	got, err := replyInThread(t, fx, questionSession, &v1.StageReplyRequest{
		Design: stageDesign, Question: 1, Words: threadReply,
	})
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}
	want := &v1.StageLogLine{
		Seq: 2, At: stageResearchNow().Unix(), Maker: &v1.StageMaker{Kind: store.LogMakerConversation},
		Session: questionSession, What: "replied", Ids: []string{"Q1"}, Words: threadReply,
	}
	if !proto.Equal(got, want) {
		t.Fatalf("Reply line = %v, want %v", got, want)
	}
	if stored := storedQuestions(t, fx); len(stored) != 1 || !stored[0].Answered.IsZero() {
		t.Fatalf("stored questions = %+v, want the question still open", stored)
	}
}

func TestStageQuestionThreadAsksBackReplyRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		session string
		settle  bool
		words   string
		code    connect.Code
		text    string
	}{
		{name: "no session", words: threadReply, code: connect.CodePermissionDenied, text: "design_reply"},
		{
			name: "blank words", session: questionSession, words: " ",
			code: connect.CodeInvalidArgument, text: "words",
		},
		{
			name: "settled question", session: questionSession, settle: true, words: threadReply,
			code: connect.CodeFailedPrecondition, text: "Q1 is settled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newStageResearchFixture(t)
			seedQuestionSession(t, fx)
			askQuestion(t, fx)
			if tc.settle {
				if _, err := answer(t, fx, "", &v1.StageAnswerRequest{
					Question: 1, Answer: questionRecommendation, Maker: ownerServe(),
				}); err != nil {
					t.Fatalf("Answer: %v", err)
				}
			}
			before := len(storedLog(t, fx))
			_, err := replyInThread(t, fx, tc.session, &v1.StageReplyRequest{
				Design: stageDesign, Question: 1, Words: tc.words,
			})
			if code := connect.CodeOf(err); code != tc.code {
				t.Fatalf("Reply code = %v, want %v (err %v)", code, tc.code, err)
			}
			if !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("Reply error = %v, want it to say %q", err, tc.text)
			}
			if after := len(storedLog(t, fx)); after != before {
				t.Fatalf("log has %d lines after a refused Reply, want %d", after, before)
			}
		})
	}
}

func TestStageQuestionThreadAsksBackAnswerSettlesFromSaidLine(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedQuestionSession(t, fx)
	askQuestion(t, fx)
	said, err := sayInThread(t, fx, &v1.StageSayRequest{Design: stageDesign, Question: 1, Words: threadWords})
	if err != nil {
		t.Fatalf("Say: %v", err)
	}

	got, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
		Question: 1, Answer: questionRecommendation, Line: said.GetSeq(),
		Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: threadWords},
	})
	if err != nil {
		t.Fatalf("Answer from the said line: %v", err)
	}
	if got.GetAnswer() != questionRecommendation || got.GetMaker().GetQuote() != threadWords {
		t.Fatalf("Answer = %v, want the recommendation settled with the owner's words as quote", got)
	}
	stored := storedQuestions(t, fx)
	if len(stored) != 1 || stored[0].Answer != questionRecommendation || stored[0].Answered.IsZero() {
		t.Fatalf("stored questions = %+v, want the question settled", stored)
	}
}

func TestStageQuestionThreadAsksBackAnswerRefusesLineThatIsNotSaidOfQuestion(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedQuestionSession(t, fx)
	askQuestion(t, fx) // seq 1: asked Q1
	askQuestion(t, fx) // seq 2: asked Q2
	if _, err := sayInThread(t, fx, &v1.StageSayRequest{
		Design: stageDesign, Question: 2, Words: threadWords,
	}); err != nil { // seq 3: said Q2
		t.Fatalf("Say on Q2: %v", err)
	}
	if _, err := replyInThread(t, fx, questionSession, &v1.StageReplyRequest{
		Design: stageDesign, Question: 1, Words: threadReply,
	}); err != nil { // seq 4: replied Q1
		t.Fatalf("Reply on Q1: %v", err)
	}

	cases := []struct {
		name string
		line int64
	}{
		{name: "said line of another question", line: 3},
		{name: "reply to the question", line: 4},
		{name: "asked line of the question", line: 1},
		{name: "no such line", line: 9},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
				Question: 1, Answer: questionRecommendation, Line: tc.line,
				Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: threadWords},
			})
			if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
				t.Fatalf("Answer code = %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
			}
			if !strings.Contains(err.Error(), "said line") {
				t.Fatalf("Answer error = %v, want it to name the said line", err)
			}
			if stored := storedQuestions(t, fx); len(stored) != 2 || !stored[0].Answered.IsZero() {
				t.Fatalf("stored questions = %+v, want Q1 still open after the refusal", stored)
			}
		})
	}
}
