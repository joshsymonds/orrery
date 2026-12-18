package selection_test

// These tests drive the production batch selection path around the scripted verifier. enginehost.ProofModel, configured
// as cmd/orreryd's productionStages.model configures it, builds the DecideSelections prompt: the pinned proof snapshot
// and its index, the history page, one row per pending selection with its record IDs trimmed of the shared prefix, and
// the choices schema. It starts the read-only step and binds each returned row to its own request. The step here runs
// selection.Decide in its own session, where /bin/orrery tool proof_get is the production step tool table served by a
// ledger that, like the store's HMAC'd tokens, answers a snapshot only to the session it was issued to.
//
// The inventory is the task gate of the delivery journey's tiny project: its two required obligations, greeting-test
// (recipe greeting, phase check) and accepted-claim (recipe claims, phase claim), as its .orrery/proofs.toml declares
// them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/selection"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	orreryBin  = "/bin/orrery"
	change     = "greeting-5e11a2b/print-hello"
	repository = "/fixture/greeting"
	base       = "1111111111111111111111111111111111111111"
	candidate  = "2222222222222222222222222222222222222222"
	elsewhere  = "3333333333333333333333333333333333333333"
	// actor is the stage principal that asks for the selections. The verifier step runs in a session of its own.
	actor = "stage-principal"
	// foreign is a session the snapshot was never issued to.
	foreign = "another-session"
	// stage prefixes the IDs of the task gate's records. DecideSelections trims it from each row's record IDs.
	stage = "task-gate"
	// earlier prefixes the records of an earlier stage's run, cited to a row as prior evidence.
	earlier = "task"

	succeeded = v1.ProofRecord_OUTCOME_SUCCEEDED
)

// obligation is a required obligation with the phase its receiver takes at the task gate, whose binding covers the
// phases check and claim.
type obligation struct{ id, recipe, phase, assertion string }

var (
	// greetingTest is witnessed by TestGreeting in the greeting recipe.
	greetingTest = obligation{
		id: "greeting-test", recipe: "greeting", phase: "check",
		assertion: "TestGreeting passes: greeting() returns hello",
	}
	// acceptedClaim is witnessed by the claims recipe's reporter.
	acceptedClaim = obligation{id: "accepted-claim", recipe: "claims", phase: "claim", assertion: "accepted-claim"}
	// stray is an obligation the tiny project does not declare.
	stray = obligation{id: "stray-check", recipe: "stray", phase: "check", assertion: "stray passes"}
)

// fixture is what the ledger holds for one task gate selection. gate returns the healthy one, and each test changes
// one fact.
type fixture struct {
	obligations []obligation
	// priors maps an obligation to the candidate an earlier run of its recipe measured. That observation is cited with
	// the obligation's row.
	priors map[string]string
	// fresh names the obligations whose policy asks for a fresh run.
	fresh map[string]bool
	// unfiled is a record ID the ledger does not hold.
	unfiled string
	// foreignSession runs the verifier step in a session other than the one its snapshot was issued to.
	foreignSession bool
}

func gate() fixture {
	return fixture{obligations: []obligation{greetingTest, acceptedClaim}}
}

func id(ob obligation, kind string) string { return stage + "/" + ob.id + "/" + kind }

func priorObservation(ob obligation) string { return earlier + "/" + ob.id + "/attempt-1/observation" }

func scope(at string) *v1.ProofRecord_Scope {
	return &v1.ProofRecord_Scope{Change: change, Repository: repository, Target: "main", Base: base, Candidate: at}
}

func consumer(ob obligation) *v1.ProofRecord_Consumer {
	return &v1.ProofRecord_Consumer{
		Scope: scope(candidate), ConsumerId: stage + "/" + ob.phase + "/" + ob.id, Slot: new(uint32),
		Requirement: "R1", Obligation: ob.id, Expectation: ob.id, Phase: ob.phase,
	}
}

func record(id string, at *v1.ProofRecord_Scope) *proof.Record {
	return &proof.Record{
		Version: proof.Version, Id: id, RequestId: id, Scope: at, Actor: actor, Reason: "task gate inventory",
		State: succeeded,
	}
}

func input(name, identity string) *v1.ProofRecord_Input {
	return &v1.ProofRecord_Input{Name: name, Identity: identity, State: succeeded, Provenance: "fixture"}
}

// manifest is the reviewed run of ob's recipe at the candidate at, as the project's pinned command environment runs it.
func manifest(id string, ob obligation, at string) *proof.Record {
	r := record(id, scope(at))
	r.Payload = &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{
		Recipe: ob.recipe, Argv: []string{"scripts/proof", "run", ob.recipe}, Directory: ".",
		SelectionBases: []*v1.ProofRecord_Input{input("base", base), input("candidate", at), input("HEAD", at)},
		Environment:    []*v1.ProofRecord_Input{input("GREETING_COMMAND_ENV", "reviewed")},
		Coverage:       &v1.ProofRecord_Coverage{Kind: "check", Basis: base, Members: []string{ob.id}},
	}}
	return r
}

// world is one batch selection: the ledger, the judgments the stage driver passes to DecideSelections, and the steps
// the verifier runs as.
type world struct {
	t         *testing.T
	ledger    *ledger
	judgments []proof.Judgment
	foreign   bool

	mu     sync.Mutex
	starts []enginehost.StepStart
	rows   map[string]store.StepRow
	// refusals holds the error selection.Decide returned in each step that ended without a result.
	refusals map[string]error
	commands [][]string
}

func newWorld(t *testing.T, f fixture) *world {
	t.Helper()
	l := &ledger{records: map[string]*proof.Record{}, issued: map[string]string{}}
	w := &world{
		t: t, ledger: l, foreign: f.foreignSession, rows: map[string]store.StepRow{}, refusals: map[string]error{},
	}
	requested := &v1.ProofRecord_Coverage{Kind: "obligations", Basis: "authorized stage inventory"}
	for _, ob := range f.obligations {
		requested.Members = append(requested.Members, id(ob, "obligation"))
	}
	for _, ob := range f.obligations {
		receiver := consumer(ob)
		expectation := record(id(ob, "expectation"), receiver.Scope)
		expectation.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
			Consumer: proto.CloneOf(receiver), Witness: ob.id, Member: ob.id, Assertion: ob.assertion,
		}}
		owed := record(id(ob, "obligation"), receiver.Scope)
		owed.Payload = &v1.ProofRecord_Obligation_{Obligation: &v1.ProofRecord_Obligation{
			Consumer: proto.CloneOf(receiver), Claim: ob.assertion, Recipe: ob.recipe, Required: true,
			Fresh: f.fresh[ob.id], ExpectationIds: []string{expectation.Id},
		}}
		measured := manifest(id(ob, "manifest"), ob, candidate)
		citations := []*proof.Record{owed, expectation}
		filed := []*proof.Record{owed, expectation, measured}
		if at, found := f.priors[ob.id]; found {
			priorManifest := manifest(earlier+"/"+ob.id+"/manifest", ob, at)
			exit := int32(0)
			observation := record(priorObservation(ob), scope(at))
			observation.Payload = &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{
				AttemptId: earlier + "/" + ob.id + "/attempt-1", ManifestId: priorManifest.Id, ExitCode: &exit,
				Integrity: succeeded,
				Members: []*v1.ProofRecord_Member{{
					Name: ob.id, State: succeeded, Witness: ob.id, Reason: "the recipe reported it",
				}},
				Coverage: &v1.ProofRecord_Coverage{Kind: "reported", Basis: base, Members: []string{ob.id}},
			}}
			citations = append(citations, observation)
			filed = append(filed, priorManifest, observation)
		}
		for _, r := range filed {
			if r.Id != f.unfiled {
				l.records[r.Id] = r
			}
		}
		// The request ProofStageDriver.selection files for this receiver.
		request := record(id(ob, "select"), scope(candidate))
		request.State = v1.ProofRecord_OUTCOME_PENDING
		request.Reason = "Choose evidence for " + stage
		request.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Selection{Selection: &v1.ProofRecord_Selection{
				ObligationIds: []string{owed.Id}, ManifestIds: []string{measured.Id},
				Requested: proto.CloneOf(requested),
			}},
		}}
		w.judgments = append(w.judgments, proof.Judgment{Request: request, Citations: citations})
	}
	return w
}

// model is the verifier as cmd/orreryd's productionStages.model configures it for the stage principal.
func (w *world) model() enginehost.ProofModel {
	return enginehost.ProofModel{
		Steps: w, Reader: w.ledger,
		Access: proof.Access{Principal: proof.Principal{Kind: "session", ID: actor}},
		Start: enginehost.StepStart{
			Agent: "verifier", ReadOnly: true, Workspace: repository, Revision: candidate, DoneValue: "done",
			Epic: change, Role: "evidence-judge", Purpose: "Choose the evidence for this candidate.",
			Caller: store.EpicCaller{Session: actor},
		},
	}
}

// decide asks the production verifier for f's batch of selections and returns the decisions bound to their requests.
func decide(t *testing.T, f fixture) (*world, []*proof.Record, error) {
	t.Helper()
	w := newWorld(t, f)
	records, err := w.model().DecideSelections(t.Context(), w.judgments)
	return w, records, err
}

// Start runs the verifier step: selection.Decide in the step's session with the prompt production built, its return
// checked against the schema production gave the step, as the harness checks a structured return.
func (w *world) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	w.mu.Lock()
	w.starts = append(w.starts, start)
	w.mu.Unlock()
	session := start.ID
	if w.foreign {
		session = foreign
	}
	row := store.StepRow{ID: start.ID, End: "failed", Reason: "the verifier returned no result"}
	value, err := selection.Decide(ctx, w.session(ctx, session), start.Prompt)
	if err == nil {
		row.End, row.Reason, row.Result = "done", "", string(value)
		if schemaErr := validate(start.Schema, value); schemaErr != nil {
			w.t.Errorf("verifier return %s does not match the step schema: %v", value, schemaErr)
			row.End, row.Reason, row.Result = "failed", "the return does not match the schema", ""
		}
	}
	w.mu.Lock()
	w.rows[start.ID] = row
	if err != nil {
		w.refusals[start.ID] = err
	}
	w.mu.Unlock()
	return start.ID, nil
}

func (w *world) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sub := enginehost.NewStepSubscription(ids)
	for _, step := range ids {
		row, found := w.rows[step]
		if !found {
			return nil, fmt.Errorf("no step %s", step)
		}
		sub.Offer(row)
	}
	return sub, nil
}

// session serves the verifier's commands in session until ctx, the step's, ends: /bin/orrery tool NAME runs the
// production step tool table, whose proof_get reads the ledger as session. Any other command is refused.
func (w *world) session(ctx context.Context, session string) selection.Call {
	table, err := stepmcp.NewTable(nil, nil, nil, nil,
		stepmcp.WithProofs(sessionProofs{ledger: w.ledger, session: session}))
	if err != nil {
		w.t.Fatalf("build the step tool table: %v", err)
	}
	return func(input []byte, argv ...string) ([]byte, error) {
		w.mu.Lock()
		w.commands = append(w.commands, slices.Clone(argv))
		w.mu.Unlock()
		if len(argv) != 3 || argv[0] != orreryBin || argv[1] != "tool" {
			w.t.Errorf("verifier ran %q, want %s tool NAME", argv, orreryBin)
			return nil, errors.New("command not available to the verifier")
		}
		result, err := table.Call(ctx, argv[2], input)
		if err != nil {
			return nil, fmt.Errorf("exit status 2: %w", err)
		}
		texts := make([]string, 0, len(result.Content))
		for _, content := range result.Content {
			texts = append(texts, content.Text)
		}
		text := strings.Join(texts, "\n")
		if result.IsError {
			return nil, fmt.Errorf("exit status 1: %s", text)
		}
		return []byte(text + "\n"), nil
	}
}

// pinned returns the snapshot the ledger issued to the step session step.
func (w *world) pinned(step string) string {
	w.ledger.mu.Lock()
	defer w.ledger.mu.Unlock()
	for snapshot, session := range w.ledger.issued {
		if session == step {
			return snapshot
		}
	}
	return ""
}

// scopedReads checks that the one verifier step read only through proof_get, from its own session at the snapshot
// pinned in its prompt, and returns the record IDs it read.
func (w *world) scopedReads(t *testing.T) map[string]bool {
	t.Helper()
	if len(w.starts) != 1 {
		t.Fatalf("verifier steps started: %d, want one", len(w.starts))
	}
	step := w.starts[0].ID
	snapshot := w.pinned(step)
	if snapshot == "" || !strings.Contains(w.starts[0].Prompt, snapshot) {
		t.Fatalf("no snapshot was pinned in the prompt for step %s", step)
	}
	read := map[string]bool{}
	for _, r := range w.ledger.reads {
		if r.session != step || r.req.GetSnapshot() != snapshot || r.refused {
			t.Errorf("proof_get %v from session %s, want step %s at snapshot %s", r.req, r.session, step, snapshot)
		}
		if r.req.GetRecordId() != "" {
			read[r.req.GetRecordId()] = true
		}
	}
	for _, argv := range w.commands {
		if !slices.Equal(argv, []string{orreryBin, "tool", "proof_get"}) {
			t.Errorf("verifier ran %q, want only proof_get reads", argv)
		}
	}
	return read
}

// disposition returns the one choice the decision for row i makes, failing when the row has none.
func disposition(t *testing.T, w *world, records []*proof.Record, i int) *v1.ProofRecord_Disposition {
	t.Helper()
	if len(records) != len(w.judgments) || records[i] == nil {
		t.Fatalf("decisions = %v, want one per row", records)
	}
	choices := records[i].GetDecision().GetSelection().GetDispositions()
	owed := w.judgments[i].Citations[0].GetId()
	if len(choices) != 1 || choices[0].GetObligationId() != owed {
		t.Fatalf("row %d chose %v, want one choice for %s", i+1, choices, owed)
	}
	return choices[0]
}

// checkRun checks that choice runs the obligation afresh in the shared admission, with a reason and no doubt.
func checkRun(t *testing.T, name string, choice *v1.ProofRecord_Disposition) {
	t.Helper()
	if choice.GetAction() != "run" || blank(choice.GetReason()) || len(choice.GetUncertainties()) != 0 ||
		choice.SeparateSample == nil || choice.GetSeparateSample() {
		t.Errorf("%s choice = %v, want run with a reason, no separate sample and no uncertainty", name, choice)
	}
}

// ledger holds the proof records of one Change. It issues a snapshot to the session it pins a prompt for and answers a
// read at that snapshot only from that session, as the store's tokens bind their recipient.
type ledger struct {
	mu      sync.Mutex
	records map[string]*proof.Record
	// issued maps each snapshot to the session it was issued to.
	issued map[string]string
	reads  []read
}

// read is one proof_get the verifier made: its session, the request and whether the snapshot was refused.
type read struct {
	session string
	req     *v1.ProofsGetRequest
	refused bool
}

// ReadProofs answers the index and history reads ProofModel makes while it prepares the prompt.
func (l *ledger) ReadProofs(_ context.Context, access proof.Access, req *v1.ProofsGetRequest) (
	*v1.ProofsGetResponse, error,
) {
	if access.PromptSession == "" || access.Principal.ID != actor || req.GetChange() != change ||
		req.GetContext() == nil {
		return nil, proof.ErrForbidden
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	snapshot := req.GetSnapshot()
	if snapshot == "" {
		snapshot = l.issue(access.PromptSession)
	} else if l.issued[snapshot] != access.PromptSession {
		return nil, proof.ErrStale
	}
	return l.context(snapshot, req.GetContext().GetSection()), nil
}

func (l *ledger) issue(session string) string {
	snapshot := fmt.Sprintf("snapshot-%d", len(l.issued)+1)
	l.issued[snapshot] = session
	return snapshot
}

// context is a context page at snapshot. The index lists every record the ledger holds. No section holds history,
// since nothing has run or failed before this gate apart from the cited priors.
func (l *ledger) context(snapshot, section string) *v1.ProofsGetResponse {
	page := &v1.ProofsGetResponse_ContextPage{Availability: succeeded}
	if section == "index" {
		keys := make([]string, 0, len(l.records))
		for key := range l.records {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			page.Entries = append(page.Entries, &v1.ProofsGetResponse_Entry{Key: key, Availability: succeeded})
		}
	}
	return &v1.ProofsGetResponse{Version: proof.Version, Snapshot: snapshot, State: succeeded, Context: page}
}

// sessionProofs is the Proofs service as one step session reaches it.
type sessionProofs struct {
	ledger  *ledger
	session string
}

func (p sessionProofs) Get(
	_ context.Context, req *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	page, err := p.ledger.get(p.session, req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(page), nil
}

func (l *ledger) get(session string, req *v1.ProofsGetRequest) (*v1.ProofsGetResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	snapshot := req.GetSnapshot()
	refused := snapshot != "" && l.issued[snapshot] != session
	l.reads = append(l.reads, read{session: session, req: proto.CloneOf(req), refused: refused})
	switch {
	case req.GetVersion() != proof.Version || req.GetChange() != change:
		return nil, connect.NewError(connect.CodeNotFound, proof.ErrNotFound)
	case refused:
		return nil, connect.NewError(connect.CodeFailedPrecondition, proof.ErrStale)
	case snapshot == "":
		snapshot = l.issue(session)
	}
	switch {
	case req.GetRecordId() != "":
		r, found := l.records[req.GetRecordId()]
		if !found {
			return nil, connect.NewError(connect.CodeNotFound, proof.ErrNotFound)
		}
		return &v1.ProofsGetResponse{
			Version: proof.Version, Snapshot: snapshot, State: succeeded, Records: []*proof.Record{proto.CloneOf(r)},
		}, nil
	case req.GetContext() != nil:
		return l.context(snapshot, req.GetContext().GetSection()), nil
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, proof.ErrInvalid)
	}
}

func validate(schemaText string, value json.RawMessage) error {
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(schemaText), &schema); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("resolve schema: %w", err)
	}
	var instance any
	if err = json.Unmarshal(value, &instance); err != nil {
		return fmt.Errorf("return is not JSON: %w", err)
	}
	return resolved.Validate(instance)
}

func blank(text string) bool { return strings.TrimSpace(text) == "" }

func TestDecideRunsBothObligationsFromLiveSnapshotReads(t *testing.T) {
	t.Parallel()
	w, records, err := decide(t, gate())
	if err != nil {
		t.Fatalf("DecideSelections: %v", err)
	}
	checkRun(t, greetingTest.id, disposition(t, w, records, 0))
	checkRun(t, acceptedClaim.id, disposition(t, w, records, 1))

	// The verifier read each row's obligation, expectation and manifest itself, at the snapshot pinned for it.
	read := w.scopedReads(t)
	for _, ob := range []obligation{greetingTest, acceptedClaim} {
		for _, kind := range []string{"obligation", "expectation", "manifest"} {
			if !read[id(ob, kind)] {
				t.Errorf("verifier never read %s, which row %s cites", id(ob, kind), ob.id)
			}
		}
	}
}

func TestDecideReusesOnlyAnEligiblePrior(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(*fixture)
		reuse  bool
	}{
		"prior run at the candidate is reused": {
			mutate: func(f *fixture) { f.priors = map[string]string{greetingTest.id: candidate} },
			reuse:  true,
		},
		"prior run at another candidate is rerun": {
			mutate: func(f *fixture) { f.priors = map[string]string{greetingTest.id: elsewhere} },
		},
		"fresh obligation is rerun despite a prior at the candidate": {
			mutate: func(f *fixture) {
				f.priors = map[string]string{greetingTest.id: candidate}
				f.fresh = map[string]bool{greetingTest.id: true}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := gate()
			tc.mutate(&f)
			w, records, err := decide(t, f)
			if err != nil {
				t.Fatalf("DecideSelections: %v", err)
			}
			greeting := disposition(t, w, records, 0)
			if tc.reuse {
				prior := priorObservation(greetingTest)
				if greeting.GetAction() != "reuse" || blank(greeting.GetReason()) ||
					!slices.Equal(greeting.GetCoverage().GetMembers(), []string{prior}) ||
					blank(greeting.GetCoverage().GetBasis()) || len(greeting.GetUncertainties()) != 0 ||
					greeting.SeparateSample == nil || greeting.GetSeparateSample() {
					t.Errorf("%s choice = %v, want reuse of %s with a basis, no separate sample and no uncertainty",
						greetingTest.id, greeting, prior)
				}
			} else {
				checkRun(t, greetingTest.id, greeting)
			}
			checkRun(t, acceptedClaim.id, disposition(t, w, records, 1))
			read := w.scopedReads(t)
			if !f.fresh[greetingTest.id] && !read[priorObservation(greetingTest)] {
				t.Errorf("verifier judged the cited prior %s without reading it", priorObservation(greetingTest))
			}
		})
	}
}

func TestDecideFailsClosedOnIncompleteContext(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*fixture){
		"cited manifest unreadable":          func(f *fixture) { f.unfiled = id(greetingTest, "manifest") },
		"cited obligation unreadable":        func(f *fixture) { f.unfiled = id(acceptedClaim, "obligation") },
		"snapshot read from another session": func(f *fixture) { f.foreignSession = true },
		"obligation the project does not declare": func(f *fixture) {
			f.obligations = append(f.obligations, stray)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := gate()
			mutate(&f)
			w, records, err := decide(t, f)
			if len(w.starts) != 1 {
				t.Fatalf("verifier steps started: %d, want one", len(w.starts))
			}
			if err == nil || records != nil {
				t.Errorf("DecideSelections = %v, %v; want no decisions and an error", records, err)
			}
			if w.refusals[w.starts[0].ID] == nil {
				t.Error("the verifier returned a result for an incomplete inventory")
			}
			if f.foreignSession && !slices.ContainsFunc(w.ledger.reads, func(r read) bool { return r.refused }) {
				t.Error("verifier never read its pinned snapshot, so the session binding was not exercised")
			}
		})
	}
}

func TestDecideRejectsMalformedSelectionPrompts(t *testing.T) {
	t.Parallel()
	w, _, err := decide(t, gate())
	if err != nil {
		t.Fatalf("DecideSelections: %v", err)
	}
	step := w.starts[0]
	snapshot := w.pinned(step.ID)
	unpinned := strings.Replace(step.Prompt, "Snapshot "+snapshot+" index ", "", 1)
	lines := strings.Split(strings.TrimRight(step.Prompt, "\n"), "\n")
	rows := lines[len(lines)-1]
	if unpinned == step.Prompt || !strings.HasPrefix(rows, "Evidence [") {
		t.Fatalf("the production prompt no longer pins its snapshot and closes with its rows: %s", step.Prompt)
	}
	head := strings.Join(lines[:len(lines)-1], "\n") + "\n"
	for name, prompt := range map[string]string{
		"empty prompt":       "",
		"no pinned snapshot": unpinned,
		"rows cut short":     head + rows[:len(rows)/2],
		"no rows":            head + "Evidence []",
		"rows absent":        head + "Evidence null",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := selection.Decide(t.Context(), w.session(t.Context(), step.ID), prompt)
			if err == nil || out != nil {
				t.Errorf("Decide = %s, %v; want no result and an error", out, err)
			}
		})
	}
}

func TestDecideRefusesRequestsOtherThanSelections(t *testing.T) {
	t.Parallel()
	w := newWorld(t, gate())
	j := w.judgments[0]
	review := proto.CloneOf(j.Request)
	review.Id, review.RequestId = id(greetingTest, "review"), id(greetingTest, "review")
	review.GetRequest().Operation = &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
		ObservationIds: []string{priorObservation(greetingTest)}, ExpectationIds: []string{j.Citations[1].GetId()},
		Assertion: greetingTest.assertion,
	}}
	decision, err := w.model().Decide(t.Context(), proof.Judgment{Request: review, Citations: j.Citations})
	if err == nil {
		t.Errorf("verifier answered a review it does not judge: %v", decision)
	}
	if len(w.starts) != 1 {
		t.Fatalf("verifier steps started: %d, want one", len(w.starts))
	}
	if refusal := w.refusals[w.starts[0].ID]; !errors.Is(refusal, selection.ErrUnsupported) {
		t.Errorf("verifier refused the review with %v, want %v", refusal, selection.ErrUnsupported)
	}
	if len(w.commands) != 0 {
		t.Errorf("verifier ran %q for a request it does not judge", w.commands)
	}
}
