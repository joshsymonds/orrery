package stage

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/contracttext"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The contracts and drafts the steelman tests propose on stageDesign.
const (
	steelmanIDA = "contract-a"
	steelmanIDB = "contract-b"
)

// newStageSteelmanFixture returns a fixture whose store holds the design stageDesign and whose role file defines the
// steelman role.
func newStageSteelmanFixture(t *testing.T) stageResearchFixture {
	t.Helper()
	s := openStageStore(t)
	if err := s.CreateDesign(t.Context(), store.Design{
		ID: stageDesign, Title: "Design one", Conversation: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	getenv := stageRoleHome(t, "steelman")
	starter := &fakeStarter{store: s}
	service := NewService(Config{Store: s, Steps: starter, Now: stageResearchNow, Getenv: getenv})
	return stageResearchFixture{service: service, store: s, starter: starter, getenv: getenv}
}

// steelmanFixtureContract returns an EpicContract with the id and title given, in the repository /repo.
func steelmanFixtureContract(id, title string) *v1.EpicContract {
	return &v1.EpicContract{
		Id: id, Repository: "/repo", Title: title, Care: "serious", Intent: "intent of " + title,
		Checks: "go test ./internal/...",
	}
}

// steelmanBody returns contract as the protobuf JSON a stored contract version or draft holds.
func steelmanBody(t *testing.T, contract *v1.EpicContract) string {
	t.Helper()
	raw, err := protojson.Marshal(contract)
	if err != nil {
		t.Fatalf("encode contract %s: %v", contract.GetId(), err)
	}
	return string(raw)
}

// proposeSteelmanContract proposes contract on stageDesign at version 1, by the conversation that made the design.
func proposeSteelmanContract(t *testing.T, fx stageResearchFixture, contract *v1.EpicContract) {
	t.Helper()
	if err := fx.store.ProposeContractInDesign(t.Context(), stageDesign, contract.GetId(), store.ContractVersion{
		Version: 1, Repository: contract.GetRepository(), Title: contract.GetTitle(), Care: contract.GetCare(),
		Body: steelmanBody(t, contract), Words: "words", Writer: "conversation-one", At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContractInDesign %s: %v", contract.GetId(), err)
	}
}

// steelmanPass asks the Stage service for a steelman pass on design, with no session header, and returns the reply's
// message, or the error the service returns.
func steelmanPass(
	t *testing.T, fx stageResearchFixture, design string, msg *v1.SteelmanRequest,
) (*v1.SteelmanResponse, error) {
	t.Helper()
	msg.Design = design
	reply, err := fx.service.Steelman(t.Context(), connect.NewRequest(msg))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// seedContractADiscovery stores result as the kept return of a counted discovery step on contract A, which ended when it
// was created, as seedLedgerStep stores one. The step's subject and its read are contract A, so the step counts on it
// as a pass the steelman runs on contract A does.
func seedContractADiscovery(t *testing.T, fx stageResearchFixture, result string) {
	t.Helper()
	created := nextLedgerStepTime(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: ledgerDiscovery, kind: store.StepDiscovery, subject: steelmanIDA, result: result,
		reads: []string{steelmanIDA}, created: created, ended: created,
	})
}

// returnSteelmanStep stores result as the kept return of the steelman step, and ends the step done, as a pass that
// returns does.
func returnSteelmanStep(t *testing.T, fx stageResearchFixture, step, result string) {
	t.Helper()
	applyStageSteps(t, fx.store,
		store.StepReturn{ID: step, Result: result},
		store.StepEnd{ID: step, End: "done", Status: "done", Reason: "returned"},
	)
}

func TestStageSteelmanDiscoveryPromptHoldsContractsAndDrafts(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	ctx := t.Context()
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	revised := steelmanFixtureContract(steelmanIDA, "Contract A, revised")
	if err := fx.store.ReviseContract(ctx, steelmanIDA, store.ContractVersion{
		Version: 2, Repository: "/repo", Title: revised.GetTitle(), Care: "serious", Body: steelmanBody(t, revised),
		Words: "revised words", Writer: "conversation-one", At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}

	// The pass tests draft zeta, created before alpha: zeta is whole, and each other contract and draft is a brief line.
	zeta := steelmanFixtureContract("draft-zeta", "Zeta draft")
	alpha := steelmanFixtureContract("draft-alpha", "Alpha draft")
	decisions := []store.ContractDecision{
		{ID: "D1", Question: "Which queue?", Options: []string{"fifo", "lifo"}, Recommendation: "fifo",
			Reason: "ordering", Row: "R1"},
		{ID: "D2", Question: "Which cap?", Options: []string{"10", "20"}, Recommendation: "10", Reason: "load",
			Row: "R2", Answer: "20"},
	}
	for _, draft := range []store.ContractDraft{
		{ID: alpha.GetId(), Design: stageDesign, Repository: "/repo", Title: "Alpha draft",
			Body: steelmanBody(t, alpha), Words: "words", Writer: "conversation-one",
			Created: stageResearchNow().Add(2 * time.Minute)},
		{ID: zeta.GetId(), Design: stageDesign, Repository: "/repo", Title: "Zeta draft",
			Body: steelmanBody(t, zeta), Decisions: decisions, Words: "words", Writer: "conversation-one",
			Created: stageResearchNow().Add(time.Minute)},
	} {
		if err := fx.store.DraftContract(ctx, draft); err != nil {
			t.Fatalf("DraftContract %s: %v", draft.ID, err)
		}
	}

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: zeta.GetId()}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	// The contract's Decisions section asks the open decision alone. The answered one follows the contract, with its
	// answer, and the draft was stored with it, so no record names who gave it.
	open := []*v1.ContractDecision{{
		Id: "D1", Question: "Which queue?", Options: []string{"fifo", "lifo"}, Recommendation: "fifo",
		Reason: "ordering", Row: "R1",
	}}
	answered := "## Decisions already answered\n\n" +
		"- D2 Which cap? Options: 10, 20 (concerns R2)\n" +
		"  Answer: 20\n" +
		"  Answered by: " + noAnswerRecord + "\n"
	siblings := "## The design's other contracts and drafts\n" +
		"- contract-a (Contract A, revised, proposed): intent of Contract A, revised\n" +
		"- contract-b (Contract B, proposed): intent of Contract B\n" +
		"- draft-alpha (Alpha draft, draft): intent of Alpha draft\n\n" + siblingsCommand
	want := steelmanContract + discoveryContract + "Pass: discovery\n\n" +
		steelmanRepositories("- /repo (your working directory is a checkout of it): contract-a, contract-b, "+
			"draft-zeta, draft-alpha") + contracttext.Render(zeta, open) + "\n" + answered + "\n" + siblings
	if len(fx.starter.starts) != 1 {
		t.Fatal("expected one discovery start")
	}
	schema := fx.starter.starts[0].Schema
	checkPacketRefs(t, schema, "findings", "contract-a", "contract-b", "draft-zeta", "draft-alpha")
	wantStart := enginehost.StepStart{
		Agent: "steelman", Prompt: want, Schema: schema, Workspace: "/repo", ReadOnly: true,
		DoneValue: "done", Role: "steelman", Purpose: "Challenge the draft agreement.",
	}
	if len(fx.starter.starts) != 1 || !reflect.DeepEqual(fx.starter.starts[0], wantStart) {
		t.Fatalf("starts = %+v, want one discovery start with the packet", fx.starter.starts)
	}
}

// TestStageSteelmanPacketGivesTheDesignsOrder checks that a design whose contracts start after one another gives the
// discovery pass on a contract the order's edges that name it, each with its reason, after the contract and its
// siblings, so the pass can judge whether an edge waits on a whole contract for interfaces alone. An edge that names
// neither the tested contract nor the one it starts after is left out.
func TestStageSteelmanPacketGivesTheDesignsOrder(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract("contract-c", "Contract C"))
	if err := fx.store.AddDesignEdge(t.Context(), stageDesign, steelmanIDB, steelmanIDA,
		"B sends the messages A defines", stageResearchNow()); err != nil {
		t.Fatalf("AddDesignEdge: %v", err)
	}
	if err := fx.store.AddDesignEdge(t.Context(), stageDesign, "contract-c", steelmanIDB,
		"C reads what B stores", stageResearchNow()); err != nil {
		t.Fatalf("AddDesignEdge: %v", err)
	}
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	prompt := fx.starter.starts[0].Prompt
	order := "## The design's order\n\n- " + steelmanIDB + " starts after " + steelmanIDA +
		": B sends the messages A defines\n"
	if !strings.HasSuffix(prompt, order) {
		t.Errorf("the discovery prompt does not end with the design's order %q; its end is %q", order,
			prompt[max(0, len(prompt)-len(order)-40):])
	}
	if strings.Contains(prompt, "contract-c starts after") {
		t.Errorf("the discovery prompt on %s gives the edge contract-c starts after contract-b, which names neither",
			steelmanIDA)
	}
}

// TestStageSteelmanPacketGivesTheOrderOfDrafts checks that the discovery pass on a draft is given the edges that name
// it, recorded before it is proposed: the edge it starts after, to a proposed contract, and the edge of another draft
// that starts after it, the contract's edges first and then the drafts'. An edge between two others is left out.
func TestStageSteelmanPacketGivesTheOrderOfDrafts(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	for i, id := range []string{"draft-zeta", "draft-alpha", "draft-omega"} {
		draft := steelmanFixtureContract(id, "Draft "+id)
		if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
			ID: id, Design: stageDesign, Repository: "/repo", Title: draft.GetTitle(), Body: steelmanBody(t, draft),
			Words: "words", Writer: "conversation-one", Created: stageResearchNow().Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("DraftContract %s: %v", id, err)
		}
	}
	for _, edge := range []struct{ contract, after, reason string }{
		{"draft-zeta", steelmanIDA, "zeta sends the messages A defines"},
		{"draft-alpha", "draft-zeta", "alpha reads what zeta stores"},
		{"draft-omega", "draft-alpha", "omega reads what alpha stores"},
	} {
		if err := fx.store.AddDesignEdge(
			t.Context(), stageDesign, edge.contract, edge.after, edge.reason, stageResearchNow(),
		); err != nil {
			t.Fatalf("AddDesignEdge %s after %s: %v", edge.contract, edge.after, err)
		}
	}
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: "draft-zeta"}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	prompt := fx.starter.starts[0].Prompt
	order := "## The design's order\n\n" +
		"- draft-zeta starts after " + steelmanIDA + ": zeta sends the messages A defines\n" +
		"- draft-alpha starts after draft-zeta: alpha reads what zeta stores\n"
	if !strings.HasSuffix(prompt, order) {
		t.Errorf("the discovery prompt does not end with the design's order %q; its end is %q", order,
			prompt[max(0, len(prompt)-len(order)-40):])
	}
	if strings.Contains(prompt, "draft-omega starts after") {
		t.Errorf("the discovery prompt on draft-zeta gives the edge draft-omega starts after draft-alpha, which does " +
			"not name it")
	}
}

func TestStageSteelmanContractOfOneIsItsOwnPacket(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	lone := steelmanFixtureContract("contract-one", "Contract one")
	if err := fx.store.ProposeContract(t.Context(), lone.GetId(), store.ContractVersion{
		Version: 1, Repository: lone.GetRepository(), Title: lone.GetTitle(), Care: lone.GetCare(),
		Body: steelmanBody(t, lone), Words: "words", Writer: "conversation-one", At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}

	if _, err := steelmanPass(t, fx, lone.GetId(), &v1.SteelmanRequest{}); err != nil {
		t.Fatalf("Steelman on a contract of one: %v", err)
	}
	want := steelmanContract + discoveryContract + "Pass: discovery\n\n" +
		steelmanRepositories("- /repo (your working directory is a checkout of it): contract-one") +
		contracttext.Render(lone, nil)
	if len(fx.starter.starts) != 1 || fx.starter.starts[0].Prompt != want {
		t.Fatalf("starts = %+v, want one discovery start with the contract's packet", fx.starter.starts)
	}
}

// steelmanRepositories returns the opening of a steelman packet that names the repositories of lines, one line each.
func steelmanRepositories(lines ...string) string {
	return "Repositories: the design's contracts and drafts are based in these repositories. Read each contract's " +
		"code in its own repository.\n" + strings.Join(lines, "\n") + "\n\n"
}

// TestStageSteelmanPacketNamesEveryRepository checks that a design whose contracts and drafts are based in several
// repositories is steelmanned in the checkout of the tested contract's repository, with a packet that names every
// repository, its checkout and the contracts and drafts based in it, the tested contract's repository first and the
// others in the order they first appear.
func TestStageSteelmanPacketNamesEveryRepository(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	first := steelmanFixtureContract(steelmanIDA, "Contract A")
	second := steelmanFixtureContract(steelmanIDB, "Contract B")
	second.Repository = "/other"
	proposeSteelmanContract(t, fx, first)
	proposeSteelmanContract(t, fx, second)
	draft := steelmanFixtureContract("draft-third", "Third draft")
	draft.Repository = "/third"
	if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
		ID: draft.GetId(), Design: stageDesign, Repository: "/third", Title: draft.GetTitle(),
		Body: steelmanBody(t, draft), Words: "words", Writer: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("DraftContract: %v", err)
	}

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDB}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	start := fx.starter.starts[0]
	if start.Workspace != "/other" {
		t.Errorf("workspace = %q, want the tested contract's repository /other", start.Workspace)
	}
	opening := steelmanContract + discoveryContract + "Pass: discovery\n\n" + steelmanRepositories(
		"- /other (your working directory is a checkout of it): contract-b",
		"- /repo (checked out at /repo): contract-a",
		"- /third (checked out at /third): draft-third",
	)
	if !strings.HasPrefix(start.Prompt, opening) {
		t.Fatalf("prompt does not open with every repository:\n%s\nwant prefix:\n%s", start.Prompt, opening)
	}
}

func TestStageSteelmanReturnedDiscoveryCounts(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	if err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if reply.GetStep().GetKind() != store.StepDiscovery || reply.GetPass() {
		t.Fatalf("reply = %v, want a discovery step that has not counted before it returns", reply)
	}

	returnSteelmanStep(t, fx, reply.GetStep().GetStep(), ledgerDiscoveryReturn(t))
	stage := ledgerStage(t, fx)
	steps := stage.GetSteps()
	if len(steps) != 1 || steps[0].GetVerdict() != "REVISE" || !steps[0].GetCounted() {
		t.Fatalf("steps = %v, want one discovery step with verdict REVISE that counts", steps)
	}
	if !stage.GetDiscoveryCounted() || stage.GetClosureCounted() {
		t.Fatalf("stage = %v, want only the discovery counted", stage)
	}
}

func TestStageSteelmanBlockedAndReturnlessPassesDoNotCount(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	blocked := ledgerReturn(t, map[string]any{
		"status": "blocked", "pass": "discovery", "verdict": "BLOCKED",
		"evidence_and_coverage": "the draft has no checks",
	})
	first, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	if err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	returnSteelmanStep(t, fx, first.GetStep().GetStep(), blocked)

	// The second pass ends with no return at all.
	second, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	if err != nil {
		t.Fatalf("Steelman after a BLOCKED pass: %v", err)
	}
	applyStageSteps(t, fx.store,
		store.StepEnd{ID: second.GetStep().GetStep(), End: "failed", Status: "failed", Reason: "exited"})

	stage := ledgerStage(t, fx)
	steps := stage.GetSteps()
	if len(steps) != 2 {
		t.Fatalf("steps = %v, want both passes listed", steps)
	}
	if steps[0].GetVerdict() != "BLOCKED" || steps[0].GetCounted() || steps[0].GetReport() != blocked {
		t.Fatalf("BLOCKED step = %v, want verdict BLOCKED, not counted, with its return kept", steps[0])
	}
	if steps[1].GetStatus() != "failed" || steps[1].GetVerdict() != "" || steps[1].GetCounted() ||
		steps[1].GetReport() != "" {
		t.Fatalf("returnless step = %v, want status failed, no verdict, not counted", steps[1])
	}
	if stage.GetDiscoveryCounted() {
		t.Fatal("discovery counted after only a BLOCKED and a returnless pass, want none")
	}
	if len(fx.starter.starts) != 2 {
		t.Fatalf("starts = %d, want a second discovery after the BLOCKED pass", len(fx.starter.starts))
	}
}

func TestStageSteelmanRefusesPassWhileAStepRuns(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	_, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "another pass of the design is still running on "+
		steelmanIDA)
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "design_stage shows it")
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want none while the discovery runs", len(fx.starter.starts))
	}
}

func TestStageSteelmanClosurePromptCarriesLedgerAndDelta(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	contract := steelmanFixtureContract(steelmanIDA, "Contract A")
	proposeSteelmanContract(t, fx, contract)
	seedContractADiscovery(t, fx, ledgerDiscoveryReturn(t))
	for _, msg := range []*v1.DisposeRequest{
		{Item: "S1", Disposition: store.DispositionAdopted, Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe}},
		{Item: "S2", Disposition: store.DispositionRejected, Reason: "out of scope",
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe}},
		{Item: "S3", Disposition: store.DispositionDeferred, Boundary: "phase two",
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe}},
	} {
		if _, err := disposeLedger(t, fx, "", msg); err != nil {
			t.Fatalf("Dispose %s: %v", msg.GetItem(), err)
		}
	}

	const delta = "R1 now requires the queue capture; S2 is rejected in the contract."
	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: delta})
	if err != nil {
		t.Fatalf("Steelman closure: %v", err)
	}
	if reply.GetStep().GetKind() != store.StepClosure || reply.GetStep().GetDelta() != delta {
		t.Fatalf("closure step = %v, want a closure step carrying the delta", reply.GetStep())
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want the one closure start", len(fx.starter.starts))
	}
	schema := fx.starter.starts[0].Schema
	checkPacketRefs(t, schema, "concerns", "contract-a")
	if !strings.Contains(schema, `"enum":["S1","S4"]`) {
		t.Errorf("expected only adopted and open words in %s", schema)
	}
	prompt := fx.starter.starts[0].Prompt
	if !strings.HasPrefix(prompt, steelmanContract+closureContract+"Pass: closure\n\n"+
		steelmanRepositories("- /repo (your working directory is a checkout of it): "+contract.GetId())+
		contracttext.Render(contract, nil)) {
		t.Fatalf("closure prompt does not open with the closure pass and the packet:\n%s", prompt)
	}
	// The discovery that found the items is a pass on contract A, so each finding it made names A.
	for _, row := range []string{
		"| S1 | contract-a | impact of S1 | adopted |  |  |",
		"| S2 | contract-a | impact of S2 | rejected | out of scope |  |",
		"| S3 | contract-a | impact of S3 | deferred |  | phase two |",
		"| S4 | contract-a | impact of S4 | open |  |  |",
	} {
		if !strings.Contains(prompt, row+"\n") {
			t.Fatalf("closure prompt lacks the ledger row %q:\n%s", row, prompt)
		}
	}
	if !strings.Contains(prompt, "\n## The frozen ledger\n") {
		t.Fatalf("closure prompt lacks the frozen ledger heading:\n%s", prompt)
	}
	if !strings.HasSuffix(prompt, "\n## The delta\n"+delta+"\n") {
		t.Fatalf("closure prompt does not end with the delta:\n%s", prompt)
	}
	if !ledgerStage(t, fx).GetFrozen() {
		t.Fatal("ledger not frozen once the closure pass started, want frozen")
	}
}

func TestStageSteelmanCountedClosureDoesNotEndPasses(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	seedContractADiscovery(t, fx, ledgerDiscoveryReturn(t))
	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "a delta"})
	if err != nil {
		t.Fatalf("Steelman closure: %v", err)
	}
	returnSteelmanStep(t, fx, reply.GetStep().GetStep(), ledgerClosureReturn(t, nil, nil))
	if stage := ledgerStage(t, fx); !stage.GetClosureCounted() {
		t.Fatalf("stage = %v, want the closure counted", stage)
	}

	// A counted closure spends no budget: the next pass is a closure on its own delta.
	next, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "another delta"})
	if err != nil {
		t.Fatalf("Steelman after a counted closure: %v", err)
	}
	if next.GetStep().GetKind() != store.StepClosure || next.GetStep().GetDelta() != "another delta" {
		t.Fatalf("step = %v, want a closure step carrying the second delta", next.GetStep())
	}
	if len(fx.starter.starts) != 2 {
		t.Fatalf("starts = %d, want the closure and the second closure", len(fx.starter.starts))
	}
}

func TestStageSteelmanFreshWithDeltaRunsDiscovery(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "a delta", Fresh: true})
	if err != nil {
		t.Fatalf("Steelman fresh with a delta: %v", err)
	}
	if reply.GetStep().GetKind() != store.StepDiscovery || reply.GetStep().GetDelta() != "" {
		t.Fatalf("step = %v, want a discovery step, since fresh runs discovery", reply.GetStep())
	}
	starts := fx.starter.starts
	if len(starts) != 1 || !strings.HasPrefix(starts[0].Prompt, steelmanContract+discoveryContract+discoveryOpening) ||
		strings.Contains(starts[0].Prompt, "## The delta") {
		t.Fatalf("starts = %+v, want one discovery start whose prompt holds no delta", starts)
	}
}

func TestStageSteelmanRefusesBlankDeltaAndUnknownOrEmptyDesigns(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	seedContractADiscovery(t, fx, ledgerDiscoveryReturn(t))
	_, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	requireLedgerRefusal(t, err, connect.CodeInvalidArgument, "delta is required")

	_, err = steelmanPass(t, fx, "design-missing", &v1.SteelmanRequest{})
	requireLedgerRefusal(t, err, connect.CodeNotFound, "design-missing")

	if err = fx.store.CreateDesign(t.Context(), store.Design{
		ID: "design-empty", Title: "Empty", Conversation: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	_, err = steelmanPass(t, fx, "design-empty", &v1.SteelmanRequest{})
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "holds no contract or draft")
	if len(fx.starter.starts) != 0 {
		t.Fatalf("starts = %d, want none for the refused passes", len(fx.starter.starts))
	}
}

func TestSteelmanDraftBlueprintBeforePlan(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	draft := steelmanFixtureContract(steelmanIDA, "Draft")
	const commit = "0123456789abcdef0123456789abcdef01234567"
	draft.Blueprints = []*v1.DesignBlueprint{{
		Id: "meter", Revision: 7, Title: "Peak hold",
		References: []*v1.EvidenceSource{{Path: "art/peak.svg", Commit: commit}},
		Scenarios: []*v1.BlueprintScenario{
			{
				Id:            "burst",
				Stimulus:      "Play tone",
				Expected:      "Keep red mark",
				Simulated:     "Injected input",
				Requirements:  []string{"R8", "R9"},
				OwnerJudgment: true,
			},
			{Id: "decay", Open: "Duration undecided"},
		},
		Clarifications: []string{"Blue is illustrative"},
	}}
	if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
		ID: draft.GetId(), Design: stageDesign, Repository: "/repo", Title: draft.GetTitle(),
		Body: steelmanBody(t, draft), Words: "words", Writer: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: draft.GetId()}); err != nil {
		t.Fatal(err)
	}
	prompt := fx.starter.starts[0].Prompt
	for _, want := range []string{"meter", "revision 7", "Peak hold", commit, "art/peak.svg", "burst", "Play tone",
		"Keep red mark", "Simulated: Injected input", "Requirements: R8, R9", "ownerJudgment: required", "decay", "Duration undecided", "Blue is illustrative",
		"pinned commit", "missing from the Requirements"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("draft steelman missing %q", want)
		}
	}
}
