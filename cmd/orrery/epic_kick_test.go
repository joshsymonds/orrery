package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestEpicKickSendsTheIDAndTheTextInOneCall checks that `orrery change kick ID TEXT` makes one KickEpic call carrying the
// id and the text as given, and prints the kick's acknowledgement on stdout with nothing on stderr.
func TestEpicKickSendsTheIDAndTheTextInOneCall(t *testing.T) {
	t.Parallel()
	const text = `Try the "sqlite" plan, not JSON.`
	cliFake := newRecordingEpics()

	stdout, stderr, err := runEpicCommand(t, cliFake, "kick", epicTestID, text)
	if err != nil {
		t.Fatalf("change kick: %v", err)
	}
	requests := cliFake.recorded()
	if len(requests) != 1 {
		t.Fatalf("change kick made %d calls, want 1", len(requests))
	}
	want := &v1.KickEpicRequest{Id: epicTestID, Text: text}
	if got, ok := requests[0].(*v1.KickEpicRequest); !ok || !proto.Equal(got, want) {
		t.Fatalf("KickEpic request = %v, want %v", requests[0], want)
	}
	wantOut := "change " + epicTestID + ": phase plan\nkicked; the planner reads the words at its next plan run\n"
	if stdout != wantOut {
		t.Errorf("stdout = %q, want the acknowledgement %q", stdout, wantOut)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

// TestEpicKickNamesItsFormInTheUsage checks that the usage text and the forms of `orrery epic` name `epic kick ID TEXT`.
func TestEpicKickNamesItsFormInTheUsage(t *testing.T) {
	t.Parallel()
	if !strings.Contains(epicForms, "kick ID TEXT") {
		t.Errorf("epicForms = %q, want it to name kick ID TEXT", epicForms)
	}
	if !strings.Contains(usageText, "change kick ID TEXT") {
		t.Errorf("usage text does not name epic kick ID TEXT")
	}
}
