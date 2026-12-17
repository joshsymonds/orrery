package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

type holdProofCommit struct {
	ready   chan struct{}
	release chan struct{}
}

func (*holdProofCommit) Read(Call) {}

func (*holdProofCommit) Statement(context.Context, string) error { return nil }

func (h *holdProofCommit) Commit(_ context.Context, call Call) error {
	if slices.Contains(call.Queries, "InsertProofWrite") {
		close(h.ready)
		<-h.release
	}
	return nil
}

func admissionMessage() ClientMessage {
	return ClientMessage{
		ID: "m1", Device: "web", DeviceSeq: 1, Kind: "say", Target: "session:writer",
		Body: []byte("hello"), State: "sent",
	}
}

// A proof write has changed rows but cannot commit yet. An independent receipt
// must be durable and readable while that transaction is still open.
func TestAdmissionDuringProofCommit(t *testing.T) {
	f, _ := traceStore(t)
	in := f.submission("open", 0, f.definitions(t)...)
	synctest.Test(t, func(t *testing.T) {
		hold := &holdProofCommit{ready: make(chan struct{}), release: make(chan struct{})}
		f.store.observer = hold
		proofDone := make(chan error, 1)
		go func() {
			_, err := f.store.AppendProofs(t.Context(), in)
			proofDone <- err
		}()
		select {
		case err := <-proofDone:
			t.Fatalf("proof never reached commit, returned %v", err)
		case <-hold.ready:
		}

		received := make(chan error, 1)
		go func() {
			msg := admissionMessage()
			for _, duplicate := range []bool{false, true} {
				got, found, err := f.store.StoreClientMessage(t.Context(), msg)
				if err != nil {
					received <- err
					return
				}
				if found != duplicate || got.ID != msg.ID || !slices.Equal(got.Body, msg.Body) {
					received <- errors.New("receipt missing or duplicate not recognized")
					return
				}
			}
			received <- nil
		}()
		synctest.Wait()
		select {
		case err := <-received:
			if err != nil {
				t.Error(err)
			}
		default:
			t.Error("message receipt blocked behind unrelated proof commit")
		}
		close(hold.release)
		if err := <-proofDone; err != nil {
			t.Error(err)
		}
	})
}

func TestAdmissionConcurrentRetries(t *testing.T) {
	s := openSyncStore(t)
	msg := admissionMessage()
	start := make(chan struct{})
	type receipt struct {
		found bool
		err   error
	}
	done := make(chan receipt, 2)
	for range 2 {
		go func() {
			<-start
			_, found, err := s.StoreClientMessage(t.Context(), msg)
			done <- receipt{found, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	if a.err != nil || b.err != nil || a.found == b.found {
		t.Fatalf("want one new receipt and one replay, got %+v and %+v", a, b)
	}
	msg.ID = "different-id"
	if _, _, err := s.StoreClientMessage(t.Context(), msg); !errors.Is(err, ErrClientMessageTaken) {
		t.Errorf("device sequence reused, got %v", err)
	}
}
