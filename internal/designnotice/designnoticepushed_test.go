package designnotice_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
)

// pushesSent returns the notification of each publish the relay was asked to send, in order.
func (f *notesFixture) pushesSent() []push.Notification {
	attempts := f.relay.Publishes()
	notes := make([]push.Notification, 0, len(attempts))
	for _, a := range attempts {
		notes = append(notes, a.Notification)
	}
	return notes
}

// clearsSent returns each clear the relay was asked to send, in order.
func (f *notesFixture) clearsSent() []push.Clear {
	attempts := f.relay.Clears()
	clears := make([]push.Clear, 0, len(attempts))
	for _, a := range attempts {
		clears = append(clears, a.Clear)
	}
	return clears
}

// heldQuestionSeq returns the seq of the open held question of the held epic notesHeld.
func (f *notesFixture) heldQuestionSeq(t *testing.T) int64 {
	t.Helper()
	held, err := f.store.HeldEpics(t.Context())
	if err != nil {
		t.Fatalf("HeldEpics: %v", err)
	}
	for _, epic := range held {
		if epic.ID == notesHeld {
			return epic.Question.Seq
		}
	}
	t.Fatalf("no held epic %s", notesHeld)
	return 0
}

// questionNote is the push of the question notesText, which the design asks first: Q1, under alert id.
func questionNote(id string) push.Notification {
	return push.Notification{
		ID: id, Time: notesStart, Host: notesHost, Project: notesTitle + " · Q1", State: protocol.StateWaiting,
		Summary: notesText, Block: "question", BlockRef: "Q1", Design: notesDesign, DesignQuestion: "Q1",
	}
}

// releasedNote is the push of the released epic notesReleased under alert id: done, and silent.
func releasedNote(id string) push.Notification {
	return push.Notification{
		ID: id, Time: notesStart, Host: notesHost, Project: "Contract " + notesReleased, State: protocol.StateDone,
		Summary: "epic released", Silent: true, Design: notesDesign, DesignEpic: notesReleased,
	}
}

// requirePushes fails the test unless got holds exactly the pushes want names, in any order.
func requirePushes(t *testing.T, got, want []push.Notification) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("pushes = %d, want %d: %+v", len(got), len(want), got)
	}
	left := slices.Clone(got)
	for _, w := range want {
		i := slices.IndexFunc(left, func(n push.Notification) bool { return reflect.DeepEqual(n, w) })
		if i < 0 {
			t.Fatalf("no push %+v among %+v", w, got)
		}
		left = slices.Delete(left, i, i+1)
	}
}

// TestDesignNoticePushedPayloadNamesDesignAndPartForEachEvent checks that each of the five design notices is pushed to
// the relay when it is raised, with its title, body, block and state, and the design and the part it belongs to, under
// the id of its alert. The question, the steelman return, the proposed contract and the held epic that cannot start
// sound, and the released epic is silent.
func TestDesignNoticePushedPayloadNamesDesignAndPartForEachEvent(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.seedAllFive()
	held := f.heldQuestionSeq(t)

	f.once()

	steelmanID := f.openAlert(notesStepKey(notesDiscovery)).ID
	contractID := f.openAlert(notesContractKey(notesProposed)).ID
	heldID := f.openAlert(notesEpicKey(notesHeld)).ID
	requirePushes(t, f.pushesSent(), []push.Notification{
		questionNote(f.openAlert(notesQuestionKey(1)).ID),
		{
			ID: steelmanID, Time: notesStart, Host: notesHost, Project: notesTitle + " · steelman",
			State:   protocol.StateWaiting,
			Summary: "returned NEEDS_DECISION, open items wait for your disposition",
			Design:  notesDesign, DesignStep: notesDiscovery,
		},
		{
			ID: contractID, Time: notesStart, Host: notesHost, Project: "Contract " + notesProposed,
			State: protocol.StateWaiting, Summary: "proposed, waiting for you to accept or set it aside",
			Design: notesDesign, DesignContract: notesProposed,
		},
		releasedNote(f.openAlert(notesEpicKey(notesReleased)).ID),
		{
			ID: heldID, Time: notesStart, Host: notesHost, Project: "Contract " + notesHeld + " cannot start",
			State: protocol.StateWaiting, Summary: fmt.Sprintf("held question Q%d is open", held),
			Design: notesDesign, DesignEpic: notesHeld,
		},
	})
}

// TestDesignNoticeSeenClearsPushAsEpicDoes checks that a design notice the owner sees clears its push, as an epic's
// does: the clear for its design key reaches the relay, under the id of the alert it clears.
func TestDesignNoticeSeenClearsPushAsEpicDoes(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.ask(notesText)
	f.once()
	id := f.openAlert(notesQuestionKey(1)).ID
	requirePushes(t, f.pushesSent(), []push.Notification{questionNote(id)})

	f.router.Seen(t.Context(), notesQuestionKey(1), f.now.Unix())
	f.router.Wait()

	want := []push.Clear{{Host: notesHost, Design: notesDesign, DesignQuestion: "Q1", Seen: notesStart, ID: id}}
	if got := f.clearsSent(); !slices.Equal(got, want) {
		t.Fatalf("clears = %+v, want %+v", got, want)
	}
}
