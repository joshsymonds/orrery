package planner

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// threadDesign is the design the question thread tests answer on, made in contractEventConversation, which has a
// sessions row, so its working conversation is that session.
const threadDesign = "thread-design"

// TestQuestionThreadAsksBackSaidLineTellsConversationHowToAnswer checks that a line the owner said in an open
// question's thread is sent once to the design's working conversation, with the body that tells the conversation the
// question is still open, that design_reply replies without settling it, and that design_answer settles it as
// owner_conversation quoting the words, with the line's seq.
func TestQuestionThreadAsksBackSaidLineTellsConversationHowToAnswer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	addCallerEngine(t, s, contractEventConversation, store.KindEngine)
	if err := s.CreateDesign(ctx, store.Design{
		ID: threadDesign, Title: "Thread design", Conversation: contractEventConversation,
		Created: time.Unix(contractEventAt, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	if err := s.AppendDesignLog(ctx, store.DesignLogLine{
		Design: threadDesign, At: contractEventAt + 200, Maker: store.LogMakerOwner, What: "said",
		IDs: []string{"Q2"}, Words: "Keep the scout, but not at this cost.",
	}); err != nil {
		t.Fatalf("AppendDesignLog said: %v", err)
	}

	deliver := &fakeCallerDeliver{}
	pass := callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t)))
	passEpics(ctx, t, pass)
	want := []enginehost.DeliverRequest{
		{
			ID: contractEventConversation, PromptID: "design:thread-design:1",
			Text: `<orrery-event kind="design" id="design:thread-design:1" design="thread-design">
Design thread-design: the owner said, ids Q2.
words: Keep the scout, but not at this cost.
Q2 is still open, and these are the owner's words in its thread.
Reply with design_reply, design thread-design and question 2, and your words; that does not settle it.
Or, when the words answer Q2, settle it with design_answer as owner_conversation, quoting them, with answer or accept, and with line 1.
</orrery-event>`,
		},
	}
	if !reflect.DeepEqual(deliver.delivered, want) {
		t.Fatalf("delivered = %+v, want %+v", deliver.delivered, want)
	}

	passEpics(ctx, t, pass)
	if !reflect.DeepEqual(deliver.delivered, want) {
		t.Fatalf("delivered after a later pass = %+v, want %+v", deliver.delivered, want)
	}
}
