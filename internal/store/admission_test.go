package store

import (
	"errors"
	"reflect"
	"testing"
)

func admissionMessage() ClientMessage {
	return ClientMessage{
		ID: "m1", Device: "web", DeviceSeq: 1, Kind: "say", Target: "session:writer",
		Body: []byte("hello"), State: "sent",
	}
}

func TestAdmissionRetryAfterIDMiss(t *testing.T) {
	s := openSyncStore(t)
	msg := admissionMessage()
	// Commit the original request just after the retry's first read missed its ID.
	s.read.report = func(Call) {
		s.read.report = nil
		stored, found, err := s.StoreClientMessage(t.Context(), msg)
		if err != nil || found || !reflect.DeepEqual(stored, msg) {
			t.Fatalf("original receipt = %+v, found %t, err %v", stored, found, err)
		}
	}
	stored, found, err := s.StoreClientMessage(t.Context(), msg)
	if err != nil || !found || !reflect.DeepEqual(stored, msg) {
		t.Fatalf("retry receipt = %+v, found %t, err %v", stored, found, err)
	}
}

func TestAdmissionConcurrentRetries(t *testing.T) {
	s := openSyncStore(t)
	msg := admissionMessage()
	start := make(chan struct{})
	type receipt struct {
		stored ClientMessage
		found  bool
		err    error
	}
	done := make(chan receipt, 2)
	for range 2 {
		go func() {
			<-start
			stored, found, err := s.StoreClientMessage(t.Context(), msg)
			done <- receipt{stored, found, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	if a.err != nil || b.err != nil || a.found == b.found {
		t.Fatalf("want one new receipt and one replay, got %+v and %+v", a, b)
	}
	if !reflect.DeepEqual(a.stored, msg) || !reflect.DeepEqual(b.stored, msg) {
		t.Errorf("want both receipts to return the stored message %+v, got %+v and %+v", msg, a.stored, b.stored)
	}
	msg.ID = "different-id"
	if _, _, err := s.StoreClientMessage(t.Context(), msg); !errors.Is(err, ErrClientMessageTaken) {
		t.Errorf("device sequence reused, got %v", err)
	}
}
