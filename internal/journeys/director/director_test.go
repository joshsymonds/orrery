package director_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	orreryBin   = "/bin/orrery"
	workRoot    = "/work"
	journeyHost = "journey-host"
	requirement = "R1"
	// private is text only a reply carries. The Director's errors must never repeat it.
	private  = "journey-private-reply-7f3a"
	released = "1111111111111111111111111111111111111111"
	snapshot = "journey-snapshot-2"
	// epicIDMaxBytes copies enginehost.epicIDMaxBytes.
	epicIDMaxBytes = 128
)

// requestAt is the owner's request time the Design cites.
func requestAt() time.Time { return time.Date(2026, time.December, 18, 9, 30, 0, 0, time.UTC) }

// epicIDForm copies enginehost.epicIDPattern, which is unexported: the form every contract and Change id must take.
var epicIDForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*-[0-9a-f]{7}/[a-z0-9]+(-[a-z0-9]+)*$`)

// world serves the Director's commands as a session would: tee writes a private file under /work, and
// /bin/orrery tool NAME runs the production tool table against recording service peers. Each tool decodes its input
// with its accepted schema, so an unknown or misspelled argument is refused exactly as in a real session.
type world struct {
	t         *testing.T
	work      string
	table     *stepmcp.Table
	designs   *designsPeer
	contracts *contractsPeer
	delivery  *deliveryPeer

	mu       sync.Mutex
	commands [][]string
	// fail names a tool whose invocation exits nonzero with private text on stderr.
	fail string
}

func newWorld(t *testing.T, record *orreryv1.DeliveryRecord) *world {
	t.Helper()
	w := &world{
		t: t, work: t.TempDir(),
		designs: &designsPeer{}, contracts: &contractsPeer{}, delivery: &deliveryPeer{record: record},
	}
	table, err := stepmcp.NewTable(nil, nil, w.contracts, nil,
		stepmcp.WithDesigns(w.designs), stepmcp.WithDelivery(w.delivery))
	if err != nil {
		t.Fatalf("build the session tool table: %v", err)
	}
	w.table = table
	return w
}

func (w *world) call(input []byte, argv ...string) ([]byte, error) {
	w.mu.Lock()
	w.commands = append(w.commands, slices.Clone(argv))
	fail := w.fail
	w.mu.Unlock()
	if len(argv) == 2 && filepath.Base(argv[0]) == "tee" {
		return w.tee(input, argv[1])
	}
	if len(argv) != 3 || argv[0] != orreryBin || argv[1] != "tool" {
		w.t.Errorf("Director ran %q, want %s tool NAME or tee %s/FILE", argv, orreryBin, workRoot)
		return nil, errors.New("command not available to the Director")
	}
	if argv[2] == fail {
		return nil, fmt.Errorf("exit status 1: %s: %s", private, director.Prompt)
	}
	result, err := w.table.Call(w.t.Context(), argv[2], w.local(input))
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

func (w *world) tee(input []byte, target string) ([]byte, error) {
	rel, ok := strings.CutPrefix(target, workRoot+"/")
	if !ok || !filepath.IsLocal(rel) {
		w.t.Errorf("Director wrote %q, want a private file under %s", target, workRoot)
		return nil, errors.New("tee outside the workspace")
	}
	path := filepath.Join(w.work, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, input, 0o600); err != nil {
		return nil, err
	}
	return input, nil
}

// local maps a path argument under /work to the file tee wrote, as the session's mount would.
func (w *world) local(input []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil || fields["path"] == nil {
		return input
	}
	var path string
	if json.Unmarshal(fields["path"], &path) != nil {
		return input
	}
	rel, ok := strings.CutPrefix(path, workRoot+"/")
	if !ok || !filepath.IsLocal(rel) {
		w.t.Errorf("tool input names %q, want a file the Director wrote under %s", path, workRoot)
		return input
	}
	moved, err := json.Marshal(filepath.Join(w.work, rel))
	if err != nil {
		w.t.Fatalf("encode local path: %v", err)
	}
	fields["path"] = moved
	out, err := json.Marshal(fields)
	if err != nil {
		w.t.Fatalf("encode tool input: %v", err)
	}
	return out
}

type designsPeer struct {
	enginev1connect.UnimplementedDesignsHandler
	mu      sync.Mutex
	creates []*enginev1.CreateDesignRequest
}

func (p *designsPeer) CreateDesign(
	_ context.Context, req *connect.Request[enginev1.CreateDesignRequest],
) (*connect.Response[enginev1.CreateDesignResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creates = append(p.creates, req.Msg)
	return connect.NewResponse(&enginev1.CreateDesignResponse{Design: &enginev1.StoredDesign{
		Id: req.Msg.GetId(), Title: req.Msg.GetTitle(), State: "no contracts yet",
	}}), nil
}

type contractsPeer struct {
	enginev1connect.UnimplementedContractsHandler
	mu       sync.Mutex
	proposes []*enginev1.ProposeContractRequest
}

func (p *contractsPeer) ProposeContract(
	_ context.Context, req *connect.Request[enginev1.ProposeContractRequest],
) (*connect.Response[enginev1.ProposeContractResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.proposes = append(p.proposes, req.Msg)
	contract := req.Msg.GetContract()
	return connect.NewResponse(&enginev1.ProposeContractResponse{Contract: &enginev1.StoredContract{
		Id: req.Msg.GetId(), Repository: contract.GetRepository(), Title: contract.GetTitle(),
		Care: contract.GetCare(), State: "proposed", Version: 1,
	}}), nil
}

// deliveryPeer answers Delivery from one record. A plan decision installs the proposed graph as the next revision and
// a judgement settles the record, so a later read reflects the decision.
type deliveryPeer struct {
	mu        sync.Mutex
	record    *orreryv1.DeliveryRecord
	gets      []*orreryv1.DeliveryGetRequest
	decisions []*orreryv1.DeliveryDecideRequest
}

func (p *deliveryPeer) Get(
	_ context.Context, req *connect.Request[orreryv1.DeliveryGetRequest],
) (*connect.Response[orreryv1.DeliveryGetResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gets = append(p.gets, req.Msg)
	return connect.NewResponse(&orreryv1.DeliveryGetResponse{Record: proto.CloneOf(p.record)}), nil
}

func (p *deliveryPeer) Decide(
	_ context.Context, req *connect.Request[orreryv1.DeliveryDecideRequest],
) (*connect.Response[orreryv1.DeliveryDecideResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.decisions = append(p.decisions, req.Msg)
	next := proto.CloneOf(p.record)
	switch req.Msg.GetAction() {
	case "plan":
		plan := proto.CloneOf(req.Msg.GetProposed())
		plan.Revision, plan.Version = next.GetPlan().GetRevision()+1, next.GetVersion()
		next.Plan = plan
	case "judge":
		next.State, next.Judgment = "fulfilled", req.Msg.GetReason()
	}
	p.record = next
	return connect.NewResponse(&orreryv1.DeliveryDecideResponse{Record: next}), nil
}

// proposedRecord is the delivery read after contract_propose and before any Plan.
func proposedRecord() *orreryv1.DeliveryRecord {
	return &orreryv1.DeliveryRecord{
		Design: director.DesignID, Contract: director.ContractID, Version: 1, State: "proposed",
	}
}

func TestProposeAuthorsOneDesignAgreementAndOneChangePlan(t *testing.T) {
	t.Parallel()
	if !strings.Contains(strings.ToLower(director.Prompt), "hello") {
		t.Errorf("Prompt = %q, want the owner's request for a hello greeting", director.Prompt)
	}
	if director.DesignID == director.ContractID || director.ContractID == director.ChangeID ||
		director.DesignID == director.ChangeID || blank(director.DesignID) {
		t.Fatalf(
			"ids %q, %q, %q must be distinct and nonblank",
			director.DesignID,
			director.ContractID,
			director.ChangeID,
		)
	}
	repo := filepath.Join(t.TempDir(), "greeting")
	w := newWorld(t, proposedRecord())
	if err := director.Propose(t.Context(), w.call, repo, journeyHost, requestAt()); err != nil {
		t.Fatalf("Propose: %v", err)
	}

	created := only(t, w.designs.creates, "design_create")
	if created.GetId() != director.DesignID || created.GetHost() != journeyHost || blank(created.GetTitle()) {
		t.Errorf("design_create = %v, want %s on %s with a title", created, director.DesignID, journeyHost)
	}
	if blank(created.GetIdea()) || created.GetIdea() == director.Prompt {
		t.Errorf("design idea = %q, want the Director's own account of the request", created.GetIdea())
	}
	if want := []int64{requestAt().Unix()}; !slices.Equal(created.GetMessages(), want) {
		t.Errorf("design messages = %v, want the owner's request %v", created.GetMessages(), want)
	}

	proposed := only(t, w.contracts.proposes, "contract_propose")
	if proposed.GetId() != director.ContractID || proposed.GetDesign() != director.DesignID ||
		blank(proposed.GetWords()) || len(proposed.GetDecisions()) != 0 {
		t.Errorf("contract_propose = id %q design %q words %q decisions %d, want %s in %s with words and no open "+
			"decisions", proposed.GetId(), proposed.GetDesign(), proposed.GetWords(), len(proposed.GetDecisions()),
			director.ContractID, director.DesignID)
	}
	agreement := proposed.GetContract()
	checkSpecification(t, "agreement", agreement, director.ContractID, repo)

	// One decision, and it is the Plan: the Director never begins; the owner does.
	decision := only(t, w.delivery.decisions, "plan_decide")
	if decision.GetAction() != "plan" || decision.GetContract() != director.ContractID ||
		decision.GetVersion() != 1 || decision.GetPlan() != 0 || decision.GetPendingSeq() != 0 ||
		decision.GetQuote() != "" || decision.GetBody() != "" || blank(decision.GetReason()) {
		t.Errorf("plan_decide = %v, want the first Plan for %s version 1 with a reason and no owner words",
			decision, director.ContractID)
	}
	plan := decision.GetProposed()
	if _, err := store.DeliveryOrder(plan); err != nil {
		t.Errorf("Plan graph refused: %v", err)
	}
	change := only(t, plan.GetChanges(), "Plan change")
	if change.GetId() != director.ChangeID || change.GetRepository() != repo || change.GetHost() != journeyHost ||
		change.GetBase() != "main" || change.GetTarget() != "main" || blank(change.GetTitle()) ||
		blank(change.GetReason()) || !slices.Equal(change.GetOwns(), []string{requirement}) ||
		len(change.GetContributes()) != 0 || len(change.GetAfter()) != 0 {
		t.Errorf("Plan change = %v, want %s in %s on %s from main to main owning only %s", change,
			director.ChangeID, repo, journeyHost, requirement)
	}
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatalf("Change specification refused: %v", err)
	}
	checkSpecification(t, "Change specification", spec, director.ChangeID, repo)
	if !proto.Equal(spec.GetRequirements()[0].GetItem(), agreement.GetRequirements()[0].GetItem()) {
		t.Errorf("Change proof %v differs from the agreed proof %v", spec.GetRequirements()[0].GetItem(),
			agreement.GetRequirements()[0].GetItem())
	}
}

// checkSpecification pins the shape of an agreement or Change specification with the production checks that are
// exported, and the rest of the tiny project's declaration: R1 proven by the named Go test, gate check, push-main.
func checkSpecification(t *testing.T, what string, c *enginev1.EpicContract, id, repo string) {
	t.Helper()
	if c.GetId() != id || !epicIDForm.MatchString(id) || len(id) > epicIDMaxBytes {
		t.Errorf("%s id = %q, want %q in the <repo-id>-<7 hex>/<slug> form", what, c.GetId(), id)
	}
	if c.GetRepository() != repo || blank(c.GetTitle()) || blank(c.GetIntent()) ||
		!slices.Contains([]string{"limited", "serious", "severe"}, c.GetCare()) {
		t.Errorf("%s head = repository %q title %q intent %q care %q, want %s with a title, intent and care level",
			what, c.GetRepository(), c.GetTitle(), c.GetIntent(), c.GetCare(), repo)
	}
	if len(c.GetRequirements()) != 1 || c.GetRequirements()[0].GetId() != requirement {
		t.Fatalf("%s requirements = %v, want only %s", what, c.GetRequirements(), requirement)
	}
	claim := c.GetRequirements()[0]
	item := claim.GetItem()
	if blank(claim.GetText()) || claim.GetEvidence() != "" || claim.GetKind() != "" {
		t.Errorf("%s %s = %v, want a claim proven by its item alone", what, requirement, claim)
	}
	if lines := evidence.Check(store.EvidenceItemOf(item)); len(lines) > 0 {
		t.Errorf("%s %s proof refused: %v", what, requirement, lines)
	}
	if item.GetKind() != string(evidence.KindTest) || !slices.Equal(item.GetTests(), []string{"greeting_test.go"}) ||
		item.GetJudge() != "verifier" || item.GetAfterRelease() ||
		!slices.ContainsFunc(
			item.GetCapture(),
			func(arg string) bool { return strings.Contains(arg, "TestGreeting") },
		) {
		t.Errorf("%s %s proof = %v, want test item running TestGreeting from greeting_test.go, judged by verifier "+
			"before release", what, requirement, item)
	}
	if !strings.Contains(claim.GetText()+" "+item.GetConclusion(), "hello") {
		t.Errorf("%s %s = %q / %q, want the hello greeting as the result", what, requirement, claim.GetText(),
			item.GetConclusion())
	}
	checkArgv(t, what+" capture", item.GetCapture())

	if len(c.GetGates()) != 0 {
		t.Errorf("%s shadows the gate pinned at the private project base", what)
	}
	if !slices.Equal(c.GetDoneGates(), []string{"check"}) || len(c.GetReviewGates()) != 0 {
		t.Errorf("%s done gates %v review gates %v, want done gate check alone", what, c.GetDoneGates(),
			c.GetReviewGates())
	}

	if len(c.GetReleaseSteps()) != 0 {
		t.Errorf("%s overrides the private project release and postcondition", what)
	}
	if !strings.Contains(c.GetApproach()+"\n"+strings.Join(c.GetExclusions(), "\n"), "greeting.go") {
		t.Errorf("%s approach and exclusions never confine the edit to greeting.go", what)
	}
}

// checkArgv applies the rule of enginehost.checkArgvElements: white space only in the element after -c.
func checkArgv(t *testing.T, what string, argv []string) {
	t.Helper()
	for j, element := range argv {
		if strings.IndexFunc(element, unicode.IsSpace) >= 0 && (j == 0 || argv[j-1] != "-c") {
			t.Errorf("%s[%d] = %q holds white space outside a -c line", what, j, element)
		}
	}
}

func TestProposeErrorsOmitPromptAndReplies(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"design_create", "contract_propose", "plan_decide"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, proposedRecord())
			w.fail = tool
			repo := filepath.Join(t.TempDir(), "greeting")
			err := director.Propose(t.Context(), w.call, repo, journeyHost, requestAt())
			if err == nil {
				t.Fatalf("Propose succeeded although %s failed", tool)
			}
			if strings.Contains(err.Error(), private) || strings.Contains(err.Error(), director.Prompt) {
				t.Errorf("Propose error %q repeats the reply or the prompt", err)
			}
			if len(w.commands) == 0 {
				t.Fatalf("Propose failed before running %s", tool)
			}
			last := w.commands[len(w.commands)-1]
			if last[len(last)-1] != tool {
				t.Errorf("Director ran %q after %s failed", last, tool)
			}
		})
	}
}

// judgedRecord is the delivery read once the one Change has released and combined verification is due.
func judgedRecord(t *testing.T, proofs ...*orreryv1.DeliveryProof) *orreryv1.DeliveryRecord {
	t.Helper()
	item := &enginev1.EvidenceItem{
		Capture: []string{"/usr/bin/env", "go", "test", "-run", "^TestGreeting$", "."}, Limit: 60,
		Conclusion: "TestGreeting passes: greeting returns hello", Judge: "judge", Kind: "test",
		Tests: []string{"greeting_test.go"},
	}
	body, err := protojson.Marshal(&enginev1.EpicContract{
		Id:           director.ContractID,
		Requirements: []*enginev1.EpicRequirement{{Id: requirement, Text: "main prints hello", Item: item}},
	})
	if err != nil {
		t.Fatalf("encode agreement: %v", err)
	}
	return &orreryv1.DeliveryRecord{
		Design: director.DesignID, Contract: director.ContractID, Version: 1, OwnerVersion: 1, AcceptedPlan: 1,
		State: "verifying", Snapshot: snapshot, Body: string(body), OwnerBody: string(body),
		Plan: &orreryv1.DeliveryPlan{Revision: 1, Version: 1, Changes: []*orreryv1.DeliveryChange{{
			Id: director.ChangeID, Title: "Greeting says hello", Repository: "/fixture/greeting", Base: released,
			Target: "main", Owns: []string{requirement}, Phase: "released", ReleasedRevision: released,
		}}},
		Requirements: []*orreryv1.DeliveryRequirement{{
			Id: requirement, Claim: "main prints hello", Owner: director.ChangeID, Evidence: proofs,
		}},
	}
}

func proof(run, revision, verdict, reason string, applicable bool) *orreryv1.DeliveryProof {
	p := &orreryv1.DeliveryProof{
		Run: run, Change: director.ChangeID, Requirement: requirement, Version: 1, Plan: 1, Revision: revision,
		Target: "main", Verdict: verdict, Reason: reason, Applicable: applicable,
	}
	if !applicable {
		p.InapplicableReason = "outside delivered revision"
	}
	return p
}

// staleGreen passed on a revision the release no longer delivers.
func staleGreen() *orreryv1.DeliveryProof {
	return proof("run-stale", "2222222222222222222222222222222222222222", evidence.VerdictHolds,
		private+" earlier green", false)
}

// freshGreen passed on the released revision.
func freshGreen() *orreryv1.DeliveryProof {
	return proof("run-fresh", released, evidence.VerdictHolds, "TestGreeting passes on the release", true)
}

// wrongOutput ran on the released revision and found the greeting unchanged, whatever a participant claimed.
func wrongOutput() *orreryv1.DeliveryProof {
	return proof("run-wrong", released, evidence.VerdictFails, private+" greeting printed before", true)
}

func TestJudgeCitesOnlyFreshApplicableProof(t *testing.T) {
	t.Parallel()
	w := newWorld(t, judgedRecord(t, staleGreen(), freshGreen()))
	if err := director.Judge(t.Context(), w.call); err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if len(w.delivery.gets) == 0 {
		t.Fatal("Judge decided without reading the delivery")
	}
	for _, get := range w.delivery.gets {
		if get.GetSnapshot() != "" || get.GetVersion() != 0 || get.GetPlan() != 0 {
			t.Errorf("Judge read %v, want the current delivery", get)
		}
	}
	decision := only(t, w.delivery.decisions, "plan_decide")
	if decision.GetAction() != "judge" || decision.GetContract() != director.ContractID ||
		decision.GetVersion() != 1 || decision.GetPlan() != 1 || decision.GetPendingSeq() != 0 ||
		decision.GetSnapshot() != snapshot || blank(decision.GetReason()) {
		t.Errorf("plan_decide = %v, want judge of %s version 1 Plan 1 at snapshot %s", decision,
			director.ContractID, snapshot)
	}
	verdict := only(t, decision.GetVerdicts(), "verdict")
	if verdict.GetRequirement() != requirement || verdict.GetVerdict() != evidence.VerdictHolds ||
		blank(verdict.GetReason()) || !slices.Equal(verdict.GetRuns(), []string{freshGreen().GetRun()}) {
		t.Errorf("verdict = %v, want %s holds citing only %s", verdict, requirement, freshGreen().GetRun())
	}
}

func TestJudgeRefusesStaleOrIncorrectProof(t *testing.T) {
	t.Parallel()
	for name, proofs := range map[string][]*orreryv1.DeliveryProof{
		"stale green only":      {staleGreen()},
		"released output wrong": {staleGreen(), wrongOutput()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, judgedRecord(t, proofs...))
			err := director.Judge(t.Context(), w.call)
			if err == nil {
				t.Fatal("Judge succeeded without applicable passing proof")
			}
			if strings.Contains(err.Error(), private) {
				t.Errorf("Judge error %q repeats a reply", err)
			}
			for _, decision := range w.delivery.decisions {
				for _, verdict := range decision.GetVerdicts() {
					if verdict.GetVerdict() == evidence.VerdictHolds {
						t.Errorf("Judge recorded %v holding without applicable passing proof", verdict)
					}
				}
			}
		})
	}
}

func only[T any](t *testing.T, items []T, what string) T {
	t.Helper()
	if len(items) != 1 {
		t.Fatalf("%s: got %d, want exactly one", what, len(items))
	}
	return items[0]
}

func blank(text string) bool { return strings.TrimSpace(text) == "" }

func TestProposeAudiencesIncludesTheInterfaceInBothScopes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, proposedRecord())
	if err := director.ProposeAudiences(
		t.Context(),
		w.call,
		filepath.Join(t.TempDir(), "greeting"),
		journeyHost,
		requestAt(),
	); err != nil {
		t.Fatal(err)
	}
	agreement := only(t, w.contracts.proposes, "contract_propose").GetContract()
	change := only(t, only(t, w.delivery.decisions, "plan_decide").GetProposed().GetChanges(), "plan")
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*enginev1.EpicContract{agreement, spec} {
		for _, file := range []string{"audience.go", "brief_test.go", "formal_test.go"} {
			if !strings.Contains(strings.Join(c.GetExclusions(), " "), file) ||
				!strings.Contains(c.GetApproach(), file) {
				t.Errorf("audience plan does not cover %s", file)
			}
		}
	}
}

func TestProposeIntegrationRetainsProjectReviewerInBothScopes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, proposedRecord())
	if err := director.ProposeIntegration(
		t.Context(),
		w.call,
		filepath.Join(t.TempDir(), "greeting"),
		journeyHost,
		requestAt(),
	); err != nil {
		t.Fatal(err)
	}
	agreement := only(t, w.contracts.proposes, "contract_propose").GetContract()
	change := only(t, only(t, w.delivery.decisions, "plan_decide").GetProposed().GetChanges(), "plan")
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*enginev1.EpicContract{agreement, spec} {
		disabled := make([]string, 0, len(c.GetReviewers()))
		for _, r := range c.GetReviewers() {
			if r.Enabled == nil || r.GetEnabled() {
				t.Errorf("unexpected reviewer override %v", r)
			}
			disabled = append(disabled, r.GetName())
		}
		slices.Sort(disabled)
		if !slices.Equal(disabled, []string{"conformance", "floor", "release", "security"}) {
			t.Errorf("disabled reviewers %q", disabled)
		}
	}
}

func TestProposePairedKeepsBothScopesAndWitness(t *testing.T) {
	t.Parallel()
	w := newWorld(t, proposedRecord())
	if err := director.ProposePaired(
		t.Context(),
		w.call,
		filepath.Join(t.TempDir(), "greeting"),
		journeyHost,
		requestAt(),
	); err != nil {
		t.Fatal(err)
	}
	agreement := only(t, w.contracts.proposes, "contract_propose").GetContract()
	change := only(t, only(t, w.delivery.decisions, "plan_decide").GetProposed().GetChanges(), "plan")
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*enginev1.EpicContract{agreement, spec} {
		if only(
			t,
			c.GetExclusions(),
			"scope",
		) != "Only edit opening.go, closing.go and greeting_test.go. Preserve TestGreeting." {
			t.Errorf("unexpected scope %q", c.GetExclusions())
		}
		if !strings.Contains(c.GetApproach(), "opening.go") || !strings.Contains(c.GetApproach(), "closing.go") ||
			!strings.Contains(c.GetApproach(), "independent verifier") {
			t.Error("missing paired repair or review")
		}
		if only(t, c.GetDoneGates(), "gate") != "check" ||
			!strings.Contains(
				strings.Join(only(t, c.GetRequirements(), "claim").GetItem().GetCapture(), " "),
				"^TestGreeting$",
			) {
			t.Error("missing gate or witness")
		}
	}
}
