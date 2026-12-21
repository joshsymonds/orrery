package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ProofRunStore serializes ownership and graph mutations through the ledger writer.
type ProofRunStore struct{ Ledger *Store }

var _ proof.OwnershipStore = (*ProofRunStore)(nil)

type runMutation struct {
	*proofGraph
	auth    proof.RunAuthority
	fence   proof.Fence
	work    proof.RunWork
	created bool
}

func runGraph(db sqlcgen.DBTX, in proof.Append) *proofGraph {
	return &proofGraph{
		tx:      db,
		q:       sqlcgen.New(db),
		in:      in,
		nodes:   make(map[string]*proof.Record),
		retired: make(map[string]bool),
	}
}

// Recovery and live runs must be able to reopen the same settled witness
// artifacts. Supply the read configuration together with stage access.
func (s *ProofRunStore) graph(db sqlcgen.DBTX, in proof.Append, auth proof.RunAuthority) *proofGraph {
	g := runGraph(db, in)
	if auth.Access.Stage != (proof.StageKey{}) {
		g.access, g.reads = auth.Access, s.Ledger.proofReads
	}
	return g
}

// Bind side arguments as well as the immutable append to the Change's WriteID.
func (s *ProofRunStore) mutate(
	ctx context.Context,
	event proof.RunEvent,
	op string,
	arg any,
	apply func(*runMutation) error,
) (proof.Reservation, error) {
	key := event.Authority.Access.Stage
	if scopeErr := scopeRunWrite(key, &event.Write); scopeErr != nil {
		return proof.Reservation{}, scopeErr
	}
	digest, err := submissionDigest(&event.Write)
	if err != nil {
		return proof.Reservation{}, err
	}
	if batchErr := checkRunBatch(op, event.Write.Records); batchErr != nil {
		return proof.Reservation{}, batchErr
	}
	auth := event.Authority
	if auth.Isolation == "" || auth.Access.Principal.ID != event.Write.Actor {
		return proof.Reservation{}, proof.ErrForbidden
	}
	if accessErr := checkProofAccess(ctx, auth.Access, event.Write.Scope, nil); accessErr != nil {
		return proof.Reservation{}, accessErr
	}
	data, err := json.Marshal(
		[]any{op, digest, event.Fence, auth.Isolation, auth.Fresh, auth.FreshnessID, auth.Independent, arg},
	)
	if err != nil {
		return proof.Reservation{}, fmt.Errorf("encode run event: %w", err)
	}
	if prepErr := s.Ledger.prepareProofHistory(ctx, event.Write.Scope); prepErr != nil {
		return proof.Reservation{}, prepErr
	}
	var result proof.Reservation
	err = s.Ledger.writeDB(ctx, func(db sqlcgen.DBTX) error {
		mutation := &runMutation{proofGraph: s.graph(db, event.Write, auth), auth: auth, fence: event.Fence}
		mutation.runOp = op
		if key.Key() != "" {
			owner, decodeErr := decodeOwner(key)
			if decodeErr != nil {
				return decodeErr
			}
			mutation.owner = owner
		}
		receipt, writeErr := mutation.append(ctx, proofHash(data))
		if writeErr != nil {
			return writeErr
		}
		if commitErr := mutation.commitRun(ctx, receipt.Sequence, apply); commitErr != nil {
			return commitErr
		}
		result = proof.Reservation{Work: mutation.work, Created: mutation.created}
		return nil
	})
	if err != nil {
		return proof.Reservation{}, fmt.Errorf("%s proof run: %w", op, err)
	}
	return result, nil
}

func (mutation *runMutation) commitRun(ctx context.Context, seq int64, apply func(*runMutation) error) error {
	var prior proof.Fence
	err := mutation.tx.QueryRowContext(ctx, "SELECT work_id,generation FROM proof_run_events WHERE write_seq=$1", seq).
		Scan(&prior.WorkID, &prior.Generation)
	if err == nil {
		mutation.fence = prior
		if opErr := mutation.load(ctx); opErr != nil {
			return opErr
		}
		return mutation.readWork(ctx)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read run event: %w", err)
	}
	if mutation.runOp != "reserve" {
		if opErr := mutation.readWork(ctx); opErr != nil {
			return opErr
		}
		if mutation.work.State == "retired" || mutation.work.Completed != nil && mutation.runOp != "detach" {
			return proof.ErrStale
		}
		if mutation.runOp != "detach" && !proto.Equal(mutation.work.Source.Inputs.Receiver.Scope, mutation.in.Scope) {
			return proof.ErrForbidden
		}
	}
	if opErr := apply(mutation); opErr != nil {
		return opErr
	}
	id := fmt.Sprintf("%s:%q:%q", mutation.runOp, mutation.in.Scope.Change, mutation.in.WriteID)
	if opErr := mutation.exec(
		ctx,
		"INSERT INTO proof_run_events VALUES($1,$2,$3,$4)",
		id,
		mutation.fence.WorkID,
		mutation.fence.Generation,
		seq,
	); opErr != nil {
		return opErr
	}
	return mutation.readWork(ctx)
}

func (mutation *runMutation) exec(ctx context.Context, query string, args ...any) error {
	_, err := mutation.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update proof ownership: %w", err)
	}
	return nil
}

func (mutation *runMutation) endpoint(ctx context.Context, consumer *proofConsumer) error {
	if err := mutation.authorize(ctx, mutation.auth.Access, consumer.GetScope(), nil); err != nil {
		return err
	}
	graph := *mutation.proofGraph
	graph.in.Scope = consumer.Scope
	if err := graph.actor(ctx, consumer.Scope.Change); err != nil {
		return err
	}
	if err := graph.authority(ctx); err != nil {
		return err
	}
	return graph.consumer(ctx, consumer)
}

func (mutation *runMutation) record(id string) *proof.Record {
	for _, record := range mutation.in.Records {
		if record.Id == id {
			return record
		}
	}
	return nil
}

// The live index uses a digest and lookup checks these bytes exactly. Preserve
// requested inputs even when the resolver found a different physical manifest.
type reservationIdentity struct {
	Stage             string   `json:"stage,omitempty"`
	Requested         []byte   `json:"requested"`
	Actual            []byte   `json:"actual"`
	Unknowns          []string `json:"unknowns"`
	Members           []string `json:"members"`
	Contract          string   `json:"contract"`
	Snapshot          string   `json:"snapshot"`
	Host              string   `json:"host"`
	Authority         string   `json:"authority"`
	Pin               string   `json:"pin"`
	Freshness         string   `json:"freshness"`
	Private           string   `json:"private"`
	Policy            string   `json:"policy"`
	AuthorizedVersion int64    `json:"authorizedVersion"`
	AuthorizedPlan    int64    `json:"authorizedPlan"`
	Fresh             bool     `json:"fresh"`
}

func resolvedManifest(manifest *v1.ProofRecord_Manifest, members []string) bool {
	if manifest.GetDigest() == "" || manifest.Tree == "" || manifest.Coverage == nil ||
		len(manifest.Coverage.Gaps) != 0 {
		return false
	}
	for _, name := range members {
		if !slices.Contains(manifest.Coverage.Members, name) {
			return false
		}
	}
	for _, group := range [][]*v1.ProofRecord_Input{manifest.SelectionBases, manifest.Dependencies, manifest.Toolchain, manifest.Config, manifest.External, manifest.Environment, manifest.Sources} {
		for _, input := range group {
			if input.State != v1.ProofRecord_OUTCOME_SUCCEEDED || input.Identity == "" && input.Sha256 == "" ||
				input.Provenance == "" {
				return false
			}
		}
	}
	return true
}

func (mutation *runMutation) identity(ctx context.Context, set proof.MemberSet) (string, error) {
	in, ex := set.Inputs, set.Execution
	if err := mutation.checkSet(ctx, set); err != nil {
		return "", err
	}
	members := slices.Sorted(slices.Values(ex.Members))
	if members[0] == "" || len(slices.Compact(slices.Clone(members))) != len(members) {
		return "", proof.ErrInvalid
	}
	fresh, err := mutation.freshWork(ex)
	if err != nil {
		return "", err
	}
	policy, err := json.Marshal([]any{mutation.pin.Effective, mutation.pin.Overrides})
	if err != nil {
		return "", fmt.Errorf("encode reviewed policy: %w", err)
	}
	key := reservationIdentity{
		Stage:             mutation.auth.Access.Stage.Key(),
		Policy:            proofHash(policy),
		AuthorizedVersion: mutation.in.Scope.Authorized.Version,
		AuthorizedPlan:    mutation.in.Scope.Authorized.Plan,
		Members:           members,
		Unknowns:          in.Unknowns,
		Contract:          mutation.delivery.Contract,
		Snapshot:          mutation.in.Scope.DeliverySnapshot,
		Host:              mutation.pin.Host,
		Authority:         mutation.pin.Authority,
		Pin:               mutation.pin.GitObject,
		Fresh:             fresh,
		Freshness:         mutation.auth.FreshnessID,
	}
	if mutation.auth.Independent || len(in.Unknowns) > 0 || !resolvedManifest(in.Actual, members) {
		key.Private = set.RequestID
	}
	enc := proto.MarshalOptions{Deterministic: true}
	if key.Requested, err = enc.Marshal(in.Requested); err != nil {
		return "", fmt.Errorf("requested manifest: %w", err)
	}
	if key.Actual, err = enc.Marshal(in.Actual); err != nil {
		return "", fmt.Errorf("actual manifest: %w", err)
	}
	data, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("reservation: %w", err)
	}
	return string(data), nil
}

// Only the operation that owns a physical record may relax the corresponding
// graph constraint. Never extend that exception to siblings in its append.
func checkRunBatch(op string, records []*proof.Record) error {
	var attempts, observations, results int
	for _, record := range records {
		switch {
		case record.GetAttempt() != nil:
			attempts++
		case record.GetObservation() != nil:
			observations++
		case record.GetResult() != nil:
			results++
		}
	}
	if attempts > 1 || attempts == 1 && op != "start" || observations > 1 || observations == 1 && op != retainOp ||
		op == "complete" && results != 1 {
		return proof.ErrInvalid
	}
	return nil
}

func (mutation *runMutation) freshWork(ex *v1.ProofRecord_Execution) (bool, error) {
	fresh := mutation.auth.Fresh
	for _, consumer := range ex.Consumers {
		ob, work, err := mutation.obligation(consumer)
		if err != nil || !slices.Contains(ex.Members, work.Member) {
			return false, proof.ErrInvalid
		}
		fresh = fresh || ob.Scope.Fresh
	}
	if fresh && mutation.auth.FreshnessID == "" {
		return false, proof.ErrInvalid
	}
	return fresh, nil
}

const (
	proofRunning = "running"
	retainOp     = "retain"
	proofLost    = "lost"
)

func (mutation *runMutation) checkSet(ctx context.Context, set proof.MemberSet) error {
	in, ex := set.Inputs, set.Execution
	if ex.GetGeneration() != 1 || len(ex.Members) == 0 || in.Requested == nil {
		return proof.ErrInvalid
	}
	req := mutation.record(set.RequestID).GetRequest()
	if !proto.Equal(req.GetExecution(), ex) || !proto.Equal(req.GetReceiver(), in.Receiver) {
		return proof.ErrForbidden
	}
	manifest := in.Actual
	if manifest.GetDigest() == "" {
		manifest = in.Requested
	}
	stored, err := mutation.fullManifest(ctx, ex.ManifestId)
	if err != nil {
		return err
	}
	if !proto.Equal(stored.GetManifest(), manifest) {
		return proof.ErrIntegrity
	}
	return mutation.manifest(in.Requested)
}

func scopeRunWrite(key proof.StageKey, write *proof.Append) error {
	if key != (proof.StageKey{}) {
		if key.Key() == "" || write.WriteID == "" {
			return proof.ErrInvalid
		}
		write.WriteID = stageWritePrefix + key.Key() + "/" + write.WriteID
	} else if strings.HasPrefix(write.WriteID, stageWritePrefix) {
		return proof.ErrForbidden
	}
	return nil
}
