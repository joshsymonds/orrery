package store

import (
	"context"
	"database/sql"
	"errors"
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
