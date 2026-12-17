package store

import (
	"errors"
	"testing"
)

func admissionMessage() ClientMessage {
	return ClientMessage{
		ID: "m1", Device: "web", DeviceSeq: 1, Kind: "say", Target: "session:writer",
		Body: []byte("hello"), State: "sent",
	}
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
