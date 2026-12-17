//go:build measure

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

type statementTrace struct {
	calls []Call
}

func (st *statementTrace) Read(call Call) { st.calls = append(st.calls, call) }

func (*statementTrace) Statement(context.Context, string) error { return nil }

func (st *statementTrace) Commit(_ context.Context, call Call) error {
	st.calls = append(st.calls, call)
	return nil
}

func (st *statementTrace) report(t *testing.T, label string) {
	t.Helper()
	var reads, writes int
	for _, call := range st.calls {
		if call.Write {
			writes += len(call.Queries)
		} else {
			reads += len(call.Queries)
		}
		t.Logf("%s write=%t %v", label, call.Write, call.Queries)
	}
	t.Logf("%s reads=%d write statements=%d", label, reads, writes)
	st.calls = nil
}

func TestMeasureAdmissionStatements(t *testing.T) {
	f, _ := traceStore(t)
	path := filepath.Join(filepath.Dir(filepath.Dir(f.store.proofReads.blobs)), "orrery.db")
	trace := new(statementTrace)
	s, err := Open(t.Context(), path, WithCallObserver(trace))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	f.store = s
	msg := admissionMessage()
	if _, _, err := s.StoreClientMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	trace.report(t, "receipt")
	if _, _, err := s.StoreClientMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	trace.report(t, "retry")
	if err := s.ApplyEngine(t.Context(), []EngineOp{EnginePrompt{
		ID: "writer", Text: string(msg.Body), PromptID: msg.ID, WriteID: msg.ID, Sender: PromptSenderOwner,
	}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	trace.report(t, "event")
	f.append(t, f.submission("open", 0, f.definitions(t)...))
	trace.report(t, "proof")
}
