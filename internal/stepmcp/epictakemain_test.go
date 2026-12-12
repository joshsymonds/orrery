package stepmcp

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestEpicTakeMainCallReachesTheServiceWithItsIDAndReason checks that change_take_main makes one TakeMainEpic call
// carrying the id and the reason it names, and returns the acknowledgement of the epic.
func TestEpicTakeMainCallReachesTheServiceWithItsIDAndReason(t *testing.T) {
	t.Parallel()
	stored := storedEpicOf(fullContract())
	fake := &fakeEpics{takeReply: &v1.TakeMainEpicResponse{Epic: stored}}
	p := newPeer(t, nil, fake)

	outcome := p.tool("change_take_main", `{"id":"`+testEpicID+`","reason":"Main holds the new gate script."}`)

	if outcome.isError {
		t.Fatalf("change_take_main returned an error: %s", outcome.text)
	}
	calls := fake.calls()
	if n := calls.total(); n != 1 {
		t.Fatalf("change_take_main made %d service calls, want 1", n)
	}
	if len(calls.takes) != 1 {
		t.Fatalf("change_take_main made %d TakeMainEpic calls, want 1", len(calls.takes))
	}
	if got := calls.takes[0]; got.GetId() != testEpicID || got.GetReason() != "Main holds the new gate script." {
		t.Fatalf("TakeMainEpic request = %v, want the epic id and the reason", got)
	}
	want := "change " + testEpicID + ": phase accepted\n" + takeMainChange
	if outcome.text != want {
		t.Fatalf("change_take_main text = %q, want %q", outcome.text, want)
	}
}

// TestEpicTakeMainRefusalIsTheToolsError checks that a refusal of the service, as for an epic in release, comes back as
// the tool's error with the refusal's text.
func TestEpicTakeMainRefusalIsTheToolsError(t *testing.T) {
	t.Parallel()
	const refusal = "change " + testEpicID + " is releasing, in release, and its release merges origin's default " +
		"branch into its candidate itself; a release sent back to planning takes a merge again"
	fake := &fakeEpics{err: connect.NewError(connect.CodeFailedPrecondition, errors.New(refusal))}
	p := newPeer(t, nil, fake)

	outcome := p.tool("change_take_main", `{"id":"`+testEpicID+`","reason":"Main moved."}`)

	if !outcome.isError || !strings.Contains(outcome.text, refusal) {
		t.Fatalf("change_take_main outcome = %+v, want an error carrying the refusal %q", outcome, refusal)
	}
}
