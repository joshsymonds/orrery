package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestEpicTakeMainSendsTheIDAndTheReasonInOneCall checks that `orrery change take-main ID REASON` makes one TakeMainEpic
// call carrying the id and the reason as given, and prints the acknowledgement on stdout with nothing on stderr.
func TestEpicTakeMainSendsTheIDAndTheReasonInOneCall(t *testing.T) {
	t.Parallel()
	const reason = `Main holds the new "gate" script.`
	cliFake := newRecordingEpics()

	stdout, stderr, err := runEpicCommand(t, cliFake, "take-main", epicTestID, reason)
	if err != nil {
		t.Fatalf("change take-main: %v", err)
	}
	requests := cliFake.recorded()
	if len(requests) != 1 {
		t.Fatalf("change take-main made %d calls, want 1", len(requests))
	}
	want := &v1.TakeMainEpicRequest{Id: epicTestID, Reason: reason}
	if got, ok := requests[0].(*v1.TakeMainEpicRequest); !ok || !proto.Equal(got, want) {
		t.Fatalf("TakeMainEpic request = %v, want %v", requests[0], want)
	}
	wantOut := "change " + epicTestID + ": phase plan\nasked to take origin's default branch; the merge starts once no " +
		"batch is being integrated, and the change's steerer is told how it ends\n"
	if stdout != wantOut {
		t.Errorf("stdout = %q, want the acknowledgement %q", stdout, wantOut)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

// TestEpicTakeMainWithoutAReasonIsAUsageErrorAndCallsNothing checks that the form needs both the id and the reason.
func TestEpicTakeMainWithoutAReasonIsAUsageErrorAndCallsNothing(t *testing.T) {
	t.Parallel()
	cliFake := newRecordingEpics()

	_, _, err := runEpicCommand(t, cliFake, "take-main", epicTestID)
	if err == nil || !strings.Contains(err.Error(), "take-main ID REASON") {
		t.Fatalf("change take-main with no reason err = %v, want a usage error naming take-main ID REASON", err)
	}
	if n := len(cliFake.recorded()); n != 0 {
		t.Errorf("change take-main with no reason made %d calls, want none", n)
	}
}

// TestEpicTakeMainNamesItsFormInTheUsage checks that the usage text and the forms of `orrery epic` name
// `epic take-main ID REASON`.
func TestEpicTakeMainNamesItsFormInTheUsage(t *testing.T) {
	t.Parallel()
	if !strings.Contains(epicForms, "take-main ID REASON") {
		t.Errorf("epicForms = %q, want it to name take-main ID REASON", epicForms)
	}
	if !strings.Contains(usageText, "change take-main ID REASON") {
		t.Errorf("usage text does not name epic take-main ID REASON")
	}
}

func TestUpgradeProofCommand(t *testing.T) {
	f := newRecordingEpics()
	_, _, err := runEpicCommand(t, f, "upgrade-proof", epicTestID, "abcdef", "reviewed")
	if err != nil {
		t.Fatal(err)
	}
	calls := f.recorded()
	want := &v1.UpgradeProofEpicRequest{Id: epicTestID, Base: "abcdef", Reason: "reviewed"}
	if len(calls) != 1 || !proto.Equal(calls[0], want) {
		t.Fatal(calls)
	}
}
