package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type proofReadConfig struct {
	declarations *proof.DeclarationCache
	history      *proofHistoryCache
	key          []byte
	blobs        string
}

func newProofReadConfig(dir string) proofReadConfig {
	return proofReadConfig{
		declarations: new(proof.DeclarationCache),
		history:      new(proofHistoryCache),
		key:          []byte(rand.Text()),
		blobs:        filepath.Join(dir, "evidence", "blobs"),
	}
}

type proofView struct {
	proofReadConfig
	tx                      *sql.Tx
	q                       *sqlcgen.Queries
	access                  proof.Access
	req                     *v1.ProofsGetRequest
	root                    *proofScope
	high, runs, offset      int64
	snapshot, contextDigest string
	projects                projectPlan
	// Owned by a single context read transaction, never shared with a continuation
	// or the second read after Git.
	historyByID map[string]*proof.Record
	authorized  map[string]bool
	assigned    map[string]assignedProofs
	results     map[projectKey][]*contextEntry
}

func checkProofAccess(ctx context.Context, access proof.Access, scope *proofScope, out *proofOutput) error {
	if access.Authorizer == nil || access.Principal.Kind == "" || access.Principal.ID == "" || scope == nil {
		return proof.ErrForbidden
	}
	if err := access.Authorizer.AuthorizeProof(ctx, access.Principal, scope, out); err != nil {
		return fmt.Errorf("%w: %w", proof.ErrForbidden, err)
	}
	return nil
}

// checkProofScope is checkProofAccess for a ScopeAuthorizer, asked for the scope alone. The caller passes the same
// authorizer as access.Authorizer.
func checkProofScope(
	ctx context.Context,
	access proof.Access,
	scope *proofScope,
	auth proof.ScopeAuthorizer,
) error {
	if auth == nil || access.Principal.Kind == "" || access.Principal.ID == "" || scope == nil {
		return proof.ErrForbidden
	}
	if err := auth.AuthorizeProofScope(ctx, access.Principal, scope); err != nil {
		return fmt.Errorf("%w: %w", proof.ErrForbidden, err)
	}
	return nil
}

// ReadProofs authorizes and resolves a page in one read transaction. When the
// page needs Git, release the reader before calling the fleet (dispatch itself
// needs a reader), then rebuild the page with fresh authority at the same fence.
func (s *Store) ReadProofs(
	ctx context.Context,
	access proof.Access,
	req *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if err := proof.CheckVersion(req.GetVersion()); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	if err := proofSelectors(req); err != nil {
		return nil, err
	}
	first := proofView{proofReadConfig: s.proofReads, access: access, req: req}
	page, err := s.readProofPage(ctx, &first)
	if err != nil || len(first.projects.inputs) == 0 {
		return page, err
	}
	results, err := first.projects.resolve(ctx, req.GetContext().Section)
	if err != nil {
		return nil, err
	}
	next := proofView{proofReadConfig: s.proofReads, access: access, req: req,
		high: first.high, runs: first.runs, results: results}
	page, err = s.readProofPage(ctx, &next)
	if err != nil {
		return nil, err
	}
	if first.snapshot != next.snapshot || !proto.Equal(first.root, next.root) ||
		!first.projects.matches(&next.projects) {
		return nil, proof.ErrStale
	}
	return page, nil
}

func (s *Store) readProofPage(ctx context.Context, view *proofView) (*v1.ProofsGetResponse, error) {
	reader := s.read
	if view.req.GetContext() != nil {
		reader = s.contextRead
	}
	tx, err := reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin proof read: %w", err)
	}
	view.tx, view.q = tx, sqlcgen.New(tx)
	ctx, release := s.bindProofTx(ctx, tx)
	defer release()
	page, err := view.read(ctx)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end proof read: %w", err)
	}
	return page, nil
}

func proofSelectors(req *v1.ProofsGetRequest) error {
	key := req.GetContract()
	if req.GetDesign() == "" && req.GetChange() == "" && key.GetContract() == "" {
		return proof.ErrInvalid
	}
	if key.GetVersion() < 0 || key.GetPlan() < 0 || req.Continuation != "" && req.Snapshot == "" {
		return proof.ErrInvalid
	}
	return proofSelector(req)
}

func proofSelector(req *v1.ProofsGetRequest) error {
	switch req.Selector.(type) {
	case nil:
		return nil
	case *v1.ProofsGetRequest_Context:
		if req.GetContext().GetSection() != "" {
			return nil
		}
	case *v1.ProofsGetRequest_Links:
		if req.GetLinks().GetRecordId() != "" {
			return nil
		}
	case *v1.ProofsGetRequest_LinkId:
		if req.GetLinkId() != "" {
			return nil
		}
	case *v1.ProofsGetRequest_RecordId:
		if req.GetRecordId() != "" {
			return nil
		}
	case *v1.ProofsGetRequest_Artifact:
		if req.GetArtifact().GetObservationId() != "" && validOutputKey(req.GetArtifact().GetOutput()) {
			return nil
		}
	}
	return proof.ErrInvalid
}

func (v *proofView) read(ctx context.Context) (*v1.ProofsGetResponse, error) {
	if err := v.resolve(ctx); err != nil {
		return nil, err
	}
	if err := v.fence(ctx); err != nil {
		return nil, err
	}
	if err := v.authorizeRoot(ctx); err != nil {
		return nil, err
	}
	page := &v1.ProofsGetResponse{Version: proof.Version, Snapshot: v.snapshot, State: v1.ProofRecord_OUTCOME_SUCCEEDED}
	if v.req.GetContext() != nil {
		return v.contextPage(ctx, page)
	}
	if selector := v.req.GetArtifact(); selector != nil {
		data, err := v.artifact(ctx, selector)
		if err != nil {
			return nil, err
		}
		page.Artifact = data
		return page, nil
	}
	if err := v.page(ctx, page); err != nil {
		return nil, err
	}
	return page, nil
}

func (v *proofView) resolve(ctx context.Context) error {
	req := v.req
	key := req.GetContract()
	root := &v1.DeliveryGetRequest{
		Change:   req.GetChange(),
		Design:   req.GetDesign(),
		Contract: key.GetContract(),
		Version:  key.GetVersion(),
		Plan:     key.GetPlan(),
	}
	v.root = &proofScope{Change: root.Change}
	if root.Change != "" {
		epic, err := v.q.GetEpic(ctx, root.Change)
		if err != nil {
			return proofLookupError(err)
		}
		v.root.Repository = epic.Repository
	}
	id, err := deliveryRoot(ctx, v.tx, root)
	if root.Change != "" && errors.Is(err, ErrNoContract) {
		return nil
	}
	if err != nil {
		return proofLookupError(err)
	}
	listing, err := readContractListing(ctx, v.q, id)
	if err != nil {
		return proofLookupError(err)
	}
	delivery := &v1.DeliveryRecord{Contract: id, Version: listing.Version}
	if root.Version != 0 {
		delivery.Version = root.Version
	}
	if err = readDeliveryPlan(ctx, v.tx, root, delivery); err != nil {
		return proofLookupError(err)
	}
	if delivery.Plan == nil && root.Version != 0 {
		return proof.ErrNotFound
	}
	design, err := contractDesignOf(ctx, v.q, id)
	if err != nil {
		return err
	}
	v.root.Design = designOrID(design, id)
	v.root.Effective = &proofRevisionKey{Contract: id, Version: delivery.Version, Plan: delivery.Plan.GetRevision()}
	return nil
}

// Even an empty index is a protected answer. For a joint root check all its actual members.
func (v *proofView) authorizeRoot(ctx context.Context) (err error) {
	if v.root.Change != "" {
		return checkProofAccess(ctx, v.access, v.root, nil)
	}
	key := v.root.Effective
	rows, err := v.tx.QueryContext(
		ctx,
		`SELECT d.change_id,e.repository FROM delivery_changes d JOIN epics e ON d.change_id=e.id
 WHERE d.contract=$1 AND d.version=$2 AND d.revision=$3`,
		key.Contract,
		key.Version,
		key.Plan,
	)
	if err != nil {
		return fmt.Errorf("proof membership: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var members []*proofScope
	for rows.Next() {
		member := proto.CloneOf(v.root)
		if err = rows.Scan(&member.Change, &member.Repository); err != nil {
			return fmt.Errorf("read proof member: %w", err)
		}
		members = append(members, member)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("proof members: %w", err)
	}
	for _, member := range members {
		if checkProofAccessErr := checkProofAccess(ctx, v.access, member, nil); checkProofAccessErr != nil {
			return checkProofAccessErr
		}
	}
	if len(members) == 0 {
		return proof.ErrNotFound
	}
	return nil
}

func (v *proofView) token(value string, cursor bool) (string, error) {
	req := proto.CloneOf(v.req)
	req.Continuation = ""
	if cursor {
		req.Snapshot = v.snapshot
	} else {
		req.Snapshot = ""
		req.PageSize = 0
		req.Selector = nil
		req.Requirement = ""
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("proof selector: %w", err)
	}
	mac := hmac.New(sha256.New, v.key)
	recipient := v.access.Principal
	if v.access.PromptSession != "" {
		recipient.ID = v.access.PromptSession
	}
	fmt.Fprintf(mac, "%q %q %t %q %q", recipient.Kind, recipient.ID, cursor, value, data)
	return value + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (v *proofView) verify(token string, cursor bool) (string, error) {
	value, _, _ := strings.Cut(token, ".")
	want, err := v.token(value, cursor)
	if err != nil {
		return "", err
	}
	if !hmac.Equal([]byte(token), []byte(want)) {
		return "", proof.ErrStale
	}
	return value, nil
}

func (v *proofView) fence(ctx context.Context) error {
	var err error
	key := v.root.Effective
	switch snapshot := v.req.Snapshot; {
	case snapshot == "" && v.results != nil:
		// Keep the original record and run watermarks, but resolve the live plan again.
	case snapshot == "":
		v.high, err = v.q.ProofHighWater(ctx)
		if err != nil {
			return fmt.Errorf("read proof fence: %w", err)
		}
		v.runs, err = runHighWater(ctx, v.tx)
		if err != nil {
			return err
		}
	case strings.HasPrefix(snapshot, "w:"):
		if receiptErr := v.receipt(ctx, snapshot); receiptErr != nil {
			return receiptErr
		}
	default:
		value, verifyErr := v.verify(snapshot, false)
		if verifyErr != nil {
			return verifyErr
		}
		var version, plan int64
		if _, err = fmt.Sscanf(value, "%d:%d:%d:%d", &v.high, &v.runs, &version, &plan); err != nil {
			return proof.ErrStale
		}
		if key != nil {
			key.Version, key.Plan = version, plan
		}
	}
	value := fmt.Sprintf("%d:%d:%d:%d", v.high, v.runs, key.GetVersion(), key.GetPlan())
	v.snapshot, err = v.token(value, false)
	if err != nil {
		return err
	}
	return v.resumeProofPage()
}

func (v *proofView) resumeProofPage() error {
	var err error
	if v.req.Continuation != "" {
		cursor, verifyErr := v.verify(v.req.Continuation, true)
		if verifyErr != nil {
			return verifyErr
		}
		if v.req.GetContext() != nil {
			cursor, v.contextDigest, _ = strings.Cut(cursor, ":")
		}
		v.offset, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || v.offset <= 0 {
			return proof.ErrStale
		}
	}
	return nil
}

func (v *proofView) receipt(ctx context.Context, snapshot string) error {
	if _, err := fmt.Sscanf(snapshot, "w:%d:", &v.high); err != nil {
		return proof.ErrStale
	}
	var digest, change, contract string
	var version, plan int64
	err := v.tx.QueryRowContext(ctx, `SELECT w.digest,w.change_id,r.contract,r.contract_version,r.plan FROM proof_writes w
 JOIN proof_records r ON w.seq=r.write_seq WHERE w.seq=$1 LIMIT 1`, v.high).
		Scan(&digest, &change, &contract, &version, &plan)
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("proof receipt: %w", err)
	}
	if proofReceipt(v.high, digest).Snapshot != snapshot || contract != v.root.Effective.GetContract() ||
		v.root.Change != "" && v.root.Change != change {
		return proof.ErrStale
	}
	requested := v.req.GetContract()
	if requested.GetVersion() != 0 && requested.Version != version ||
		requested.GetPlan() != 0 && requested.Plan != plan {
		return proof.ErrStale
	}
	v.root.Effective.Version, v.root.Effective.Plan = version, plan
	_, watermark, _ := strings.Cut(digest, ":")
	v.runs, err = strconv.ParseInt(watermark, 10, 64)
	if err != nil {
		return proof.ErrIntegrity
	}
	return nil
}

const proofRecordRoot = ` FROM proof_records r JOIN proof_writes w ON w.seq=r.write_seq
 WHERE w.seq<=$1 AND r.contract=$2 AND r.contract_version=$3 AND r.plan=$4 AND ($5='' OR w.change_id=$5)`

// The second branch projects the original run and its filing-time delivery link.
const proofIndexSQL = `SELECT * FROM (
 SELECT r.id,w.seq,'' AS run,r.requirement AS req,'','','','','','',''` + proofRecordRoot + `
 UNION ALL
 SELECT 'legacy:'||upper(encode(convert_to(e.id,'UTF8'),'hex'))||':'||upper(encode(convert_to(COALESCE(d.requirement,''),'UTF8'),'hex')),0,e.id,COALESCE(d.requirement,''),
 e.epic,p.repository,e.item,e.phase,e.revision,COALESCE(d.target,''),e.spec
 FROM evidence_runs e JOIN epics p ON p.id=e.epic
 LEFT JOIN delivery_proofs d ON d.run=e.id AND d.change_id=e.epic
 WHERE e.source_ordinal<=$6 AND ($5='' OR e.epic=$5) AND
 ((d.contract=$2 AND d.version=$3 AND d.plan=$4) OR (d.run IS NULL AND e.epic=$5))
 ) WHERE ($7='' OR req=$7) AND ($8='' OR id=$8) ORDER BY seq,id LIMIT $9 OFFSET $10`

type proofEntry struct {
	id, run, requirement                               string
	seq                                                int64
	change, repository, item, phase, candidate, target string
	spec                                               string
}

func (v *proofView) entries(ctx context.Context, limit int64) (entries []proofEntry, err error) {
	key := v.root.Effective
	id := v.req.GetRecordId() + v.req.GetLinkId() + v.req.GetArtifact().GetObservationId()
	if links := v.req.GetLinks(); links != nil {
		id = links.RecordId
	}
	rows, err := v.tx.QueryContext(
		ctx,
		proofIndexSQL,
		v.high,
		key.GetContract(),
		key.GetVersion(),
		key.GetPlan(),
		v.root.Change,
		v.runs,
		v.req.Requirement,
		id,
		limit,
		v.offset,
	)
	if err != nil {
		return nil, fmt.Errorf("proof index: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var entry proofEntry
		if err = rows.Scan(&entry.id, &entry.seq, &entry.run, &entry.requirement,
			&entry.change, &entry.repository, &entry.item, &entry.phase, &entry.candidate, &entry.target,
			&entry.spec); err != nil {
			return nil, fmt.Errorf("proof entry: %w", err)
		}
		entries = append(entries, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list proofs: %w", err)
	}
	if id != "" && len(entries) == 0 {
		return nil, proof.ErrNotFound
	}
	return entries, nil
}

func (v *proofView) neighbors(
	ctx context.Context,
	links *v1.ProofsGetRequest_Neighborhood,
	limit int64,
) (entries []proofEntry, err error) {
	anchor := *v
	anchor.offset = 0
	selected, err := anchor.entries(ctx, 1)
	if err != nil {
		return nil, err
	}
	if _, err = anchor.entry(ctx, selected[0]); err != nil {
		return nil, err
	}
	rows, err := v.tx.QueryContext(ctx, `SELECT l.id FROM proof_links l JOIN proof_records r ON r.id=l.id
 WHERE r.write_seq<=$1 AND (($2 AND l.to_id=$3) OR (NOT $2 AND l.from_id=$3)) ORDER BY l.id LIMIT $4 OFFSET $5`, v.high, links.Reverse, links.RecordId, limit, v.offset)
	if err != nil {
		return nil, fmt.Errorf("proof links: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var entry proofEntry
		if err = rows.Scan(&entry.id); err != nil {
			return nil, fmt.Errorf("link: %w", err)
		}
		entries = append(entries, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("links: %w", err)
	}
	return entries, nil
}

func (v *proofView) page(ctx context.Context, page *v1.ProofsGetResponse) error {
	const defaultSize = 25
	limit := int64(v.req.PageSize)
	if limit == 0 {
		limit = defaultSize
	}
	var entries []proofEntry
	var err error
	if links := v.req.GetLinks(); links != nil {
		entries, err = v.neighbors(ctx, links, limit+1)
	} else {
		entries, err = v.entries(ctx, limit+1)
	}
	if err != nil {
		return err
	}
	if int64(len(entries)) > limit {
		page.Continuation, err = v.token(strconv.FormatInt(v.offset+limit, 10), true)
		if err != nil {
			return err
		}
		entries = entries[:limit]
	}
	for _, entry := range entries {
		record, readErr := v.entry(ctx, entry)
		if readErr != nil {
			return readErr
		}
		if v.req.GetLinkId() != "" && record.GetLink() == nil {
			return proof.ErrNotFound
		}
		if v.req.Selector == nil && record.GetSummary() == nil {
			record.Payload = &v1.ProofRecord_Summary_{
				Summary: &v1.ProofRecord_Summary{Kind: proofArm(record), Title: entry.requirement},
			}
		}
		page.Records = append(page.Records, record)
	}
	return nil
}

func (v *proofView) entry(ctx context.Context, entry proofEntry) (*proof.Record, error) {
	if entry.run != "" {
		return v.priorRun(ctx, entry)
	}
	return v.record(ctx, entry.id, make(map[string]*proof.Record))
}

func (v *proofView) priorRun(ctx context.Context, entry proofEntry) (*proof.Record, error) {
	scope := &proofScope{Change: entry.change, Repository: entry.repository, Candidate: entry.candidate}
	if entry.requirement != "" {
		scope.Effective = v.root.Effective
		scope.Design = v.root.Design
		scope.Target = entry.target
	}
	if checkProofAccessErr := v.authorizeRecord(ctx, scope); checkProofAccessErr != nil {
		return nil, checkProofAccessErr
	}
	title := fmt.Sprintf("%s %s %s %s", entry.run, entry.item, entry.phase, entry.requirement)
	if entry.requirement != "" && entry.item == "T1" {
		note, err := v.runNote(ctx, entry)
		if err != nil {
			return nil, err
		}
		if note != "" {
			title += " (" + note + ")"
		}
	}
	return &proof.Record{
		Id:            entry.id,
		Scope:         scope,
		Version:       proof.Version,
		State:         v1.ProofRecord_OUTCOME_UNKNOWN,
		Uncertainties: []string{"No recorded proof manifest, slot or independent judgments"},
		Payload: &v1.ProofRecord_Summary_{
			Summary: &v1.ProofRecord_Summary{
				Kind:  "legacy_run",
				Title: title,
			},
		},
	}, nil
}

// runNote says when a run the assignment links to this Requirement was accepted for another one or as support. Each
// Change's proofs are read once for the page.
func (v *proofView) runNote(ctx context.Context, entry proofEntry) (string, error) {
	assigned, read := v.assigned[entry.change]
	if !read {
		found, err := readAssignedProofs(ctx, v.tx, entry.change)
		if err != nil {
			return "", err
		}
		if v.assigned == nil {
			v.assigned = make(map[string]assignedProofs)
		}
		assigned = found[entry.change]
		v.assigned[entry.change] = assigned
	}
	note, _, err := assigned.note(entry.spec, entry.requirement)
	return note, err
}

// The principal and transaction are fixed. Reuse only an identical scope's
// successful metadata check. Byte authorization always goes through the policy.
func (v *proofView) authorizeRecord(ctx context.Context, scope *proofScope) error {
	if v.authorized == nil || scope == nil {
		return checkProofAccess(ctx, v.access, scope, nil)
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(scope)
	if err != nil {
		return fmt.Errorf("encode proof scope: %w", err)
	}
	if v.authorized[string(data)] {
		return nil
	}
	if accessErr := checkProofAccess(ctx, v.access, scope, nil); accessErr != nil {
		return accessErr
	}
	v.authorized[string(data)] = true
	return nil
}

func (v *proofView) lookupRecord(ctx context.Context, id string) (*proof.Record, error) {
	if cached := v.historyByID[id]; cached != nil {
		// Never expose shared history to a caller or a policy.
		return proto.CloneOf(cached), nil
	}
	row, err := v.q.GetProofRecord(ctx, sqlcgen.GetProofRecordParams{ID: id, Snapshot: v.high})
	if err != nil {
		return nil, proofLookupError(err)
	}
	record, err := proof.Decode(row.RecordPb)
	if err != nil {
		return nil, fmt.Errorf("stored record: %w", err)
	}
	return record, nil
}

func (v *proofView) record(ctx context.Context, id string, seen map[string]*proof.Record) (*proof.Record, error) {
	if record := seen[id]; record != nil {
		return record, nil
	}
	record, err := v.lookupRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	if checkProofAccessErr := v.authorizeRecord(ctx, record.Scope); checkProofAccessErr != nil {
		return nil, checkProofAccessErr
	}
	seen[id] = record
	for _, ref := range protectedReferences(record) {
		if ref != "" {
			if _, err = v.record(ctx, ref, seen); err != nil {
				return nil, err
			}
		}
	}
	return record, nil
}

// Operations inherit the visibility of their request, including any shared sources.
func protectedReferences(record *proof.Record) []string {
	req := record.GetRequest()
	ids := append([]string(nil), req.GetReview().GetObservationIds()...)
	return append(ids,
		record.GetLink().GetFromId(),
		record.GetLink().GetToId(),
		record.GetDecision().GetRequestRecordId(),
		record.GetResult().GetDecisionId(),
		req.GetApplicability().GetObservationId(),
		req.GetReview().GetApplicabilityId(),
	)
}

func validOutputKey(out *proofOutput) bool {
	if out.GetRun() == "" {
		return false
	}
	switch out.Kind {
	case "artifact":
		return out.Name != ""
	case "log", "stderr":
		return out.Name == ""
	default:
		return false
	}
}

type proofBlob struct {
	name, hash string
	size       int64
}

func resolveOutput(run EvidenceRun, out *proofOutput) (proofBlob, error) {
	var blob proofBlob
	if !validOutputKey(out) || out.Run != run.ID {
		return blob, proof.ErrInvalid
	}
	switch out.Kind {
	case "log":
		blob = proofBlob{run.LogHash + ".log", run.LogHash, run.LogBytes}
	case "stderr":
		blob = proofBlob{run.StderrHash + ".log", run.StderrHash, run.StderrBytes}
	case "artifact":
		for _, a := range run.Artifacts {
			if a.Path == out.Name && a.State == "kept" {
				blob = proofBlob{a.Blob, a.Hash, a.Size}
				break
			}
		}
	}
	if blob.hash == "" {
		return blob, proof.ErrNotFound
	}
	if out.Sha256 != blob.hash || out.Size == nil || out.GetSize() != blob.size {
		return blob, proof.ErrIntegrity
	}
	return blob, nil
}

// outputKey is the identity an output is linked by: the run, kind and name it names.
type outputKey struct{ run, kind, name string }

// outputIndex maps each outputKey to the first output of an observation that carries it.
type outputIndex map[outputKey]*proofOutput

// indexOutputs indexes the outputs of one observation, as observationOutputs lists them, once for every link checked
// against it.
func indexOutputs(outputs []*proofOutput) outputIndex {
	index := make(outputIndex, len(outputs))
	for _, out := range outputs {
		key := outputKey{out.Run, out.Kind, out.Name}
		if _, seen := index[key]; !seen {
			index[key] = out
		}
	}
	return index
}

// linked returns the output of obs that key names, checked against key and obs. It is linkedOutput over an index.
func (index outputIndex) linked(obs *v1.ProofRecord_Observation, key *proofOutput) (*proofOutput, error) {
	out, found := index[outputKey{key.Run, key.Kind, key.Name}]
	if !found {
		return nil, proof.ErrForbidden
	}
	if key.Sha256 != "" && key.Sha256 != out.Sha256 || key.Size != nil && key.GetSize() != out.GetSize() {
		return nil, proof.ErrIntegrity
	}
	if out.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		(obs.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED && obs.Integrity != v1.ProofRecord_OUTCOME_MIXED) {
		return nil, proof.ErrIntegrity
	}
	return out, nil
}

func linkedOutput(obs *v1.ProofRecord_Observation, key *proofOutput) (*proofOutput, error) {
	return indexOutputs(observationOutputs(obs)).linked(obs, key)
}

func (v *proofView) artifact(ctx context.Context, selector *v1.ProofsGetRequest_ArtifactSelector) ([]byte, error) {
	entries, err := v.entries(ctx, 1)
	if err != nil {
		return nil, err
	}
	record, err := v.entry(ctx, entries[0])
	if err != nil {
		return nil, err
	}
	return v.bytes(ctx, record, selector.Output)
}

func (v *proofView) bytes(ctx context.Context, record *proof.Record, key *proofOutput) ([]byte, error) {
	var data bytes.Buffer
	if err := v.copyOutput(ctx, record, key, &data); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// Authorization verifies the bytes without materializing large profiles.
// Artifact responses and command witnesses still receive their exact bytes.
func (v *proofView) copyOutput(ctx context.Context, record *proof.Record, key *proofOutput, dst io.Writer) error {
	out, err := linkedOutput(record.GetObservation(), key)
	if err != nil {
		return err
	}
	return v.copyLinked(ctx, record, out, nil, dst)
}

// copyLinked is copyOutput for out, the output linkedOutput returned for its key. run is the evidence run out names when
// the caller already loaded it in this read transaction, and nil to load it here. Every output is authorized, checked
// against its run and blob, and hashed on its own; only the run read is shared.
func (v *proofView) copyLinked(
	ctx context.Context,
	record *proof.Record,
	out *proofOutput,
	run *EvidenceRun,
	dst io.Writer,
) error {
	if checkProofAccessErr := checkProofAccess(ctx, v.access, record.Scope, out); checkProofAccessErr != nil {
		return checkProofAccessErr
	}
	blob, err := v.outputBlob(ctx, record, out, run)
	if err != nil {
		return err
	}
	return v.copyBlob(blob, dst)
}

func (v *proofView) outputBlob(
	ctx context.Context,
	record *proof.Record,
	out *proofOutput,
	run *EvidenceRun,
) (proofBlob, error) {
	if run == nil {
		loaded, err := taskRunOf(ctx, v.q, out.Run)
		if err != nil {
			return proofBlob{}, proofLookupError(err)
		}
		run = &loaded
	}
	if run.Epic != record.Scope.Change || run.Revision != record.Scope.Candidate {
		return proofBlob{}, proof.ErrIntegrity
	}
	blob, err := resolveOutput(*run, out)
	if err != nil {
		return proofBlob{}, err
	}
	if filepath.Base(blob.name) != blob.name || !strings.HasPrefix(blob.name, blob.hash) {
		return proofBlob{}, proof.ErrIntegrity
	}
	return blob, nil
}

func (v *proofView) copyBlob(blob proofBlob, dst io.Writer) error {
	file, err := os.OpenInRoot(v.blobs, blob.name)
	if err != nil {
		return proof.ErrUnavailable
	}
	hash := sha256.New()
	n, readErr := io.Copy(io.MultiWriter(dst, hash), file)
	if errors.Join(readErr, file.Close()) != nil {
		return proof.ErrUnavailable
	}
	if n != blob.size || fmt.Sprintf("%x", hash.Sum(nil)) != blob.hash {
		return proof.ErrIntegrity
	}
	return nil
}

// AuthorizeProofArtifact also guards unnamed stdout and stderr through the original run endpoint.
func (s *Store) AuthorizeProofArtifact(ctx context.Context, access proof.Access, key *proofOutput) error {
	if !validOutputKey(key) {
		return proof.ErrInvalid
	}
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin output guard: %w", err)
	}
	v := proofView{proofReadConfig: s.proofReads, tx: tx, q: sqlcgen.New(tx), access: access}
	ctx, release := s.bindProofTx(ctx, tx)
	defer release()
	if err = v.guard(ctx, key); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("end output guard: %w", err)
	}
	return nil
}

// An attempt can precede its output index. A gathered run can also alias another brief's capture.
func (v *proofView) unlinked(ctx context.Context, run sqlcgen.EvidenceRun) (err error) {
	rows, err := v.tx.QueryContext(
		ctx,
		`SELECT r.record_pb FROM proof_records r JOIN proof_writes w ON r.write_seq=w.seq
 WHERE w.change_id=$1 AND r.kind='attempt'`,
		run.Epic,
	)
	if err != nil {
		return fmt.Errorf("run links: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return fmt.Errorf("attempt: %w", err)
		}
		record, decodeErr := proof.Decode(data)
		if decodeErr != nil || record.GetAttempt() == nil {
			return proof.ErrIntegrity
		}
		attempt := record.GetAttempt()
		if attempt.Run == run.ID || run.Capture != "" && attempt.Capture == run.Capture {
			return proof.ErrForbidden
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("run links: %w", err)
	}
	return nil
}

func (v *proofView) guard(ctx context.Context, key *proofOutput) error {
	run, err := v.q.GetEvidenceRun(ctx, key.Run)
	if err != nil {
		return proofLookupError(err)
	}
	outputs, err := v.q.ProofOutputsForRun(ctx, key.Run)
	if err != nil {
		return fmt.Errorf("output guard: %w", err)
	}
	if len(outputs) == 0 {
		return v.unlinked(ctx, run)
	}
	v.high, err = v.q.ProofHighWater(ctx)
	if err != nil {
		return fmt.Errorf("output fence: %w", err)
	}
	for _, output := range outputs {
		if output.Kind != key.Kind || output.Name != key.Name {
			continue
		}
		record, readErr := v.record(ctx, output.ObservationID, make(map[string]*proof.Record))
		if readErr != nil {
			return readErr
		}
		return v.copyOutput(ctx, record, key, io.Discard)
	}
	return proof.ErrForbidden
}
