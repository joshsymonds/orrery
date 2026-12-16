package enginehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// importStore is the instrumented exactly-once store behind ReviewedPorts. Consume is idempotent per receipt, so a replay
// after uncertainty accepts the same receipt once.
type importStore struct {
	reopened   ReviewedReservation
	binds      []string
	events     []string
	consumed   map[string]int
	consumeErr error
}

func newImportStore(sel ReviewedSelector) *importStore {
	return &importStore{
		reopened: ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed},
		consumed: map[string]int{},
	}
}

func (s *importStore) ports() ReviewedPorts {
	return ReviewedPorts{
		Reopen:        func(context.Context, ReviewedSelector) (ReviewedReservation, error) { return s.reopened, nil },
		Compare:       func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		Checkpoint:    func(context.Context, ReviewedGrant) error { return nil },
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		// Bind runs the real identity check before any byte is accepted. The durable placement is the store's concern and
		// is not modelled here, so Bind records only what the return itself names.
		Bind: func(_ context.Context, c ReviewedCommit) error {
			if _, err := reviewedBinding(c.Selector, c.Imported); err != nil {
				return err
			}
			s.binds = append(s.binds, c.Receipt)
			return nil
		},
		Consume: func(_ context.Context, c ReviewedCommit) error {
			s.events = append(s.events, "commit")
			if s.consumeErr != nil {
				return s.consumeErr
			}
			s.consumed[c.Receipt]++
			return nil
		},
	}
}

// importTransport serves one committed attempt. Bytes are reopened only by committed artifact ID.
type importTransport struct {
	committed ft.Committed
	bytes     map[string][]byte
	readErr   error
	openErr   map[string]error
}

func cloneCommitted(c ft.Committed) ft.Committed {
	return ft.Committed{
		Fence:    proto.Clone(c.Fence).(*wire.Fence),
		Result:   proto.Clone(c.Result).(*fv.FleetRecord),
		Readings: proto.Clone(c.Readings).(*fv.FleetRecord),
		Receipt:  proto.Clone(c.Receipt).(*wire.Receipt),
	}
}

func (t *importTransport) ReadResult(context.Context, ft.Key) (ft.Committed, error) {
	if t.readErr != nil {
		return ft.Committed{}, t.readErr
	}
	return cloneCommitted(t.committed), nil
}

func (t *importTransport) OpenResult(_ context.Context, _ ft.Key, id string) (io.ReadCloser, error) {
	if err := t.openErr[id]; err != nil {
		return nil, err
	}
	data, ok := t.bytes[id]
	if !ok {
		return nil, fmt.Errorf("no committed artifact %q", id)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type importFixture struct {
	attempt  fleet.AttemptFence
	sel      ReviewedSelector
	expected []ReviewedExpectedFile
	store    *importStore
	tr       *importTransport
}

// newImportFixture commits one attempt whose inner outcome failed while its transport is whole: the receipt is sealed and
// every artifact matches its evidence.
func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	sel := reviewedSelector()
	attempt := fleet.AttemptFence{
		RequestID: sel.Identity.Request,
		AttemptID: "attempt-1",
		LeaseID:   "lease-1",
		GrantID:   "grant-1",
		HolderID:  "holder-1",
		Machine:   &fv.FleetMachine{MachineId: "machine-1", Incarnation: "incarnation-1"},
	}
	members := []struct {
		path, id string
		data     []byte
	}{
		{"report.json", "artifact-report", []byte(`{"Action":"pass"}` + "\n")},
		{"build.log", "artifact-log", []byte("exit 1\n")},
	}
	bytesByID := map[string][]byte{}
	expected := make([]ReviewedExpectedFile, 0, len(members))
	evidence := make([]*fv.FleetEvidence, 0, len(members))
	artifacts := make([]*wire.Artifact, 0, len(members))
	for _, m := range members {
		sum := fmt.Sprintf("%x", sha256.Sum256(m.data))
		bytesByID[m.id] = m.data
		ref := &fv.FleetEvidence{ArtifactId: m.id, Sha256: sum, SizeBytes: int64(len(m.data))}
		evidence = append(evidence, ref)
		artifacts = append(artifacts, &wire.Artifact{
			Output:   &wire.Output{Delivery: wire.Delivery_DELIVERY_RETURN, Path: m.path},
			Evidence: proto.Clone(ref).(*fv.FleetEvidence),
		})
		expected = append(
			expected,
			ReviewedExpectedFile{Path: m.path, ArtifactID: m.id, Size: int64(len(m.data)), Sha256: sum},
		)
	}
	exit := int32(1)
	inner := &fv.FleetResult{
		AttemptId:  attempt.AttemptID,
		LeaseId:    attempt.LeaseID,
		Machine:    attempt.Machine,
		Outcome:    fv.FleetOutcome_FLEET_OUTCOME_FAILED,
		ExitStatus: &exit,
	}
	fence := &wire.Fence{
		RequestId:       attempt.RequestID,
		AttemptId:       attempt.AttemptID,
		LeaseId:         attempt.LeaseID,
		GrantId:         attempt.GrantID,
		HolderId:        attempt.HolderID,
		Machine:         attempt.Machine,
		BoardGeneration: proto.Uint64(7),
		BoardId:         "board",
		RulingId:        "ruling",
		ManifestSha256:  returnBlob("manifest").Sha256,
	}
	receipt := &wire.Receipt{
		Result:     proto.Clone(inner).(*fv.FleetResult),
		Readings:   &fv.FleetReadings{},
		Artifacts:  artifacts,
		Stdout:     returnBlob("tail-out"),
		Stderr:     returnBlob(""),
		Diagnostic: returnBlob(""),
	}
	// The committed record IDs are sealed to the receipt digest, as the production transport seals them.
	digest, err := ft.ReceiptSHA256(fence, receipt)
	if err != nil {
		t.Fatal(err)
	}
	return &importFixture{
		attempt:  attempt,
		sel:      sel,
		expected: expected,
		store:    newImportStore(sel),
		tr: &importTransport{
			bytes:   bytesByID,
			openErr: map[string]error{},
			committed: ft.Committed{
				Fence:   fence,
				Receipt: receipt,
				Result: &fv.FleetRecord{
					RequestId: attempt.RequestID,
					RecordId:  "result-" + digest,
					Body:      &fv.FleetRecord_Result{Result: inner},
					Evidence:  evidence,
				},
				Readings: &fv.FleetRecord{
					RequestId: attempt.RequestID,
					RecordId:  "readings-" + digest,
					Body:      &fv.FleetRecord_Readings{Readings: &fv.FleetReadings{}},
				},
			},
		},
	}
}

// authorized reopens the selector through the store's own Open, as a restart would.
func (x *importFixture) authorized(t *testing.T) ReviewedSelector {
	t.Helper()
	sel, err := x.store.ports().Open(t.Context(), x.sel)
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func (x *importFixture) run(
	t *testing.T,
	consume func(context.Context, ReviewedImported) error,
) (ReviewedImported, error) {
	t.Helper()
	return importReviewed(t.Context(), x.store.ports(), x.tr, x.authorized(t), x.attempt, x.expected, consume)
}

func acceptAll(context.Context, ReviewedImported) error { return nil }

func TestFleetR9_ReviewedImport(t *testing.T) {
	t.Run("exact-bytes-before-single-commit", func(t *testing.T) {
		x := newImportFixture(t)
		var seen ReviewedImported
		var eventsAtConsume []string
		var bindsAtConsume int
		got, err := x.run(t, func(_ context.Context, imported ReviewedImported) error {
			seen = imported
			eventsAtConsume = append(eventsAtConsume, x.store.events...)
			bindsAtConsume = len(x.store.binds)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if bindsAtConsume != 1 || len(eventsAtConsume) != 0 || len(x.store.events) != 1 {
			t.Fatalf(
				"bytes must be bound, then consumed, before commit: binds at consume %d, events at consume %v, after %v",
				bindsAtConsume,
				eventsAtConsume,
				x.store.events,
			)
		}
		if string(seen.Files["report.json"]) != `{"Action":"pass"}`+"\n" ||
			string(seen.Files["build.log"]) != "exit 1\n" {
			t.Fatalf("authorized bytes differ: %q", seen.Files)
		}
		if got.Result.GetResult().GetOutcome() != fv.FleetOutcome_FLEET_OUTCOME_FAILED ||
			got.Result.GetResult().GetExitStatus() != 1 {
			t.Fatalf("inner failure must survive under a whole transport: %v", got.Result)
		}
		digest, err := ft.ReceiptSHA256(x.tr.committed.Fence, x.tr.committed.Receipt)
		if err != nil {
			t.Fatal(err)
		}
		if got.Digest != digest || x.store.consumed[digest] != 1 {
			t.Fatalf("receipt %q consumed %d times, want once at %q", got.Digest, x.store.consumed[digest], digest)
		}
	})

	t.Run("refuse-without-consuming-proof", func(t *testing.T) {
		cases := map[string]func(*importFixture){
			"absent-artifact": func(x *importFixture) {
				x.tr.openErr["artifact-log"] = errors.New("artifact missing")
			},
			"corrupt-artifact": func(x *importFixture) {
				x.tr.bytes["artifact-report"] = []byte(`{"Action":"fail"}` + "\n")
			},
			"truncated-artifact": func(x *importFixture) {
				x.tr.bytes["artifact-log"] = []byte("exit")
			},
			"extended-artifact": func(x *importFixture) {
				x.tr.bytes["artifact-log"] = []byte("exit 1\nextra\n")
			},
			"changed-fence-lease": func(x *importFixture) {
				x.tr.committed.Fence.LeaseId = "lease-2"
			},
			"stale-attempt": func(x *importFixture) {
				x.tr.committed.Fence.AttemptId = "attempt-0"
			},
			"mixed-result-request": func(x *importFixture) {
				x.tr.committed.Result.RequestId = "request-other"
			},
			"changed-receipt-artifact": func(x *importFixture) {
				x.tr.committed.Receipt.Artifacts[0].Evidence.SizeBytes++
			},
			"receipt-result-disagrees": func(x *importFixture) {
				x.tr.committed.Receipt.Result.ExitStatus = proto.Int32(0)
			},
			"substituted-expected-id": func(x *importFixture) {
				x.expected[1].ArtifactID = "artifact-report"
			},
			"duplicate-expected-replaces-output": func(x *importFixture) {
				x.expected[1] = x.expected[0]
			},
			"missing-expected": func(x *importFixture) {
				x.expected = x.expected[:1]
			},
			"duplicate-expected": func(x *importFixture) {
				x.expected = append(x.expected, x.expected[0])
			},
			"result-attempt-substituted": func(x *importFixture) {
				x.tr.committed.Receipt.Result = proto.Clone(x.tr.committed.Receipt.Result).(*fv.FleetResult)
				x.tr.committed.Receipt.Result.AttemptId = "attempt-0"
				x.tr.committed.Result = proto.Clone(x.tr.committed.Result).(*fv.FleetRecord)
				x.tr.committed.Result.GetResult().AttemptId = "attempt-0"
			},
			"read-result-absent": func(x *importFixture) {
				x.tr.readErr = errors.New("no committed result")
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				x := newImportFixture(t)
				mutate(x)
				consumed := false
				_, err := x.run(t, func(context.Context, ReviewedImported) error {
					consumed = true
					return nil
				})
				if err == nil {
					t.Fatal("accepted a result that does not verify")
				}
				if consumed || len(x.store.events) != 0 || len(x.store.binds) != 0 {
					t.Fatalf("refusal consumed bytes or proof: consumer %v, binds %v, commits %v",
						consumed, x.store.binds, x.store.events)
				}
			})
		}
	})

	t.Run("unauthorized-selector", func(t *testing.T) {
		x := newImportFixture(t)
		_, err := importReviewed(t.Context(), x.store.ports(), x.tr, x.sel, x.attempt, x.expected, acceptAll)
		if !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("unreopened selector: %v", err)
		}
	})

	t.Run("consumer-refusal-then-replay", func(t *testing.T) {
		x := newImportFixture(t)
		if _, err := x.run(
			t,
			func(context.Context, ReviewedImported) error { return errors.New("consumer down") },
		); err == nil {
			t.Fatal("consumer failure must fail the import")
		}
		if len(x.store.events) != 0 {
			t.Fatalf("a refused consumer must not commit: %v", x.store.events)
		}
		if _, err := x.run(t, acceptAll); err != nil {
			t.Fatal(err)
		}
		if n := len(x.store.consumed); n != 1 {
			t.Fatalf("replay accepted %d receipts, want one", n)
		}
	})

	t.Run("uncertain-commit-restart-replay", func(t *testing.T) {
		x := newImportFixture(t)
		var bodies []string
		consume := func(_ context.Context, imported ReviewedImported) error {
			bodies = append(bodies, string(imported.Files["build.log"]))
			return nil
		}
		x.store.consumeErr = errors.New("store uncertain")
		if _, err := x.run(t, consume); err == nil {
			t.Fatal("uncertain commit must surface")
		}
		// Restart: a fresh store reopens the same selector and replays the same committed attempt.
		x.store = newImportStore(x.sel)
		if _, err := x.run(t, consume); err != nil {
			t.Fatal(err)
		}
		if len(bodies) != 2 || bodies[0] != bodies[1] || bodies[1] != "exit 1\n" {
			t.Fatalf("replayed bytes differ: %q", bodies)
		}
		if len(x.store.consumed) != 1 {
			t.Fatalf("replay committed %d receipts, want one", len(x.store.consumed))
		}
	})
}

// rereadTransport serves the first committed read as is and substitutes a self-consistent whole return on every later read.
type rereadTransport struct {
	*importTransport
	reads int
}

func (r *rereadTransport) ReadResult(ctx context.Context, key ft.Key) (ft.Committed, error) {
	r.reads++
	commit, err := r.importTransport.ReadResult(ctx, key)
	if err != nil || r.reads == 1 {
		return commit, err
	}
	commit.Fence.BoardGeneration = proto.Uint64(8)
	commit.Receipt.Stdout = returnBlob("substituted-out")
	return commit, nil
}

func TestFleetR9_ReviewedImportRereadSubstitution(t *testing.T) {
	x := newImportFixture(t)
	tr := &rereadTransport{importTransport: x.tr}
	consumed := false
	_, err := importReviewed(t.Context(), x.store.ports(), tr, x.authorized(t), x.attempt, x.expected,
		func(context.Context, ReviewedImported) error {
			consumed = true
			return nil
		})
	if !errors.Is(err, ErrReviewedReturn) {
		t.Fatalf("whole substituted return on reread: %v, want ErrReviewedReturn", err)
	}
	if consumed || len(x.store.events) != 0 || len(x.store.binds) != 0 {
		t.Fatalf(
			"substituted return consumed: consumer %v, binds %v, commits %v",
			consumed,
			x.store.binds,
			x.store.events,
		)
	}
}
