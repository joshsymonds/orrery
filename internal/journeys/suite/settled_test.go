package suite

import (
	"errors"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

type watchSequence struct {
	messages []*v1.SessionsWatchConversationResponse
	read     int
	err      error
}

func (s *watchSequence) Receive() bool                              { s.read++; return s.read <= len(s.messages) }
func (s *watchSequence) Msg() *v1.SessionsWatchConversationResponse { return s.messages[s.read-1] }
func (s *watchSequence) Err() error                                 { return s.err }

func TestPartitionWaitsForASettledWatch(t *testing.T) {
	t.Parallel()
	type delta = v1.SessionsWatchConversationResponse
	msg := func(state string, texts ...string) *delta {
		d := &delta{State: &v1.ConversationState{Session: &v1.HeadlessSession{State: state}}}
		for _, text := range texts {
			d.Items = append(d.Items, &v1.ConversationItem{Kind: "reply", Text: text})
		}
		return d
	}
	working := msg("working", "one", "two")
	done := msg("done", "recovered")
	reset := msg("done", "replacement")
	reset.Reset_ = true
	queued := msg("done", "one")
	queued.Queued = []*v1.QueuedMessage{{}}
	for _, tc := range []struct {
		name  string
		msgs  []*delta
		want  []string
		reads int
	}{
		{"in progress", []*delta{working, done}, []string{"one", "two", "recovered"}, 2},
		{"reset", []*delta{working, reset}, []string{"replacement"}, 2},
		{"already settled", []*delta{done, working}, []string{"recovered"}, 1},
		{"queued", []*delta{queued, done}, []string{"one", "recovered"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stream := &watchSequence{messages: tc.msgs}
			items, state, err := settledConversation(stream)
			texts := make([]string, 0, len(items))
			for _, item := range items {
				texts = append(texts, item.GetText())
			}
			if err != nil || state != "done" || stream.read != tc.reads || !slices.Equal(texts, tc.want) {
				t.Fatalf("after %d reads got %q %v %v", stream.read, state, texts, err)
			}
		})
	}
	for _, err := range []error{nil, errors.New("closed")} {
		stream := &watchSequence{messages: []*delta{working}, err: err}
		if _, _, got := settledConversation(stream); got == nil || err != nil && !errors.Is(got, err) {
			t.Errorf("watch ended while working with %v, got %v", err, got)
		}
	}
}
