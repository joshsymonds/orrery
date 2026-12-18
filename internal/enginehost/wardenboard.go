package enginehost

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	runsPart       = "runs"
	peaksPart      = "peaks"
	waitingState   = "waiting"
	journalState   = "journal"
	runningState   = "running"
	completedState = "completed"
	heldState      = "held"
	argvPart       = "argv"
	guidancePart   = "guidance"
	rulingPart     = "ruling"
	dumpPart       = "dump"
	outcomePart    = "outcome"
)

func (view *signalView) join(work []store.SignalWork) error {
	for _, wait := range view.cut.Waiting {
		entry := &v1.WardenEntry{
			Request: wait.Request,
			Project: wait.Project,
			State:   waitingState,
			Machine: cmp.Or(wait.ReasonOn, wait.Expected.Machine),
			Reason:  cmp.Or(wait.MemberRejection, string(wait.Reason)),
			SinceMs: unixMilliOf(wait.Since),
		}
		row := &signalRow{
			entry:   entry,
			argv:    wait.Command,
			request: view.cut.Requests[wait.Request],
			source:  GuidanceSource{Host: wait.RepositoryHost, Repository: wait.Repository},
			epic:    wait.Epic,
		}
		view.rows = append(view.rows, row)
	}
	for _, run := range view.cut.Running {
		key := view.cut.Attempts[run.Grant]
		if run.Grant == "" || view.byGrant[run.Grant] != nil || key.GrantID != "" && key.GrantID != run.Grant {
			return signalDenied()
		}
		entry := &v1.WardenEntry{
			Request: key.RequestID,
			Grant:   run.Grant,
			Attempt: key.AttemptID,
			Project: run.Project,
			State:   runningState,
			Machine: run.Machine,
			SinceMs: unixMilliOf(run.Since),
		}
		row := &signalRow{
			entry:     entry,
			argv:      run.Command,
			request:   view.cut.Requests[entry.Request],
			source:    GuidanceSource{Host: run.RepositoryHost, Repository: run.Repository},
			epic:      run.Epic,
			task:      run.Task,
			kind:      string(run.Kind),
			workspace: run.Workspace,
		}
		view.rows = append(view.rows, row)
		view.byGrant[entry.Grant] = row
	}
	for _, hold := range view.cut.Status.Holds {
		view.rows = append(
			view.rows,
			&signalRow{
				entry: &v1.WardenEntry{
					State:   heldState,
					Machine: hold.Host,
					Reason:  hold.Member,
					SinceMs: unixMilliOf(hold.Since),
				},
			},
		)
	}
	for _, item := range work {
		if err := view.joinWork(item); err != nil {
			return err
		}
	}
	return view.bindRequests()
}

func (view *signalView) bindRequests() error {
	for _, record := range view.cut.Pending {
		for _, row := range view.rows {
			if !row.earlier && row.entry.Request == record.GetRequestId() && row.entry.Request != "" {
				row.applyRecord(record)
			}
		}
	}
	for _, row := range view.rows {
		if err := row.bindRequest(); err != nil {
			return err
		}
	}
	return nil
}

func (row *signalRow) bindRequest() error {
	req, entry := row.request, row.entry
	if req == nil {
		return nil
	}
	project := req.GetProvenance().GetProject()
	if req.GetRequestId() != entry.Request || project != "" && project != entry.Project {
		return signalDenied()
	}
	entry.Minimum = req.GetMinimum()
	if len(row.argv) == 0 {
		row.argv = req.GetArgv()
	}
	if entry.Feedback == nil && (req.GetSubmitted() != nil || req.GetEstimate() != nil) {
		entry.Feedback = &fleetv1.FleetFeedback{
			RequestId:  entry.Request,
			GrantId:    entry.Grant,
			AttemptId:  entry.Attempt,
			Submitted:  req.GetSubmitted(),
			Estimate:   req.GetEstimate(),
			Provenance: req.GetProvenance(),
		}
	}
	return nil
}

func signalProject(req *fleetv1.FleetRequest) string {
	project := req.GetProvenance().GetProject()
	for _, key := range req.GetKeys() {
		if project == "" {
			project = key.GetRepository()
		}
		if key.GetRepository() != project {
			return ""
		}
	}
	return project
}

func signalAttempts(work store.SignalWork) []store.SignalAttempt {
	req := work.Request
	attempts := slices.Clone(work.Attempts)
	superseded := map[string]bool{}
	for _, record := range work.Records {
		superseded[record.GetSupersedesRecordId()] = true
	}
	for _, record := range work.Records {
		if superseded[record.GetRecordId()] {
			continue
		}
		if execution := record.GetAttempt(); execution != nil {
			attempts = append(
				attempts,
				store.SignalAttempt{
					Key: fleet.AttemptKey{
						RequestID: req.GetRequestId(),
						AttemptID: record.GetRecordId(),
						GrantID:   execution.GetGrantId(),
						LeaseID:   execution.GetLeaseId(),
					},
				},
			)
		}
	}
	if len(attempts) == 0 {
		attempts = []store.SignalAttempt{{Key: fleet.AttemptKey{RequestID: req.GetRequestId()}}}
	}
	return attempts
}

func (view *signalView) joinWork(work store.SignalWork) error {
	req := work.Request
	project := signalProject(req)
	if project == "" || req.GetRequestId() == "" {
		return signalDenied()
	}
	// The broker may know only the grant and request. Reserve its row for the
	// last occurrence in store ordinal (or journal sequence) order, not the first stop.
	attempts := signalAttempts(work)
	last := make(map[string]int)
	for i, attempt := range attempts {
		last[attempt.Key.GrantID] = i
	}
	for i, attempt := range attempts {
		row, err := view.bindAttempt(req, project, attempt.Key, i == last[attempt.Key.GrantID])
		if err != nil {
			return err
		}
		if attempt.Feedback != nil {
			row.entry.Feedback = attempt.Feedback
			row.entry.State = completedState
		}
		row.journal(work.Records)
		if validateErr := view.validateFeedback(row); validateErr != nil {
			return validateErr
		}
	}
	return nil
}

func (view *signalView) existingRow(key fleet.AttemptKey, latest bool) *signalRow {
	if key.GrantID != "" {
		if latest {
			return view.byGrant[key.GrantID]
		}
		return nil
	}
	for _, candidate := range view.rows {
		entry := candidate.entry
		if entry.Request == key.RequestID && entry.Grant == "" && entry.Attempt == "" {
			return candidate
		}
	}
	return nil
}

func (view *signalView) bindAttempt(
	req *fleetv1.FleetRequest,
	project string,
	key fleet.AttemptKey,
	latest bool,
) (*signalRow, error) {
	row := view.existingRow(key, latest)
	if row == nil {
		// A durable request or unfinished attempt can outlive the broker
		// entry. Keep it queryable for reconciliation, without inventing demand.
		row = &signalRow{
			entry: &v1.WardenEntry{
				Grant:   key.GrantID,
				State:   journalState,
				Project: project,
				SinceMs: req.GetArrived().AsTime().UnixMilli(),
			},
		}
		view.rows = append(view.rows, row)
		if key.GrantID != "" && latest {
			view.byGrant[key.GrantID] = row
		} else if key.GrantID != "" {
			row.earlier = true
			view.prior[key.GrantID] = append(view.prior[key.GrantID], row)
		}
	}
	entry := row.entry
	if key.RequestID != req.GetRequestId() || entry.Project != project ||
		!view.matchesGrant(row, key) || !row.matchesRequest(req) {
		return nil, signalDenied()
	}
	entry.Request = key.RequestID
	entry.Attempt = key.AttemptID
	row.request = req
	return row, nil
}

func (view *signalView) matchesGrant(row *signalRow, key fleet.AttemptKey) bool {
	if !matches(row.entry.Attempt, key.AttemptID) {
		return false
	}
	if row.earlier || len(view.prior[key.GrantID]) == 0 {
		return true
	}
	// On reuse the grant already has a durable request. Identical argv alone
	// cannot authenticate a different request or override an explicit live key.
	live := view.cut.Attempts[key.GrantID]
	return matches(row.entry.Request, key.RequestID) && matches(row.request.GetRequestId(), key.RequestID) &&
		matches(live.LeaseID, key.LeaseID) && (live.Ordinal == 0 || live.Ordinal == key.Ordinal)
}

// Broker queue numbers are transient. Only a broker-only (not yet bound)
// grant may acquire its durable request ID, and only for the same work.
func (row *signalRow) matchesRequest(req *fleetv1.FleetRequest) bool {
	if len(row.argv) != 0 && len(req.GetArgv()) != 0 && !slices.Equal(row.argv, req.GetArgv()) {
		return false
	}
	if live := row.request.GetProvenance(); live != nil {
		stored := req.GetProvenance()
		// The broker applies history and floors before BeginSized persists the grant.
		if row.entry.State == waitingState && stored != nil && row.entry.Request == req.GetRequestId() {
			stored = proto.CloneOf(stored)
			stored.Sizing, stored.SizingSources = live.Sizing, live.SizingSources
		}
		if !proto.Equal(live, stored) {
			return false
		}
	}
	e := row.entry
	return e.Request == "" || e.Request == req.GetRequestId() ||
		e.Grant != "" && e.Attempt == "" && len(row.argv) > 0 && slices.Equal(row.argv, req.GetArgv())
}

func (view *signalView) validateFeedback(row *signalRow) error {
	entry := row.entry
	feedback := entry.Feedback
	if feedback == nil {
		return view.locate(row)
	}
	if feedback.GetRequestId() != entry.Request || feedback.GetGrantId() != entry.Grant ||
		feedback.GetAttemptId() != entry.Attempt ||
		(feedback.GetReadings() != nil && feedback.GetReadings().GetAttemptId() != entry.Attempt) {
		return signalDenied()
	}
	if p := feedback.GetProvenance(); p != nil &&
		(p.GetProject() != entry.Project || p.GetSession() != row.request.GetProvenance().GetSession()) {
		return signalDenied()
	}
	if err := row.bindReadings(feedback.GetReadings()); err != nil {
		return err
	}
	return view.locate(row)
}

func (row *signalRow) bindReadings(readings *fleetv1.FleetReadings) error {
	machine := readings.GetMachine()
	for _, sample := range []*fleetv1.FleetSample{readings.GetScope(), readings.GetDestinationMax()} {
		if sample.GetMachine() != nil && !proto.Equal(sample.GetMachine(), machine) {
			return signalDenied()
		}
	}
	if machine != nil {
		if row.destination != nil && !proto.Equal(machine, row.destination) {
			return signalDenied()
		}
		row.destination = machine
	}
	return nil
}

// Resolve a journal destination only through the exact authenticated incarnation.
// A reused display name does not identify the same execution.
func (view *signalView) locate(row *signalRow) error {
	if row.destination == nil {
		return nil
	}
	name := row.entry.Machine
	for host, sample := range view.cut.Samples {
		if !proto.Equal(sample.GetMachine(), row.destination) {
			continue
		}
		if name != "" && name != host {
			return signalDenied()
		}
		name = host
	}
	if sample := view.cut.Samples[name]; sample != nil && !proto.Equal(sample.GetMachine(), row.destination) {
		return signalDenied()
	}
	row.entry.Machine = name
	return nil
}

func (row *signalRow) journal(records []*fleetv1.FleetRecord) {
	entry := row.entry
	index := map[string]*fleetv1.FleetRecord{}
	for _, rec := range records {
		index[rec.GetRecordId()] = rec
		delete(index, rec.GetSupersedesRecordId())
	}
	for _, rec := range records {
		if index[rec.GetRecordId()] == nil {
			continue
		}
		row.applyRecord(rec)
		if rec.GetRecordId() == entry.Attempt && rec.GetAttempt() != nil {
			row.destination = rec.GetAttempt().GetMachine()
			if rec.GetRecorded().IsValid() {
				entry.SinceMs = rec.GetRecorded().AsTime().UnixMilli()
			}
			// Only a live broker grant establishes running state. The
			// journal can supply timing and placement independently.
		}
		if result := rec.GetResult(); result != nil && result.GetAttemptId() == entry.Attempt {
			entry.State = completedState
			entry.Reason = result.GetExplanation()
			row.details = append(
				row.details,
				&v1.SignalDetail{
					Kind: outcomePart,
					Key:  rec.GetRecordId(),
					Text: result.GetOutcome().String() + ": " + entry.Reason,
				},
			)
		}
		if feedback := rec.GetFeedback(); feedback != nil && feedback.GetAttemptId() == entry.Attempt {
			row.linkFeedback(feedback, index)
		}
	}
}

func (row *signalRow) linkFeedback(feedback *fleetv1.FleetFeedback, index map[string]*fleetv1.FleetRecord) {
	entry := row.entry
	fb := proto.CloneOf(feedback)
	if fb.GetRequestId() == "" {
		fb.RequestId = entry.Request
	}
	if fb.GetGrantId() == "" {
		fb.GrantId = entry.Grant
	}
	fb.Readings = index[fb.GetReadingsId()].GetReadings()
	fb.Outcome = index[fb.GetResultId()].GetResult().GetOutcome()
	if fb.GetActual() == nil {
		fb.Actual = fb.GetReadings().GetActual()
	}
	if fb.GetProvenance() == nil {
		fb.Provenance = row.request.GetProvenance()
	}
	entry.Feedback = fb
}

func (row *signalRow) applyRecord(rec *fleetv1.FleetRecord) {
	entry := row.entry
	switch {
	case rec.GetHold() != nil:
		entry.State = heldState
		entry.Reason = rec.GetHold().GetExplanation()
	case rec.GetNextLook() != nil:
		entry.NextLookMs = rec.GetNextLook().GetDue().AsTime().UnixMilli()
	case rec.GetWake() != nil:
		row.details = append(
			row.details,
			&v1.SignalDetail{Kind: "wake", Key: rec.GetRecordId(), Text: rec.GetWake().GetExplanation()},
		)
	case rec.GetRuling() != nil:
		row.details = append(
			row.details,
			&v1.SignalDetail{Kind: rulingPart, Key: rec.GetRecordId(), Text: rec.GetRuling().GetExplanation()},
		)
	case rec.GetPulse() != nil && rec.GetPulse().GetAttemptId() == entry.Attempt:
		entry.Pulse = &v1.RunPulse{Signal: rec.GetPulse()}
	}
}

func (view *signalView) selectRows(request, grant, machine string) ([]*signalRow, error) {
	var rows []*signalRow
	for _, row := range view.rows {
		entry := row.entry
		if !view.scope.allows(entry.Project) || request != "" && request != entry.Request ||
			grant != "" && grant != entry.Grant ||
			machine != "" && machine != entry.Machine {
			continue
		}
		if request == "" && grant == "" && entry.State == completedState {
			continue
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 && (request != "" || grant != "") {
		return nil, signalDenied()
	}
	return rows, nil
}

func (r *MachineReads) wardenBoard(
	ctx context.Context,
	scope SignalScope,
	query *v1.WardenBoardRequest,
) (*v1.WardenBoardResponse, error) {
	view, err := r.view(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	if lookupErr := view.legacy(ctx, r.Store, query.GetGrant()); lookupErr != nil {
		return nil, lookupErr
	}
	rows, err := view.selectRows(query.GetRequest(), query.GetGrant(), query.GetMachine())
	if err != nil {
		return nil, err
	}
	out, err := r.boardRows(ctx, view, query, rows)
	if err != nil {
		return nil, err
	}
	result := proto.CloneOf(out)
	bounds, err := view.page.bounds(len(out.Entries)+len(out.Details), commandMetricsCount, result)
	if err != nil {
		return nil, err
	}
	result.Page = bounds.result
	result.Entries = pageRows(result.Entries, bounds, 0)
	result.Details = pageRows(result.Details, bounds, 0)
	if query.GetPart() == "" && (query.GetRequest() != "" || query.GetGrant() != "") {
		for _, entry := range result.Entries {
			if linkErr := boardLinks(result, entry); linkErr != nil {
				return nil, linkErr
			}
		}
	}
	return result, nil
}

func (r *MachineReads) boardRows(
	ctx context.Context,
	view *signalView,
	query *v1.WardenBoardRequest,
	rows []*signalRow,
) (*v1.WardenBoardResponse, error) {
	part := query.GetPart()
	focus := query.GetRequest() != "" || query.GetGrant() != ""
	if err := checkDetail(query, focus); err != nil {
		return nil, err
	}
	out := &v1.WardenBoardResponse{Counts: map[string]uint64{}}
	for _, row := range rows {
		entry := row.entry
		out.Counts[entry.State]++
		if !row.selectKey(query.GetPart(), query.GetKey()) {
			continue
		}
		if err := r.enrich(ctx, view, row, part, focus); err != nil {
			return nil, err
		}
		if query.GetPart() == "" {
			out.Entries = append(out.Entries, entry)
			continue
		}
		if err := row.projectDetails(query, out); err != nil {
			return nil, err
		}
	}
	if query.GetPart() != "" && len(out.Details) == 0 {
		return nil, signalDenied()
	}
	return out, nil
}

func checkDetail(query *v1.WardenBoardRequest, focus bool) error {
	part, key := query.GetPart(), query.GetKey()
	if part == guidancePart && !strings.Contains(key, "@") {
		return signalDenied()
	}
	if part == "" && key != "" || part != "" && !focus && key == "" {
		return signalInvalid()
	}
	return nil
}

func (row *signalRow) projectDetails(query *v1.WardenBoardRequest, out *v1.WardenBoardResponse) error {
	if query.GetPart() == guidancePart && !slices.Contains(row.entry.DetailKeys, query.GetKey()) {
		return signalStale()
	}
	for _, detail := range row.details {
		if detail.GetKind() == query.GetPart() {
			out.Details = append(out.Details, detail)
		}
	}
	return nil
}

func (view *signalView) legacy(ctx context.Context, st MachineStore, grant string) error {
	if grant == "" || view.byGrant[grant] != nil {
		return nil
	}
	run, ok, err := st.GrantRun(ctx, grant)
	if err != nil {
		return fmt.Errorf("read legacy grant: %w", err)
	}
	if !ok || run.Grant != grant || !view.scope.allows(run.Repository) {
		return signalDenied()
	}
	row := &signalRow{
		entry: &v1.WardenEntry{
			Grant:   grant,
			Project: run.Repository,
			Machine: cmp.Or(run.MachineInstance, run.Machine, run.Host),
			State:   completedState,
			Reason:  howEndedOf(run),
			SinceMs: unixMilliOf(run.Started),
		},
		argv:      run.Argv,
		kind:      run.Kind,
		workspace: run.Workspace,
		epic:      run.Epic,
		task:      run.Task,
	}
	view.rows = append(view.rows, row)
	view.byGrant[grant] = row
	return nil
}

func (row *signalRow) key(kind string) string {
	return kind + ":" + cmp.Or(row.entry.Grant, row.entry.Request)
}

func (r *MachineReads) enrich(ctx context.Context, view *signalView, row *signalRow, part string, focus bool) error {
	entry := row.entry
	if err := r.readPart(ctx, view, row, part, focus); err != nil {
		return err
	}
	if !row.earlier && (part == rulingPart || focus && part == "") && entry.Grant != "" {
		if err := r.rulings(ctx, row); err != nil {
			return err
		}
	}
	if focus && part == "" {
		if err := r.references(ctx, row); err != nil {
			return err
		}
	}
	kinds := map[string]bool{}
	for _, detail := range row.details {
		if detail.GetKind() != guidancePart {
			kinds[detail.GetKind()] = true
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		entry.DetailKeys = append(entry.DetailKeys, row.key(kind))
	}
	return nil
}

func (row *signalRow) addDetailKeys() {
	entry := row.entry
	if len(row.argv) != 0 {
		entry.DetailKeys = append(entry.DetailKeys, row.key(argvPart))
	}
	if entry.Attempt != "" && row.request != nil {
		entry.DetailKeys = append(entry.DetailKeys, row.key("run_estimates"))
	}
	if entry.Grant != "" {
		entry.DetailKeys = append(entry.DetailKeys, row.key("command_metrics"))
	}
}

func (r *MachineReads) readPart(ctx context.Context, view *signalView, row *signalRow, part string, focus bool) error {
	entry := row.entry
	if !row.earlier && (part == "" || part == "handoff" || part == "settling") {
		if err := r.decorate(ctx, view, row, focus && part == ""); err != nil {
			return err
		}
	}
	switch part {
	case "":
		row.addDetailKeys()
		if focus && row.source.Repository != "" && r.Guidance != nil {
			return r.loadGuidance(ctx, row)
		}
	case argvPart:
		row.details = append(row.details, &v1.SignalDetail{Kind: part, Key: row.key(part), Argv: row.argv})
	case guidancePart:
		return r.loadGuidance(ctx, row)
	case dumpPart, outcomePart:
		if entry.State == runningState {
			r.livePulse(ctx, entry)
		}
		return r.retained(ctx, row)
	}
	return nil
}

func (r *MachineReads) rulings(ctx context.Context, row *signalRow) error {
	rulings, err := r.Store.RunRulings(ctx, row.entry.Grant)
	if err != nil {
		return fmt.Errorf("read rulings: %w", err)
	}
	for _, rule := range rulings {
		if rule.Grant != row.entry.Grant || row.epic != "" && rule.Epic != "" && rule.Epic != row.epic {
			return signalDenied()
		}
		row.details = append(
			row.details,
			&v1.SignalDetail{Kind: rulingPart, Key: fmt.Sprint(rule.ID), Ruling: rulingMessage(rule)},
		)
	}
	if len(rulings) > 0 {
		row.entry.NextLookMs = unixMilliOf(rulings[0].NextLook)
	}
	return nil
}

func (r *MachineReads) references(ctx context.Context, row *signalRow) error {
	if row.entry.Grant != "" {
		if dumpErr := r.retained(ctx, row); dumpErr != nil {
			return dumpErr
		}
	}
	st, ok := r.Store.(FailureStore)
	if !ok || row.entry.Project == "" {
		return nil
	}
	items, err := st.FailureItems(ctx, store.FailureFilter{Repository: row.entry.Project, Open: true, Kind: "hang"})
	if err != nil {
		return fmt.Errorf("read failures: %w", err)
	}
	for _, item := range items {
		if item.Repository == row.entry.Project {
			row.entry.DetailKeys = append(row.entry.DetailKeys, fmt.Sprintf("failure_get:%d", item.ID))
		}
	}
	return nil
}

// Only retained bytes on the verified process row may be opened. Never interpret
// an artifact ID, run.Output, script or caller key as execution filesystem path.
func (r *MachineReads) retained(ctx context.Context, row *signalRow) error {
	entry := row.entry
	for _, dump := range entry.GetFeedback().GetReadings().GetDumps() {
		row.details = append(row.details, &v1.SignalDetail{Kind: dumpPart, Key: row.key(dumpPart), Dump: dump})
	}
	for _, dump := range entry.GetPulse().GetSignal().GetDumps() {
		row.details = append(row.details, &v1.SignalDetail{Kind: dumpPart, Key: row.key(dumpPart), Dump: dump})
	}
	if entry.Grant == "" || row.earlier {
		return nil
	}
	run, ok, err := r.Store.GrantRun(ctx, entry.Grant)
	if err != nil {
		return fmt.Errorf("read retained output: %w", err)
	}
	if !ok {
		return nil
	}
	if run.Repository != entry.Project || run.Grant != entry.Grant {
		return signalDenied()
	}
	row.details = append(
		row.details,
		&v1.SignalDetail{
			Kind: outcomePart,
			Key:  row.key(outcomePart),
			Text: strings.TrimSpace(howEndedOf(run) + " " + run.StopChoice + " " + run.StopReason),
		},
	)
	if run.NoOutput {
		return nil
	}
	for i, text := range []string{run.Stdout, run.Stderr} {
		if text == "" {
			continue
		}
		safe := safeText(text)
		source := []string{commandStdout, commandStderr}[i]
		ref := &fleetv1.FleetEvidence{
			ArtifactId: fmt.Sprintf("process:%d:%s", run.ID, source),
			SizeBytes:  int64(len(safe)),
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(safe))),
		}
		row.details = append(
			row.details,
			textParts(row.key(dumpPart), &v1.SignalDetail{Kind: dumpPart, Source: source, Text: safe, Dump: ref})...)
	}
	return nil
}

func textParts(key string, detail *v1.SignalDetail) []*v1.SignalDetail {
	const partRunes = 2048
	text := []rune(safeText(detail.GetText()))
	var parts []*v1.SignalDetail
	for chunk := range slices.Chunk(text, partRunes) {
		parts = append(
			parts,
			&v1.SignalDetail{
				Key:    key,
				Kind:   detail.GetKind(),
				Source: detail.GetSource(),
				Text:   string(chunk),
				Dump:   detail.GetDump(),
			},
		)
	}
	return parts
}

func (r *MachineReads) loadGuidance(ctx context.Context, row *signalRow) error {
	if r.Guidance == nil || row.source.Repository == "" {
		return signalDenied()
	}
	detail, err := r.Guidance(ctx, row.source)
	if err != nil {
		return fmt.Errorf("read guidance: %w", err)
	}
	if detail.GetText() == "" {
		return nil
	}
	version, err := r.signer.seal(detail.GetSource(), detail.GetText())
	if err != nil {
		return err
	}
	key := row.key(guidancePart) + "@" + version
	row.entry.DetailKeys = append(row.entry.DetailKeys, key)
	row.details = append(row.details, textParts(key, detail)...)
	return nil
}

// A focused entry carries executable arguments rather than relying on the model
// to parse an opaque reference or remember execution source path.
func boardLinks(out *v1.WardenBoardResponse, entry *v1.WardenEntry) error {
	page := &v1.SignalPage{Snapshot: out.GetPage().GetSnapshot()}
	for _, key := range entry.GetDetailKeys() {
		kind, id, _ := strings.Cut(key, ":")
		tool := "warden_board"
		var call proto.Message = &v1.WardenBoardRequest{Request: entry.GetRequest(), Grant: entry.GetGrant(), Part: kind, Key: key, Page: page}
		switch kind {
		case "run_estimates":
			tool = kind
			call = &v1.RunEstimatesRequest{Request: entry.GetRequest(), Grant: entry.GetGrant(), Page: page}
		case "command_metrics":
			tool = kind
			call = &v1.CommandMetricsRequest{Grant: entry.GetGrant(), Page: page}
		case "failure_get":
			item, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return signalInvalid()
			}
			tool = kind
			call = &v1.GetFailureRequest{Item: item}
		}
		if err := addCall(out, key, tool, call); err != nil {
			return err
		}
	}
	if entry.GetMachine() != "" {
		if err := addCall(out, "machine_now", "machine_now", &v1.MachineNowRequest{
			Machine: entry.GetMachine(), Page: page, Request: entry.GetRequest(), Grant: entry.GetGrant(),
		}); err != nil {
			return err
		}
		if err := addCall(
			out,
			"machine_history",
			"machine_history",
			&v1.MachineHistoryRequest{
				Machine: entry.GetMachine(),
				Page:    page,
				Request: entry.GetRequest(),
				Grant:   entry.GetGrant(),
			},
		); err != nil {
			return err
		}
	}
	return nil
}

func addCall(out *v1.WardenBoardResponse, key, tool string, call proto.Message) error {
	data, err := protojson.Marshal(call)
	if err != nil {
		return fmt.Errorf("encode detail call: %w", err)
	}
	out.Details = append(out.Details, &v1.SignalDetail{Key: key, Kind: "call", Source: tool, Text: string(data)})
	return nil
}

func (row *signalRow) selectKey(part, key string) bool {
	if row.earlier && part == guidancePart {
		return false
	}
	return key == "" || key == row.key(part) || part == guidancePart && strings.HasPrefix(key, row.key(part)+"@")
}
