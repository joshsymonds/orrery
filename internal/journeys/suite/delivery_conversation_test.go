package suite

import (
	"context"
	"errors"
	"maps"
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
	valid := append(make([]*v1.ConversationItem, 0, 25), []*v1.ConversationItem{
		{Kind: "prompt", Text: director.Prompt},
		{Kind: "reply", Text: "Review the proposed agreement and plan."},
		{Kind: "reply", Text: "I will wait for delivery."},
		{Kind: "reply", Text: "The private publication is complete."},
		{Kind: "reply", Text: "The released greeting is verified."},
		{Kind: "reply", Text: "The greeting prints hello in the published version."},
	}...)
	for _, event := range []string{"action", "release", "tell", "design", "design", "design", "design", "design", "design", "design"} {
		valid = append(
			valid,
			&v1.ConversationItem{Kind: "prompt", Text: `<orrery-event kind="` + event + `" id="test">`},
		)
	}
	for range 6 {
		valid = append(valid, &v1.ConversationItem{Kind: "reply"})
	}
	if !ownerTranscript(valid) {
		t.Fatal("rejected the delivery conversation")
	}
	if ownerTranscript(slices.Delete(slices.Clone(valid), 5, 6)) {
		t.Fatal("accepted missing fulfillment")
	}
	for _, item := range []*v1.ConversationItem{
		valid[2],
		{Kind: "reply", Text: "not released"},
		{Kind: "prompt", Text: "<orrery-event kind=\"step_end\" id=\"step:abc\">verdict</orrery-event>"},
	} {
		if ownerTranscript(append(valid, item)) {
			t.Errorf("accepted unexpected %s", item.Kind)
		}
	}
}

func ownerTranscript(items []*v1.ConversationItem) bool {
	var replies []string
	seen, empty := 0, 0
	notices := map[string]int{}
	for _, it := range items {
		switch it.GetKind() {
		case "prompt":
			text := it.GetText()
			if text == director.Prompt {
				seen++
			} else {
				value, ok := strings.CutPrefix(text, `<orrery-event kind="`)
				kind, _, closed := strings.Cut(value, `"`)
				if !ok || !closed {
					return false
				}
				notices[kind]++
			}
		case "reply":
			if it.GetText() == "" {
				empty++
				continue
			}
			replies = append(replies, it.GetText())
		}
	}
	want := []string{
		"Review the proposed agreement and plan.",
		"I will wait for delivery.",
		"The private publication is complete.",
		"The released greeting is verified.",
		"The greeting prints hello in the published version.",
	}
	// The release notification and the composition request are produced
	// independently. Both must arrive before the fulfillment notice.
	if len(replies) == len(want) && replies[2] == want[3] {
		replies[2], replies[3] = replies[3], replies[2]
	}
	return seen == 1 && empty == 6 && slices.Equal(replies, want) &&
		maps.Equal(notices, map[string]int{"action": 1, "release": 1, "tell": 1, "design": 7})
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

func deliveryConversation(events []journeys.Event) bool {
	var items []*v1.ConversationItem
	for _, e := range events {
		if e.Source == "owner" && e.Name == "conversation-item" {
			item := new(v1.ConversationItem)
			if proto.Unmarshal(e.Data, item) != nil {
				return false
			}
			items = append(items, item)
		}
	}
	return ownerTranscript(items)
}
