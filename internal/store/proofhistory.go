package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// A history belongs to one open Store. Writes and records are immutable, and a
// sequence covers a whole batch, including supersessions by sibling Changes.
// Only committed read snapshots publish. No locks are held across database calls.
type proofHistoryCache struct {
	mu        sync.Mutex
	contracts map[string]proofPrefix
}

type proofPrefix struct {
	through int64
	rows    []historyProof
}

type historyProof struct {
	seq    int64
	write  string
	record *proof.Record
}

func (h *proofHistoryCache) prefix(contract string) proofPrefix {
	if h == nil {
		return proofPrefix{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.contracts[contract]
}

func (h *proofHistoryCache) publish(contract string, next proofPrefix) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.contracts == nil {
		h.contracts = make(map[string]proofPrefix)
	}
	if next.through > h.contracts[contract].through && len(next.rows) > 0 {
		h.contracts[contract] = next
	}
}

// The writer never waits for a cache builder. A concurrent commit can add a
// suffix between this read and BEGIN IMMEDIATE. load reads it in that transaction.
func (s *Store) prepareProofHistory(ctx context.Context, scope *proofScope) error {
	contract := scope.GetEffective().GetContract()
	if contract == "" {
		return nil
	}
	return readEngineDBTx(ctx, s.historyRead, func(db sqlcgen.DBTX) error {
		_, err := s.proofReads.history.snapshot(ctx, db, contract, true)
		return err
	})
}

func (h *proofHistoryCache) snapshot(
	ctx context.Context,
	db sqlcgen.DBTX,
	contract string,
	publish bool,
) ([]historyProof, error) {
	high, err := sqlcgen.New(db).ProofHighWater(ctx)
	if err != nil {
		return nil, fmt.Errorf("read proof history watermark: %w", err)
	}
	return h.through(ctx, db, contract, high, publish)
}

// A context cursor can pin an earlier fence than the read transaction itself.
func (h *proofHistoryCache) through(
	ctx context.Context, db sqlcgen.DBTX, contract string, high int64, publish bool,
) ([]historyProof, error) {
	p := h.prefix(contract)
	if high <= p.through {
		// A longer lived reader can hold a snapshot older than the cached prefix.
		n := len(p.rows)
		for n > 0 && p.rows[n-1].seq > high {
			n--
		}
		return p.rows[:n], nil
	}
	extra, err := proofSuffix(ctx, db, contract, p.through, high)
	if err != nil {
		return nil, err
	}
	if len(extra) > 0 {
		// No reader may extend the backing array of a published snapshot.
		p.rows = append(p.rows[:len(p.rows):len(p.rows)], extra...)
	}
	p.through = high
	if publish && h != nil {
		h.publish(contract, p)
	}
	return p.rows, nil
}

func proofSuffix(
	ctx context.Context,
	db sqlcgen.DBTX,
	contract string,
	after, high int64,
) (out []historyProof, err error) {
	query := `SELECT r.write_seq,w.write_id,r.record_pb FROM proof_records r
 JOIN proof_writes w ON w.seq=r.write_seq
 WHERE r.write_seq>$1 AND r.write_seq<=$2 AND r.contract=$3`
	rows, err := db.QueryContext(ctx, query, after, high, contract)
	if err != nil {
		return nil, fmt.Errorf("load proof suffix: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var row historyProof
		var data []byte
		if err = rows.Scan(&row.seq, &row.write, &data); err != nil {
			return nil, fmt.Errorf("read proof suffix: %w", err)
		}
		row.record, err = proof.Decode(data)
		if err != nil {
			return nil, fmt.Errorf("stored proof: %w", err)
		}
		// Identity and invocation checks need only these fields. Never retain
		// the source inventory in the index. Full checks use fullManifest.
		if m := row.record.GetManifest(); m != nil {
			row.record.Payload = &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{
				Recipe:            m.Recipe,
				Digest:            m.Digest,
				Tree:              m.Tree,
				Argv:              m.Argv,
				Directory:         m.Directory,
				DeclarationSha256: m.DeclarationSha256,
			}}
		}
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate proof suffix: %w", err)
	}
	slices.SortFunc(out, func(a, b historyProof) int { return cmp.Compare(a.seq, b.seq) })
	return out, nil
}

// proofReader passes the Store's cache through nested delivery reads on a read-only transaction.
type proofReader struct {
	sqlcgen.DBTX
	history *proofHistoryCache
}

func (g *proofGraph) load(ctx context.Context) error {
	h := g.reads.history
	writer, writing := g.tx.(*writeConn)
	if writing {
		h = writer.store.proofReads.history
	} else if r, ok := g.tx.(proofReader); ok {
		h = r.history
	}
	entries, err := h.snapshot(ctx, g.tx, g.delivery.Contract, !writing)
	if err != nil {
		return err
	}
	if g.owner != nil {
		g.owner.writes = make(map[string]string, len(entries))
	}
	if g.owner != nil && (g.owner.spec.WriterStep != "" || repeatsChecks(g.owner.key.Stage)) {
		g.stageOrder = make(map[string]int64)
		g.stageReviews = make(map[string]int64)
	}
	g.inventory = make(map[string]bool)
	for _, entry := range entries {
		// Callers can retain and modify returned messages. Keep both those
		// pointers and all staging mutations local to this graph.
		record := proto.CloneOf(entry.record)
		g.nodes[record.Id] = record
		if record.GetManifest() != nil {
			g.inventory[record.Id] = true
			g.indexStage(entry)
		} else if g.stageReviews != nil && record.GetResult().GetReview() != nil {
			g.stageReviews[record.Id] = entry.seq
		}
		if g.owner != nil {
			g.owner.writes[record.Id] = entry.write
		}
		for _, id := range record.SupersedesIds {
			g.retired[id] = true
		}
	}
	return nil
}

// The first inventory write orders candidate registrations.
// Overlapping checks can commit their reviews in a different order.
func (g *proofGraph) indexStage(entry historyProof) {
	if g.stageOrder == nil {
		return
	}
	write, ok := strings.CutPrefix(entry.write, stageWritePrefix)
	if !ok {
		return
	}
	stage, _, _ := strings.Cut(write, "/")
	if g.stageOrder[stage] == 0 {
		g.stageOrder[stage] = entry.seq
	}
}

// fullManifest resolves only historical bodies, once per graph. New records
// staged in this transaction already contain their entire inventory.
func (g *proofGraph) fullManifest(ctx context.Context, id string) (*proof.Record, error) {
	if !g.inventory[id] {
		return g.nodes[id], nil
	}
	var data []byte
	if err := g.tx.QueryRowContext(ctx, "SELECT record_pb FROM proof_records WHERE id=$1", id).Scan(&data); err != nil {
		return nil, fmt.Errorf("load manifest: %w", err)
	}
	r, err := proof.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	if r.Id != id || r.GetManifest() == nil {
		return nil, proof.ErrIntegrity
	}
	g.nodes[id] = r
	delete(g.inventory, id)
	return r, nil
}
