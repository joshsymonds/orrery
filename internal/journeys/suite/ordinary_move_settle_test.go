package suite

import (
	"errors"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The handoff turn's end is not the end of the Director's work. Settle only
// when no turn runs, no prompt waits to start and no caller event is owed,
// so a notice delivered behind the handoff is recorded before teardown.
func TestDirectorSettlesAfterTheHandoff(t *testing.T) {
	t.Parallel()
	type delta = v1.SessionsWatchConversationResponse
	state := func(session string, pending ...string) *v1.ConversationState {
		s := &v1.ConversationState{Session: &v1.HeadlessSession{State: session}}
		for _, id := range pending {
			s.Pending = append(s.Pending, &v1.PendingEvent{Id: id, Kind: "release"})
		}
		return s
	}
	msg := func(s *v1.ConversationState, texts ...string) *delta {
		d := &delta{State: s}
		for _, text := range texts {
			d.Items = append(d.Items, &v1.ConversationItem{Kind: "prompt", Text: text})
		}
		return d
	}
	queued := func(d *delta, states ...string) *delta {
		for _, s := range states {
			d.Queued = append(d.Queued, &v1.QueuedMessage{PromptId: "owner", State: s})
		}
		return d
	}
	reset := msg(state("done"), "replacement")
	reset.Reset_ = true
	for _, tc := range []struct {
		name  string
		msgs  []*delta
		want  []string
		reads int
	}{
		{"settled", []*delta{msg(state("done"), "handoff"), msg(state("working"), "later")}, []string{"handoff"}, 1},
		{"turn recording", []*delta{msg(state("working"), "handoff"), msg(state("done"))}, []string{"handoff"}, 2},
		{
			"owed notice delivered",
			[]*delta{
				msg(state("done", "epic:x:phase:stopped"), "handoff"),
				msg(state("working"), "repeat"),
				msg(state("done")),
			},
			[]string{"handoff", "repeat"},
			3,
		},
		{
			"owner prompt waiting",
			[]*delta{queued(msg(state("done"), "handoff"), "queued"), msg(nil)},
			[]string{"handoff"},
			2,
		},
		{"discarded prompt", []*delta{queued(msg(state("done"), "handoff"), "discarded")}, []string{"handoff"}, 1},
		{"reset", []*delta{msg(state("working"), "stale"), reset}, []string{"replacement"}, 2},
		{"state kept", []*delta{msg(state("done", "epic:x:phase:stopped")), msg(nil, "handoff")}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stream := &watchSequence{messages: tc.msgs}
			items, err := directorSettled(stream)
			if tc.reads == 0 {
				if err == nil {
					t.Fatalf("settled while a caller event is owed: %v", items)
				}
				return
			}
			texts := make([]string, 0, len(items))
			for _, item := range items {
				texts = append(texts, item.GetText())
			}
			if err != nil || stream.read != tc.reads || !slices.Equal(texts, tc.want) {
				t.Fatalf("after %d reads got %v %v", stream.read, texts, err)
			}
		})
	}
	for _, s := range []string{"failed", "interrupted"} {
		if _, err := directorSettled(&watchSequence{messages: []*delta{msg(state(s), "handoff")}}); err == nil {
			t.Errorf("settled a %s Director", s)
		}
	}
	closed := errors.New("closed")
	_, err := directorSettled(&watchSequence{messages: []*delta{msg(state("working"))}, err: closed})
	if !errors.Is(err, closed) {
		t.Errorf("watch ended while working, got %v", err)
	}
}
