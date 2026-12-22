package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/postgres"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

var (
	_ proof.Appender      = (*Store)(nil)
	_ proof.Reader        = (*Store)(nil)
	_ proof.ArtifactGuard = (*Store)(nil)
)

type proofScope = v1.ProofRecord_Scope
type proofConsumer = v1.ProofRecord_Consumer
type proofRevisionKey = v1.ProofRecord_Agreement
type proofOutput = v1.ProofRecord_Output

func proofHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// AppendProofs checks both the delivery and the proof predecessor under the store's writer lock.
func (s *Store) AppendProofs(ctx context.Context, in proof.Append) (proof.Receipt, error) {
	return s.AppendAuthorizedProofs(ctx, proof.Access{}, in)
}

// AppendAuthorizedProofs checks authenticated access for receiving applications and their reviews.
func (s *Store) AppendAuthorizedProofs(
	ctx context.Context,
	access proof.Access,
	in proof.Append,
) (proof.Receipt, error) {
	if access.Stage != (proof.StageKey{}) {
		return s.AppendStageProofs(ctx, proof.RunAuthority{Access: access}, access.Stage, in)
	}
	return s.appendWithStage(ctx, access, in, nil)
}

func (s *Store) appendWithStage(
	ctx context.Context,
	access proof.Access,
	in proof.Append,
	owner *stageOwner,
) (proof.Receipt, error) {
	if owner == nil && strings.HasPrefix(in.WriteID, stageWritePrefix) {
		return proof.Receipt{}, proof.ErrForbidden
	}
	digest, err := submissionDigest(&in)
	if err != nil {
		return proof.Receipt{}, err
	}
	if prepErr := s.prepareProofHistory(ctx, in.Scope); prepErr != nil {
		return proof.Receipt{}, prepErr
	}
	var receipt proof.Receipt
	err = s.writeScoped(ctx, postgres.Proof, func(db sqlcgen.DBTX) error {
		graph := proofGraph{
			owner: owner, access: access, reads: s.proofReads, tx: db,
			q:       sqlcgen.New(db),
			in:      in,
			nodes:   make(map[string]*proof.Record),
			retired: make(map[string]bool),
		}
		var writeErr error
		receipt, writeErr = graph.append(ctx, digest)
		return writeErr
	})
	if err != nil {
		return proof.Receipt{}, fmt.Errorf("append proofs: %w", err)
	}
	return receipt, nil
}

// Validate the exact bytes being hashed, not an in-memory oneof with a nil nested message.
func submissionDigest(in *proof.Append) (string, error) {
	if err := proof.CheckVersion(in.Version); err != nil {
		return "", fmt.Errorf("submission: %w", err)
	}
	if in.WriteID == "" || in.Actor == "" || in.Scope.GetChange() == "" || len(in.Records) == 0 || in.Previous < 0 {
		return "", proof.ErrInvalid
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "%d %q %q %d", in.Version, in.WriteID, in.Actor, in.Previous)
	records := make([]*proof.Record, len(in.Records))
	for index, record := range in.Records {
		data, err := proto.MarshalOptions{Deterministic: true}.Marshal(record)
		if err != nil {
			return "", fmt.Errorf("digest: %w", err)
		}
		records[index], err = proof.Decode(data)
		if err != nil {
			return "", fmt.Errorf("submission: %w", err)
		}
		if !proto.Equal(records[index].Scope, in.Scope) || records[index].Actor != in.Actor {
			return "", proof.ErrForbidden
		}
		fmt.Fprintf(hash, " %d:", len(data))
		hash.Write(data)
	}
	in.Records = records
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// Only a physical attempt owns a measurement. Consumers and judgments reference it by id.
type proofGraph struct {
	applications   map[*v1.ProofRecord_Request]proof.ApplicationEvidence
	writerLog      *slog.Logger
	writerGap      string
	writerKey      proof.StageKey
	writerOffering bool
	writerSettled  map[string]int64
	writerGates    []writerGate
	previousKey    proof.StageKey
	previousChecks map[string][]earlierReview
	stageOrder     map[string]int64 // first inventory write of each stage
	stageReviews   map[string]int64 // write of each review result
	batchBlobs     *proofBlobBatch
	inventory      map[string]bool
	owner          *stageOwner
	policy         *proof.StagePin
	runOp          string
	access         proof.Access
	reads          proofReadConfig
	historicalRun  bool
	tx             sqlcgen.DBTX
	q              *sqlcgen.Queries
	in             proof.Append
	delivery       *v1.DeliveryRecord
	pin            proof.Pin
	nodes          map[string]*proof.Record
	retired        map[string]bool
}

func proofReceipt(seq int64, digest string) proof.Receipt {
	return proof.Receipt{Sequence: seq, Snapshot: fmt.Sprintf("w:%d:%s", seq, proofHash([]byte(digest)))}
}

func (g *proofGraph) append(ctx context.Context, digest string) (proof.Receipt, error) {
	change := g.in.Scope.Change
	delivery, err := readDelivery(ctx, g.tx, &v1.DeliveryGetRequest{Change: change})
	if err != nil {
		return proof.Receipt{}, proofLookupError(err)
	}
	g.delivery = delivery
	if actorErr := g.actor(ctx, change); actorErr != nil {
		return proof.Receipt{}, actorErr
	}
	if g.owner != nil {
		if stageErr := g.checkStage(ctx, false); stageErr != nil {
			return proof.Receipt{}, stageErr
		}
	}
	prior, err := g.q.GetProofWrite(ctx, sqlcgen.GetProofWriteParams{ChangeID: change, WriteID: g.in.WriteID})
	if err == nil {
		if !strings.HasPrefix(prior.Digest, digest+":") {
			return proof.Receipt{}, proof.ErrConflict
		}
		return proofReceipt(prior.Seq, prior.Digest), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return proof.Receipt{}, fmt.Errorf("lookup write: %w", err)
	}
	last, err := g.q.LatestProofWrite(ctx, change)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return proof.Receipt{}, fmt.Errorf("lookup predecessor: %w", err)
	}
	if g.in.Previous != last.Seq {
		return proof.Receipt{}, proof.ErrStale
	}
	if g.owner == nil {
		if authorityErr := g.authority(ctx); authorityErr != nil {
			return proof.Receipt{}, authorityErr
		}
	}
	if loadErr := g.load(ctx); loadErr != nil {
		return proof.Receipt{}, loadErr
	}
	if stageErr := g.stage(ctx); stageErr != nil {
		return proof.Receipt{}, stageErr
	}
	return g.persist(ctx, digest)
}

func (g *proofGraph) persist(ctx context.Context, digest string) (proof.Receipt, error) {
	change := g.in.Scope.Change
	high, err := runHighWater(ctx, g.tx)
	if err != nil {
		return proof.Receipt{}, err
	}
	digest = fmt.Sprintf("%s:%d", digest, high)
	seq, err := g.q.InsertProofWrite(
		ctx,
		sqlcgen.InsertProofWriteParams{
			ChangeID:         change,
			WriteID:          g.in.WriteID,
			Digest:           digest,
			Previous:         g.in.Previous,
			DeliverySnapshot: g.delivery.Snapshot,
		},
	)
	if err != nil {
		return proof.Receipt{}, fmt.Errorf("write fence: %w", err)
	}
	for _, record := range g.in.Records {
		if saveErr := g.save(ctx, record, seq); saveErr != nil {
			return proof.Receipt{}, saveErr
		}
	}
	for _, record := range g.in.Records {
		if indexErr := g.index(ctx, record); indexErr != nil {
			return proof.Receipt{}, indexErr
		}
	}
	if wakeErr := g.wakeDelivery(ctx); wakeErr != nil {
		return proof.Receipt{}, wakeErr
	}
	return proofReceipt(seq, digest), nil
}

func proofLookupError(err error) error {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrNoContract) || errors.Is(err, ErrContractVersion) {
		return proof.ErrNotFound
	}
	return fmt.Errorf("proof lookup: %w", err)
}

func runHighWater(ctx context.Context, db sqlcgen.DBTX) (int64, error) {
	var high int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(source_ordinal),0) FROM evidence_runs`).
		Scan(&high); err != nil {
		return 0, fmt.Errorf("run watermark: %w", err)
	}
	return high, nil
}

func proofArm(message proto.Message) string {
	value := message.ProtoReflect()
	field := value.WhichOneof(value.Descriptor().Oneofs().Get(0))
	if field == nil {
		return ""
	}
	return string(field.Name())
}

func validOutcome(state v1.ProofRecord_Outcome) bool {
	_, ok := v1.ProofRecord_Outcome_name[int32(state)]
	return ok && state != v1.ProofRecord_OUTCOME_UNSPECIFIED
}

func (g *proofGraph) stage(ctx context.Context) error {
	for _, record := range g.in.Records {
		if strings.HasPrefix(record.Id, "legacy:") || record.Reason == "" || !validOutcome(record.State) ||
			record.GetSummary() != nil {
			return proof.ErrInvalid
		}
		for _, id := range record.SupersedesIds {
			prior := g.nodes[id]
			if prior == nil || prior.Scope.Change != record.Scope.Change || proofArm(prior) != proofArm(record) {
				return proof.ErrInvalid
			}
			if g.retired[id] {
				return proof.ErrStale
			}
			g.retired[id] = true
		}
	}
	for _, record := range g.in.Records {
		if g.nodes[record.Id] != nil {
			return proof.ErrConflict
		}
		g.nodes[record.Id] = record
	}
	return g.validateBatch(ctx)
}

type citedBlob struct {
	blob                proofBlob
	observation, output string
}

// Keep the first citation of each file so multiple failures always report
// the same output, in the order the records were checked.
type proofBlobBatch struct {
	seen    map[proofBlob]bool
	ordered []citedBlob
}

func (b *proofBlobBatch) include(blob proofBlob, observation, output string) {
	if !b.seen[blob] {
		b.seen[blob] = true
		b.ordered = append(b.ordered, citedBlob{blob, observation, output})
	}
}

func (g *proofGraph) validateBatch(ctx context.Context) error {
	// All graph copies in this append share one set of content addresses.
	// Resolve and authorize each reference independently, then verify the
	// bytes once per distinct file, digest and size before persisting.
	batch := &proofBlobBatch{seen: make(map[proofBlob]bool)}
	g.batchBlobs = batch
	g.applications = make(map[*v1.ProofRecord_Request]proof.ApplicationEvidence)
	defer func() {
		*batch = proofBlobBatch{}
		g.batchBlobs = nil
		g.applications = nil
	}()
	for _, record := range g.in.Records {
		for _, id := range record.SupersedesIds {
			if g.owner != nil && !g.owner.owns(id) {
				return proof.ErrForbidden
			}
			if !sameSubject(g.receiver(record), g.receiver(g.nodes[id])) {
				return proof.ErrForbidden
			}
		}
		if err := g.validate(ctx, record); err != nil {
			return fmt.Errorf("%s %q: %w", proofArm(record), record.Id, err)
		}
	}
	view := proofView{proofReadConfig: g.reads}
	for _, first := range batch.ordered {
		if err := view.copyBlob(first.blob, io.Discard); err != nil {
			return fmt.Errorf("observation %q output %q: %w", first.observation, first.output, err)
		}
	}
	return nil
}

func (g *proofGraph) receiver(record *proof.Record) *proofConsumer {
	if result := record.GetResult(); result != nil {
		record = g.nodes[result.DecisionId]
	}
	if decision := record.GetDecision(); decision != nil {
		record = g.nodes[decision.RequestRecordId]
	}
	switch {
	case record.GetObligation() != nil:
		return record.GetObligation().Consumer
	case record.GetExpectation() != nil:
		return record.GetExpectation().Consumer
	case record.GetLink() != nil:
		return record.GetLink().Receiver
	default:
		return record.GetRequest().GetReceiver()
	}
}

func (g *proofGraph) save(ctx context.Context, record *proof.Record, seq int64) error {
	data, err := proof.Encode(record)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	effective := record.Scope.Effective
	err = g.q.InsertProofRecord(
		ctx,
		sqlcgen.InsertProofRecordParams{
			ID:              record.Id,
			WriteSeq:        seq,
			Version:         proof.Version,
			Kind:            proofArm(record),
			RequestID:       record.RequestId,
			Contract:        effective.Contract,
			ContractVersion: effective.Version,
			Plan:            effective.Plan,
			Requirement:     g.receiver(record).GetRequirement(),
			RecordPb:        data,
		},
	)
	if err != nil {
		return fmt.Errorf("%w: insert record: %w", proof.ErrConflict, err)
	}
	return nil
}

func observationOutputs(obs *v1.ProofRecord_Observation) []*proofOutput {
	outputs := append([]*proofOutput(nil), obs.GetOutputs()...)
	for _, member := range obs.GetMembers() {
		outputs = append(outputs, member.GetOutputs()...)
	}
	return outputs
}

func (g *proofGraph) index(ctx context.Context, record *proof.Record) error {
	if link := record.GetLink(); link != nil {
		err := g.q.InsertProofLink(
			ctx,
			sqlcgen.InsertProofLinkParams{ID: record.Id, FromID: link.FromId, ToID: link.ToId, Relation: link.Relation},
		)
		if err != nil {
			return fmt.Errorf("%w: insert link: %w", proof.ErrConflict, err)
		}
	}
	seen := make(map[sqlcgen.InsertProofOutputParams]bool)
	for _, output := range observationOutputs(record.GetObservation()) {
		key := sqlcgen.InsertProofOutputParams{
			ObservationID: record.Id,
			Run:           output.Run,
			Kind:          output.Kind,
			Name:          output.Name,
		}
		if !seen[key] {
			if err := g.q.InsertProofOutput(ctx, key); err != nil {
				return fmt.Errorf("insert output: %w", err)
			}
			seen[key] = true
		}
	}
	return nil
}
