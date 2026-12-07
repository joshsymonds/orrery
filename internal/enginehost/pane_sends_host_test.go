package enginehost

import (
	"context"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// recordedSend is one send a fakeSendRecorder was asked to record.
type recordedSend struct {
	host, pane, text, client string
	at                       time.Time
}

// fakeSendRecorder is the PaneSendRecorder of the host tests. It keeps each send it is asked to record.
type fakeSendRecorder struct {
	sends []recordedSend
}

// RecordPaneSend keeps the send it is given.
func (f *fakeSendRecorder) RecordPaneSend(_ context.Context, host, pane, text, client string, at time.Time) error {
	f.sends = append(f.sends, recordedSend{host: host, pane: pane, text: text, client: client, at: at})
	return nil
}

// TestPaneSendsByHostRecordCarriesHost checks that Record hands the recorder the host the request names, and that a
// request with no host is refused as InvalidArgument and records nothing.
func TestPaneSendsByHostRecordCarriesHost(t *testing.T) {
	t.Parallel()
	recorder := &fakeSendRecorder{}
	svc := paneSendService{sends: recorder, now: fixedClock}

	if _, err := svc.Record(t.Context(), connect.NewRequest(&v1.PaneSendsRecordRequest{
		Host: "synthetic-desk", Pane: "%7", Text: "hello", Client: "orrery-android",
	})); err != nil {
		t.Fatalf("Record with a host: %v", err)
	}
	want := []recordedSend{{
		host: "synthetic-desk", pane: "%7", text: "hello", client: "orrery-android", at: fixedClock(),
	}}
	if !reflect.DeepEqual(recorder.sends, want) {
		t.Fatalf("recorded sends = %+v, want %+v", recorder.sends, want)
	}

	_, err := svc.Record(t.Context(), connect.NewRequest(&v1.PaneSendsRecordRequest{
		Pane: "%7", Text: "hello", Client: "orrery-android",
	}))
	if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
		t.Fatalf("Record with no host code = %v, want %v (err %v)", got, connect.CodeInvalidArgument, err)
	}
	if len(recorder.sends) != 1 {
		t.Fatalf("a refused send was recorded: %+v, want only the send with a host", recorder.sends)
	}
}
