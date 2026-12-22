package suite

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/journeys"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

func TestOwnerDeliveryTranscript(t *testing.T) {
	t.Parallel()
	valid := []*v1.ConversationItem{
		{Kind: "prompt", Text: director.Prompt},
		{Kind: "reply", Text: "Review the proposed agreement and plan."},
		{
			Kind: "prompt",
			Text: `<orrery-event kind="design" id="test">verify the combined delivered result.</orrery-event>`,
		},
		{Kind: "reply", Text: "The released greeting is verified."},
	}
	if !ownerTranscript(valid) {
		t.Fatal("rejected the delivery conversation")
	}
	for i := range valid {
		if ownerTranscript(slices.Delete(slices.Clone(valid), i, i+1)) {
			t.Errorf("accepted missing item %d", i)
		}
	}
	for _, item := range []*v1.ConversationItem{
		valid[2],
		{Kind: "reply", Text: "not released"},
		{Kind: "reply"},
		{Kind: "prompt", Text: `<orrery-event kind="step_end" id="step:abc">verdict</orrery-event>`},
	} {
		if ownerTranscript(append(slices.Clone(valid), item)) {
			t.Errorf("accepted unexpected %s", item.Kind)
		}
	}
}

func ownerTranscript(items []*v1.ConversationItem) bool {
	return promptedTranscript(items, director.Prompt)
}
func promptedTranscript(items []*v1.ConversationItem, prompt string) bool {
	var prompts, replies []string
	for _, it := range items {
		switch it.GetKind() {
		case "prompt":
			prompts = append(prompts, it.GetText())
		case "reply":
			replies = append(replies, it.GetText())
		}
	}
	return len(prompts) == 2 && prompts[0] == prompt &&
		strings.HasPrefix(prompts[1], `<orrery-event kind="design"`) && strings.Contains(prompts[1], combinedPrompt) &&
		slices.Equal(replies, []string{proposalReply, "The released greeting is verified."})
}

// The participant's success alone cannot show what arrived at the device.
func (rt *runtime) readTranscript(ctx context.Context, rec journeys.Recorder) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := rt.client.Sessions.WatchConversation(
		ctx,
		connect.NewRequest(&v1.SessionsWatchConversationRequest{Id: sessionID, Limit: partitionLimit}),
	)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	var items []*v1.ConversationItem
	for s.Receive() {
		msg := s.Msg()
		if msg.GetReset_() {
			items = nil
		}
		items = append(items, msg.GetItems()...)
		if msg.GetState().GetSession().GetState() != "done" {
			continue
		}
		for _, it := range items {
			body, encodeErr := proto.Marshal(it)
			if encodeErr != nil {
				return encodeErr
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "conversation-item", Data: body})
		}
		return nil
	}
	return errors.Join(s.Err(), errors.New("delivery conversation never settled"))
}

func ordinaryConversation(events []journeys.Event) bool {
	return conversationFor(events, director.Prompt)
}
func conversationFor(events []journeys.Event, prompt string) bool {
	return promptedTranscript(transcriptItems(events), prompt)
}

func transcriptItems(events []journeys.Event) []*v1.ConversationItem {
	var items []*v1.ConversationItem
	for _, e := range events {
		if e.Source == "owner" && e.Name == "conversation-item" {
			item := new(v1.ConversationItem)
			if proto.Unmarshal(e.Data, item) != nil {
				return nil
			}
			items = append(items, item)
		}
	}
	return items
}
