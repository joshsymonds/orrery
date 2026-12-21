package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Fail an unbounded history read while the writer is held. All ordinary appends,
// including a sibling Change's first append, must still work.
type historyGuard struct{ rejectCommit bool }

func (*historyGuard) Read(Call) {}
func (*historyGuard) Statement(_ context.Context, q string) error {
	if strings.Contains(q, "FROM proof_records") && strings.Contains(q, "record_pb") &&
		!strings.Contains(q, "WHERE id=") {
		return errors.New("re-reading entire history in a write")
	}
	return nil
}
func (guard *historyGuard) Commit(_ context.Context, _ Call) error {
	if guard.rejectCommit {
		return errors.New("injected rollback")
	}
	return nil
}

func TestProofHistoryIncremental(t *testing.T) {
	a, b := runFixtures(t)
	a.reserve(t)
	guard := new(historyGuard)
	a.store.observer = guard
	b.reserve(t)
	a.event.Fence = proof.Fence{}
	a.reserve(t)
	if work := a.recoverOne(t); len(work.Owners) != 2 {
		t.Fatalf("lost shared owners: %v", work.Owners)
	}
}

func TestProofHistorySnapshot(t *testing.T) {
	a, b := traceStore(t)
	defs := a.definitions(t)
	a.append(t, a.submission("first", 0, defs...))
	tx, err := a.store.read.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = sqlcgen.New(tx).ProofHighWater(t.Context()); err != nil {
		t.Fatal(err)
	}
	guard := &historyGuard{rejectCommit: true}
	a.store.observer = guard
	rejected := b.definitions(t)[1]
	rejected.Id = "uncommitted"
	if _, err = b.store.AppendProofs(
		t.Context(),
		b.submission("rollback", 0, rejected),
	); err == nil ||
		!strings.Contains(err.Error(), "injected rollback") {
		t.Fatalf("want rollback: %v", err)
	}
	guard.rejectCommit = false
	b.append(t, b.submission("second", 0, b.definitions(t)...))
	fresh, err := a.store.read.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Rollback()
	load := func(db sqlcgen.DBTX) *proofGraph {
		g := runGraph(db, proof.Append{})
		g.reads = a.store.proofReads
		g.owner = new(stageOwner)
		g.delivery = &v1.DeliveryRecord{Contract: graphContractID}
		if loadErr := g.load(t.Context()); loadErr != nil {
			t.Fatal(loadErr)
		}
		return g
	}
	now := load(fresh)
	if now.nodes["uncommitted"] != nil || now.owner.writes["bdecl"] != "second" {
		t.Fatalf("wrong history %v", now.owner.writes)
	}
	checkManifestInventory(t, now, defs[1])
	now.nodes["adecl"].Reason = "caller changed it"
	now.retired["adecl"] = true
	before := load(tx)
	checkManifestInventory(t, before, defs[1])
	if before.nodes["bdecl"] != nil || before.retired["adecl"] || !proto.Equal(before.nodes["adecl"], defs[0]) ||
		before.owner.writes["adecl"] != "first" {
		t.Fatalf("old snapshot corrupted %v", before.owner.writes)
	}
}

func checkManifestInventory(t *testing.T, g *proofGraph, original *proof.Record) {
	t.Helper()
	header := g.nodes[original.Id].GetManifest()
	if header.Digest != original.GetManifest().Digest || header.Coverage != nil {
		t.Fatalf("manifest header lost its digest or retained inventory: %v", header)
	}
	loaded, err := g.fullManifest(t.Context(), original.Id)
	if err != nil || !proto.Equal(loaded, original) {
		t.Fatalf("full manifest differs: %v, %v", loaded, err)
	}
	loaded.GetManifest().Coverage.Gaps[0] = "caller changed it"
	if again, err := g.fullManifest(t.Context(), original.Id); err != nil || again != loaded {
		t.Fatalf("repeated read failed to reuse graph-local manifest: %v", err)
	}
}

// A busy reader pool must never turn a synchronous policy read into a wait
// inside the writer or on the dedicated recovery connection.
func TestProofAuthorizationDoesNotBorrowReader(t *testing.T) {
	t.Run("stage", func(t *testing.T) {
		f, auth, spec, binding := stageFixture(t)
		policy := &poolPolicy{store: f.store}
		auth.Access.Authorizer = policy
		withBusyReaders(t, f.store, func(ctx context.Context) error {
			_, err := f.store.PrepareStage(ctx, auth, spec, binding)
			return err
		})
		if len(policy.members) == 0 {
			t.Fatal("stage skipped authorization")
		}
	})
	t.Run("recovery", func(t *testing.T) {
		f, _ := runFixtures(t)
		f.reserve(t)
		policy := &poolPolicy{store: f.store}
		auth := f.event.Authority
		auth.Access.Authorizer = policy
		withBusyReaders(t, f.store, func(ctx context.Context) error {
			works, err := f.runs.Recoverable(ctx, auth)
			if err == nil && len(works) != 1 {
				return errors.New("missing recovered work")
			}
			return err
		})
		if len(policy.members) == 0 {
			t.Fatal("recovery skipped authorization")
		}
	})
}

func withBusyReaders(t *testing.T, s *Store, run func(context.Context) error) {
	t.Helper()
	s.read.SetMaxOpenConns(1)
	held, err := s.read.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before := s.read.Stats().WaitCount
	_, err = poolRead(t, func(ctx context.Context) (*v1.ProofsGetResponse, error) { return nil, run(ctx) })
	if err != nil || s.read.Stats().WaitCount != before {
		t.Fatalf("proof operation waited for general pool: %v", err)
	}
}

func TestWriterRegistrationIntegrity(t *testing.T) {
	st, spec, bind := writerGateFixture(t)
	if err := bind(spec); err != nil {
		t.Fatal(err)
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	old := proof.StageKey{Activation: activation, Stage: writerGateStage, Gate: "check"}
	spec.Candidate = strings.Repeat("9", 40)
	if err = bind(spec); err != nil {
		t.Fatal(err)
	}
	current, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: current, Stage: writerGateStage, Gate: "check"}
	g := proofGraph{
		tx:          st.read,
		owner:       &stageOwner{key: key, spec: spec, snapshot: "current"},
		writerOrder: map[string]int64{old.Key(): 1, key.Key(): 2},
	}
	if gates, checkErr := g.writerStages(t.Context(), true); checkErr != nil || len(gates) != 1 || gates[0].order != 1 {
		t.Fatalf("expected earlier registration before corruption: %v, %+v", checkErr, gates)
	}
	proofExec(
		t,
		st,
		"UPDATE proof_activations SET activation_key='wrong-digest' WHERE activation_key=$1",
		activation.Key(),
	)
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	g.in.Scope = g.owner.scope()
	auth := proof.RunAuthority{Isolation: spec.Repository}
	offers := proof.PriorOffers{ByObligation: make(map[string][]proof.RecordedObservation)}
	if offerErr := g.offerWriterChecks(t.Context(), logger, auth, nil, &offers); offerErr != nil ||
		len(offers.ByObligation) != 0 || !strings.Contains(offers.Unavailable, "unreadable writer registration") ||
		strings.Count(log.String(), "activation=wrong-digest") != 1 {
		t.Fatalf("corruption: %v, offers %+v, log %s", offerErr, offers, log.String())
	}
	if _, err = g.writerStages(t.Context(), false); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("registration digest mismatch: %v", err)
	}
}
