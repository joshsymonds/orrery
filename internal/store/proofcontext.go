package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	contextDependencies = "dependencies"
	contextCoverage     = "coverage"
	contextGates        = "gates"
	contextHistory      = "history"
	deliveryKey         = "delivery"
)

type contextEntry = v1.ProofsGetResponse_Entry
type projectReader interface {
	ProofProject(context.Context, ChangeRow, *v1.ProofsGetResponse_Identity, string) ([]*contextEntry, error)
}

type projectKey struct{ change, candidate string }

type projectInput struct {
	epic       ChangeRow
	resolution string
}

type projectPlan struct {
	reader  projectReader
	inputs  map[projectKey]projectInput
	records []string
}

func (p *projectPlan) matches(other *projectPlan) bool {
	return slices.Equal(p.records, other.records) && reflect.DeepEqual(p.inputs, other.inputs)
}

func (p *projectPlan) resolve(ctx context.Context, section string) (map[projectKey][]*contextEntry, error) {
	results := make(map[projectKey][]*contextEntry, len(p.inputs))
	for key, input := range p.inputs {
		head := &v1.ProofsGetResponse_Identity{Candidate: key.candidate, Resolution: input.resolution}
		entries, err := p.reader.ProofProject(ctx, input.epic, head, section)
		if ctx.Err() != nil {
			return nil, fmt.Errorf("resolve context: %w", ctx.Err())
		}
		if err != nil {
			return nil, fmt.Errorf("resolve context: %w", err)
		}
		results[key] = entries
	}
	return results, nil
}

type contextFacts struct {
	staleProjects int
	liveProject   bool
	graph         proofGraph
	entries       []*contextEntry
	charged       map[string]bool
}

// Read the immutable prefix once. Only dependency and coverage pages need
// manifest fields omitted from the compact history. The index still determines
// membership and order, and a reference outside the prefix uses the fenced lookup.
func (view *proofView) contextRecords(ctx context.Context, rows []proofEntry) (map[string]*proof.Record, error) {
	nodes := make(map[string]*proof.Record, len(rows))
	if len(rows) > 0 && rows[len(rows)-1].seq != 0 {
		if err := view.contextHistory(ctx); err != nil {
			return nil, err
		}
	}
	view.authorized = make(map[string]bool)
	// The walk also visits protected endpoints outside this root. Only index
	// members enter nodes, so an external reference cannot become a local fact.
	seen := make(map[string]*proof.Record, len(rows))
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("read proof context: %w", err)
		}
		var err error
		if row.run != "" {
			nodes[row.id], err = view.priorRun(ctx, row)
		} else {
			nodes[row.id], err = view.record(ctx, row.id, seen)
		}
		if err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

func (view *proofView) contextHistory(ctx context.Context) error {
	key := view.root.Effective
	history, err := view.history.through(ctx, view.tx, key.GetContract(), view.high, true)
	if err != nil {
		return err
	}
	view.historyByID = make(map[string]*proof.Record, len(history))
	for _, item := range history {
		view.historyByID[item.record.Id] = item.record
	}
	switch view.req.GetContext().Section {
	case contextDependencies, contextCoverage:
		return view.contextManifests(ctx)
	default:
		return nil
	}
}

func (view *proofView) contextManifests(ctx context.Context) (err error) {
	key := view.root.Effective
	rows, err := view.tx.QueryContext(ctx, "SELECT r.record_pb"+proofRecordRoot+" AND r.kind='manifest'",
		view.high, key.GetContract(), key.GetVersion(), key.GetPlan(), view.root.Change)
	if err != nil {
		return fmt.Errorf("load context manifests: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return fmt.Errorf("read context manifest: %w", err)
		}
		record, decodeErr := proof.Decode(data)
		if decodeErr != nil {
			return fmt.Errorf("decode context manifest: %w", decodeErr)
		}
		view.historyByID[record.Id] = record
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list context manifests: %w", err)
	}
	return nil
}

func (view *proofView) contextPage(ctx context.Context, page *v1.ProofsGetResponse) (*v1.ProofsGetResponse, error) {
	selector := view.req.GetContext()
	switch selector.Section {
	case deliveryKey:
		return view.deliveryPage(ctx, page)
	case "index",
		"claims",
		"comparisons",
		contextDependencies,
		contextGates,
		contextCoverage,
		"observations",
		contextHistory,
		"applicability",
		"invalidation":
	default:
		return nil, proof.ErrUnavailable
	}
	all := *view
	all.offset = 0
	all.req = proto.CloneOf(view.req)
	all.req.Requirement = ""
	rows, err := all.entries(ctx, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	nodes, err := view.contextRecords(ctx, rows)
	if err != nil {
		return nil, err
	}
	facts := contextFacts{
		graph:   proofGraph{tx: view.tx, q: view.q, nodes: nodes},
		charged: map[string]bool{},
	}
	for _, row := range rows {
		if projectErr := facts.projectRecord(ctx, view, row); projectErr != nil {
			return nil, projectErr
		}
	}
	if facts.staleProjects > 0 && !facts.liveProject {
		return nil, proof.ErrStale
	}
	if len(view.projects.inputs) != 0 && view.results == nil {
		// Focus and continuation digests require the complete page.
		return page, nil
	}
	return view.contextSlice(page, facts.entries)
}

func (f *contextFacts) projectRecord(ctx context.Context, view *proofView, row proofEntry) error {
	record := f.graph.nodes[row.id]
	consumer := f.graph.receiver(record)
	section := view.req.GetContext().Section
	attempt := record.GetAttempt()
	if obs := record.GetObservation(); obs != nil {
		attempt = f.graph.nodes[obs.AttemptId].GetAttempt()
	}
	if attempt != nil {
		consumer = attemptConsumer(attempt, view.req.Requirement)
		if consumer == nil {
			return nil
		}
	}
	if consumer == nil {
		consumer = &proofConsumer{Scope: record.Scope, Requirement: row.requirement}
	}
	if view.req.Requirement != "" && consumer.Requirement != "" && consumer.Requirement != view.req.Requirement {
		return nil
	}
	if record.GetObligation() != nil && slices.Contains([]string{"comparisons", contextGates}, section) {
		if err := f.project(ctx, view, consumer, record.Id); err != nil {
			if !errors.Is(err, errPastReceiver) {
				return err
			}
			f.staleProjects++
			f.entries = append(
				f.entries,
				&contextEntry{
					Consumer:     consumer,
					RelatedKeys:  []string{record.Id},
					Availability: v1.ProofRecord_OUTCOME_UNAVAILABLE,
					Reason:       errPastReceiver.Error(),
				},
			)
			return nil
		}
		f.liveProject = true
	}
	if section == contextHistory && record.GetObservation() != nil {
		return f.history(ctx, record, consumer, attempt)
	}
	f.add(section, record, consumer)
	return nil
}

// A history read checks the recorded run and instruments against the observation.
// It produces only a cost. It cannot assign an old attempt to a live task slot.
func (f *contextFacts) measuredCost(
	ctx context.Context,
	record *proof.Record,
	attempt *v1.ProofRecord_Attempt,
) (*v1.ProofRecord_Cost, error) {
	obs := record.GetObservation()
	if len(attempt.GetConsumers()) == 0 || attempt.Host == "" || attempt.ManifestId != obs.ManifestId ||
		attempt.AttemptId != obs.AttemptId || attempt.Run == "" && attempt.Capture == "" && attempt.Check == "" {
		return nil, proof.ErrIntegrity
	}
	for _, consumer := range attempt.Consumers {
		if !proto.Equal(consumer.Scope, record.Scope) {
			return nil, proof.ErrForbidden
		}
	}
	graph := f.graph
	graph.in.Scope = record.Scope
	var physical physicalProof
	if err := graph.recordedRun(ctx, attempt, &physical); err != nil {
		return nil, err
	}
	if err := graph.checkInstruments(ctx, attempt, &physical); err != nil {
		return nil, err
	}
	if err := physical.measurement(obs); err != nil {
		return nil, err
	}
	if obs.Cost == nil && physical.cpu.Valid {
		return &v1.ProofRecord_Cost{
			MeasuredBy: "physical attempt " + attempt.AttemptId,
			CpuMicros:  proto.Int64(physical.cpu.Int64),
		}, nil
	}
	return obs.Cost, nil
}

// Bind changing project facts (including the stored base and conflict rounds) in addition
// to the immutable record and run watermarks in the snapshot.
func (view *proofView) sectionDigest(entries []*contextEntry) (string, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(&v1.ProofsGetResponse_ContextPage{Entries: entries})
	if err != nil {
		return "", fmt.Errorf("encode context: %w", err)
	}
	digest := proofHash(data)
	if view.offset != 0 && view.contextDigest != digest {
		return "", proof.ErrStale
	}
	return digest, nil
}

func (view *proofView) focusIndex(focus, digest string, count int) (int, error) {
	value, err := view.verify(focus, true)
	position, bound, _ := strings.Cut(value, ":")
	i, parseErr := strconv.Atoi(position)
	if err != nil || parseErr != nil || bound != digest || i < 0 || i >= count {
		return 0, proof.ErrStale
	}
	return i, nil
}

func (view *proofView) contextSlice(
	page *v1.ProofsGetResponse,
	selected []*contextEntry,
) (*v1.ProofsGetResponse, error) {
	digest, err := view.sectionDigest(selected)
	if err != nil {
		return nil, err
	}
	// Only issue keys for returned entries. A focus carries its absolute index,
	// authenticated against the same section, snapshot and digest as before.
	query := *view
	query.req = proto.CloneOf(view.req)
	query.req.GetContext().Focus = ""
	query.req.PageSize = 0
	start := view.offset
	if focus := view.req.GetContext().Focus; focus != "" {
		i, focusErr := query.focusIndex(focus, digest, len(selected))
		if focusErr != nil {
			return nil, focusErr
		}
		start = int64(i)
		selected = selected[i : i+1]
	}
	size := int64(view.req.PageSize)
	if size == 0 {
		size = 25
	}
	if view.offset > int64(len(selected)) {
		return nil, proof.ErrStale
	}
	selected = selected[view.offset:]
	if int64(len(selected)) > size {
		next, tokenErr := view.token(strconv.FormatInt(view.offset+size, 10)+":"+digest, true)
		if tokenErr != nil {
			return nil, tokenErr
		}
		page.Continuation = next
		selected = selected[:size]
	}
	for i, entry := range selected {
		key, keyErr := query.token(fmt.Sprintf("%d:%s", start+int64(i), digest), true)
		if keyErr != nil {
			return nil, keyErr
		}
		entry.Key = key
		if entry.Availability == 0 {
			entry.Availability = v1.ProofRecord_OUTCOME_SUCCEEDED
		}
	}
	page.Context = &v1.ProofsGetResponse_ContextPage{Availability: v1.ProofRecord_OUTCOME_SUCCEEDED, Entries: selected}
	if len(selected) == 0 {
		page.Context.Availability = v1.ProofRecord_OUTCOME_UNAVAILABLE
		page.Context.Reason = "No recorded facts for this selection"
	}
	return page, nil
}

// A previously authorized record can outlive its task or stage. Identify
// that record without using it to read project data or suppress a live sibling.
var errPastReceiver = errors.New("receiver is stale; no current project evidence for this record")

func (f *contextFacts) project(
	ctx context.Context,
	view *proofView,
	consumer *proofConsumer,
	recordID string,
) error {
	graph := &f.graph
	graph.in.Scope = consumer.Scope
	delivery, err := readDelivery(
		ctx,
		proofReader{view.tx, view.proofReadConfig.history},
		&v1.DeliveryGetRequest{Change: consumer.Scope.Change},
	)
	if err != nil {
		return err
	}
	graph.delivery = delivery
	graph.owner = nil
	if authErr := graph.contextAuthority(ctx, consumer, recordID); authErr != nil {
		if errors.Is(authErr, proof.ErrStale) {
			return errPastReceiver
		}
		return authErr
	}
	epic, err := readEpic(ctx, view.q, consumer.Scope.Change)
	if err != nil {
		return err
	}
	// contextAuthority checks Scope.Base against the agreement and pin.
	// MoveEpicBase can advance the checkout used for live comparisons.
	if epic.Repository != consumer.Scope.Repository || epic.Host != graph.pin.Host {
		return proof.ErrStale
	}
	reader, ok := view.access.Authorizer.(projectReader)
	if !ok {
		return nil
	}
	// Deduplicate Git work, but bind every live receiver to the read.
	key := projectKey{epic.ID, consumer.Scope.Candidate}
	plan := &view.projects
	if plan.inputs == nil {
		plan.reader = reader
		plan.inputs = make(map[projectKey]projectInput)
	}
	plan.records = append(plan.records, recordID)
	if _, found := plan.inputs[key]; !found {
		input, inputErr := view.projectInput(ctx, epic, key.candidate)
		if inputErr != nil {
			return inputErr
		}
		plan.inputs[key] = input
	}
	for _, entry := range view.results[key] {
		clone := proto.CloneOf(entry)
		clone.Consumer = consumer
		f.entries = append(f.entries, clone)
	}
	return nil
}

func (view *proofView) projectInput(ctx context.Context, epic ChangeRow, candidate string) (projectInput, error) {
	// Pass only the anchors and declarations we revalidate. Unrelated changes
	// such as a new activity timestamp must not invalidate a comparison.
	input := projectInput{epic: ChangeRow{
		ID: epic.ID, Repository: epic.Repository, Host: epic.Host,
		Base: epic.Base, StoredBase: epic.StoredBase, Gates: epic.Gates, DoneGates: epic.DoneGates,
	}}
	rounds, err := readIntegrateRounds(ctx, view.q, epic.ID)
	if err != nil {
		return projectInput{}, err
	}
	for _, round := range rounds {
		if round.Head == candidate {
			input.resolution += fmt.Sprintf(
				"T%d round %d %s: %s\n",
				round.Task,
				round.Round,
				round.Verdict,
				round.Explanation,
			)
		}
	}
	return input, nil
}

func (f *contextFacts) add(section string, record *proof.Record, consumer *proofConsumer) {
	entry := &contextEntry{Consumer: consumer, RelatedKeys: []string{record.Id}}
	ob, manifest, obs := record.GetObligation(), record.GetManifest(), record.GetObservation()
	switch section {
	case "index":
		entry.Fact = &v1.ProofsGetResponse_Entry_Identity{
			Identity: &v1.ProofsGetResponse_Identity{Candidate: record.Scope.Candidate, Tree: manifest.GetTree()},
		}
		entry.Reason = proofArm(record)
	case "claims":
		if ob == nil {
			return
		}
		entry.Fact = &v1.ProofsGetResponse_Entry_Claim{
			Claim: &v1.ProofsGetResponse_Claim{
				Id:        consumer.Requirement,
				Text:      ob.Claim,
				Agreement: record.Scope.Effective,
				Source:    record.Id,
			},
		}
	case contextDependencies:
		f.inputs(entry, manifest)
		return
	case contextGates:
		if ob == nil {
			return
		}
		d := f.graph.nodes[ob.DeclarationId].GetDeclaration()
		entry.Fact = &v1.ProofsGetResponse_Entry_Gate{
			Gate: &v1.ProofsGetResponse_Gate{
				Name:        ob.Recipe,
				Version:     d.GetSha256(),
				Declaration: d,
				Obligations: []*v1.ProofRecord_Obligation{ob},
			},
		}
	case contextCoverage:
		coverage := manifest.GetCoverage()
		if obs != nil {
			coverage = obs.Coverage
		}
		if coverage == nil {
			return
		}
		entry.Fact = &v1.ProofsGetResponse_Entry_Coverage{Coverage: coverage}
	default:
		f.evidence(section, record, entry)
		return
	}
	f.entries = append(f.entries, entry)
}

func (f *contextFacts) inputs(entry *contextEntry, manifest *v1.ProofRecord_Manifest) {
	for _, inputs := range [][]*v1.ProofRecord_Input{manifest.GetSelectionBases(), manifest.GetDependencies(), manifest.GetSources(), manifest.GetToolchain(), manifest.GetConfig(), manifest.GetEnvironment(), manifest.GetExternal()} {
		for _, input := range inputs {
			state := input.State
			if state == 0 {
				state = v1.ProofRecord_OUTCOME_UNKNOWN
			}
			f.entries = append(
				f.entries,
				&contextEntry{
					Consumer:     entry.Consumer,
					RelatedKeys:  entry.RelatedKeys,
					Fact:         &v1.ProofsGetResponse_Entry_Dependency{Dependency: input},
					Availability: state,
					Reason:       input.Provenance,
				},
			)
		}
	}
}

func (f *contextFacts) evidence(section string, record *proof.Record, entry *contextEntry) {
	switch section {
	case "observations":
		if !isObservationDetail(record) {
			return
		}
		entry.Fact = &v1.ProofsGetResponse_Entry_Record{Record: record}
	case "applicability":
		if record.GetDecision().GetApplicability() == nil && record.GetResult().GetApplicability() == nil &&
			record.GetRequest().GetApplicability() == nil {
			return
		}
		entry.Fact = &v1.ProofsGetResponse_Entry_Record{Record: record}
	case "invalidation":
		applicable := record.GetDecision().GetApplicability()
		if len(record.SupersedesIds) == 0 && len(applicable.GetDifferences()) == 0 &&
			(applicable == nil || applicable.Applicable == v1.ProofRecord_OUTCOME_SUCCEEDED) {
			return
		}
		entry.RelatedKeys = append(entry.RelatedKeys, record.SupersedesIds...)
		entry.Fact = &v1.ProofsGetResponse_Entry_Invalidation{
			Invalidation: &v1.ProofsGetResponse_Invalidation{
				RecordId:    record.Id,
				Differences: applicable.GetDifferences(),
				Reason:      record.Reason,
			},
		}
	default:
		return
	}
	f.entries = append(f.entries, entry)
}

func (f *contextFacts) history(
	ctx context.Context, record *proof.Record, consumer *proofConsumer, attempt *v1.ProofRecord_Attempt,
) error {
	obs := record.GetObservation()
	entry := &contextEntry{Consumer: consumer, RelatedKeys: []string{record.Id}}
	cost, err := f.measuredCost(ctx, record, attempt)
	if err != nil {
		if !errors.Is(err, proof.ErrStale) && !errors.Is(err, proof.ErrNotFound) &&
			!errors.Is(err, proof.ErrIntegrity) {
			return err
		}
		entry.Availability = v1.ProofRecord_OUTCOME_UNAVAILABLE
	}

	entry.RelatedKeys = append(entry.RelatedKeys, obs.AttemptId, obs.ManifestId)
	history := &v1.ProofsGetResponse_History{
		ObservationId: record.Id,
		ManifestId:    obs.ManifestId,
		Outcome:       record.State,
		GateVersion:   f.graph.nodes[obs.ManifestId].GetManifest().GetDeclarationSha256(),
	}
	var failures []string
	if obs.GetExitCode() != 0 {
		failures = append(failures, fmt.Sprintf("exit %d", obs.GetExitCode()))
	}
	for _, member := range obs.Members {
		if member.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
			failures = append(failures, member.Name+" "+member.State.String()+" "+member.Reason)
		}
	}
	history.Failure = strings.Join(failures, "\n")
	entry.Reason = fmt.Sprintf(
		"attempt %s run %s check %s host %s",
		obs.AttemptId,
		attempt.GetRun(),
		attempt.GetCheck(),
		attempt.GetHost(),
	)
	switch {
	case err != nil:
		entry.Reason += "; cost unavailable: " + err.Error()
	case cost == nil || cost.MeasuredBy == "":
		entry.Reason += "; cost unavailable"
	case f.charged[obs.AttemptId]:
		entry.Reason += "; already counted"
	default:
		history.Cost = cost
		f.charged[obs.AttemptId] = true
	}
	entry.Reason += "; recorded measurement at " + record.Scope.Candidate
	if consumer.Task != "" {
		entry.Reason += fmt.Sprintf(" for %s v%d try %d", consumer.Task, consumer.TaskVersion, consumer.TaskTry)
	}
	entry.Reason += "; check applicability before reuse"
	entry.Fact = &v1.ProofsGetResponse_Entry_History{History: history}
	f.entries = append(f.entries, entry)
	return nil
}

func attemptConsumer(attempt *v1.ProofRecord_Attempt, requirement string) *proofConsumer {
	for _, receiver := range attempt.Consumers {
		if requirement == "" || receiver.Requirement == requirement {
			return receiver
		}
	}
	return nil
}

func isObservationDetail(record *proof.Record) bool {
	return record.GetObservation() != nil || record.GetAttempt() != nil || record.GetSummary() != nil ||
		record.GetResult() != nil
}

// The root authorization covers the entire Plan only on a joint read.
func (view *proofView) deliveryPage(ctx context.Context, page *v1.ProofsGetResponse) (*v1.ProofsGetResponse, error) {
	if view.root.Change != "" {
		return nil, proof.ErrForbidden
	}
	high, err := view.q.ProofHighWater(ctx)
	if err != nil {
		return nil, fmt.Errorf("read delivery proof fence: %w", err)
	}
	runs, err := runHighWater(ctx, view.tx)
	if err != nil {
		return nil, err
	}
	if high != view.high || runs != view.runs {
		return nil, proof.ErrStale
	}
	key := view.root.Effective
	delivery, err := readDelivery(
		ctx,
		proofReader{view.tx, view.proofReadConfig.history},
		&v1.DeliveryGetRequest{
			Contract:    key.Contract,
			Version:     key.Version,
			Plan:        key.Plan,
			Requirement: view.req.Requirement,
		},
	)
	if err != nil {
		return nil, err
	}
	var entries []*contextEntry
	for _, requirement := range delivery.Requirements {
		claim := &v1.ProofsGetResponse_Claim{
			Agreement: key,
			Id:        requirement.Id,
			Text:      requirement.Claim,
			Source:    delivery.Snapshot,
		}
		entries = append(
			entries,
			&contextEntry{
				Fact: &v1.ProofsGetResponse_Entry_Claim{Claim: claim},
				Reason: strings.TrimSpace(
					requirement.Verdict.GetVerdict() + " " + requirement.Verdict.GetReason(),
				),
				RelatedKeys: requirement.Verdict.GetRuns(),
			},
		)
		for _, item := range requirement.Evidence {
			entries = append(entries, deliveryEntry(item, key, delivery.Snapshot))
		}
	}
	return view.contextSlice(page, entries)
}

func deliveryEntry(item *v1.DeliveryProof, key *proofRevisionKey, snapshot string) *contextEntry {
	entry := &contextEntry{
		Consumer: &proofConsumer{
			Requirement: item.Requirement,
			Task:        item.Task,
			Phase:       item.Phase,
			Scope: &proofScope{
				Change:           item.Change,
				Candidate:        item.Revision,
				Target:           item.Target,
				Effective:        key,
				DeliverySnapshot: snapshot,
			},
		},
		RelatedKeys: []string{item.Run},
		Reason:      strings.TrimSpace(item.Verdict + " " + item.Reason + " " + item.InapplicableReason),
	}
	if !item.Applicable {
		entry.Availability = v1.ProofRecord_OUTCOME_NOT_APPLICABLE
	}
	if item.Specification != "" &&
		(item.Phase == jointObservation || item.Phase == localObservation || item.Phase == regressionDisposition || item.Phase == afterObservation) {
		entry.RelatedKeys = append(entry.RelatedKeys, item.Specification)
	}

	if item.Phase == evidence.PhaseGreen || item.Phase == evidence.PhaseRed {
		entry.Consumer.Scope.Effective = &proofRevisionKey{
			Contract: key.Contract,
			Plan:     item.Plan,
			Version:  item.Version,
		}
		entry.RelatedKeys = []string{fmt.Sprintf("legacy:%X:%X", item.Run, item.Requirement)}
	}
	return entry
}

// contextAuthority runs after the reader has authorized the record. A live
// composition can be ahead of the epic candidate. Only its own registered
// write may use the stage's authority for inspection.
func (g *proofGraph) contextAuthority(ctx context.Context, c *proofConsumer, id string) error {
	err := g.authority(ctx)
	if err == nil {
		err = g.consumer(ctx, c)
	}
	if !errors.Is(err, proof.ErrStale) && !errors.Is(err, proof.ErrForbidden) {
		return err
	}
	var write string
	if lookup := g.tx.QueryRowContext(ctx, `SELECT w.write_id FROM proof_records r JOIN proof_writes w ON r.write_seq=w.seq WHERE r.id=$1 AND w.change_id=$2`, id, c.Scope.Change).
		Scan(&write); lookup != nil {
		return err
	}
	path, ok := strings.CutPrefix(write, stageWritePrefix)
	if !ok {
		return err
	}
	stage, _, _ := strings.Cut(path, "/")
	owner, lookup := g.contextOwner(ctx, c.Scope, stage)
	if lookup != nil {
		return lookup
	}
	g.owner = owner
	if check := g.authority(ctx); check != nil {
		return check
	}
	if check := g.checkBinding(false); check != nil {
		return check
	}
	if check := g.liveOwner(ctx); check != nil {
		return check
	}
	if check := g.registration(ctx, false); check != nil {
		return check
	}
	return g.consumer(ctx, c)
}

func (g *proofGraph) contextOwner(ctx context.Context, scope *proofScope, stage string) (owner *stageOwner, err error) {
	epic, err := g.q.GetEpic(ctx, scope.Change)
	if err != nil {
		return nil, proofLookupError(err)
	}
	if policyErr := g.loadPolicy(ctx, epic.Host); policyErr != nil {
		return nil, policyErr
	}
	if g.policy == nil {
		return nil, proof.ErrStale
	}
	policy, err := g.policy.Policy(&g.pin)
	if err != nil {
		return nil, fmt.Errorf("context policy: %w", err)
	}
	rows, err := g.tx.QueryContext(
		ctx,
		`SELECT identity_json FROM proof_activations WHERE change_id=$1 AND candidate=$2 AND retired_reason IS NULL`,
		scope.Change,
		scope.Candidate,
	)
	if err != nil {
		return nil, fmt.Errorf("context registration: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var data []byte
		if scanErr := rows.Scan(&data); scanErr != nil {
			return nil, fmt.Errorf("context activation: %w", scanErr)
		}
		candidate, lookup := registeredContext(data, policy, scope, stage)
		if !errors.Is(lookup, proof.ErrNotFound) {
			return candidate, lookup
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("context registrations: %w", err)
	}
	return nil, proof.ErrStale
}

func registeredContext(data []byte, policy proof.StagePolicy, scope *proofScope, stage string) (*stageOwner, error) {
	var spec proof.ActivationSpec
	if json.Unmarshal(data, &spec) != nil {
		return nil, proof.ErrIntegrity
	}
	a, freezeErr := proof.FreezeActivation(spec)
	if freezeErr != nil {
		return nil, proof.ErrIntegrity
	}
	for _, binding := range policy.Bindings {
		key := proof.StageKey{Activation: a, Stage: binding.Stage, Gate: binding.Gate}
		if key.Key() != stage {
			continue
		}
		candidate := &stageOwner{key: key, spec: spec}
		if !proto.Equal(candidate.scope(), scope) {
			return nil, proof.ErrForbidden
		}
		return candidate, nil
	}
	return nil, proof.ErrNotFound
}
