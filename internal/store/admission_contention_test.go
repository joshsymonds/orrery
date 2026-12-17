package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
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

// A proof write has changed rows but cannot commit yet. An independent receipt
// must be durable and readable while that transaction is still open.
func TestAdmissionDuringProofCommit(t *testing.T) {
	f, _ := traceStore(t)
	in := f.submission("open", 0, f.definitions(t)...)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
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
			got, found, err := f.store.StoreClientMessage(ctx, msg)
			if err != nil {
				received <- err
				return
			}
			if found != duplicate || got.ID != msg.ID || !slices.Equal(got.Body, msg.Body) {
				received <- errors.New("receipt missing or duplicate not recognized")
				return
			}
		}
		received <- f.store.ApplyEngine(ctx, []EngineOp{EnginePrompt{
			ID: "writer", Text: "hello", PromptID: msg.ID, WriteID: msg.ID, Sender: PromptSenderOwner,
		}}, time.Now())
	}()

	select {
	case err := <-received:
		if err != nil {
			t.Error(err)
		}
	case <-ctx.Done():
		t.Error("message receipt or first prompt blocked behind unrelated proof commit")
	}
	close(hold.release)
	if err := <-proofDone; err != nil {
		t.Error(err)
	}
}
